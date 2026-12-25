//go:build system

package system

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga"
	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/env"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/runtime"
	"hosaka.cc/virga/substrate"
	"hosaka.cc/virga/topology"
)

// keptName is the environment kept between runs for the tests that start from a layer.
const keptName = "sys-kept"

// keptClaim is the locked file that keeps other runs off the kept environment, nil until this process claims it.
var keptClaim *os.File

// keptUsed is whether a test of this run took the kept environment.
var keptUsed bool

// keptSetup is the setup the kept environment is built with.
func keptSetup() virga.Setup {
	top := topology.Reference()
	top.Name = keptName

	return virga.Setup{Modules: modules(), Layers: []layer.Layer{cluster.Clustered}, Topology: top}
}

// claimKept keeps every other run off the kept environment until this process exits. It fails while another run has claimed it.
func claimKept() error {
	if keptClaim != nil {
		return nil
	}

	path := filepath.Join(suiteDir(), keptName+".lock")

	err := os.MkdirAll(filepath.Dir(path), 0o755)
	if err != nil {
		return err
	}

	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}

	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		err = fmt.Errorf("another run uses %s, which takes one run at a time. That run holds the lock on %s until it ends", keptName, path)
	}

	if err != nil {
		return errors.Join(err, f.Close())
	}

	keptClaim = f

	return nil
}

// keptAt claims sys-kept for this run and leaves it stopped at l on the release under test, unlocked, holding no snapshot but the current ones of installed and clustered, and points harness.Start at it for the rest of the test. It repeats harness.Start up to Ensure, so a change to harness.Start has to reach it.
func keptAt(t *testing.T, l layer.Layer) *env.Env {
	t.Helper()

	err := claimKept()
	if err != nil {
		t.Fatal(err)
	}

	keptUsed = true

	version := testRelease(t)

	t.Setenv("VIRGA_ENV", keptName)
	t.Setenv("VIRGA_RELEASE", version)
	t.Setenv("VIRGA_REUSE_STALE", "")

	h := host(t)

	r, err := runtime.Start(runtime.Options{Out: t.Output(), Modules: modules()})
	if err != nil {
		t.Fatal(err)
	}

	log := filepath.Join(r.Dir, "log")

	t.Cleanup(func() {
		err := r.Close()
		if err != nil {
			t.Errorf("closing the run's log: %v. log: %s", err, log)
		}
	})

	err = h.SetTrace(substrate.Trace{Wrap: r.Transport, Note: r.Log})
	if err != nil {
		t.Fatalf("%v\nlog: %s", err, log)
	}

	releases := store()
	releases.Client = &http.Client{Transport: r.Transport(http.DefaultTransport)}

	s := keptSetup()
	layers := runtime.Layers{Known: s.Layers, Topology: s.Topology.WithoutHardware(), Release: version, Store: releases, Code: layer.NewHasher("")}

	e, err := r.Ensure(t.Context(), h, runtime.Want{
		Name:     keptName,
		Settings: settings(t),
		Layer:    l.Name(),
		Command:  "go test " + t.Name(),
		Layers:   layers,
	})
	if err == nil {
		err = dropOthers(r, e, layers)
	}

	if e != nil {
		err = errors.Join(err, e.Unlock())
	}

	if err != nil {
		t.Fatalf("environment %s at layer %s: %v\nlog: %s", keptName, l.Name(), err, log)
	}

	return e
}

// dropOthers deletes every snapshot of e that isn't current, and every named one, with a line for each.
func dropOthers(r *runtime.Run, e *env.Env, layers runtime.Layers) error {
	pruned, err := r.PruneLayers(e, layers)
	sayDeleted(r, pruned)

	if err != nil {
		return err
	}

	manifests, err := e.Manifests()
	if err != nil {
		return err
	}

	named := map[string]bool{}

	for ref := range manifests {
		_, known := layer.Find(layers.Known, ref.Name)
		if !known {
			named[ref.Name] = true
		}
	}

	for name := range named {
		deleted, err := r.DeleteLayer(e, name, "")
		sayDeleted(r, deleted)

		if err != nil {
			return err
		}
	}

	return nil
}

// sayDeleted says which layers were deleted, a line each as the engine's own.
func sayDeleted(r *runtime.Run, refs []env.LayerRef) {
	for _, ref := range refs {
		r.Say("layer", fmt.Sprintf("layer %s: deleted, key %.12s", ref.Name, ref.Key))
	}
}

// wholeSuite reports whether the run is of every test, none picked, skipped or only listed.
func wholeSuite() bool {
	return !slices.ContainsFunc([]string{"test.run", "test.skip", "test.list"}, given)
}

// given reports whether the run was given the flag name with a value.
func given(name string) bool {
	return flag.Lookup(name).Value.String() != ""
}

// deleteKept claims and deletes the kept environment, and reports whether the host had one.
func deleteKept() (bool, error) {
	err := claimKept()
	if err != nil {
		return false, err
	}

	h, err := substrate.Connect()
	if err != nil {
		return false, err
	}

	exists, err := env.Exists(h, keptName)
	if err != nil || !exists {
		return false, err
	}

	_, err = env.Delete(h, keptName)

	return err == nil, err
}

// stopKept stops the machines of the kept environment by force, unless the host has none or another process holds its lock.
func stopKept() error {
	h, err := substrate.Connect()
	if err != nil {
		return err
	}

	e, err := env.Open(h, keptName)
	if errors.Is(err, env.ErrNotFound) {
		return nil
	}

	if err != nil {
		return err
	}

	_, err = e.Lock("go test")
	if errors.Is(err, env.ErrLocked) {
		return nil
	}

	if err != nil {
		return err
	}

	r, err := runtime.Start(runtime.Options{Out: io.Discard, Modules: modules()})
	if err != nil {
		return errors.Join(err, e.Unlock())
	}

	return errors.Join(r.StopEnv(context.Background(), e, true), r.Close(), e.Unlock())
}

// onEnv is an environment and the setup a test runs command lines on it with.
type onEnv struct {
	name  string
	setup virga.Setup
}

// kept is the kept environment, which keptAt has to have made.
func kept() onEnv {
	return onEnv{name: keptName, setup: keptSetup()}
}

// virga runs a command line with the setup's modules, layers and topology.
func (c onEnv) virga(t *testing.T, args ...string) (int, string, string) {
	t.Helper()

	return runVirga(t.Context(), t, c.config(), args...)
}

// config has the setup's modules, layers and topology, so --env names the environment.
func (c onEnv) config() cli.Config {
	return cli.Config{Modules: c.setup.Modules, Topology: c.setup.Topology, Layers: c.setup.Layers}
}

// requireCode runs a command line and checks its exit code.
func (c onEnv) requireCode(t *testing.T, want int, args ...string) {
	t.Helper()

	code, stdout, stderr := c.virga(t, args...)
	if code != want {
		t.Fatalf("%s = %d, %q, %q, want %d", strings.Join(args, " "), code, stdout, stderr, want)
	}
}

// layers are the environment's layers as env snapshot list --format json prints them.
func (c onEnv) layers(t *testing.T) []runtime.LayerState {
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
func (c onEnv) mine(t *testing.T) runtime.LayerState {
	t.Helper()

	states := c.layers(t)
	named := slices.DeleteFunc(slices.Clone(states), func(s runtime.LayerState) bool { return s.Layer != "mine" })

	if len(named) != 1 {
		t.Fatalf("the layers are %+v, want mine once", states)
	}

	return named[0]
}

// shown is what the steps read of env show's document.
type shown struct {
	Release string        `json:"release"`
	Layer   *env.LayerRef `json:"layer"`
}

// show is env show's document of the environment, as JSON.
func (c onEnv) show(t *testing.T) shown {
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
func (c onEnv) requireMachines(t *testing.T, status api.StatusCode) {
	t.Helper()

	instances, err := raw(t).UseProject(env.ProjectName(c.name)).GetInstances(api.InstanceTypeAny)
	if err != nil {
		t.Fatalf("raw GetInstances: %v", err)
	}

	if len(instances) != len(c.setup.Topology.Nodes) || slices.ContainsFunc(instances, func(i api.Instance) bool { return i.StatusCode != status }) {
		t.Fatalf("the machines are %v, want every one %s", machineStatuses(instances), status)
	}
}

// machineStatuses are each instance's name and status.
func machineStatuses(instances []api.Instance) []string {
	var list []string
	for _, i := range instances {
		list = append(list, i.Name+" "+i.Status)
	}

	return list
}

// requireLost checks that env show lists nodes as lost, and no other.
func (c onEnv) requireLost(t *testing.T, nodes ...string) {
	t.Helper()

	code, stdout, stderr := c.virga(t, "env", "show", c.name, "--format", "json")
	if code != 0 {
		t.Fatalf("env show = %d, %q, want 0", code, stderr)
	}

	var doc struct {
		Lost []string `json:"lost"`
	}

	err := json.Unmarshal([]byte(stdout), &doc)
	if err != nil {
		t.Fatalf("env show --format json: %v", err)
	}

	if !slices.Equal(doc.Lost, nodes) {
		t.Fatalf("env show lists %q as lost, want %q", doc.Lost, nodes)
	}
}

// requireKeys checks that the layers are empty, installed and clustered, each current with its key in keys.
func (c onEnv) requireKeys(t *testing.T, keys map[string]string, when string) {
	t.Helper()

	states := c.layers(t)
	if len(states) != 3 || slices.ContainsFunc(states, func(s runtime.LayerState) bool { return !s.Current || s.Key != keys[s.Layer] }) {
		t.Fatalf("%s the layers are %+v, want the keys the test began with %v, each current", when, states, keys)
	}
}
