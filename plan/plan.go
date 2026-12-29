// Package plan is what an operation decides to do: gates, steps, waits, postconditions, notes and a summary.
package plan

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/seam"
)

// DefaultStepDeadline is how long a step's Done may take to hold after Do when the step names none.
const DefaultStepDeadline = time.Minute

// Plan is an operation's gates, its steps and waits in order, its postconditions, its notes and its summary.
type Plan struct {
	modules   []module.Module
	gates     []model.NamedCheck
	within    map[string]time.Duration // how long each gate of GateWithin may take to hold, by name
	sections  []Section                // the steps, the waits and the notes
	posts     []model.NamedCheck
	summaries []Summary
	resumed   bool
	carried   bool
	began     map[string]bool   // the steps an earlier run of the operation began, by name
	finished  map[string]bool   // the steps an earlier run of the operation carried out to their end, by name
	answered  map[string]string // the error answer each step's request got last in an earlier run, by name
}

// New is an empty plan whose hooks come from modules, given in module order.
func New(modules []module.Module) *Plan {
	return &Plan{modules: modules, within: map[string]time.Duration{}}
}

// Resumed reports whether an earlier run of the operation left it unfinished.
func (p *Plan) Resumed() bool {
	return p.resumed
}

// SetResumed says whether the plan is a resume's, before the intent plans.
func (p *Plan) SetResumed(resumed bool) {
	p.resumed = resumed
}

// Carried reports whether a command or a person carries the operation out, so of the plan's entries only the steps with Keeps run.
func (p *Plan) Carried() bool {
	return p.carried
}

// SetCarried says whether a command or a person carries the operation out, before the intent plans.
func (p *Plan) SetCarried(carried bool) {
	p.carried = carried
}

// Began reports whether an earlier run of the operation began the step of that name. A first run began none, and a step whose request was Unsent each time never began.
func (p *Plan) Began(step string) bool {
	return p.began[step]
}

// SetBegan gives a resume's plan the steps its record has as begun, before the intent plans.
func (p *Plan) SetBegan(steps []string) {
	p.began = map[string]bool{}
	for _, step := range steps {
		p.began[step] = true
	}
}

// Finished reports whether an earlier run of the operation carried out the step of that name to its end. One that failed and is passed over since its Done holds didn't finish.
func (p *Plan) Finished(step string) bool {
	return p.finished[step]
}

// SetFinished gives a resume's plan the steps its record has as done, before the intent plans.
func (p *Plan) SetFinished(steps map[string]bool) {
	p.finished = steps
}

// Answered is the error answer that a request of the step got last in an earlier run, "" when it got none.
func (p *Plan) Answered(step string) string {
	return p.answered[step]
}

// SetAnswered gives a resume's plan the error answers its record has, by step, before the intent plans.
func (p *Plan) SetAnswered(answers map[string]string) {
	p.answered = answers
}

// Gate adds a condition that must hold before any step.
func (p *Plan) Gate(name string, check model.Check) {
	p.gates = append(p.gates, model.NamedCheck{Name: name, Check: check})
}

// GateWithin adds a gate whose failure can pass by itself, so it refuses only once within has passed.
func (p *Plan) GateWithin(name string, within time.Duration, check model.Check) {
	p.Gate(name, check)
	p.within[name] = within
}

// Step adds a step after the entries added so far.
func (p *Plan) Step(s Step) {
	p.add(Entry{Step: &s})
}

// Wait adds a wait after the entries added so far.
func (p *Plan) Wait(w Wait) {
	p.add(Entry{Wait: &w})
}

// Post adds a postcondition, a check that says the operation worked.
func (p *Plan) Post(name string, check model.Check) {
	p.posts = append(p.posts, model.NamedCheck{Name: name, Check: check})
}

// Gates are the plan's gates, in the order they were added.
func (p *Plan) Gates() []model.NamedCheck {
	return p.gates
}

// Within is how long the gate may take to hold, 0 for one that refuses at once.
func (p *Plan) Within(gate string) time.Duration {
	return p.within[gate]
}

// Posts are the plan's postconditions, in the order they were added.
func (p *Plan) Posts() []model.NamedCheck {
	return p.posts
}

// Validate refuses a plan with a name that is empty or repeated within its kind, a gate or postcondition without a check, or an entry that can't be carried out.
func (p *Plan) Validate() error {
	seen := names{}

	for _, g := range p.gates {
		err := seen.addCheck("gate", g)
		if err != nil {
			return err
		}
	}

	for _, e := range p.Entries() {
		err := seen.add(e.Kind(), e.Name())
		if err != nil {
			return err
		}

		err = e.validate()
		if err != nil {
			return err
		}
	}

	for _, post := range p.posts {
		err := seen.addCheck("postcondition", post)
		if err != nil {
			return err
		}
	}

	return nil
}

// names are the names a plan has given, by kind and name.
type names map[string]bool

// add refuses an empty name and one its kind already has.
func (n names) add(kind, name string) error {
	if name == "" {
		return fmt.Errorf("a %s has no name", kind)
	}

	key := kind + " " + name
	if n[key] {
		return fmt.Errorf("%s is in the plan twice", key)
	}

	n[key] = true

	return nil
}

// addCheck refuses what add refuses and a check that is nil.
func (n names) addCheck(kind string, c model.NamedCheck) error {
	err := n.add(kind, c.Name)
	if err != nil {
		return err
	}

	if c.Check == nil {
		return fmt.Errorf("%s %s has no check", kind, c.Name)
	}

	return nil
}

// Hooks are the plan's modules that implement H, in module order.
func Hooks[H any](p *Plan) []H {
	var hooks []H

	for _, m := range p.modules {
		h, ok := m.(H)
		if ok {
			hooks = append(hooks, h)
		}
	}

	return hooks
}

// Entry is a step or a wait. Exactly one is set.
type Entry struct {
	Step *Step
	Wait *Wait
}

// Kind is "step" or "wait".
func (e Entry) Kind() string {
	if e.Step != nil {
		return "step"
	}

	return "wait"
}

// Name is the step's or the wait's name.
func (e Entry) Name() string {
	if e.Step != nil {
		return e.Step.Name
	}

	return e.Wait.Name
}

// validate refuses a step without Do and a wait that can't end.
func (e Entry) validate() error {
	if e.Step != nil {
		return e.Step.validate()
	}

	return e.Wait.validate()
}

// Probe asks the cluster one thing directly, and is nil when it holds.
// An answer it gives after the run was interrupted or the deadline passed counts for nothing.
type Probe func(ctx context.Context, a *Action) error

// Step is one change: what it says, how to do it, and how to tell it's done.
type Step struct {
	Name     string // unique among the plan's steps: "join node-2"
	Say      string // what it does, as a runbook's line
	Do       func(ctx context.Context, a *Action) error
	Done     model.Check   // nil: the operation's record decides whether it ran
	Again    bool          // without a Done, runs again on a resume though the record has it as done
	Deadline time.Duration // for Done after Do, DefaultStepDeadline when 0
	Probe    Probe         // asked in place of Done, before the step and after Do at once and then every 2 seconds, with no observation
	Keeps    bool          // it only keeps a fact, so a run whose steps a command or a person carries out runs it first
}

// validate refuses a step without Do, a probe without Done, and a step with a Done that runs again or only keeps a fact.
func (s *Step) validate() error {
	switch {
	case s.Do == nil:
		return fmt.Errorf("step %s has no Do", s.Name)
	case s.Probe != nil && s.Done == nil:
		return fmt.Errorf("step %s has a probe and no Done", s.Name)
	case s.Again && s.Done != nil:
		return fmt.Errorf("step %s runs again and has a Done", s.Name)
	case s.Keeps && s.Done != nil:
		return fmt.Errorf("step %s keeps a fact and has a Done, which only a step that changes something has", s.Name)
	}

	return nil
}

// Final marks err as a failure that waiting for Done can't change, so its step fails at once.
func Final(err error) error {
	if err == nil {
		return nil
	}

	return final{err}
}

// IsFinal reports whether err, or an error it wraps, was marked by Final.
func IsFinal(err error) bool {
	_, ok := errors.AsType[final](err)

	return ok
}

// final is an error that waiting for Done can't change.
type final struct {
	err error
}

// Error is the text of the marked error.
func (f final) Error() string {
	return f.err.Error()
}

// Unwrap gives the marked error.
func (f final) Unwrap() error {
	return f.err
}

// Unsent marks err as of a request that changed nothing, since it never left or was refused. Its step fails at once, as with Final, and a resume takes the step for one that never began.
func Unsent(err error) error {
	if err == nil {
		return nil
	}

	return Final(unsent{err: err})
}

// Refused is Unsent for a request that was answered with an error, and keeps that answer, its status and what it says.
func Refused(err error, answer string) error {
	if err == nil {
		return nil
	}

	return Final(unsent{err: err, answer: answer})
}

// IsUnsent reports whether err, or an error it wraps, was marked by Unsent.
func IsUnsent(err error) bool {
	_, ok := errors.AsType[unsent](err)

	return ok
}

// Answer is the answer a Refused in err keeps, "" for any other error.
func Answer(err error) string {
	u, _ := errors.AsType[unsent](err)

	return u.answer
}

// unsent is an error of a request that changed nothing.
type unsent struct {
	err    error
	answer string // the error answer that refused it, "" when it never left
}

// Error is the text of the marked error.
func (u unsent) Error() string {
	return u.err.Error()
}

// Unwrap gives the marked error.
func (u unsent) Unwrap() error {
	return u.err
}

// Wait is a check that must hold within a deadline, before the entry after it.
type Wait struct {
	Name     string
	Check    model.Check
	Deadline time.Duration
	Remedy   *Remedy // run when the report hasn't changed for Stall, until it fixes something. nil: none.
	Stall    time.Duration
	Probe    Probe // in place of Check, asked every 2 seconds

	OnFailure func(report error) string // how to go on, said after the last report at the deadline, once the remedy changed nothing or when waiting won't help. nil or "" for nothing more
}

// Remedy is what a wait runs to fix what keeps its check from holding.
type Remedy struct {
	Name string
	Say  string                                                                         // what it does
	Do   func(ctx context.Context, a *Action, c *model.Cluster) (fixed bool, err error) // c is the model the check failed on last, nil when the last observation failed or a probe was asked

	Settle time.Duration // how long the report may stay the same once the remedy fixed something, the wait's Stall when 0
}

// validate refuses a wait with neither a check nor a probe or with both, one without a deadline, and a remedy that can't run.
func (w *Wait) validate() error {
	switch {
	case w.Check == nil && w.Probe == nil:
		return fmt.Errorf("wait %s has no check", w.Name)
	case w.Check != nil && w.Probe != nil:
		return fmt.Errorf("wait %s has a check and a probe", w.Name)
	case w.Deadline <= 0:
		return fmt.Errorf("wait %s has no deadline", w.Name)
	case w.Remedy == nil:
		return nil
	case w.Remedy.Name == "":
		return fmt.Errorf("the remedy of wait %s has no name", w.Name)
	case w.Remedy.Do == nil:
		return fmt.Errorf("the remedy of wait %s has no Do", w.Name)
	case w.Stall <= 0:
		return fmt.Errorf("wait %s has a remedy and no stall period", w.Name)
	case w.Remedy.Settle < 0:
		return fmt.Errorf("the remedy of wait %s has a negative settle time", w.Name)
	}

	return nil
}

// Action is what a step's Do works with.
type Action struct {
	Target *module.Target
	Say    func(text string)                  // a line of the run
	Keep   func(module string, doc any) error // replaces what the module keeps, a nil doc removes it

	Workspace func(ctx context.Context) (*seam.Workspace, error)                // stages the repository anew for the run's environment, for the step to Close
	Kept      func(ctx context.Context, module string) (json.RawMessage, error) // what the module keeps now, nil when nothing
	Log       func(lines ...string)                                             // lines for the run's log alone
}

// To is the target for a step's requests to node's own address, held to the certificate the newest model has it held to: the target's Earlier, or before any the plan's model c.
func (a *Action) To(c *model.Cluster, node string) *module.Target {
	return a.Target.To(cmp.Or(a.Target.Earlier, c), node)
}
