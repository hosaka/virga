package cli

import (
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/substrate"
	"hosaka.cc/virga/runtime"
)

// layerKind is the kind of the events the snapshot commands print of their own.
const layerKind = "layer"

func (a *app) envSnapshotCommand() *cobra.Command {
	group := &cobra.Command{
		Use:   "snapshot",
		Short: "Save, restore, list and delete the layers of an environment",
		Long: `Save, restore, list and delete the layers of an environment. A layer is the saved state
of the whole environment at one point of its build. It is a snapshot of every machine
and volume, taken while all machines are stopped.

Each layer has a key, a hash of everything that the layer is built from: the layer below
it, the settings that it uses and the code that builds it. A layer is current while its
key matches. If one of these changes, the layer is stale.

Virga goes back only to a layer that is current, unless you give --reuse-stale. virga
env snapshot list --format json says what changed since a stale layer was taken.

The layers here, from the first to the last, are ` + layerNames(a.knownLayers()) + `.

With virga env snapshot create you add a layer under a name of your own, called a named
layer. The snapshot of a layer has the layer's name and the first 12 characters of the
key.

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
		Short: "Save the state of an environment under a name of your own",
		Long: `Save the state of an environment under a name of your own, as a named layer. A test can
start from it, and virga env snapshot restore brings the environment back to it. The
environment is left stopped.

Virga powers the cluster off as virga env stop does. Then it takes a snapshot of every
machine, together with what the modules keep. If the power-off is refused, nothing
changes. In that case stop the environment with virga env stop --force, then run this
command again.

A named layer belongs to the layer that the environment runs from. That is the layer
that it was built to, or brought back to last. The named layer is current for as long as
that one is.

If that layer already has a snapshot of this name, the new one replaces it, also if a
test took the old one with c.Snapshot. Virga prints a line for each snapshot that it
deletes. A snapshot of this name on another layer stays.

The command is refused if:
  - a node is lost, because a test destroyed it. Rebuild it first with virga env
    reinstall
  - the environment runs from empty, whose machines have no system
  - the environment runs from a named layer, or from a layer that virga/main.go no longer
    has. No test could start from the result

After this command the environment runs from the named layer. To save another one, first
go back to a layer that Virga builds, with virga env snapshot restore or virga env
rebuild.

A name has lower-case letters, digits and hyphens, and starts with a letter. It can't be
the name of a layer that Virga builds. While the command runs, the environment is
locked.

Exit codes:
  0  the snapshot is taken, and the environment is stopped at it
  1  the environment couldn't be stopped, the snapshot couldn't be taken, or an older
     one of the name couldn't be deleted
  2  refused with nothing changed: a usage error, a name that isn't allowed, no remote
     named virga, an environment that doesn't exist or that this version of Virga can't
     read, one that is in use, one of the cases above, or a power-off that is refused`,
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
		Short: "Bring an environment back to a layer",
		Long: `Bring an environment back to a layer, which is a saved state of the environment.
Whatever changed in the environment since then is lost. The environment is left stopped,
and virga env start starts it. The command doesn't ask you to confirm.

Virga stops every machine at once, as a power cut does. Then it brings back every
machine and volume, what the modules kept, and the release that the environment had. If
the environment has an unfinished operation, Virga abandons it and says so.

A layer is stale if something that it was built from changed. A stale layer is refused,
and the error says what changed. With --reuse-stale Virga goes back to the newest
snapshot of the layer anyway, and says what changed. If the command is refused, no
machine was stopped.

While the command runs, the environment is locked, and other commands can't change it.

Exit codes:
  0  the environment is back at the layer, and stopped
  1  the layer couldn't be restored
  2  refused with nothing changed: a usage error, no remote named virga, an environment
     that doesn't exist or that this version of Virga can't read, one that is in use, a
     layer that has no snapshot or is stale, or an unfinished operation that still runs`,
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

	cmd.Flags().BoolVar(&reuseStale, "reuse-stale", false, "go back to the newest snapshot of the layer even if it is stale")

	return cmd
}

// layerColumns are env snapshot list's columns.
var layerColumns = []column[runtime.LayerState]{
	{'l', "LAYER", func(s runtime.LayerState) string { return s.Layer }},
	{'k', "KEY", func(s runtime.LayerState) string { return orDash(s.Key[:min(len(s.Key), 12)]) }},
	{'b', "BELOW", func(s runtime.LayerState) string { return s.Below }},
	{'t', "TAKEN", func(s runtime.LayerState) string { return timeText(s.Taken) }},
	{'s', "STATE", stateText},
	{'r', "RUNS", func(s runtime.LayerState) string { return runsText(s.Running) }},
}

func (a *app) snapshotListCommand() *cobra.Command {
	columns := newColumns(layerColumns...)

	cmd := &cobra.Command{
		Use:   "list [name]",
		Short: "List the layers of an environment, and whether each is current",
		Long: `List the layers of an environment, and whether each is current. A layer is a saved state
of the environment.

First come the layers that Virga builds here, from empty up. Then come the others by
name: those that you saved, and those that Virga no longer builds here. A layer has a
row for each of its snapshots, the newest first. If it was never built, its row has no
key.

` + columns.help() + `
KEY is a hash of everything that the layer is built from, and BELOW is the layer that it
is built on. RUNS marks the snapshot that the machines run from.

STATE is current or stale. A layer that Virga builds is current while its key still
matches. A layer that you saved is current while the one below it is. Every other
snapshot is stale, also each one of a layer that Virga no longer builds here.

If Virga can't tell what code it was built from, it counts every snapshot as stale and
says why. A layer that uses code of your repository, as tofu.Apply does, is built from a
copy of the repository. If Virga can't make the copy, such a layer counts as stale too.

json and yaml print everything about every layer, with what changed since a stale one
was taken, whatever -c says.

Exit codes:
  0  listed
  1  the layers couldn't be listed
  2  refused: a usage error, no remote named virga, or an environment that doesn't exist
     or that this version of Virga can't read`,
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
		Short: "Delete the snapshots of a layer",
		Long: `Delete the snapshots of a layer from every machine of an environment. The machines stay
as they are, also if they run from that layer. The command doesn't ask you to confirm.

Virga deletes every snapshot of the layer and prints a line for each. With --key it
deletes only the ones whose key starts with the text that you give. virga env snapshot
list shows the keys.

The layer empty is the environment itself, so you can't delete it here. Use virga env
delete.

While the command runs, the environment is locked, and other commands can't change it.

Exit codes:
  0  deleted
  1  a snapshot couldn't be deleted
  2  refused with nothing changed: a usage error, no remote named virga, an environment
     that doesn't exist or that this version of Virga can't read, one that is in use,
     the layer empty, or a layer without a snapshot whose key starts with --key`,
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

	cmd.Flags().StringVar(&key, "key", "", "delete only the snapshots whose key starts with this text")

	return cmd
}

func (a *app) snapshotPruneCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "prune [name]",
		Short: "Delete every snapshot of an environment that is stale",
		Long: `Delete every snapshot of an environment that is stale, and the parts of snapshots that a
failed build left behind. A snapshot is stale if something that its layer was built from
changed. virga env snapshot list shows which ones are. The command doesn't ask you to
confirm.

This also deletes snapshots that you saved with virga env snapshot create, if the layer
below them is stale.

The layer empty always stays, because it is the environment itself. Virga prints a line
for each snapshot that it deletes.

If Virga can't tell which snapshots are stale, the command is refused. That is so if it
can't tell what code it was built from, or if a layer needs a copy of your repository
and Virga can't make one.

While the command runs, the environment is locked, and other commands can't change it.

Exit codes:
  0  the stale snapshots are gone
  1  a snapshot couldn't be deleted
  2  refused with nothing changed: a usage error, no remote named virga, an environment
     that doesn't exist or that this version of Virga can't read, one that is in use, or
     Virga can't tell which snapshots are stale`,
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

// timeText is a time in a list, "-" for one that never was.
func timeText(t time.Time) string {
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
