package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/install"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
)

// stopGrace is a machine's shutdown before it is stopped by force.
var stopGrace = 2 * time.Minute

// FormedDeadline is how long [Run.StartEnv] waits, in all, for the nodes to say
// whether they are a cluster and for the gates of the power-on to hold. If a
// command carries out the power-on, the members also have the rest of this time
// to reach each other, and 2 minutes at least. It is a variable so that a test
// can set a shorter time.
var FormedDeadline = 15 * time.Minute

// formedWait is the wait of Formed, which asks the nodes' own Incus.
const formedWait = "the nodes say whether they are a cluster"

// envKind is the kind of the lines that stop and start an environment.
const envKind = "env"

// ErrPowerOffRefused is the error that [Run.StopEnv] and [Run.SnapshotLayer]
// wrap when Virga refused the power-off of the cluster, so no machine stopped.
// Such an error wraps [ErrRefused] too.
var ErrPowerOffRefused = errors.New("the poweroff refused")

// powerOffRefusal is the refusal of a stop's poweroff, with that refusal's text.
type powerOffRefusal struct {
	refusal error
}

func (p powerOffRefusal) Error() string {
	return p.refusal.Error()
}

func (p powerOffRefusal) Unwrap() []error {
	return []error{ErrPowerOffRefused, p.refusal}
}

// lostMembers is the refusal of a power-on while lost nodes are members of the cluster, with its own text alone.
type lostMembers struct {
	text string
}

func (l lostMembers) Error() string {
	return l.text
}

func (lostMembers) Unwrap() error {
	return ErrRefused
}

// StopEnv stops the machines of the environment e, as virga env stop does. The
// target of the run must be the target of e.
//
// If a cluster is formed on the nodes, StopEnv first powers it off. It carries
// out the power-off operation of the module that implements [op.Power], as
// [Run.Operate] does. Then it stops each machine that still runs. A machine has
// 2 minutes to shut down before StopEnv stops it by force.
//
// If no module implements op.Power, StopEnv runs no operation and stops the
// machines. It does the same when the model has no formed cluster. In that case
// it prints why it powers nothing off, unless every node answers that it is in
// no cluster.
//
// With force, StopEnv observes nothing, runs no operation and stops every
// machine at once, as a power cut does.
//
// If no machine runs, StopEnv prints that the environment is stopped already
// and returns nil. If Virga refuses the power-off, the error wraps
// [ErrPowerOffRefused] and [ErrRefused], and nothing changed.
func (r *Run) StopEnv(ctx context.Context, e *env.Env, force bool) error {
	running, err := e.Running()
	if err != nil {
		return err
	}

	if len(running) == 0 {
		r.event(Event{Kind: envKind, Name: e.Name, Status: "already stopped"})

		return nil
	}

	if !force {
		err = r.powerOff(ctx, e, running)
		if err != nil {
			return err
		}

		// A member that was powered off is stopped already, or on its way.
		running, err = e.Running()
		if err != nil {
			return err
		}
	}

	grace := stopGrace
	if force {
		grace = 0
	}

	err = eachNode(running, func(node string) error { return e.Machine(node).Stop(ctx, grace) })
	if err != nil {
		return err
	}

	r.event(Event{Kind: envKind, Name: e.Name, Status: "stopped"})

	return nil
}

// powerOff runs the power-off of the module that implements op.Power from the model it observes, when the cluster is formed. When it isn't, it prints what whyNoPowerOff says of nodes, those of e that run. Its refusal is ErrPowerOffRefused.
func (r *Run) powerOff(ctx context.Context, e *env.Env, nodes []string) error {
	c, err := r.Observe(ctx)
	if err != nil {
		return err
	}

	p, ok := op.PowerOf(r.modules)
	if !ok {
		return nil
	}

	if c.Server == nil {
		why := r.whyNoPowerOff(ctx, nodes)

		// An interrupted ask says nothing about the nodes.
		if ctx.Err() != nil {
			return ctx.Err()
		}

		if why != "" {
			r.event(Event{Kind: envKind, Name: e.Name, Status: "no poweroff", Message: why})
		}

		return nil
	}

	q, err := r.request(p.PowerOff())
	if err != nil {
		return err
	}

	q.Observed = c

	err = r.Operate(ctx, q)
	if errors.Is(err, ErrRefused) {
		return powerOffRefusal{err}
	}

	return err
}

// whyNoPowerOff is why no poweroff runs on nodes whose observation has no server, "" when every one answers that it isn't clustered. It asks each of them once, all at the same time.
func (r *Run) whyNoPowerOff(ctx context.Context, nodes []string) string {
	const ending = ", so Virga stops no app itself and keeps no list of them for the next power-on"

	a := r.ask(ctx, nodes)

	switch {
	case a.clustered:
		return "the nodes are in a cluster that didn't list its members" + ending
	case a.failed:
		return fmt.Sprintf("Virga can't tell whether the nodes are a cluster: %v%s", a.report, ending)
	default:
		return ""
	}
}

// StartEnv starts the machines of the environment e and powers its cluster on,
// as virga env start does. The target of the run must be the target of e.
// StartEnv works in this order:
//
//  1. It starts each machine that doesn't run.
//  2. It waits until the nodes say whether they are a cluster, as [Run.Formed]
//     does.
//  3. If they are a cluster, it waits until the gates of the power-on operation
//     hold, and then it carries that operation out. This is the power-on of the
//     module that implements [op.Power]. Without such a module, StartEnv skips
//     this.
//  4. It waits until the IncusOS of every node reports that the system is
//     ready.
//
// The waits of 2 and 3 share the time of [FormedDeadline]. If a command carries
// out the power-on, StartEnv also waits until every member reaches the others.
//
// A lost node is a node that a fault destroyed. A fault is something that Virga
// does to an environment in a test and that an operator never does on purpose.
// StartEnv doesn't start the machine of a lost node and doesn't wait for it,
// and it prints a line that names the lost nodes. A power-on needs every member
// online. So if a lost node is still a member, StartEnv refuses the power-on as
// soon as the cluster lists its members. No operation starts, and the error
// names the virga cluster remove that takes the node out of the cluster.
//
// If a wait ran out of time, the error wraps [ErrTimeout] and says how to go
// on. If Virga refuses the power-on, the error wraps [ErrRefused] only when
// every machine ran already. When StartEnv started a machine before, something
// changed, and the error doesn't wrap it.
func (r *Run) StartEnv(ctx context.Context, e *env.Env) error {
	end := time.Now().Add(FormedDeadline)

	running, err := e.Running()
	if err != nil {
		return err
	}

	lost, err := e.Lost()
	if err != nil {
		return err
	}

	if len(lost) > 0 {
		r.event(Event{Kind: envKind, Name: e.Name, Status: "left down", Message: "lost: " + strings.Join(lost, ", ") + ". virga env reinstall <node> " + e.Name + " rebuilds one"})
	}

	nodes := slices.DeleteFunc(nodesOf(e), func(node string) bool { return slices.Contains(lost, node) })
	stopped := slices.DeleteFunc(slices.Clone(nodes), func(node string) bool { return slices.Contains(running, node) })

	err = eachNode(stopped, func(node string) error { return e.Machine(node).Start(ctx) })
	if err != nil {
		return err
	}

	clustered, err := r.Formed(ctx, nodes, left(end))
	if err != nil {
		return stuck(e, err)
	}

	if clustered {
		err = r.powerOn(ctx, e, lost, end)
		if err != nil && len(stopped) > 0 {
			return afterChange(err)
		}

		if err != nil {
			return err
		}
	}

	err = eachNode(nodes, func(node string) error {
		err := install.Ready(ctx, e, node, r.Transport)
		if err != nil {
			return fmt.Errorf("%s: %w", node, err)
		}

		return nil
	})
	if err != nil {
		return err
	}

	r.event(Event{Kind: envKind, Name: e.Name, Status: "started"})

	return nil
}

// left is the time until end, to the millisecond.
func left(end time.Time) time.Duration {
	return time.Until(end).Round(time.Millisecond)
}

// stuck is err of a wait of virga env start on e outside its power-on, naming the ways out when it timed out, the one that stops nothing first.
func stuck(e *env.Env, err error) error {
	if errors.Is(err, ErrTimeout) {
		return fmt.Errorf("env %s: %w. virga env start %s run again waits on and stops nothing. %s", e.Name, err, e.Name, byForce(e))
	}

	return err
}

// stuckPowerOn is err of the power-on of e, naming the stop by force after the ways out Operate names when a wait timed out or stalled. virga env start is none of them, since the unfinished power-on refuses it.
func stuckPowerOn(e *env.Env, err error) error {
	if errors.Is(err, ErrTimeout) || errors.Is(err, ErrStalled) {
		return fmt.Errorf("env %s: %w. %s", e.Name, err, byForce(e))
	}

	return err
}

// byForce says what stops the machines of e whatever its cluster does.
func byForce(e *env.Env) string {
	return fmt.Sprintf("virga env stop --force %s stops its machines, as a power cut does", e.Name)
}

// powerOn runs the power-on of the module that implements op.Power once its gates hold, waiting for them until end, and refuses it when one of lost is a member. A carrier runs none of the plan's waits, so after one it waits until every member reaches the others, for as long as the members may still start.
func (r *Run) powerOn(ctx context.Context, e *env.Env, lost []string, end time.Time) error {
	p, ok := op.PowerOf(r.modules)
	if !ok {
		return nil
	}

	q, err := r.request(p.PowerOn())
	if err != nil {
		return err
	}

	err = r.operateOnceGatesHold(ctx, e, lost, q, left(end))
	if err != nil || carrierOf(q) == nil {
		return err
	}

	w := plan.PeersWait()
	w.Deadline = max(left(end), w.Deadline)

	return stuck(e, r.Wait(ctx, w))
}

// operateOnceGatesHold waits within deadline until the gates of q's plan hold, then runs q on e planned from the model they held on. It refuses at the first model that lists one of lost as a member.
func (r *Run) operateOnceGatesHold(ctx context.Context, e *env.Env, lost []string, q Request, deadline time.Duration) error {
	noneLost, gates := noLostMember(e, lost), gatesHold(r.modules, q.Intent)

	check := func(c *model.Cluster) error {
		err := noneLost(c)
		if err != nil {
			return err
		}

		return gates(c)
	}

	c, err := r.held(ctx, plan.Wait{Name: "the gates of " + q.Name + " hold", Check: check, Deadline: deadline})

	refusal, refused := errors.AsType[lostMembers](err)
	if refused {
		return refusal
	}

	if err != nil {
		return stuck(e, err)
	}

	q.Observed = c

	return stuckPowerOn(e, r.Operate(ctx, q))
}

// noLostMember fails for good when c lists one of lost as a member, and names the removal.
func noLostMember(e *env.Env, lost []string) model.Check {
	return func(c *model.Cluster) error {
		var names, ways []string

		for _, node := range lost {
			_, member := c.Members[node]
			if member {
				names = append(names, node)
				ways = append(ways, fmt.Sprintf("virga cluster remove %s --env %s", node, e.Name))
			}
		}

		if len(names) == 0 {
			return nil
		}

		are := "is lost and is still a member"
		if len(names) > 1 {
			are = "are lost and are still members"
		}

		ways = append(ways, fmt.Sprintf("virga env start %s again", e.Name))

		return model.WontRecover(lostMembers{fmt.Sprintf("%s %s of the cluster, and the power-on needs every member online. Run %s",
			strings.Join(names, " and "), are, strings.Join(ways, ", then "))})
	}
}

// gatesHold holds when every gate of intent's plan on the model holds, and is their failures.
func gatesHold(modules []module.Module, intent op.Intent) model.Check {
	return func(c *model.Cluster) error {
		p := plan.New(modules)
		intent.Plan(p, c)

		reports := ask(p.Gates(), c)

		var failures []error
		for _, g := range p.Gates() {
			failures = append(failures, reports.failure(g.Name))
		}

		return errors.Join(failures...)
	}
}

// operate runs intent with Operate under the name of the module that owns it.
func (r *Run) operate(ctx context.Context, intent op.Intent) error {
	q, err := r.request(intent)
	if err != nil {
		return err
	}

	return r.Operate(ctx, q)
}

// request is the request that runs intent under the name of the module that owns it, by the command bound to its operation when there is one.
func (r *Run) request(intent op.Intent) (Request, error) {
	_, name, ok := op.OwnerOf(r.modules, intent.Definition())
	if !ok {
		return Request{}, fmt.Errorf("no module owns the operation %s", intent.Definition().Name())
	}

	q := Request{Name: name, Intent: intent}

	command, ok := r.bound[intent.Definition()]
	if ok {
		q.By = command
	}

	return q, nil
}

// nodesOf are the names of e's nodes.
func nodesOf(e *env.Env) []string {
	nodes := make([]string, 0, len(e.Topology.Nodes))
	for _, n := range e.Topology.Nodes {
		nodes = append(nodes, n.Name)
	}

	return nodes
}

// eachNode runs do for every node at once, and is every error do gave, each of which names its node.
func eachNode(nodes []string, do func(node string) error) error {
	errs := make([]error, len(nodes))

	var wg sync.WaitGroup

	for i, node := range nodes {
		wg.Go(func() {
			errs[i] = do(node)
		})
	}

	wg.Wait()

	return errors.Join(errs...)
}

// Formed waits until the nodes say whether they are a cluster. nodes are names
// in the Addresses of the run's target. Formed asks the Incus of every one of
// them at the same time, at once and then every 10 seconds, and it prints a
// line each time the answers change.
//
// Formed returns true as soon as one node answers that it is clustered. It
// returns false when every node answered that it is not clustered.
//
// If neither happened within deadline, Formed prints the diagnosis of the nodes
// and returns an error that wraps [ErrTimeout] and has the last answers. If ctx
// ends, it returns the error of ctx. With an error the result is false, and
// that says nothing about the nodes.
func (r *Run) Formed(ctx context.Context, nodes []string, deadline time.Duration) (bool, error) {
	var a answers

	err := r.rounds(ctx, formedWait, deadline, func(ctx context.Context) (bool, error) {
		a = r.ask(ctx, nodes)

		return a.clustered || !a.failed, a.report
	})

	return err == nil && a.clustered, err
}

// rounds asks in rounds until one is done, printing a round's report whenever it changes. On a timeout it prints the diagnosis and is the last whole round's report, or a cut one's when no round was whole.
func (r *Run) rounds(ctx context.Context, name string, deadline time.Duration, round func(ctx context.Context) (done bool, report error)) error {
	waitCtx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	var (
		last    error // the last whole round's report
		printed string
	)

	for {
		done, report := round(waitCtx)
		whole := waitCtx.Err() == nil

		switch {
		case done:
			r.event(Event{Kind: "wait", Name: name, Status: "done"})

			return nil
		case whole && report.Error() != printed:
			printed = report.Error()
			r.event(Event{Kind: "wait", Name: name, Status: "waiting", Message: printed})
		}

		// A round the deadline cut short reports only when no round was whole.
		if whole || last == nil {
			last = report
		}

		select {
		case <-waitCtx.Done():
		case <-ticker.C:
		}

		// A tick and the deadline can be ready together, and the deadline wins.
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case waitCtx.Err() != nil:
			r.diagnosed(ctx, name, "not within "+deadline.String(), nil)

			return fmt.Errorf("wait %s: %w, the last report: %w", name, ErrTimeout, last)
		}
	}
}

// answers are what the nodes answered to one ask.
type answers struct {
	clustered bool  // a node answered clustered
	failed    bool  // the ask of a node failed
	report    error // every failure and every node that isn't clustered, each named by its node
}

// ask asks every one of nodes at once whether it is clustered, and ends at the first that answers it is, cancelling the others.
func (r *Run) ask(ctx context.Context, nodes []string) answers {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var clustered, failed atomic.Bool

	report := eachNode(nodes, func(node string) error {
		srv, err := r.target.Incus(ctx, "https://"+r.target.Addresses[node])

		switch {
		case err != nil:
			failed.Store(true)

			return fmt.Errorf("%s: %w", node, err)
		case srv.IsClustered():
			clustered.Store(true)
			cancel()

			return nil
		default:
			return fmt.Errorf("%s isn't clustered", node)
		}
	})

	return answers{clustered: clustered.Load(), failed: failed.Load(), report: report}
}
