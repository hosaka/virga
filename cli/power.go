package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"hosaka.cc/virga/env"
	"hosaka.cc/virga/runtime"
)

func (a *app) envStartCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "start [name]",
		Short: "Start an environment's machines and power its cluster on",
		Long: `Start an environment's machines, power its cluster on and wait until every node is
ready.

start starts every machine that is stopped, then asks each node's own Incus whether it
is a cluster, for 15 minutes at most, since a clustered node that starts answers only
once its database has a quorum. Once one node answers that it is, start runs virga
cluster poweron, which waits until every member is online and passes a request to the
others, then starts the apps the last power-off stopped. Nodes that aren't clustered
need no power-on. start does what is left to do, so on an environment that runs it only
runs the power-on again. A node a fault destroyed is lost: start leaves its machine down
and doesn't wait for it, until virga env reinstall rebuilds it or virga env snapshot
restore brings every node back. The power-on still waits for a lost node that is a
member, so until virga cluster remove takes it out of the cluster a start times out.

The environment is locked while start runs.

Exit codes:
  0  every node is ready
  1  the start or the power-on failed, or a power-on refused after start had
     started a machine
  2  refused with nothing changed: a usage error, no virga remote, an environment
     that doesn't exist, is of another schema or is in use, or a power-on that
     refuses on an environment whose machines all ran already`,
		Example: `  virga env start
  virga env start lab`,
		Args: cobra.MaximumNArgs(1),
		RunE: a.runs(func(cmd *cobra.Command, args []string) error {
			return a.lockedEnv(cmd, argOr(args, a.topology.Name), func(r *runtime.Run, e *env.Env) error {
				return r.StartEnv(cmd.Context(), e)
			})
		}),
	}
}

func (a *app) envStopCommand() *cobra.Command {
	var force bool

	cmd := &cobra.Command{
		Use:   "stop [name]",
		Short: "Power an environment's cluster off and stop its machines",
		Long: `Power an environment's cluster off and stop its machines.

stop runs virga cluster poweroff when the nodes form a cluster: it keeps the list of
the apps that run, stops them, and powers the members off one after the other, the
database leader last. Then it stops every machine that still runs. When the cluster
gives no list of its members, as without a quorum, stop runs no poweroff and prints so.
A poweroff that refuses changes nothing, and says why. An environment that is stopped
already is left as it is.

--force stops every machine at once and runs no operation, as a power cut does. It is
the way out of an environment whose poweroff refuses.

The environment is locked while stop runs.

Exit codes:
  0  every machine is stopped
  1  the stop or the power-off failed
  2  refused with nothing changed: a usage error, no virga remote, an environment
     that doesn't exist, is of another schema or is in use, or a poweroff that
     refuses`,
		Example: `  virga env stop
  virga env stop lab --force`,
		Args: cobra.MaximumNArgs(1),
		RunE: a.runs(func(cmd *cobra.Command, args []string) error {
			return a.lockedEnv(cmd, argOr(args, a.topology.Name), func(r *runtime.Run, e *env.Env) error {
				return envStop(cmd.Context(), r, e, force)
			})
		}),
	}

	cmd.Flags().BoolVar(&force, "force", false, "stop every machine at once and run no operation, as a power cut does")

	return cmd
}

// envStop stops the environment, and names --force when its poweroff refuses.
func envStop(ctx context.Context, r *runtime.Run, e *env.Env, force bool) error {
	err := r.StopEnv(ctx, e, force)
	if errors.Is(err, runtime.ErrPowerOffRefused) {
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
