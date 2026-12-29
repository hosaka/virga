package suite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga"
	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/layerkey"
	"hosaka.cc/virga/internal/layerset"
	"hosaka.cc/virga/internal/substrate"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/topology"
)

// KeptPlace is the place whose kept environment has the name, and false for a name that no kept environment has.
func KeptPlace(name string) (int, bool) {
	number := 1

	suffix, numbered := strings.CutPrefix(name, keptIn(1)+"-")
	if numbered {
		number, _ = strconv.Atoi(suffix)
	}

	if number < 1 || keptIn(number) != name {
		return 0, false
	}

	return number, true
}

// keptIn is the environment kept between runs in the place number, for the tests that start from a layer.
func keptIn(number int) string {
	if number == 1 {
		return "sys-kept"
	}

	return fmt.Sprintf("sys-kept-%d", number)
}

// keptUsed is whether a test of this run took the kept environment.
var keptUsed bool

// keptSetup is the setup the kept environment of the name is built with.
func keptSetup(name string) virga.Setup {
	top := topology.Reference()
	top.Name = name

	return virga.Setup{Modules: Modules(), Layers: []layer.Layer{cluster.Clustered}, Topology: top}
}

// KeptAt takes the kept environment of the process's place and leaves it stopped at l on the release under test, unlocked, holding no snapshot but the current ones of installed and clustered, and points harness.Start at it for the rest of the test. It repeats harness.Start up to Ensure, so a change to harness.Start has to reach it.
func KeptAt(t *testing.T, l layer.Layer) *env.Env {
	t.Helper()

	needPlace(t)

	keptUsed = true

	name := keptIn(own.number)
	version := Release(t)

	t.Setenv("VIRGA_ENV", name)
	t.Setenv("VIRGA_RELEASE", version)
	t.Setenv("VIRGA_REUSE_STALE", "")

	h := Host(t)

	r, err := engine.Start(engine.Options{Out: t.Output(), Modules: Modules()})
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

	releases := Store()
	releases.Client = &http.Client{Transport: r.Transport(http.DefaultTransport)}

	s := keptSetup(name)
	layers := engine.Layers{Known: s.Layers, Topology: s.Topology.WithoutHardware(), Release: version, Store: releases, Code: layerkey.NewHasher("")}

	e, err := r.Ensure(t.Context(), h, engine.Want{
		Name:     name,
		Settings: Settings(t),
		Layer:    l.Name(),
		Command:  "go test " + t.Name(),
		Layers:   layers,
	})
	if err == nil {
		err = dropOthers(t.Context(), r, e, layers)
	}

	if e != nil {
		err = errors.Join(err, e.Unlock())
	}

	if err != nil {
		t.Fatalf("environment %s at layer %s: %v\nlog: %s", name, l.Name(), err, log)
	}

	return e
}

// dropOthers deletes every snapshot of e that isn't current, and every named one, with a line for each.
func dropOthers(ctx context.Context, r *engine.Run, e *env.Env, layers engine.Layers) error {
	pruned, err := r.PruneLayers(ctx, e, layers)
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
		_, known := layerset.Find(layers.Known, ref.Name)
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
func sayDeleted(r *engine.Run, refs []env.LayerRef) {
	for _, ref := range refs {
		r.Say("layer", fmt.Sprintf("layer %s: deleted, key %.12s", ref.Name, ref.Key))
	}
}

// stopLeft stops the machines of every kept environment that no other process has. mine is the place c gave this process.
func stopLeft(c claim, mine int) error {
	h, err := substrate.Connect()
	if err != nil {
		return err
	}

	projects, err := h.Projects()
	if err != nil {
		return err
	}

	for _, p := range projects {
		name := strings.TrimPrefix(p.Name(), env.ProjectName(""))

		number, kept := KeptPlace(name)

		switch {
		case !kept:
			continue
		case number == mine:
			err = stopKept(h, name)
		default:
			err = stopIdle(h, c, number)
		}

		if err != nil {
			return fmt.Errorf("stopping environment %s: %w", name, err)
		}
	}

	return nil
}

// stopIdle stops the machines of the kept environment of the place number, unless somebody holds the place.
func stopIdle(h *substrate.Host, c claim, number int) error {
	p, err := c.idle(number)
	if err != nil || p == nil {
		return err
	}

	return errors.Join(stopKept(h, keptIn(number)), p.release())
}

// stopOwn stops the machines of the kept environment of this process's place, logged where the place's next process doesn't look for its runs.
func stopOwn() error {
	err := useState(0)
	if err != nil {
		return err
	}

	h, err := substrate.Connect()
	if err != nil {
		return err
	}

	return stopKept(h, keptIn(own.number))
}

// stopKept stops the machines of the kept environment of the name by force, unless the host has none or another process holds its lock.
func stopKept(h *substrate.Host, name string) error {
	e, err := env.Open(h, name)
	if errors.Is(err, env.ErrNotFound) {
		return nil
	}

	// ErrSchema already says to delete it. For any other error virga env delete can't open it here either.
	if err != nil && !errors.Is(err, env.ErrSchema) {
		return fmt.Errorf("%w. Delete it on the branch that created it: go run ./cmd/virga env delete %s", err, name)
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

	r, err := engine.Start(engine.Options{Out: io.Discard, Modules: Modules()})
	if err != nil {
		return errors.Join(err, e.Unlock())
	}

	return errors.Join(r.StopEnv(context.Background(), e, true), r.Close(), e.Unlock())
}

// OnEnv is an environment and the setup a test runs command lines on it with.
type OnEnv struct {
	Name  string
	Setup virga.Setup
}

// Kept is the kept environment of the process's place, which KeptAt has to have made.
func Kept(t *testing.T) OnEnv {
	t.Helper()

	if !keptUsed {
		t.Fatal("this process has no kept environment, call suite.KeptAt before suite.Kept")
	}

	name := keptIn(own.number)

	return OnEnv{Name: name, Setup: keptSetup(name)}
}

// Virga runs a command line with the setup's modules, layers and topology.
func (c OnEnv) Virga(t *testing.T, args ...string) (int, string, string) {
	t.Helper()

	return RunVirga(t.Context(), t, c.Config(), args...)
}

// Config has the setup's modules, layers and topology, so --env names the environment.
func (c OnEnv) Config() cli.Config {
	return cli.Config{Modules: c.Setup.Modules, Topology: c.Setup.Topology, Layers: c.Setup.Layers}
}

// RequireCode runs a command line and checks its exit code.
func (c OnEnv) RequireCode(t *testing.T, want int, args ...string) {
	t.Helper()

	code, stdout, stderr := c.Virga(t, args...)
	if code != want {
		t.Fatalf("%s = %d, %q, %q, want %d", strings.Join(args, " "), code, stdout, stderr, want)
	}
}

// Layers are the environment's layers as env snapshot list --format json prints them.
func (c OnEnv) Layers(t *testing.T) []engine.LayerState {
	t.Helper()

	code, stdout, stderr := c.Virga(t, "env", "snapshot", "list", "--format", "json")
	if code != 0 {
		t.Fatalf("env snapshot list = %d, %q, want 0", code, stderr)
	}

	return LayerStates(t, stdout)
}

// LayerStates are the layers in what env snapshot list --format json printed.
func LayerStates(t *testing.T, stdout string) []engine.LayerState {
	t.Helper()

	var states []engine.LayerState

	err := json.Unmarshal([]byte(stdout), &states)
	if err != nil {
		t.Fatalf("env snapshot list --format json: %v", err)
	}

	return states
}

// Mine is the environment's one snapshot of the named layer mine.
func (c OnEnv) Mine(t *testing.T) engine.LayerState {
	t.Helper()

	states := c.Layers(t)
	named := slices.DeleteFunc(slices.Clone(states), func(s engine.LayerState) bool { return s.Layer != "mine" })

	if len(named) != 1 {
		t.Fatalf("the layers are %+v, want mine once", states)
	}

	return named[0]
}

// Shown is what the steps read of env show's document.
type Shown struct {
	Release string        `json:"release"`
	Layer   *env.LayerRef `json:"layer"`
}

// Show is env show's document of the environment, as JSON.
func (c OnEnv) Show(t *testing.T) Shown {
	t.Helper()

	code, stdout, stderr := c.Virga(t, "env", "show", "--format", "json")
	if code != 0 {
		t.Fatalf("env show = %d, %q, want 0", code, stderr)
	}

	var doc Shown

	err := json.Unmarshal([]byte(stdout), &doc)
	if err != nil {
		t.Fatalf("env show --format json: %v", err)
	}

	return doc
}

// RequireMachines checks through the raw client that every machine of the environment has the status.
func (c OnEnv) RequireMachines(t *testing.T, status api.StatusCode) {
	t.Helper()

	instances, err := Raw(t).UseProject(env.ProjectName(c.Name)).GetInstances(api.InstanceTypeAny)
	if err != nil {
		t.Fatalf("raw GetInstances: %v", err)
	}

	if len(instances) != len(c.Setup.Topology.Nodes) || slices.ContainsFunc(instances, func(i api.Instance) bool { return i.StatusCode != status }) {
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

// RequireLost checks that env show lists nodes as lost, and no other.
func (c OnEnv) RequireLost(t *testing.T, nodes ...string) {
	t.Helper()

	code, stdout, stderr := c.Virga(t, "env", "show", c.Name, "--format", "json")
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

// RequireKeys checks that the layers are empty, installed and clustered, each current with its key in keys.
func (c OnEnv) RequireKeys(t *testing.T, keys map[string]string, when string) {
	t.Helper()

	states := c.Layers(t)
	if len(states) != 3 || slices.ContainsFunc(states, func(s engine.LayerState) bool { return !s.Current || s.Key != keys[s.Layer] }) {
		t.Fatalf("%s the layers are %+v, want the keys the test began with %v, each current", when, states, keys)
	}
}
