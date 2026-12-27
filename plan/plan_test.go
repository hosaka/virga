package plan_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
)

func holds(*model.Cluster) error {
	return nil
}

func do(context.Context, *plan.Action) error {
	return nil
}

func checkNames(checks []model.NamedCheck) []string {
	var names []string
	for _, c := range checks {
		names = append(names, c.Name)
	}

	return names
}

func TestPlanKeepsOrder(t *testing.T) {
	p := plan.New(nil)
	p.Gate("g1", holds)
	p.Step(plan.Step{Name: "s1", Do: do})
	p.Wait(plan.Wait{Name: "w1", Check: holds, Deadline: time.Second})
	p.Step(plan.Step{Name: "s2", Do: do})
	p.Post("p1", holds)
	p.Note("n1")

	var entries []string
	for _, e := range p.Entries() {
		entries = append(entries, e.Kind()+" "+e.Name())
	}

	gates := checkNames(p.Gates())
	if !slices.Equal(gates, []string{"g1"}) {
		t.Errorf("Gates() = %v, want [g1]", gates)
	}

	want := []string{"step s1", "wait w1", "step s2"}
	if !slices.Equal(entries, want) {
		t.Errorf("Entries() = %v, want %v", entries, want)
	}

	posts := checkNames(p.Posts())
	if !slices.Equal(posts, []string{"p1"}) {
		t.Errorf("Posts() = %v, want [p1]", posts)
	}

	if !slices.Equal(p.Notes(), []string{"n1"}) {
		t.Errorf("Notes() = %v, want [n1]", p.Notes())
	}
}

func TestGateWithin(t *testing.T) {
	p := plan.New(nil)
	p.Gate("a", holds)
	p.GateWithin("b", 10*time.Second, holds)
	p.Gate("c", holds)

	gates := checkNames(p.Gates())
	if !slices.Equal(gates, []string{"a", "b", "c"}) {
		t.Errorf("Gates() = %v, want [a b c]", gates)
	}

	if p.Within("a") != 0 || p.Within("b") != 10*time.Second {
		t.Errorf("Within() = %s for a and %s for b, want 0s and 10s", p.Within("a"), p.Within("b"))
	}
}

func TestValidate(t *testing.T) {
	valid := plan.New(nil)
	valid.Gate("a", holds)
	valid.Step(plan.Step{Name: "a", Do: do})

	err := valid.Validate()
	if err != nil {
		t.Fatalf("a gate and a step both named a: Validate() = %v, want nil", err)
	}

	refused := []struct {
		name  string
		build func(p *plan.Plan)
		want  string // in the error, "" for any
	}{
		{"two steps named a", func(p *plan.Plan) {
			p.Step(plan.Step{Name: "a", Do: do})
			p.Step(plan.Step{Name: "a", Do: do})
		}, "step a"},
		{"two waits named w", func(p *plan.Plan) {
			p.Wait(plan.Wait{Name: "w", Check: holds, Deadline: time.Second})
			p.Wait(plan.Wait{Name: "w", Check: holds, Deadline: time.Second})
		}, "wait w"},
		{"a step without a name", func(p *plan.Plan) {
			p.Step(plan.Step{Do: do})
		}, ""},
		{"a step without Do", func(p *plan.Plan) {
			p.Step(plan.Step{Name: "join node-2"})
		}, "join node-2"},
		{"a wait without a deadline", func(p *plan.Plan) {
			p.Wait(plan.Wait{Name: "replicas in sync", Check: holds})
		}, "replicas in sync"},
		{"a wait with a remedy and no stall", func(p *plan.Plan) {
			p.Wait(plan.Wait{Name: "replicas in sync", Check: holds, Deadline: time.Second, Remedy: &plan.Remedy{Name: "reattach", Do: func(context.Context, *plan.Action, *model.Cluster) (bool, error) { return true, nil }}})
		}, "replicas in sync"},
		{"a wait whose remedy has a negative settle time", func(p *plan.Plan) {
			p.Wait(plan.Wait{Name: "replicas in sync", Check: holds, Deadline: time.Second, Stall: time.Second, Remedy: &plan.Remedy{Name: "reattach", Do: func(context.Context, *plan.Action, *model.Cluster) (bool, error) { return true, nil }, Settle: -time.Second}})
		}, "replicas in sync"},
		{"a gate without a check", func(p *plan.Plan) {
			p.Gate("one release", nil)
		}, "gate one release"},
		{"a postcondition without a check", func(p *plan.Plan) {
			p.Post("every node is an online member", nil)
		}, "postcondition every node is an online member"},
	}

	for _, tc := range refused {
		p := plan.New(nil)
		tc.build(p)

		err := p.Validate()
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Validate() = %v, want an error naming %q", tc.name, err, tc.want)
		}
	}
}

type greeter interface {
	Greet() string
}

// greets is a module that greets with its name.
type greets struct {
	module.Module
	name string
}

func (g greets) Greet() string {
	return g.name
}

// silent is a module that doesn't greet.
type silent struct {
	module.Module
}

func TestHooks(t *testing.T) {
	p := plan.New([]module.Module{greets{name: "x"}, silent{}, greets{name: "z"}})

	var got []string
	for _, h := range plan.Hooks[greeter](p) {
		got = append(got, h.Greet())
	}

	if !slices.Equal(got, []string{"x", "z"}) {
		t.Errorf("Hooks = %v, want [x z]", got)
	}

	none := plan.Hooks[greeter](plan.New(nil))
	if len(none) != 0 {
		t.Errorf("Hooks of a plan of no modules = %v, want none", none)
	}
}

func TestBegan(t *testing.T) {
	p := plan.New(nil)
	if p.Began("a") || p.Resumed() {
		t.Errorf("a new plan began a or is a resume's")
	}

	p.SetResumed(true)
	p.SetBegan([]string{"a", "c"})
	p.SetFinished(map[string]bool{"c": true})

	if p.Finished("a") || !p.Finished("c") {
		t.Errorf("after SetFinished(c) Finished(a) = %t and Finished(c) = %t, want false and true", p.Finished("a"), p.Finished("c"))
	}

	if !p.Began("a") || p.Began("b") || !p.Resumed() {
		t.Errorf("after SetBegan([a c]) and SetResumed(true) Began(a) = %t, Began(b) = %t and Resumed() = %t, want true, false and true", p.Began("a"), p.Began("b"), p.Resumed())
	}
}

func TestFinal(t *testing.T) {
	if plan.Final(nil) != nil {
		t.Fatal("Final(nil) isn't nil")
	}

	final := plan.Final(errors.New("boom"))
	if final.Error() != "boom" {
		t.Errorf("Final(boom).Error() = %q, want boom", final.Error())
	}

	for _, err := range []error{final, fmt.Errorf("x: %w", final), errors.Join(errors.New("other"), final)} {
		if !plan.IsFinal(err) {
			t.Errorf("IsFinal(%v) is false", err)
		}
	}

	for _, err := range []error{errors.New("boom"), nil} {
		if plan.IsFinal(err) {
			t.Errorf("IsFinal(%v) is true", err)
		}
	}
}

func TestUnsent(t *testing.T) {
	if plan.Unsent(nil) != nil {
		t.Fatal("Unsent(nil) isn't nil")
	}

	cause := errors.New("boom")

	unsent := plan.Unsent(cause)
	if unsent.Error() != "boom" || !errors.Is(unsent, cause) {
		t.Errorf("Unsent(boom) = %v, want boom's text and boom among its causes", unsent)
	}

	for _, err := range []error{unsent, fmt.Errorf("x: %w", unsent), plan.Unsent(plan.Final(cause))} {
		if !plan.IsUnsent(err) || !plan.IsFinal(err) {
			t.Errorf("IsUnsent(%v) = %t and IsFinal = %t, want both", err, plan.IsUnsent(err), plan.IsFinal(err))
		}
	}

	for _, err := range []error{cause, plan.Final(cause), nil} {
		if plan.IsUnsent(err) {
			t.Errorf("IsUnsent(%v) is true", err)
		}
	}
}

func TestRefused(t *testing.T) {
	if plan.Refused(nil, "502 Bad Gateway") != nil {
		t.Fatal("Refused(nil) isn't nil")
	}

	cause := errors.New("boom")

	for _, err := range []error{plan.Refused(cause, "502 Bad Gateway"), fmt.Errorf("x: %w", plan.Refused(cause, "502 Bad Gateway"))} {
		if plan.Answer(err) != "502 Bad Gateway" || !plan.IsUnsent(err) || !plan.IsFinal(err) || !errors.Is(err, cause) {
			t.Errorf("Refused(boom, 502 Bad Gateway) = %v has the answer %q, IsUnsent %t and IsFinal %t, want the answer, both and boom among its causes", err, plan.Answer(err), plan.IsUnsent(err), plan.IsFinal(err))
		}
	}

	for _, err := range []error{cause, plan.Unsent(cause), plan.Final(cause), nil} {
		if plan.Answer(err) != "" {
			t.Errorf("Answer(%v) = %q, want none", err, plan.Answer(err))
		}
	}
}

func TestAnswered(t *testing.T) {
	p := plan.New(nil)
	if p.Answered("a") != "" {
		t.Errorf("in a new plan a was answered %q, want nothing", p.Answered("a"))
	}

	p.SetAnswered(map[string]string{"a": "502 Bad Gateway"})

	if p.Answered("a") != "502 Bad Gateway" || p.Answered("b") != "" {
		t.Errorf("after SetAnswered(a) Answered(a) = %q and Answered(b) = %q, want 502 Bad Gateway and nothing", p.Answered("a"), p.Answered("b"))
	}
}

func TestActionTo(t *testing.T) {
	planned, joined := model.New(), model.New()
	planned.Nodes["node-3"] = model.Node{OwnCertificate: "own"}
	joined.Nodes["node-3"] = model.Node{}

	a := plan.Action{Target: &module.Target{ServerCertificate: "cluster"}}

	got := a.To(planned, "node-3").ServerCertificate
	if got != "own" {
		t.Fatalf("before any observation To() holds node-3 to %q, want what the plan's model has", got)
	}

	a.Target.Earlier = joined

	got = a.To(planned, "node-3").ServerCertificate
	if got != "cluster" {
		t.Fatalf("once an observation has node-3 as a member To() holds it to %q, want the cluster's", got)
	}
}

func TestValidateProbes(t *testing.T) {
	do := func(context.Context, *plan.Action) error { return nil }
	probe := func(context.Context, *plan.Action) error { return nil }
	holds := func(*model.Cluster) error { return nil }

	for name, c := range map[string]struct {
		build func(p *plan.Plan)
		want  string // "" for a plan that passes
	}{
		"a step with a probe and a Done": {func(p *plan.Plan) { p.Step(plan.Step{Name: "s", Do: do, Done: holds, Probe: probe}) }, ""},
		"a step with a probe alone":      {func(p *plan.Plan) { p.Step(plan.Step{Name: "s", Do: do, Probe: probe}) }, "step s has a probe and no Done"},
		"a step that runs again":         {func(p *plan.Plan) { p.Step(plan.Step{Name: "s", Do: do, Again: true}) }, ""},
		"a step again with a Done": {func(p *plan.Plan) {
			p.Step(plan.Step{Name: "s", Do: do, Done: holds, Again: true})
		}, "step s runs again and has a Done"},
		"a wait with a probe alone": {func(p *plan.Plan) { p.Wait(plan.Wait{Name: "w", Probe: probe, Deadline: time.Second}) }, ""},
		"a wait with both":          {func(p *plan.Plan) { p.Wait(plan.Wait{Name: "w", Check: holds, Probe: probe, Deadline: time.Second}) }, "wait w has a check and a probe"},
		"a wait with neither":       {func(p *plan.Plan) { p.Wait(plan.Wait{Name: "w", Deadline: time.Second}) }, "wait w has no check"},
	} {
		p := plan.New(nil)
		c.build(p)

		err := p.Validate()
		if (c.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: Validate() = %v, want %q", name, err, c.want)
		}
	}
}

func TestValidateRefusesAKeepingStepWithADone(t *testing.T) {
	do := func(context.Context, *plan.Action) error { return nil }
	holds := func(*model.Cluster) error { return nil }

	p := plan.New(nil)
	p.Step(plan.Step{Name: "note", Do: do, Done: holds, Keeps: true})

	err := p.Validate()

	const want = "step note keeps a fact and has a Done, which only a step that changes something has"
	if err == nil || err.Error() != want {
		t.Fatalf("Validate() = %v, want %q", err, want)
	}
}
