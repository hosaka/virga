package engine_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/layerkey"
	"hosaka.cc/virga/internal/substrate"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/topology"
)

// usedHost is the environment lab on a fake host, at the layer installed, with the named layer mine that was taken by the command line or by a test.
type usedHost struct {
	*host

	connected *substrate.Host
	layers    engine.Layers
	modules   []module.Module
}

func newUsedHost(t *testing.T, byHand bool) *usedHost {
	t.Helper()

	const release = "202612151427"

	top := topology.MustParse([]byte("name: lab\nnodes: [{name: node-1}]\n"))

	stored, err := layerkey.Wanted(layer.Installed, layerkey.Data{Topology: top, Release: release, Host: env.Settings{}}, nil, coder{})
	if err != nil {
		t.Fatalf("Wanted: %v", err)
	}

	var code []layerkey.Input
	if !byHand {
		code = []layerkey.Input{{Name: "the tests", Hash: "t"}}
	}

	h, connected := hostOf(t, top, release, append(stored, layerkey.NamedManifest("mine", stored[1], code)))

	used := &usedHost{host: h, connected: connected, layers: engine.Layers{Topology: top, Code: coder{}}}
	used.runFrom(t, "installed")

	return used
}

// runFrom has lab record that its machines run from the layer name.
func (h *usedHost) runFrom(t *testing.T, name string) {
	t.Helper()

	e, err := env.Open(h.connected, "lab")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	manifests, err := e.Manifests()
	if err != nil {
		t.Fatalf("Manifests: %v", err)
	}

	for ref := range manifests {
		if ref.Name != name {
			continue
		}

		err = e.SetLayer(ref)
		if err != nil {
			t.Fatalf("SetLayer: %v", err)
		}
	}
}

// setUse records u on lab, nothing for nil.
func (h *usedHost) setUse(t *testing.T, u *env.Use) {
	t.Helper()

	e, err := env.Open(h.connected, "lab")
	if err == nil {
		err = e.SetUse(u)
	}

	if err != nil {
		t.Fatalf("SetUse: %v", err)
	}
}

// use is what lab records.
func (h *usedHost) use(t *testing.T) *env.Use {
	t.Helper()

	e, err := env.Open(h.connected, "lab")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	u, err := e.Use()
	if err != nil {
		t.Fatalf("Use: %v", err)
	}

	return u
}

// ensure has a new run bring lab to w's layer.
func (h *usedHost) ensure(t *testing.T, w engine.Want) error {
	t.Helper()

	r, err := engine.Start(engine.Options{StateDir: t.TempDir(), Out: t.Output(), Modules: h.modules})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	t.Cleanup(func() { _ = r.Close() })

	w.Name, w.Command, w.Layers = "lab", "go test TestX", h.layers

	e, err := r.Ensure(t.Context(), h.connected, w)
	if e == nil {
		t.Fatalf("Ensure() = %v with no environment, want it to unlock", err)
	}

	unlockErr := e.Unlock()
	if unlockErr != nil {
		t.Fatalf("Unlock: %v", unlockErr)
	}

	return err
}

func TestATestDoesNotReplaceWorkByHand(t *testing.T) {
	at := time.Date(2026, 12, 29, 14, 2, 11, 0, time.UTC)
	byHand := &env.Use{Command: "virga cluster bootstrap", Time: at}
	aTests := &env.Use{Command: "go test TestBefore", Test: true, Time: at}
	installed, mine := engine.Want{Layer: "installed"}, engine.Want{Layer: "mine", Named: &engine.Named{Below: "installed", Code: []layerkey.Input{{Name: "the tests", Hash: "t"}}}}

	for name, tc := range map[string]struct {
		use           *env.Use
		want          engine.Want
		test, replace bool
		refused       bool
	}{
		"a test after work by hand":                  {use: byHand, want: installed, test: true, refused: true},
		"a test at a named layer after work by hand": {use: byHand, want: mine, test: true, refused: true},
		"a test that may replace it":                 {use: byHand, want: installed, test: true, replace: true},
		"a test after a test":                        {use: aTests, want: installed, test: true},
		"a test on a fresh environment":              {want: installed, test: true},
		"a command that asks for the layer":          {use: byHand, want: installed},
	} {
		h := newUsedHost(t, false)
		h.setUse(t, tc.use)

		tc.want.Test, tc.want.Replace = tc.test, tc.replace
		err := h.ensure(t, tc.want)

		if tc.refused {
			if !errors.Is(err, engine.ErrRefused) || len(h.restored) != 0 {
				t.Errorf("%s: Ensure() = %v with %v restored, want it refused with nothing restored", name, err, h.restored)

				continue
			}

			for _, part := range []string{"virga cluster bootstrap at 2026-12-29T14:02:11Z", "virga env snapshot create <layer> lab", "VIRGA_ENV", "virga test --replace", "VIRGA_REPLACE=1"} {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("%s: the refusal is %q, want it to have %q", name, err, part)
				}
			}

			left := h.use(t)
			if left == nil || *left != *byHand {
				t.Errorf("%s: then the use is %+v, want it as it was", name, left)
			}

			continue
		}

		u := h.use(t)
		if err != nil || len(h.restored) != 1 || (u != nil) != tc.test || u != nil && (!u.Test || u.Command != "go test TestX" || time.Since(u.Time) > time.Minute) {
			t.Errorf("%s: Ensure() = %v with %v restored and the use %+v, want one restore and the use a test's own, %t", name, err, h.restored, u, tc.test)
		}
	}
}

func TestATestDoesNotDeleteALayerTakenByHand(t *testing.T) {
	for name, tc := range map[string]struct {
		byHand, replace, refused bool
	}{
		"taken by hand":                 {byHand: true, refused: true},
		"taken by hand, may be deleted": {byHand: true, replace: true},
		"taken by a test":               {},
	} {
		h := newUsedHost(t, tc.byHand)

		// Another topology makes empty stale, so the environment has to be created again.
		h.layers.Topology = topology.MustParse([]byte("name: lab\nnodes: [{name: node-1}, {name: node-2}]\n"))

		deletes := func() bool {
			return slices.ContainsFunc(h.Requests(), func(r string) bool {
				return strings.HasPrefix(r, "DELETE /1.0/projects/virga-lab") || strings.HasPrefix(r, "GET /1.0/instances?")
			})
		}

		err := h.ensureAny(t, engine.Want{Layer: "installed", Test: true, Replace: tc.replace})
		if errors.Is(err, engine.ErrRefused) != tc.refused || deletes() == tc.refused {
			t.Errorf("%s: Ensure() = %v with the environment's deletion begun %t, want it refused %t", name, err, deletes(), tc.refused)
		}

		if tc.refused && (!strings.Contains(err.Error(), "the layers taken by hand: mine.") || !strings.Contains(err.Error(), "virga test --replace")) {
			t.Errorf("%s: the refusal is %q, want it to name mine and virga test --replace", name, err)
		}
	}
}

// ensureAny is ensure where the environment may be gone after it.
func (h *usedHost) ensureAny(t *testing.T, w engine.Want) error {
	t.Helper()

	r, err := engine.Start(engine.Options{StateDir: t.TempDir(), Out: t.Output(), Modules: h.modules})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	t.Cleanup(func() { _ = r.Close() })

	w.Name, w.Command, w.Layers = "lab", "go test TestX", h.layers
	_, err = r.Ensure(t.Context(), h.connected, w)

	return err
}

func TestALayerTakenOfWorkByHandKeepsIt(t *testing.T) {
	for name, tc := range map[string]struct {
		use  *env.Use
		kept bool
	}{
		"by hand":  {&env.Use{Command: "virga cluster bootstrap"}, false},
		"a test's": {&env.Use{Command: "go test TestX", Test: true}, true},
	} {
		h := newUsedHost(t, true)
		h.setUse(t, tc.use)

		e, err := env.Open(h.connected, "lab")
		if err != nil {
			t.Fatalf("Open: %v", err)
		}

		r, _ := start(t, engine.Options{Target: lab()})

		err = r.SnapshotLayer(t.Context(), e, h.layers, "kept", nil)
		if err != nil || (h.use(t) != nil) != tc.kept {
			t.Errorf("%s: SnapshotLayer() = %v, then the use is %+v, want it kept %t", name, err, h.use(t), tc.kept)
		}
	}
}

func TestTheRefusalNamesAllThatWouldGoAndOnlyWaysThatWork(t *testing.T) {
	const keep = "virga env snapshot create <layer> lab"

	for name, tc := range map[string]struct {
		used, layerByHand, recreate bool
		from                        string
		has, lacks                  []string
	}{
		"a cluster":                              {used: true, layerByHand: true, from: "installed", has: []string{"last used by hand", keep}, lacks: []string{"mine", "created again"}},
		"a cluster that runs from a named layer": {used: true, layerByHand: true, from: "mine", has: []string{"last used by hand"}, lacks: []string{keep}},
		"a cluster and a layer":                  {used: true, layerByHand: true, recreate: true, from: "installed", has: []string{"last used by hand", "created again", "its cluster and the layers taken by hand: mine."}, lacks: []string{keep}},
		"a cluster beside a test's layer":        {used: true, recreate: true, from: "installed", has: []string{"last used by hand", "created again", "deletes its cluster."}, lacks: []string{keep, "mine"}},
		"a layer":                                {layerByHand: true, recreate: true, from: "installed", has: []string{"created again", "deletes the layers taken by hand: mine."}, lacks: []string{keep, "last used by hand"}},
	} {
		h := newUsedHost(t, tc.layerByHand)
		h.runFrom(t, tc.from)

		if tc.used {
			h.setUse(t, &env.Use{Command: "virga cluster bootstrap", Time: time.Now()})
		}

		if tc.recreate {
			h.layers.Topology = topology.MustParse([]byte("name: lab\nnodes: [{name: node-1}, {name: node-2}]\n"))
		}

		err := h.ensure(t, engine.Want{Layer: "installed", Test: true})
		if !errors.Is(err, engine.ErrRefused) || len(h.restored) != 0 {
			t.Fatalf("%s: Ensure() = %v with %v restored, want it refused with nothing restored", name, err, h.restored)
		}

		for _, part := range append(tc.has, "VIRGA_ENV", "virga test --replace") {
			if !strings.Contains(err.Error(), part) {
				t.Errorf("%s: the refusal is %q, want it to have %q", name, err, part)
			}
		}

		for _, part := range tc.lacks {
			if strings.Contains(err.Error(), part) {
				t.Errorf("%s: the refusal is %q, want it without %q", name, err, part)
			}
		}
	}
}

func TestATestThatFailsToBuildLeavesAClusterOfATest(t *testing.T) {
	f := former{worldModule{w: newWorld()}, oneStep("form", func(context.Context, *plan.Action) error { return errors.New("boom") }, nil)}

	h := newUsedHost(t, false)
	h.modules = []module.Module{f}
	h.layers.Known = []layer.Layer{layer.New("clustered", layer.Installed, f.form.With(struct{}{}))}

	err := h.ensure(t, engine.Want{Layer: "clustered", Test: true})
	if err == nil || !strings.Contains(err.Error(), "layer clustered") || len(h.restored) != 1 {
		t.Fatalf("Ensure() = %v with %v restored, want the build of clustered to fail on installed", err, h.restored)
	}

	u := h.use(t)
	if u == nil || !u.Test {
		t.Errorf("after a build that failed the use is %+v, want the test's", u)
	}
}

// begins is a Request.Begins that notes in calls whether each call was again, and fails the test when a step has run on w.
func begins(t *testing.T, w *world, calls *[]bool) func(bool) error {
	return func(again bool) error {
		*calls = append(*calls, again)

		if w.has("a") && !again {
			t.Error("Begins was called after a step")
		}

		return nil
	}
}

func TestBeginsIsCalledBeforeTheFirstChange(t *testing.T) {
	remote, _, _ := home(t)
	answer := func(yes bool) func(string) (bool, error) { return func(string) (bool, error) { return yes, nil } }

	// changes has two steps after a wait, and nothing has only what holds already.
	changes := func(gate model.Check) func(w *world) func(p *plan.Plan, c *model.Cluster) {
		return func(w *world) func(p *plan.Plan, c *model.Cluster) {
			return func(p *plan.Plan, _ *model.Cluster) {
				p.Gate("g", gate)
				p.Wait(plan.Wait{Name: "w", Check: holds, Deadline: time.Minute})
				p.Step(plan.Step{Name: "a", Do: w.set("a"), Done: is("a")})
				p.Step(plan.Step{Name: "b", Do: w.set("b"), Done: is("b")})
			}
		}
	}

	nothing := func(w *world) func(p *plan.Plan, c *model.Cluster) {
		return func(p *plan.Plan, _ *model.Cluster) {
			p.Step(plan.Step{Name: "a", Do: w.set("a"), Done: holds})
			p.Wait(plan.Wait{Name: "w", Check: holds, Deadline: time.Minute})
		}
	}

	for name, tc := range map[string]struct {
		q      engine.Request
		remote bool
		build  func(w *world) func(p *plan.Plan, c *model.Cluster)
		want   int
	}{
		"a run":                             {build: changes(holds), want: 1},
		"a confirmed run":                   {q: engine.Request{Confirm: answer(true)}, remote: true, build: changes(holds), want: 1},
		"a run with nothing to do":          {build: nothing},
		"a run another process carries out": {q: engine.Request{Detach: func(string) {}}, build: changes(holds)},
		"a dry run":                         {q: engine.Request{DryRun: true}, build: changes(holds)},
		"a failed gate":                     {build: changes(fails("no"))},
		"a refused confirmation":            {q: engine.Request{Confirm: answer(false)}, remote: true, build: changes(holds)},
	} {
		w := newWorld()
		target := lab()

		if tc.remote {
			target = remote()
		}

		var calls []bool

		tc.q.Begins = begins(t, w, &calls)

		_, _, err := operate(t, target, w, tc.q, tc.build(w))
		if len(calls) != tc.want || slices.Contains(calls, true) {
			t.Errorf("%s: Operate() = %v with Begins called with again %v, want %d calls, none again", name, err, calls, tc.want)
		}
	}
}

func TestBeginsIsCalledBeforeACommandAndARemedy(t *testing.T) {
	script, _ := carryScript(t, "")
	carried, _ := served(t)
	w := newWorld()

	var calls []bool

	_, _, err := operate(t, carried, w, engine.Request{By: engine.Command{Path: script}, Begins: begins(t, w, &calls)}, func(p *plan.Plan, _ *model.Cluster) { p.Post("p", holds) })
	if err != nil || !slices.Equal(calls, []bool{false}) {
		t.Errorf("an operation a command carries out = %v with Begins called with again %v, want one call", err, calls)
	}

	calls = nil

	_, _, err = operate(t, lab(), w, engine.Request{Begins: begins(t, w, &calls)}, func(p *plan.Plan, _ *model.Cluster) {
		p.Wait(plan.Wait{Name: "w", Check: is("fixed"), Deadline: time.Minute, Stall: 20 * time.Millisecond, Remedy: &plan.Remedy{
			Name: "fix",
			Do: func(ctx context.Context, a *plan.Action, _ *model.Cluster) (bool, error) {
				if len(calls) != 1 {
					t.Errorf("the remedy runs after Begins was called with again %v, want one call before it", calls)
				}

				return true, w.set("fixed")(ctx, a)
			},
		}})
	})
	if err != nil || len(calls) != 1 {
		t.Errorf("a wait with a remedy = %v with Begins called with again %v, want one call", err, calls)
	}
}

func TestBeginsKnowsAResumeOfWhatChangedSomething(t *testing.T) {
	for name, tc := range map[string]struct {
		first model.Check // what the wait before the steps checks in the first run
		again bool
	}{
		"after a step":         {holds, true},
		"before the first one": {fails("no"), false},
	} {
		state := t.TempDir()
		w := newWorld()

		build := func(check model.Check, b func(context.Context, *plan.Action) error) func(p *plan.Plan, _ *model.Cluster) {
			return func(p *plan.Plan, _ *model.Cluster) {
				p.Wait(plan.Wait{Name: "w", Check: check, Deadline: 50 * time.Millisecond})
				p.Step(plan.Step{Name: "a", Do: w.set("a"), Done: is("a")})
				p.Step(plan.Step{Name: "b", Do: b})
			}
		}

		id := unfinished(t, state, w, build(tc.first, func(context.Context, *plan.Action) error { return errors.New("boom") }))

		var calls []bool

		_, _, err := operateIn(t, state, lab(), w, engine.Request{Intent: intent(build(holds, w.set("b"))), Resume: id, Begins: begins(t, w, &calls)})
		if err != nil || !slices.Equal(calls, []bool{tc.again}) {
			t.Errorf("a resume %s = %v with Begins called with again %v, want one call with %t", name, err, calls, tc.again)
		}
	}
}

func TestNoStepRunsWhenBeginsFails(t *testing.T) {
	w := newWorld()

	_, _, err := operate(t, lab(), w, engine.Request{Begins: func(bool) error { return errors.New("the project is gone") }}, func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "a", Do: w.set("a"), Done: is("a")})
	})
	if err == nil || !strings.Contains(err.Error(), "the project is gone") || w.has("a") {
		t.Errorf("Operate() whose Begins fails = %v with a's Do run %t, want the error and no step", err, w.has("a"))
	}
}

func TestAUseThatCannotBeReadIsAnError(t *testing.T) {
	h := newUsedHost(t, true)

	h.mu.Lock()
	h.keys["user.virga.use"] = "{"
	h.mu.Unlock()

	err := h.ensure(t, engine.Want{Layer: "installed", Test: true})

	syntax, isSyntax := errors.AsType[*json.SyntaxError](err)
	if !isSyntax || !strings.Contains(err.Error(), "user.virga.use") || len(h.restored) != 0 {
		t.Errorf("Ensure() with an unreadable use = %v (%v), want an error that names the key and nothing restored", err, syntax)
	}
}
