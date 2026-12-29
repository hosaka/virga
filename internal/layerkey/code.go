package layerkey

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"time"
)

// listMainsDeadline bounds the go list that tells whether a binary is in its source, which reads no package.
var listMainsDeadline = 10 * time.Second

// Hasher hashes the Go code that the running binary was built from. It is the
// [Coder] that Virga uses. Make one with [NewHasher], which chooses one of
// three ways to work:
//
//   - In the source code of the binary, the Hasher runs go list and hashes the
//     files of each package. So an edit changes the hash before you commit it.
//   - A released binary takes the versions and the hashes of its modules from
//     its own build information.
//   - Any other binary can't tell what code it was built from. The methods of
//     its Hasher return an error that wraps [ErrUnknownCode].
type Hasher struct {
	dir         string // where go list runs, the working directory when ""
	goTool      string
	info        *debug.BuildInfo
	inSource    bool           // it hashes with go list, else from info
	mains       []listedModule // the main modules go list sees, when inSource
	noWorkspace bool           // go list ignores go.work
	why         string         // why it can't tell its code, "" when it can
}

// NewHasher returns the Hasher of the running binary. dir is the directory
// where the Hasher looks for the source code of the binary, and "" is the
// working directory. NewHasher always returns a Hasher. If the Hasher can't
// tell its code, its methods return the error.
//
// NewHasher runs go list -m in dir, for 10 seconds at most, and reads the build
// information of the binary. Then it chooses:
//
//   - If a go tool is on the path and dir is in the main module of the binary,
//     the Hasher hashes the source code with go list.
//   - Otherwise, if the main module of the binary has a released version and
//     the build information has a hash for every module that the binary depends
//     on, the Hasher uses the build information.
//   - Otherwise the Hasher can't tell its code. The cause can be a build from a
//     tree with changes that are not committed, a development build that runs
//     outside its source code, or a go list that fails.
//
// The Hasher treats a go.work file as the build did. If the binary was built
// without the workspace, go list runs without it too. If the binary was built
// in a workspace and one of the workspace's modules is not there now, the
// Hasher can't tell its code.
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

	mains, err := h.mainModules()
	own := indexOf(mains, info.Main.Path)

	switch {
	case own >= 0:
		h.followBuild(mains, mains[own])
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

// followBuild has h hash with go list as the build saw its modules: with the main modules mains, or with own, the binary's, alone when the build info has another of them at a released version. It sets why when the build had a main module that isn't there.
func (h *Hasher) followBuild(mains []listedModule, own listedModule) {
	h.mains = mains

	if slices.ContainsFunc(h.info.Deps, func(d *debug.Module) bool { return !builtAsMain(d) && indexOf(mains, d.Path) >= 0 }) {
		// Without the workspace go list sees only the module it runs in.
		h.noWorkspace, h.mains, h.dir = true, []listedModule{own}, own.Dir
	}

	if slices.ContainsFunc(h.info.Deps, func(d *debug.Module) bool { return builtAsMain(d) && indexOf(h.mains, d.Path) < 0 }) {
		h.why = "it was built in a go.work workspace and runs outside it"

		return
	}

	h.inSource = true
}

// builtAsMain reports whether the build had its dependency d as a main module of a workspace, not as a release or a directory that replaces one.
func builtAsMain(d *debug.Module) bool {
	return d.Version == "(devel)" && d.Replace == nil
}

// indexOf is the index of the module path in modules, -1 when it isn't there.
func indexOf(modules []listedModule, path string) int {
	return slices.IndexFunc(modules, func(m listedModule) bool { return m.Path == path })
}

// sourceFailure is why go list, which failed with err, can't hash a binary's own source.
func sourceFailure(err error) string {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, exec.ErrWaitDelay) {
		return fmt.Sprintf("go list gave no answer within %s", listMainsDeadline)
	}

	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return "go list fails in its source: " + stderrOf(exit)
	}

	return "its source is here and no go tool is on the path"
}

// listedFields are the fields of go list's JSON that a package's input is made of.
const listedFields = "ImportPath,Dir,Standard,Module,GoFiles,CgoFiles,CFiles,CXXFiles,HFiles,SFiles,SysoFiles,EmbedFiles"

// Code returns the inputs of the Go code of several layers, as [Coder] asks.
// Each element of roots has the import paths of the packages that build one
// layer, and the result has one list of inputs for each element, in the same
// order.
//
// In the source code of the binary, a list has one input for the Go version and
// one for each thing that the roots and everything that they import are made
// of. A package whose source is local has an input of its own, with the hash of
// its files. The packages of a released module share one input, with the hash
// that go.sum has for the module. The standard library has no input. Code runs
// go list once for all of roots.
//
// A released binary gives every list the same inputs, whatever the roots are:
// its main module, the Go version and each module that it depends on.
//
// If the binary can't tell what code it was built from, Code returns an error
// that wraps [ErrUnknownCode] and says why.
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

// Tests returns the inputs of the Go code of the running test binary. Virga
// makes the key of a named layer from them, so that the layer is stale when the
// code of the test changes.
//
// In the source code of the binary, the result has one input for the Go version
// and one for each thing that the test is built from, as [Hasher.Code] gives
// them for a layer. The package of the test, with its test files, has an input
// whose name starts with "the tests of". Tests runs go list with the build tags
// of the binary.
//
// Tests returns an error when the running binary isn't a test binary. If the
// binary can't tell what code it was built from, the error wraps
// [ErrUnknownCode] and says why.
func (h *Hasher) Tests() ([]Input, error) {
	pkg, ok := strings.CutSuffix(h.info.Path, ".test")
	if !ok {
		return nil, fmt.Errorf("this binary isn't a test, its main package is %q", h.info.Path)
	}

	if !h.inSource {
		return h.withoutSource()
	}

	packages, err := h.packages("-test", "-deps", "-tags", settingOf(h.info, "-tags"), "-json="+listedFields+",ForTest", pkg)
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

// packages are what go list with args says of each package, its module's hash taken from go.sum when go list gives none.
func (h *Hasher) packages(args ...string) ([]listedPackage, error) {
	out, err := h.goList(context.Background(), args...)
	if err != nil {
		return nil, err
	}

	sums, err := h.goSums()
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

		if p.Module != nil {
			p.Module.takeSum(sums)
		}

		packages = append(packages, p)
	}
}

// goSums are the module hashes in the go.sum of each main module, by "<path> <version>".
func (h *Hasher) goSums() (map[string]string, error) {
	sums := map[string]string{}

	for _, m := range h.mains {
		data, err := os.ReadFile(filepath.Join(m.Dir, "go.sum"))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}

		if err != nil {
			return nil, err
		}

		for line := range strings.Lines(string(data)) {
			f := strings.Fields(line)
			if len(f) == 3 && !strings.HasSuffix(f[1], "/go.mod") {
				sums[f[0]+" "+f[1]] = f[2]
			}
		}
	}

	return sums, nil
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

// mainModules are the path and directory of each main module go list sees, more than one in a workspace. It gives up after listMainsDeadline.
func (h *Hasher) mainModules() ([]listedModule, error) {
	ctx, cancel := context.WithTimeout(context.Background(), listMainsDeadline)
	defer cancel()

	out, err := h.goList(ctx, "-m", "-f", "{{.Path}}\t{{.Dir}}")
	if err != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}

	if err != nil {
		return nil, err
	}

	var mains []listedModule

	for line := range strings.Lines(string(out)) {
		path, dir, _ := strings.Cut(strings.TrimSuffix(line, "\n"), "\t")
		mains = append(mains, listedModule{Path: path, Dir: dir})
	}

	return mains, nil
}

// goList runs go list with args in h.dir, with the build's CGO_ENABLED, until ctx is done and gives what it prints.
func (h *Hasher) goList(ctx context.Context, args ...string) ([]byte, error) {
	if h.goTool == "" {
		return nil, exec.ErrNotFound
	}

	cmd := exec.CommandContext(ctx, h.goTool, append([]string{"list"}, args...)...)
	cmd.Dir = h.dir
	cmd.WaitDelay = time.Second // for a child that keeps the pipe open
	cmd.Env = cmd.Environ()

	cgo := settingOf(h.info, "CGO_ENABLED")
	if cgo != "" {
		cmd.Env = append(cmd.Env, "CGO_ENABLED="+cgo)
	}

	if h.noWorkspace {
		cmd.Env = append(cmd.Env, "GOWORK=off")
	}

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
	Dir     string
	Sum     string
	Main    bool
	Replace *listedModule
}

// takeSum sets the hash of m, its replacement's when it is replaced, from sums when go list gave none, as for a vendored module.
func (m *listedModule) takeSum(sums map[string]string) {
	if m.Replace != nil {
		m = m.Replace
	}

	if m.Sum == "" {
		m.Sum = sums[m.Path+" "+m.Version]
	}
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

// settingOf is the build setting key of info, "" without one.
func settingOf(info *debug.BuildInfo, key string) string {
	for _, s := range info.Settings {
		if s.Key == key {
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
