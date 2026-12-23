package runtime

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"hosaka.cc/virga/env"
	"hosaka.cc/virga/install"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
)

// stopGrace is a machine's shutdown before it is stopped by force.
var stopGrace = 2 * time.Minute

// FormedDeadline bounds how long virga env start waits for the nodes to say whether they are a cluster and for poweron's gates. Tests shorten it.
var FormedDeadline = 15 * time.Minute

// reachDeadline bounds how long virga env start waits for the members to reach each other, which takes Incus a heartbeat, 10 seconds.
const reachDeadline = 2 * time.Minute

// The waits of virga env start that ask the nodes' own Incus.
const (
	formedWait = "the nodes say whether they are a cluster"
	reachWait  = "every member reaches the others"
)

// envKind is the kind of the lines that stop and start an environment.
const envKind = "env"

// ErrPowerOffRefused means the poweroff of a stop refused, so nothing changed. It comes with ErrRefused.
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

// StopEnv powers the environment's cluster off when one is formed, then stops every machine that still runs through the host. A poweroff that refuses is ErrPowerOffRefused. With force it stops every machine at once and runs no operation.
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
		err = r.powerOff(ctx)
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

// powerOff runs the power-off of the module that implements op.Power from the model it observes, when the cluster is formed. Its refusal is ErrPowerOffRefused.
func (r *Run) powerOff(ctx context.Context) error {
	c, err := r.Observe(ctx)
	if err != nil {
		return err
	}

	p, ok := op.PowerOf(r.modules)
	if c.Server == nil || !ok {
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

// StartEnv starts every machine that doesn't run, waits within FormedDeadline for the nodes to say whether they are a cluster and, when they are, for the power-on's gates, powers the cluster on and waits until every member reaches the others. It ends once every node is ready. It starts no lost node's machine and doesn't wait for one itself, with a line that names them, though the power-on still waits for a lost node that is a member until virga cluster remove takes it out. A power-on that refuses is a refusal only when every machine ran already.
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

	clustered, err := r.formed(ctx, nodes, left(end))
	if err != nil {
		return stuck(e, err)
	}

	if clustered {
		err = r.powerOn(ctx, e, left(end))
		if err != nil && len(stopped) > 0 {
			return afterChange(err)
		}

		if err != nil {
			return err
		}

		err = r.reached(ctx, reachDeadline)
		if err != nil {
			return stuck(e, err)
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

// stuck is err of a wait of virga env start on e, naming the way out when it timed out.
func stuck(e *env.Env, err error) error {
	if errors.Is(err, ErrTimeout) {
		return fmt.Errorf("env %s: %w. virga env stop --force %s stops its machines, as a power cut does", e.Name, err, e.Name)
	}

	return err
}

// powerOn runs the power-on of the module that implements op.Power once its gates hold, waiting for them within deadline.
func (r *Run) powerOn(ctx context.Context, e *env.Env, deadline time.Duration) error {
	p, ok := op.PowerOf(r.modules)
	if !ok {
		return nil
	}

	q, err := r.request(p.PowerOn())
	if err != nil {
		return err
	}

	return stuck(e, r.operateOnceGatesHold(ctx, q, deadline))
}

// operateOnceGatesHold waits within deadline until the gates of q's plan hold, then runs q planned from the model they held on.
func (r *Run) operateOnceGatesHold(ctx context.Context, q Request, deadline time.Duration) error {
	c, err := r.held(ctx, plan.Wait{Name: "the gates of " + q.Name + " hold", Check: gatesHold(r.modules, q.Intent), Deadline: deadline})
	if err != nil {
		return err
	}

	q.Observed = c

	return r.Operate(ctx, q)
}

// gatesHold holds when every gate of intent's plan on the model holds, and is their failures.
func gatesHold(modules []module.Module, intent op.Intent) model.Check {
	return func(c *model.Cluster) error {
		p := plan.New(modules)
		intent.Plan(p, c)

		var failures []error

		for _, g := range p.Gates() {
			err := g.Check(c)
			if err != nil {
				failures = append(failures, fmt.Errorf("gate %s: %w", g.Name, err))
			}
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

// request is the request that runs intent under the name of the module that owns it.
func (r *Run) request(intent op.Intent) (Request, error) {
	_, name, ok := op.OwnerOf(r.modules, intent.Definition())
	if !ok {
		return Request{}, fmt.Errorf("no module owns the operation %s", intent.Definition().Name())
	}

	return Request{Name: name, Intent: intent}, nil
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

// formed waits until one of nodes answers clustered, true, or every one answers unclustered, false.
func (r *Run) formed(ctx context.Context, nodes []string, deadline time.Duration) (bool, error) {
	var a answers

	err := r.rounds(ctx, formedWait, deadline, func(ctx context.Context) (bool, error) {
		a = r.ask(ctx, nodes)

		return a.clustered || !a.failed, a.report
	})

	return err == nil && a.clustered, err
}

// reached waits until every member the cluster lists passes a request to every other. Incus on a member that saw another down refuses to until its next heartbeat, though both are Online by then.
func (r *Run) reached(ctx context.Context, deadline time.Duration) error {
	return r.rounds(ctx, reachWait, deadline, func(ctx context.Context) (bool, error) {
		report := r.askPeers(ctx)

		return report == nil, report
	})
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

// answers are what the nodes of one round of formed answered.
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

// askPeers has every member the cluster lists pass a request to every other at once, and is every failure, named by its nodes.
func (r *Run) askPeers(ctx context.Context) error {
	c, err := module.Observe(ctx, r.target, nil)
	if err != nil {
		return err
	}

	if c.Server == nil {
		return module.ErrNoCluster
	}

	members := slices.Sorted(maps.Keys(c.Members))

	return eachNode(members, func(node string) error {
		others := slices.DeleteFunc(slices.Clone(members), func(name string) bool { return name == node })

		return eachNode(others, func(other string) error {
			err := r.askPeer(ctx, c.Nodes[node].Address, other)
			if err != nil {
				return fmt.Errorf("%s to %s: %w", node, other, err)
			}

			return nil
		})
	})
}

// askPeer has the member at address pass GET /1.0 to the member other, within RequestTimeout.
func (r *Run) askPeer(ctx context.Context, address, other string) error {
	ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	srv, err := r.target.Incus(ctx, "https://"+address)
	if err != nil {
		return err
	}

	_, _, err = srv.UseTarget(other).GetServer()

	return err
}
