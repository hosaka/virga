//go:build system

package system

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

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

// testRelease is the release VIRGA_RELEASE names for a test run, "" for the newest stable.
func testRelease() string {
	return os.Getenv("VIRGA_RELEASE")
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
