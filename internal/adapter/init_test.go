package adapter_test

import (
	"bytes"
	"errors"
	"go/format"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/adapter"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/topology"
)

// offline keeps the go tool from the network for the rest of the test.
func offline(t *testing.T) {
	t.Helper()

	t.Setenv("GOFLAGS", "-mod=mod")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOSUMDB", "off")
}

// checkout is the directory of the Virga checkout the test runs in.
func checkout(t *testing.T, goTool string) string {
	t.Helper()

	out, err := exec.CommandContext(t.Context(), goTool, "list", "-m", "-f", "{{.Dir}}").Output()
	if err != nil {
		t.Fatalf("go list -m: %v", err)
	}

	return strings.TrimSpace(string(out))
}

// TestInit needs the network until the module cache has the modules of the dependencies' own tests, which tidy reads.
func TestInit(t *testing.T) {
	goTool := goTool(t)
	source := checkout(t, goTool)

	in, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	// The checkout is given by a relative path with a space, as --virga may give it.
	t.Chdir(t.TempDir())

	err = os.Symlink(source, "a checkout")
	if err != nil {
		t.Fatal(err)
	}

	var stderr bytes.Buffer

	err = adapter.Init(t.Context(), adapter.InitOptions{In: in, Name: "lab-2", Replace: "a checkout", Stderr: &stderr})
	if err != nil {
		t.Fatalf("Init() = %v\n%s", err, &stderr)
	}

	dir := filepath.Join(in, "virga")

	created, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}

	var names []string
	for _, entry := range created {
		names = append(names, entry.Name())
	}

	listed := createdInHelp(t)
	if !slices.Equal(names, listed) {
		t.Errorf("Init created %q, and virga init --help lists %q", names, listed)
	}

	explains(t, filepath.Join(dir, "main.go"), "go mod tidy")
	explains(t, filepath.Join(dir, "topology.yaml"), "virga incusos media --help")

	ignored, err := os.ReadFile(filepath.Join(in, ".gitignore"))
	if err != nil || string(ignored) != "# virga\n*.img\n" {
		t.Fatalf(".gitignore = %q, %v, want install images ignored", ignored, err)
	}

	written, err := os.ReadFile(filepath.Join(dir, "topology.yaml"))
	if err != nil || bytes.Contains(written, []byte("release:")) {
		t.Fatalf("topology.yaml = %q, %v, want no release", written, err)
	}

	top, err := topology.Parse(written)
	if err != nil || top.Name != "lab-2" {
		t.Fatalf("Parse(topology.yaml) = %+v, %v, want the name lab-2", top, err)
	}

	// The test that the update's help shows, with the starter's imports.
	_, scenario, _ := strings.Cut(incusos.Update.Description(), "    func TestUpdate")
	scenario, _, _ = strings.Cut("func TestUpdate"+scenario, "\n\nc.Offer names")
	write(t, filepath.Join(dir, "update_test.go"), "//go:build virga\n\npackage main\n\nimport (\n\t\"testing\"\n\n\t\"hosaka.cc/virga/cluster\"\n\t\"hosaka.cc/virga/harness\"\n\t\"hosaka.cc/virga/incusos\"\n)\n\n"+scenario+"\n")

	vet := exec.CommandContext(t.Context(), goTool, "vet", "-tags", "virga", ".")
	vet.Dir = dir

	out, err := vet.CombinedOutput()
	if err != nil {
		t.Fatalf("go vet: %v\n%s", err, out)
	}

	finds(t, in, dir)
	refusesTopology(t, dir)
}

// TestInitWithATopologyAndModules needs the network as TestInit does.
func TestInitWithATopologyAndModules(t *testing.T) {
	goTool := goTool(t)
	in := t.TempDir()

	const document = "# mine\nname: home\nnodes:\n  - name: node-1\n"

	var stderr bytes.Buffer

	err := adapter.Init(t.Context(), adapter.InitOptions{In: in, Name: "home", Replace: checkout(t, goTool), Topology: []byte(document), Modules: []string{"linstor", "ovn"}, Stderr: &stderr})
	if err != nil {
		t.Fatalf("Init() = %v\n%s", err, &stderr)
	}

	dir := filepath.Join(in, "virga")

	written, err := os.ReadFile(filepath.Join(dir, "topology.yaml"))
	if err != nil || string(written) != document {
		t.Errorf("topology.yaml = %q, %v, want %q", written, err, document)
	}

	path := filepath.Join(dir, "main.go")
	explains(t, path, "Modules:  []module.Module{incusos.Module{}, cluster.Module{}, linstor.Module{}, ovn.Module{}},\n")

	written, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	formatted, err := format.Source(written)
	if err != nil || !bytes.Equal(formatted, written) {
		t.Errorf("main.go isn't as gofmt writes it, %v:\n%s", err, written)
	}

	vet := exec.CommandContext(t.Context(), goTool, "vet", "-tags", "virga", ".")
	vet.Dir = dir

	out, err := vet.CombinedOutput()
	if err != nil {
		t.Fatalf("go vet: %v\n%s", err, out)
	}
}

// createdInHelp are the files that virga init --help says it creates, sorted.
func createdInHelp(t *testing.T) []string {
	t.Helper()

	var stdout, stderr bytes.Buffer

	code := cli.Run(t.Context(), cli.Config{Modules: []module.Module{incusos.Module{}, cluster.Module{}}, Topology: topology.Reference()}, []string{"init", "--help"}, &stdout, &stderr)
	_, list, found := strings.Cut(stdout.String(), "It creates these files in virga/:\n")

	if code != 0 || !found {
		t.Fatalf("init --help = %d, %q, %q, want a list of the files it creates", code, &stdout, &stderr)
	}

	list, _, _ = strings.Cut(strings.TrimPrefix(list, "\n"), "\n\n")

	var names []string

	for line := range strings.Lines(list) {
		names = append(names, strings.Fields(line)[0])
	}

	slices.Sort(names)

	return names
}

// explains fails the test unless the file at path starts with a comment and has want in one.
func explains(t *testing.T, path, want string) {
	t.Helper()

	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	first, _, _ := strings.Cut(string(content), "\n")
	commented := strings.HasPrefix(first, "# ") || strings.HasPrefix(first, "// ")

	if !commented || strings.Contains(first, "virga is Virga") || !strings.Contains(string(content), want) {
		t.Errorf("%s starts with %q, want a comment that says what it is for, and %q in the file", path, first, want)
	}
}

// refusesTopology fails the test unless a mistake in dir's topology.yaml ends a command of dir's build with one line and exit code 2.
func refusesTopology(t *testing.T, dir string) {
	t.Helper()

	path := filepath.Join(dir, "topology.yaml")
	write(t, path, "name: lab-2\nnodes:\n  - name: node-1\n    hardware: PRIVATE\n")

	var stdout, stderr bytes.Buffer

	cmd := exec.CommandContext(t.Context(), build(t, dir, t.TempDir()), "--help")
	cmd.Env = append(os.Environ(), adapter.DirEnv+"="+dir)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	err := cmd.Run()
	want := "Error: " + path + ": topology: an unknown or repeated field or a wrong value at line 4\n"

	if cmd.ProcessState.ExitCode() != 2 || stdout.Len() != 0 || stderr.String() != want {
		t.Fatalf("--help with a mistake in topology.yaml = %v, stdout %q, stderr %q, want exit code 2 and %q", err, &stdout, &stderr, want)
	}
}

func TestInitRefusesADirectoryThatExists(t *testing.T) {
	goTool(t)

	in := t.TempDir()
	path := filepath.Join(in, "virga", "main.go")
	write(t, path, "mine")

	err := adapter.Init(t.Context(), adapter.InitOptions{In: in, Name: "lab", Version: "v0.1.0", Stderr: &bytes.Buffer{}})
	if !errors.Is(err, adapter.ErrExists) {
		t.Fatalf("Init() = %v, want ErrExists", err)
	}

	content, err := os.ReadFile(path)
	if err != nil || string(content) != "mine" {
		t.Fatalf("main.go holds %q, %v, want mine", content, err)
	}

	requireNone(t, filepath.Join(in, ".gitignore"))
}

// requireNone fails the test unless nothing is at path.
func requireNone(t *testing.T, path string) {
	t.Helper()

	_, err := os.Lstat(path)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Lstat(%s) = %v, want nothing there", path, err)
	}
}

func TestCheckSaysWhatInitRefuses(t *testing.T) {
	goTool(t)

	in := t.TempDir()
	good := adapter.InitOptions{In: in, Name: "lab", Version: "v0.1.0"}

	err := adapter.Check(good)
	if err != nil {
		t.Errorf("Check() = %v, want nothing to refuse", err)
	}

	badName, badReplace := good, good
	badName.Name, badReplace.Replace = "Lab", in

	taken := good
	taken.In = t.TempDir()
	write(t, filepath.Join(taken.In, "virga"), "a file")

	for want, o := range map[error]adapter.InitOptions{adapter.ErrName: badName, adapter.ErrNotCheckout: badReplace, adapter.ErrExists: taken} {
		err := adapter.Check(o)
		if !errors.Is(err, want) {
			t.Errorf("Check() = %v, want %v", err, want)
		}
	}

	t.Setenv("PATH", "")

	err = adapter.Check(good)
	if !errors.Is(err, adapter.ErrNoGo) {
		t.Errorf("Check() without a go tool = %v, want ErrNoGo", err)
	}

	requireNone(t, filepath.Join(in, "virga"))
}

func TestInitRemovesWhatItWroteWhenTidyFails(t *testing.T) {
	goTool(t)
	offline(t)

	in := t.TempDir()

	err := adapter.Init(t.Context(), adapter.InitOptions{In: in, Name: "lab", Version: "v0.0.0-nope", Stderr: &bytes.Buffer{}})
	if err == nil || !strings.Contains(err.Error(), "go mod tidy") {
		t.Fatalf("Init() = %v, want go mod tidy to fail", err)
	}

	requireNone(t, filepath.Join(in, "virga"))
	requireNone(t, filepath.Join(in, ".gitignore"))
}

func TestIgnoreImages(t *testing.T) {
	const added = "# virga\n*.img\n"

	for before, want := range map[string]string{
		"":                   added,
		"dist/\n":            "dist/\n" + added,
		"dist/":              "dist/\n" + added,
		"dist/\r\n":          "dist/\r\n" + added,
		"!*.img\n":           "!*.img\n" + added,
		"/disk.img\n":        "/disk.img\n" + added,
		"# *.img\n":          "# *.img\n" + added,
		"*.img\n":            "*.img\n",
		"*.img":              "*.img",
		"dist/\r\n*.img\r\n": "dist/\r\n*.img\r\n",
		"*.img  \ndist/\n":   "*.img  \ndist/\n",
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, ".gitignore")

		if before != "" {
			write(t, path, before)
		}

		err := adapter.IgnoreImages(dir)
		got, readErr := os.ReadFile(path)

		if err != nil || readErr != nil || string(got) != want {
			t.Errorf("a .gitignore of %q became %q, %v, %v, want %q", before, got, err, readErr, want)
		}
	}
}

func TestIgnoreImagesKeepsTheFilesMode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".gitignore")
	write(t, path, "dist/\n")

	err := os.Chmod(path, 0o600)
	if err != nil {
		t.Fatal(err)
	}

	err = adapter.IgnoreImages(dir)
	info, statErr := os.Stat(path)

	if err != nil || statErr != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("ignoreImages() = %v, then the mode is %v, %v, want 0600", err, info.Mode(), statErr)
	}
}

func TestIgnoreImagesFailsOnADirectory(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, ".gitignore", "a"), "")

	err := adapter.IgnoreImages(dir)
	if err == nil || !strings.Contains(err.Error(), ".gitignore") {
		t.Fatalf("ignoreImages() of a directory = %v, want an error that names it", err)
	}
}
