//go:build system

package restore

import (
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/harness"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/fault"
	"hosaka.cc/virga/test/suite"
	"hosaka.cc/virga/topology"
)

// restoreBound is how long restoring clustered on three nodes may take, the seconds of a second start.
const restoreBound = time.Minute

// restoreTest is the kept environment, which TestLayerRestore's steps share, each working on what the ones before it left.
type restoreTest struct {
	suite.OnEnv
}

// TestLayerRestore restores clustered by its key: over another topology, from the harness and with a node lost.
func TestLayerRestore(t *testing.T) {
	suite.CopySource(t)
	suite.KeptAt(t, cluster.Clustered)

	c := &restoreTest{OnEnv: suite.Kept(t)}
	c.RequireCode(t, 0, "env", "start")

	suite.RunSteps(t, []suite.Step{
		{Name: "restore", Run: c.restore},
		{Name: "harness", Run: c.fromHarness},
		{Name: "lost", Run: c.lost},
	})
}

func (c *restoreTest) restore(t *testing.T) {
	// The environment keeps other sections than the ones clustered's key was judged by.
	other := *c.Setup.Topology
	other.Modules = map[string]any{"cluster": map[string]any{"pools": []any{}}}
	setProjectKeys(t, c.Name, map[string]string{"user.virga.topology": topologyYAML(t, &other)})

	begun := time.Now()
	code, stdout, stderr := c.Virga(t, "env", "snapshot", "restore", "clustered")
	took := time.Since(begun)

	t.Logf("SETTLED: restoring clustered took %s", took)

	if code != 0 || !strings.Contains(stdout, "layer clustered: restored") || took >= restoreBound {
		t.Fatalf("env snapshot restore clustered = %d, %q, %q in %s, want 0 and clustered restored within %s", code, stdout, stderr, took, restoreBound)
	}

	c.RequireMachines(t, api.Stopped)

	if suite.ProjectConfig(t, c.Name)["user.virga.topology"] != topologyYAML(t, c.Setup.Topology) {
		t.Fatalf("after the restore by key the environment keeps another topology than the setup's")
	}
}

func (c *restoreTest) fromHarness(t *testing.T) {
	t.Setenv("VIRGA_ENV", c.Name)
	t.Setenv("VIRGA_RELEASE", "")
	t.Setenv("VIRGA_REUSE_STALE", "")

	before := suite.RunDirs(t)
	h := harness.Start(t, c.Setup, cluster.Clustered, nil)

	log := suite.NewLog(t, before)
	if !strings.Contains(log, "layer clustered: restored") || strings.Contains(log, ": building") {
		t.Fatalf("the log of harness.Start has no line that clustered is restored, or one that a layer is building. suite.KeptAt and harness.Start may have given it different keys")
	}

	h.Check(t, cluster.Healthy)
	h.Check(t, incusos.Ready)
}

func (c *restoreTest) lost(t *testing.T) {
	err := fault.Kill(t.Context(), suite.Open(t, c.Name), "node-1")
	if err != nil {
		t.Fatalf("fault.Kill of node-1: %v", err)
	}

	c.RequireLost(t, "node-1")
	c.RequireCode(t, 0, "env", "snapshot", "restore", "clustered")

	value, ok := suite.ProjectConfig(t, c.Name)["user.virga.lost"]
	if ok {
		t.Fatalf("after the restore user.virga.lost is %q, want it gone", value)
	}
}

// setProjectKeys sets keys on the environment's project, behind Virga's back.
func setProjectKeys(t *testing.T, name string, keys map[string]string) {
	t.Helper()

	r := suite.Raw(t)

	p, etag, err := r.GetProject(env.ProjectName(name))
	if err != nil {
		t.Fatalf("raw GetProject %s: %v", env.ProjectName(name), err)
	}

	put := p.Writable()
	maps.Copy(put.Config, keys)

	err = r.UpdateProject(env.ProjectName(name), put, etag)
	if err != nil {
		t.Fatalf("raw UpdateProject %s: %v", env.ProjectName(name), err)
	}
}

// topologyYAML is top as an environment keeps it.
func topologyYAML(t *testing.T, top *topology.Topology) string {
	t.Helper()

	data, err := top.YAML()
	if err != nil {
		t.Fatal(err)
	}

	return string(data)
}
