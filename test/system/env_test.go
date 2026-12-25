//go:build system

package system

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/env"
	"hosaka.cc/virga/runtime"
	"hosaka.cc/virga/topology"
)

// oneNodeTopology is the reference topology cut to its first node.
func oneNodeTopology(name string) *topology.Topology {
	top := topology.Reference()
	top.Name = name
	top.Nodes = top.Nodes[:1]

	return top
}

func settings(t *testing.T) env.Settings {
	t.Helper()

	s, err := env.SettingsFromEnv()
	if err != nil {
		t.Fatal(err)
	}

	return s
}

// testRelease is the release under test: the one VIRGA_RELEASE names, else the newest on VIRGA_CHANNEL that boots.
func testRelease(t *testing.T) string {
	t.Helper()

	return taken(t).Release
}

func poolConfig(t *testing.T, pool string) map[string]string {
	t.Helper()

	p, _, err := raw(t).GetStoragePool(pool)
	if err != nil {
		t.Fatalf("raw GetStoragePool %s: %v", pool, err)
	}

	return p.Config
}

// requireGone checks that nothing of the environment is left on the host.
func requireGone(t *testing.T, name, pool string) {
	t.Helper()

	r := raw(t)

	_, _, err := r.GetProject(env.ProjectName(name))
	if !api.StatusErrorCheck(err, http.StatusNotFound) {
		t.Fatalf("the project %s is still there: %v", env.ProjectName(name), err)
	}

	_, _, err = r.GetNetwork(env.BridgeName(name))
	if !api.StatusErrorCheck(err, http.StatusNotFound) {
		t.Fatalf("the bridge %s is still there: %v", env.BridgeName(name), err)
	}

	volumes, err := r.GetStoragePoolVolumeNamesAllProjects(pool)
	if err != nil || len(volumes[env.ProjectName(name)]) != 0 {
		t.Fatalf("volumes left: %v, %v", volumes[env.ProjectName(name)], err)
	}
}

func TestEnvCreateOpenDelete(t *testing.T) {
	h := host(t)
	n := name(t)

	s := settings(t)

	pool, _, err := h.EnsurePool(s.Pool)
	if err != nil {
		t.Fatalf("EnsurePool: %v", err)
	}

	before := poolConfig(t, pool)

	created, err := env.Create(h, env.Spec{Topology: oneNodeTopology(n), Release: "test", Settings: s})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	keys, err := created.Project.Keys()
	if err != nil {
		t.Fatalf("Keys: %v", err)
	}

	for _, k := range []string{"schema", "id", "topology", "release", "subnet", "host", "client.certificate", "client.key"} {
		if keys["user.virga."+k] == "" {
			t.Fatalf("the project lacks user.virga.%s, it has %v", k, slices.Sorted(maps.Keys(keys)))
		}
	}

	running, err := created.Machine("node-1").Running()
	if err != nil || running {
		t.Fatalf("node-1 Running() = %v, %v", running, err)
	}

	snaps, err := raw(t).UseProject(env.ProjectName(n)).GetInstanceSnapshotNames("node-1")
	if err != nil || !slices.Contains(snaps, env.EmptySnapshot) {
		t.Fatalf("node-1 snapshots %v, %v", snaps, err)
	}

	opened, err := env.Open(h, n)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	requireSameEnv(t, created, opened)

	_, err = env.Delete(h, n)
	if err != nil {
		t.Fatalf("Delete: %v", err)
	}

	requireGone(t, n, created.Settings.Pool)

	if !maps.Equal(poolConfig(t, created.Settings.Pool), before) {
		t.Fatalf("the pool's config changed")
	}
}

func requireSameEnv(t *testing.T, a, b *env.Env) {
	t.Helper()

	if a.Name != b.Name || a.ID != b.ID || a.Release != b.Release || a.Subnet != b.Subnet || a.Settings != b.Settings {
		t.Fatalf("Open differs from Create:\n%+v\n%+v", a, b)
	}

	if !bytes.Equal(a.ClientCertificate, b.ClientCertificate) || !bytes.Equal(a.ClientKey, b.ClientKey) {
		t.Fatalf("Open's client certificate or key differs from Create's")
	}

	if !reflect.DeepEqual(a.Topology, b.Topology) {
		t.Fatalf("Open's topology differs from Create's:\n%+v\n%+v", a.Topology, b.Topology)
	}
}

// TestEnvCreateAtOnceTakesTwoSubnets creates two environments in the same instant, which find the same subnet free.
func TestEnvCreateAtOnceTakesTwoSubnets(t *testing.T) {
	h := host(t)
	s := settings(t)
	names := []string{name(t), name(t)}
	made := make([]*env.Env, 2)
	errs := make([]error, 2)

	var wg sync.WaitGroup

	for i, n := range names {
		wg.Go(func() {
			made[i], errs[i] = env.Create(h, env.Spec{Topology: oneNodeTopology(n), Release: "test", Settings: s})
		})
	}

	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("Create %s beside another: %v", names[i], err)
		}
	}

	if made[0].Subnet == made[1].Subnet {
		t.Fatalf("both environments are on %s", made[0].Subnet)
	}

	for i, n := range names {
		recorded := projectConfig(t, n)["user.virga.subnet"]
		if recorded != made[i].Subnet.String() {
			t.Fatalf("the project of %s records the subnet %s, its bridge is on %s", n, recorded, made[i].Subnet)
		}
	}
}

func TestEnvCreateCleansUpAfterAFailure(t *testing.T) {
	h := host(t)
	r := raw(t)
	n := name(t)
	s := settings(t)
	bridge := env.BridgeName(n)

	err := r.CreateNetwork(api.NetworksPost{
		Name:       bridge,
		Type:       "bridge",
		NetworkPut: api.NetworkPut{Config: map[string]string{"ipv4.address": "none", "ipv6.address": "none"}},
	})
	if err != nil {
		t.Fatalf("raw CreateNetwork: %v", err)
	}

	t.Cleanup(func() { _ = r.DeleteNetwork(bridge) })

	_, err = env.Create(h, env.Spec{Topology: oneNodeTopology(n), Release: "test", Settings: s})
	if err == nil {
		t.Fatalf("Create succeeded over a foreign bridge of the same name")
	}

	_, _, err = r.GetProject(env.ProjectName(n))
	if !api.StatusErrorCheck(err, http.StatusNotFound) {
		t.Fatalf("the project is still there after a failed Create: %v", err)
	}

	_, _, err = r.GetNetwork(bridge)
	if err != nil {
		t.Fatalf("the foreign bridge is gone: %v", err)
	}

	_, err = env.Delete(h, n)
	if err != nil {
		t.Fatalf("Delete after a failed Create: %v", err)
	}
}

func TestEnvCreateLeavesAnExistingEnvironment(t *testing.T) {
	h := host(t)
	n := name(t)
	s := settings(t)

	_, err := env.Create(h, env.Spec{Topology: oneNodeTopology(n), Release: "test", Settings: s})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	_, err = env.Create(h, env.Spec{Topology: oneNodeTopology(n), Release: "test", Settings: s})
	if !errors.Is(err, env.ErrExists) || !strings.Contains(err.Error(), "virga env delete "+n) {
		t.Fatalf("a second Create of %s = %v, want ErrExists naming virga env delete", n, err)
	}

	_, err = env.Open(h, n)
	if err != nil {
		t.Fatalf("the first environment is gone after a second Create failed: %v", err)
	}
}

func TestEnvCreateRace(t *testing.T) {
	n := name(t)
	s := settings(t)
	config := cli.Config{Modules: modules(), Topology: oneNodeTopology(n)}

	args := []string{"env", "create", n, "--release", testRelease(t), "--pool", s.Pool, "--secureboot=" + strconv.FormatBool(s.SecureBoot)}

	type exit struct {
		code           int
		stdout, stderr string
	}

	exits := make([]exit, 2)

	var wg sync.WaitGroup

	for i := range exits {
		wg.Go(func() { exits[i].code, exits[i].stdout, exits[i].stderr = runVirga(t.Context(), t, config, args...) })
	}

	wg.Wait()

	won := slices.IndexFunc(exits, func(x exit) bool { return x.code == 0 })
	if won < 0 {
		t.Fatalf("neither env create exited 0: %+v", exits)
	}

	lost := exits[1-won]
	if lost.code != 2 || !strings.Contains(lost.stderr, "already exists") || strings.Contains(lost.stderr, "left as the failure left it") {
		t.Fatalf("the other env create = %d, %q, want 2 saying %s already exists, not that it is left as the failure left it", lost.code, lost.stderr, n)
	}

	e := open(t, n)

	code, stdout, stderr := runVirga(t.Context(), t, config, "env", "show", n)
	if code != 0 {
		t.Fatalf("env show = %d, %q", code, stderr)
	}

	for _, node := range e.Topology.Nodes {
		address := e.NodeAddress(node.Name).Addr().String()
		if !strings.Contains(stdout, "address: "+address) {
			t.Fatalf("env show lists no node at %s, the address of %s:\n%s", address, node.Name, stdout)
		}
	}
}

func TestEnvSnapshotRefusesARunningMachine(t *testing.T) {
	n := name(t)

	e, err := env.Create(host(t), env.Spec{Topology: oneNodeTopology(n), Release: "test", Settings: settings(t)})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	err = e.Snapshot("x")
	if err != nil {
		t.Fatalf("Snapshot of a stopped machine: %v", err)
	}

	m := e.Machine("node-1")

	before, err := m.Snapshots()
	if err != nil {
		t.Fatalf("Snapshots: %v", err)
	}

	err = m.Start(t.Context())
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	err = e.Snapshot("x")
	if err == nil || !strings.Contains(err.Error(), "node-1") {
		t.Fatalf("Snapshot of a running machine = %v, want an error naming node-1", err)
	}

	after, err := m.Snapshots()
	if err != nil || !slices.Equal(slices.Sorted(slices.Values(after)), slices.Sorted(slices.Values(before))) {
		t.Fatalf("node-1's snapshots after the refused Snapshot = %v, %v, want %v", after, err, before)
	}
}

func TestEnvKeeps(t *testing.T) {
	ctx := t.Context()
	n := name(t)

	e, err := env.Create(host(t), env.Spec{Topology: oneNodeTopology(n), Release: "test", Settings: settings(t)})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	target := runtime.ForEnv(e)
	if target.ID != "env:"+e.Name+":"+e.ID {
		t.Fatalf("ForEnv().ID = %q, want env:%s:%s", target.ID, e.Name, e.ID)
	}

	k := target.Keeper

	docs, err := k.Load(ctx, "")
	if err != nil || len(docs) != 0 {
		t.Fatalf("Load of a new environment = %s, %v, want nothing kept", docs, err)
	}

	const doc = `{"pools":[]}`

	err = k.Save(ctx, "", "incusos", json.RawMessage(doc))
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	docs, err = k.Load(ctx, "")
	if err != nil || len(docs) != 1 || string(docs["incusos"]) != doc {
		t.Fatalf("Load after Save = %s, %v, want incusos's %s", docs, err, doc)
	}

	if projectConfig(t, n)["user.virga.kept.incusos"] != doc {
		t.Fatalf("the project's user.virga.kept.incusos isn't %s", doc)
	}

	err = k.Save(ctx, "", "incusos", nil)
	if err != nil {
		t.Fatalf("Save of no document: %v", err)
	}

	docs, err = k.Load(ctx, "")
	if err != nil || len(docs) != 0 {
		t.Fatalf("Load after saving no document = %s, %v, want nothing kept", docs, err)
	}

	_, found := projectConfig(t, n)["user.virga.kept.incusos"]
	if found {
		t.Fatalf("the project still has user.virga.kept.incusos after saving no document")
	}
}

func TestEnvLayers(t *testing.T) {
	ctx := t.Context()
	h := host(t)
	n := name(t)

	top := topology.Reference()
	top.Name = n
	top.Nodes = top.Nodes[:2]

	e, err := env.Create(h, env.Spec{Topology: top, Release: "test", Settings: settings(t)})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	r := raw(t).UseProject(env.ProjectName(n))
	pool := e.Settings.Pool

	const snap = "a-0123456789ab"

	snaps, err := e.Snapshots()
	if err != nil || !slices.Equal(snaps, []string{env.EmptySnapshot}) {
		t.Fatalf("Snapshots of a new environment = %v, %v, want [empty]", snaps, err)
	}

	err = e.Snapshot(snap)
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	requireSnapshot(t, e, snap, true)

	err = e.Snapshot(snap)
	if err != nil {
		t.Fatalf("Snapshot of a name the machines have: %v", err)
	}

	op, err := r.DeleteStoragePoolVolumeSnapshot(pool, "custom", "node-1-data", snap)
	if err == nil {
		err = op.Wait()
	}

	if err != nil {
		t.Fatalf("raw DeleteStoragePoolVolumeSnapshot: %v", err)
	}

	requireSnapshot(t, e, snap, false)

	err = e.Snapshot(snap)
	if err != nil {
		t.Fatalf("Snapshot of a name only node-1's machine has: %v", err)
	}

	requireSnapshot(t, e, snap, true)

	op, err = r.DeleteInstanceSnapshot("node-2", snap)
	if err == nil {
		err = op.Wait()
	}

	if err != nil {
		t.Fatalf("raw DeleteInstanceSnapshot: %v", err)
	}

	requireSnapshot(t, e, snap, false)

	err = e.Snapshot(snap)
	if err != nil {
		t.Fatalf("Snapshot of a name only one machine has: %v", err)
	}

	requireSnapshot(t, e, snap, true)

	err = e.DeleteSnapshot(snap)
	if err != nil {
		t.Fatalf("DeleteSnapshot: %v", err)
	}

	for _, node := range []string{"node-1", "node-2"} {
		onMachine, err := r.GetInstanceSnapshotNames(node)
		if err != nil || slices.Contains(onMachine, snap) {
			t.Fatalf("%s's snapshots after DeleteSnapshot = %v, %v", node, onMachine, err)
		}

		onVolume, err := r.GetStoragePoolVolumeSnapshotNames(pool, "custom", node+"-data")
		if err != nil || slices.Contains(onVolume, snap) {
			t.Fatalf("%s-data's snapshots after DeleteSnapshot = %v, %v", node, onVolume, err)
		}
	}

	err = e.DeleteSnapshot(snap)
	if err != nil {
		t.Fatalf("DeleteSnapshot of a snapshot that is gone: %v", err)
	}

	ref := env.LayerRef{Name: "a", Key: "0123456789abcdef"}
	doc := json.RawMessage(`{"layer":"a","key":"0123456789abcdef","inputs":[]}`)

	at, err := e.Layer()
	if err != nil || at != (env.LayerRef{}) {
		t.Fatalf("Layer of a new environment = %+v, %v, want the zero value", at, err)
	}

	err = e.Taken(ref, doc)
	if err != nil {
		t.Fatalf("Taken: %v", err)
	}

	manifests, err := e.Manifests()
	if err != nil || len(manifests) != 1 || !bytes.Equal(manifests[ref], doc) {
		t.Fatalf("Manifests = %s, %v, want %+v's %s", manifests, err, ref, doc)
	}

	at, err = e.Layer()
	if err != nil || at != ref {
		t.Fatalf("Layer after Taken = %+v, %v, want %+v", at, err, ref)
	}

	err = e.SetLayer(env.LayerRef{})
	if err != nil {
		t.Fatalf("SetLayer of the zero ref: %v", err)
	}

	_, set := projectConfig(t, n)["user.virga.layer"]
	if set {
		t.Fatalf("the project has user.virga.layer after SetLayer of the zero ref")
	}

	err = e.SetManifest(ref, nil)
	if err != nil {
		t.Fatalf("SetManifest of no document: %v", err)
	}

	manifests, err = e.Manifests()
	if err != nil || len(manifests) != 0 {
		t.Fatalf("Manifests after removing the only one = %s, %v", manifests, err)
	}

	err = e.Keeper().Save(ctx, "", "y", json.RawMessage(`{"y":1}`))
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	other := *top
	other.Timezone = "Europe/Berlin"

	err = e.Restored(ref, map[string]json.RawMessage{"x": json.RawMessage(`{"x":1}`)}, "1", &other)
	if err != nil {
		t.Fatalf("Restored: %v", err)
	}

	kept, err := e.Keeper().Load(ctx, "")
	if err != nil || len(kept) != 1 || string(kept["x"]) != `{"x":1}` {
		t.Fatalf("Load after Restored = %s, %v, want only x", kept, err)
	}

	opened, err := env.Open(h, n)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	at, err = opened.Layer()
	if err != nil || at != ref || opened.Release != "1" || opened.Topology.Timezone != other.Timezone {
		t.Fatalf("Open after Restored reads the layer %+v, %v, the release %q and the time zone %q, want %+v, 1 and %s", at, err, opened.Release, opened.Topology.Timezone, ref, other.Timezone)
	}

	err = e.SetRelease("2")
	if err != nil {
		t.Fatalf("SetRelease: %v", err)
	}

	opened, err = env.Open(h, n)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	if opened.Release != "2" {
		t.Fatalf("Open after SetRelease(2) reads release %q", opened.Release)
	}

	running, err := e.Running()
	if err != nil || len(running) != 0 {
		t.Fatalf("Running of machines never started = %v, %v", running, err)
	}

	err = e.Restore(t.Context(), env.EmptySnapshot)
	if err != nil {
		t.Fatalf("Restore(empty): %v", err)
	}
}

// requireSnapshot checks whether every machine of the environment has the snapshot.
func requireSnapshot(t *testing.T, e *env.Env, snap string, want bool) {
	t.Helper()

	snaps, err := e.Snapshots()
	if err != nil {
		t.Fatalf("Snapshots: %v", err)
	}

	if slices.Contains(snaps, snap) != want {
		t.Fatalf("Snapshots = %v, has %s is %v, want %v", snaps, snap, !want, want)
	}
}
