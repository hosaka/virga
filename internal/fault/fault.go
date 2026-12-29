// Package fault does to a virtual cluster what an operator never would on purpose.
package fault

import (
	"context"
	"fmt"
	"slices"

	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/install"
	"hosaka.cc/virga/topology"
)

// Kill stops node's machine by force, as a power cut does, and records the node as lost.
func Kill(ctx context.Context, e *env.Env, node string) error {
	err := check(e, node)
	if err != nil {
		return err
	}

	err = e.Machine(node).Stop(ctx, 0)
	if err != nil {
		return err
	}

	lost, err := e.Lost()
	if err != nil {
		return err
	}

	return e.SetLost(append(lost, node))
}

// Start powers a killed node on again with its disks as they were, and it is no longer lost. It refuses a node that isn't lost.
func Start(ctx context.Context, e *env.Env, node string) error {
	err := check(e, node)
	if err != nil {
		return err
	}

	lost, err := e.Lost()
	if err != nil {
		return err
	}

	if !slices.Contains(lost, node) {
		return fmt.Errorf("node %s of environment %s isn't lost, so there is no killed node to start", node, e.Name)
	}

	err = e.Machine(node).Start(ctx)
	if err != nil {
		return err
	}

	return e.SetLost(without(lost, node))
}

// Reinstall installs node again from its empty snapshot with its data drives as they were, and it is no longer lost. It installs the release the other nodes run, which becomes the environment's, and changes nothing while they run more than one.
func Reinstall(ctx context.Context, e *env.Env, node string, o install.Options) error {
	err := check(e, node)
	if err != nil {
		return err
	}

	others, err := install.Running(ctx, e, o, node)
	if err != nil {
		return err
	}

	if others != "" && others != e.Release {
		err = e.SetRelease(others)
		if err != nil {
			return err
		}
	}

	o.Nodes = []string{node}

	err = install.Nodes(ctx, e, o)
	if err != nil {
		return err
	}

	lost, err := e.Lost()
	if err != nil {
		return err
	}

	return e.SetLost(without(lost, node))
}

// check refuses a node e's topology lacks, before a fault reaches the project.
func check(e *env.Env, node string) error {
	if slices.ContainsFunc(e.Topology.Nodes, func(n topology.Node) bool { return n.Name == node }) {
		return nil
	}

	return fmt.Errorf("environment %s has no node %s", e.Name, node)
}

// without is nodes with node left out.
func without(nodes []string, node string) []string {
	return slices.DeleteFunc(nodes, func(n string) bool { return n == node })
}
