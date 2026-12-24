package seam

import (
	"fmt"
	"io/fs"
	"net/netip"
	"net/url"
	"path"
	"reflect"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
)

// valuePatterns are the files of its root that tofu loads as values without being told to.
var valuePatterns = []string{"terraform.tfvars", "terraform.tfvars.json", "*.auto.tfvars", "*.auto.tfvars.json"}

// providerSource is a provider's name, after its namespace and the registry's host where it has them.
var providerSource = regexp.MustCompile(`^([^/\s]+/){0,2}[^/\s]+$`)

// Facts are what an environment's machines have, which the environment files are written from.
type Facts struct {
	Name    string // the environment's, and its cluster's remote in the client configuration
	Address string // where the cluster's API answers, "https://10.71.3.11:8443"
	Domain  string
	Subnet  netip.Prefix
	Gateway netip.Addr
	Release string
	Nodes   []Node // in topology order
}

// Node is one machine's facts.
type Node struct {
	Name    string
	Address netip.Addr
	MAC     string
	Drives  map[string]string // the topology's drive name to its /dev/disk/by-id path
}

// File is an environment file: left out of the staged copy, and written there from the facts.
type File struct {
	Path  string // relative to the root
	Write func(Facts) ([]byte, error)
}

// Manifest is a repository's seam.
type Manifest struct {
	Root        string // where the tool runs, relative to the repository, "" for its top
	Placement   string // the placement file, relative to the root, "" for none
	Environment []File
	Providers   []string // the source of each provider the root and its modules may need, as required_providers writes it, "lxc/incus"
}

// Validate refuses what is wrong with the manifest whatever the repository holds.
func (m Manifest) Validate() error {
	if m.Root != "" && !fs.ValidPath(m.Root) {
		return refusePath("root", m.Root, "the repository")
	}

	if m.Placement != "" && !validFile(m.Placement) {
		return refusePath("placement file", m.Placement, "the root")
	}

	named := []string{m.Placement}

	for _, f := range m.Environment {
		switch {
		case !validFile(f.Path):
			return refusePath("environment file", f.Path, "the root")
		case f.Write == nil:
			return fmt.Errorf("the seam manifest's environment file %s has no Write", f.Path)
		case slices.Contains(named, f.Path):
			return fmt.Errorf("the seam manifest names %s twice", f.Path)
		}

		named = append(named, f.Path)
	}

	for _, source := range m.Providers {
		if !providerSource.MatchString(source) {
			return fmt.Errorf("the seam manifest's provider %q isn't a source as required_providers writes one, such as lxc/incus", source)
		}
	}

	return nil
}

func validFile(p string) bool { return p != "." && fs.ValidPath(p) }

func refusePath(what, p, of string) error {
	clean := path.Clean(p)
	if p != "" && validFile(clean) && clean != p {
		return fmt.Errorf("the seam manifest's %s %q has to be written %q", what, p, clean)
	}

	return fmt.Errorf("the seam manifest's %s %q isn't a path inside %s, relative to it", what, p, of)
}

// Check refuses a list of the repository's files that the manifest doesn't fit.
func (m Manifest) Check(entries []Entry) error {
	root := path.Clean(m.Root)

	err := m.checkRealPaths(entries)
	if err != nil {
		return err
	}

	if root != "." && !anyUnder(entries, root) {
		return fmt.Errorf("git lists no file under %s, the seam manifest's root", root)
	}

	if m.Placement != "" {
		err := m.checkPlacement(entries)
		if err != nil {
			return err
		}
	}

	for _, e := range entries {
		if path.Dir(e.Path) == root && holdsValues(e) && !m.isPlacement(e) && !m.isEnvironment(e) {
			return fmt.Errorf("%s holds values and the seam manifest names it neither as an environment file nor as the placement file, so a test would run on it as production has it", e.Path)
		}
	}

	return nil
}

// checkRealPaths refuses a manifest path that goes through a listed link, and an environment file that is a link or a directory.
func (m Manifest) checkRealPaths(entries []Entry) error {
	paths := []string{path.Clean(m.Root), path.Join(m.Root, m.Placement)}

	for _, f := range m.Environment {
		file := path.Join(m.Root, f.Path)
		if anyUnder(entries, file) {
			return fmt.Errorf("%s is a directory, and the seam manifest names it as an environment file", file)
		}

		isLink := func(e Entry) bool { return e.Path == file && e.Mode == fs.ModeSymlink }
		if slices.ContainsFunc(entries, isLink) {
			return fmt.Errorf("%s is a link, and the seam manifest names real paths", file)
		}

		paths = append(paths, file)
	}

	for _, e := range entries {
		through := func(p string) bool { return e.Mode == fs.ModeSymlink && under(p, e.Path) }

		i := slices.IndexFunc(paths, through)
		if i >= 0 {
			return fmt.Errorf("%s is reached through the link %s, and the seam manifest names real paths", paths[i], e.Path)
		}
	}

	return nil
}

func (m Manifest) checkPlacement(entries []Entry) error {
	placement := path.Join(m.Root, m.Placement)

	i := slices.IndexFunc(entries, m.isPlacement)
	if i < 0 {
		return fmt.Errorf("git doesn't list %s, the seam manifest's placement file", placement)
	}

	if entries[i].Mode == fs.ModeSymlink {
		return fmt.Errorf("%s, the seam manifest's placement file, is a link and has to be the file itself", placement)
	}

	return nil
}

// under reports a p below dir.
func under(p, dir string) bool { return strings.HasPrefix(p, dir+"/") }

// anyUnder reports an entry below dir, "." for the repository's top.
func anyUnder(entries []Entry, dir string) bool {
	return slices.ContainsFunc(entries, func(e Entry) bool { return dir == "." || under(e.Path, dir) })
}

func holdsValues(e Entry) bool {
	return slices.ContainsFunc(valuePatterns, func(pattern string) bool {
		matched, _ := path.Match(pattern, path.Base(e.Path))

		return matched
	})
}

func (m Manifest) isPlacement(e Entry) bool {
	return m.Placement != "" && e.Path == path.Join(m.Root, m.Placement)
}

func (m Manifest) isEnvironment(e Entry) bool {
	return slices.ContainsFunc(m.Environment, func(f File) bool { return e.Path == path.Join(m.Root, f.Path) })
}

// Staged is the entries that are copied: all but the environment files and what is in the adapter's directory.
func (m Manifest) Staged(entries []Entry, adapter string) []Entry {
	var staged []Entry

	for _, e := range entries {
		if !m.isEnvironment(e) && !under(e.Path, adapter) {
			staged = append(staged, e)
		}
	}

	return staged
}

// Packages is the import path of the package of each environment file's writer, each once, sorted.
func (m Manifest) Packages() []string {
	packages := make([]string, 0, len(m.Environment))
	for _, f := range m.Environment {
		packages = append(packages, packageOf(runtime.FuncForPC(reflect.ValueOf(f.Write).Pointer()).Name()))
	}

	slices.Sort(packages)

	return slices.Compact(packages)
}

// packageOf is the import path in a function's full name, "example.test/x/virga.environment", where the runtime escapes some characters.
func packageOf(function string) string {
	slash := strings.LastIndex(function, "/") + 1
	name, _, _ := strings.Cut(function[slash:], ".")
	pkg := function[:slash] + name

	unescaped, err := url.PathUnescape(pkg)
	if err == nil {
		pkg = unescaped
	}

	info, ok := debug.ReadBuildInfo()
	if pkg == "main" && ok {
		// The linker calls every binary's own package main.
		return info.Path
	}

	return pkg
}
