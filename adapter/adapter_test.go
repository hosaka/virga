package adapter_test

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"hosaka.cc/virga/adapter"
)

// ownGoMod is the go.mod of a Virga checkout.
const ownGoMod = "module " + adapter.Own + "\n\ngo 1.26\n"

// repo writes the module example.test/repo/virga, which prints one, to repo/virga in a new directory and gives the module's directory.
func repo(t *testing.T) string {
	t.Helper()

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(root, "repo", "virga")
	write(t, filepath.Join(dir, "go.mod"), "module example.test/repo/virga\n\ngo 1.26\n")
	prints(t, dir, "one")

	return dir
}

// prints makes the module in dir print text.
func prints(t *testing.T, dir, text string) {
	t.Helper()

	write(t, filepath.Join(dir, "main.go"), "package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Println(\""+text+"\") }\n")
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

// goTool is the go tool on the path. The test is skipped without one.
func goTool(t *testing.T) string {
	t.Helper()

	path, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go tool on the path")
	}

	return path
}

// build is the path of dir's build in cache.
func build(t *testing.T, dir, cache string) string {
	t.Helper()

	var stderr bytes.Buffer

	binary, err := adapter.Build(t.Context(), dir, cache, &stderr)
	if err != nil {
		t.Fatalf("Build(%s) = %v\n%s", dir, err, &stderr)
	}

	return binary
}

// finds fails the test unless Find gives want from the directory from, or finds nothing when want is "".
func finds(t *testing.T, from, want string) {
	t.Helper()

	dir, found := adapter.Find(from)
	if dir != want || found != (want != "") {
		t.Errorf("Find(%s) = %q, %t, want %q", from, dir, found, want)
	}
}

func TestFind(t *testing.T) {
	dir := repo(t)
	root := filepath.Dir(dir)
	modules := filepath.Join(root, "tofu", "modules")
	link := filepath.Join(t.TempDir(), "link")

	err := errors.Join(os.MkdirAll(modules, 0o755), os.Symlink(modules, link))
	if err != nil {
		t.Fatal(err)
	}

	finds(t, modules, dir)
	finds(t, link, dir)
	finds(t, dir, dir)
	finds(t, filepath.Join(root, "gone"), dir)
	finds(t, filepath.Dir(root), "")
}

func TestFindPassesOverVirgasOwnCheckout(t *testing.T) {
	dir := repo(t)
	checkout := filepath.Join(filepath.Dir(dir), "work", "virga")
	write(t, filepath.Join(checkout, "go.mod"), ownGoMod)
	finds(t, filepath.Join(checkout, "cli"), dir)

	alone := filepath.Join(t.TempDir(), "virga")
	write(t, filepath.Join(alone, "go.mod"), "module \""+adapter.Own+"\"\n")
	finds(t, filepath.Join(alone, "cli"), "")
}

func TestFindPassesOverADirectoryWithNoGoMod(t *testing.T) {
	dir := repo(t)
	work := filepath.Join(filepath.Dir(dir), "work")

	err := os.MkdirAll(filepath.Join(work, "virga"), 0o755)
	if err != nil {
		t.Fatal(err)
	}

	finds(t, work, dir)

	bin := filepath.Join(filepath.Dir(dir), "bin")
	write(t, filepath.Join(bin, "virga"), "a file")
	finds(t, bin, dir)
}

func TestFindPassesOverADirectoryItCantSearch(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can search every directory")
	}

	dir := repo(t)
	closed := filepath.Join(filepath.Dir(dir), "work", "virga")
	write(t, filepath.Join(closed, "go.mod"), "module example.test/closed\n")

	err := os.Chmod(closed, 0)
	if err != nil {
		t.Fatal(err)
	}

	// The test's directory can't be removed with it closed.
	t.Cleanup(func() { _ = os.Chmod(closed, 0o700) })

	finds(t, filepath.Dir(closed), dir)
}

func TestFindTakesAGoModItCantRead(t *testing.T) {
	dir := filepath.Join(filepath.Dir(repo(t)), "work", "virga")

	// Reading a directory fails for root too.
	err := os.MkdirAll(filepath.Join(dir, "go.mod"), 0o755)
	if err != nil {
		t.Fatal(err)
	}

	finds(t, filepath.Dir(dir), dir)
}

func TestBuild(t *testing.T) {
	goTool(t)

	dir, cache := repo(t), t.TempDir()
	binary := build(t, dir, cache)

	path := regexp.MustCompile("^" + regexp.QuoteMeta(filepath.Join(cache, "virga", "builds")) + "/[0-9a-f]{16}/virga$")
	if !path.MatchString(binary) {
		t.Fatalf("Build() = %s, want a path that matches %s", binary, path)
	}

	runs := func(want string) {
		t.Helper()

		out, err := exec.CommandContext(t.Context(), binary).CombinedOutput()
		if err != nil || string(out) != want+"\n" {
			t.Fatalf("the build prints %q, %v, want %s", out, err, want)
		}

		for _, private := range []string{filepath.Dir(binary), binary} {
			info, err := os.Stat(private)
			if err != nil {
				t.Fatal(err)
			}

			if info.Mode().Perm() != 0o700 {
				t.Fatalf("%s has mode %s, want 0700", private, info.Mode())
			}
		}
	}

	runs("one")

	err := os.Chmod(filepath.Dir(binary), 0o755)
	if err != nil {
		t.Fatal(err)
	}

	prints(t, dir, "two")

	again := build(t, dir, cache)
	if again != binary {
		t.Fatalf("Build() after an edit = %s, want %s again", again, binary)
	}

	runs("two")
}

func TestBuildOfTwoDirectories(t *testing.T) {
	goTool(t)

	dir, cache := repo(t), t.TempDir()
	binary := build(t, dir, cache)

	other := build(t, repo(t), cache)
	if other == binary {
		t.Errorf("Build() of two directories = %s twice, want two paths", binary)
	}

	link := filepath.Join(t.TempDir(), "virga")

	err := os.Symlink(dir, link)
	if err != nil {
		t.Fatal(err)
	}

	linked := build(t, link, cache)
	if linked != binary {
		t.Errorf("Build() through a symlink = %s, want %s", linked, binary)
	}
}

func TestBuildWorksInItsOwnDirectory(t *testing.T) {
	goTool(t)

	dir, cache := repo(t), t.TempDir()
	work := filepath.Join(filepath.Dir(build(t, dir, cache)), "go-build")

	// What a build that was interrupted leaves.
	write(t, filepath.Join(work+"1", "b001", "_pkg_.a"), "")

	// The go tool prints its work directory.
	t.Setenv("GOFLAGS", "-x")

	var stderr bytes.Buffer

	_, err := adapter.Build(t.Context(), dir, cache, &stderr)
	if err != nil || !strings.Contains(stderr.String(), "WORK="+work) {
		t.Fatalf("Build() = %v with stderr\n%s\nwant nil and the work directory %s*", err, &stderr, work)
	}

	left, err := filepath.Glob(work + "*")
	if err != nil || len(left) != 0 {
		t.Fatalf("work directories after a build = %q, %v, want none", left, err)
	}
}

func TestBuildFailsWithGosErrors(t *testing.T) {
	goTool(t)

	dir, cache := repo(t), t.TempDir()
	build(t, dir, cache)
	write(t, filepath.Join(dir, "main.go"), "package main\n\nfunc main() { nope() }\n")

	var stderr bytes.Buffer

	binary, err := adapter.Build(t.Context(), dir, cache, &stderr)
	if binary != "" || err == nil || !strings.Contains(stderr.String(), "\n./main.go:") {
		t.Fatalf("Build() of what doesn't compile = %q, %v with stderr\n%s\nwant an error and a line of ./main.go", binary, err, &stderr)
	}
}

func TestBuildWithoutTheGoTool(t *testing.T) {
	dir, cache := repo(t), t.TempDir()
	t.Setenv("PATH", "")

	binary, err := adapter.Build(t.Context(), dir, cache, os.Stderr)
	if binary != "" || !errors.Is(err, adapter.ErrNoGo) {
		t.Fatalf("Build() with an empty PATH = %q, %v, want ErrNoGo", binary, err)
	}

	_, err = os.Stat(filepath.Join(cache, "virga"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Stat of the cache's virga after a refused build = %v, want ErrNotExist", err)
	}
}

func TestBuildsDontOverlap(t *testing.T) {
	// A go tool that fails while another of it runs.
	bin := t.TempDir()
	running := filepath.Join(bin, "running")
	script := "#!/bin/sh\nmkdir '" + running + "' && sleep 0.2 && '" + goTool(t) + "' \"$@\" && rmdir '" + running + "'\n"

	err := os.WriteFile(filepath.Join(bin, "go"), []byte(script), 0o700)
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", bin+string(filepath.ListSeparator)+os.Getenv("PATH"))

	dir, cache := repo(t), t.TempDir()
	built := make(chan error, 2)

	for range cap(built) {
		go func() {
			_, err := adapter.Build(t.Context(), dir, cache, t.Output())
			built <- err
		}()
	}

	for range cap(built) {
		err := <-built
		if err != nil {
			t.Errorf("Build() while another builds = %v", err)
		}
	}
}
