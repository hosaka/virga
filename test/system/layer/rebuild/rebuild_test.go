//go:build system

package rebuild

import (
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	"hosaka.cc/virga"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/harness"
	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/test/suite"
	"hosaka.cc/virga/topology"
)

// rebuildTest is the environment TestLayerCreateAndRebuild's steps share, each working on what the ones before it left.
type rebuildTest struct {
	suite.OnEnv

	previous string            // the release create pins, the stable one before the release under test
	newer    string            // the release rebuild moves to, the one under test
	env      *env.Env          // as create left it
	keys     map[string]string // each layer's key after create
}

// TestLayerCreateAndRebuild creates an environment at a layer on the older release, starts it with no release named, moves it to the release under test and deletes it.
func TestLayerCreateAndRebuild(t *testing.T) {
	suite.CopySource(t)

	n := suite.Name(t)
	top := topology.Reference()
	top.Name = n

	c := &rebuildTest{OnEnv: suite.OnEnv{Name: n, Setup: virga.Setup{Modules: suite.Modules(), Layers: []layer.Layer{cluster.Clustered}, Topology: top}}}
	c.previous, c.newer = suite.Pair(t)

	suite.RunSteps(t, []suite.Step{
		{Name: "create", Run: c.create},
		{Name: "unknown layers", Run: c.unknownLayers},
		{Name: "harness", Run: c.fromHarness},
		{Name: "release", Run: c.release},
		{Name: "delete", Run: c.delete},
	})
}

func (c *rebuildTest) create(t *testing.T) {
	s := suite.Settings(t)

	code, stdout, stderr := c.Virga(t, "env", "create", c.Name, "--layer", "clustered", "--release", c.previous,
		"--pool", s.Pool, "--secureboot="+strconv.FormatBool(s.SecureBoot))
	if code != 0 || !strings.Contains(stdout, "layer installed: built, key ") || !strings.Contains(stdout, "layer clustered: built, key ") {
		t.Fatalf("env create --layer clustered = %d, %q, want 0 with installed and clustered built", code, stderr)
	}

	c.RequireCode(t, 0, "cluster", "healthy")

	states := c.Layers(t)
	c.keys = map[string]string{}

	for i, want := range []string{"empty", "installed", "clustered"} {
		if len(states) != 3 || states[i].Layer != want || !states[i].Current || states[i].Running != (want == "clustered") {
			t.Fatalf("the layers are %+v, want empty, installed and clustered, each current, clustered running", states)
		}

		c.keys[want] = states[i].Key
	}

	c.env = suite.Open(t, c.Name)

	if c.env.Release != c.previous {
		t.Fatalf("the environment is at %s, want %s", c.env.Release, c.previous)
	}

	doc := c.Show(t)
	if doc.Layer == nil || doc.Layer.Name != "clustered" {
		t.Fatalf("env show has layer %+v, want clustered", doc.Layer)
	}

	manifest := suite.ProjectConfig(t, c.Name)["user.virga.manifest.clustered."+c.keys["clustered"]]
	t.Logf("SETTLED: the manifest of clustered is %d bytes", len(manifest))
}

func (c *rebuildTest) unknownLayers(t *testing.T) {
	other := c.Name + "n"

	code, stdout, stderr := c.Virga(t, "env", "create", other, "--layer", "nosuch")
	if code != 2 || !strings.Contains(stderr, "nosuch") || !strings.Contains(stderr, "clustered") {
		t.Fatalf("env create --layer nosuch = %d, %q, %q, want 2 naming nosuch and clustered", code, stdout, stderr)
	}

	exists, err := env.Exists(suite.Host(t), other)
	if err != nil || exists {
		t.Fatalf("env.Exists %s after the refused create = %v, %v, want false", other, exists, err)
	}

	before := suite.ProjectConfig(t, c.Name)

	code, stdout, stderr = c.Virga(t, "env", "rebuild", "nosuch")
	if code != 2 || !strings.Contains(stderr, "nosuch") || !strings.Contains(stderr, "clustered") {
		t.Fatalf("env rebuild nosuch = %d, %q, %q, want 2 naming nosuch and clustered", code, stdout, stderr)
	}

	if !maps.Equal(suite.ProjectConfig(t, c.Name), before) {
		t.Fatalf("the refused rebuild changed the environment's keys")
	}
}

// fromHarness starts the environment, which is on the older release, with VIRGA_RELEASE unset.
func (c *rebuildTest) fromHarness(t *testing.T) {
	t.Setenv("VIRGA_ENV", c.Name)
	t.Setenv("VIRGA_RELEASE", "")
	t.Setenv("VIRGA_REUSE_STALE", "")

	before := suite.RunDirs(t)
	harness.Start(t, c.Setup, cluster.Clustered, nil)

	log := suite.NewLog(t, before)
	if !strings.Contains(log, "layer clustered: restored") || strings.Contains(log, ": building") {
		t.Fatalf("with VIRGA_RELEASE unset on an environment at %s, the log of harness.Start has no line that clustered is restored, or one that a layer is building. An unset release means the environment's own", c.previous)
	}
}

func (c *rebuildTest) release(t *testing.T) {
	code, stdout, stderr := c.Virga(t, "env", "rebuild", "clustered", "--release", c.newer)
	if code != 0 || !strings.Contains(stdout, "layer installed: building") || !strings.Contains(stdout, "layer clustered: building") || strings.Contains(stdout, "creating it again") {
		t.Fatalf("env rebuild clustered --release %s = %d, %q, want 0 building installed and clustered without creating the environment again", c.newer, code, stderr)
	}

	id := suite.Open(t, c.Name).ID
	if id != c.env.ID {
		t.Fatalf("the environment's id is %s after the rebuild, create's was %s", id, c.env.ID)
	}

	doc := c.Show(t)
	if doc.Release != c.newer {
		t.Fatalf("env show has release %s, want %s", doc.Release, c.newer)
	}

	c.RequireCode(t, 0, "env", "start")

	code, stdout, stderr = c.Virga(t, "status")
	if code != 0 {
		t.Fatalf("status = %d, %q, want 0", code, stderr)
	}

	for _, n := range c.Setup.Topology.Nodes {
		release := suite.TableCell(stdout, n.Name, "RELEASE")
		if release != c.newer {
			t.Fatalf("%s runs %s, want %s", n.Name, release, c.newer)
		}
	}

	c.RequireCode(t, 0, "cluster", "healthy")

	states := c.Layers(t)
	for _, name := range []string{"installed", "clustered"} {
		of := slices.DeleteFunc(slices.Clone(states), func(s engine.LayerState) bool { return s.Layer != name })
		current := slices.IndexFunc(of, func(s engine.LayerState) bool { return s.Current })
		stale := slices.IndexFunc(of, func(s engine.LayerState) bool {
			return !s.Current && slices.Contains(s.Changed, "the release changed")
		})

		if len(of) != 2 || current < 0 || stale < 0 {
			t.Fatalf("the layers are %+v, want %s twice, once current and once stale with the release changed", states, name)
		}
	}

	code, stdout, stderr = c.Virga(t, "env", "snapshot", "prune")

	lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	if code != 0 || len(lines) != 2 || !slices.ContainsFunc(lines, func(line string) bool { return strings.HasPrefix(line, "deleted the snapshot installed-") }) ||
		!slices.ContainsFunc(lines, func(line string) bool { return strings.HasPrefix(line, "deleted the snapshot clustered-") }) {
		t.Fatalf("env snapshot prune = %d, %q, %q, want 0 deleting the old installed and clustered", code, stdout, stderr)
	}

	states = c.Layers(t)
	if len(states) != 3 || slices.ContainsFunc(states, func(s engine.LayerState) bool { return !s.Current }) {
		t.Fatalf("after the prune the layers are %+v, want three, all current", states)
	}
}

func (c *rebuildTest) delete(t *testing.T) {
	c.RequireCode(t, 0, "env", "delete", c.Name)
	suite.RequireGone(t, c.Name, c.env.Settings.Pool)
}
