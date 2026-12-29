//go:build system

package restore

import (
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/test/suite"
)

// staleTest is the kept environment, which TestLayerStaleAndReused's steps share, each working on what the ones before it left.
type staleTest struct {
	suite.OnEnv

	source string            // the copy of the repository the keys are hashed from
	keys   map[string]string // each layer's key before the first edit
	state  []byte            // cluster/state.go of the copy before stale edits it
}

// TestLayerStaleAndReused edits a copy of the repository and checks which edits make a layer stale, and that a stale one is reused only when asked.
func TestLayerStaleAndReused(t *testing.T) {
	source := suite.CopySource(t)
	suite.KeptAt(t, cluster.Clustered)

	c := &staleTest{OnEnv: suite.Kept(t), source: source, keys: map[string]string{}}
	c.RequireCode(t, 0, "env", "start")

	for _, s := range c.Layers(t) {
		c.keys[s.Layer] = s.Key
	}

	suite.RunSteps(t, []suite.Step{
		{Name: "stale", Run: c.stale},
		{Name: "reuse", Run: c.reuse},
		{Name: "tests", Run: c.tests},
	})
}

func (c *staleTest) stale(t *testing.T) {
	path := filepath.Join(c.source, "cluster", "state.go")

	var err error

	c.state, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	suite.AppendLine(t, path, "// an edit")

	states := c.Layers(t)
	if len(states) != 3 || !states[0].Current || !states[1].Current || states[2].Current || !slices.Contains(states[2].Changed, "package hosaka.cc/virga/cluster changed") {
		t.Fatalf("the layers are %+v, want empty and installed current, and clustered stale with the package hosaka.cc/virga/cluster changed", states)
	}

	before := suite.ProjectConfig(t, c.Name)

	code, stdout, stderr := c.Virga(t, "env", "snapshot", "restore", "clustered")
	if code != 2 || !strings.Contains(stderr, "package hosaka.cc/virga/cluster") || !strings.Contains(stderr, "--reuse-stale") {
		t.Fatalf("env snapshot restore of a stale clustered = %d, %q, %q, want 2 naming the package and --reuse-stale", code, stdout, stderr)
	}

	c.RequireMachines(t, api.Running)

	if !maps.Equal(suite.ProjectConfig(t, c.Name), before) {
		t.Fatalf("the refused restore changed the environment's keys")
	}
}

func (c *staleTest) reuse(t *testing.T) {
	code, stdout, stderr := c.Virga(t, "env", "snapshot", "restore", "clustered", "--reuse-stale")
	if code != 0 || !suite.HasLine(stdout, "layer clustered: stale, reused: package hosaka.cc/virga/cluster changed") {
		t.Fatalf("env snapshot restore clustered --reuse-stale = %d, %q, %q, want 0 saying what changed", code, stdout, stderr)
	}

	c.RequireCode(t, 0, "env", "start")
	c.RequireCode(t, 0, "cluster", "healthy")
}

func (c *staleTest) tests(t *testing.T) {
	err := os.WriteFile(filepath.Join(c.source, "cluster", "state.go"), c.state, 0o644)
	if err != nil {
		t.Fatal(err)
	}

	c.RequireKeys(t, c.keys, "with cluster/state.go put back")

	suite.AppendLine(t, filepath.Join(c.source, "cluster", "bootstrap_test.go"), "// a comment")
	suite.AppendLine(t, filepath.Join(c.source, "test", "system", "layer", "restore", "stale_test.go"), "// a comment")

	c.RequireKeys(t, c.keys, "with a comment in two test files")
}

// TestLayerOutsideItsSource runs command lines outside the repository, where the binary can't tell its code, so no layer has a key.
func TestLayerOutsideItsSource(t *testing.T) {
	suite.KeptAt(t, cluster.Clustered)

	c := suite.Kept(t)

	t.Chdir(t.TempDir())

	states := c.Layers(t)
	if len(states) != 3 || slices.ContainsFunc(states, func(s engine.LayerState) bool {
		return s.Current || len(s.Changed) != 1 || !strings.Contains(s.Changed[0], "outside its source")
	}) {
		t.Fatalf("outside the source the layers are %+v, want three, none current, each saying only that it runs outside its source", states)
	}

	code, stdout, stderr := c.Virga(t, "env", "snapshot", "restore", "clustered")
	if code != 2 || !strings.Contains(stderr, "--reuse-stale") || !strings.Contains(stderr, "source code") || strings.Contains(stderr, "virga env rebuild") {
		t.Fatalf("env snapshot restore clustered outside the source = %d, %q, %q, want 2 naming --reuse-stale and the source code, not virga env rebuild", code, stdout, stderr)
	}

	code, stdout, stderr = c.Virga(t, "env", "rebuild", "clustered")
	if code != 2 || !strings.Contains(stderr, "source code") || strings.Contains(stderr, "--reuse-stale") {
		t.Fatalf("env rebuild clustered outside the source = %d, %q, %q, want 2 naming the source code and no flag", code, stdout, stderr)
	}

	// A pool that isn't there fails a create that gets as far as checking it.
	other := suite.Name(t)
	missing := other + "-missing"

	code, stdout, stderr = c.Virga(t, "env", "create", other, "--layer", "installed", "--pool", missing)
	if code != 2 || !strings.Contains(stderr, "source code") {
		t.Fatalf("env create outside the source = %d, %q, %q, want 2 naming the source code before the pool is checked", code, stdout, stderr)
	}

	_, _, err := suite.Raw(t).GetProject(env.ProjectName(other))
	if !api.StatusErrorCheck(err, http.StatusNotFound) {
		t.Fatalf("the refused env create left a project: %v", err)
	}
}
