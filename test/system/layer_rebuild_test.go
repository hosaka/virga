//go:build system

package system

import (
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	"hosaka.cc/virga"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/env"
	"hosaka.cc/virga/harness"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/runtime"
	"hosaka.cc/virga/topology"
)

// rebuildTest is the environment TestLayerCreateAndRebuild's steps share, each working on what the ones before it left.
type rebuildTest struct {
	onEnv

	previous string            // the release create pins, the stable one before the release under test
	newer    string            // the release rebuild moves to, the one under test
	env      *env.Env          // as create left it
	keys     map[string]string // each layer's key after create
}

// TestLayerCreateAndRebuild creates an environment at a layer on the older release, starts it with no release named, moves it to the release under test and deletes it.
func TestLayerCreateAndRebuild(t *testing.T) {
	copySource(t)

	n := name(t)
	top := topology.Reference()
	top.Name = n

	c := &rebuildTest{onEnv: onEnv{name: n, setup: virga.Setup{Modules: modules(), Layers: []layer.Layer{cluster.Clustered}, Topology: top}}}
	c.previous, c.newer = takenPair(t)

	runSteps(t, []step{
		{"create", c.create},
		{"unknown layers", c.unknownLayers},
		{"harness", c.fromHarness},
		{"release", c.release},
		{"delete", c.delete},
	})
}

func (c *rebuildTest) create(t *testing.T) {
	s := settings(t)

	code, stdout, stderr := c.virga(t, "env", "create", c.name, "--layer", "clustered", "--release", c.previous,
		"--pool", s.Pool, "--secureboot="+strconv.FormatBool(s.SecureBoot))
	if code != 0 || !strings.Contains(stdout, "layer installed: built, key ") || !strings.Contains(stdout, "layer clustered: built, key ") {
		t.Fatalf("env create --layer clustered = %d, %q, want 0 with installed and clustered built", code, stderr)
	}

	c.requireCode(t, 0, "cluster", "healthy")

	states := c.layers(t)
	c.keys = map[string]string{}

	for i, want := range []string{"empty", "installed", "clustered"} {
		if len(states) != 3 || states[i].Layer != want || !states[i].Current || states[i].Running != (want == "clustered") {
			t.Fatalf("the layers are %+v, want empty, installed and clustered, each current, clustered running", states)
		}

		c.keys[want] = states[i].Key
	}

	c.env = open(t, c.name)

	if c.env.Release != c.previous {
		t.Fatalf("the environment is at %s, want %s", c.env.Release, c.previous)
	}

	doc := c.show(t)
	if doc.Layer == nil || doc.Layer.Name != "clustered" {
		t.Fatalf("env show has layer %+v, want clustered", doc.Layer)
	}

	manifest := projectConfig(t, c.name)["user.virga.manifest.clustered."+c.keys["clustered"]]
	t.Logf("SETTLED: the manifest of clustered is %d bytes", len(manifest))
}

func (c *rebuildTest) unknownLayers(t *testing.T) {
	other := c.name + "n"

	code, stdout, stderr := c.virga(t, "env", "create", other, "--layer", "nosuch")
	if code != 2 || !strings.Contains(stderr, "nosuch") || !strings.Contains(stderr, "clustered") {
		t.Fatalf("env create --layer nosuch = %d, %q, %q, want 2 naming nosuch and clustered", code, stdout, stderr)
	}

	exists, err := env.Exists(host(t), other)
	if err != nil || exists {
		t.Fatalf("env.Exists %s after the refused create = %v, %v, want false", other, exists, err)
	}

	before := projectConfig(t, c.name)

	code, stdout, stderr = c.virga(t, "env", "rebuild", "nosuch")
	if code != 2 || !strings.Contains(stderr, "nosuch") || !strings.Contains(stderr, "clustered") {
		t.Fatalf("env rebuild nosuch = %d, %q, %q, want 2 naming nosuch and clustered", code, stdout, stderr)
	}

	if !maps.Equal(projectConfig(t, c.name), before) {
		t.Fatalf("the refused rebuild changed the environment's keys")
	}
}

// fromHarness starts the environment, which is on the older release, with VIRGA_RELEASE unset.
func (c *rebuildTest) fromHarness(t *testing.T) {
	t.Setenv("VIRGA_ENV", c.name)
	t.Setenv("VIRGA_RELEASE", "")
	t.Setenv("VIRGA_REUSE_STALE", "")

	before := runDirs(t)
	harness.Start(t, c.setup, cluster.Clustered, nil)

	log := newLog(t, before)
	if !strings.Contains(log, "layer clustered: restored") || strings.Contains(log, ": building") {
		t.Fatalf("with VIRGA_RELEASE unset on an environment at %s, the log of harness.Start has no line that clustered is restored, or one that a layer is building. An unset release means the environment's own", c.previous)
	}
}

func (c *rebuildTest) release(t *testing.T) {
	code, stdout, stderr := c.virga(t, "env", "rebuild", "clustered", "--release", c.newer)
	if code != 0 || !strings.Contains(stdout, "layer installed: building") || !strings.Contains(stdout, "layer clustered: building") || strings.Contains(stdout, "creating it again") {
		t.Fatalf("env rebuild clustered --release %s = %d, %q, want 0 building installed and clustered without creating the environment again", c.newer, code, stderr)
	}

	id := open(t, c.name).ID
	if id != c.env.ID {
		t.Fatalf("the environment's id is %s after the rebuild, create's was %s", id, c.env.ID)
	}

	doc := c.show(t)
	if doc.Release != c.newer {
		t.Fatalf("env show has release %s, want %s", doc.Release, c.newer)
	}

	c.requireCode(t, 0, "env", "start")

	code, stdout, stderr = c.virga(t, "status")
	if code != 0 {
		t.Fatalf("status = %d, %q, want 0", code, stderr)
	}

	for _, n := range c.setup.Topology.Nodes {
		release := tableCell(stdout, n.Name, "RELEASE")
		if release != c.newer {
			t.Fatalf("%s runs %s, want %s", n.Name, release, c.newer)
		}
	}

	c.requireCode(t, 0, "cluster", "healthy")

	states := c.layers(t)
	for _, name := range []string{"installed", "clustered"} {
		of := slices.DeleteFunc(slices.Clone(states), func(s runtime.LayerState) bool { return s.Layer != name })
		current := slices.IndexFunc(of, func(s runtime.LayerState) bool { return s.Current })
		stale := slices.IndexFunc(of, func(s runtime.LayerState) bool {
			return !s.Current && slices.Contains(s.Changed, "the release changed")
		})

		if len(of) != 2 || current < 0 || stale < 0 {
			t.Fatalf("the layers are %+v, want %s twice, once current and once stale with the release changed", states, name)
		}
	}

	code, stdout, stderr = c.virga(t, "env", "snapshot", "prune")

	lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	if code != 0 || len(lines) != 2 || !slices.ContainsFunc(lines, func(line string) bool { return strings.HasPrefix(line, "deleted the snapshot installed-") }) ||
		!slices.ContainsFunc(lines, func(line string) bool { return strings.HasPrefix(line, "deleted the snapshot clustered-") }) {
		t.Fatalf("env snapshot prune = %d, %q, %q, want 0 deleting the old installed and clustered", code, stdout, stderr)
	}

	states = c.layers(t)
	if len(states) != 3 || slices.ContainsFunc(states, func(s runtime.LayerState) bool { return !s.Current }) {
		t.Fatalf("after the prune the layers are %+v, want three, all current", states)
	}
}

func (c *rebuildTest) delete(t *testing.T) {
	c.requireCode(t, 0, "env", "delete", c.name)
	requireGone(t, c.name, c.env.Settings.Pool)
}
