package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/env"
)

func (a *app) envStartCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "start [name]",
		Short: "Start an environment and wait until every node is ready",
		Long: `Start the machines of an environment, run virga cluster poweron on its cluster, and wait
until every node is ready. You can run it on an environment that runs already. Then it
only runs virga cluster poweron again.

virga cluster poweron starts the instances that the last power-off stopped. Only nodes
that form a cluster need it. To find out whether they do, Virga asks each node for 15
minutes at most, because a node answers only once the cluster's database has a majority.

A node that a test destroyed is called lost. Virga leaves its machine off. virga env
reinstall rebuilds the node, and virga env snapshot restore brings every node back.

If a lost node is still a member of the cluster, this command refuses the power-on as soon
as the cluster lists its members, because virga cluster poweron needs every member online.
No operation is started. Take the node out of the cluster with virga cluster remove, and
run this command again.

While the command runs, the environment is locked, and other commands can't change it.

Exit codes:
  0  every node is ready
  1  a machine couldn't be started, the power-on failed, or the power-on was refused
     after a machine was started
  2  refused with nothing changed: a usage error, no remote named virga, an environment
     that doesn't exist or that this version of Virga can't read, one that is in use, or
     a power-on that is refused while all machines ran already`,
		Example: `  virga env start
  virga env start lab`,
		Args: cobra.MaximumNArgs(1),
		RunE: a.runs(func(cmd *cobra.Command, args []string) error {
			return a.lockedEnv(cmd, argOr(args, a.topology.Name), func(r *engine.Run, e *env.Env) error {
				return r.StartEnv(cmd.Context(), e)
			})
		}),
	}
}

func (a *app) envStopCommand() *cobra.Command {
	var force bool

	cmd := &cobra.Command{
		Use:   "stop [name]",
		Short: "Power off the cluster of an environment and stop its machines",
		Long: `Power off the cluster of an environment and stop its machines. The environment keeps
everything, and virga env start starts it again.

If the nodes form a cluster, Virga runs virga cluster poweroff. That saves a list of the
apps that run, stops them, and powers off one member after the other, the database
leader last. Then Virga stops every machine that still runs.

If the cluster can't list its members, for example because its database has no majority,
Virga stops the machines without a power-off and says so. If the power-off is refused,
nothing changes, and Virga says why.

--force stops every machine at once, as a power cut does, and runs no power-off. Use it
if the power-off is refused.

If the environment is stopped already, nothing changes. While the command runs, the
environment is locked, and other commands can't change it.

Exit codes:
  0  every machine is stopped
  1  the power-off failed, or a machine couldn't be stopped
  2  refused with nothing changed: a usage error, no remote named virga, an environment
     that doesn't exist or that this version of Virga can't read, one that is in use, or
     a power-off that is refused`,
		Example: `  virga env stop
  virga env stop lab --force`,
		Args: cobra.MaximumNArgs(1),
		RunE: a.runs(func(cmd *cobra.Command, args []string) error {
			return a.lockedEnv(cmd, argOr(args, a.topology.Name), func(r *engine.Run, e *env.Env) error {
				return envStop(cmd.Context(), r, e, force)
			})
		}),
	}

	cmd.Flags().BoolVar(&force, "force", false, "stop every machine at once, as a power cut does, without a power-off")

	return cmd
}

// envStop stops the environment, and names --force when its poweroff refuses.
func envStop(ctx context.Context, r *engine.Run, e *env.Env, force bool) error {
	err := r.StopEnv(ctx, e, force)
	if errors.Is(err, engine.ErrPowerOffRefused) {
		return fmt.Errorf("%w. %s", err, forceHint(e.Name))
	}

	return err
}

// forceHint names virga env stop --force, the way out of the environment's poweroff that refuses.
func forceHint(name string) string {
	return fmt.Sprintf("virga env stop --force %s stops every machine at once, as a power cut does", name)
}

// stoppedAt says the environment is stopped at the layer, and how to start it.
func (a *app) stoppedAt(name, at string) {
	a.say(envKind, fmt.Sprintf("environment %s is stopped at layer %s. virga env start %s starts it", name, at, name))
}
