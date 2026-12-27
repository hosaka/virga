package cli

import (
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"hosaka.cc/virga/env"
	"hosaka.cc/virga/runtime"
	"hosaka.cc/virga/substrate"
)

// layerKind is the kind of the events the snapshot commands print of their own.
const layerKind = "layer"

func (a *app) envSnapshotCommand() *cobra.Command {
	group := &cobra.Command{
		Use:   "snapshot",
		Short: "Take, restore, list and delete the snapshots of an environment's layers",
		Long: `Take, restore, list and delete the snapshots of an environment's layers.

A layer is the whole environment at one point of its build, kept as a snapshot of every
machine and volume taken while all of them are stopped, and named by the layer and the
first 12 characters of its key. The key is a hash of the key of the layer below, what
the layer reads and the code that builds it, so a layer whose key no longer matches is
stale, and its manifest on the project says what changed. A layer is restored only when
its key matches, or with --reuse-stale.

The layers this binary knows are ` + layerNames(a.knownLayers()) + `. A named layer is what
virga env snapshot create kept, on the layer the environment ran from.

Exit codes:
  0  done
  2  a usage error`,
		Example: `  virga env snapshot list
  virga env snapshot restore clustered
  virga env snapshot create mine
  virga env snapshot prune`,
		Args: cobra.NoArgs,
		RunE: help,
	}

	group.AddCommand(a.snapshotCreateCommand(), a.snapshotRestoreCommand(), a.snapshotListCommand(), a.snapshotDeleteCommand(), a.snapshotPruneCommand())

	return group
}

func (a *app) snapshotCreateCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "create <snapshot> [name]",
		Short: "Stop an environment and keep it as a named layer",
		Long: `Stop an environment and keep it as a named layer, on the layer it runs from.

create powers the cluster off as virga env stop does, then snapshots every machine
under the name with what the modules keep, and makes it the layer the machines run
from. Its key is of its name and the key of the layer it was taken on, so it is current
for as long as that layer is. A snapshot of the same key is replaced. Once the new one
is taken, create deletes the snapshots of the name on that layer that have another key,
with a line for each: those taken on another build of the layer, and those a test took,
whose key is of the test's code too. One of the name on another layer is kept.

A poweroff that refuses changes nothing, and names virga env stop --force, after which
create takes the layer. create refuses while a node is lost, since a layer doesn't keep
which nodes are, so virga env reinstall rebuilds the node first. It refuses on empty,
whose machines have no system, on a named layer, and on any other this binary doesn't
build, since no test could start from what it took there. The machines run from the
named layer after a create, so another needs virga env snapshot restore or virga env
rebuild first.

The name is lower-case letters, digits and hyphens, starting with a letter, and none of
the layers this binary builds. The environment is left stopped, for virga env start. It
is locked while create runs.

Exit codes:
  0  the snapshot is taken, and the environment is stopped at it
  1  the stop, the snapshot or the delete of one with another key failed
  2  refused with nothing changed: a usage error, a name no snapshot can have, no
     virga remote, an environment that doesn't exist, is of another schema or is in
     use, one that runs from no layer it has a snapshot of, one that runs from empty,
     a named layer or another this binary doesn't build, one with a node lost, or a
     poweroff that refuses`,
		Example: `  virga env snapshot create mine
  virga env snapshot create before-update lab`,
		Args: cobra.RangeArgs(1, 2),
		RunE: a.runs(func(cmd *cobra.Command, args []string) error {
			name := argOr(args[1:], a.topology.Name)

			err := a.lockedEnv(cmd, name, func(r *runtime.Run, e *env.Env) error {
				err := r.SnapshotLayer(cmd.Context(), e, a.layersAt(r, ""), args[0], nil)
				if errors.Is(err, runtime.ErrPowerOffRefused) {
					return fmt.Errorf("%w. %s, and virga env snapshot create %s %s after it takes the layer", err, forceHint(e.Name), args[0], e.Name)
				}

				return err
			})
			if err != nil {
				return err
			}

			a.stoppedAt(name, args[0])

			return nil
		}),
	}
}

func (a *app) snapshotRestoreCommand() *cobra.Command {
	var reuseStale bool

	cmd := &cobra.Command{
		Use:   "restore <layer> [name]",
		Short: "Bring an environment back to the snapshot of a layer",
		Long: `Bring an environment back to the snapshot of a layer whose key matches.

restore stops every machine at once, as a power cut does, then brings every machine and
volume back to the snapshot, with what the modules kept and the release it was taken
at. The environment's unfinished operation is abandoned, with a line saying so, since
the cluster it worked on is gone. The environment is left stopped, for virga env start.

A layer whose key no longer matches is refused, and the error says what changed.
--reuse-stale restores the newest snapshot of the layer anyway, with a line saying what
changed since it was taken. Every refusal comes before any machine is stopped.

The environment is locked while restore runs.

Exit codes:
  0  restored, and the environment is stopped at it
  1  the restore failed
  2  refused with nothing changed: a usage error, no virga remote, an environment
     that doesn't exist, is of another schema or is in use, a layer with no snapshot
     or a stale one, or an unfinished operation a live process holds`,
		Example: `  virga env snapshot restore clustered
  virga env snapshot restore clustered lab --reuse-stale`,
		Args: cobra.RangeArgs(1, 2),
		RunE: a.runs(func(cmd *cobra.Command, args []string) error {
			name := argOr(args[1:], a.topology.Name)

			err := a.lockedEnv(cmd, name, func(r *runtime.Run, e *env.Env) error {
				return r.RestoreLayer(cmd.Context(), e, a.layersAt(r, ""), args[0], reuseStale)
			})
			if err != nil {
				return err
			}

			a.stoppedAt(name, args[0])

			return nil
		}),
	}

	cmd.Flags().BoolVar(&reuseStale, "reuse-stale", false, "restore the newest snapshot of the layer whatever its key, and say what changed")

	return cmd
}

// layerColumns are env snapshot list's columns.
var layerColumns = []column[runtime.LayerState]{
	{'l', "LAYER", func(s runtime.LayerState) string { return s.Layer }},
	{'k', "KEY", func(s runtime.LayerState) string { return orDash(s.Key[:min(len(s.Key), 12)]) }},
	{'b', "BELOW", func(s runtime.LayerState) string { return s.Below }},
	{'t', "TAKEN", func(s runtime.LayerState) string { return takenText(s.Taken) }},
	{'s', "STATE", stateText},
	{'r', "RUNS", func(s runtime.LayerState) string { return runsText(s.Running) }},
}

func (a *app) snapshotListCommand() *cobra.Command {
	columns := newColumns(layerColumns...)

	cmd := &cobra.Command{
		Use:   "list [name]",
		Short: "List an environment's layers, with their keys and whether each is current",
		Long: `List the snapshots of an environment's layers: every layer this binary knows, from
empty up, then the others by name, the named ones and those of a layer this binary no
longer builds. A layer has a row for each snapshot of it, the newest first, and a row
with no key when it was never built.

A snapshot is current when its key is the one this binary gives its layer, and a named
one when the layer it was taken on is current. Any other is stale, one of a layer this
binary no longer builds among them. RUNS marks the one the machines run from. A binary
that can't tell what code it was built from counts every snapshot stale, and says why. A
repository that can't be staged does so for the layers that need it.

` + columns.help() + `
json and yaml print every layer's whole state, with what changed since a stale one was
taken, whatever -c says.

Exit codes:
  0  listed
  1  the list failed
  2  refused: a usage error, no virga remote, or an environment that doesn't exist
     or is of another schema`,
		Example: `  virga env snapshot list
  virga env snapshot list -c ls
  virga env snapshot list lab --format json`,
		Args: cobra.MaximumNArgs(1),
		RunE: a.runs(func(cmd *cobra.Command, args []string) error {
			h, err := substrate.Connect()
			if err != nil {
				return err
			}

			e, err := env.Open(h, argOr(args, a.topology.Name))
			if err != nil {
				return err
			}

			states, err := runtime.LayerStates(cmd.Context(), e, a.modules, a.dir, a.layersAt(nil, ""))
			if err != nil {
				return err
			}

			header, rows := columns.table(states)

			return render(a.stdout, a.format, header, rows, states)
		}),
	}

	cmd.Flags().VarP(columns, "columns", "c", "the columns to print, by letter")

	return cmd
}

func (a *app) snapshotDeleteCommand() *cobra.Command {
	var key string

	cmd := &cobra.Command{
		Use:   "delete <layer> [name]",
		Short: "Delete the snapshots of a layer, with their manifests",
		Long: `Delete the snapshots of a layer from every machine, with their manifests.

delete deletes every snapshot of the layer the environment has, or with --key the ones
whose key starts with it, and prints a line for each. Deleting the snapshot the machines
run from leaves them as they are. empty is the environment itself, which virga env
delete deletes.

The environment is locked while delete runs.

Exit codes:
  0  deleted
  1  a delete failed
  2  refused with nothing changed: a usage error, no virga remote, an environment
     that doesn't exist, is of another schema or is in use, empty, or a layer with no
     snapshot whose key starts with --key`,
		Example: `  virga env snapshot delete mine
  virga env snapshot delete clustered lab --key 0123456789ab`,
		Args: cobra.RangeArgs(1, 2),
		RunE: a.runs(func(cmd *cobra.Command, args []string) error {
			return a.lockedEnv(cmd, argOr(args[1:], a.topology.Name), func(r *runtime.Run, e *env.Env) error {
				deleted, err := r.DeleteLayer(e, args[0], key)
				a.sayDeleted(deleted)

				return err
			})
		}),
	}

	cmd.Flags().StringVar(&key, "key", "", "delete only the snapshots whose key starts with it")

	return cmd
}

func (a *app) snapshotPruneCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "prune [name]",
		Short: "Delete every snapshot of an environment's layers that isn't current",
		Long: `Delete every snapshot of an environment's layers that isn't current, and the snapshots
no manifest names, which a build left half taken.

A snapshot is current as virga env snapshot list says, and empty stays, being the
environment itself. prune prints a line for each snapshot it deletes. A binary that
can't tell what code it was built from can't tell which are current, and refuses. So
does one whose layers need your repository when it can't be staged.

The environment is locked while prune runs.

Exit codes:
  0  pruned
  1  a delete failed
  2  refused with nothing changed: a usage error, no virga remote, an environment
     that doesn't exist, is of another schema or is in use, a binary that can't
     tell what code it was built from, or a repository that can't be staged`,
		Example: `  virga env snapshot prune
  virga env snapshot prune lab`,
		Args: cobra.MaximumNArgs(1),
		RunE: a.runs(func(cmd *cobra.Command, args []string) error {
			return a.lockedEnv(cmd, argOr(args, a.topology.Name), func(r *runtime.Run, e *env.Env) error {
				deleted, err := r.PruneLayers(cmd.Context(), e, a.layersAt(r, ""))
				a.sayDeleted(deleted)

				if err == nil && len(deleted) == 0 {
					a.say(layerKind, fmt.Sprintf("environment %s has nothing to prune, every snapshot is current", e.Name))
				}

				return err
			})
		}),
	}
}

// sayDeleted says which snapshots were deleted, a line each.
func (a *app) sayDeleted(refs []env.LayerRef) {
	for _, ref := range refs {
		// A leftover whose name holds no key is named as it is.
		snapshot := ref.Name
		if ref.Key != "" {
			snapshot = env.SnapshotName(ref)
		}

		a.say(layerKind, "deleted the snapshot "+snapshot)
	}
}

// takenText is when a snapshot was taken, "-" when it never was.
func takenText(t time.Time) string {
	if t.IsZero() {
		return "-"
	}

	return t.Format(time.RFC3339)
}

// stateText is a layer's state: not built, current or stale.
func stateText(s runtime.LayerState) string {
	switch {
	case s.Key == "":
		return "not built"
	case s.Current:
		return "current"
	default:
		return "stale"
	}
}

// runsText is "yes" for the layer the machines run from, else empty.
func runsText(running bool) string {
	if running {
		return "yes"
	}

	return ""
}
