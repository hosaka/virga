package layerkey

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"
)

// devel is the build info of a development build of example.test/m.
var devel = &debug.BuildInfo{Main: debug.Module{Path: "example.test/m", Version: "(devel)"}}

// goTool is the go tool on the path. The test is skipped without one.
func goTool(t *testing.T) string {
	t.Helper()

	path, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go tool on the path")
	}

	return path
}

// tree writes the module example.test/m to a new directory and gives the directory. Package a imports b and embeds a/data.txt, a/a_test.go is a test and c is imported by nothing.
func tree(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()
	files := map[string]string{
		"go.mod":      "module example.test/m\n\ngo 1.26\n",
		"a/a.go":      "package a\n\nimport (\n\t_ \"embed\"\n\n\t_ \"example.test/m/b\"\n)\n\n//go:embed data.txt\nvar data string\n",
		"a/data.txt":  "data\n",
		"a/a_test.go": "package a\n",
		"b/b.go":      "package b\n",
		"c/c.go":      "package c\n",
	}

	for name, content := range files {
		write(t, filepath.Join(dir, name), content)
	}

	return dir
}

func write(t *testing.T, path, content string) {
	t.Helper()

	err := os.MkdirAll(filepath.Dir(path), 0o755)
	if err != nil {
		t.Fatal(err)
	}

	err = os.WriteFile(path, []byte(content), 0o644)
	if err != nil {
		t.Fatal(err)
	}
}

func appendTo(t *testing.T, path, content string) {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	write(t, path, string(data)+content)
}

// code is what h gives for roots, each input's hash by its name. A name given twice fails the test.
func code(t *testing.T, h *Hasher, roots ...string) map[string]string {
	t.Helper()

	inputs, err := h.Code([][]string{roots})
	if err != nil {
		t.Fatal(err)
	}

	hashes := map[string]string{}
	for _, in := range inputs[0] {
		_, ok := hashes[in.Name]
		if ok {
			t.Fatalf("%s is given twice in %v", in.Name, inputs)
		}

		hashes[in.Name] = in.Hash
	}

	return hashes
}

func TestCodeOfLocalPackages(t *testing.T) {
	dir := tree(t)

	// The build's CGO_ENABLED leaves this file out, the user's doesn't.
	write(t, filepath.Join(dir, "b/cgo.go"), "//go:build cgo\n\npackage b\n")
	t.Setenv("CGO_ENABLED", "1")

	info := &debug.BuildInfo{Main: devel.Main, Settings: []debug.BuildSetting{{Key: "CGO_ENABLED", Value: "0"}}}
	h := newHasher(dir, info, goTool(t))

	got := code(t, h, "example.test/m/a")

	b := sha256.Sum256([]byte("b.go\x00package b\n"))
	want := map[string]string{
		"package example.test/m/a": got["package example.test/m/a"],
		"package example.test/m/b": hex.EncodeToString(b[:]),
		"the Go version":           runtime.Version(),
	}

	if !maps.Equal(got, want) || len(got["package example.test/m/a"]) != 64 {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestCodeOfSeveralRootsRunsGoListOnce(t *testing.T) {
	dir := tree(t)
	log := filepath.Join(t.TempDir(), "args")
	logged := filepath.Join(t.TempDir(), "go")

	write(t, logged, "#!/bin/sh\necho \"$@\" >>'"+log+"'\nexec '"+goTool(t)+"' \"$@\"\n")

	err := os.Chmod(logged, 0o755)
	if err != nil {
		t.Fatal(err)
	}

	inputs, err := newHasher(dir, devel, logged).Code([][]string{{"example.test/m/a"}, {"example.test/m/b"}})
	if err != nil {
		t.Fatal(err)
	}

	args, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}

	runs := strings.Count(string(args), "-deps")
	if runs != 1 {
		t.Errorf("go list -deps ran %d times, want once:\n%s", runs, args)
	}

	named := func(i int, pkg string) bool {
		return slices.ContainsFunc(inputs[i], func(in Input) bool { return in.Name == "package "+pkg })
	}

	if !named(0, "example.test/m/a") || !named(0, "example.test/m/b") {
		t.Errorf("a's code = %v, want packages a and b", inputs[0])
	}

	if named(1, "example.test/m/a") || !named(1, "example.test/m/b") {
		t.Errorf("b's code = %v, want package b and not a", inputs[1])
	}
}

func TestCodeSeesAComment(t *testing.T) {
	dir := tree(t)
	h := newHasher(dir, devel, goTool(t))
	before := code(t, h, "example.test/m/a")

	appendTo(t, filepath.Join(dir, "b/b.go"), "// a comment\n")

	after := code(t, h, "example.test/m/a")
	if after["package example.test/m/b"] == before["package example.test/m/b"] {
		t.Errorf("b's hash stayed %s", before["package example.test/m/b"])
	}

	if after["package example.test/m/a"] != before["package example.test/m/a"] {
		t.Errorf("a's hash changed from %s to %s", before["package example.test/m/a"], after["package example.test/m/a"])
	}
}

func TestCodeIgnoresTests(t *testing.T) {
	dir := tree(t)
	h := newHasher(dir, devel, goTool(t))
	before := code(t, h, "example.test/m/a")

	appendTo(t, filepath.Join(dir, "a/a_test.go"), "\nvar tested = true\n")
	write(t, filepath.Join(dir, "a/b_test.go"), "package a\n")

	after := code(t, h, "example.test/m/a")
	if !maps.Equal(after, before) {
		t.Fatalf("got %v, want %v", after, before)
	}
}

func TestCodeSeesEmbeddedFiles(t *testing.T) {
	dir := tree(t)
	h := newHasher(dir, devel, goTool(t))
	before := code(t, h, "example.test/m/a")

	write(t, filepath.Join(dir, "a/data.txt"), "other data\n")

	after := code(t, h, "example.test/m/a")
	if after["package example.test/m/a"] == before["package example.test/m/a"] {
		t.Fatalf("a's hash stayed %s", before["package example.test/m/a"])
	}
}

func TestTestsOfAPackage(t *testing.T) {
	dir := tree(t)
	write(t, filepath.Join(dir, "p/p.go"), "package p\n")
	write(t, filepath.Join(dir, "p/p_test.go"), "//go:build virga\n\npackage p\n")
	write(t, filepath.Join(dir, "p/x_test.go"), "//go:build virga\n\npackage p_test\n")

	info := &debug.BuildInfo{Path: "example.test/m/p.test", Main: devel.Main, Settings: []debug.BuildSetting{{Key: "-tags", Value: "virga"}}}
	h := newHasher(dir, info, goTool(t))

	tests := func() map[string]string {
		t.Helper()

		inputs, err := h.Tests()
		if err != nil {
			t.Fatal(err)
		}

		hashes := map[string]string{}
		for _, in := range inputs {
			hashes[in.Name] = in.Hash
		}

		return hashes
	}

	const (
		internal = "the tests of example.test/m/p"
		external = "the tests of example.test/m/p_test"
	)

	// edited is what Tests gives after the edit of the file, which has to change only the input of that name.
	edited := func(before map[string]string, file, name string) map[string]string {
		t.Helper()

		appendTo(t, filepath.Join(dir, "p", file), "\nvar tested = true\n")

		after := tests()
		if after[name] == before[name] {
			t.Errorf("%s stayed %s after an edit to %s", name, before[name], file)
		}

		others := func(m map[string]string) map[string]string {
			m = maps.Clone(m)
			delete(m, name)

			return m
		}

		if !maps.Equal(others(after), others(before)) {
			t.Errorf("after an edit to %s, Tests() = %v, want only %s changed from %v", file, after, name, before)
		}

		return after
	}

	before := tests()

	_, hasInternal := before[internal]
	_, hasExternal := before[external]

	if !hasInternal || !hasExternal {
		t.Fatalf("Tests() = %v, want %s and %s", before, internal, external)
	}

	edited(edited(before, "p_test.go", internal), "x_test.go", external)

	_, err := newHasher(dir, devel, goTool(t)).Tests()
	if err == nil || !strings.Contains(err.Error(), "isn't a test") {
		t.Errorf("Tests() of a binary that isn't a test = %v, want an error that says it isn't a test", err)
	}
}

// syncSum is the version of golang.org/x/sync this repository requires, the hash go.sum has for it and its go.sum lines.
func syncSum(t *testing.T) (version, sum, lines string) {
	t.Helper()

	data, err := os.ReadFile("../../go.sum")
	if err != nil {
		t.Fatal(err)
	}

	for line := range strings.Lines(string(data)) {
		f := strings.Fields(line)
		if len(f) == 3 && f[0] == "golang.org/x/sync" && !strings.HasSuffix(f[1], "/go.mod") {
			version, sum = f[1], f[2]
		}
	}

	for line := range strings.Lines(string(data)) {
		if strings.HasPrefix(line, "golang.org/x/sync "+version+" ") || strings.HasPrefix(line, "golang.org/x/sync "+version+"/go.mod ") {
			lines += line
		}
	}

	if version == "" {
		t.Fatal("go.sum has no hash for golang.org/x/sync")
	}

	return version, sum, lines
}

func TestCodeOfAReleasedModule(t *testing.T) {
	t.Setenv("GOFLAGS", "-mod=mod")
	t.Setenv("GOPROXY", "off")

	version, sum, lines := syncSum(t)
	dir := tree(t)
	appendTo(t, filepath.Join(dir, "go.mod"), "\nrequire golang.org/x/sync "+version+"\n")
	write(t, filepath.Join(dir, "go.sum"), lines)
	write(t, filepath.Join(dir, "a/a.go"), "package a\n\nimport (\n\t_ \"embed\"\n\n\t_ \"golang.org/x/sync/errgroup\"\n\n\t_ \"example.test/m/b\"\n)\n\n//go:embed data.txt\nvar data string\n")

	got := code(t, newHasher(dir, devel, goTool(t)), "example.test/m/a")

	hash, ok := got["module golang.org/x/sync@"+version]
	if !ok || hash != sum {
		t.Errorf("module golang.org/x/sync@%s is %q, want %s, in %v", version, hash, sum, got)
	}

	_, ok = got["package golang.org/x/sync/errgroup"]
	if ok {
		t.Errorf("package golang.org/x/sync/errgroup is in %v", got)
	}
}

// treeImporting is tree with package a importing pkg too, for a go tool that sees nothing but the test's own files.
func treeImporting(t *testing.T, pkg string) string {
	t.Helper()

	t.Setenv("GOENV", "off")
	t.Setenv("GOFLAGS", "")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOWORK", "")
	t.Setenv("GOMODCACHE", t.TempDir())

	dir := tree(t)
	write(t, filepath.Join(dir, "a/import.go"), "package a\n\nimport _ \""+pkg+"\"\n")

	return dir
}

// library writes the module example.test/lib to dir.
func library(t *testing.T, dir string) {
	t.Helper()

	write(t, filepath.Join(dir, "go.mod"), "module example.test/lib\n\ngo 1.26\n")
	write(t, filepath.Join(dir, "lib.go"), "package lib\n")
}

// useWorkspace writes a go.work to dir that uses its module and the one in lib.
func useWorkspace(t *testing.T, dir, lib string) {
	t.Helper()

	write(t, filepath.Join(dir, "go.work"), "go 1.26\n\nuse (\n\t.\n\t"+lib+"\n)\n")
}

// vendorModule has the tree in dir require the module path at v1.0.0, vendors it and gives it sum in go.sum.
func vendorModule(t *testing.T, dir, path, sum string) {
	t.Helper()

	appendTo(t, filepath.Join(dir, "go.mod"), "\nrequire "+path+" v1.0.0\n")
	write(t, filepath.Join(dir, "go.sum"), path+" v1.0.0 "+sum+"\n"+path+" v1.0.0/go.mod h1:gomod\n")
	write(t, filepath.Join(dir, "vendor", path, "vendored.go"), "package vendored\n")
	write(t, filepath.Join(dir, "vendor/modules.txt"), "# "+path+" v1.0.0\n## explicit\n"+path+"\n")
}

// develWith is devel with deps.
func develWith(deps ...*debug.Module) *debug.BuildInfo {
	return &debug.BuildInfo{Main: devel.Main, Deps: deps}
}

func TestCodeInAWorkspace(t *testing.T) {
	dir, lib := treeImporting(t, "example.test/lib"), t.TempDir()
	library(t, lib)
	useWorkspace(t, dir, lib)

	h := newHasher(dir, develWith(&debug.Module{Path: "example.test/lib", Version: "(devel)"}), goTool(t))

	before, ok := code(t, h, "example.test/m/a")["package example.test/lib"]
	if !ok {
		t.Fatal("package example.test/lib isn't an input")
	}

	appendTo(t, filepath.Join(lib, "lib.go"), "// a comment\n")

	after := code(t, h, "example.test/m/a")["package example.test/lib"]
	if after == before {
		t.Fatalf("lib's hash stayed %s", before)
	}
}

func TestCodeOfABinaryBuiltOutsideItsWorkspace(t *testing.T) {
	dir := treeImporting(t, "example.test/lib")
	lib := filepath.Join(dir, "lib")

	library(t, lib)
	useWorkspace(t, dir, lib)
	vendorModule(t, dir, "example.test/lib", "h1:lib")

	info := develWith(&debug.Module{Path: "example.test/lib", Version: "v1.0.0", Sum: "h1:lib"})

	for _, from := range []string{dir, lib} {
		got := code(t, newHasher(from, info, goTool(t)), "example.test/m/a")

		_, local := got["package example.test/lib"]
		if got["module example.test/lib@v1.0.0"] != "h1:lib" || local {
			t.Errorf("from %s got %v, want module example.test/lib@v1.0.0 and no package example.test/lib", from, got)
		}
	}
}

func TestCodeOfABinaryBuiltInAWorkspaceItLeft(t *testing.T) {
	dir := treeImporting(t, "example.test/lib")
	info := develWith(&debug.Module{Path: "example.test/lib", Version: "(devel)"})

	_, err := newHasher(dir, info, goTool(t)).Code([][]string{{"example.test/m/a"}})
	if !errors.Is(err, ErrUnknownCode) || !strings.Contains(err.Error(), "built in a go.work workspace and runs outside it") {
		t.Fatalf("got %v, want %v saying it was built in a go.work workspace and runs outside it", err, ErrUnknownCode)
	}
}

func TestCodeOfAVendoredModule(t *testing.T) {
	dir := treeImporting(t, "example.test/dep")
	vendorModule(t, dir, "example.test/dep", "h1:dep")

	info := develWith(&debug.Module{Path: "example.test/dep", Version: "v1.0.0"})
	info.Path = "example.test/m/a.test"
	h := newHasher(dir, info, goTool(t))

	got := code(t, h, "example.test/m/a")
	if got["module example.test/dep@v1.0.0"] != "h1:dep" {
		t.Errorf("got %v, want module example.test/dep@v1.0.0 with h1:dep", got)
	}

	tests, err := h.Tests()
	if err != nil || !slices.Contains(tests, Input{Name: "module example.test/dep@v1.0.0", Hash: "h1:dep"}) {
		t.Errorf("Tests() = %v, %v, want module example.test/dep@v1.0.0 with h1:dep", tests, err)
	}

	appendTo(t, filepath.Join(dir, "go.mod"), "\nreplace example.test/dep v1.0.0 => example.test/fork v1.1.0\n")
	appendTo(t, filepath.Join(dir, "go.sum"), "example.test/fork v1.1.0 h1:fork\n")
	write(t, filepath.Join(dir, "vendor/modules.txt"), "# example.test/dep v1.0.0 => example.test/fork v1.1.0\n## explicit\nexample.test/dep\n")

	got = code(t, h, "example.test/m/a")
	if got["module example.test/dep@v1.0.0"] != "h1:fork" {
		t.Errorf("replaced by a fork, got %v, want module example.test/dep@v1.0.0 with h1:fork", got)
	}
}

func TestCodeOfAModuleReplacedByADirectory(t *testing.T) {
	dir, lib := treeImporting(t, "example.test/lib"), t.TempDir()
	library(t, lib)
	appendTo(t, filepath.Join(dir, "go.mod"), "\nrequire example.test/lib v1.0.0\n\nreplace example.test/lib => "+lib+"\n")

	info := develWith(&debug.Module{Path: "example.test/lib", Version: "v1.0.0", Replace: &debug.Module{Path: lib, Version: "(devel)"}})
	h := newHasher(dir, info, goTool(t))
	before := code(t, h, "example.test/m/a")

	appendTo(t, filepath.Join(lib, "lib.go"), "// a comment\n")

	after := code(t, h, "example.test/m/a")
	if after["package example.test/lib"] == before["package example.test/lib"] {
		t.Errorf("lib's hash stayed %q", before["package example.test/lib"])
	}

	for name := range after {
		if strings.HasPrefix(name, "module example.test/lib@") {
			t.Errorf("%s is in %v", name, after)
		}
	}
}

func TestCodeFromASubdirectory(t *testing.T) {
	dir := tree(t)

	got := code(t, newHasher(filepath.Join(dir, "a"), devel, goTool(t)), "example.test/m/a")
	want := code(t, newHasher(dir, devel, goTool(t)), "example.test/m/a")

	if !maps.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestCodeFailureNamesTheRoot(t *testing.T) {
	_, err := newHasher(tree(t), devel, goTool(t)).Code([][]string{{"example.test/m/nope"}})
	if err == nil || errors.Is(err, ErrUnknownCode) || !strings.Contains(err.Error(), "go list example.test/m/nope") {
		t.Fatalf("got %v, want an error of go list example.test/m/nope that isn't %v", err, ErrUnknownCode)
	}
}

func TestHasherGivesUpOnAGoToolThatHangs(t *testing.T) {
	deadline := listMainsDeadline
	listMainsDeadline = 100 * time.Millisecond

	t.Cleanup(func() { listMainsDeadline = deadline })

	hangs := filepath.Join(t.TempDir(), "go")
	write(t, hangs, "#!/bin/sh\nexec sleep 60\n")

	err := os.Chmod(hangs, 0o755)
	if err != nil {
		t.Fatal(err)
	}

	dir := tree(t)
	start := time.Now()

	_, err = newHasher(dir, devel, hangs).Code([][]string{{"example.test/m/a"}})
	if !errors.Is(err, ErrUnknownCode) || !strings.Contains(err.Error(), "go list gave no answer") {
		t.Errorf("got %v, want %v saying go list gave no answer", err, ErrUnknownCode)
	}

	took := time.Since(start)
	if took > time.Second {
		t.Errorf("it gave up after %s, want within a second", took)
	}

	info := &debug.BuildInfo{Main: debug.Module{Path: "example.test/m", Version: "v1.2.3"}}

	got := code(t, newHasher(dir, info, hangs), "example.test/m/a")
	if got["module example.test/m@v1.2.3"] != "v1.2.3" {
		t.Errorf("a released binary's code = %v, want module example.test/m@v1.2.3", got)
	}
}

func TestCodeOfAReleasedBinary(t *testing.T) {
	// Go gives a clean build of a commit without a tag the second one.
	for _, version := range []string{"v1.2.3", "v0.0.0-20261225135655-b624e8c99e6f"} {
		info := &debug.BuildInfo{
			Main: debug.Module{Path: "example.test/m", Version: version},
			Deps: []*debug.Module{{Path: "x", Version: "v1.0.0", Sum: "h1:x"}},
		}

		got := code(t, newHasher(t.TempDir(), info, goTool(t)), "anything")

		want := map[string]string{
			"module example.test/m@" + version: version,
			"module x@v1.0.0":                  "h1:x",
			"the Go version":                   runtime.Version(),
		}

		if !maps.Equal(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	}
}

func TestUnknownCode(t *testing.T) {
	tool := goTool(t)

	at := func(version string, deps ...*debug.Module) *debug.BuildInfo {
		return &debug.BuildInfo{Main: debug.Module{Path: "example.test/m", Version: version}, Deps: deps}
	}

	broken := tree(t)
	appendTo(t, filepath.Join(broken, "go.mod"), "\nrequire (\n")

	tests := []struct {
		name   string
		dir    string
		info   *debug.BuildInfo
		goTool string
		want   string
	}{
		{"outside its source", t.TempDir(), devel, tool, "outside its source"},
		{"dirty", t.TempDir(), at("v1.2.3+dirty"), tool, "weren't committed"},
		{"no go tool", tree(t), devel, filepath.Join(t.TempDir(), "go"), "no go tool"},
		{"go list fails in its source", broken, devel, tool, "go list fails in its source: go: errors parsing go.mod"},
		{"a dependency without a hash", t.TempDir(), at("v1.2.3", &debug.Module{Path: "x", Version: "v1.0.0"}), tool, "outside its source"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := newHasher(tt.dir, tt.info, tt.goTool).Code([][]string{{"example.test/m/a"}})
			if !errors.Is(err, ErrUnknownCode) || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("got %v, want %v saying %q", err, ErrUnknownCode, tt.want)
			}
		})
	}
}
