package adapter_test

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"hosaka.cc/virga/internal/adapter"
	"hosaka.cc/virga/internal/fake"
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

// scenarios is repo's module with scenarios that print their environment and fail on FAIL_IT, ready for go test.
func scenarios(t *testing.T) string {
	t.Helper()
	goTool(t)
	t.Setenv("GOPROXY", "off")

	dir := repo(t)
	write(t, filepath.Join(dir, "scenario_test.go"), `//go:build virga

package main

import (
	"fmt"
	"os"
	"testing"
)

func TestScenario(t *testing.T) {
	fmt.Printf("reuse=%s\ncgo=%s\nreplace=%s\n", os.Getenv("VIRGA_REUSE_STALE"), os.Getenv("CGO_ENABLED"), os.Getenv("VIRGA_REPLACE"))
}

func TestFails(t *testing.T) {
	if os.Getenv("FAIL_IT") != "" {
		t.Fatal("FAIL_IT is set")
	}
}
`)

	return dir
}

// runTest is the exit code and stdout of the scenarios of dir.
func runTest(t *testing.T, dir string, o adapter.TestOptions) (int, string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	o.Stdout, o.Stderr = &stdout, &stderr

	code, err := adapter.Test(t.Context(), dir, o)
	if err != nil {
		t.Fatalf("Test(%v) = %v\n%s", o.Args, err, &stderr)
	}

	return code, stdout.String()
}

func TestTestRunsTheScenarios(t *testing.T) {
	dir := scenarios(t)
	t.Setenv("VIRGA_REUSE_STALE", "")
	t.Setenv("VIRGA_REPLACE", "")
	t.Setenv("CGO_ENABLED", "1")
	t.Setenv("FAIL_IT", "")
	write(t, filepath.Join(dir, "sub", "sub_test.go"), `//go:build virga

package sub

import (
	"testing"
)

func TestInSub(t *testing.T) {}
`)

	code, stdout := runTest(t, dir, adapter.TestOptions{})
	if code != 0 || !strings.Contains(stdout, "--- PASS: TestScenario") || !strings.Contains(stdout, "reuse=\ncgo=0\nreplace=\n") {
		t.Errorf("Test() = %d with stdout\n%s\nwant 0, TestScenario passing, reuse= and replace= empty and cgo=0", code, stdout)
	}

	code, stdout = runTest(t, dir, adapter.TestOptions{ReuseStale: true})
	if code != 0 || !strings.Contains(stdout, "reuse=1\n") {
		t.Errorf("Test() with ReuseStale = %d with stdout\n%s\nwant 0 and reuse=1", code, stdout)
	}

	code, stdout = runTest(t, dir, adapter.TestOptions{Replace: true})
	if code != 0 || !strings.Contains(stdout, "reuse=\ncgo=0\nreplace=1\n") {
		t.Errorf("Test() with Replace = %d with stdout\n%s\nwant 0 and replace=1 alone", code, stdout)
	}

	code, stdout = runTest(t, dir, adapter.TestOptions{Args: []string{"-run", "TestNone"}})
	if code != 0 || strings.Contains(stdout, "TestScenario") {
		t.Errorf("Test() with -run TestNone = %d with stdout\n%s\nwant 0 and no TestScenario", code, stdout)
	}

	code, stdout = runTest(t, dir, adapter.TestOptions{Args: []string{"-args", "x"}})
	if code != 0 || !strings.Contains(stdout, "--- PASS: TestScenario") || !strings.Contains(stdout, "--- PASS: TestInSub") {
		t.Errorf("Test() with -args x = %d with stdout\n%s\nwant 0 and the scenarios of both packages", code, stdout)
	}

	t.Setenv("FAIL_IT", "1")

	code, stdout = runTest(t, dir, adapter.TestOptions{})
	if code != 1 {
		t.Errorf("Test() with a failing scenario = %d with stdout\n%s\nwant 1", code, stdout)
	}
}

func TestTestWithoutTheTagRunsNothing(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), goTool(t), "test", "-count=1", "-v", "./...")
	cmd.Dir = scenarios(t)

	out, err := cmd.CombinedOutput()
	if err != nil || strings.Contains(string(out), "TestScenario") {
		t.Errorf("go test without the tag = %v with output\n%s\nwant nil and no TestScenario", err, out)
	}
}

func TestTestInterrupted(t *testing.T) {
	dir := scenarios(t)
	write(t, filepath.Join(dir, "sleeps_test.go"), `//go:build virga

package main

import (
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"testing"
	"time"
)

func TestSleeps(t *testing.T) {
	file, takes := os.Getenv("PID_FILE"), os.Getenv("ENDS_AFTER")
	interrupted := make(chan os.Signal, 1)

	if takes != "" {
		signal.Notify(interrupted, os.Interrupt)
	}

	// Renamed into place, so the file is never read half written.
	err := os.WriteFile(file+".new", []byte(strconv.Itoa(os.Getpid())), 0o600)
	if err == nil {
		err = os.Rename(file+".new", file)
	}

	if err != nil {
		t.Fatal(err)
	}

	select {
	case <-interrupted:
	case <-time.After(time.Minute):
	}

	d, err := time.ParseDuration(takes)
	if err != nil {
		t.Fatal(err)
	}

	time.Sleep(d)
	fmt.Println("the last line")
}
`)

	for _, tc := range []struct {
		name  string
		takes string        // the time the scenario takes to end once interrupted, "" for one the interrupt ends at once
		grace time.Duration // 0 for Test's own
		ends  bool          // the scenario gets to its last line
	}{
		{"at once", "", 0, false},
		{"after 2s", "2s", 0, true},
		{"after more than the grace", "1m", 500 * time.Millisecond, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.grace != 0 {
				adapter.SetTestGrace(t, tc.grace)
			}

			file := filepath.Join(t.TempDir(), "pid")
			t.Setenv("PID_FILE", file)
			t.Setenv("ENDS_AFTER", tc.takes)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			done := make(chan error, 1)

			var stdout bytes.Buffer

			go func() {
				_, err := adapter.Test(ctx, dir, adapter.TestOptions{Args: []string{"-run", "TestSleeps"}, Stdout: &stdout, Stderr: &stdout})
				done <- err
			}()

			var (
				content []byte
				err     error
			)

			for content, err = os.ReadFile(file); err != nil; content, err = os.ReadFile(file) {
				select {
				case err = <-done:
					t.Fatalf("Test() = %v before the scenario started\n%s", err, &stdout)
				case <-time.After(10 * time.Millisecond):
				}
			}

			pid, err := strconv.Atoi(string(content))
			if err != nil {
				t.Fatal(err)
			}

			cancel()

			begin := time.Now()

			err = <-done
			if !errors.Is(err, context.Canceled) || time.Since(begin) > 30*time.Second {
				t.Errorf("Test() = %v %s after its context ended, want context.Canceled within 30s", err, time.Since(begin))
			}

			if strings.Contains(stdout.String(), "the last line") != tc.ends {
				t.Errorf("the interrupted scenario printed\n%s\nwant its last line there: %t", &stdout, tc.ends)
			}

			// A killed process that nobody waits for takes a moment to end.
			for deadline := time.Now().Add(5 * time.Second); fake.Runs(pid); time.Sleep(10 * time.Millisecond) {
				if time.Now().After(deadline) {
					_ = syscall.Kill(pid, syscall.SIGKILL)

					t.Fatalf("the scenario's process %d still runs 5s after Test()", pid)
				}
			}
		})
	}
}
