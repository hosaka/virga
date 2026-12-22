package layer

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
)

// Hasher hashes the code the running binary was built from.
type Hasher struct {
	dir      string // where go list runs, the working directory when ""
	goTool   string
	info     *debug.BuildInfo
	inSource bool   // it hashes with go list, else from info
	why      string // why it can't tell its code, "" when it can
}

// NewHasher decides how this binary's code is hashed: with go list when dir, the working directory when "", is inside its main module's source and a go tool is on the path, from its build info when it is a released binary, or not at all.
func NewHasher(dir string) *Hasher {
	info, _ := debug.ReadBuildInfo()
	goTool, _ := exec.LookPath("go")

	return newHasher(dir, info, goTool)
}

// newHasher is NewHasher with the build info and the go tool's path given, for tests.
func newHasher(dir string, info *debug.BuildInfo, goTool string) *Hasher {
	if info == nil {
		info = &debug.BuildInfo{}
	}

	h := &Hasher{dir: dir, goTool: goTool, info: info}

	mains, err := h.goList("-m", "-f", "{{.Path}}")

	switch {
	case err == nil && slices.Contains(strings.Fields(string(mains)), info.Main.Path):
		h.inSource = true
	case released(info):
	case err != nil && sourceAt(dir, info.Main.Path):
		h.why = sourceFailure(err)
	case strings.HasSuffix(info.Main.Version, "+dirty"):
		h.why = "it was built from a tree with changes that weren't committed"
	default:
		h.why = "it is a development build run outside its source"
	}

	return h
}

// sourceFailure is why go list, which failed with err, can't hash a binary's own source.
func sourceFailure(err error) string {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return "go list fails in its source: " + stderrOf(exit)
	}

	return "its source is here and no go tool is on the path"
}

// listedFields are the fields of go list's JSON that a package's input is made of.
const listedFields = "ImportPath,Dir,Standard,Module,GoFiles,CgoFiles,CFiles,CXXFiles,HFiles,SFiles,SysoFiles,EmbedFiles"

// Code is, for each list of roots, one input per package of local source, one per released module and one for the Go version, for those roots and everything they import. A binary that can't tell fails with ErrUnknownCode and the reason.
func (h *Hasher) Code(roots [][]string) ([][]Input, error) {
	if h.inSource {
		return h.listed(roots)
	}

	codes := make([][]Input, len(roots))

	for i := range codes {
		code, err := h.withoutSource()
		if err != nil {
			return nil, err
		}

		codes[i] = code
	}

	return codes, nil
}

// Tests is one input per package the running test binary is built from, its test package's test files included, built with its tags. A binary that isn't a test, or can't tell its code, fails.
func (h *Hasher) Tests() ([]Input, error) {
	pkg, ok := strings.CutSuffix(h.info.Path, ".test")
	if !ok {
		return nil, fmt.Errorf("this binary isn't a test, its main package is %q", h.info.Path)
	}

	if !h.inSource {
		return h.withoutSource()
	}

	packages, err := h.packages("-test", "-deps", "-tags", tagsOf(h.info), "-json="+listedFields+",ForTest", pkg)
	if err != nil {
		return nil, fmt.Errorf("go list -test %s: %w", pkg, err)
	}

	// The test's generated main package, whose files are in go's build cache.
	packages = slices.DeleteFunc(packages, func(p listedPackage) bool { return p.ImportPath == pkg+".test" })

	return inputsOf(packages)
}

// withoutSource is the code of a binary that doesn't hash its source: a released binary's, else ErrUnknownCode and the reason.
func (h *Hasher) withoutSource() ([]Input, error) {
	if h.why != "" {
		return nil, fmt.Errorf("%w: %s", ErrUnknownCode, h.why)
	}

	return h.fromBuildInfo(), nil
}

// fromBuildInfo is the code of a released binary: its main module, its dependencies and the Go version.
func (h *Hasher) fromBuildInfo() []Input {
	main := h.info.Main
	inputs := []Input{{Name: moduleName(main.Path, main.Version), Hash: main.Version}, goVersion()}

	for _, d := range h.info.Deps {
		inputs = append(inputs, Input{Name: moduleName(d.Path, d.Version), Hash: sumOf(d)})
	}

	return inputs
}

// listed is the code of each list of roots, as one run of go list over all of them gives it.
func (h *Hasher) listed(roots [][]string) ([][]Input, error) {
	all := slices.Concat(roots...)
	slices.Sort(all)
	all = slices.Compact(all)

	packages, err := h.packages(append([]string{"-deps", "-json=" + listedFields + ",Imports"}, all...)...)
	if err != nil {
		return nil, fmt.Errorf("go list %s: %w", strings.Join(all, " "), err)
	}

	codes := make([][]Input, len(roots))

	for i := range roots {
		codes[i], err = inputsOf(reachable(packages, roots[i]))
		if err != nil {
			return nil, err
		}
	}

	return codes, nil
}

// reachable is the packages roots name and everything they import, in the order of packages. An import that isn't one of packages, like C, is skipped.
func reachable(packages []listedPackage, roots []string) []listedPackage {
	imports := make(map[string][]string, len(packages))
	for _, p := range packages {
		imports[p.ImportPath] = p.Imports
	}

	reached := map[string]bool{}
	next := slices.Clone(roots)

	for len(next) > 0 {
		path := next[len(next)-1]
		next = next[:len(next)-1]

		of, listed := imports[path]
		if listed && !reached[path] {
			reached[path] = true
			next = append(next, of...)
		}
	}

	return slices.DeleteFunc(slices.Clone(packages), func(p listedPackage) bool { return !reached[p.ImportPath] })
}

// packages are what go list with args says of each package.
func (h *Hasher) packages(args ...string) ([]listedPackage, error) {
	out, err := h.goList(args...)
	if err != nil {
		return nil, err
	}

	var packages []listedPackage

	dec := json.NewDecoder(bytes.NewReader(out))

	for {
		var p listedPackage

		err := dec.Decode(&p)
		if errors.Is(err, io.EOF) {
			return packages, nil
		}

		if err != nil {
			return nil, err
		}

		packages = append(packages, p)
	}
}

// inputsOf is the Go version and the input of each package that isn't the standard library's, each once.
func inputsOf(packages []listedPackage) ([]Input, error) {
	inputs := []Input{goVersion()}

	for _, p := range packages {
		if p.Standard {
			continue
		}

		in, err := p.input()
		if err != nil {
			return nil, err
		}

		if !slices.Contains(inputs, in) {
			inputs = append(inputs, in)
		}
	}

	return inputs, nil
}

// goList runs go list with args in h.dir and gives what it prints.
func (h *Hasher) goList(args ...string) ([]byte, error) {
	if h.goTool == "" {
		return nil, exec.ErrNotFound
	}

	cmd := exec.Command(h.goTool, append([]string{"list"}, args...)...)
	cmd.Dir = h.dir

	out, err := cmd.Output()

	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return nil, fmt.Errorf("%w: %s", err, stderrOf(exit))
	}

	return out, err
}

// stderrOf is what a go command that failed printed on its standard error, trimmed.
func stderrOf(exit *exec.ExitError) string {
	return string(bytes.TrimSpace(exit.Stderr))
}

// listedPackage is what go list says of a package.
type listedPackage struct {
	ImportPath string
	Dir        string
	Standard   bool
	Module     *listedModule
	GoFiles    []string
	CgoFiles   []string
	CFiles     []string
	CXXFiles   []string
	HFiles     []string
	SFiles     []string
	SysoFiles  []string
	EmbedFiles []string
	Imports    []string // the import paths it imports, as go list resolved them
	ForTest    string   // the package whose test it is built for, "" outside go list -test
}

// listedModule is what go list says of a package's module.
type listedModule struct {
	Path    string
	Version string
	Sum     string
	Main    bool
	Replace *listedModule
}

// input is the tests of the test package p is, else the package's own when its source is local, else its module's.
func (p listedPackage) input() (Input, error) {
	tested := p.tested()
	if tested != "" {
		return p.files("the tests of " + tested)
	}

	m := p.Module
	if m == nil || m.Main || m.Replace != nil && m.Replace.Version == "" {
		return p.files("package " + p.ImportPath)
	}

	sum := m.Sum
	if m.Replace != nil {
		sum = m.Replace.Sum
	}

	name := moduleName(m.Path, m.Version)
	if sum == "" {
		return Input{}, fmt.Errorf("%s has no hash in go.sum", name)
	}

	return Input{Name: name, Hash: sum}, nil
}

// tested is the path of the test package p is, the tested package's variant for its tests or its external test package, "" for any other.
func (p listedPackage) tested() string {
	path, _, _ := strings.Cut(p.ImportPath, " [")
	if p.ForTest == "" || path != p.ForTest && path != p.ForTest+"_test" {
		return ""
	}

	return path
}

// files is the package's input of that name: the hash of its files in name order, each as its name, a zero byte and its content.
func (p listedPackage) files(name string) (Input, error) {
	names := slices.Concat(p.GoFiles, p.CgoFiles, p.CFiles, p.CXXFiles, p.HFiles, p.SFiles, p.SysoFiles, p.EmbedFiles)
	slices.Sort(names)

	sum := sha256.New()

	for _, name := range slices.Compact(names) {
		data, err := os.ReadFile(filepath.Join(p.Dir, name))
		if err != nil {
			return Input{}, fmt.Errorf("package %s: %w", p.ImportPath, err)
		}

		sum.Write([]byte(name))
		sum.Write([]byte{0})
		sum.Write(data)
	}

	return Input{Name: name, Hash: hex.EncodeToString(sum.Sum(nil))}, nil
}

// released reports whether info is of a released binary: its main module has a version that isn't (devel) and doesn't end in +dirty, and every dependency has a hash.
func released(info *debug.BuildInfo) bool {
	v := info.Main.Version
	if v == "" || v == "(devel)" || strings.HasSuffix(v, "+dirty") {
		return false
	}

	return !slices.ContainsFunc(info.Deps, func(d *debug.Module) bool { return sumOf(d) == "" })
}

// tagsOf is the build tags info was built with, comma-separated.
func tagsOf(info *debug.BuildInfo) string {
	for _, s := range info.Settings {
		if s.Key == "-tags" {
			return s.Value
		}
	}

	return ""
}

// sumOf is the hash go.sum has for d, its replacement's when it is replaced.
func sumOf(d *debug.Module) string {
	if d.Replace != nil {
		return d.Replace.Sum
	}

	return d.Sum
}

// sourceAt reports whether the go.mod of dir, or of the nearest directory above it that has one, declares the module path.
func sourceAt(dir, path string) bool {
	d, err := filepath.Abs(dir)
	if err != nil || path == "" {
		return false
	}

	for {
		data, err := os.ReadFile(filepath.Join(d, "go.mod"))
		if err == nil {
			return modulePath(data) == path
		}

		if filepath.Dir(d) == d {
			return false
		}

		d = filepath.Dir(d)
	}
}

// modulePath is the path the module directive of a go.mod declares.
func modulePath(gomod []byte) string {
	for line := range strings.Lines(string(gomod)) {
		f := strings.Fields(line)
		if len(f) > 1 && f[0] == "module" {
			return strings.Trim(f[1], "\"`")
		}
	}

	return ""
}

// moduleName is the name of a released module's input.
func moduleName(path, version string) string {
	return "module " + path + "@" + version
}

func goVersion() Input {
	return Input{Name: "the Go version", Hash: runtime.Version()}
}
