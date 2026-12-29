//go:build system

package restore

import (
	"slices"
	"strings"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/harness"
	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/layerkey"
	"hosaka.cc/virga/test/suite"
)

// TestLayerNamed takes, lists, replaces and deletes a named layer on the kept environment.
func TestLayerNamed(t *testing.T) {
	suite.CopySource(t)
	suite.KeptAt(t, cluster.Clustered)

	c := suite.Kept(t)
	c.RequireCode(t, 0, "env", "start")

	named(t, c)
}

// named takes mine by the command line and by a test, each replacing the other's, and deletes it.
func named(t *testing.T, c suite.OnEnv) {
	c.RequireCode(t, 0, "env", "snapshot", "create", "mine")
	c.RequireMachines(t, api.Stopped)

	runs := suite.RunDirs(t)
	states := c.Layers(t)

	if !slices.Equal(suite.RunDirs(t), runs) {
		t.Fatalf("env snapshot list started a run")
	}

	if len(states) != 4 || states[3].Layer != "mine" || states[3].Below != "clustered" || !states[3].Current || !states[3].Running {
		t.Fatalf("the layers are %+v, want mine last, on clustered, current and running", states)
	}

	doc := c.Show(t)
	if doc.Layer == nil || doc.Layer.Name != "mine" || doc.Layer.Key != states[3].Key {
		t.Fatalf("env show has layer %+v, want mine with key %s", doc.Layer, states[3].Key)
	}

	c.RequireCode(t, 2, "env", "snapshot", "create", "clustered")

	byTest := mineByTest(t, c, states[2].Key)

	// The harness left the cluster running from mine.
	code, stdout, stderr := c.Virga(t, "env", "snapshot", "create", "two")
	if code != 2 || !strings.Contains(stderr, "runs from the layer mine") {
		t.Fatalf("env snapshot create two on mine = %d, %q, %q, want 2 naming the layer the environment runs from", code, stdout, stderr)
	}

	c.RequireMachines(t, api.Running)
	c.RequireCode(t, 0, "env", "snapshot", "restore", "clustered")

	code, stdout, stderr = c.Virga(t, "env", "snapshot", "create", "mine")
	if code != 0 || strings.Count(stdout, "deleted") != 1 || !suite.HasLine(stdout, "layer mine: deleted, key "+byTest[:12]) {
		t.Fatalf("env snapshot create mine = %d, %q, %q, want 0 with one line that deletes the test's key %s", code, stdout, stderr, byTest)
	}

	byCommand := c.Mine(t).Key
	if byCommand != states[3].Key {
		t.Fatalf("mine has key %s, want %s, the one the command line gave it before", byCommand, states[3].Key)
	}

	c.RequireCode(t, 0, "env", "snapshot", "delete", "mine")

	states = c.Layers(t)
	if slices.ContainsFunc(states, func(s engine.LayerState) bool { return s.Layer == "mine" }) {
		t.Fatalf("the layers are %+v after mine was deleted", states)
	}

	code, stdout, stderr = c.Virga(t, "env", "snapshot", "delete", "empty")
	if code != 2 || !strings.Contains(stderr, "virga env delete") {
		t.Fatalf("env snapshot delete empty = %d, %q, %q, want 2 naming virga env delete", code, stdout, stderr)
	}
}

// mineByTest takes mine as a test does, on the layer clustered of the key below, checks that it replaced the command line's and returns its key.
func mineByTest(t *testing.T, c suite.OnEnv, below string) string {
	taken := t.Run("harness", func(t *testing.T) {
		t.Setenv("VIRGA_ENV", c.Name)
		t.Setenv("VIRGA_RELEASE", "")
		t.Setenv("VIRGA_REUSE_STALE", "")

		h := harness.Start(t, c.Setup, cluster.Clustered, nil)
		h.Snapshot(t, "mine")
	})
	if !taken {
		t.FailNow()
	}

	code, err := layerkey.NewHasher("").Tests()
	if err != nil {
		t.Fatalf("the test's code: %v", err)
	}

	want := layerkey.NamedManifest("mine", layerkey.Manifest{Layer: "clustered", Key: below}, code).Key

	mine := c.Mine(t)
	if mine.Key != want || !mine.Current || !mine.Running {
		t.Fatalf("mine is %+v, want it current and running with the harness's key %s", mine, want)
	}

	return mine.Key
}
