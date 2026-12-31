package intake

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

// Root is one root of infrastructure code at or under the working directory.
type Root struct {
	Path        string   // relative to the working directory, "." for itself
	ValueFiles  []string // terraform.tfvars, terraform.tfvars.json, *.auto.tfvars and *.auto.tfvars.json
	Ignored     []string // the files of values in the root that git ignores, by name from the directory listing
	Providers   []string // the source of each required provider
	MemberNames []string // "<file>:<line>" where a resource has a member's name as a literal
	PoolFiles   []string // the files with an incus_storage_pool resource
	Unread      []string // the code that wasn't read: a file, or a local module with no listed code
}

// Roots reads the files that git lists at and under dir. tracked is false when git doesn't track dir.
func Roots(ctx context.Context, dir string, members []string) (roots []Root, tracked bool, err error) {
	listed, err := gitFiles(ctx, dir, "--cached")
	if err != nil || len(listed) == 0 {
		return nil, false, err
	}

	// A directory without a repository has ended above, so this list is of a repository.
	ignored, err := gitFiles(ctx, dir, "--others", "--ignored", "--exclude-standard")
	if err != nil {
		return nil, false, err
	}

	code, err := readCode(dir, listed, members)
	if err != nil {
		return nil, false, err
	}

	for _, at := range code.rootDirs() {
		root := code.root(at)
		root.ValueFiles = valueFilesIn(at, listed)
		root.Ignored = valueFilesIn(at, ignored)
		roots = append(roots, root)
	}

	return roots, true, nil
}

// gitFiles is what git ls-files lists in dir, sorted, and nothing when dir is in no repository.
func gitFiles(ctx context.Context, dir string, which ...string) ([]string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir, "ls-files", "-z"}, which...)...)
	cmd.Env = append(cmd.Environ(), "LC_ALL=C")

	out, err := cmd.Output()

	var exit *exec.ExitError

	switch {
	case errors.As(err, &exit) && bytes.Contains(exit.Stderr, []byte("not a git repository")):
		return nil, nil
	case errors.As(err, &exit):
		return nil, fmt.Errorf("git ls-files: %s", bytes.TrimSpace(exit.Stderr))
	case err != nil:
		return nil, fmt.Errorf("git ls-files: %w", err)
	}

	files := strings.FieldsFunc(string(out), func(r rune) bool { return r == 0 })
	slices.Sort(files)

	// A file with a merge conflict is listed once for each of its versions.
	return slices.Compact(files), nil
}

func valueFilesIn(dir string, files []string) []string {
	var names []string

	for _, file := range files {
		name := path.Base(file)
		if path.Dir(file) == dir && isValueFile(name) {
			names = append(names, name)
		}
	}

	return names
}

func isValueFile(name string) bool {
	switch name {
	case "terraform.tfvars", "terraform.tfvars.json":
		return true
	default:
		return strings.HasSuffix(name, ".auto.tfvars") || strings.HasSuffix(name, ".auto.tfvars.json")
	}
}

func isCode(name string) bool {
	return strings.HasSuffix(name, ".tf") || strings.HasSuffix(name, ".tofu")
}

func isJSONCode(name string) bool {
	return strings.HasSuffix(name, ".tf.json") || strings.HasSuffix(name, ".tofu.json")
}

// place is one line of one file.
type place struct {
	file string
	line int
}

// directory is what the listed code files of one directory have.
type directory struct {
	modules   []string // the directories that its module blocks name as a local source
	linked    []string // the directories that those of modules which are links lead to
	providers []string
	members   []place
	poolFiles []string
	unread    []string
}

// codeByDir has the listed code, by directory relative to the working directory.
type codeByDir map[string]*directory

func readCode(dir string, listed, members []string) (codeByDir, error) {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}

	code := codeByDir{}

	for _, file := range listed {
		if !isCode(file) && !isJSONCode(file) {
			continue
		}

		at := path.Dir(file)
		if code[at] == nil {
			code[at] = &directory{}
		}

		d := code[at]

		content, err := readListed(resolved, file, listed)

		switch {
		// A file that is deleted and still in the index has no code.
		case errors.Is(err, fs.ErrNotExist):
		case err != nil || isJSONCode(file):
			d.unread = append(d.unread, file)
		default:
			d.parse(file, content, members)
		}
	}

	for at, d := range code {
		d.linked = linkTargets(resolved, at, d.modules)
	}

	return code, nil
}

// linkTargets are the directories behind the modules that are links, without at, which names them.
func linkTargets(dir, at string, modules []string) []string {
	var targets []string

	for _, module := range modules {
		// A module that isn't there leads nowhere, and its part names it as unread.
		target, err := filepath.EvalSymlinks(filepath.Join(dir, module))
		if err != nil {
			continue
		}

		name, err := filepath.Rel(dir, target)
		if err == nil && filepath.ToSlash(name) != module && filepath.ToSlash(name) != at {
			targets = append(targets, filepath.ToSlash(name))
		}
	}

	return targets
}

// readListed reads file, and follows a link only to a code file that git lists too.
func readListed(dir, file string, listed []string) ([]byte, error) {
	target, err := filepath.EvalSymlinks(filepath.Join(dir, file))
	if err != nil {
		return nil, err
	}

	name, err := filepath.Rel(dir, target)
	if err != nil {
		return nil, err
	}

	_, found := slices.BinarySearch(listed, filepath.ToSlash(name))
	if !found || !isCode(name) && !isJSONCode(name) {
		return nil, fmt.Errorf("%s links to a file that git doesn't list", file)
	}

	return os.ReadFile(target)
}

func (d *directory) parse(file string, content []byte, members []string) {
	parsed, diags := hclsyntax.ParseConfig(content, file, hcl.InitialPos)
	if diags.HasErrors() {
		d.unread = append(d.unread, file)
		return
	}

	body, ok := parsed.Body.(*hclsyntax.Body)
	if !ok {
		return
	}

	for _, block := range body.Blocks {
		switch block.Type {
		case "module":
			d.module(file, block.Body)
		case "terraform":
			d.requiredProviders(block.Body)
		case "resource":
			if len(block.Labels) > 0 && block.Labels[0] == "incus_storage_pool" {
				d.poolFiles = append(d.poolFiles, file)
			}

			d.memberNames(file, block.Body, members)
		}
	}
}

func (d *directory) module(file string, body *hclsyntax.Body) {
	attribute, ok := body.Attributes["source"]
	if !ok {
		return
	}

	source, ok := literal(attribute.Expr)
	if !ok || !strings.HasPrefix(source, "./") && !strings.HasPrefix(source, "../") {
		return
	}

	target := path.Join(path.Dir(file), source)
	if target != path.Dir(file) {
		d.modules = append(d.modules, target)
	}
}

func (d *directory) requiredProviders(terraform *hclsyntax.Body) {
	for _, block := range terraform.Blocks {
		if block.Type != "required_providers" {
			continue
		}

		for name, attribute := range block.Body.Attributes {
			d.providers = append(d.providers, providerSource(name, attribute.Expr))
		}
	}
}

// providerSource is the source in value, and the one that tofu implies for name when value has none.
func providerSource(name string, value hclsyntax.Expression) string {
	pairs, _ := hcl.ExprMap(value)
	for _, pair := range pairs {
		if hcl.ExprAsKeyword(pair.Key) != "source" {
			continue
		}

		source, ok := literal(pair.Value)
		if ok {
			return source
		}
	}

	return "hashicorp/" + name
}

func (d *directory) memberNames(file string, resource *hclsyntax.Body, members []string) {
	// The walk has no errors of its own, since the function returns none.
	_ = hclsyntax.VisitAll(resource, func(node hclsyntax.Node) hcl.Diagnostics {
		expr, ok := node.(*hclsyntax.TemplateExpr)
		if !ok {
			return nil
		}

		value, ok := literal(expr)
		if ok && slices.Contains(members, value) {
			d.members = append(d.members, place{file, expr.SrcRange.Start.Line})
		}

		return nil
	})
}

// literal is the text of expr when it is a plain string in quotes.
func literal(expr hcl.Expression) (string, bool) {
	template, ok := expr.(*hclsyntax.TemplateExpr)
	if !ok || !template.IsStringLiteral() {
		return "", false
	}

	value, diags := template.Value(nil)
	if diags.HasErrors() || value.Type() != cty.String {
		return "", false
	}

	return value.AsString(), true
}

// rootDirs are the directories with code that no module block names or links to, sorted.
func (c codeByDir) rootDirs() []string {
	named := map[string]bool{}

	for _, d := range c {
		for _, module := range slices.Concat(d.modules, d.linked) {
			named[module] = true
		}
	}

	var roots []string

	for at := range c {
		if !named[at] {
			roots = append(roots, at)
		}
	}

	slices.Sort(roots)

	return roots
}

// root has what the code of the directory at and of its local modules needs.
func (c codeByDir) root(at string) Root {
	root := Root{Path: at}

	var places []place

	seen := map[string]bool{}
	next := []string{at}

	for len(next) > 0 {
		dir := next[0]
		next = next[1:]

		if seen[dir] {
			continue
		}

		seen[dir] = true

		d := c[dir]
		if d == nil {
			root.Unread = append(root.Unread, dir)
			continue
		}

		next = append(next, d.modules...)

		root.Providers = append(root.Providers, d.providers...)
		root.PoolFiles = append(root.PoolFiles, d.poolFiles...)
		root.Unread = append(root.Unread, d.unread...)
		places = append(places, d.members...)
	}

	root.Providers = sortedSet(root.Providers)
	root.PoolFiles = sortedSet(root.PoolFiles)
	root.Unread = sortedSet(root.Unread)

	slices.SortFunc(places, func(a, b place) int {
		return cmp.Or(cmp.Compare(a.file, b.file), cmp.Compare(a.line, b.line))
	})

	for _, p := range slices.Compact(places) {
		root.MemberNames = append(root.MemberNames, fmt.Sprintf("%s:%d", p.file, p.line))
	}

	return root
}

func sortedSet(values []string) []string {
	slices.Sort(values)
	return slices.Compact(values)
}
