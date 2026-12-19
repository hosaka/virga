package runtime

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
)

// postDeadline is how long the postconditions may take to hold, which tests shorten.
var postDeadline = 5 * time.Minute

// ErrRefused means an operation was refused before it changed anything.
var ErrRefused = errors.New("refused, nothing changed")

// Request is one run of an operation.
type Request struct {
	Name    string // "cluster.bootstrap"
	Intent  op.Intent
	DryRun  bool
	Yes     bool
	Confirm func(prompt string) (bool, error) // nil when stdin isn't a terminal
	Resume  string                            // the id of the record to go on with, "" starts one
}

// operation is one Operate: the request, its plan and the newest model.
type operation struct {
	r      *Run
	q      Request
	p      *plan.Plan
	newest *model.Cluster // nil once a Do or a wait ran after the last observation
}

// Operate observes, plans, refuses on a failed gate and carries the plan out.
func (r *Run) Operate(ctx context.Context, q Request) error {
	c, err := r.Observe(ctx)
	if err != nil {
		return err
	}

	p := plan.New(r.modules)
	q.Intent.Plan(p, c)

	err = p.Validate()
	if err != nil {
		return fmt.Errorf("the plan of %s: %w", q.Name, err)
	}

	o := &operation{r: r, q: q, p: p, newest: c}

	err = o.gates(c)
	if err != nil {
		return err
	}

	for _, note := range p.Notes() {
		r.note(note)
	}

	if q.DryRun || !r.target.Virtual {
		o.list(c)
	}

	if q.DryRun {
		return nil
	}

	err = o.confirm()
	if err != nil {
		return err
	}

	for _, e := range p.Entries() {
		err = o.entry(ctx, e)
		if err != nil {
			return err
		}
	}

	return o.posts(ctx)
}

// refused is the refusal of an operation for reason.
func refused(reason string) error {
	return fmt.Errorf("%w: %s", ErrRefused, reason)
}

// gates evaluates every gate on c and prints each, and refuses with every reason when any fails.
func (o *operation) gates(c *model.Cluster) error {
	var reasons []string

	for _, g := range o.p.Gates() {
		err := g.Check(c)
		if err != nil {
			o.r.event(Event{Kind: "gate", Name: g.Name, Status: "refused", Message: err.Error()})
			reasons = append(reasons, fmt.Sprintf("gate %s: %v", g.Name, err))

			continue
		}

		o.r.event(Event{Kind: "gate", Name: g.Name, Status: "ok"})
	}

	if len(reasons) > 0 {
		return refused(strings.Join(reasons, ", "))
	}

	return nil
}

// note prints a plan's note, "note <text>".
func (r *Run) note(text string) {
	text = oneLine(text)
	r.print(Event{Kind: "note", Message: text}, "note "+text)
}

// list prints the plan's header, then one line per entry and postcondition, each step as c says it stands.
func (o *operation) list(c *model.Cluster) {
	o.r.event(Event{Kind: "plan", Name: o.q.Name + " on " + o.r.target.Name, Message: o.header(c)})

	for _, e := range o.p.Entries() {
		status := "to do"
		if e.Step != nil && e.Step.Done != nil && e.Step.Done(c) == nil {
			status = "done already"
		}

		o.r.event(Event{Kind: e.Kind(), Name: e.Name(), Status: status})
	}

	for _, post := range o.p.Posts() {
		o.r.event(Event{Kind: "post", Name: post.Name, Status: "to check"})
	}
}

// header names the cluster c is of: an environment by its nodes, a real cluster by its address, certificate and members.
func (o *operation) header(c *model.Cluster) string {
	switch {
	case o.r.target.Virtual:
		return fmt.Sprintf("%d nodes", len(c.Nodes))
	case c.Server == nil:
		return fmt.Sprintf("not formed yet, %d nodes", len(c.Nodes))
	default:
		return fmt.Sprintf("%s, certificate %s, %d members", c.Server.Address, c.Server.Fingerprint, len(c.Members))
	}
}

// confirm asks before a change to a real cluster, unless the request said yes already.
func (o *operation) confirm() error {
	name := o.r.target.Name

	switch {
	case o.r.target.Virtual || o.q.Yes:
		return nil
	case o.q.Confirm == nil:
		return refused(fmt.Sprintf("changing the real cluster %s needs a confirmation and stdin isn't a terminal. Pass --yes", name))
	}

	yes, err := o.q.Confirm("Type yes to run this on " + name + ": ")
	if err != nil {
		return fmt.Errorf("the confirmation: %w", err)
	}

	if !yes {
		return refused("not confirmed")
	}

	return nil
}

// entry carries out a step or a wait.
func (o *operation) entry(ctx context.Context, e plan.Entry) error {
	if e.Step != nil {
		return o.step(ctx, e.Step)
	}

	o.newest = nil

	return o.r.Wait(ctx, *e.Wait)
}

// step runs s's Do unless its Done holds on the newest model, then decides from Do's error and Done whether it took effect.
func (o *operation) step(ctx context.Context, s *plan.Step) error {
	if s.Done != nil {
		c, err := o.latest(ctx)
		if err != nil {
			return o.ended(s, err)
		}

		if s.Done(c) == nil {
			o.r.event(Event{Kind: "step", Name: s.Name, Status: "done already"})

			return nil
		}
	}

	err := s.Do(ctx, o.r.action(ctx, "step", s.Name))
	o.newest = nil

	if s.Done == nil || plan.IsFinal(err) {
		return o.ended(s, err)
	}

	deadline := cmp.Or(s.Deadline, plan.DefaultStepDeadline)

	// The answer may be lost, and Done tells whether the change took effect.
	if err != nil {
		o.r.logLines(fmt.Sprintf("step %s: %v, Done decides within %s", s.Name, err, deadline))
	}

	report := o.took(ctx, s.Done, deadline)

	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case report == nil:
		return o.ended(s, nil)
	case err != nil:
		return o.ended(s, err)
	default:
		return o.ended(s, fmt.Errorf("didn't take effect within %s: %w", deadline, report))
	}
}

// latest is the newest model, observed again once a Do or a wait ran after the last.
func (o *operation) latest(ctx context.Context) (*model.Cluster, error) {
	if o.newest != nil {
		return o.newest, nil
	}

	c, err := o.r.Observe(ctx)
	if err != nil {
		return nil, err
	}

	o.newest = c

	return c, nil
}

// took asks done of a fresh observation at once and then every interval until it holds or the deadline passes, and is its last report.
func (o *operation) took(ctx context.Context, done model.Check, deadline time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()

	var report error

	for c, err := range o.r.poll(ctx, done, deadline) {
		report = err
		if err == nil {
			o.newest = c

			break
		}
	}

	return report
}

// ended prints how s ended and is its error.
func (o *operation) ended(s *plan.Step, err error) error {
	if err != nil {
		o.r.event(Event{Kind: "step", Name: s.Name, Status: "failed", Message: err.Error()})

		return fmt.Errorf("step %s: %w", s.Name, err)
	}

	o.r.event(Event{Kind: "step", Name: s.Name, Status: "done"})

	return nil
}

// posts waits for every postcondition within one deadline, then prints each.
func (o *operation) posts(ctx context.Context) error {
	posts := o.p.Posts()
	if len(posts) == 0 {
		return nil
	}

	err := o.r.Wait(ctx, plan.Wait{Name: "postconditions", Check: all(posts), Deadline: postDeadline})
	if err != nil {
		return err
	}

	for _, post := range posts {
		o.r.event(Event{Kind: "post", Name: post.Name, Status: "ok"})
	}

	return nil
}

// all is the check that every one of checks holds, reporting each that doesn't as <name>: <reason>.
func all(checks []model.NamedCheck) model.Check {
	return func(c *model.Cluster) error {
		var reasons []error

		for _, check := range checks {
			err := check.Check(c)
			if err != nil {
				reasons = append(reasons, fmt.Errorf("%s: %w", check.Name, err))
			}
		}

		return errors.Join(reasons...)
	}
}
