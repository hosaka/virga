package engine_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/internal/install"
	"hosaka.cc/virga/internal/layerkey"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/seam"
	"hosaka.cc/virga/topology"
)

// chainNames are the layers chain builds, in order.
var chainNames = []string{"empty", "installed", "clustered"}

// chain is the wanted manifests of empty, installed and clustered with those keys, each with one input of its key.
func chain(keys ...string) []layerkey.Manifest {
	var wanted []layerkey.Manifest

	for i, key := range keys {
		m := layerkey.Manifest{Layer: chainNames[i], Key: key, Inputs: []layerkey.Input{{Name: "the input of " + chainNames[i], Hash: key}}}
		if i > 0 {
			m.Below, m.BelowKey = chainNames[i-1], keys[i-1]
		}

		wanted = append(wanted, m)
	}

	return wanted
}

// storedAt is a stored manifest of the layer with that key, taken then.
func storedAt(name, key string, taken time.Time) layerkey.Manifest {
	m := layerkey.Manifest{Layer: name, Key: key, Inputs: []layerkey.Input{{Name: "the input of " + name, Hash: key}}, Taken: taken}

	i := slices.Index(chainNames, name)
	if i > 0 {
		m.Below = chainNames[i-1]
	}

	return m
}

// stored are the stored manifests of empty, installed and clustered with those keys, taken at noon.
func stored(keys ...string) []layerkey.Manifest {
	noon := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	var ms []layerkey.Manifest
	for i, key := range keys {
		ms = append(ms, storedAt(chainNames[i], key, noon))
	}

	return ms
}

// undeclaredOn is the stored manifest of layer gone, built on below by a setup that declared it.
func undeclaredOn(below layerkey.Manifest) layerkey.Manifest {
	return layerkey.Manifest{Layer: "gone", Key: "g1", Below: below.Layer, BelowKey: below.Key, Inputs: []layerkey.Input{{Name: "the arguments of x.y", Hash: "a1"}}}
}

// layers are the names of the manifests.
func layers(ms []layerkey.Manifest) []string {
	names := []string{}
	for _, m := range ms {
		names = append(names, m.Layer)
	}

	return names
}

func TestRecreating(t *testing.T) {
	for _, empty := range []string{"e", "f"} {
		line := engine.Recreating(chain(empty)[0], stored("e", "i"))
		if !strings.Contains(line, "creating it again") || !strings.Contains(line, "named layers") {
			t.Fatalf("recreating with empty's key %s says %q, want it to say the named layers go with the environment", empty, line)
		}
	}
}

func TestOrigin(t *testing.T) {
	in, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	t.Chdir(in)

	for dir, want := range map[string]string{
		"":                        in,
		"virga":                   in,
		"/srv/lab/virga":          "/srv/lab",
		"/srv/examples/ovn/virga": "/srv/examples/ovn",
	} {
		got, err := engine.Origin(dir)
		if err != nil || got != want {
			t.Errorf("origin(%q) = %q, %v, want %q", dir, got, err, want)
		}
	}
}

func TestRouteTo(t *testing.T) {
	noon := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	wanted := chain("e1", "i1", "c1")

	for _, tc := range []struct {
		name                string
		wanted, stored      []layerkey.Manifest
		rebuild, reuseStale bool
		recreate            bool
		restore             string // the layer and key restored, "" for none
		stale               bool
		build               []string
	}{
		{name: "all current", wanted: wanted, stored: stored("e1", "i1", "c1"), restore: "clustered c1", build: []string{}},
		{name: "clustered stale", wanted: wanted, stored: stored("e1", "i1", "c0"), restore: "installed i1", build: []string{"clustered"}},
		{name: "installed stale", wanted: wanted, stored: stored("e1", "i0", "c0"), restore: "empty e1", build: []string{"installed", "clustered"}},
		{name: "empty stale", wanted: wanted, stored: stored("e0", "i0", "c0"), recreate: true, build: []string{"installed", "clustered"}},
		{name: "nothing stored", wanted: wanted, recreate: true, build: []string{"installed", "clustered"}},
		{name: "rebuild", wanted: wanted, stored: stored("e1", "i1", "c1"), rebuild: true, restore: "installed i1", build: []string{"clustered"}},
		{name: "rebuild empty", wanted: chain("e1"), stored: stored("e1"), rebuild: true, recreate: true, build: []string{}},
		{
			name: "reuse the newest stale", wanted: wanted, reuseStale: true,
			stored:  append(stored("e1", "i1", "c0"), storedAt("clustered", "c9", noon.Add(time.Hour))),
			restore: "clustered c9", stale: true, build: []string{},
		},
		{name: "reuse with none of the name", wanted: wanted, stored: stored("e1", "i1"), reuseStale: true, restore: "installed i1", build: []string{"clustered"}},
		{name: "reuse when current", wanted: wanted, stored: stored("e1", "i1", "c1"), reuseStale: true, restore: "clustered c1", build: []string{}},
		{name: "no keys", wanted: chain("", "", ""), stored: stored("e1", "i1", "c1"), recreate: true, build: []string{"installed", "clustered"}},
		{name: "no keys, reuse", wanted: chain("", "", ""), stored: stored("e1", "i1", "c1"), reuseStale: true, restore: "clustered c1", stale: true, build: []string{}},
	} {
		r := engine.RouteTo(tc.wanted, tc.stored, tc.rebuild, tc.reuseStale)

		restore := ""
		if r.Restore != nil {
			restore = r.Restore.Layer + " " + r.Restore.Key
		}

		if r.Recreate != tc.recreate || restore != tc.restore || (len(r.Stale) > 0) != tc.stale || !slices.Equal(layers(r.Build), tc.build) {
			t.Errorf("%s: routeTo = recreate %t, restore %q, stale %q, build %q, want recreate %t, restore %q, stale %t, build %q",
				tc.name, r.Recreate, restore, r.Stale, layers(r.Build), tc.recreate, tc.restore, tc.stale, tc.build)
		}
	}
}

func TestWhole(t *testing.T) {
	e1, i1, c1 := "1111111111110000", "2222222222220000", "3333333333330000"

	manifests := map[env.LayerRef]json.RawMessage{}
	for _, m := range stored(e1, i1, c1) {
		doc, err := json.Marshal(m)
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}

		manifests[env.LayerRef{Name: m.Layer, Key: m.Key}] = doc
	}

	snapshots := []string{"empty", env.SnapshotName(env.LayerRef{Name: "installed", Key: i1})}

	got, err := engine.Whole(manifests, snapshots)
	if err != nil || !slices.Equal(layers(got), []string{"empty", "installed"}) {
		t.Fatalf("whole() = %q, %v, want empty and installed", layers(got), err)
	}

	manifests[env.LayerRef{Name: "clustered", Key: c1}] = json.RawMessage("{")
	snapshots = append(snapshots, env.SnapshotName(env.LayerRef{Name: "clustered", Key: c1}))

	_, err = engine.Whole(manifests, snapshots)
	if err == nil || !strings.Contains(err.Error(), "clustered") || !strings.Contains(err.Error(), c1) {
		t.Fatalf("whole() with a manifest that isn't JSON = %v, want an error that names clustered and %s", err, c1)
	}
}

func TestCurrent(t *testing.T) {
	noon := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	wanted := map[string]string{"empty": "e1", "installed": "i1", "clustered": "c1"}

	c1, c0 := storedAt("clustered", "c1", noon), storedAt("clustered", "c0", noon)
	mine := layerkey.NamedManifest("mine", c1, nil)
	more := layerkey.NamedManifest("more", mine, nil)
	old := layerkey.NamedManifest("old", c0, nil)
	older := layerkey.NamedManifest("older", old, nil)
	orphan := layerkey.NamedManifest("orphan", storedAt("clustered", "c7", noon), nil)
	gone := undeclaredOn(c1)
	onGone := layerkey.NamedManifest("on-gone", gone, nil)

	all := []layerkey.Manifest{c1, c0, mine, more, old, older, orphan, gone, onGone}

	for _, tc := range []struct {
		name string
		m    layerkey.Manifest
		want bool
	}{
		{"clustered c1", c1, true},
		{"clustered c0", c0, false},
		{"a named layer on c1", mine, true},
		{"a named layer on that", more, true},
		{"a named layer on c0", old, false},
		{"a named layer on that", older, false},
		{"a named layer whose manifest below isn't stored", orphan, false},
		{"a layer the setup no longer declares, on c1", gone, false},
		{"a named layer on that", onGone, false},
	} {
		got := engine.Current(tc.m, all, wanted)
		if got != tc.want {
			t.Errorf("current(%s) = %t, want %t", tc.name, got, tc.want)
		}
	}
}

func TestChangedNamesAnUndeclaredLayer(t *testing.T) {
	c1 := storedAt("clustered", "c1", time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC))
	gone := undeclaredOn(c1)
	onGone := layerkey.NamedManifest("on-gone", gone, nil)

	want := []string{"layer gone is no longer one the setup declares"}

	for _, m := range []layerkey.Manifest{gone, onGone} {
		got := engine.Changed(m, []layerkey.Manifest{c1, gone, onGone}, map[string][]layerkey.Manifest{"clustered": chain("e1", "i1", "c1")})
		if !slices.Equal(got, want) {
			t.Errorf("changed(%s) = %q, want %q", m.Layer, got, want)
		}
	}
}

func TestOlderKeys(t *testing.T) {
	noon := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	c1 := storedAt("clustered", "c1", noon)

	old := layerkey.NamedManifest("mine", storedAt("clustered", "c0", noon), nil)
	newMine := layerkey.NamedManifest("mine", c1, []layerkey.Input{{Name: "the tests of example.test/p", Hash: "t1"}})
	other := layerkey.NamedManifest("other", c1, nil)
	onInstalled := layerkey.NamedManifest("mine", storedAt("installed", "i1", noon), nil)

	got := engine.OlderKeys([]layerkey.Manifest{c1, old, newMine, other, onInstalled}, newMine)
	want := []env.LayerRef{{Name: "mine", Key: old.Key}}

	if !slices.Equal(got, want) {
		t.Fatalf("olderKeys(mine) = %v, want the old mine on clustered alone, %v", got, want)
	}
}

func TestCheckTakenOn(t *testing.T) {
	noon := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	known := []layer.Layer{layer.New("clustered", layer.Installed)}
	clustered := storedAt("clustered", "c1", noon)

	for _, on := range []layerkey.Manifest{storedAt("installed", "i1", noon), clustered} {
		err := engine.CheckTakenOn(known, "two", on)
		if err != nil {
			t.Errorf("checkTakenOn(%s) = %v, want nil", on.Layer, err)
		}
	}

	refused := map[string]layerkey.Manifest{
		"the environment runs from the layer mine, which Virga doesn't build here, so no test could start from two. First go back to one of the layers installed, clustered": layerkey.NamedManifest("mine", clustered, nil),
		"the environment runs from the layer empty, whose machines have no system, so no test could start from two. First go back to one of the layers installed, clustered": storedAt("empty", "e1", noon),
	}

	for want, on := range refused {
		err := engine.CheckTakenOn(known, "two", on)
		if !errors.Is(err, engine.ErrRefused) || !strings.Contains(err.Error(), want) {
			t.Errorf("checkTakenOn(%s) = %v, want a refusal that says %q", on.Layer, err, want)
		}
	}
}

func TestRouteToANamedLayer(t *testing.T) {
	noon := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	clustered := storedAt("clustered", "c1", noon)

	// mine is the named layer on clustered taken by tests whose hash is code, then.
	mine := func(code string, taken time.Time) layerkey.Manifest {
		m := layerkey.NamedManifest("mine", clustered, []layerkey.Input{{Name: "the tests of example.test/p", Hash: code}})
		m.Taken = taken

		return m
	}

	k1, k2 := mine("t1", noon), mine("t2", noon.Add(time.Hour))
	others := []layerkey.Manifest{clustered, layerkey.NamedManifest("other", clustered, nil)}

	m, stale, err := engine.RouteToNamed(k1, append(others, k1), false, "lab")
	if err != nil || m == nil || m.Key != k1.Key || stale != nil {
		t.Fatalf("routeToNamed(mine at its key) = %v, %q, %v, want it restored by its key", m, stale, err)
	}

	stored := append(others, k1, mine("t0", noon.Add(-time.Hour)))

	_, _, err = engine.RouteToNamed(k2, stored, false, "lab")
	if !errors.Is(err, engine.ErrRefused) || !strings.Contains(err.Error(), `c.Snapshot(t, "mine")`) || !strings.Contains(err.Error(), "VIRGA_REUSE_STALE") ||
		!strings.Contains(err.Error(), "environment lab") || !strings.Contains(err.Error(), "the tests of example.test/p changed") {
		t.Errorf("routeToNamed(mine at another key) = %v, want a refusal in environment lab that says what changed and names c.Snapshot and VIRGA_REUSE_STALE", err)
	}

	m, stale, err = engine.RouteToNamed(k2, stored, true, "lab")
	if err != nil || m == nil || m.Key != k1.Key || !slices.Equal(stale, []string{"the tests of example.test/p changed"}) {
		t.Errorf("routeToNamed(mine at another key, reusing a stale one) = %v, %q, %v, want the newest restored, saying what changed", m, stale, err)
	}

	_, _, err = engine.RouteToNamed(k2, others, true, "lab")
	if !errors.Is(err, engine.ErrRefused) || !strings.Contains(err.Error(), "none was taken") {
		t.Errorf("routeToNamed(mine, none stored) = %v, want a refusal that says none was taken", err)
	}

	want, codeErr := engine.NamedWant("mine", clustered, k1.Inputs, nil)
	if want.Key != k1.Key || codeErr != nil {
		t.Errorf("namedWant(mine, t1) = key %q, %v, want %q", want.Key, codeErr, k1.Key)
	}

	// The command line takes a named layer of no code, which only a stale reuse restores for a test that couldn't tell its own.
	byHand := layerkey.NamedManifest("mine", clustered, nil)

	want, codeErr = engine.NamedWant("mine", clustered, nil, nil)
	_, _, err = engine.RouteToNamed(want, append(others, byHand), false, "lab")

	if want.Key != "" || !errors.Is(codeErr, layerkey.ErrUnknownCode) || !errors.Is(err, engine.ErrRefused) {
		t.Errorf("namedWant(mine, no code) = key %q, %v, then routeToNamed with a snapshot of no code = %v, want no key, ErrUnknownCode and a refusal", want.Key, codeErr, err)
	}

	_, _, err = engine.RouteToNamed(k1, append(others, byHand), false, "lab")
	if !errors.Is(err, engine.ErrRefused) || !strings.Contains(err.Error(), "it was taken with virga env snapshot create, which keys no test's code") {
		t.Errorf("routeToNamed(mine at a test's key) with a snapshot of no code = %v, want a refusal that says virga env snapshot create took it", err)
	}

	unknown := fmt.Errorf("%w: it is a development build run outside its source", layerkey.ErrUnknownCode)

	want, codeErr = engine.NamedWant("mine", clustered, k1.Inputs, unknown)
	if want.Key != "" || !errors.Is(codeErr, unknown) {
		t.Errorf("namedWant(mine, t1) on layers of unknown code = key %q, %v, want no key and %v", want.Key, codeErr, unknown)
	}
}

func TestAbandonUnfinished(t *testing.T) {
	state := t.TempDir()
	id := "20261220-120000-0000000a"
	dir := writeRecord(t, state, engine.Record{ID: id, Operation: "test.op", Cluster: "env:a:1", Target: "a", Status: engine.Unfinished})

	r, out := start(t, engine.Options{StateDir: state})

	err := r.AbandonUnfinished("env:a:1")

	rec, getErr := r.Records().Get(id)
	if err != nil || getErr != nil || rec.Status != engine.Abandoned || !strings.Contains(out.String(), id) || !strings.Contains(out.String(), "abandoned") {
		t.Fatalf("abandonUnfinished() = %v, then the record %+v, %v and the output %q, want it abandoned with a line that names %s", err, rec, getErr, out, id)
	}

	out.Reset()

	err = r.AbandonUnfinished("env:a:1")
	if err != nil || out.Len() != 0 {
		t.Fatalf("abandonUnfinished() with no unfinished record = %v with the output %q, want nil and nothing printed", err, out)
	}

	holder, err := engine.HolderOf(os.Getpid())
	if err != nil {
		t.Fatalf("HolderOf: %v", err)
	}

	editRecord(t, dir, func(rec *engine.Record) { rec.Status, rec.Holder = engine.Unfinished, holder })

	err = r.AbandonUnfinished("env:a:1")

	rec, getErr = r.Records().Get(id)
	if !errors.Is(err, engine.ErrRefused) || getErr != nil || rec.Status != engine.Unfinished {
		t.Fatalf("abandonUnfinished() of a record this process holds = %v, then the record %+v, %v, want ErrRefused and it still unfinished", err, rec, getErr)
	}
}

func TestAfterChange(t *testing.T) {
	refusal := fmt.Errorf("layer clustered: %w", fmt.Errorf("%w: gate topology: no nodes", engine.ErrRefused))

	err := engine.AfterChange(refusal)
	if err.Error() != "layer clustered: refused after the environment changed: gate topology: no nodes" || errors.Is(err, engine.ErrRefused) {
		t.Fatalf("AfterChange(%q) = %q, a refusal %t, want it said after the change and no refusal", refusal, err, errors.Is(err, engine.ErrRefused))
	}

	err = engine.AfterChange(errors.New("boom"))
	if err.Error() != "boom" {
		t.Fatalf("AfterChange(boom) = %q, want boom", err)
	}

	for _, waited := range []error{engine.ErrTimeout, engine.ErrStalled} {
		refused := fmt.Errorf("wait w: %w, %w, %w", waited, engine.ErrRefused, env.ErrLocked)

		err = engine.AfterChange(refused)
		if !errors.Is(err, waited) || errors.Is(err, engine.ErrRefused) || errors.Is(err, env.ErrLocked) {
			t.Fatalf("AfterChange(%q) = %q, want it to match %q alone", refused, err, waited)
		}
	}
}

func TestCheckNoneLost(t *testing.T) {
	err := engine.CheckNoneLost("lab", []string{})
	if err != nil {
		t.Fatalf("checkNoneLost(none lost) = %v, want nil", err)
	}

	err = engine.CheckNoneLost("lab", []string{"node-1", "node-3"})
	if !errors.Is(err, engine.ErrRefused) || !strings.Contains(err.Error(), "environment lab has nodes that are lost: node-1, node-3. ") ||
		!strings.Contains(err.Error(), "with virga env reinstall <node> lab") {
		t.Fatalf("checkNoneLost(node-1 and node-3 lost) = %v, want a refusal that names them and virga env reinstall", err)
	}
}

// former is a module that owns form, the operation that builds clustered.
type former struct {
	worldModule

	form *op.Operation[struct{}]
}

func (former) Name() string {
	return "former"
}

func (f former) Operations() []op.Definition {
	return []op.Definition{f.form}
}

// coder is a layerkey.Coder whose every package has one hash.
type coder struct{}

func (coder) Code(roots [][]string) ([][]layerkey.Input, error) {
	code := make([][]layerkey.Input, len(roots))
	for i, of := range roots {
		for _, root := range of {
			code[i] = append(code[i], layerkey.Input{Name: "package " + root, Hash: "h"})
		}
	}

	return code, nil
}

// boundTo is staged as layerkey.Data takes it, with the test's context.
func boundTo(t *testing.T, staged func(context.Context) ([]layerkey.Input, []string, error)) func() ([]layerkey.Input, []string, error) {
	return func() ([]layerkey.Input, []string, error) { return staged(t.Context()) }
}

// unknownCoder is a binary that can't tell its code.
type unknownCoder struct{}

func (unknownCoder) Code(roots [][]string) ([][]layerkey.Input, error) {
	return nil, layerkey.ErrUnknownCode
}

func TestABinaryOfUnknownCodeSaysWhereToRunIt(t *testing.T) {
	const release = "202612151427"

	top := fake.Topology(t, "name: lab\nnodes: [{name: node-1}]\n")
	f := former{worldModule{w: newWorld()}, oneStep("form", nil, nil)}
	modules := []module.Module{f}
	clustered := layer.New("clustered", layer.Installed, f.form.With(struct{}{}))

	taken, err := layerkey.Wanted(clustered, layerkey.Data{Topology: top, Release: release, Host: env.Settings{}}, modules, coder{})
	if err != nil {
		t.Fatalf("Wanted: %v", err)
	}

	_, connected := hostOf(t, top, release, taken)

	e, err := env.Open(connected, "lab")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	r, _ := start(t, engine.Options{StateDir: t.TempDir(), Modules: modules})
	layers := engine.Layers{Known: []layer.Layer{clustered}, Topology: top, Code: unknownCoder{}}

	_, pruneErr := r.PruneLayers(t.Context(), e, layers)

	for name, err := range map[string]error{"a restore": r.RestoreLayer(t.Context(), e, layers, "clustered", false), "a prune": pruneErr} {
		if !errors.Is(err, engine.ErrRefused) || !strings.Contains(err.Error(), "in the directory of its source code") {
			t.Errorf("%s = %v, want a refusal that says where to run this virga", name, err)
		}
	}
}

func TestALayerWhoseRepositoryCannotBeStagedHasNoKey(t *testing.T) {
	const release = "202612151427"

	top := fake.Topology(t, "name: lab\nnodes: [{name: node-1}]\n")
	f, s := former{worldModule{w: newWorld()}, oneStep("form", nil, nil)}, newStager(nil)
	modules := []module.Module{f, s}

	clustered := layer.New("clustered", layer.Installed, f.form.With(struct{}{}))
	platform := layer.New("platform", clustered, s.apply.With(struct{}{}))
	above := layer.New("above", platform, f.form.With(struct{}{}))

	layersFrom := func(dir string) engine.Layers {
		return engine.Layers{Known: []layer.Layer{clustered, platform, above}, Topology: top, Code: coder{}, Staged: engine.Staged(infra(), dir)}
	}

	checkedOut := checkout(t, infraFiles())

	taken, err := layerkey.Wanted(above, layerkey.Data{Topology: top, Release: release, Host: env.Settings{}, Staged: boundTo(t, engine.Staged(infra(), checkedOut))}, modules, coder{})
	if err != nil {
		t.Fatalf("Wanted: %v", err)
	}

	mine := layerkey.NamedManifest("mine", taken[3], []layerkey.Input{{Name: "the tests", Hash: "t"}})
	h, connected := hostOf(t, top, release, append(taken, mine))

	e, err := env.Open(connected, "lab")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	outside := adapterIn(t, infraFiles())
	refusal := filepath.Dir(outside) + " isn't in a git checkout, and Virga stages only what git lists. Run git init there, nothing needs committing"

	for dir, stale := range map[string][]string{checkedOut: nil, outside: {"platform", "above", "mine"}} {
		states, err := engine.LayerStates(t.Context(), e, modules, dir, layersFrom(dir))
		if err != nil || len(states) != 6 {
			t.Fatalf("LayerStates() = %+v, %v, want the six layers", states, err)
		}

		for _, state := range states {
			wantStale := slices.Contains(stale, state.Layer)
			if state.Current == wantStale || wantStale && !slices.Equal(state.Changed, []string{refusal}) {
				t.Errorf("LayerStates() from %s has %+v, want stale %t with the refusal as the one reason", dir, state, wantStale)
			}
		}
	}

	// run is a new run from outside the checkout.
	run := func() (*engine.Run, *bytes.Buffer) {
		out := &bytes.Buffer{}

		r, err := engine.Start(engine.Options{StateDir: t.TempDir(), Out: out, Modules: modules, Dir: outside, Seam: infra()})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}

		t.Cleanup(func() { _ = r.Close() })

		return r, out
	}

	want := func(w engine.Want) engine.Want {
		w.Name, w.Command, w.Layers = "lab", "a test", layersFrom(outside)

		return w
	}

	named := &engine.Named{Below: "platform", Code: []layerkey.Input{{Name: "the tests", Hash: "t"}}}

	for name, do := range map[string]func(r *engine.Run) error{
		"a restore": func(r *engine.Run) error {
			return r.RestoreLayer(t.Context(), e, layersFrom(outside), "platform", false)
		},
		"a prune": func(r *engine.Run) error {
			_, err := r.PruneLayers(t.Context(), e, layersFrom(outside))

			return err
		},
		"a build": func(r *engine.Run) error {
			_, err := r.Ensure(t.Context(), connected, want(engine.Want{Layer: "platform"}))

			return err
		},
		"a rebuild above it": func(r *engine.Run) error {
			_, err := r.Ensure(t.Context(), connected, want(engine.Want{Layer: "above", Rebuild: true}))

			return err
		},
		"a named layer on it": func(r *engine.Run) error {
			_, err := r.Ensure(t.Context(), connected, want(engine.Want{Layer: "mine", Named: named}))

			return err
		},
	} {
		r, _ := run()

		err := do(r)
		if !errors.Is(err, engine.ErrRefused) || !strings.Contains(err.Error(), refusal) || strings.Contains(err.Error(), "source code") || strings.Contains(err.Error(), "env rebuild") {
			t.Errorf("%s = %v, want a refusal with the repository's alone", name, err)
		}

		if strings.Contains(err.Error(), "--reuse-stale") != (name == "a restore") {
			t.Errorf("%s = %v, want --reuse-stale named by the restore alone", name, err)
		}
	}

	if len(h.restored) != 0 {
		t.Fatalf("the refusals restored %q, want nothing", h.restored)
	}

	r, _ := run()

	err = r.RestoreLayer(t.Context(), e, layersFrom(outside), "clustered", false)
	if err != nil {
		t.Errorf("a restore of clustered = %v, want nil", err)
	}

	reused := "reused: " + refusal + "\n"

	r, out := run()

	err = r.RestoreLayer(t.Context(), e, layersFrom(outside), "platform", true)
	if err != nil || !strings.HasSuffix(out.String(), reused) {
		t.Errorf("a restore of platform that reuses a stale one = %v with the output %q, want it to end with %q", err, out, reused)
	}

	for _, w := range []engine.Want{{Layer: "platform", ReuseStale: true}, {Layer: "mine", Named: named, ReuseStale: true}} {
		r, out = run()

		_, err = r.Ensure(t.Context(), connected, want(w))
		if err != nil || !strings.HasSuffix(out.String(), reused) {
			t.Errorf("Ensure(%s) that reuses a stale one = %v with the output %q, want it to end with %q", w.Layer, err, out, reused)
		}
	}
}

// onLan is a module that needs the interface lan on every node.
type onLan struct{ worldModule }

func (onLan) Seeds(*topology.Topology, string) module.Seeds {
	return module.Seeds{Interfaces: []string{"lan"}}
}

func TestAnInstallRecordsTheInterfacesName(t *testing.T) {
	const release = "202612151427"

	top, modules := fake.Topology(t, "name: lab\nnodes: [{name: node-1}]\n"), []module.Module{onLan{worldModule{w: newWorld()}}}

	wanted, err := layerkey.Wanted(layer.Installed, layerkey.Data{Topology: top, Release: release, Host: env.Settings{}}, modules, coder{})
	if err != nil {
		t.Fatalf("Wanted: %v", err)
	}

	for _, tc := range []struct {
		fails error
		want  string
	}{{nil, "lan"}, {errors.New("boom"), "uplink"}} {
		_, connected := hostOf(t, top, release, wanted[:1])

		e, err := env.Open(connected, "lab")
		if err != nil {
			t.Fatalf("Open: %v", err)
		}

		engine.SetInstallAll(t, func(context.Context, *env.Env, install.Options) error { return tc.fails })

		target, _ := served(t)
		r, _ := start(t, engine.Options{Target: target, Modules: modules})

		err = r.Build(t.Context(), e, engine.Layers{Topology: top}, wanted[1])
		if !errors.Is(err, tc.fails) {
			t.Fatalf("the build of installed = %v, want %v", err, tc.fails)
		}

		e, err = env.Open(connected, "lab")
		if err != nil {
			t.Fatalf("Open after an install that ends with %v: %v", tc.fails, err)
		}

		if e.Interface != tc.want {
			t.Errorf("after an install that ends with %v the environment has the interface %s, want %s", tc.fails, e.Interface, tc.want)
		}

		if tc.fails != nil {
			continue
		}

		docs, err := e.Manifests()
		if err != nil {
			t.Fatalf("Manifests: %v", err)
		}

		var stored layerkey.Manifest

		err = json.Unmarshal(docs[env.LayerRef{Name: "installed", Key: wanted[1].Key}], &stored)
		if err != nil || stored.Interface != tc.want {
			t.Errorf("the manifest of installed has the interface %q, %v, want %s", stored.Interface, err, tc.want)
		}
	}
}

// onBridges is a module that needs the interface br0 on node-1 and br1 on every other node.
type onBridges struct{ worldModule }

func (onBridges) Seeds(_ *topology.Topology, node string) module.Seeds {
	if node == "node-1" {
		return module.Seeds{Interfaces: []string{"br0"}}
	}

	return module.Seeds{Interfaces: []string{"br1"}}
}

func TestAnInstallRefusesAnInterfaceThatDiffersByNode(t *testing.T) {
	const want = "the modules name the interface br0 for node-1 and br1 for node-2, and the nodes of a virtual environment have one name for it"

	top := fake.Topology(t, "name: lab\nnodes: [{name: node-1}, {name: node-2}]\n")
	_, connected := hostOf(t, top, "202612151427", nil)

	e, err := env.Open(connected, "lab")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	engine.SetInstallAll(t, func(context.Context, *env.Env, install.Options) error {
		t.Error("the nodes were installed")

		return nil
	})

	target, _ := served(t)
	r, _ := start(t, engine.Options{Target: target, Modules: []module.Module{onBridges{worldModule{w: newWorld()}}}})

	err = r.Build(t.Context(), e, engine.Layers{Topology: top}, layerkey.Manifest{Layer: "installed", Key: "i1"})
	if err == nil || err.Error() != want || e.Interface != "uplink" {
		t.Errorf("the build of installed = %v with the interface %s, want %s and uplink", err, e.Interface, want)
	}
}

func TestARestorePutsBackTheInterfacesName(t *testing.T) {
	const release = "202612151427"

	top := fake.Topology(t, "name: lab\nnodes: [{name: node-1}]\n")
	plain := []module.Module{worldModule{w: newWorld()}}
	lan := []module.Module{onLan{worldModule{w: newWorld()}}}

	// installedBy is the manifests of empty and of installed as modules build them, with recorded as the interface's name.
	installedBy := func(modules []module.Module, recorded string) []layerkey.Manifest {
		wanted, err := layerkey.Wanted(layer.Installed, layerkey.Data{Topology: top, Release: release, Host: env.Settings{}}, modules, coder{})
		if err != nil {
			t.Fatalf("Wanted: %v", err)
		}

		wanted[1].Interface = recorded

		return wanted
	}

	onUplink, onLAN := installedBy(plain, "uplink"), installedBy(lan, "lan")
	unnamed := installedBy(plain, "")

	type restore struct {
		modules    []module.Module
		reuseStale bool
		want       string
	}

	for name, tc := range map[string]struct {
		stored   []layerkey.Manifest
		restores []restore
	}{
		"each of two keys":           {append(onUplink, onLAN[1]), []restore{{lan, false, "lan"}, {plain, false, "uplink"}, {lan, false, "lan"}}},
		"a manifest without a name":  {append(unnamed, onLAN[1]), []restore{{lan, false, "lan"}, {plain, false, "uplink"}}},
		"a stale layer that is used": {onLAN, []restore{{plain, true, "lan"}}},
	} {
		t.Run(name, func(t *testing.T) {
			_, connected := hostOf(t, top, release, tc.stored)

			for i, restore := range tc.restores {
				e, err := env.Open(connected, "lab")
				if err != nil {
					t.Fatalf("Open: %v", err)
				}

				r, _ := start(t, engine.Options{StateDir: t.TempDir(), Modules: restore.modules})

				err = r.RestoreLayer(t.Context(), e, engine.Layers{Topology: top, Code: coder{}}, "installed", restore.reuseStale)
				if err != nil {
					t.Fatalf("restore %d: %v", i+1, err)
				}

				opened, err := env.Open(connected, "lab")
				if err != nil {
					t.Fatalf("Open: %v", err)
				}

				if e.Interface != restore.want || opened.Interface != restore.want {
					t.Errorf("after restore %d the environment has the interface %s and its project %s, want %s", i+1, e.Interface, opened.Interface, restore.want)
				}
			}
		})
	}
}

func TestALayersBuildHoldsWhatItStagesToItsKey(t *testing.T) {
	const release = "202612151427"

	top := fake.Topology(t, "name: lab\nnodes: [{name: node-1}]\n")

	for name, tc := range map[string]struct {
		build func(t *testing.T, root string, stage func() error) error // the layer's one step
		bound bool                                                      // whether a command is bound to the poweroff
		want  string                                                    // in the build's error, "" for a snapshot
	}{
		"another branch at the staging and the keyed one at the end": {
			build: func(t *testing.T, root string, stage func() error) error {
				t.Helper()
				write(t, filepath.Join(root, "main.tf"), "another branch")

				others := []string{"x.tf", "y.tf", "z.tf"}
				for _, name := range others {
					write(t, filepath.Join(root, name), "another branch's")
				}

				staged := stage()

				write(t, filepath.Join(root, "main.tf"), infraFiles()["infra/main.tf"])

				for _, name := range others {
					staged = errors.Join(staged, os.Remove(filepath.Join(root, name)))
				}

				return staged
			},
			want: "step s: staging the workspace: file infra/main.tf changed, file infra/x.tf is new, file infra/y.tf is new and 1 more since the layer's key was taken, so nothing was applied from the copy. Run virga test again, or virga env rebuild platform. Operation ",
		},
		"an edit after the staging": {
			build: func(t *testing.T, root string, stage func() error) error {
				t.Helper()

				err := stage()

				write(t, filepath.Join(root, "main.tf"), "an edit")

				return err
			},
		},
		"an edit between two stagings": {
			build: func(t *testing.T, root string, stage func() error) error {
				t.Helper()

				err := stage()
				if err != nil {
					return fmt.Errorf("the first staging: %w", err)
				}

				write(t, filepath.Join(root, "main.tf"), "an edit")

				return stage()
			},
			want: "step s: staging the workspace: file infra/main.tf changed since the layer's key was taken, so nothing was applied from the copy. Run virga test again, or virga env rebuild platform. Operation ",
		},
		"an edit before the staging, with a bound command": {
			build: func(t *testing.T, root string, stage func() error) error {
				t.Helper()
				write(t, filepath.Join(root, "main.tf"), "an edit")

				return stage()
			},
			bound: true,
			want:  "step s: staging the workspace: file infra/main.tf changed since the layer's key was taken, so nothing was applied from the copy. Run virga test again. Operation ",
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := checkout(t, infraFiles())
			root := filepath.Join(filepath.Dir(dir), "infra")

			s := newStager(func(ctx context.Context, a *plan.Action) error {
				return tc.build(t, root, func() error {
					w, err := a.Workspace(ctx)
					if err != nil {
						return err
					}

					return w.Close()
				})
			})

			planned := func(p *plan.Plan, _ *model.Cluster, _ struct{}) { p.Post("p", holds) }
			off := op.New(op.Spec[struct{}]{Name: "poweroff", Plan: planned})
			on := op.New(op.Spec[struct{}]{Name: "poweron", Plan: planned})
			modules := []module.Module{s, powerModule{worldModule: s.worldModule, off: off.With(struct{}{}), on: on.With(struct{}{})}}

			files, commands := map[op.Definition]string{}, map[op.Definition]engine.Command{}
			if tc.bound {
				script, _ := carryScript(t, "")
				files[off], commands[off] = script, engine.Command{Path: script}
			}

			platform := layer.New("platform", layer.Installed, s.apply.With(struct{}{}))
			staged := engine.Staged(infra(), dir)

			wanted, err := layerkey.Wanted(platform, layerkey.Data{Topology: top, Release: release, Host: env.Settings{}, Bound: files, Staged: boundTo(t, staged)}, modules, coder{})
			if err != nil {
				t.Fatalf("Wanted: %v", err)
			}

			h, connected := hostOf(t, top, release, wanted[:2])

			e, err := env.Open(connected, "lab")
			if err != nil {
				t.Fatalf("Open: %v", err)
			}

			// A build neither starts nor waits for a lost node.
			err = e.SetLost([]string{"node-1"})
			if err != nil {
				t.Fatalf("SetLost: %v", err)
			}

			target, _ := served(t)
			r, _ := start(t, engine.Options{Target: target, Modules: modules, Dir: dir, Seam: infra(), Facts: &seam.Facts{Name: "lab"}, Bound: commands})

			err = r.Build(t.Context(), e, engine.Layers{Known: []layer.Layer{platform}, Topology: top, Staged: staged}, wanted[2])
			if (err == nil) != (tc.want == "") || err != nil && !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the build = %v, want %q", err, tc.want)
			}

			taken := slices.Contains(h.snapshots, env.SnapshotName(env.LayerRef{Name: "platform", Key: wanted[2].Key}))
			if taken != (tc.want == "") {
				t.Errorf("the build took the snapshot %t, want %t", taken, tc.want == "")
			}

			write(t, filepath.Join(root, "main.tf"), "an edit after the build")

			w, err := r.Workspace(t.Context())
			if err != nil {
				t.Fatalf("a staging outside a build = %v, want it held to no key", err)
			}

			t.Cleanup(func() { _ = w.Close() })
		})
	}
}

func TestALayersBuildHoldsItsCommandsToItsKey(t *testing.T) {
	const (
		release = "202612151427"
		since   = " changed since the layer's key was taken, so it wasn't run. Run virga test again"
	)

	top := fake.Topology(t, "name: lab\nnodes: [{name: node-1}]\n")

	for name, tc := range map[string]struct {
		bound  string // the operation a command is bound to, "" for none
		edited string // the operation whose command is edited once the key is taken, "" for none
		want   string // how the build's error ends, "" for a snapshot
	}{
		"no edit":                    {bound: "poweroff"},
		"an edit to a bound command": {"poweroff", "poweroff", "the command bound to world.poweroff" + since},
		"an edit to an intent's own": {"poweroff", "form", "command carry.sh" + since},
		"an edit to an intent's own above a layer with a bound command": {"bootstrap", "form", "command carry.sh" + since},
		"an edit to an intent's own without a bound command":            {"", "form", "command carry.sh" + since + ", or virga env rebuild platform"},
	} {
		t.Run(name, func(t *testing.T) {
			formScript, formDir := carryScript(t, "")
			boundScript, boundDir := carryScript(t, "")
			scripts := map[string]string{"form": formScript, tc.bound: boundScript}

			posts := func(struct{}) []model.NamedCheck { return []model.NamedCheck{{Name: "p", Check: holds}} }
			form := op.New(op.Spec[struct{}]{Name: "form", Command: filepath.Base(formScript), Posts: posts})

			planned := func(p *plan.Plan, _ *model.Cluster, _ struct{}) { p.Post("p", holds) }
			off := op.New(op.Spec[struct{}]{Name: "poweroff", Plan: planned})
			on := op.New(op.Spec[struct{}]{Name: "poweron", Plan: planned})
			bootstrap := op.New(op.Spec[struct{}]{Name: "bootstrap", Plan: planned})

			files, commands := map[op.Definition]string{}, map[op.Definition]engine.Command{}
			if tc.bound != "" {
				bound := map[string]op.Definition{"poweroff": off, "bootstrap": bootstrap}[tc.bound]
				files[bound], commands[bound] = boundScript, engine.Command{Path: boundScript}
			}

			world := worldModule{w: newWorld()}
			modules := []module.Module{
				named{worldModule: world, name: "former", ops: []op.Definition{bootstrap, form}},
				powerModule{worldModule: world, off: off.With(struct{}{}), on: on.With(struct{}{})},
			}

			clustered := layer.New("clustered", layer.Installed, bootstrap.With(struct{}{}))
			platform := layer.New("platform", clustered, form.With(struct{}{}))

			wanted, err := layerkey.Wanted(platform, layerkey.Data{
				Topology: top, Release: release, Host: env.Settings{}, Dir: formDir, Bound: files,
			}, modules, coder{})
			if err != nil {
				t.Fatalf("Wanted: %v", err)
			}

			h, connected := hostOf(t, top, release, wanted[:3])
			powered(h, "node-1", true)

			e, err := env.Open(connected, "lab")
			if err != nil {
				t.Fatalf("Open: %v", err)
			}

			// A build neither starts nor waits for a lost node, and powers off the cluster of one that runs.
			err = e.SetLost([]string{"node-1"})
			if err != nil {
				t.Fatalf("SetLost: %v", err)
			}

			ran := filepath.Join(t.TempDir(), "ran")
			if tc.edited != "" {
				write(t, scripts[tc.edited], "#!/bin/sh\n: > '"+ran+"'\n")
			}

			target, _ := members(t, 0)
			r, out := start(t, engine.Options{Target: target, Modules: modules, Dir: formDir, Bound: commands})

			err = r.Build(t.Context(), e, engine.Layers{Known: []layer.Layer{clustered, platform}, Topology: top}, wanted[3])
			if (err == nil) != (tc.want == "") || err != nil && (!strings.HasSuffix(err.Error(), tc.want) || errors.Is(err, engine.ErrRefused)) {
				t.Errorf("the build = %v with the output %q, want the failure %q", err, lines(out), tc.want)
			}

			taken := slices.Contains(h.snapshots, env.SnapshotName(env.LayerRef{Name: "platform", Key: wanted[3].Key}))
			if taken != (tc.want == "") {
				t.Errorf("the build took the snapshot %t, want %t", taken, tc.want == "")
			}

			if tc.edited == "" {
				if exists(filepath.Join(formDir, "conf"))(nil) != nil || exists(filepath.Join(boundDir, "conf"))(nil) != nil {
					t.Errorf("the build printed %q, want both commands run", lines(out))
				}

				return
			}

			if exists(ran)(nil) == nil {
				t.Error("the build ran the edited command")
			}

			err = errors.Join(
				r.Operate(t.Context(), engine.Request{Name: "former.form", Intent: form.With(struct{}{})}),
				r.StopEnv(t.Context(), e, false),
			)
			if err != nil || exists(ran)(nil) != nil {
				t.Errorf("the operations outside a build = %v with the output %q, want the edited command run", err, lines(out))
			}
		})
	}
}

func TestALayerIsBuiltAndFoundThroughTheBindings(t *testing.T) {
	const release = "202612151427"

	target, _ := served(t)
	script, dir := carryScript(t, "")

	form := op.New(op.Spec[struct{}]{Name: "form", Plan: func(p *plan.Plan, _ *model.Cluster, _ struct{}) {
		p.Step(plan.Step{Name: "s", Do: func(context.Context, *plan.Action) error {
			t.Error("the build ran a step beside the bound command")

			return nil
		}})
		p.Post("p", holds)
	}})
	modules := []module.Module{former{worldModule{w: newWorld()}, form}}
	clustered := layer.New("clustered", layer.Installed, form.With(struct{}{}))

	top := fake.Topology(t, "name: lab\nnodes: [{name: node-1}]\n")
	known := engine.Layers{Known: []layer.Layer{clustered}, Topology: top, Code: coder{}}

	wantedWith := func(bound map[op.Definition]string) []layerkey.Manifest {
		wanted, err := layerkey.Wanted(clustered, layerkey.Data{Topology: top, Release: release, Host: env.Settings{}, Bound: bound}, modules, coder{})
		if err != nil {
			t.Fatalf("Wanted: %v", err)
		}

		return wanted
	}

	// The environment has the layer as the CLI builds it, and one a test took on the layer that the binding builds.
	built := wantedWith(map[op.Definition]string{form: script})[2]
	code := []layerkey.Input{{Name: "the tests", Hash: "t"}}
	mine := layerkey.NamedManifest("mine", built, code)
	_, connected := hostOf(t, top, release, append(wantedWith(nil), mine))

	e, err := env.Open(connected, "lab")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	// A build neither starts nor waits for a lost node.
	err = e.SetLost([]string{"node-1"})
	if err != nil {
		t.Fatalf("SetLost: %v", err)
	}

	// run is a new run with the binding, started without a target as Ensure wants it.
	run := func(target *module.Target) (*engine.Run, *bytes.Buffer) {
		out := &bytes.Buffer{}

		r, err := engine.Start(engine.Options{
			StateDir: t.TempDir(), Out: out, Target: target, Modules: modules,
			Bound: map[op.Definition]engine.Command{form: {Path: filepath.Base(script), Dir: dir}},
		})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}

		t.Cleanup(func() { _ = r.Close() })

		return r, out
	}

	r, _ := run(target)

	err = r.Build(t.Context(), e, known, built)
	if err != nil || exists(filepath.Join(dir, "conf"))(nil) != nil {
		t.Fatalf("the build = %v, want the bound command run", err)
	}

	ensure := func(w engine.Want) func(r *engine.Run) error {
		return func(r *engine.Run) error {
			w.Name, w.Command, w.Layers = "lab", "a test", known
			_, err := r.Ensure(t.Context(), connected, w)

			return err
		}
	}

	for name, tc := range map[string]struct {
		do   func(r *engine.Run) error
		want layerkey.Manifest
	}{
		"a restore of clustered": {func(r *engine.Run) error { return r.RestoreLayer(t.Context(), e, known, "clustered", false) }, built},
		"a test at clustered":    {ensure(engine.Want{Layer: "clustered"}), built},
		"a test at mine":         {ensure(engine.Want{Layer: "mine", Named: &engine.Named{Below: "clustered", Code: code}}), mine},
	} {
		r, out := run(nil)
		err := tc.do(r)

		restored := "layer " + tc.want.Layer + ": restored, key " + tc.want.Key[:12]
		if err != nil || !slices.Equal(lines(out), []string{restored}) {
			t.Errorf("%s with the binding = %v with the output %q, want %q alone", name, err, lines(out), restored)
		}
	}

	states, err := engine.LayerStates(t.Context(), e, modules, "", known)
	if err != nil || len(states) != 5 {
		t.Fatalf("LayerStates() = %+v, %v, want empty, installed, clustered twice and mine", states, err)
	}

	for _, state := range states {
		throughTheBinding := state.Key == built.Key || state.Key == mine.Key
		if state.Current == throughTheBinding || throughTheBinding && !slices.Equal(state.Changed, []string{"the command bound to former.form is gone"}) {
			t.Errorf("the CLI, which has no binding, has %+v, want stale %t, naming the command", state, throughTheBinding)
		}
	}

	r, _ = run(nil)

	deleted, err := r.PruneLayers(t.Context(), e, known)
	if err != nil || len(deleted) != 1 || deleted[0].Key == built.Key || deleted[0].Name != "clustered" {
		t.Errorf("a prune with the binding deleted %v, %v, want the CLI's clustered alone", deleted, err)
	}
}
