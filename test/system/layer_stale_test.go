//go:build system

package system

import (
	"errors"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/env"
	"hosaka.cc/virga/runtime"
)

// staleTest is the kept environment, which TestLayerStaleAndReused's steps share, each working on what the ones before it left.
type staleTest struct {
	onEnv

	source string            // the copy of the repository the keys are hashed from
	keys   map[string]string // each layer's key before the first edit
	state  []byte            // cluster/state.go of the copy before stale edits it
}

// TestLayerStaleAndReused edits a copy of the repository and checks which edits make a layer stale, and that a stale one is reused only when asked.
func TestLayerStaleAndReused(t *testing.T) {
	c := &staleTest{onEnv: kept(), source: copySource(t), keys: map[string]string{}}

	keptAt(t, cluster.Clustered)
	c.requireCode(t, 0, "env", "start")

	for _, s := range c.layers(t) {
		c.keys[s.Layer] = s.Key
	}

	runSteps(t, []step{
		{"stale", c.stale},
		{"reuse", c.reuse},
		{"tests", c.tests},
	})
}

func (c *staleTest) stale(t *testing.T) {
	path := filepath.Join(c.source, "cluster", "state.go")

	var err error

	c.state, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	appendLine(t, path, "// an edit")

	states := c.layers(t)
	if len(states) != 3 || !states[0].Current || !states[1].Current || states[2].Current || !slices.Contains(states[2].Changed, "package hosaka.cc/virga/cluster changed") {
		t.Fatalf("the layers are %+v, want empty and installed current, and clustered stale with the package hosaka.cc/virga/cluster changed", states)
	}

	before := projectConfig(t, c.name)

	code, stdout, stderr := c.virga(t, "env", "snapshot", "restore", "clustered")
	if code != 2 || !strings.Contains(stderr, "package hosaka.cc/virga/cluster") || !strings.Contains(stderr, "--reuse-stale") {
		t.Fatalf("env snapshot restore of a stale clustered = %d, %q, %q, want 2 naming the package and --reuse-stale", code, stdout, stderr)
	}

	c.requireMachines(t, api.Running)

	if !maps.Equal(projectConfig(t, c.name), before) {
		t.Fatalf("the refused restore changed the environment's keys")
	}
}

func (c *staleTest) reuse(t *testing.T) {
	code, stdout, stderr := c.virga(t, "env", "snapshot", "restore", "clustered", "--reuse-stale")
	if code != 0 || !hasLine(stdout, "layer clustered: stale, reused: package hosaka.cc/virga/cluster changed") {
		t.Fatalf("env snapshot restore clustered --reuse-stale = %d, %q, %q, want 0 saying what changed", code, stdout, stderr)
	}

	c.requireCode(t, 0, "env", "start")
	c.requireCode(t, 0, "cluster", "healthy")
}

func (c *staleTest) tests(t *testing.T) {
	err := os.WriteFile(filepath.Join(c.source, "cluster", "state.go"), c.state, 0o644)
	if err != nil {
		t.Fatal(err)
	}

	c.requireKeys(t, c.keys, "with cluster/state.go put back")

	appendLine(t, filepath.Join(c.source, "cluster", "bootstrap_test.go"), "// a comment")
	appendLine(t, filepath.Join(c.source, "test", "system", "layer_stale_test.go"), "// a comment")

	c.requireKeys(t, c.keys, "with a comment in two test files")
}

// TestLayerOutsideItsSource runs command lines outside the repository, where the binary can't tell its code, so no layer has a key.
func TestLayerOutsideItsSource(t *testing.T) {
	keptAt(t, cluster.Clustered)

	c := kept()

	t.Chdir(t.TempDir())

	states := c.layers(t)
	if len(states) != 3 || slices.ContainsFunc(states, func(s runtime.LayerState) bool {
		return s.Current || len(s.Changed) != 1 || !strings.Contains(s.Changed[0], "outside its source")
	}) {
		t.Fatalf("outside the source the layers are %+v, want three, none current, each saying only that it runs outside its source", states)
	}

	code, stdout, stderr := c.virga(t, "env", "snapshot", "restore", "clustered")
	if code != 2 || !strings.Contains(stderr, "--reuse-stale") || !strings.Contains(stderr, "source tree") || strings.Contains(stderr, "virga env rebuild") {
		t.Fatalf("env snapshot restore clustered outside the source = %d, %q, %q, want 2 naming --reuse-stale and the source tree, not virga env rebuild", code, stdout, stderr)
	}

	code, stdout, stderr = c.virga(t, "env", "rebuild", "clustered")
	if code != 2 || !strings.Contains(stderr, "source tree") || strings.Contains(stderr, "--reuse-stale") {
		t.Fatalf("env rebuild clustered outside the source = %d, %q, %q, want 2 naming the source tree and no flag", code, stdout, stderr)
	}

	// A pool that isn't there fails a create that gets as far as checking it.
	other := name(t)
	missing := other + "-missing"

	code, stdout, stderr = c.virga(t, "env", "create", other, "--layer", "installed", "--pool", missing)
	if code != 2 || !strings.Contains(stderr, "source tree") {
		t.Fatalf("env create outside the source = %d, %q, %q, want 2 naming the source tree before the pool is checked", code, stdout, stderr)
	}

	_, _, err := raw(t).GetProject(env.ProjectName(other))
	if !api.StatusErrorCheck(err, http.StatusNotFound) {
		t.Fatalf("the refused env create left a project: %v", err)
	}
}

// checkout is the root of the repository the test runs from.
func checkout(t *testing.T) string {
	t.Helper()

	top, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		t.Fatalf("the repository's root: %v", err)
	}

	return strings.TrimSpace(string(top))
}

// copySource copies the files git lists, but for the deleted ones, and the new ones it doesn't list yet to a temporary directory that becomes the test's working directory. The layers' keys are the checkout's at that time, and an edit in the checkout during the run changes none.
func copySource(t *testing.T) string {
	t.Helper()

	root := checkout(t)

	listed, err := exec.Command("git", "-C", root, "ls-files", "-z", "--cached", "--others", "--exclude-standard").Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}

	dir := t.TempDir()

	for _, file := range strings.Split(strings.TrimSuffix(string(listed), "\x00"), "\x00") {
		err := copyFile(filepath.Join(root, file), filepath.Join(dir, file))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("copying %s: %v", file, err)
		}
	}

	t.Chdir(dir)

	return dir
}

// copyFile copies the file from to the path to, with its mode, making the directories to needs.
func copyFile(from, to string) error {
	info, err := os.Stat(from)
	if err != nil {
		return err
	}

	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}

	err = os.MkdirAll(filepath.Dir(to), 0o755)
	if err != nil {
		return err
	}

	return os.WriteFile(to, data, info.Mode().Perm())
}

// appendLine appends line to the file at path, which has to exist.
func appendLine(t *testing.T, path, line string) {
	t.Helper()

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}

	_, err = f.WriteString(line + "\n")
	if err != nil {
		_ = f.Close()
		t.Fatal(err)
	}

	err = f.Close()
	if err != nil {
		t.Fatal(err)
	}
}
