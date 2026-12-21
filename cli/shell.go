package cli

import (
	"fmt"
	"slices"

	"github.com/spf13/cobra"

	"hosaka.cc/virga/fault"
	"hosaka.cc/virga/install"
	"hosaka.cc/virga/topology"
)

func (a *app) envReinstallCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "reinstall <node> [name]",
		Short: "Install a node of an environment again, its data drives as they were",
		Long: `Install the environment's release again on one of its nodes, with the node's data
drives as they were, and leave the node running outside any cluster.

reinstall destroys the node's system, a member's included: the node's root disk, TPM and
firmware variables go back to the layer empty and IncusOS is installed on them as create
installs it. Its data drives keep what they hold, so the node meets its old pool when it
joins again. It is how a node a fault destroyed is rebuilt: once reinstalled the node is
no longer lost, and virga env start starts it with the others. virga cluster join <node>
joins it, with --wipe <node>:<drive> for a drive that holds its old pool.

The environment is locked while reinstall runs.

Exit codes:
  0  the node is installed and runs
  1  the install failed
  2  refused with nothing changed: a usage error, a node the environment's topology
     lacks, no virga remote, or an environment that doesn't exist, is of another
     schema or is in use`,
		Example: `  virga env reinstall node-3
  virga env reinstall node-3 lab`,
		Args: cobra.RangeArgs(1, 2),
		RunE: a.runs(func(cmd *cobra.Command, args []string) error {
			return a.envReinstall(cmd, args[0], argOr(args[1:], a.topology.Name))
		}),
	}
}

// envReinstall installs the node of the environment name again with its lock taken, and says how it joins.
func (a *app) envReinstall(cmd *cobra.Command, node, name string) error {
	r, _, e, err := a.startEnv(name)
	if err != nil {
		return err
	}

	if !slices.ContainsFunc(e.Topology.Nodes, func(n topology.Node) bool { return n.Name == node }) {
		return usage{fmt.Errorf("environment %s has no node %s", name, node)}
	}

	o := install.Options{Store: runStore(r), Log: r.Lines("install"), Wrap: r.Transport}

	err = a.locked(cmd, e, func() error { return fault.Reinstall(cmd.Context(), e, node, o) })
	if err != nil {
		return err
	}

	a.say(envKind, fmt.Sprintf("node %s is installed at %s, its data drives as they were. virga cluster join %s --env %s joins it, with --wipe %s:<drive> for a drive that holds its old pool", node, e.Release, node, e.Name, node))

	return nil
}
