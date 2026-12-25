//go:build system

package system

import (
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/env"
	"hosaka.cc/virga/fault"
	"hosaka.cc/virga/harness"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/topology"
)

// restoreBound is how long restoring clustered on three nodes may take, the seconds of a second start.
const restoreBound = time.Minute

// restoreTest is the kept environment, which TestLayerRestore's steps share, each working on what the ones before it left.
type restoreTest struct {
	onEnv
}

// TestLayerRestore restores clustered by its key: over another topology, from the harness and with a node lost.
func TestLayerRestore(t *testing.T) {
	copySource(t)
	keptAt(t, cluster.Clustered)

	c := &restoreTest{onEnv: kept()}
	c.requireCode(t, 0, "env", "start")

	runSteps(t, []step{
		{"restore", c.restore},
		{"harness", c.fromHarness},
		{"lost", c.lost},
	})
}

func (c *restoreTest) restore(t *testing.T) {
	// The environment keeps other sections than the ones clustered's key was judged by.
	other := *c.setup.Topology
	other.Modules = map[string]any{"cluster": map[string]any{"pools": []any{}}}
	setProjectKeys(t, c.name, map[string]string{"user.virga.topology": topologyYAML(t, &other)})

	begun := time.Now()
	code, stdout, stderr := c.virga(t, "env", "snapshot", "restore", "clustered")
	took := time.Since(begun)

	t.Logf("SETTLED: restoring clustered took %s", took)

	if code != 0 || !strings.Contains(stdout, "layer clustered: restored") || took >= restoreBound {
		t.Fatalf("env snapshot restore clustered = %d, %q, %q in %s, want 0 and clustered restored within %s", code, stdout, stderr, took, restoreBound)
	}

	c.requireMachines(t, api.Stopped)

	if projectConfig(t, c.name)["user.virga.topology"] != topologyYAML(t, c.setup.Topology) {
		t.Fatalf("after the restore by key the environment keeps another topology than the setup's")
	}
}

func (c *restoreTest) fromHarness(t *testing.T) {
	t.Setenv("VIRGA_ENV", c.name)
	t.Setenv("VIRGA_RELEASE", "")
	t.Setenv("VIRGA_REUSE_STALE", "")

	before := runDirs(t)
	h := harness.Start(t, c.setup, cluster.Clustered, nil)

	log := newLog(t, before)
	if !strings.Contains(log, "layer clustered: restored") || strings.Contains(log, ": building") {
		t.Fatalf("the log of harness.Start has no line that clustered is restored, or one that a layer is building. keptAt and harness.Start may have given it different keys")
	}

	h.Check(t, cluster.Healthy)
	h.Check(t, incusos.Ready)
}

func (c *restoreTest) lost(t *testing.T) {
	err := fault.Kill(t.Context(), open(t, c.name), "node-1")
	if err != nil {
		t.Fatalf("fault.Kill of node-1: %v", err)
	}

	c.requireLost(t, "node-1")
	c.requireCode(t, 0, "env", "snapshot", "restore", "clustered")

	value, ok := projectConfig(t, c.name)["user.virga.lost"]
	if ok {
		t.Fatalf("after the restore user.virga.lost is %q, want it gone", value)
	}
}

// setProjectKeys sets keys on the environment's project, behind Virga's back.
func setProjectKeys(t *testing.T, name string, keys map[string]string) {
	t.Helper()

	r := raw(t)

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
