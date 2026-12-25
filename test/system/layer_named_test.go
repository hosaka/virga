//go:build system

package system

import (
	"slices"
	"strings"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/harness"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/runtime"
)

// TestLayerNamed takes, lists, replaces and deletes a named layer on the kept environment.
func TestLayerNamed(t *testing.T) {
	copySource(t)
	keptAt(t, cluster.Clustered)

	c := kept()
	c.requireCode(t, 0, "env", "start")

	named(t, c)
}

// named takes mine by the command line and by a test, each replacing the other's, and deletes it.
func named(t *testing.T, c onEnv) {
	c.requireCode(t, 0, "env", "snapshot", "create", "mine")
	c.requireMachines(t, api.Stopped)

	runs := runDirs(t)
	states := c.layers(t)

	if !slices.Equal(runDirs(t), runs) {
		t.Fatalf("env snapshot list started a run")
	}

	if len(states) != 4 || states[3].Layer != "mine" || states[3].Below != "clustered" || !states[3].Current || !states[3].Running {
		t.Fatalf("the layers are %+v, want mine last, on clustered, current and running", states)
	}

	doc := c.show(t)
	if doc.Layer == nil || doc.Layer.Name != "mine" || doc.Layer.Key != states[3].Key {
		t.Fatalf("env show has layer %+v, want mine with key %s", doc.Layer, states[3].Key)
	}

	c.requireCode(t, 2, "env", "snapshot", "create", "clustered")

	byTest := mineByTest(t, c, states[2].Key)

	// The harness left the cluster running from mine.
	code, stdout, stderr := c.virga(t, "env", "snapshot", "create", "two")
	if code != 2 || !strings.Contains(stderr, "taken on layer mine") {
		t.Fatalf("env snapshot create two on mine = %d, %q, %q, want 2 naming the layer it would be taken on", code, stdout, stderr)
	}

	c.requireMachines(t, api.Running)
	c.requireCode(t, 0, "env", "snapshot", "restore", "clustered")

	code, stdout, stderr = c.virga(t, "env", "snapshot", "create", "mine")
	if code != 0 || strings.Count(stdout, "deleted") != 1 || !hasLine(stdout, "layer mine: deleted, key "+byTest[:12]) {
		t.Fatalf("env snapshot create mine = %d, %q, %q, want 0 with one line that deletes the test's key %s", code, stdout, stderr, byTest)
	}

	byCommand := c.mine(t).Key
	if byCommand != states[3].Key {
		t.Fatalf("mine has key %s, want %s, the one the command line gave it before", byCommand, states[3].Key)
	}

	c.requireCode(t, 0, "env", "snapshot", "delete", "mine")

	states = c.layers(t)
	if slices.ContainsFunc(states, func(s runtime.LayerState) bool { return s.Layer == "mine" }) {
		t.Fatalf("the layers are %+v after mine was deleted", states)
	}

	code, stdout, stderr = c.virga(t, "env", "snapshot", "delete", "empty")
	if code != 2 || !strings.Contains(stderr, "virga env delete") {
		t.Fatalf("env snapshot delete empty = %d, %q, %q, want 2 naming virga env delete", code, stdout, stderr)
	}
}

// mineByTest takes mine as a test does, on the layer clustered of the key below, checks that it replaced the command line's and returns its key.
func mineByTest(t *testing.T, c onEnv, below string) string {
	taken := t.Run("harness", func(t *testing.T) {
		t.Setenv("VIRGA_ENV", c.name)
		t.Setenv("VIRGA_RELEASE", "")
		t.Setenv("VIRGA_REUSE_STALE", "")

		h := harness.Start(t, c.setup, cluster.Clustered, nil)
		h.Snapshot(t, "mine")
	})
	if !taken {
		t.FailNow()
	}

	code, err := layer.NewHasher("").Tests()
	if err != nil {
		t.Fatalf("the test's code: %v", err)
	}

	want := layer.NamedManifest("mine", layer.Manifest{Layer: "clustered", Key: below}, code).Key

	mine := c.mine(t)
	if mine.Key != want || !mine.Current || !mine.Running {
		t.Fatalf("mine is %+v, want it current and running with the harness's key %s", mine, want)
	}

	return mine.Key
}
