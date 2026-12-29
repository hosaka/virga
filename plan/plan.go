// Package plan has the plan of an operation, which is what the operation will
// do to a cluster, written down before anything changes.
//
// An operation is a command that changes a cluster, such as virga cluster join.
// It observes the cluster, decides a plan from the model, and only then acts.
// The plan function of an operation gets the model and an empty [Plan], and
// adds entries of four kinds:
//
//   - A gate is a condition on the model that must hold before the first step.
//     [Plan.Gate] adds one. If a gate fails, Virga refuses the operation and
//     changes nothing.
//   - A step is one change. [Plan.Step] adds a [Step], which says what it does,
//     how to do it, and how to tell that it is done.
//   - A wait is a check that must hold within a deadline, before the entry
//     after it runs. [Plan.Wait] adds a [Wait].
//   - A postcondition is a check that says that the operation worked.
//     [Plan.Post] adds one. Virga waits for all postconditions after the last
//     entry, for up to five minutes.
//
// Virga prints the plan, and asks the person to confirm it before it changes a
// real cluster. Then it runs the steps and the waits in the order in which the
// plan function added them. [Plan.Section], [Plan.Note], [Plan.Summary] and
// [Plan.Caution] add what a person reads with the plan.
//
// # A plan function decides and doesn't act
//
// A plan function reads the model and adds entries. It doesn't reach the
// cluster. Only the Do of a step changes something, and it gets an [Action] to
// work with.
//
// Virga saves a record of the operation before the first entry runs, with the
// model that the plan was made from. If the operation stops, virga operation
// resume calls the plan function again with that saved model, so the plan has
// the same entries as before. The gates, the Done of a step and the waits judge
// new observations. A step is known by its name across those runs, so the same
// model and the same arguments must give steps with the same names.
//
// # Steps that can run again
//
// Give a step a Done where the model can show that the change is there. Virga
// then passes over the step when Done holds already, and after Do it waits
// until Done holds. A step without a Done runs once, and the record remembers
// that it ran. [Final], [Unsent] and [Refused] mark the error of a Do, so that
// Virga knows what the failed request left behind.
//
// # Other modules in a plan
//
// The module that owns an operation exports a hook interface for it, such as
// Joiner of [hosaka.cc/virga/cluster]. Another module takes part in the
// operation when it implements that interface. The plan function calls every
// loaded module that does, which [Hooks] returns.
//
// Start with [Plan] and [Step].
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

// DefaultStepDeadline is how long the Done of a [Step] can take to hold after
// Do, when the step has no Deadline of its own.
const DefaultStepDeadline = time.Minute

// Plan is the plan of one operation: its gates, its steps and waits in order,
// its postconditions, and the notes and the summary that a person reads with
// them.
//
// Virga makes the plan and gives it to the plan function of the operation,
// which adds to it. A test makes one with [New] to call a plan function on a
// saved model. A plan is not safe for use from several goroutines.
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

// New returns an empty plan. modules are the loaded modules in the order in
// which Virga observes them, and [Hooks] searches them.
func New(modules []module.Module) *Plan {
	return &Plan{modules: modules, within: map[string]time.Duration{}}
}

// Resumed reports whether the plan is for an operation that an earlier run left
// unfinished, and that virga operation resume now goes on with. A plan function
// asks it where a resume must not decide as a first run does.
func (p *Plan) Resumed() bool {
	return p.resumed
}

// SetResumed sets what [Plan.Resumed] reports. Virga calls it before the plan
// function runs, and a test calls it to plan as a resume does.
func (p *Plan) SetResumed(resumed bool) {
	p.resumed = resumed
}

// Carried reports whether an external command or a person carries the operation
// out, in place of the plan's own steps. Of the plan's entries, only the steps
// with Keeps run then, and the postconditions still say whether the operation
// worked.
func (p *Plan) Carried() bool {
	return p.carried
}

// SetCarried sets what [Plan.Carried] reports. Virga calls it before the plan
// function runs.
func (p *Plan) SetCarried(carried bool) {
	p.carried = carried
}

// Began reports whether an earlier run of the operation started the step with
// the name step. It is false for every step in a first run. A step whose Do
// returned an [Unsent] error each time never began, because its request changed
// nothing.
func (p *Plan) Began(step string) bool {
	return p.began[step]
}

// SetBegan sets the steps that [Plan.Began] reports, by their names. Virga
// calls it with the steps that the record of a resumed operation has as
// started, before the plan function runs.
func (p *Plan) SetBegan(steps []string) {
	p.began = map[string]bool{}
	for _, step := range steps {
		p.began[step] = true
	}
}

// Finished reports whether an earlier run of the operation carried out the step
// with the name step to its end. A step that failed didn't finish, also when a
// later run passes over it because its Done holds.
func (p *Plan) Finished(step string) bool {
	return p.finished[step]
}

// SetFinished sets the steps that [Plan.Finished] reports, by their names.
// Virga calls it with the steps that the record of a resumed operation has as
// done, before the plan function runs.
func (p *Plan) SetFinished(steps map[string]bool) {
	p.finished = steps
}

// Answered returns the error answer that the last request of the step got in an
// earlier run of the operation, as [Refused] kept it. It returns "" when the
// step got no such answer.
func (p *Plan) Answered(step string) string {
	return p.answered[step]
}

// SetAnswered sets what [Plan.Answered] returns, by the name of the step. Virga
// calls it with the answers that the record of a resumed operation has, before
// the plan function runs.
func (p *Plan) SetAnswered(answers map[string]string) {
	p.answered = answers
}

// Gate adds a gate, which is a condition on the model that must hold before the
// first step. name says what must hold, as a phrase such as "the cluster is
// healthy", and it must differ from the names of the other gates.
//
// Virga judges every gate of the plan before anything changes, and reports all
// that fail together. If one fails, Virga refuses the operation. On a resume,
// every gate runs again on the new model.
func (p *Plan) Gate(name string, check model.Check) {
	p.gates = append(p.gates, model.NamedCheck{Name: name, Check: check})
}

// GateWithin adds a gate that gets time to hold. Use it for a condition that
// can come true without a change, such as a service that connects again.
//
// While such a gate fails, Virga observes again every two seconds, and it
// refuses only when the gate still fails after within. Virga waits only when
// every failing gate has such a time. It refuses at once when the gate's error
// is marked with WontRecover of [model].
func (p *Plan) GateWithin(name string, within time.Duration, check model.Check) {
	p.Gate(name, check)
	p.within[name] = within
}

// Step adds a step after the entries that the plan has so far.
func (p *Plan) Step(s Step) {
	p.add(Entry{Step: &s})
}

// Wait adds a wait after the entries that the plan has so far. The entry after
// it runs only when the wait is satisfied.
func (p *Plan) Wait(w Wait) {
	p.add(Entry{Wait: &w})
}

// Post adds a postcondition, which is a check that says that the operation
// worked. name says what holds then, as a phrase such as "every member is
// online".
//
// After the last entry, Virga observes until every postcondition holds, for up
// to five minutes. If one still fails then, the operation fails.
func (p *Plan) Post(name string, check model.Check) {
	p.posts = append(p.posts, model.NamedCheck{Name: name, Check: check})
}

// Gates returns the gates of the plan, in the order in which they were added.
func (p *Plan) Gates() []model.NamedCheck {
	return p.gates
}

// Within returns how long the gate with the name gate can take to hold, as
// [Plan.GateWithin] set it. It returns 0 for a gate that refuses at once.
func (p *Plan) Within(gate string) time.Duration {
	return p.within[gate]
}

// Posts returns the postconditions of the plan, in the order in which they were
// added.
func (p *Plan) Posts() []model.NamedCheck {
	return p.posts
}

// Validate reports what makes the plan unusable, or nil. Virga calls it after
// the plan function, and a test of a plan function calls it too.
//
// It returns an error for a name that is empty or that two entries of the same
// kind have, for a gate or a postcondition without a check, for a step that its
// fields don't allow, and for a wait that can't end. [Step] and [Wait] say
// which fields go together.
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

// Hooks returns the loaded modules that implement the interface H, in the order
// in which Virga observes the modules. A plan function calls it with the hook
// interface of its operation, and lets each module add its entries:
//
//	for _, h := range plan.Hooks[Joiner](p) {
//		h.BeforeJoin(p, c, a)
//	}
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

// Entry is one step or one wait of a plan. Exactly one of its fields is set.
type Entry struct {
	// Step is the step, or nil when the entry is a wait.
	Step *Step

	// Wait is the wait, or nil when the entry is a step.
	Wait *Wait
}

// Kind returns "step" or "wait".
func (e Entry) Kind() string {
	if e.Step != nil {
		return "step"
	}

	return "wait"
}

// Name returns the name of the step or of the wait.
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

// Probe asks the cluster one question directly, without an observation, and
// returns nil when the answer is yes. A [Step] and a [Wait] can have one where
// a whole observation is too slow or can't see the answer, such as whether one
// member reaches the others.
//
// Virga asks a probe again every two seconds until it returns nil or the
// deadline passes. It ignores an answer that comes after the run was
// interrupted or after the deadline, so a probe must return soon after ctx
// ends.
type Probe func(ctx context.Context, a *Action) error

// Step is one change that an operation makes: what it says, how to do it, and
// how to tell that it is done.
//
// A step is done in one of two ways:
//
//   - With a Done, the model decides. Before the step, Virga passes over it
//     when Done holds. After Do, Virga observes until Done holds, also when Do
//     returned an error, because the answer to a request can get lost while the
//     change went through.
//   - Without a Done, the record of the operation decides. The step runs once,
//     and a resume passes over it when an earlier run finished it.
type Step struct {
	// Name is the name of the step, such as "join node-2". It must differ
	// from the names of the plan's other steps, and it must be the same
	// when the operation is planned again, because the record knows the
	// step by it.
	Name string

	// Say says what the step does, as one line that a runbook has for it.
	// Virga prints it in the plan.
	Say string

	// Do makes the change. It reaches the cluster through a.Target. It can
	// run again after a failure or an interrupt, so it must work on a
	// cluster where an earlier Do came part of the way.
	//
	// If Do returns an error and the step has a Done, Virga still waits for
	// Done before the step fails. Mark the error with Final, Unsent or
	// Refused when waiting can't help.
	Do func(ctx context.Context, a *Action) error

	// Done reports whether the change is there, as a check on the model. If
	// it is nil, the record of the operation decides whether the step ran.
	Done model.Check

	// Again makes a step without a Done run again on a resume, though the
	// record has it as done. A step can't have both Again and a Done.
	Again bool

	// Deadline is how long Done can take to hold after Do. If it is 0, the
	// step has DefaultStepDeadline.
	Deadline time.Duration

	// Probe decides in place of Done whether the change is there. Virga
	// asks it before the step, and after Do at once and then every two
	// seconds, without an observation. A step with a Probe needs a Done
	// too, which Virga uses where it has only a model, as when it prints
	// the plan.
	Probe Probe

	// Keeps marks a step that changes nothing on the cluster and only keeps
	// a fact, with Keep of its Action. When a command or a person carries
	// the operation out, such steps are the only ones that run, and they
	// run first. A step can't have both Keeps and a Done.
	Keeps bool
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

// Final marks err as a failure that waiting can't change, and returns the
// marked error. A nil err stays nil.
//
// A step whose Do returns such an error fails at once, and Virga doesn't wait
// for its Done. A wait whose remedy returns such an error fails at once too.
// The text of the error stays the same.
func Final(err error) error {
	if err == nil {
		return nil
	}

	return final{err}
}

// IsFinal reports whether err, or an error that it wraps, has the mark of
// [Final]. An error from [Unsent] or [Refused] has it too.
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

// Unsent marks err as the error of a request that changed nothing on the
// cluster, because the request never left this machine. It returns the marked
// error, and a nil err stays nil.
//
// The step fails at once, as with [Final]. A resume then treats the step as one
// that never began, so [Plan.Began] reports false for it.
func Unsent(err error) error {
	if err == nil {
		return nil
	}

	return Final(unsent{err: err})
}

// Refused marks err as the error of a request that the server answered with an
// error, and so changed nothing. It works as [Unsent] does, and it also keeps
// answer, which is the status of the answer and what it says. A resume reads
// that answer with [Plan.Answered].
func Refused(err error, answer string) error {
	if err == nil {
		return nil
	}

	return Final(unsent{err: err, answer: answer})
}

// IsUnsent reports whether err, or an error that it wraps, has the mark of
// [Unsent] or of [Refused].
func IsUnsent(err error) bool {
	_, ok := errors.AsType[unsent](err)

	return ok
}

// Answer returns the answer that [Refused] kept in err or in an error that err
// wraps. It returns "" for any other error.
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

// Wait is a check that must hold within a deadline, before the entry after it
// runs.
//
// Virga observes at once and then every ten seconds, and asks Check each time.
// The wait ends when Check returns nil. It fails at once when Check returns an
// error with the mark WontRecover of [model]. It also fails when the Deadline
// passes, and Virga then prints what each node says about itself. The operation
// stops at a wait that fails.
//
// A wait has either a Check or a Probe, and it needs a Deadline.
type Wait struct {
	// Name says what the wait waits for, such as "every member reaches the
	// others". It must differ from the names of the plan's other waits.
	Name string

	// Check is the check that must hold. Its error is the report that Virga
	// prints while it waits, each time the text changes.
	Check model.Check

	// Deadline is how long the wait can take. It must be more than 0.
	Deadline time.Duration

	// Remedy is what the wait runs when its report didn't change for Stall.
	// If it is nil, the wait only waits.
	Remedy *Remedy

	// Stall is how long the report must stay the same before the Remedy
	// runs. A wait with a Remedy needs one.
	Stall time.Duration

	// Probe is asked in place of Check, every two seconds and without an
	// observation.
	Probe Probe

	// OnFailure returns what the person can do next, for the last report of
	// a wait that failed. Virga adds the text to the error. If it is nil or
	// returns "", Virga adds nothing.
	OnFailure func(report error) string
}

// Remedy is what a [Wait] runs to fix what keeps its check from holding.
//
// The remedy runs when the report of the wait stayed the same for the wait's
// Stall, and again after each further Stall until it reports that it fixed
// something. From then on the report must change within Settle, or the wait
// fails.
type Remedy struct {
	// Name is the name of the remedy, which Virga prints when it runs.
	Name string

	// Say says what the remedy does, in one line.
	Say string

	// Do tries the fix and reports whether it changed something. c is the
	// model that the check failed on last. It is nil when the last
	// observation failed, and when the wait has a Probe.
	//
	// An error with the mark of Final fails the wait. Any other error goes
	// to the log of the run, and the wait goes on.
	Do func(ctx context.Context, a *Action, c *model.Cluster) (fixed bool, err error)

	// Settle is how long the report can stay the same after the remedy
	// fixed something. If it is 0, the wait's Stall counts.
	Settle time.Duration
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

// Action is what the Do of a [Step], a [Probe] and the Do of a [Remedy] work
// with. Virga makes one for each call.
type Action struct {
	// Target is the cluster to work on. Connect through its methods, such
	// as Cluster and Incus.
	Target *module.Target

	// Say prints text as a line of the run, under the step or the wait.
	Say func(text string)

	// Keep saves doc as the document that module keeps about the cluster,
	// in place of the one that it kept before. doc must encode to JSON, and
	// a nil doc removes the document. The module gets the document back in
	// each later Observe. An error of Keep has the mark of Final.
	Keep func(module string, doc any) error

	// Workspace builds a new staged copy of the repository for the run's
	// environment and returns it. The staged copy is the copy of the
	// repository that Virga runs tofu on. The caller must Close it.
	Workspace func(ctx context.Context) (*seam.Workspace, error)

	// Kept returns the document that module keeps about the cluster now, or
	// nil when it keeps none. Use it where a step needs a document that an
	// earlier step of the same run kept.
	Kept func(ctx context.Context, module string) (json.RawMessage, error)

	// Log writes lines to the log of the run and prints nothing.
	Log func(lines ...string)
}

// To returns the target for requests to the address of one node, as To of
// [module.Target] does. A step calls it in place of that method. It reads the
// node's own certificate from the newest whole model that the run has, and
// falls back to c, the model that the plan was made from, only before there is
// one.
func (a *Action) To(c *model.Cluster, node string) *module.Target {
	return a.Target.To(cmp.Or(a.Target.Earlier, c), node)
}
