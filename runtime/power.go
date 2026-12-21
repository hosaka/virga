package runtime

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"hosaka.cc/virga/env"
	"hosaka.cc/virga/install"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
)

// The bounds of stopping and starting, which tests shorten.
var (
	stopGrace      = 2 * time.Minute  // a machine's shutdown before it is stopped by force
	formedDeadline = 15 * time.Minute // until the nodes say whether they are a cluster
)

// formedWait names the wait until the nodes say whether they are a cluster.
const formedWait = "the nodes say whether they are a cluster"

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

// powerOff runs the power-off of the module that implements op.Power, when the cluster is formed. Its refusal is ErrPowerOffRefused.
func (r *Run) powerOff(ctx context.Context) error {
	c, err := r.Observe(ctx)
	if err != nil {
		return err
	}

	if c.Server == nil {
		return nil
	}

	err = r.power(ctx, op.Power.PowerOff)
	if errors.Is(err, ErrRefused) {
		return powerOffRefusal{err}
	}

	return err
}

// StartEnv starts every machine that doesn't run, powers the cluster on when one is formed, and waits until every node is ready. A power-on that refuses is a refusal only when every machine ran already.
func (r *Run) StartEnv(ctx context.Context, e *env.Env) error {
	running, err := e.Running()
	if err != nil {
		return err
	}

	nodes := nodesOf(e)
	stopped := slices.DeleteFunc(slices.Clone(nodes), func(node string) bool { return slices.Contains(running, node) })

	err = eachNode(stopped, func(node string) error { return e.Machine(node).Start(ctx) })
	if err != nil {
		return err
	}

	clustered, err := formed(ctx, r.target, formedDeadline)
	if errors.Is(err, ErrTimeout) {
		r.diagnosed(ctx, formedWait, "not within "+formedDeadline.String(), nil)

		return fmt.Errorf("env %s: %w. virga env stop --force %s stops its machines, as a power cut does", e.Name, err, e.Name)
	}

	if err != nil {
		return err
	}

	if clustered {
		err = r.power(ctx, op.Power.PowerOn)
		if err != nil && len(stopped) > 0 {
			return afterChange(err)
		}

		if err != nil {
			return err
		}
	}

	err = eachNode(nodes, func(node string) error { return install.Ready(ctx, e, node, r.Transport) })
	if err != nil {
		return err
	}

	r.event(Event{Kind: envKind, Name: e.Name, Status: "started"})

	return nil
}

// power runs the intent pick gives of the module that implements op.Power, when one does.
func (r *Run) power(ctx context.Context, pick func(op.Power) op.Intent) error {
	p, ok := op.PowerOf(r.modules)
	if !ok {
		return nil
	}

	return r.operate(ctx, pick(p))
}

// operate runs intent with Operate under the name of the module that owns it.
func (r *Run) operate(ctx context.Context, intent op.Intent) error {
	_, name, ok := op.OwnerOf(r.modules, intent.Definition())
	if !ok {
		return fmt.Errorf("no module owns the operation %s", intent.Definition().Name())
	}

	return r.Operate(ctx, Request{Name: name, Intent: intent})
}

// nodesOf are the names of e's nodes.
func nodesOf(e *env.Env) []string {
	nodes := make([]string, 0, len(e.Topology.Nodes))
	for _, n := range e.Topology.Nodes {
		nodes = append(nodes, n.Name)
	}

	return nodes
}

// eachNode runs do for every node at once, and is every error, each named by its node.
func eachNode(nodes []string, do func(node string) error) error {
	errs := make([]error, len(nodes))

	var wg sync.WaitGroup

	for i, node := range nodes {
		wg.Go(func() {
			err := do(node)
			if err != nil {
				errs[i] = fmt.Errorf("%s: %w", node, err)
			}
		})
	}

	wg.Wait()

	return errors.Join(errs...)
}

// formed waits until one node's own Incus answers clustered, true, or every node's answers unclustered, false.
func formed(ctx context.Context, t *module.Target, deadline time.Duration) (bool, error) {
	waitCtx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	nodes := slices.Sorted(maps.Keys(t.Addresses))

	for {
		var clustered atomic.Bool

		report := eachNode(nodes, func(node string) error {
			srv, err := t.Incus(waitCtx, "https://"+t.Addresses[node])
			if err == nil && srv.IsClustered() {
				clustered.Store(true)
			}

			return err
		})

		switch {
		case clustered.Load():
			return true, nil
		case report == nil:
			return false, nil
		}

		select {
		case <-waitCtx.Done():
		case <-ticker.C:
		}

		// A tick and the deadline can be ready together, and the deadline wins.
		switch {
		case ctx.Err() != nil:
			return false, ctx.Err()
		case waitCtx.Err() != nil:
			return false, fmt.Errorf("wait %s: %w, the last report: %w", formedWait, ErrTimeout, report)
		}
	}
}
