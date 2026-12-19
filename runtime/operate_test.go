package runtime_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"
	incustls "github.com/lxc/incus/v7/shared/tls"

	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/runtime"
)

// world is the test's cluster: what Observe reports and what a step's Do changes.
type world struct {
	mu           sync.Mutex
	keys         map[string]bool
	observations int
}

func newWorld(keys ...string) *world {
	w := &world{keys: map[string]bool{}}
	for _, key := range keys {
		w.keys[key] = true
	}

	return w
}

func (w *world) put(key string) {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.keys[key] = true
}

func (w *world) has(key string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.keys[key]
}

func (w *world) observed() int {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.observations
}

// set is a Do that sets key.
func (w *world) set(key string) func(context.Context, *plan.Action) error {
	return func(context.Context, *plan.Action) error {
		w.put(key)

		return nil
	}
}

// worldModule observes a copy of the world's keys as its part.
type worldModule struct {
	testModule

	w *world
}

func (worldModule) Name() string {
	return "world"
}

func (m worldModule) Observe(context.Context, *module.Target, *model.Cluster, json.RawMessage) (any, error) {
	m.w.mu.Lock()
	defer m.w.mu.Unlock()

	m.w.observations++

	return maps.Clone(m.w.keys), nil
}

// is is the check that the world's part has key.
func is(key string) model.Check {
	return func(c *model.Cluster) error {
		keys, ok := c.Part("world").(map[string]bool)
		if !ok || !keys[key] {
			return fmt.Errorf("the world lacks %s", key)
		}

		return nil
	}
}

func fails(text string) model.Check {
	return func(*model.Cluster) error { return errors.New(text) }
}

func holds(*model.Cluster) error {
	return nil
}

// lab is an environment's target with no nodes.
func lab() *module.Target {
	return &module.Target{Name: "lab", Virtual: true}
}

// operate carries out build's plan on w through target with a 10 ms interval, and returns what it printed and the run.
func operate(t *testing.T, target *module.Target, w *world, q runtime.Request, build func(p *plan.Plan, c *model.Cluster)) (*bytes.Buffer, *runtime.Run, error) {
	t.Helper()

	r, out := start(t, runtime.Options{Target: target, Modules: []module.Module{worldModule{w: w}}})
	runtime.SetInterval(t, 10*time.Millisecond)

	q.Name = "test.op"
	q.Intent = op.New(op.Spec[struct{}]{Name: "op", Plan: func(p *plan.Plan, c *model.Cluster, _ struct{}) { build(p, c) }}).With(struct{}{})

	return out, r, r.Operate(t.Context(), q)
}

func TestOperateRunsInOrder(t *testing.T) {
	w := newWorld()

	out, _, err := operate(t, lab(), w, runtime.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Gate("g1", holds)
		p.Gate("g2", holds)
		p.Step(plan.Step{Name: "a", Do: w.set("a"), Done: is("a")})
		p.Wait(plan.Wait{Name: "w", Check: is("a"), Deadline: time.Minute})
		p.Step(plan.Step{Name: "b", Do: w.set("b")})
		p.Post("p", is("b"))
	})
	if err != nil || !w.has("a") || !w.has("b") {
		t.Fatalf("Operate() = %v, and the world has a %t and b %t, want nil and both", err, w.has("a"), w.has("b"))
	}

	want := []string{"gate g1: ok", "gate g2: ok", "step a: done", "wait w: done", "step b: done", "wait postconditions: done", "post p: ok"}
	if !slices.Equal(lines(out), want) {
		t.Fatalf("the output is %q, want %q", lines(out), want)
	}
}

func TestGatesAllRunBeforeAnyStep(t *testing.T) {
	w := newWorld()

	out, _, err := operate(t, lab(), w, runtime.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Gate("g1", fails("one"))
		p.Gate("g2", holds)
		p.Gate("g3", fails("three"))
		p.Step(plan.Step{Name: "a", Do: w.set("a")})
	})
	if !errors.Is(err, runtime.ErrRefused) || !strings.Contains(err.Error(), "one") || !strings.Contains(err.Error(), "three") || w.has("a") {
		t.Fatalf("Operate() = %v, and the world has a %t, want ErrRefused with one and three, and no a", err, w.has("a"))
	}

	want := []string{"gate g1: refused, one", "gate g2: ok", "gate g3: refused, three"}
	if !slices.Equal(lines(out), want) {
		t.Fatalf("the output is %q, want %q", lines(out), want)
	}
}

func TestStepAlreadyDone(t *testing.T) {
	w := newWorld("a")
	ran := false

	out, _, err := operate(t, lab(), w, runtime.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "a", Do: func(context.Context, *plan.Action) error {
			ran = true

			return nil
		}, Done: is("a")})
	})
	if err != nil || ran || !slices.Equal(lines(out), []string{"step a: done already"}) {
		t.Fatalf("Operate() = %v with a's Do run %t and the output %q, want nil, no Do and a done already", err, ran, lines(out))
	}
}

func TestDoThatChangesNothing(t *testing.T) {
	w := newWorld()

	_, _, err := operate(t, lab(), w, runtime.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "a", Do: func(context.Context, *plan.Action) error { return nil }, Done: is("a"), Deadline: 100 * time.Millisecond})
		p.Step(plan.Step{Name: "b", Do: w.set("b")})
	})
	if err == nil || !strings.Contains(err.Error(), "didn't take effect within 100ms") || !strings.Contains(err.Error(), "the world lacks a") || w.has("b") {
		t.Fatalf("Operate() = %v, and the world has b %t, want the step a didn't take effect with its report, and no b", err, w.has("b"))
	}
}

func TestDoThatFailsAfterItsChange(t *testing.T) {
	w := newWorld()

	out, r, err := operate(t, lab(), w, runtime.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "a", Do: func(context.Context, *plan.Action) error {
			w.put("a")

			return errors.New("connection reset")
		}, Done: is("a")})
	})
	if err != nil || !slices.Equal(lines(out), []string{"step a: done"}) {
		t.Fatalf("Operate() = %v with the output %q, want nil and a done", err, lines(out))
	}

	log, err := os.ReadFile(filepath.Join(r.Dir, "log"))
	if err != nil || !strings.Contains(string(log), "connection reset") {
		t.Fatalf("the log is\n%s\n%v, want the error connection reset in it", log, err)
	}
}

func TestDoWhoseAnswerIsLost(t *testing.T) {
	w := newWorld()
	begin := time.Now()

	_, _, err := operate(t, lab(), w, runtime.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "a", Do: func(context.Context, *plan.Action) error {
			return errors.New("connection reset")
		}, Done: is("a"), Deadline: 100 * time.Millisecond})
	})
	if err == nil || !strings.Contains(err.Error(), "connection reset") || strings.Contains(err.Error(), "didn't take effect") || time.Since(begin) < 100*time.Millisecond {
		t.Fatalf("Operate() = %v after %s, want Do's error connection reset and no sooner than 100ms", err, time.Since(begin))
	}
}

func TestDoThatTheClusterRefuses(t *testing.T) {
	for _, changes := range []bool{false, true} {
		w := newWorld()
		before := 0
		begin := time.Now()

		_, _, err := operate(t, lab(), w, runtime.Request{}, func(p *plan.Plan, _ *model.Cluster) {
			p.Step(plan.Step{Name: "a", Do: func(context.Context, *plan.Action) error {
				if changes {
					w.put("a")
				}

				before = w.observed()

				return fmt.Errorf("join: %w", plan.Final(errors.New("boom")))
			}, Done: is("a"), Deadline: time.Minute})
			p.Step(plan.Step{Name: "b", Do: w.set("b")})
		})
		if err == nil || !strings.Contains(err.Error(), "boom") || time.Since(begin) > time.Second {
			t.Fatalf("with a Do that changes the world %t Operate() = %v after %s, want boom within a second", changes, err, time.Since(begin))
		}

		if w.observed() != before || w.has("b") {
			t.Fatalf("with a Do that changes the world %t there were %d observations after Do and b is %t, want none and no b", changes, w.observed()-before, w.has("b"))
		}
	}
}

func TestStepWithoutDone(t *testing.T) {
	w := newWorld()

	out, _, err := operate(t, lab(), w, runtime.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "a", Do: func(context.Context, *plan.Action) error { return errors.New("boom") }})
	})
	if err == nil || !strings.Contains(err.Error(), "boom") || !slices.Equal(lines(out), []string{"step a: failed, boom"}) {
		t.Fatalf("with Do boom Operate() = %v with the output %q, want boom and a failed", err, lines(out))
	}

	out, _, err = operate(t, lab(), w, runtime.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "a", Do: func(context.Context, *plan.Action) error { return nil }})
	})
	if err != nil || !slices.Equal(lines(out), []string{"step a: done"}) {
		t.Fatalf("with Do nil Operate() = %v with the output %q, want nil and a done", err, lines(out))
	}
}

// keeper keeps documents in memory by cluster and module, and fails every Save with err when it's set.
type keeper struct {
	mu    sync.Mutex
	saved map[string]string
	err   error
}

func (k *keeper) Load(context.Context, string) (map[string]json.RawMessage, error) {
	return nil, nil
}

func (k *keeper) Save(_ context.Context, cluster, owner string, doc json.RawMessage) error {
	k.mu.Lock()
	defer k.mu.Unlock()

	if k.err != nil {
		return k.err
	}

	if k.saved == nil {
		k.saved = map[string]string{}
	}

	k.saved[cluster+" "+owner] = string(doc)

	return nil
}

func TestDryRun(t *testing.T) {
	w := newWorld("a")
	k := &keeper{}
	target := lab()
	target.Keeper = k

	keep := func(_ context.Context, a *plan.Action) error {
		w.put("b")

		return a.Keep("m", struct{ N int }{1})
	}

	out, _, err := operate(t, target, w, runtime.Request{DryRun: true}, func(p *plan.Plan, _ *model.Cluster) {
		p.Gate("g", holds)
		p.Step(plan.Step{Name: "a", Do: w.set("a"), Done: is("a")})
		p.Step(plan.Step{Name: "b", Do: keep, Done: is("b")})
		p.Wait(plan.Wait{Name: "w", Check: is("b"), Deadline: time.Minute})
		p.Post("p", is("b"))
	})
	if err != nil || w.has("b") || len(k.saved) != 0 {
		t.Fatalf("Operate() = %v, the world has b %t and the keeper %v, want nil, no b and nothing kept", err, w.has("b"), k.saved)
	}

	want := []string{"gate g: ok", "plan test.op on lab: 0 nodes", "step a: done already", "step b: to do", "wait w: to do", "post p: to check"}
	if !slices.Equal(lines(out), want) {
		t.Fatalf("the output is %q, want %q", lines(out), want)
	}
}

func TestNotesPrint(t *testing.T) {
	out, _, err := operate(t, lab(), newWorld(), runtime.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Gate("g", holds)
		p.Note("node-2 boots a newer OS at its next power-on")
	})

	want := []string{"gate g: ok", "note node-2 boots a newer OS at its next power-on"}
	if err != nil || !slices.Equal(lines(out), want) {
		t.Fatalf("Operate() = %v with the output %q, want nil and %q", err, lines(out), want)
	}
}

func TestInvalidPlanFails(t *testing.T) {
	out, _, err := operate(t, lab(), newWorld(), runtime.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Gate("g", holds)
		p.Step(plan.Step{Name: "a", Do: func(context.Context, *plan.Action) error { return nil }})
		p.Step(plan.Step{Name: "a", Do: func(context.Context, *plan.Action) error { return nil }})
	})
	if err == nil || errors.Is(err, runtime.ErrRefused) || out.Len() != 0 {
		t.Fatalf("Operate() = %v with the output %q, want an error that isn't ErrRefused and nothing printed", err, out)
	}
}

// home is a new target of the real cluster behind the remote home each call, three fakes that answer as its members, and the address and fingerprint they answer with.
func home(t *testing.T) (func() *module.Target, string, string) {
	t.Helper()

	nodes := fake.NewCluster(t, 3)

	fingerprint, err := incustls.CertFingerprintStr(nodes[0].Certificate())
	if err != nil {
		t.Fatalf("CertFingerprintStr: %v", err)
	}

	members := make([]api.ClusterMember, len(nodes))
	for i, n := range nodes {
		members[i] = api.ClusterMember{ServerName: fmt.Sprintf("node-%d", i+1), URL: n.URL(), Status: "Online"}
	}

	for i, n := range nodes {
		s := api.Server{}
		s.APIExtensions = []string{"clustering"}
		s.Auth = "trusted"
		s.Environment.ServerClustered = true
		s.Environment.ServerName = fmt.Sprintf("node-%d", i+1)
		s.Environment.CertificateFingerprint = fingerprint

		n.Handle("/1.0", s)
		n.Handle("/1.0/cluster/members", members)
	}

	cert, key := fake.ClientCertificate(t)
	target := func() *module.Target {
		home := &module.Target{Name: "home", ClientCertificate: cert, ClientKey: key, ServerCertificate: nodes[0].Certificate()}
		for _, n := range nodes {
			home.Entries = append(home.Entries, n.URL())
		}

		return home
	}

	return target, nodes[0].Addr(), fingerprint
}

func TestRealClusterNeedsConfirmation(t *testing.T) {
	target, address, fingerprint := home(t)

	var prompt string

	answer := func(yes bool) func(string) (bool, error) {
		return func(p string) (bool, error) {
			prompt = p

			return yes, nil
		}
	}

	cases := []struct {
		name    string
		q       runtime.Request
		refused string // "" when it isn't
		ran     bool
	}{
		{"no terminal", runtime.Request{}, "--yes", false},
		{"not confirmed", runtime.Request{Confirm: answer(false)}, "not confirmed", false},
		{"confirmed", runtime.Request{Confirm: answer(true)}, "", true},
		{"yes", runtime.Request{Yes: true}, "", true},
		{"dry run", runtime.Request{DryRun: true}, "", false},
	}

	for _, tc := range cases {
		w := newWorld()
		prompt = ""

		out, _, err := operate(t, target(), w, tc.q, func(p *plan.Plan, _ *model.Cluster) {
			p.Step(plan.Step{Name: "a", Do: w.set("a"), Done: is("a")})
		})

		switch {
		case tc.refused != "" && (!errors.Is(err, runtime.ErrRefused) || !strings.Contains(err.Error(), tc.refused)):
			t.Fatalf("%s: Operate() = %v, want ErrRefused with %q", tc.name, err, tc.refused)
		case tc.refused == "" && err != nil:
			t.Fatalf("%s: Operate() = %v, want nil", tc.name, err)
		case w.has("a") != tc.ran:
			t.Fatalf("%s: a's Do ran %t, want %t", tc.name, w.has("a"), tc.ran)
		}

		if tc.q.Confirm != nil && !strings.Contains(prompt, "home") {
			t.Fatalf("%s: the prompt is %q, want the remote home in it", tc.name, prompt)
		}

		header := fmt.Sprintf("plan test.op on home: %s, certificate %s, 3 members", address, fingerprint)
		if lines(out)[0] != header {
			t.Fatalf("%s: the output is %q, want the header %q first", tc.name, lines(out), header)
		}
	}
}

func TestKeep(t *testing.T) {
	var keepErr error

	keepN := func(_ context.Context, a *plan.Action) error {
		keepErr = a.Keep("m", struct{ N int }{1})

		return nil
	}

	k := &keeper{}
	target := lab()
	target.ID = "env:lab:1"
	target.Keeper = k

	_, _, err := operate(t, target, newWorld(), runtime.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "k", Do: keepN})
	})
	if err != nil || keepErr != nil || k.saved["env:lab:1 m"] != `{"N":1}` {
		t.Fatalf("Operate() = %v, Keep() = %v and the keeper has %v, want nil and m's document under env:lab:1", err, keepErr, k.saved)
	}

	_, _, err = operate(t, lab(), newWorld(), runtime.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "k", Do: keepN})
	})
	if err != nil || keepErr == nil || !strings.Contains(keepErr.Error(), "lab keeps nothing") {
		t.Fatalf("without a keeper Operate() = %v and Keep() = %v, want nil and an error that lab keeps nothing", err, keepErr)
	}

	w := newWorld()
	target = lab()
	target.Keeper = &keeper{err: errors.New("disk full")}

	_, _, err = operate(t, target, w, runtime.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "a", Do: func(ctx context.Context, a *plan.Action) error {
			w.put("a")
			_ = keepN(ctx, a)

			return keepErr
		}, Done: is("a")})
	})
	if keepErr == nil || !strings.Contains(keepErr.Error(), "disk full") || !plan.IsFinal(keepErr) {
		t.Fatalf("with a full disk Keep() = %v, want a final error with disk full", keepErr)
	}

	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("with a full disk Operate() = %v, want step a failed with disk full though a is set", err)
	}
}

func TestPostconditionsWait(t *testing.T) {
	out, _, err := operate(t, lab(), newWorld(), runtime.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Post("p", reports("not yet", "not yet"))
	})

	want := []string{"wait postconditions: waiting, p: not yet", "wait postconditions: done", "post p: ok"}
	if err != nil || !slices.Equal(lines(out), want) {
		t.Fatalf("Operate() = %v with the output %q, want nil and %q", err, lines(out), want)
	}

	runtime.SetPostDeadline(t, 100*time.Millisecond)

	_, _, err = operate(t, lab(), newWorld(), runtime.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Post("p", fails("never"))
	})
	if !errors.Is(err, runtime.ErrTimeout) || !strings.Contains(err.Error(), "p: never") {
		t.Fatalf("Operate() = %v, want ErrTimeout with p: never in the report", err)
	}
}
