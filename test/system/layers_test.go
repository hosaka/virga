//go:build system

package system

import (
	"encoding/json"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga"
	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/env"
	"hosaka.cc/virga/harness"
	"hosaka.cc/virga/harness/probe"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/runtime"
	"hosaka.cc/virga/topology"
)

// restoreBound is how long restoring clustered on three nodes may take, the seconds of a second start.
const restoreBound = time.Minute

// layersTest is the environment TestLayers' steps share, each working on what the ones before it left.
type layersTest struct {
	name     string
	setup    virga.Setup
	source   string            // the copy of the repository the keys are hashed from
	previous string            // the release create pins, the second newest stable that boots here or the only one
	newest   string            // the release rebuild moves to, "" when one stable release boots here
	env      *env.Env          // as create left it
	keys     map[string]string // each layer's key after create
	probe    *probe.Probe      // the probe create starts on node-2, the cluster's only app until restore
	state    []byte            // cluster/state.go of the copy before stale edits it
}

func TestLayers(t *testing.T) {
	n := name(t)
	top := topology.Reference()
	top.Name = n

	c := &layersTest{name: n, setup: virga.Setup{Modules: modules(), Layers: []layer.Layer{cluster.Clustered}, Topology: top}}
	c.source = copySource(t)
	c.previous, c.newest = stableReleases(t)

	steps := []struct {
		name string
		run  func(t *testing.T)
	}{
		{"create", c.create},
		{"unknown layers", c.unknownLayers},
		{"stop", c.stop},
		{"timeout", c.timeout},
		{"start", c.start},
		{"restore", c.restore},
		{"harness", c.fromHarness},
		{"stale", c.stale},
		{"reuse", c.reuse},
		{"tests", c.tests},
		{"unknown", c.unknown},
		{"release", c.release},
		{"named", c.named},
		{"delete", c.delete},
	}

	for _, step := range steps {
		if !t.Run(step.name, step.run) {
			t.FailNow()
		}
	}
}

func (c *layersTest) create(t *testing.T) {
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

	c.probe = startProbe(t, c.name, "node-2")
}

func (c *layersTest) unknownLayers(t *testing.T) {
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

func (c *layersTest) stop(t *testing.T) {
	leader := databaseLeader(t, nodeClient(t, c.env, "node-1"))

	code, stdout, stderr := c.virga(t, "env", "stop")
	if code != 0 || !hasLine(stdout, "post no member answers: ok") {
		t.Fatalf("env stop = %d, %q, %q, want 0 with no member answering", code, stdout, stderr)
	}

	ref := "default/" + c.probe.Instance
	noted := slices.ContainsFunc(strings.Split(stdout, "\n"), func(line string) bool {
		return strings.HasPrefix(line, "note the apps it stops: ") && strings.Contains(line, ref)
	})

	if !noted || !hasLine(stdout, "step stop the apps of priority 0: done") || strings.Contains(stdout, "stopping it by force") {
		t.Fatalf("env stop = %q, want a note that names %s among the apps it stops, and it stopped cleanly", stdout, ref)
	}

	var off []string

	for line := range strings.Lines(stdout) {
		rest, step := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "step power off ")
		member, done := strings.CutSuffix(rest, ": done")

		if step && done {
			off = append(off, member)
		}
	}

	if len(off) != 3 || off[2] != leader {
		t.Fatalf("env stop powered off %q, want the three members with the database leader %s last", off, leader)
	}

	c.requireMachines(t, api.Stopped)

	log, err := runtime.OpenRecords("").Log(doneOperation(stdout))
	if err != nil {
		t.Fatalf("the log of the power-off: %v", err)
	}

	for _, member := range off {
		asked, gone := outcomeAt(t, log, "power off "+member, "started"), outcomeAt(t, log, "power off "+member, "done")
		t.Logf("SETTLED: %s was off %s after it was asked", member, gone.Sub(asked))
	}

	code, stdout, stderr = c.virga(t, "env", "stop")
	if code != 0 || !strings.Contains(stdout, "already stopped") {
		t.Fatalf("env stop on a stopped environment = %d, %q, %q, want 0 and already stopped", code, stdout, stderr)
	}

	c.requireCode(t, 1, "cluster", "healthy")
}

// timeout starts the stopped environment with a second for the nodes to say whether they are a cluster.
func (c *layersTest) timeout(t *testing.T) {
	deadline := runtime.FormedDeadline
	runtime.FormedDeadline = time.Second

	t.Cleanup(func() { runtime.FormedDeadline = deadline })

	code, stdout, stderr := c.virga(t, "env", "start")
	diagnosed := slices.ContainsFunc(strings.Split(stdout, "\n"), func(line string) bool { return strings.HasPrefix(line, "diagnosis ") })

	if code != 1 || !strings.Contains(stderr, "virga env stop --force") || !diagnosed {
		t.Fatalf("env start within a second = %d, %q, %q, want 1 with a diagnosis, naming virga env stop --force", code, stdout, stderr)
	}

	c.requireMachines(t, api.Running)
}

func (c *layersTest) start(t *testing.T) {
	kept := projectConfig(t, c.name)["user.virga.kept.cluster"]

	code, stdout, stderr := c.virga(t, "env", "start")
	if code != 0 || !hasLine(stdout, "wait every member is online and answers for its pools: done") || !hasLine(stdout, "step start the apps of priority 0: done") {
		t.Fatalf("env start = %d, %q, %q, want 0 with every member online and the apps of priority 0 started", code, stdout, stderr)
	}

	probed, _, err := nodeClient(t, c.env, c.probe.Node).GetInstance(c.probe.Instance)
	if err != nil {
		t.Fatalf("the probe's container after the power-on: %v", err)
	}

	if probed.StatusCode != api.Running {
		t.Fatalf("the probe's container is %s after the power-on, last used at %s, and the kept list was %s", probed.Status, probed.LastUsedAt, kept)
	}

	c.probe.Check(t, probe.MarkerIntact)

	c.requireCode(t, 0, "cluster", "healthy")
	c.requireCode(t, 0, "incusos", "ready")

	t.Logf("SETTLED: the leader remedy ran: %v", strings.Contains(stdout, "remedy restart Incus"))

	_, ok := projectConfig(t, c.name)["user.virga.kept.cluster"]
	if ok {
		t.Fatalf("the project still has user.virga.kept.cluster after the power-on")
	}

	code, stdout, stderr = c.virga(t, "env", "start")
	if code != 0 || !strings.Contains(stdout, "no list of apps a power-off stopped is kept") {
		t.Fatalf("env start on a running environment = %d, %q, %q, want 0 with a note that no list of apps is kept", code, stdout, stderr)
	}
}

func (c *layersTest) restore(t *testing.T) {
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

func (c *layersTest) fromHarness(t *testing.T) {
	t.Setenv("VIRGA_ENV", c.name)
	t.Setenv("VIRGA_RELEASE", "")
	t.Setenv("VIRGA_REUSE_STALE", "")

	h := harness.Start(t, c.setup, cluster.Clustered, nil)

	log := newestLog(t)
	if !strings.Contains(log, "layer clustered: restored") || strings.Contains(log, ": building") {
		t.Fatalf("the log of harness.Start has no line that clustered is restored, or one that a layer is building")
	}

	h.Check(t, cluster.Healthy)
	h.Check(t, incusos.Ready)
}

func (c *layersTest) stale(t *testing.T) {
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

func (c *layersTest) reuse(t *testing.T) {
	code, stdout, stderr := c.virga(t, "env", "snapshot", "restore", "clustered", "--reuse-stale")
	if code != 0 || !hasLine(stdout, "layer clustered: stale, reused: package hosaka.cc/virga/cluster changed") {
		t.Fatalf("env snapshot restore clustered --reuse-stale = %d, %q, %q, want 0 saying what changed", code, stdout, stderr)
	}

	c.requireCode(t, 0, "env", "start")
	c.requireCode(t, 0, "cluster", "healthy")
}

func (c *layersTest) tests(t *testing.T) {
	err := os.WriteFile(filepath.Join(c.source, "cluster", "state.go"), c.state, 0o644)
	if err != nil {
		t.Fatal(err)
	}

	c.requireKeys(t, "with cluster/state.go put back")

	appendLine(t, filepath.Join(c.source, "cluster", "bootstrap_test.go"), "// a comment")
	appendLine(t, filepath.Join(c.source, "test", "system", "layers_test.go"), "// a comment")

	c.requireKeys(t, "with a comment in two test files")
}

func (c *layersTest) unknown(t *testing.T) {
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
	other, missing := c.name+"u", c.name+"-missing"

	code, stdout, stderr = c.virga(t, "env", "create", other, "--layer", "installed", "--pool", missing)
	if code != 2 || !strings.Contains(stderr, "source tree") {
		t.Fatalf("env create outside the source = %d, %q, %q, want 2 naming the source tree before the pool is checked", code, stdout, stderr)
	}

	_, _, err := raw(t).GetProject(env.ProjectName(other))
	if !api.StatusErrorCheck(err, http.StatusNotFound) {
		t.Fatalf("the refused env create left a project: %v", err)
	}
}

func (c *layersTest) release(t *testing.T) {
	if c.newest == "" {
		t.Skipf("upstream lists one stable release, %s, so there is no other to rebuild on", c.previous)
	}

	code, stdout, stderr := c.virga(t, "env", "rebuild", "clustered", "--release", c.newest)
	if code != 0 || !strings.Contains(stdout, "layer installed: building") || !strings.Contains(stdout, "layer clustered: building") || strings.Contains(stdout, "creating it again") {
		t.Fatalf("env rebuild clustered --release %s = %d, %q, want 0 building installed and clustered without creating the environment again", c.newest, code, stderr)
	}

	id := open(t, c.name).ID
	if id != c.env.ID {
		t.Fatalf("the environment's id is %s after the rebuild, create's was %s", id, c.env.ID)
	}

	doc := c.show(t)
	if doc.Release != c.newest {
		t.Fatalf("env show has release %s, want %s", doc.Release, c.newest)
	}

	c.requireCode(t, 0, "env", "start")

	code, stdout, stderr = c.virga(t, "status")
	if code != 0 {
		t.Fatalf("status = %d, %q, want 0", code, stderr)
	}

	for _, n := range c.setup.Topology.Nodes {
		release := tableCell(stdout, n.Name, "RELEASE")
		if release != c.newest {
			t.Fatalf("%s runs %s, want %s", n.Name, release, c.newest)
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

func (c *layersTest) named(t *testing.T) {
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

	byTest := c.mineByTest(t, states[2].Key)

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
func (c *layersTest) mineByTest(t *testing.T, below string) string {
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

func (c *layersTest) delete(t *testing.T) {
	c.requireCode(t, 0, "env", "delete", c.name)
	requireGone(t, c.name, c.env.Settings.Pool)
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

// layers are the environment's layers as env snapshot list --format json prints them.
func (c *layersTest) layers(t *testing.T) []runtime.LayerState {
	t.Helper()

	code, stdout, stderr := c.virga(t, "env", "snapshot", "list", "--format", "json")
	if code != 0 {
		t.Fatalf("env snapshot list = %d, %q, want 0", code, stderr)
	}

	return layerStates(t, stdout)
}

// layerStates are the layers in what env snapshot list --format json printed.
func layerStates(t *testing.T, stdout string) []runtime.LayerState {
	t.Helper()

	var states []runtime.LayerState

	err := json.Unmarshal([]byte(stdout), &states)
	if err != nil {
		t.Fatalf("env snapshot list --format json: %v", err)
	}

	return states
}

// mine is the environment's one snapshot of the named layer mine.
func (c *layersTest) mine(t *testing.T) runtime.LayerState {
	t.Helper()

	states := c.layers(t)
	named := slices.DeleteFunc(slices.Clone(states), func(s runtime.LayerState) bool { return s.Layer != "mine" })

	if len(named) != 1 {
		t.Fatalf("the layers are %+v, want mine once", states)
	}

	return named[0]
}

// requireKeys checks that the layers are empty, installed and clustered, each current with create's key.
func (c *layersTest) requireKeys(t *testing.T, when string) {
	t.Helper()

	states := c.layers(t)
	if len(states) != 3 || slices.ContainsFunc(states, func(s runtime.LayerState) bool { return !s.Current || s.Key != c.keys[s.Layer] }) {
		t.Fatalf("%s the layers are %+v, want create's keys %v, each current", when, states, c.keys)
	}
}

// shown is what the steps read of env show's document.
type shown struct {
	Release string        `json:"release"`
	Layer   *env.LayerRef `json:"layer"`
}

// show is env show's document of the environment, as JSON.
func (c *layersTest) show(t *testing.T) shown {
	t.Helper()

	code, stdout, stderr := c.virga(t, "env", "show", "--format", "json")
	if code != 0 {
		t.Fatalf("env show = %d, %q, want 0", code, stderr)
	}

	var doc shown

	err := json.Unmarshal([]byte(stdout), &doc)
	if err != nil {
		t.Fatalf("env show --format json: %v", err)
	}

	return doc
}

// requireMachines checks through the raw client that every machine of the environment has the status.
func (c *layersTest) requireMachines(t *testing.T, status api.StatusCode) {
	t.Helper()

	instances, err := raw(t).UseProject(env.ProjectName(c.name)).GetInstances(api.InstanceTypeAny)
	if err != nil {
		t.Fatalf("raw GetInstances: %v", err)
	}

	if len(instances) != len(c.setup.Topology.Nodes) || slices.ContainsFunc(instances, func(i api.Instance) bool { return i.StatusCode != status }) {
		t.Fatalf("the machines are %v, want every one %s", machineStatuses(instances), status)
	}
}

// requireCode runs a command line and checks its exit code.
func (c *layersTest) requireCode(t *testing.T, want int, args ...string) {
	t.Helper()

	code, stdout, stderr := c.virga(t, args...)
	if code != want {
		t.Fatalf("%s = %d, %q, %q, want %d", strings.Join(args, " "), code, stdout, stderr, want)
	}
}

// virga runs a command line with the setup's modules, layers and topology, so --env names the environment.
func (c *layersTest) virga(t *testing.T, args ...string) (int, string, string) {
	t.Helper()

	return runVirga(t.Context(), t, cli.Config{Modules: c.setup.Modules, Topology: c.setup.Topology, Layers: c.setup.Layers}, args...)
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

// copySource copies every file git lists from the repository's root to a temporary directory, which becomes the test's working directory.
func copySource(t *testing.T) string {
	t.Helper()

	root := checkout(t)

	listed, err := exec.Command("git", "-C", root, "ls-files", "-z").Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}

	dir := t.TempDir()

	for _, file := range strings.Split(strings.TrimSuffix(string(listed), "\x00"), "\x00") {
		err := copyFile(filepath.Join(root, file), filepath.Join(dir, file))
		if err != nil {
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

// startProbe starts a probe on node of environment name, checks its marker and says how long its image took to upload.
func startProbe(t *testing.T, name, node string) *probe.Probe {
	t.Helper()

	var upload uploadTimer

	target := runtime.ForEnv(open(t, name))
	target.Wrap = upload.wrap

	m, err := module.Observe(t.Context(), target, modules())
	if err != nil {
		t.Fatalf("observing the cluster: %v", err)
	}

	p, err := probe.Start(t.Context(), target, m, node)
	if err != nil {
		t.Fatalf("probe.Start on %s: %v", node, err)
	}

	p.Check(t, probe.MarkerIntact)

	t.Logf("SETTLED: the probe's image is %d bytes and took %s to upload", upload.size, upload.took)

	return p
}

// stableReleases are the second newest and the newest stable release that boot here, or the newest and "" when only one does.
func stableReleases(t *testing.T) (string, string) {
	t.Helper()

	stable := bootingStable(t)

	switch len(stable) {
	case 0:
		t.Fatal("upstream lists no stable release that boots here")
	case 1:
		return stable[0], ""
	}

	return stable[1], stable[0]
}

// databaseLeader is the member with the role database-leader, as the plain client srv reads it.
func databaseLeader(t *testing.T, srv incus.InstanceServer) string {
	t.Helper()

	members, err := srv.GetClusterMembers()
	if err != nil {
		t.Fatal(err)
	}

	for _, m := range members {
		if slices.Contains(m.Roles, "database-leader") {
			return m.ServerName
		}
	}

	t.Fatalf("no member of %+v has the role database-leader", members)

	return ""
}

// outcomeAt is when the operation's log has the step's outcome.
func outcomeAt(t *testing.T, log []runtime.Outcome, step, outcome string) time.Time {
	t.Helper()

	i := slices.IndexFunc(log, func(o runtime.Outcome) bool { return o.Kind == "step" && o.Name == step && o.Outcome == outcome })
	if i < 0 {
		t.Fatalf("the operation's log has no step %s %s", step, outcome)
	}

	return log[i].Time
}

// uploadTimer notes the size and the round trip of the request that uploads an image, which Incus answers once it has read the whole image.
type uploadTimer struct {
	size int64
	took time.Duration
}

// wrap times the uploads that pass through next.
func (u *uploadTimer) wrap(next http.RoundTripper) http.RoundTripper {
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {
		begun := time.Now()
		resp, err := next.RoundTrip(req)

		if req.Method == http.MethodPost && req.URL.Path == "/1.0/images" {
			u.size, u.took = req.ContentLength, time.Since(begun)
		}

		return resp, err
	})
}

// roundTripFunc is a function as an http.RoundTripper.
type roundTripFunc func(*http.Request) (*http.Response, error)

// RoundTrip calls f.
func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

// machineStatuses are each instance's name and status.
func machineStatuses(instances []api.Instance) []string {
	var list []string
	for _, i := range instances {
		list = append(list, i.Name+" "+i.Status)
	}

	return list
}
