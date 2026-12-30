package engine_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"
	incustls "github.com/lxc/incus/v7/shared/tls"

	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/topology"
)

// world is the test's cluster: what Observe reports and what a step's Do changes.
type world struct {
	mu           sync.Mutex
	keys         map[string]bool
	observations int
	during       func(n int, c *model.Cluster) error // runs in the nth observation, from 1, of the core c and fails it with its error, nil for none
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

// become replaces what the world has with keys.
func (w *world) become(keys ...string) {
	next := newWorld(keys...).keys

	w.mu.Lock()
	defer w.mu.Unlock()

	w.keys = next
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

// probed is a probe that holds once the world has key, counting how often it was asked.
func (w *world) probed(key string, asked *atomic.Int32) plan.Probe {
	return func(context.Context, *plan.Action) error {
		asked.Add(1)

		if !w.has(key) {
			return fmt.Errorf("the world lacks %s", key)
		}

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

func (m worldModule) Observe(_ context.Context, _ *module.Target, c *model.Cluster, _ json.RawMessage) (any, error) {
	m.w.mu.Lock()
	m.w.observations++
	n := m.w.observations
	m.w.mu.Unlock()

	if m.w.during != nil {
		err := m.w.during(n, c)
		if err != nil {
			return nil, err
		}
	}

	m.w.mu.Lock()
	defer m.w.mu.Unlock()

	return maps.Clone(m.w.keys), nil
}

func (worldModule) DecodePart(data []byte) (any, error) {
	keys := map[string]bool{}
	err := json.Unmarshal(data, &keys)

	return keys, err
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

// intent is the intent of an operation without arguments whose plan is build's.
func intent(build func(p *plan.Plan, c *model.Cluster)) op.Intent {
	return op.New(op.Spec[struct{}]{Name: "op", Plan: func(p *plan.Plan, c *model.Cluster, _ struct{}) { build(p, c) }}).With(struct{}{})
}

// operate carries out build's plan on w through target under a new state, and returns what it printed and the run.
func operate(t *testing.T, target *module.Target, w *world, q engine.Request, build func(p *plan.Plan, c *model.Cluster)) (*bytes.Buffer, *engine.Run, error) {
	t.Helper()

	q.Intent = intent(build)

	return operateIn(t, "", target, w, q)
}

// operateIn carries out q on w through target with a 10 ms interval, under state or a new one when it's "", and returns what it printed and the run. q.Name is test.op when it's "".
func operateIn(t *testing.T, state string, target *module.Target, w *world, q engine.Request) (*bytes.Buffer, *engine.Run, error) {
	t.Helper()

	r, out := start(t, engine.Options{StateDir: state, Target: target, Modules: []module.Module{worldModule{w: w}}})
	engine.SetInterval(t, 10*time.Millisecond)

	q.Name = cmp.Or(q.Name, "test.op")

	return out, r, r.Operate(t.Context(), q)
}

// done is the line that ends the run of a done operation.
func done(r *engine.Run) string {
	return "operation " + r.ID + ": done"
}

func TestOperateRunsInOrder(t *testing.T) {
	w := newWorld()

	out, r, err := operate(t, lab(), w, engine.Request{}, func(p *plan.Plan, _ *model.Cluster) {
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

	want := []string{"2 gates ok", "step a: done", "wait w: done", "step b: done", "wait postconditions: done", "post p: ok", done(r)}
	if !slices.Equal(lines(out), want) {
		t.Fatalf("the output is %q, want %q", lines(out), want)
	}
}

func TestGatesAllRunBeforeAnyStep(t *testing.T) {
	w := newWorld()

	out, _, err := operate(t, lab(), w, engine.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Gate("g1", fails("one"))
		p.Gate("g2", holds)
		p.Gate("g3", fails("three"))
		p.Step(plan.Step{Name: "a", Do: w.set("a")})
	})
	if !errors.Is(err, engine.ErrRefused) || !strings.Contains(err.Error(), "one") || !strings.Contains(err.Error(), "three") || w.has("a") {
		t.Fatalf("Operate() = %v, and the world has a %t, want ErrRefused with one and three, and no a", err, w.has("a"))
	}

	want := []string{"1 of 3 gates ok", "gate g1: refused, one", "gate g3: refused, three"}
	if !slices.Equal(lines(out), want) {
		t.Fatalf("the output is %q, want %q", lines(out), want)
	}
}

// from is a world's during that runs do in the nth observation and in each later one.
func from(n int, do func() error) func(int, *model.Cluster) error {
	return func(now int, _ *model.Cluster) error {
		if now < n {
			return nil
		}

		return do()
	}
}

func TestAGateObservesAgain(t *testing.T) {
	t.Run("and goes on from the plan it had once it holds", func(t *testing.T) {
		w := newWorld()
		w.during = from(2, func() error { w.put("synced"); return nil })

		plans := 0

		out, r, err := operate(t, lab(), w, engine.Request{}, func(p *plan.Plan, c *model.Cluster) {
			plans++

			p.GateWithin("synced", time.Minute, is("synced"))
			p.Gate("formed", holds)

			if is("synced")(c) != nil {
				p.Step(plan.Step{Name: "a", Do: w.set("a"), Done: is("synced")})
			}
		})

		// The step's Done holds on the newest model without another observation.
		want := []string{"gate synced: waiting, the world lacks synced", "1 of 2 gates ok", "gate synced: ok", "step a: done already", done(r)}
		if err != nil || plans != 1 || w.observed() != 2 || !slices.Equal(lines(out), want) {
			t.Fatalf("Operate() = %v after %d plans and %d observations, printing %q, want nil, 1, 2 and %q", err, plans, w.observed(), lines(out), want)
		}

		recorded, err := r.Records().Model(r.ID, module.Codec([]module.Module{worldModule{w: w}}))
		if err != nil || is("synced")(recorded) == nil {
			t.Fatalf("Model() = %+v, %v, want the model the plan was made from, without synced", recorded, err)
		}
	})

	t.Run("until every gate holds on one model", func(t *testing.T) {
		w := newWorld()
		w.during = func(n int, _ *model.Cluster) error {
			w.become([][]string{{"a"}, {"b"}, {"a", "b"}}[min(n, 3)-1]...)

			return nil
		}

		out, r, err := operate(t, lab(), w, engine.Request{}, func(p *plan.Plan, _ *model.Cluster) {
			p.GateWithin("a", time.Minute, is("a"))
			p.GateWithin("b", time.Minute, is("b"))
		})

		want := []string{"gate b: waiting, the world lacks b", "gate a: waiting, the world lacks a", "gate a: ok", "gate b: ok", done(r)}
		if err != nil || w.observed() != 3 || !slices.Equal(lines(out), want) {
			t.Fatalf("Operate() = %v after %d observations, printing %q, want nil after three and %q", err, w.observed(), lines(out), want)
		}
	})

	t.Run("and refuses once one that held can't hold again", func(t *testing.T) {
		for what, gate := range map[string]func(p *plan.Plan){
			"without a time": func(p *plan.Plan) { p.Gate("formed", is("formed")) },
			"that waiting won't help": func(p *plan.Plan) {
				p.GateWithin("formed", time.Minute, func(c *model.Cluster) error { return model.WontRecover(is("formed")(c)) })
			},
		} {
			w := newWorld("formed")
			w.during = from(2, func() error { w.become("synced"); return nil })

			out, _, err := operate(t, lab(), w, engine.Request{}, func(p *plan.Plan, _ *model.Cluster) {
				p.GateWithin("synced", time.Minute, is("synced"))
				gate(p)
			})

			want := []string{"gate synced: waiting, the world lacks synced", "gate synced: ok", "gate formed: refused, the world lacks formed"}
			if !errors.Is(err, engine.ErrRefused) || w.observed() != 2 || !slices.Equal(lines(out), want) {
				t.Fatalf("with a gate %s Operate() = %v after %d observations, printing %q, want ErrRefused after two and %q", what, err, w.observed(), lines(out), want)
			}
		}
	})

	t.Run("and refuses after the longest time", func(t *testing.T) {
		const within = 50 * time.Millisecond

		var first, last time.Time

		w := newWorld()
		w.during = func(n int, _ *model.Cluster) error {
			last = time.Now()

			if n == 1 {
				first = last
			} else {
				time.Sleep(30 * time.Millisecond) // the second to last ends after within and began before it
			}

			return nil
		}

		asked := 0

		out, _, err := operate(t, lab(), w, engine.Request{}, func(p *plan.Plan, _ *model.Cluster) {
			p.GateWithin("long", within, func(*model.Cluster) error { asked++; return fmt.Errorf("asked %d times", asked) })
			p.GateWithin("short", time.Millisecond, fails("no"))
			p.Step(plan.Step{Name: "a", Do: w.set("a")})
		})

		report := fmt.Sprintf("asked %d times", asked)
		if !errors.Is(err, engine.ErrRefused) || err.Error() != "refused, nothing changed: gate long: "+report+", gate short: no" || w.has("a") {
			t.Fatalf("Operate() = %v with a %t, want ErrRefused with %s and no, and no a", err, w.has("a"), report)
		}

		want := []string{"gate long: waiting, asked 1 times", "gate short: waiting, no", "gate long: refused, " + report, "gate short: refused, no"}
		if !slices.Equal(lines(out), want) {
			t.Fatalf("the output is %q, want %q", lines(out), want)
		}

		if last.Sub(first) < within {
			t.Fatalf("the last observation began %s after the first, want %s or more", last.Sub(first), within)
		}
	})

	t.Run("but not beside one that refuses at once", func(t *testing.T) {
		for what, gate := range map[string]func(p *plan.Plan){
			"without a time": func(p *plan.Plan) { p.Gate("formed", fails("no")) },
			"that waiting won't help": func(p *plan.Plan) {
				p.GateWithin("formed", time.Minute, func(*model.Cluster) error { return model.WontRecover(errors.New("no")) })
			},
		} {
			w := newWorld()

			out, _, err := operate(t, lab(), w, engine.Request{}, func(p *plan.Plan, _ *model.Cluster) {
				p.GateWithin("synced", time.Minute, fails("not yet"))
				gate(p)
			})
			if !errors.Is(err, engine.ErrRefused) || !strings.Contains(err.Error(), "gate synced: not yet, gate formed: no") || w.observed() != 1 {
				t.Fatalf("beside a gate %s Operate() = %v after %d observations, want ErrRefused with both reports after one", what, err, w.observed())
			}

			want := []string{"gate synced: refused, not yet", "gate formed: refused, no"}
			if !slices.Equal(lines(out), want) {
				t.Fatalf("beside a gate %s the output is %q, want %q", what, lines(out), want)
			}
		}
	})

	t.Run("until it says that waiting won't help", func(t *testing.T) {
		w := newWorld()
		check := reports("not yet", "StandAlone")

		out, _, err := operate(t, lab(), w, engine.Request{}, func(p *plan.Plan, _ *model.Cluster) {
			p.GateWithin("synced", time.Minute, func(c *model.Cluster) error {
				err := check(c)
				if err != nil && err.Error() == "StandAlone" {
					return model.WontRecover(err)
				}

				return err
			})
		})

		want := []string{"gate synced: waiting, not yet", "gate synced: refused, StandAlone"}
		if !errors.Is(err, engine.ErrRefused) || w.observed() != 2 || !slices.Equal(lines(out), want) {
			t.Fatalf("Operate() = %v after %d observations, printing %q, want ErrRefused after two and %q", err, w.observed(), lines(out), want)
		}
	})

	t.Run("until it is interrupted", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		w := newWorld()
		w.during = from(2, func() error { cancel(); return nil })

		r, _ := start(t, engine.Options{Target: lab(), Modules: []module.Module{worldModule{w: w}}})

		err := r.Operate(ctx, engine.Request{Name: "test.op", Intent: intent(func(p *plan.Plan, _ *model.Cluster) {
			p.GateWithin("synced", time.Minute, fails("not yet"))
		})})
		if !errors.Is(err, context.Canceled) || errors.Is(err, engine.ErrRefused) || w.observed() != 2 {
			t.Fatalf("Operate() = %v after %d observations, want the context's error after two", err, w.observed())
		}
	})

	t.Run("past an observation that fails", func(t *testing.T) {
		w := newWorld()
		w.during = func(n int, c *model.Cluster) error {
			switch n {
			case 2:
				return errors.New("no answer")
			case 3:
				c.MembersUnread = "no quorum"
			case 4:
				w.put("synced")
			}

			return nil
		}

		out, r, err := operate(t, lab(), w, engine.Request{}, func(p *plan.Plan, _ *model.Cluster) {
			p.GateWithin("synced", time.Minute, is("synced"))
			p.Gate("listed", func(c *model.Cluster) error {
				if c.MembersUnread != "" {
					return errors.New(c.MembersUnread)
				}

				return nil
			})
		})

		want := []string{"gate synced: waiting, the world lacks synced", "1 of 2 gates ok", "gate synced: ok", done(r)}
		if err != nil || w.observed() != 4 || !slices.Equal(lines(out), want) {
			t.Fatalf("Operate() = %v after %d observations, printing %q, want nil after four and %q", err, w.observed(), lines(out), want)
		}

		w = newWorld()
		w.during = from(2, func() error { return errors.New("no answer") })

		out, _, err = operate(t, lab(), w, engine.Request{}, func(p *plan.Plan, _ *model.Cluster) {
			p.GateWithin("synced", 50*time.Millisecond, is("synced"))
		})
		if !errors.Is(err, engine.ErrRefused) || !strings.Contains(err.Error(), "gate synced: the world lacks synced") || !strings.Contains(err.Error(), "no answer") || w.observed() < 3 {
			t.Fatalf("with no further answer Operate() = %v after %d observations, want ErrRefused with the gate's report and no answer, after more than two", err, w.observed())
		}

		want = []string{"gate synced: waiting, the world lacks synced", "gate synced: refused, the world lacks synced"}
		if !slices.Equal(lines(out), want) {
			t.Fatalf("with no further answer the output is %q, want %q", lines(out), want)
		}
	})

	t.Run("on the resume's own cluster alone", func(t *testing.T) {
		state := t.TempDir()
		f := &flaky{w: newWorld()}
		id := unfinished(t, state, f.w, f.build)

		w, target := newWorld(), lab()
		w.during = from(2, func() error { target.ID = "another"; return nil })

		_, _, err := operateIn(t, state, target, w, engine.Request{Resume: id, Intent: intent(func(p *plan.Plan, _ *model.Cluster) {
			p.GateWithin("synced", time.Minute, fails("not yet"))
		})})
		if !errors.Is(err, engine.ErrRefused) || !strings.Contains(err.Error(), "not of lab, another") || w.observed() != 2 {
			t.Fatalf("Operate() = %v after %d observations, want ErrRefused naming the other cluster after two", err, w.observed())
		}
	})

	t.Run("with what the operation reads itself", func(t *testing.T) {
		calls := 0

		reading := op.New(op.Spec[struct{}]{
			Name: "op",
			Observe: func(_ context.Context, _ *module.Target, c *model.Cluster) error {
				calls++

				c.SetPart("world", map[string]bool{"offered": calls == 2})

				return nil
			},
			Plan: func(p *plan.Plan, _ *model.Cluster, _ struct{}) {
				p.GateWithin("offered", time.Minute, is("offered"))
			},
		}).With(struct{}{})

		_, _, err := operateIn(t, "", lab(), newWorld(), engine.Request{Intent: reading})
		if err != nil || calls != 2 {
			t.Fatalf("Operate() = %v with %d calls of the operation's Observe, want nil and two", err, calls)
		}
	})

	t.Run("in a dry run, which notes an unfinished operation once", func(t *testing.T) {
		state := t.TempDir()
		f := &flaky{w: newWorld()}
		id := unfinished(t, state, f.w, f.build)

		w := newWorld()
		w.during = from(3, func() error { w.put("synced"); return nil })

		out, _, err := operateIn(t, state, lab(), w, engine.Request{DryRun: true, Intent: intent(func(p *plan.Plan, _ *model.Cluster) {
			p.GateWithin("synced", time.Minute, is("synced"))
		})})

		var notes []string

		for _, line := range lines(out) {
			if strings.HasPrefix(line, "note ") {
				notes = append(notes, line)
			}
		}

		if err != nil || w.observed() != 3 || len(notes) != 1 || !strings.Contains(notes[0], id) {
			t.Fatalf("Operate() = %v after %d observations with the notes %q, want nil after three and one that names %s", err, w.observed(), notes, id)
		}
	})
}

// noRoute is why the world of a test wasn't read.
const noRoute = "the controller wasn't read: no route"

// unjudged is fails(noRoute) of a gate that waits on another.
func unjudged(waitsOn string) model.Check {
	return func(*model.Cluster) error { return model.Unjudged(errors.New(noRoute), waitsOn) }
}

func TestAGateNotJudgedIsSaidOnce(t *testing.T) {
	const waits = "not judged, it waits on the gate a"

	build := func(p *plan.Plan, _ *model.Cluster) {
		p.Gate("b", unjudged("a"))
		p.GateWithin("a", 50*time.Millisecond, fails(noRoute))
		p.Gate("c", unjudged("b"))
		p.Gate("d", holds)
	}

	out, _, err := operate(t, lab(), newWorld(), engine.Request{}, build)
	if !errors.Is(err, engine.ErrRefused) || err.Error() != "refused, nothing changed: gate b: "+waits+", gate a: "+noRoute+", gate c: "+waits {
		t.Fatalf("Operate() = %v, want ErrRefused with the reason of a once, and b and c not judged", err)
	}

	waited := []string{"gate b: " + waits, "gate a: waiting, " + noRoute, "gate c: " + waits}
	decided := []string{"gate b: " + waits, "gate a: refused, " + noRoute, "gate c: " + waits}

	want := slices.Concat(waited, []string{"1 of 4 gates ok"}, decided)
	if !slices.Equal(lines(out), want) {
		t.Fatalf("the output is %q, want %q", lines(out), want)
	}

	want = slices.Concat(waited, decided, []string{"gate d: ok"})

	r, out := start(t, engine.Options{JSON: true, Target: lab(), Modules: []module.Module{worldModule{w: newWorld()}}})
	_ = r.Operate(t.Context(), engine.Request{Name: "test.op", Intent: intent(build)})

	var events []string

	for _, line := range lines(out) {
		var e engine.Event

		err = json.Unmarshal([]byte(line), &e)
		if err != nil {
			t.Fatalf("the event %q: %v", line, err)
		}

		events = append(events, fmt.Sprintf("%s %s: %s, %s", e.Kind, e.Name, e.Status, e.Message))
	}

	want[len(want)-1] += ", "
	if !slices.Equal(events, want) {
		t.Fatalf("the events are %q, want %q", events, want)
	}
}

func TestAGateNotJudgedAloneRefuses(t *testing.T) {
	refusal := func(gate string) string { return "gate " + gate + ": refused, " + noRoute }

	for name, tc := range map[string]struct {
		gates map[string]model.Check
		want  []string
	}{
		"beside a gate that holds":              {map[string]model.Check{"a": holds, "b": unjudged("a")}, []string{"1 of 2 gates ok", refusal("b")}},
		"without the gate":                      {map[string]model.Check{"b": unjudged("a")}, []string{refusal("b")}},
		"on itself":                             {map[string]model.Check{"b": unjudged("b")}, []string{refusal("b")}},
		"on each other":                         {map[string]model.Check{"a": unjudged("b"), "b": unjudged("a")}, []string{refusal("a"), refusal("b")}},
		"on two that wait on each other":        {map[string]model.Check{"a": unjudged("b"), "b": unjudged("a"), "c": unjudged("a")}, []string{refusal("a"), refusal("b"), refusal("c")}},
		"on one that waits on a gate not there": {map[string]model.Check{"b": unjudged("a"), "c": unjudged("b")}, []string{refusal("b"), "gate c: not judged, it waits on the gate b"}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld()

			out, _, err := operate(t, lab(), w, engine.Request{}, func(p *plan.Plan, _ *model.Cluster) {
				for _, gate := range slices.Sorted(maps.Keys(tc.gates)) {
					p.Gate(gate, tc.gates[gate])
				}

				p.Step(plan.Step{Name: "s", Do: w.set("s")})
			})
			if !errors.Is(err, engine.ErrRefused) || !strings.Contains(err.Error(), "gate b: "+noRoute) || w.has("s") {
				t.Fatalf("Operate() = %v with the step run %t, want ErrRefused with b's own reason and no step", err, w.has("s"))
			}

			if !slices.Equal(lines(out), tc.want) {
				t.Fatalf("the output is %q, want %q", lines(out), tc.want)
			}
		})
	}
}

func TestAGateNotJudgedHasPatience(t *testing.T) {
	// Until the controller is read b waits on a, and then it needs version.
	build := func(w *world) func(p *plan.Plan, _ *model.Cluster) {
		return func(p *plan.Plan, _ *model.Cluster) {
			p.GateWithin("a", 10*time.Second, is("controller"))
			p.Gate("b", func(c *model.Cluster) error {
				err := is("controller")(c)
				if err != nil {
					return model.Unjudged(err, "a")
				}

				return is("version")(c)
			})
			p.Step(plan.Step{Name: "s", Do: w.set("s")})
		}
	}

	waiting := []string{"gate a: waiting, the world lacks controller", "gate b: not judged, it waits on the gate a", "gate a: ok"}

	w := newWorld("version")
	w.during = from(3, func() error { w.put("controller"); return nil })

	out, r, err := operate(t, lab(), w, engine.Request{}, build(w))
	if err != nil || w.observed() != 3 || !w.has("s") {
		t.Fatalf("Operate() = %v after %d observations with the step run %t, want nil after three and the step", err, w.observed(), w.has("s"))
	}

	want := append(slices.Clone(waiting), "gate b: ok", "step s: done", done(r))
	if !slices.Equal(lines(out), want) {
		t.Fatalf("the output is %q, want %q", lines(out), want)
	}

	w = newWorld()
	w.during = from(3, func() error { w.put("controller"); return nil })

	out, _, err = operate(t, lab(), w, engine.Request{}, build(w))
	if !errors.Is(err, engine.ErrRefused) || err.Error() != "refused, nothing changed: gate b: the world lacks version" || w.observed() != 3 || w.has("s") {
		t.Fatalf("with a reason of its own Operate() = %v after %d observations with the step run %t, want ErrRefused with it after three and no step", err, w.observed(), w.has("s"))
	}

	want = append(slices.Clone(waiting), "gate b: refused, the world lacks version")
	if !slices.Equal(lines(out), want) {
		t.Fatalf("with a reason of its own the output is %q, want %q", lines(out), want)
	}
}

func TestStepAlreadyDone(t *testing.T) {
	w := newWorld("a")
	ran := false

	out, r, err := operate(t, lab(), w, engine.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "a", Do: func(context.Context, *plan.Action) error {
			ran = true

			return nil
		}, Done: is("a")})
	})
	if err != nil || ran || !slices.Equal(lines(out), []string{"step a: done already", done(r)}) {
		t.Fatalf("Operate() = %v with a's Do run %t and the output %q, want nil, no Do and a done already", err, ran, lines(out))
	}
}

func TestDoThatChangesNothing(t *testing.T) {
	w := newWorld()

	_, _, err := operate(t, lab(), w, engine.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "a", Do: func(context.Context, *plan.Action) error { return nil }, Done: is("a"), Deadline: 100 * time.Millisecond})
		p.Step(plan.Step{Name: "b", Do: w.set("b")})
	})
	if err == nil || !strings.Contains(err.Error(), "didn't take effect within 100ms") || !strings.Contains(err.Error(), "the world lacks a") || w.has("b") {
		t.Fatalf("Operate() = %v, and the world has b %t, want the step a didn't take effect with its report, and no b", err, w.has("b"))
	}
}

func TestDoThatFailsAfterItsChange(t *testing.T) {
	w := newWorld()

	out, r, err := operate(t, lab(), w, engine.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "a", Do: func(context.Context, *plan.Action) error {
			w.put("a")

			return errors.New("connection reset")
		}, Done: is("a")})
	})
	if err != nil || !slices.Equal(lines(out), []string{"step a: done", done(r)}) {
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

	_, _, err := operate(t, lab(), w, engine.Request{}, func(p *plan.Plan, _ *model.Cluster) {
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

		_, _, err := operate(t, lab(), w, engine.Request{}, func(p *plan.Plan, _ *model.Cluster) {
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

func TestAStepWithAProbeObservesNothing(t *testing.T) {
	w := newWorld()

	var asked atomic.Int32

	out, r, err := operate(t, lab(), w, engine.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "a", Do: w.set("a"), Done: is("a"), Probe: w.probed("a", &asked)})
		p.Step(plan.Step{Name: "b", Do: w.set("b"), Done: is("b"), Probe: w.probed("b", &asked)})
	})
	// One observation, the plan's. Each probe was asked before its Do and after it.
	if err != nil || w.observed() != 1 || asked.Load() != 4 || !slices.Equal(lines(out), []string{"step a: done", "step b: done", done(r)}) {
		t.Fatalf("Operate() = %v after %d observations and %d probes, printing %q, want nil, 1, 4 and both steps done", err, w.observed(), asked.Load(), lines(out))
	}
}

func TestAStepWhoseProbeHoldsIsDoneAlready(t *testing.T) {
	w := newWorld("a")
	ran := false

	var asked atomic.Int32

	out, r, err := operate(t, lab(), w, engine.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "a", Do: func(context.Context, *plan.Action) error { ran = true; return nil }, Done: fails("the model is old"), Probe: w.probed("a", &asked)})
	})
	// One observation, the plan's.
	if err != nil || ran || w.observed() != 1 || asked.Load() != 1 || !slices.Equal(lines(out), []string{"step a: done already", done(r)}) {
		t.Fatalf("Operate() = %v with a's Do run %t after %d observations and %d probes, printing %q, want nil, no Do, 1, 1 and a done already by its probe", err, ran, w.observed(), asked.Load(), lines(out))
	}
}

func TestAProbeThatNeverHolds(t *testing.T) {
	w := newWorld()

	var asked atomic.Int32

	_, _, err := operate(t, lab(), w, engine.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "a", Do: func(context.Context, *plan.Action) error { return nil }, Done: holds, Probe: w.probed("a", &asked), Deadline: 100 * time.Millisecond})
	})
	if err == nil || !strings.Contains(err.Error(), "step a: didn't take effect within 100ms") || !strings.Contains(err.Error(), "the world lacks a") || asked.Load() < 3 {
		t.Fatalf("Operate() = %v after %d probes, want a not in effect with its probe's report, asked more than twice", err, asked.Load())
	}
}

func TestAProbedStepLogsItsReport(t *testing.T) {
	reports := []error{errors.New("before"), errors.New("one"), errors.New("one"), errors.New("two\nlines"), nil} // the first is asked before Do

	out, r, err := operate(t, lab(), newWorld(), engine.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "a", Do: func(context.Context, *plan.Action) error { return nil }, Done: holds, Probe: func(context.Context, *plan.Action) error {
			report := reports[0]
			reports = reports[1:]

			return report
		}})
	})
	if err != nil || !slices.Equal(lines(out), []string{"step a: done", done(r)}) {
		t.Fatalf("Operate() = %v, printing %q, want nil and a done alone", err, lines(out))
	}

	var waiting []string

	for line := range strings.Lines(runLog(t, r)) {
		_, text, _ := strings.Cut(strings.TrimSpace(line), " ")
		if strings.Contains(text, "waiting") {
			waiting = append(waiting, text)
		}
	}

	if !slices.Equal(waiting, []string{"step a: waiting, one", "step a: waiting, two, lines"}) {
		t.Fatalf("the run's log has %q, want each report once", waiting)
	}
}

func TestAnInterruptEndsAProbedStep(t *testing.T) {
	w := newWorld()
	ctx, cancel := context.WithCancel(t.Context())

	r, out := start(t, engine.Options{Target: lab(), Modules: []module.Module{worldModule{w: w}}})
	engine.SetInterval(t, 10*time.Millisecond)

	asked := 0

	err := r.Operate(ctx, engine.Request{Name: "test.op", Intent: intent(func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{
			Name: "a", Do: func(context.Context, *plan.Action) error { return nil }, Done: holds, Deadline: time.Minute,
			Probe: func(context.Context, *plan.Action) error {
				asked++
				if asked == 2 {
					cancel()
				}

				return errors.New("not yet")
			},
		})
	})})
	if !errors.Is(err, context.Canceled) || asked != 2 || slices.Contains(lines(out), "step a: done") {
		t.Fatalf("Operate() = %v after %d probes, printing %q, want the context's error at the second and a not done", err, asked, lines(out))
	}
}

func TestAnInterruptedProbeSkipsNoStep(t *testing.T) {
	w := newWorld()
	ctx, cancel := context.WithCancel(t.Context())
	ran := false

	r, out := start(t, engine.Options{Target: lab(), Modules: []module.Module{worldModule{w: w}}})

	// A dial of a member that is still on fails when it is interrupted, and the probe takes it for off.
	err := r.Operate(ctx, engine.Request{Name: "test.op", Intent: intent(func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "a", Do: func(context.Context, *plan.Action) error { ran = true; return nil }, Done: is("a"), Probe: func(context.Context, *plan.Action) error {
			cancel()

			return nil
		}})
	})})
	if !errors.Is(err, context.Canceled) || ran || slices.Contains(lines(out), "step a: done already") {
		t.Fatalf("Operate() = %v with a's Do run %t, printing %q, want the context's error, no Do and a not done already", err, ran, lines(out))
	}
}

func TestStepWithoutDone(t *testing.T) {
	w := newWorld()

	out, _, err := operate(t, lab(), w, engine.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "a", Do: func(context.Context, *plan.Action) error { return errors.New("boom") }})
	})
	if err == nil || !strings.Contains(err.Error(), "boom") || !slices.Equal(lines(out), []string{"step a: failed, boom"}) {
		t.Fatalf("with Do boom Operate() = %v with the output %q, want boom and a failed", err, lines(out))
	}

	out, r, err := operate(t, lab(), w, engine.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "a", Do: func(context.Context, *plan.Action) error { return nil }})
	})
	if err != nil || !slices.Equal(lines(out), []string{"step a: done", done(r)}) {
		t.Fatalf("with Do nil Operate() = %v with the output %q, want nil and a done", err, lines(out))
	}
}

// keeper keeps documents in memory by cluster and module, notes the clusters it loads for, and fails every Save with err when it's set.
type keeper struct {
	mu     sync.Mutex
	saved  map[string]string
	loaded []string
	err    error
}

func (k *keeper) Load(_ context.Context, cluster string) (map[string]json.RawMessage, error) {
	k.mu.Lock()
	defer k.mu.Unlock()

	k.loaded = append(k.loaded, cluster)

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

	out, _, err := operate(t, target, w, engine.Request{DryRun: true}, func(p *plan.Plan, _ *model.Cluster) {
		p.Gate("g", holds)
		p.Step(plan.Step{Name: "a", Do: w.set("a"), Done: is("a")})
		p.Step(plan.Step{Name: "b", Do: keep, Done: is("b")})
		p.Wait(plan.Wait{Name: "w", Check: is("b"), Deadline: time.Minute})
		p.Post("p", is("b"))
	})
	if err != nil || w.has("b") || len(k.saved) != 0 {
		t.Fatalf("Operate() = %v, the world has b %t and the keeper %v, want nil, no b and nothing kept", err, w.has("b"), k.saved)
	}

	want := []string{"1 gate ok", "plan test.op on lab: 0 nodes", "  1 step to do, 1 done already", "step a: done already", "step b: to do", "wait w: to do", "post p: to check"}
	if !slices.Equal(lines(out), want) {
		t.Fatalf("the output is %q, want %q", lines(out), want)
	}
}

func TestNotesPrint(t *testing.T) {
	out, r, err := operate(t, lab(), newWorld(), engine.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Gate("g", holds)
		p.Note("node-2 boots a newer OS at its next power-on")
	})

	want := []string{"1 gate ok", "note node-2 boots a newer OS at its next power-on", done(r)}
	if err != nil || !slices.Equal(lines(out), want) {
		t.Fatalf("Operate() = %v with the output %q, want nil and %q", err, lines(out), want)
	}
}

func TestInvalidPlanFails(t *testing.T) {
	out, _, err := operate(t, lab(), newWorld(), engine.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Gate("g", holds)
		p.Step(plan.Step{Name: "a", Do: func(context.Context, *plan.Action) error { return nil }})
		p.Step(plan.Step{Name: "a", Do: func(context.Context, *plan.Action) error { return nil }})
	})
	if err == nil || errors.Is(err, engine.ErrRefused) || out.Len() != 0 {
		t.Fatalf("Operate() = %v with the output %q, want an error that isn't ErrRefused and nothing printed", err, out)
	}
}

// home is a new target of the real cluster behind the remote home each call, the fingerprint its members answer with, and the three fakes that are its members.
func home(t *testing.T) (func() *module.Target, string, []*fake.Node) {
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

	return target, fingerprint, nodes
}

func TestRealClusterNeedsConfirmation(t *testing.T) {
	target, fingerprint, nodes := home(t)

	var prompt string

	answer := func(yes bool) func(string) (bool, error) {
		return func(p string) (bool, error) {
			prompt = p

			return yes, nil
		}
	}

	cases := []struct {
		name    string
		q       engine.Request
		refused string // "" when it isn't
		ran     bool
	}{
		{"no terminal", engine.Request{}, "--yes", false},
		{"not confirmed", engine.Request{Confirm: answer(false)}, "not confirmed", false},
		{"confirmed", engine.Request{Confirm: answer(true)}, "", true},
		{"yes", engine.Request{Yes: true}, "", true},
		{"dry run", engine.Request{DryRun: true}, "", false},
	}

	for _, tc := range cases {
		w := newWorld()
		prompt = ""

		out, _, err := operate(t, target(), w, tc.q, func(p *plan.Plan, _ *model.Cluster) {
			p.Step(plan.Step{Name: "a", Do: w.set("a"), Done: is("a")})
		})

		switch {
		case tc.refused != "" && (!errors.Is(err, engine.ErrRefused) || !strings.Contains(err.Error(), tc.refused)):
			t.Fatalf("%s: Operate() = %v, want ErrRefused with %q", tc.name, err, tc.refused)
		case tc.refused == "" && err != nil:
			t.Fatalf("%s: Operate() = %v, want nil", tc.name, err)
		case w.has("a") != tc.ran:
			t.Fatalf("%s: a's Do ran %t, want %t", tc.name, w.has("a"), tc.ran)
		}

		if tc.q.Confirm != nil && !strings.Contains(prompt, "home") {
			t.Fatalf("%s: the prompt is %q, want the remote home in it", tc.name, prompt)
		}

		header := func(n *fake.Node) bool {
			return lines(out)[0] == fmt.Sprintf("plan test.op on home: %s, certificate %s, 3 members", n.Addr(), fingerprint)
		}

		if !slices.ContainsFunc(nodes, header) {
			t.Fatalf("%s: the output is %q, want the header with a member's address, the certificate %s and 3 members first", tc.name, lines(out), fingerprint)
		}
	}

	// An interrupt at the prompt, then a yes, starts nothing.
	ctx, cancel := context.WithCancel(t.Context())
	w := newWorld()
	r, _ := start(t, engine.Options{StateDir: t.TempDir(), Target: target(), Modules: []module.Module{worldModule{w: w}}})

	err := r.Operate(ctx, engine.Request{Name: "test.op", Confirm: func(string) (bool, error) {
		cancel()

		return true, nil
	}, Intent: intent(func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "a", Do: w.set("a"), Done: is("a")})
	})})

	records, listErr := r.Records().List()
	if !errors.Is(err, engine.ErrRefused) || !errors.Is(err, context.Canceled) || w.has("a") || len(records) != 0 || listErr != nil {
		t.Fatalf("Operate() cancelled at the prompt = %v with a's Do run %t and the records %+v, %v, want ErrRefused, the cancel, no Do and no record", err, w.has("a"), records, listErr)
	}
}

func TestResumeADarkCluster(t *testing.T) {
	state := t.TempDir()
	remote, fingerprint, nodes := home(t)
	fixed := false

	build := func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "power off", Do: func(context.Context, *plan.Action) error {
			for _, n := range nodes {
				n.Stop()
			}

			return nil
		}})
		p.Step(plan.Step{Name: "note", Do: func(_ context.Context, a *plan.Action) error {
			if !fixed {
				return plan.Final(errors.New("boom"))
			}

			return a.Keep("m", struct{ N int }{1})
		}})
	}

	target := remote()
	target.Keeper = engine.FileKeeper(state)

	_, r, err := operateIn(t, state, target, newWorld(), engine.Request{Intent: intent(build), Yes: true})
	if err == nil {
		t.Fatalf("Operate() = nil, want boom")
	}

	fixed = true
	target = remote()
	target.Keeper = engine.FileKeeper(state)

	_, _, err = operateIn(t, state, target, newWorld(), engine.Request{Intent: intent(build), Yes: true, Resume: r.ID})
	if err != nil {
		t.Fatalf("the resume's Operate() with every member off = %v, want nil", err)
	}

	docs, err := target.Keeper.Load(t.Context(), fingerprint)
	if err != nil || string(docs["m"]) != `{"N":1}` {
		t.Fatalf("Load(%s) = %s, %v, want m's document under the cluster's fingerprint", fingerprint, docs, err)
	}
}

// listless makes each of nodes answer the list of its members with a 503, as one without a quorum does.
func listless(nodes []*fake.Node) {
	for _, n := range nodes {
		n.HandleFunc("/1.0/cluster/members", func(*http.Request) (int, any) { return http.StatusServiceUnavailable, "no quorum" })
	}
}

func TestResumeAClusterThatGivesNoList(t *testing.T) {
	state := t.TempDir()
	remote, fingerprint, nodes := home(t)
	w := newWorld()

	var judged *model.Cluster

	build := func(p *plan.Plan, _ *model.Cluster) {
		p.Gate("any cluster", func(c *model.Cluster) error {
			judged = c

			return nil
		})
		p.Step(plan.Step{Name: "a", Do: func(context.Context, *plan.Action) error {
			listless(nodes)

			return nil
		}})
		// Its Done holds on every model, as one that goes through no members does.
		p.Step(plan.Step{Name: "b", Do: w.set("b"), Done: holds})
	}

	_, r, err := operateIn(t, state, remote(), w, engine.Request{Intent: intent(build), Yes: true})
	if err == nil || !strings.Contains(err.Error(), "step b: the cluster didn't list its members. ") || w.has("b") {
		t.Fatalf("Operate() with the list lost before b = %v with b's Do run %t, want b failed for the list and not run", err, w.has("b"))
	}

	out, _, err := operateIn(t, state, remote(), w, engine.Request{Intent: intent(build), Yes: true, Resume: r.ID})
	if err != nil || judged.MembersUnread == "" || len(judged.Nodes) != len(nodes) {
		t.Fatalf("the resume's Operate() = %v, its gates on the nodes %v with the members unread for %q, want nil on the record's nodes and why the list wasn't read", err, judged.Nodes, judged.MembersUnread)
	}

	header := fmt.Sprintf("plan test.op on home: cluster %s, 3 nodes, the cluster didn't list its members: %s: no quorum", fingerprint, nodes[0].URL())
	if !slices.Contains(lines(out), header) {
		t.Errorf("the resume printed %q, want the header %q", lines(out), header)
	}
}

func TestAWaitNeedsTheListOfTheMembers(t *testing.T) {
	for name, virtual := range map[string]bool{"a real cluster": false, "an environment": true} {
		t.Run(name, func(t *testing.T) {
			remote, _, nodes := home(t)

			target := remote()
			if virtual {
				target = nodesAt(t, nodes[0].Addr(), nodes[1].Addr(), nodes[2].Addr())
			}

			r, out := start(t, engine.Options{StateDir: t.TempDir(), Target: target})
			engine.SetInterval(t, 10*time.Millisecond)

			_, err := r.Observe(t.Context())
			if err != nil {
				t.Fatalf("Observe: %v", err)
			}

			// Each answer is another text, and the remedy still comes.
			var asked atomic.Int32

			for _, n := range nodes {
				n.HandleFunc("/1.0/cluster/members", func(*http.Request) (int, any) {
					return http.StatusServiceUnavailable, fmt.Sprintf("no quorum, answer %d", asked.Add(1))
				})
			}

			runs, onAModel := 0, 0
			unstick := &plan.Remedy{Name: "unstick", Do: func(_ context.Context, _ *plan.Action, c *model.Cluster) (bool, error) {
				runs++

				if c != nil {
					onAModel++
				}

				return true, nil
			}}

			// It stalls only on a report that stays the same.
			err = r.Wait(t.Context(), plan.Wait{Name: "w", Check: holds, Deadline: time.Minute, Remedy: unstick, Stall: 50 * time.Millisecond})
			if !errors.Is(err, engine.ErrStalled) || !strings.HasSuffix(err.Error(), "the last report: the cluster didn't list its members") {
				t.Errorf("Wait() for a check that holds on every model = %v, want ErrStalled for the list alone", err)
			}

			if runs != 1 || onAModel > 0 || strings.Count(out.String(), "wait w: waiting") != 1 {
				t.Errorf("the remedy ran %d times, %d of them on a model, and the output is\n%s\nwant it run once on none after a single report", runs, onAModel, out)
			}

			log, err := os.ReadFile(filepath.Join(r.Dir, "log"))
			if err != nil || !strings.Contains(string(log), "the cluster didn't list its members: "+nodes[0].URL()+": no quorum, answer ") {
				t.Errorf("the run's log is %v\n%s\nwant why the list wasn't read", err, log)
			}
		})
	}
}

func TestOperateHoldsANodeToWhatThePlanSaw(t *testing.T) {
	engine.SetInterval(t, 10*time.Millisecond)

	remote, _, nodes := home(t)
	joining, other := fake.NewNode(t), fake.NewNode(t)
	certificate := joining.Certificate()

	s := api.Server{}
	s.Auth = "trusted"
	joining.Handle("/1.0", s)

	target := func() *module.Target {
		target := remote()
		target.Topology = &topology.Topology{Name: "home", Nodes: []topology.Node{{Name: "node-4", Address: joining.Addr()}}}

		return target
	}

	var planned, held []string

	// The step asks node-4 for its /1.0, held to what the newest model has.
	ask := intent(func(p *plan.Plan, c *model.Cluster) {
		planned = append(planned, c.Nodes["node-4"].OwnCertificate)

		p.Wait(plan.Wait{Name: "observes again", Check: holds, Deadline: time.Minute})
		p.Step(plan.Step{Name: "ask", Do: func(ctx context.Context, a *plan.Action) error {
			held = append(held, a.Target.Earlier.Nodes["node-4"].OwnCertificate)

			_, err := a.Target.To(a.Target.Earlier, "node-4").Incus(ctx, joining.URL())

			return err
		}})
	})

	swap := func(string) (bool, error) {
		joining.Present(other)

		return true, nil
	}

	state := t.TempDir()

	_, r, err := operateIn(t, state, target(), newWorld(), engine.Request{Intent: ask, Confirm: swap})
	if err == nil {
		t.Fatalf("Operate() with node-4 presenting another certificate once confirmed = nil, want an error")
	}

	seen := len(joining.Requests())

	_, _, err = operateIn(t, state, target(), newWorld(), engine.Request{Intent: ask, Yes: true, Resume: r.ID})
	if err == nil || len(joining.Requests()) != seen {
		t.Fatalf("the resume with node-4 presenting another certificate = %v and node-4 saw %q, want an error and no request", err, joining.Requests()[seen:])
	}

	want := []string{certificate, certificate}
	if !slices.Equal(planned, want) || !slices.Equal(held, want) {
		t.Fatalf("the plans had node-4 presenting %q and the steps held it to %q, want its first certificate each time", planned, held)
	}

	// Once node-4 is a member it is held to the cluster's certificate, by a resume too.
	joining.Present(nodes[0])

	members := []api.ClusterMember{{ServerName: "node-1", URL: nodes[0].URL(), Status: "Online"}, {ServerName: "node-4", URL: joining.URL(), Status: "Online"}}
	for _, n := range nodes {
		n.Handle("/1.0/cluster/members", members)
	}

	_, _, err = operateIn(t, state, target(), newWorld(), engine.Request{Intent: ask, Yes: true, Resume: r.ID})
	if err != nil || held[2] != "" {
		t.Fatalf("the resume with node-4 a member = %v with node-4 held to %q, want nil and the cluster's certificate", err, held[2])
	}
}

// unremoted is the target of the cluster home before the Incus client has a remote for it, at nodes and keeping in k.
func unremoted(t *testing.T, k module.Keeper, nodes ...*fake.Node) *module.Target {
	t.Helper()

	cert, key := fake.ClientCertificate(t)
	target := &module.Target{Name: "home", ID: "remote:home", ClientCertificate: cert, ClientKey: key, Insecure: true, Keeper: k, Addresses: map[string]string{}}

	for i, n := range nodes {
		target.Addresses[fmt.Sprintf("node-%d", i+1)] = n.Addr()
	}

	return target
}

func TestResumeOfABootstrapThatFormedItsCluster(t *testing.T) {
	state := t.TempDir()
	_, _, nodes := home(t)
	k := &keeper{}
	formed := false

	build := func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "form", Do: func(_ context.Context, a *plan.Action) error {
			if !formed {
				return plan.Final(errors.New("boom"))
			}

			return a.Keep("m", struct{ N int }{1})
		}})
	}

	_, r, err := operateIn(t, state, unremoted(t, k), newWorld(), engine.Request{Intent: intent(build), Yes: true})
	if err == nil {
		t.Fatalf("Operate() = nil, want boom")
	}

	formed = true
	k.loaded = nil

	out, _, err := operateIn(t, state, unremoted(t, k, nodes...), newWorld(), engine.Request{Intent: intent(build), Yes: true, Resume: r.ID})
	if err != nil || !strings.HasSuffix(lines(out)[0], ", 3 members") {
		t.Fatalf("the resume's Operate() on the formed cluster = %v with the output %q, want nil and a header with its 3 members", err, lines(out))
	}

	if k.saved["remote:home m"] != `{"N":1}` || len(k.saved) != 1 || !slices.Equal(slices.Compact(k.loaded), []string{"remote:home"}) {
		t.Fatalf("the resume saved %v and loaded for %v, want both under remote:home alone", k.saved, k.loaded)
	}
}

func TestARunThroughTheRemoteSeesTheBootstrapUnfinished(t *testing.T) {
	state := t.TempDir()
	remote, _, _ := home(t)

	_, r, err := operateIn(t, state, unremoted(t, nil), newWorld(), engine.Request{Intent: intent(func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "form", Do: func(context.Context, *plan.Action) error { return plan.Final(errors.New("boom")) }})
	}), Yes: true})
	if err == nil {
		t.Fatalf("Operate() = nil, want boom")
	}

	w := newWorld()
	second := intent(func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "a", Do: w.set("a")})
	})

	_, _, err = operateIn(t, state, remote(), w, engine.Request{Intent: second, Yes: true})
	if !errors.Is(err, engine.ErrRefused) || !strings.Contains(err.Error(), "virga operation resume "+r.ID) || w.has("a") {
		t.Fatalf("Operate() through the remote = %v with a's Do run %t, want ErrRefused naming the resume of %s, and no Do", err, w.has("a"), r.ID)
	}

	virtual := &module.Target{Name: "home", Virtual: true, ID: "env:home:1"}

	_, _, err = operateIn(t, state, virtual, w, engine.Request{Intent: second})
	if err != nil || !w.has("a") {
		t.Fatalf("Operate() on the environment home = %v with a's Do run %t, want nil and a, it isn't the cluster", err, w.has("a"))
	}
}

func TestFormingThroughARemoteOfNoClusterIsRefused(t *testing.T) {
	clustered, _, _ := home(t)

	s := api.Server{}
	s.Auth = "trusted"
	s.Environment.ServerName = "node-1"

	node := fake.NewNode(t)
	node.Handle("/1.0", s)

	cert, key := fake.ClientCertificate(t)
	alone := func() *module.Target {
		return &module.Target{Name: "home", Entries: []string{node.URL()}, ClientCertificate: cert, ClientKey: key, ServerCertificate: node.Certificate()}
	}

	cases := []struct {
		name    string
		target  *module.Target
		top     *topology.Topology
		forms   bool
		dryRun  bool
		refused bool
	}{
		{"a forming operation", alone(), addressed(), true, false, true},
		{"its dry run", alone(), addressed(), true, true, true},
		{"an operation that doesn't form", alone(), addressed(), false, false, false},
		{"a forming operation without a topology", alone(), nil, true, false, false},
		{"a forming operation on a formed cluster", clustered(), addressed(), true, false, false},
	}

	for _, tc := range cases {
		w := newWorld()
		tc.target.Topology = tc.top

		o := op.New(op.Spec[struct{}]{Name: "op", Forms: tc.forms, Plan: func(p *plan.Plan, _ *model.Cluster, _ struct{}) {
			p.Step(plan.Step{Name: "a", Do: w.set("a")})
		}})

		_, r, err := operateIn(t, t.TempDir(), tc.target, w, engine.Request{Intent: o.With(struct{}{}), DryRun: tc.dryRun, Yes: true})

		records, listErr := r.Records().List()
		if listErr != nil {
			t.Fatalf("%s: List: %v", tc.name, listErr)
		}

		switch {
		case !tc.refused && (err != nil || !w.has("a")):
			t.Fatalf("%s: Operate() = %v with a's Do run %t, want nil and a", tc.name, err, w.has("a"))
		case tc.refused && (!errors.Is(err, engine.ErrRefused) || !strings.Contains(err.Error(), "incus remote remove home") || !strings.Contains(err.Error(), "The certificates of the nodes aren't checked until it is done") || w.has("a") || len(records) != 0):
			t.Fatalf("%s: Operate() = %v with a's Do run %t and the records %+v, want ErrRefused naming incus remote remove home and that no certificate is checked then, no Do and no record", tc.name, err, w.has("a"), records)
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

	_, _, err := operate(t, target, newWorld(), engine.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "k", Do: keepN})
	})
	if err != nil || keepErr != nil || k.saved["env:lab:1 m"] != `{"N":1}` {
		t.Fatalf("Operate() = %v, Keep() = %v and the keeper has %v, want nil and m's document under env:lab:1", err, keepErr, k.saved)
	}

	_, _, err = operate(t, lab(), newWorld(), engine.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "k", Do: keepN})
	})
	if err != nil || keepErr == nil || !strings.Contains(keepErr.Error(), "lab keeps nothing") {
		t.Fatalf("without a keeper Operate() = %v and Keep() = %v, want nil and an error that lab keeps nothing", err, keepErr)
	}

	w := newWorld()
	target = lab()
	target.Keeper = &keeper{err: errors.New("disk full")}

	_, _, err = operate(t, target, w, engine.Request{}, func(p *plan.Plan, _ *model.Cluster) {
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
	out, r, err := operate(t, lab(), newWorld(), engine.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Post("p", reports("not yet", "not yet"))
	})

	want := []string{"wait postconditions: waiting, p: not yet", "wait postconditions: done", "post p: ok", done(r)}
	if err != nil || !slices.Equal(lines(out), want) {
		t.Fatalf("Operate() = %v with the output %q, want nil and %q", err, lines(out), want)
	}

	engine.SetPostDeadline(t, 100*time.Millisecond)

	_, _, err = operate(t, lab(), newWorld(), engine.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Post("p", fails("never"))
	})
	if !errors.Is(err, engine.ErrTimeout) || !strings.Contains(err.Error(), "p: never") {
		t.Fatalf("Operate() = %v, want ErrTimeout with p: never in the report", err)
	}
}

// flaky is a plan whose step a is done and whose step b fails with boom until it's fixed.
type flaky struct {
	w     *world
	fixed bool
}

func (f *flaky) build(p *plan.Plan, _ *model.Cluster) {
	p.Step(plan.Step{Name: "a", Do: f.w.set("a"), Done: is("a")})
	p.Step(plan.Step{Name: "b", Do: func(ctx context.Context, a *plan.Action) error {
		if !f.fixed {
			return plan.Final(errors.New("boom"))
		}

		return f.w.set("b")(ctx, a)
	}, Done: is("b")})
}

// unfinished runs build on w through lab under state, expects it to fail, and is the operation's id.
func unfinished(t *testing.T, state string, w *world, build func(p *plan.Plan, c *model.Cluster)) string {
	t.Helper()

	_, r, err := operateIn(t, state, lab(), w, engine.Request{Intent: intent(build)})
	if err == nil {
		t.Fatalf("Operate() = nil, want it to fail")
	}

	return r.ID
}

func TestFailedOperationIsUnfinished(t *testing.T) {
	f := &flaky{w: newWorld()}

	_, r, err := operateIn(t, t.TempDir(), lab(), f.w, engine.Request{Intent: intent(f.build)})
	if err == nil || !strings.Contains(err.Error(), "boom") || !strings.Contains(err.Error(), "virga operation resume "+r.ID) {
		t.Fatalf("Operate() = %v, want boom and virga operation resume %s", err, r.ID)
	}

	rec, err := r.Records().Get(r.ID)
	if err != nil || rec.Status != engine.Unfinished || !strings.Contains(rec.Failure, "boom") || !rec.Ended.IsZero() || rec.Holder != (engine.Holder{}) {
		t.Fatalf("Get() = %+v, %v, want it unfinished with the failure boom, no end and no process", rec, err)
	}

	log, err := r.Records().Log(r.ID)
	if err != nil || !slices.Equal(outcomes(log), []string{"step a: started", "step a: done", "step b: started", "step b: failed"}) {
		t.Fatalf("Log() = %q, %v, want a done and b failed, each after its start", outcomes(log), err)
	}

	// A cancel, as an interrupt gives, cuts step c short after its Do.
	ctx, cancel := context.WithCancel(t.Context())
	r, _ = start(t, engine.Options{StateDir: t.TempDir(), Target: lab(), Modules: []module.Module{worldModule{w: newWorld()}}})

	err = r.Operate(ctx, engine.Request{Name: "test.op", Intent: intent(func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "c", Do: func(context.Context, *plan.Action) error {
			cancel()

			return nil
		}, Done: is("c")})
	})})
	if err == nil || !strings.Contains(err.Error(), "step c") || !strings.HasSuffix(err.Error(), "virga operation abandon "+r.ID) {
		t.Fatalf("a cancelled Operate() = %v, want step c and the resume and abandon of %s last", err, r.ID)
	}

	log, err = r.Records().Log(r.ID)
	if err != nil || !slices.Equal(outcomes(log), []string{"step c: started", "step c: failed"}) {
		t.Fatalf("a cancelled run's Log() = %q, %v, want c started and failed", outcomes(log), err)
	}
}

func TestARunOperatesTwice(t *testing.T) {
	w := newWorld()

	_, r, err := operate(t, lab(), w, engine.Request{}, func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "a", Do: w.set("a"), Done: is("a")})
	})
	if err != nil {
		t.Fatalf("the first Operate() = %v, want nil", err)
	}

	err = r.Operate(t.Context(), engine.Request{Name: "test.op", Intent: intent(func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "b", Do: w.set("b"), Done: is("b")})
	})})
	if err != nil || !w.has("b") {
		t.Fatalf("the second Operate() of the run = %v with b set %t, want nil and b", err, w.has("b"))
	}

	records, err := r.Records().List()
	named := slices.IndexFunc(records, func(rec engine.Record) bool { return rec.ID == r.ID })

	if err != nil || len(records) != 2 || named < 0 || slices.ContainsFunc(records, func(rec engine.Record) bool { return !slices.Equal(rec.Runs, []string{r.ID}) }) {
		t.Fatalf("List() = %+v, %v, want two records of the run, one named by its id", records, err)
	}
}

func TestSecondOperationIsRefused(t *testing.T) {
	state := t.TempDir()
	f := &flaky{w: newWorld()}
	id := unfinished(t, state, f.w, f.build)

	second := func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "c", Do: f.w.set("c")})
	}

	_, r, err := operateIn(t, state, lab(), f.w, engine.Request{Intent: intent(second)})
	if !errors.Is(err, engine.ErrRefused) || !strings.Contains(err.Error(), "virga operation resume "+id) ||
		!strings.Contains(err.Error(), "virga operation abandon "+id) || f.w.has("c") {
		t.Fatalf("Operate() = %v with c's Do run %t, want ErrRefused naming resume and abandon of %s, and no Do", err, f.w.has("c"), id)
	}

	records, err := r.Records().List()
	if err != nil || len(records) != 1 {
		t.Fatalf("List() = %+v, %v, want the unfinished record alone", records, err)
	}

	out, _, err := operateIn(t, state, lab(), f.w, engine.Request{Intent: intent(second), DryRun: true})
	if err != nil || !slices.ContainsFunc(lines(out), func(line string) bool { return strings.HasPrefix(line, "note ") && strings.Contains(line, id) }) {
		t.Fatalf("a dry run's Operate() = %v with the output %q, want nil and a note that names %s", err, lines(out), id)
	}
}

func TestResume(t *testing.T) {
	state := t.TempDir()
	f := &flaky{w: newWorld()}
	id := unfinished(t, state, f.w, f.build)
	f.fixed = true

	out, r, err := operateIn(t, state, lab(), f.w, engine.Request{Intent: intent(f.build), Resume: id})
	if err != nil || !f.w.has("b") {
		t.Fatalf("the resume's Operate() = %v with b set %t, want nil and b", err, f.w.has("b"))
	}

	want := []string{"plan test.op on lab: 0 nodes", "  1 step to do, 1 done already", "step a: done already", "step b: to do", "operation " + id + ": started", "step a: done already", "step b: done", "operation " + id + ": done"}
	if !slices.Equal(lines(out), want) {
		t.Fatalf("the output is %q, want %q", lines(out), want)
	}

	rec, err := r.Records().Get(id)
	if err != nil || rec.Status != engine.Done || len(rec.Args) != 2 || !slices.Equal(rec.Runs, []string{id, r.ID}) {
		t.Fatalf("Get() = %+v, %v, want it done with both runs and their arguments", rec, err)
	}
}

func TestResumeRunsAStepThatRunsAgain(t *testing.T) {
	state := t.TempDir()
	w := newWorld()
	ran := map[string]int{}
	fixed := false

	count := func(key string) func(context.Context, *plan.Action) error {
		return func(context.Context, *plan.Action) error {
			ran[key]++
			if key == "c" && !fixed {
				return errors.New("boom")
			}

			return nil
		}
	}

	build := func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "a", Do: count("a"), Again: true})
		p.Step(plan.Step{Name: "b", Do: count("b")})
		p.Step(plan.Step{Name: "c", Do: count("c")})
	}

	id := unfinished(t, state, w, build)
	fixed = true

	out, _, err := operateIn(t, state, lab(), w, engine.Request{Intent: intent(build), Resume: id})
	if err != nil || !maps.Equal(ran, map[string]int{"a": 2, "b": 1, "c": 2}) {
		t.Fatalf("the resume's Operate() = %v with the Dos run %v, want nil, b once and a and c twice", err, ran)
	}

	want := []string{
		"plan test.op on lab: 0 nodes", "  2 steps to do, 1 done already", "step a: to do", "step b: done already", "step c: to do", "operation " + id + ": started",
		"step a: done", "step b: done already", "step c: done", "operation " + id + ": done",
	}

	if !slices.Equal(lines(out), want) {
		t.Fatalf("the output is %q, want %q", lines(out), want)
	}
}

func TestResumeSkipsWhatTheRecordSaysRan(t *testing.T) {
	state := t.TempDir()
	w := newWorld()
	ran := map[string]int{}
	fixed := false

	count := func(key string) func(context.Context, *plan.Action) error {
		return func(context.Context, *plan.Action) error {
			ran[key]++
			if key == "c" && !fixed {
				return errors.New("boom")
			}

			return nil
		}
	}

	build := func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "a", Do: count("a")})
		p.Step(plan.Step{Name: "b", Do: count("b")})
		p.Step(plan.Step{Name: "c", Do: count("c")})
	}

	id := unfinished(t, state, w, build)
	fixed = true

	out, _, err := operateIn(t, state, lab(), w, engine.Request{Intent: intent(build), Resume: id})
	if err != nil || !maps.Equal(ran, map[string]int{"a": 1, "b": 1, "c": 2}) {
		t.Fatalf("the resume's Operate() = %v with the Dos run %v, want nil, a and b once and c twice", err, ran)
	}

	want := []string{
		"plan test.op on lab: 0 nodes", "  1 step to do, 2 done already", "step a: done already", "step b: done already", "step c: to do", "operation " + id + ": started",
		"step a: done already", "step b: done already", "step c: done", "operation " + id + ": done",
	}

	if !slices.Equal(lines(out), want) {
		t.Fatalf("the output is %q, want %q", lines(out), want)
	}
}

func TestAResumeKnowsWhatBegan(t *testing.T) {
	state := t.TempDir()
	w := newWorld("a")

	var began, finished map[string]bool

	fails := func(err error) func(context.Context, *plan.Action) error {
		return func(context.Context, *plan.Action) error { return err }
	}

	build := func(p *plan.Plan, _ *model.Cluster) {
		began, finished = map[string]bool{}, map[string]bool{}
		for _, name := range []string{"a", "first", "b", "c", "d"} {
			began[name], finished[name] = p.Began(name), p.Finished(name)
		}

		p.Step(plan.Step{Name: "a", Do: w.set("a"), Done: is("a")})
		p.Step(plan.Step{Name: "first", Do: w.set("first"), Done: is("first")})
		p.Step(plan.Step{Name: "b", Do: fails(plan.Final(errors.New("boom"))), Done: is("b")})
		p.Step(plan.Step{Name: "c", Do: fails(plan.Unsent(errors.New("boom"))), Done: is("c")})
		p.Step(plan.Step{Name: "d", Do: w.set("d"), Done: is("d")})
	}

	id := unfinished(t, state, w, build)
	none := map[string]bool{"a": false, "first": false, "b": false, "c": false, "d": false}

	if !maps.Equal(began, none) || !maps.Equal(finished, none) {
		t.Fatalf("while the first run planned Began was %v and Finished %v, want false for all", began, finished)
	}

	resume := func() {
		_, _, err := operateIn(t, state, lab(), w, engine.Request{Intent: intent(build), Resume: id})
		if err == nil || !maps.Equal(began, map[string]bool{"a": false, "first": true, "b": true, "c": false, "d": false}) {
			t.Fatalf("a resume's Operate() = %v and while it planned Began was %v, want boom again and first and b alone begun", err, began)
		}

		// b failed in the first run and is passed over since.
		if !maps.Equal(finished, map[string]bool{"a": false, "first": true, "b": false, "c": false, "d": false}) {
			t.Fatalf("while a resume planned Finished was %v, want first alone", finished)
		}
	}

	// The first resume fails on c, and the second plans after it.
	w.put("b")
	resume()
	resume()

	log, err := engine.OpenRecords(state).Log(id)

	want := []string{
		"step a: skipped", "step first: started", "step first: done", "step b: started", "step b: failed",
		"step a: skipped", "step first: skipped", "step b: skipped", "step c: started", "step c: failed, unsent",
		"step a: skipped", "step first: skipped", "step b: skipped", "step c: started", "step c: failed, unsent",
	}

	if err != nil || !slices.Equal(outcomes(log), want) {
		t.Fatalf("Log() = %q, %v, want %q", outcomes(log), err, want)
	}
}

func TestAStepAnEarlierRunAskedStaysBegun(t *testing.T) {
	cases := []struct {
		runs  []string // how each run's request ended
		began bool
	}{
		{[]string{"asked", "unsent"}, true},
		{[]string{"unsent", "asked"}, true},
		{[]string{"unsent", "asked", "unsent"}, true},
		{[]string{"unsent", "unsent"}, false},
		{[]string{"killed", "unsent"}, true},
	}

	for _, tc := range cases {
		t.Run(strings.Join(tc.runs, ", then "), func(t *testing.T) {
			state := t.TempDir()
			w := newWorld()
			id := ""

			var (
				ends  string
				began bool
			)

			build := func(p *plan.Plan, _ *model.Cluster) {
				began = p.Began("b")

				p.Step(plan.Step{Name: "b", Do: func(context.Context, *plan.Action) error {
					if ends == "asked" {
						return nil
					}

					return plan.Unsent(errors.New("boom"))
				}, Done: is("b"), Deadline: 20 * time.Millisecond})
			}

			for _, ends = range append(tc.runs, "unsent") {
				_, r, err := operateIn(t, state, lab(), w, engine.Request{Intent: intent(build), Resume: id})
				if err == nil {
					t.Fatalf("Operate() of a run that ends %s = nil, want it to fail", ends)
				}

				id = cmp.Or(id, r.ID)

				if ends == "killed" {
					cutLastOutcome(t, state, id)
				}
			}

			if began != tc.began {
				t.Fatalf("in the run after them Began(b) = %t, want %t", began, tc.began)
			}
		})
	}
}

func TestAResumeKnowsWhatAStepWasAnswered(t *testing.T) {
	state := t.TempDir()
	w := newWorld()
	id := ""

	var fails error

	answered := map[string]string{}

	build := func(p *plan.Plan, _ *model.Cluster) {
		answered["a"], answered["b"] = p.Answered("a"), p.Answered("b")

		p.Step(plan.Step{Name: "a", Do: w.set("a"), Done: is("a")})
		p.Step(plan.Step{Name: "b", Do: func(context.Context, *plan.Action) error { return fails }, Done: is("b")})
	}

	runs := []struct {
		fails  error
		before string // the answer of b the run plans with
	}{
		{plan.Unsent(errors.New("no route")), ""},
		{plan.Refused(errors.New("POST: 502 Bad Gateway"), "502 Bad Gateway"), ""},
		{plan.Unsent(errors.New("no route")), "502 Bad Gateway"},
		{plan.Refused(errors.New("POST: 500 boom"), "500 boom"), "502 Bad Gateway"},
		{plan.Final(errors.New("boom")), "500 boom"},
		{plan.Final(errors.New("boom")), "500 boom"},
	}

	for i, run := range runs {
		fails = run.fails

		_, r, err := operateIn(t, state, lab(), w, engine.Request{Intent: intent(build), Resume: id})
		if err == nil || answered["a"] != "" || answered["b"] != run.before {
			t.Fatalf("run %d: Operate() = %v and while it planned a was answered %q and b %q, want an error, nothing and %q", i+1, err, answered["a"], answered["b"], run.before)
		}

		id = cmp.Or(id, r.ID)
	}

	log, err := engine.OpenRecords(state).Log(id)

	var answers []string

	for _, out := range log {
		if out.Name == "b" && out.Outcome == "failed" {
			answers = append(answers, out.Answer)
		}
	}

	if err != nil || !slices.Equal(answers, []string{"", "502 Bad Gateway", "", "500 boom", "", ""}) {
		t.Fatalf("Log() = %+v, %v with the answers %q of b's failures, want each refusal's alone", log, err, answers)
	}
}

// cutLastOutcome removes the last line of operation id's log under state, as a process killed before it wrote the line leaves the log.
func cutLastOutcome(t *testing.T, state, id string) {
	t.Helper()

	path := filepath.Join(state, "operations", id, "log.jsonl")

	log, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the operation's log: %v", err)
	}

	log = bytes.TrimSuffix(log, []byte("\n"))

	err = os.WriteFile(path, log[:bytes.LastIndexByte(log, '\n')+1], 0o600)
	if err != nil {
		t.Fatalf("cutting the operation's log: %v", err)
	}
}

func TestResumeBuildsFromTheRecordedModel(t *testing.T) {
	state := t.TempDir()
	w := newWorld()
	fixed := false

	build := func(p *plan.Plan, c *model.Cluster) {
		if is("x")(c) != nil {
			p.Step(plan.Step{Name: "x", Do: w.set("x"), Done: is("x")})
		}

		p.Step(plan.Step{Name: "y", Do: func(context.Context, *plan.Action) error {
			if !fixed {
				return plan.Final(errors.New("boom"))
			}

			w.put("y")

			return nil
		}, Done: is("y")})
	}

	id := unfinished(t, state, w, build)
	fixed = true

	out, _, err := operateIn(t, state, lab(), w, engine.Request{Intent: intent(build), Resume: id})
	if err != nil || !slices.Contains(lines(out), "step x: done already") || !w.has("y") {
		t.Fatalf("the resume's Operate() = %v with the output %q, want nil and x done already", err, lines(out))
	}
}

// plain is a module of that name with Name and Reads alone.
type plain string

func (p plain) Name() string {
	return string(p)
}

func (plain) Reads() []string {
	return nil
}

func TestResumeWithAModuleThatObservesNothing(t *testing.T) {
	cases := []struct {
		name  string
		model string // the recorded model
		want  string // the start of the refusal, with %s for the operation, "" when the resume runs
	}{
		{name: "a record with a part of it", model: `{"core":{"nodes":{},"members":{}},"plain":{},"world":{}}`},
		{name: "a record without a part of it", model: `{"core":{"nodes":{},"members":{}},"world":{}}`},
		{
			name:  "a record that lacks the part of a module that observes",
			model: `{"core":{"nodes":{},"members":{}},"plain":{}}`,
			want:  "operation %s began in a virga without module world, which is loaded now",
		},
	}

	for _, tc := range cases {
		state := t.TempDir()
		f := &flaky{w: newWorld()}
		id := unfinished(t, state, f.w, f.build)
		f.fixed = true

		err := os.WriteFile(filepath.Join(state, "operations", id, "model.json"), []byte(tc.model), 0o600)
		if err != nil {
			t.Fatalf("WriteFile: %v", err)
		}

		r, _ := start(t, engine.Options{StateDir: state, Target: lab(), Modules: []module.Module{worldModule{w: f.w}, plain("plain")}})
		err = r.Operate(t.Context(), engine.Request{Name: "test.op", Intent: intent(f.build), Resume: id})

		if tc.want == "" {
			if err != nil || !f.w.has("b") {
				t.Fatalf("%s: the resume's Operate() = %v with b set %t, want nil and b", tc.name, err, f.w.has("b"))
			}

			continue
		}

		if !errors.Is(err, engine.ErrRefused) || !strings.Contains(err.Error(), fmt.Sprintf(tc.want, id)) || f.w.has("b") {
			t.Fatalf("%s: the resume's Operate() = %v with b set %t, want ErrRefused naming world, and no b", tc.name, err, f.w.has("b"))
		}
	}
}

func TestResumeEvaluatesGatesLive(t *testing.T) {
	state := t.TempDir()
	f := &flaky{w: newWorld()}

	build := func(p *plan.Plan, c *model.Cluster) {
		p.Gate("isn't blocked", func(c *model.Cluster) error {
			if is("blocked")(c) == nil {
				return errors.New("it is blocked")
			}

			return nil
		})
		f.build(p, c)
	}

	id := unfinished(t, state, f.w, build)
	f.w.put("blocked")
	f.fixed = true

	_, r, err := operateIn(t, state, lab(), f.w, engine.Request{Intent: intent(build), Resume: id})
	if !errors.Is(err, engine.ErrRefused) || !strings.Contains(err.Error(), "it is blocked") || f.w.has("b") {
		t.Fatalf("the resume's Operate() = %v with b set %t, want ErrRefused with it is blocked, and no b", err, f.w.has("b"))
	}

	rec, err := r.Records().Get(id)
	if err != nil || rec.Status != engine.Unfinished || len(rec.Runs) != 1 || len(rec.Args) != 1 {
		t.Fatalf("Get() = %+v, %v, want it unfinished with the first run alone", rec, err)
	}
}

// keys are the arguments of an operation that sets each key, failing on boom.
type keys struct {
	Keys []string `flag:"key"`
}

func TestResumeTakesNewArguments(t *testing.T) {
	state := t.TempDir()
	w := newWorld()

	set := op.New(op.Spec[keys]{Name: "set", Plan: func(p *plan.Plan, _ *model.Cluster, a keys) {
		for _, key := range a.Keys {
			p.Step(plan.Step{Name: "set " + key, Do: func(context.Context, *plan.Action) error {
				if key == "boom" {
					return plan.Final(errors.New("boom"))
				}

				w.put(key)

				return nil
			}, Done: is(key)})
		}
	}})

	first := set.With(keys{Keys: []string{"a", "boom"}})

	_, r, err := operateIn(t, state, lab(), w, engine.Request{Intent: first})
	if err == nil {
		t.Fatalf("Operate() = nil, want boom")
	}

	id := r.ID
	resumed := set.With(keys{Keys: []string{"a", "c"}})

	out, _, err := operateIn(t, state, lab(), w, engine.Request{Intent: resumed, Resume: id})
	if err != nil || !w.has("c") || slices.ContainsFunc(lines(out), func(line string) bool { return strings.Contains(line, "boom") }) {
		t.Fatalf("the resume's Operate() = %v with c set %t and the output %q, want nil, c, and no step set boom", err, w.has("c"), lines(out))
	}

	rec, err := r.Records().Get(id)
	if err != nil || len(rec.Args) != 2 || compact(t, rec.Args[0]) != string(first.JSON()) || compact(t, rec.Args[1]) != string(resumed.JSON()) {
		t.Fatalf("Get() = %+v, %v, want the arguments of both runs", rec, err)
	}
}

// compact is the JSON text without its indent.
func compact(t *testing.T, data json.RawMessage) string {
	t.Helper()

	var buf bytes.Buffer

	err := json.Compact(&buf, data)
	if err != nil {
		t.Fatalf("Compact: %v", err)
	}

	return buf.String()
}

func TestResumeRefuses(t *testing.T) {
	host, err := os.Hostname()
	if err != nil {
		t.Fatalf("Hostname: %v", err)
	}

	exited := exec.Command("true")

	err = exited.Run()
	if err != nil {
		t.Fatalf("running true: %v", err)
	}

	holder, err := engine.HolderOf(os.Getpid())
	if err != nil {
		t.Fatalf("HolderOf: %v", err)
	}

	cases := []struct {
		name   string
		id     string                   // "" resumes the record's
		edit   func(rec *engine.Record) // nil leaves the record
		model  string                   // the recorded model, "" leaves it
		target string                   // "" is lab
		op     string                   // "" is test.op
		want   []string                 // in the error, nil when the resume runs
	}{
		{name: "an id no record has", id: "20261219-101530-00000000", want: []string{"20261219-101530-00000000"}},
		{name: "a done record", edit: func(rec *engine.Record) { rec.Status = engine.Done }, want: []string{"done"}},
		{name: "an abandoned record", edit: func(rec *engine.Record) { rec.Status = engine.Abandoned }, want: []string{"abandoned"}},
		{name: "another cluster", target: "other", want: []string{"lab", "other"}},
		{name: "another operation", op: "test.other", want: []string{"test.op", "test.other"}},
		{name: "a process that runs it", edit: func(rec *engine.Record) { rec.Holder = holder }, want: []string{strconv.Itoa(os.Getpid())}},
		{name: "another process with its PID", edit: func(rec *engine.Record) { rec.Holder, rec.Start = holder, holder.Start+1 }},
		{name: "another host", edit: func(rec *engine.Record) { rec.Host, rec.PID = "elsewhere", 1 }, want: []string{"elsewhere"}},
		{name: "a process that exited", edit: func(rec *engine.Record) { rec.Host, rec.PID = host, exited.Process.Pid }},
		{name: "a module this binary lacks", model: `{"core":{"nodes":{},"members":{}},"gone":{}}`, want: []string{"gone"}},
		{
			name:  "a model without one of the binary's modules",
			model: `{"core":{"nodes":{},"members":{}}}`,
			want:  []string{"world", "Resume it with the virga that began it", "virga operation abandon"},
		},
	}

	for _, tc := range cases {
		state := t.TempDir()
		f := &flaky{w: newWorld()}
		id := unfinished(t, state, f.w, f.build)
		f.fixed = true
		dir := filepath.Join(state, "operations", id)

		if tc.edit != nil {
			editRecord(t, dir, tc.edit)
		}

		if tc.model != "" {
			err = os.WriteFile(filepath.Join(dir, "model.json"), []byte(tc.model), 0o600)
			if err != nil {
				t.Fatalf("WriteFile: %v", err)
			}
		}

		target := lab()
		target.Name = cmp.Or(tc.target, target.Name)
		before := files(t, dir)

		_, _, err = operateIn(t, state, target, f.w, engine.Request{Name: tc.op, Intent: intent(f.build), Resume: cmp.Or(tc.id, id)})
		if tc.want == nil {
			if err != nil || !f.w.has("b") {
				t.Fatalf("%s: the resume's Operate() = %v with b set %t, want nil and b", tc.name, err, f.w.has("b"))
			}

			continue
		}

		if !errors.Is(err, engine.ErrRefused) || f.w.has("b") {
			t.Fatalf("%s: the resume's Operate() = %v with b set %t, want ErrRefused and no b", tc.name, err, f.w.has("b"))
		}

		for _, want := range tc.want {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("%s: the resume's Operate() = %v, want %q in it", tc.name, err, want)
			}
		}

		if !maps.Equal(files(t, dir), before) {
			t.Fatalf("%s: the record changed", tc.name)
		}
	}
}

// files are the contents of each file in dir, by name.
func files(t *testing.T, dir string) map[string]string {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}

	contents := map[string]string{}

	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}

		contents[entry.Name()] = string(data)
	}

	return contents
}

func TestOperateDetaches(t *testing.T) {
	state := t.TempDir()
	w := newWorld()
	ran := 0

	build := func(p *plan.Plan, _ *model.Cluster) {
		p.Gate("g", holds)
		p.Step(plan.Step{Name: "a", Do: func(context.Context, *plan.Action) error {
			ran++
			w.put("a")

			return nil
		}, Done: is("a")})
	}

	var got string

	out, r, err := operateIn(t, state, lab(), w, engine.Request{Intent: intent(build), Detach: func(id string) { got = id }})
	if err != nil || got != r.ID || ran != 0 {
		t.Fatalf("Operate() = %v with Detach given %q and a's Do run %d times, want nil, %s and no Do", err, got, ran, r.ID)
	}

	want := []string{"1 gate ok", "plan test.op on lab: 0 nodes", "  1 step to do", "step a: to do"}
	if !slices.Equal(lines(out), want) {
		t.Fatalf("the output is %q, want %q", lines(out), want)
	}

	rec, err := r.Records().Get(got)
	if err != nil || rec.Status != engine.Unfinished || len(rec.Runs) != 1 || rec.Holder != (engine.Holder{}) {
		t.Fatalf("Get() = %+v, %v, want it unfinished with one run and no process", rec, err)
	}

	log, err := r.Records().Log(got)
	if err != nil || len(log) != 0 {
		t.Fatalf("Log() = %q, %v, want it empty", outcomes(log), err)
	}

	_, resumed, err := operateIn(t, state, lab(), w, engine.Request{Intent: intent(build), Resume: got})
	if err != nil || ran != 1 {
		t.Fatalf("the resume's Operate() = %v with a's Do run %d times, want nil and once", err, ran)
	}

	rec, err = resumed.Records().Get(got)
	if err != nil || rec.Status != engine.Done || !slices.Equal(rec.Runs, []string{got, resumed.ID}) {
		t.Fatalf("after the resume Get() = %+v, %v, want it done with both runs", rec, err)
	}
}

func TestDetachNeedsARecord(t *testing.T) {
	remote, _, _ := home(t)
	no := func(string) (bool, error) { return false, nil }

	cases := []struct {
		name     string
		target   *module.Target
		q        engine.Request
		gate     model.Check
		want     string
		observes bool
	}{
		{"a carrier", lab(), engine.Request{By: engine.Command{Path: "./carry.sh"}}, holds, "keeps no record", false},
		{"a failed gate", lab(), engine.Request{}, fails("no"), "gate g: no", true},
		{"a refused confirmation", remote(), engine.Request{Confirm: no}, holds, "not confirmed", true},
	}

	for _, tc := range cases {
		w := newWorld()
		detached := false
		tc.q.Detach = func(string) { detached = true }

		_, r, err := operate(t, tc.target, w, tc.q, func(p *plan.Plan, _ *model.Cluster) {
			p.Gate("g", tc.gate)
			p.Step(plan.Step{Name: "a", Do: w.set("a"), Done: is("a")})
		})
		if !errors.Is(err, engine.ErrRefused) || !strings.Contains(err.Error(), tc.want) || detached || w.has("a") {
			t.Fatalf("%s: Operate() = %v with Detach called %t and a's Do run %t, want ErrRefused with %q, no Detach and no Do", tc.name, err, detached, w.has("a"), tc.want)
		}

		if (w.observed() > 0) != tc.observes {
			t.Fatalf("%s: the world was observed %d times, want some %t", tc.name, w.observed(), tc.observes)
		}

		records, err := r.Records().List()
		if err != nil || len(records) != 0 {
			t.Fatalf("%s: List() = %+v, %v, want no record", tc.name, records, err)
		}
	}
}

func TestOperateObservesForItsOperationOnce(t *testing.T) {
	state := t.TempDir()
	w := newWorld()
	calls, fixed := 0, false

	var readErr error

	reading := op.New(op.Spec[struct{}]{
		Name: "op",
		Observe: func(_ context.Context, _ *module.Target, c *model.Cluster) error {
			calls++

			keys, ok := c.Part("world").(map[string]bool)
			if !ok {
				t.Fatalf("the operation's Observe got the world's part %v, want its keys", c.Part("world"))
			}

			keys["read"] = true

			return readErr
		},
		Plan: func(p *plan.Plan, c *model.Cluster, _ struct{}) {
			if is("read")(c) != nil {
				t.Errorf("Plan got a model without what the operation's Observe read")
			}

			p.Gate("g", is("read"))
			p.Wait(plan.Wait{Name: "w", Check: reports("one", "two"), Deadline: time.Minute})
			p.Step(plan.Step{Name: "a", Do: func(ctx context.Context, a *plan.Action) error {
				if !fixed {
					return plan.Final(errors.New("boom"))
				}

				return w.set("a")(ctx, a)
			}, Done: is("a")})
		},
	}).With(struct{}{})

	// operated runs q, and is how often it called the operation's Observe, its run and its error.
	operated := func(q engine.Request) (int, *engine.Run, error) {
		before := calls
		q.Intent = reading
		_, r, err := operateIn(t, state, lab(), w, q)

		return calls - before, r, err
	}

	n, first, err := operated(engine.Request{})
	if n != 1 || err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("the first run's Operate() = %v with %d calls of Observe, want boom and one", err, n)
	}

	n, _, err = operated(engine.Request{})
	if n != 0 || !errors.Is(err, engine.ErrRefused) {
		t.Fatalf("with an operation unfinished Operate() = %v with %d calls of Observe, want ErrRefused and none", err, n)
	}

	fixed = true

	n, _, err = operated(engine.Request{Resume: first.ID})
	if n != 1 || err != nil {
		t.Fatalf("the resume's Operate() = %v with %d calls of Observe, want nil and one", err, n)
	}

	observed := model.New()
	observed.SetPart("world", map[string]bool{})

	for what, q := range map[string]engine.Request{
		"a dry run":                   {DryRun: true},
		"a dry run of a command":      {DryRun: true, By: engine.Command{Path: "./op.sh"}},
		"a run on the caller's model": {Observed: observed},
	} {
		n, _, err = operated(q)
		if n != 1 || err != nil {
			t.Fatalf("%s: Operate() = %v with %d calls of Observe, want nil and one", what, err, n)
		}
	}

	readErr = errors.New("no index")

	_, r, err := operated(engine.Request{})
	if err == nil || !strings.Contains(err.Error(), "no index") {
		t.Fatalf("with an Observe that fails Operate() = %v, want its error no index", err)
	}

	_, err = r.Records().Get(r.ID)
	if !errors.Is(err, engine.ErrNoRecord) {
		t.Fatalf("with an Observe that fails Get() = %v, want ErrNoRecord", err)
	}
}
