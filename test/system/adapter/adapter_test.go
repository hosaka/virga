//go:build system

package adapter

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"hosaka.cc/virga/internal/adapter"
	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/test/suite"
)

// noteSource is a module of the repository's own, whose package is a part of the key of clustered.
const noteSource = `// Package note is a module of this repository.
package note

import (
	"hosaka.cc/virga/test/hooked"
)

// Module takes part in every hook.
type Module struct{ hooked.Module }
`

// adapterTest is the repository a test's steps share, each working on what the ones before it left.
type adapterTest struct {
	name      string // the topology's and the environment's
	checkout  string // the Virga that virga/ is built with
	launcher  string // the path of the built cmd/virga
	repo      string
	builds    string // where the launcher builds the repository's virga/, "" until init
	incusConf string // the Incus client configuration that the commands get, "" for the user's
}

// newAdapterTest is an empty repository for the environment name.
func newAdapterTest(t *testing.T, name string) *adapterTest {
	t.Helper()

	tmp := t.TempDir()
	a := &adapterTest{
		name:     name,
		checkout: suite.Checkout(t),
		launcher: filepath.Join(tmp, "bin", "virga"),
		repo:     filepath.Join(tmp, "repo"),
	}

	err := errors.Join(os.Mkdir(filepath.Dir(a.launcher), 0o755), os.Mkdir(a.repo, 0o755))
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() {
		if a.builds == "" {
			return
		}

		err := os.RemoveAll(a.builds)
		if err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})

	return a
}

func TestAdapterInitAndTest(t *testing.T) {
	// The scenario's environment is the topology's.
	t.Setenv("VIRGA_ENV", "")

	// As on a first run, so virga test finds the setting.
	t.Setenv("VIRGA_SECUREBOOT", "")

	a := newAdapterTest(t, suite.Name(t))

	suite.RunSteps(t, []suite.Step{
		{Name: "build", Run: a.build},
		{Name: "init", Run: a.initRepo},
		{Name: "scenario", Run: a.scenario},
		{Name: "by hand", Run: a.byHand},
		{Name: "stale", Run: a.stale},
		{Name: "delete", Run: a.delete},
	})
}

func (a *adapterTest) build(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), "go", "build", "-o", a.launcher, "./cmd/virga")
	cmd.Dir = a.checkout
	cmd.Env = append(cmd.Environ(), "CGO_ENABLED=0")

	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go build ./cmd/virga: %v\n%s", err, out)
	}
}

// initRepo creates the repository's virga/ and adds the module note to it.
func (a *adapterTest) initRepo(t *testing.T) {
	code, stdout, stderr := a.virga(t, "init", "--virga", a.checkout, "--name", a.name)
	if code != 0 || stdout != "created virga/ with the topology "+a.name+" and one test. Use virga test to run it\n" {
		t.Fatalf("virga init = %d, %q, %q, want 0 with what it created", code, stdout, stderr)
	}

	ignored, err := os.ReadFile(filepath.Join(a.repo, ".gitignore"))
	if err != nil || string(ignored) != "# virga\n*.img\n" {
		t.Fatalf(".gitignore = %q, %v, want install images ignored", ignored, err)
	}

	a.buildDir(t)

	dir := filepath.Join(a.repo, "virga")

	err = errors.Join(os.Mkdir(filepath.Join(dir, "note"), 0o755), os.WriteFile(a.note(), []byte(noteSource), 0o644))
	if err != nil {
		t.Fatal(err)
	}

	main := filepath.Join(dir, "main.go")
	replaceOnce(t, main, `cluster.Module{}}`, `cluster.Module{}, note.Module{Module: hooked.Module{Label: "note"}}}`)
	replaceOnce(t, main, "\t\"hosaka.cc/virga/module\"\n", "\t\"hosaka.cc/virga/module\"\n\t\"hosaka.cc/virga/test/hooked\"\n\n\t\""+a.name+"/virga/note\"\n")
}

// buildDir builds the virga/ that virga init created, as the launcher does, and has the test's end delete the build.
func (a *adapterTest) buildDir(t *testing.T) {
	t.Helper()

	binary, err := adapter.Build(t.Context(), filepath.Join(a.repo, "virga"), adapter.CacheDir(), t.Output())
	if err != nil {
		t.Fatalf("building what virga init created: %v", err)
	}

	a.builds = filepath.Dir(binary)
}

func (a *adapterTest) scenario(t *testing.T) {
	code, stdout, stderr := a.virga(t, "test")
	if code != 0 || !strings.Contains(stdout, "--- PASS: TestClusterForms") {
		t.Fatalf("virga test = %d, want 0 with TestClusterForms passed, and on stderr\n%s", code, stderr)
	}
}

// byHand looks at what the scenario left, which stays the test's, then powers the cluster off by hand, which virga test replaces only with --replace.
func (a *adapterTest) byHand(t *testing.T) {
	code, stdout, stderr := a.virga(t, "env", "shell", "--", "true")
	if code != 0 {
		t.Fatalf("env shell -- true = %d, %q, %q, want 0", code, stdout, stderr)
	}

	a.requireUse(t, "go test TestClusterForms", true)

	code, stdout, stderr = a.virga(t, "cluster", "poweroff")
	if code != 0 {
		t.Fatalf("cluster poweroff = %d, %q, %q, want 0", code, stdout, stderr)
	}

	a.requireUse(t, "virga cluster poweroff", false)

	code, stdout, _ = a.virga(t, "test")
	if code != 1 || !strings.Contains(stdout, "environment "+a.name+" was last used by hand, by virga cluster poweroff at ") || !strings.Contains(stdout, "virga test --replace") || strings.Contains(stdout, "restored, key") {
		t.Fatalf("virga test after work by hand = %d, want 1 with the refusal and nothing restored", code)
	}

	a.requireUse(t, "virga cluster poweroff", false)

	code, stdout, _ = a.virga(t, "test", "--replace")
	if code != 0 || !strings.Contains(stdout, "--- PASS: TestClusterForms") {
		t.Fatalf("virga test --replace = %d, want 0 with TestClusterForms passed", code)
	}

	a.requireUse(t, "go test TestClusterForms", true)
}

// requireUse fails the test unless env show says that command used the environment last, a test's with test.
func (a *adapterTest) requireUse(t *testing.T, command string, test bool) {
	t.Helper()

	code, stdout, stderr := a.virga(t, "env", "show", "--format", "json")

	var shown struct {
		Use *env.Use `json:"use"`
	}

	err := json.Unmarshal([]byte(stdout), &shown)
	if code != 0 || err != nil || shown.Use == nil || shown.Use.Command != command || shown.Use.Test != test {
		t.Fatalf("env show = %d, %q, %v with the use %+v, want %s by a test %t", code, stderr, err, shown.Use, command, test)
	}
}

func (a *adapterTest) stale(t *testing.T) {
	list := []string{"env", "snapshot", "list", a.name, "--format", "json"}

	code, stdout, stderr := a.virga(t, list...)
	if code != 0 {
		t.Fatalf("env snapshot list = %d, %q, want 0", code, stderr)
	}

	states := suite.LayerStates(t, stdout)
	if len(states) != 3 || states[2].Layer != "clustered" || !states[2].Current {
		t.Fatalf("the layers are %+v, want three with clustered last and current", states)
	}

	suite.AppendLine(t, a.note(), "// an edit")

	code, stdout, stderr = a.virga(t, list...)
	if code != 0 {
		t.Fatalf("env snapshot list after an edit of note = %d, %q, want 0", code, stderr)
	}

	changed := "package " + a.name + "/virga/note changed"

	states = suite.LayerStates(t, stdout)
	if len(states) != 3 || !states[0].Current || !states[1].Current || states[2].Current || !slices.Contains(states[2].Changed, changed) {
		t.Fatalf("the layers are %+v, want empty and installed current, and clustered stale with the %s", states, changed)
	}
}

func (a *adapterTest) delete(t *testing.T) {
	pool := suite.Open(t, a.name).Settings.Pool

	code, stdout, stderr := a.virga(t, "env", "delete", a.name)
	if code != 0 {
		t.Fatalf("env delete = %d, %q, %q, want 0", code, stdout, stderr)
	}

	suite.RequireGone(t, a.name, pool)
}

// note is the path of the module note's source.
func (a *adapterTest) note() string {
	return filepath.Join(a.repo, "virga", "note", "note.go")
}

// virga runs the launcher in the repository, its output going to the test's as it comes, and returns the exit code, stdout and stderr.
func (a *adapterTest) virga(t *testing.T, args ...string) (int, string, string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	cmd := exec.CommandContext(t.Context(), a.launcher, args...)
	cmd.Dir = a.repo

	switch {
	case a.incusConf != "":
		cmd.Env = engine.ClientEnv(a.incusConf)
	case slices.Contains(args, "--cluster"):
		t.Fatal("--cluster would name a remote of the user's, set incusConf to a configuration of the test's own")
	}

	cmd.Stdout, cmd.Stderr = io.MultiWriter(&stdout, t.Output()), io.MultiWriter(&stderr, t.Output())

	err := cmd.Run()

	_, exited := errors.AsType[*exec.ExitError](err)
	if err != nil && !exited {
		t.Fatalf("virga %s: %v", strings.Join(args, " "), err)
	}

	return cmd.ProcessState.ExitCode(), stdout.String(), stderr.String()
}

// replaceOnce replaces before in the file at path, which has to hold it once, with after.
func replaceOnce(t *testing.T, path, before, after string) {
	t.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	if strings.Count(string(data), before) != 1 {
		t.Fatalf("%s doesn't have %q once:\n%s", path, before, data)
	}

	err = os.WriteFile(path, []byte(strings.Replace(string(data), before, after, 1)), 0o644)
	if err != nil {
		t.Fatal(err)
	}
}
