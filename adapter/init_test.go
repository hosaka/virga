package adapter_test

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"hosaka.cc/virga/adapter"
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
	for _, name := range []string{"go.mod", "go.sum", "main.go", "topology.yaml", "cluster_test.go"} {
		_, err = os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Error(err)
		}
	}

	ignored, err := os.ReadFile(filepath.Join(in, ".gitignore"))
	if err != nil || string(ignored) != "# virga\n*.img\n" {
		t.Fatalf(".gitignore = %q, %v, want install images ignored", ignored, err)
	}

	top, err := topology.Load(filepath.Join(dir, "topology.yaml"))
	if err != nil || top.Name != "lab-2" {
		t.Fatalf("Load(topology.yaml) = %+v, %v, want the name lab-2", top, err)
	}

	written, err := os.ReadFile(filepath.Join(dir, "topology.yaml"))
	if err != nil || bytes.Contains(written, []byte("release:")) {
		t.Fatalf("topology.yaml = %q, %v, want no release", written, err)
	}

	vet := exec.CommandContext(t.Context(), goTool, "vet", "-tags", "virga", ".")
	vet.Dir = dir

	out, err := vet.CombinedOutput()
	if err != nil {
		t.Fatalf("go vet: %v\n%s", err, out)
	}

	finds(t, in, dir)
	refusesTopology(t, dir)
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
