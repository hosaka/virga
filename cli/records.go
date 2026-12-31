package cli

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/fatih/color"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
)

// operationKind is the kind of the events the operation commands print of their own.
const operationKind = "operation"

// exampleID is an operation's id in the operation commands' examples.
const exampleID = "20261219-101530-1a2b3c4d"

// namesItsCluster is why the operation commands take no --cluster and no --env.
const namesItsCluster = "A record names the cluster its operation is on"

func (a *app) recordsCommand() *cobra.Command {
	group := &cobra.Command{
		Use:   "operation",
		Short: "List, show, resume and delete the records of operations",
		Long: `List, show, resume and delete the records of operations. An operation is a command that
changes a cluster, such as virga cluster poweroff or virga incusos update. Virga keeps a
record of each one on this machine. Virga on another machine doesn't see it.

A record has the state of the cluster at the start, the arguments of each run, and a
log. The log says how each step ended, and each of these:
  - a gate, a condition that must be true before the operation changes anything
  - a wait, for something that takes time, such as the reboot of a member
  - a postcondition, a condition that must be true after the last step

An operation is unfinished from its first step until it is done. A cluster can have only
one unfinished operation. If one failed, go on with it with virga operation resume, or
give it up with virga operation abandon.

An operation that you start with --detach goes on in the background, and virga operation
wait waits for it to end. These commands take no --cluster and no --env, because a
record names its cluster.

The records are in the directory virga/operations/<id> under $XDG_STATE_HOME, or under
~/.local/state if that is unset. Each run also writes a full log, and virga operation
log prints its path.

Exit codes:
  0  done
  2  a usage error
  3  only from virga operation wait: the operation still ran when the timeout passed`,
		Example: `  virga operation list
  virga operation log ` + exampleID + `
  virga operation wait ` + exampleID + ` --timeout 20m
  virga operation resume ` + exampleID + ` --yes`,
		Args: cobra.NoArgs,
		RunE: help,
	}

	takesNoTarget(group, namesItsCluster)
	group.AddCommand(a.operationListCommand(), a.operationShowCommand(), a.operationLogCommand(), a.operationWaitCommand(),
		a.operationResumeCommand(), a.operationAbandonCommand(), a.operationDeleteCommand())

	return group
}

// recordColumns are operation list's columns.
var recordColumns = []column[engine.Record]{
	{'i', "ID", func(r engine.Record) string { return r.ID }},
	{'o', "OPERATION", func(r engine.Record) string { return r.Operation }},
	{'t', "TARGET", func(r engine.Record) string { return r.Target }},
	{'s', "STATUS", func(r engine.Record) string { return string(r.Status) }},
	{'S', "STARTED", func(r engine.Record) string { return r.Started.Format(time.RFC3339) }},
}

func (a *app) operationListCommand() *cobra.Command {
	columns := newColumns(recordColumns...)

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the operations that ran on this machine",
		Long: `List the operations that ran on this machine, the newest first.

` + columns.help() + `
TARGET is the environment or the Incus remote that the operation ran on. STATUS is
unfinished, done or abandoned.

json and yaml print the whole record of every operation, whatever -c says.

Exit codes:
  0  listed
  1  a record couldn't be read
  2  a usage error`,
		Example: `  virga operation list
  virga operation list -c ios
  virga operation list --format json`,
		Args: cobra.NoArgs,
		RunE: a.runs(func(*cobra.Command, []string) error {
			list, err := engine.OpenRecords("").List()
			if err != nil {
				return err
			}

			if list == nil {
				list = []engine.Record{}
			}

			header, rows := columns.table(list)

			return render(a.stdout, a.format, header, rows, list)
		}),
	}

	cmd.Flags().VarP(columns, "columns", "c", "the columns to print, by letter")

	return cmd
}

func (a *app) operationShowCommand() *cobra.Command {
	f := format(formatYAML)

	cmd := &cobra.Command{
		Use:   "show <id>",
		Short: "Show the record of an operation",
		Long: `Show the record of an operation, as YAML, or as JSON with --format json. It has:

  - the operation, its status, and when it started and ended
  - the cluster, and the environment or the Incus remote that names it
  - the id and the arguments of each run, and how the last run failed
  - the process that runs it

Exit codes:
  0  shown
  1  the record couldn't be read
  2  refused: a usage error, a format other than yaml and json, or an unknown id`,
		Example: `  virga operation show ` + exampleID + `
  virga operation show ` + exampleID + ` --format json`,
		Args: cobra.ExactArgs(1),
		RunE: a.runs(func(_ *cobra.Command, args []string) error {
			if f != formatYAML && f != formatJSON {
				return refusal{fmt.Errorf("operation show prints yaml or json, not %s", f)}
			}

			rec, err := engine.OpenRecords("").Get(args[0])
			if err != nil {
				return err
			}

			return render(a.stdout, f, nil, nil, rec)
		}),
	}

	// It shadows the root's --format, whose default is table.
	cmd.Flags().Var(&f, "format", "the format of the output, yaml or json")

	return cmd
}

func (a *app) operationLogCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "log <id>",
		Short: "Print the log of an operation",
		Long: `Print the log of an operation: how each part of each run ended, in the order of the
plan. The parts are the gates, the steps, the waits and the postconditions, which virga
operation --help explains.

A line has the form "<time> <kind> <name>: <outcome>, <message>". If the part took 10
seconds or more, the line also says how long. The gates that passed share one line.

A step that an earlier run did is marked as skipped in the later ones. If a step was
started and no other line follows for it, it still runs, or its process was killed.

At the end of each run is the path of its full log, in the directory virga/runs/<run>
under $XDG_STATE_HOME, or under ~/.local/state if that is unset. The full log has every
line that the run printed and every request that it sent, with the times.

json and yaml print the same as a document, and also when each step started.

Exit codes:
  0  printed
  1  the log couldn't be read
  2  refused: a usage error, or an unknown id`,
		Example: `  virga operation log ` + exampleID + `
  virga operation log ` + exampleID + ` --format json`,
		Args: cobra.ExactArgs(1),
		RunE: a.runs(func(_ *cobra.Command, args []string) error {
			records := engine.OpenRecords("")
			if a.format != formatJSON && a.format != formatYAML {
				return records.WriteLog(a.stdout, args[0], !color.NoColor)
			}

			log, err := records.Log(args[0])
			if err != nil {
				return err
			}

			return render(a.stdout, a.format, nil, nil, log)
		}),
	}
}

func (a *app) operationWaitCommand() *cobra.Command {
	var timeout time.Duration

	cmd := &cobra.Command{
		Use:   "wait <id>",
		Short: "Wait for an operation to end",
		Long: `Wait for an operation to end, for example one that you started with --detach. It ended
if it is done, if it was given up, or if it is unfinished and no process runs it any
more.

If the operation still runs when the time of --timeout is over, the command ends with
the exit code 3, and the operation goes on. You can then run the command again. In this
way a tool with a time limit can wait for a long operation.

Virga reads the record every second. If a process on another host runs the operation,
Virga can't tell whether that process is gone, so it counts the operation as running.

Exit codes:
  0  the operation is done
  1  it ended unfinished or was given up, or its record couldn't be read
  2  refused: a usage error, or an unknown id
  3  the operation still ran when the timeout passed`,
		Example: `  virga operation wait ` + exampleID + `
  virga operation wait ` + exampleID + ` --timeout 20m`,
		Args: cobra.ExactArgs(1),
		RunE: a.runs(func(cmd *cobra.Command, args []string) error {
			if timeout <= 0 {
				return usage{fmt.Errorf("--timeout takes a duration above zero, not %s", timeout)}
			}

			return a.wait(cmd, args[0], timeout)
		}),
	}

	cmd.Flags().DurationVar(&timeout, "timeout", 5*time.Minute, "how long to wait for the operation to end")

	return cmd
}

// wait waits within timeout for operation id to end, and says it is done or is the error of how it ended.
func (a *app) wait(cmd *cobra.Command, id string, timeout time.Duration) error {
	records := engine.OpenRecords("")

	rec, err := records.Wait(cmd.Context(), id, timeout)

	switch {
	case errors.Is(err, engine.ErrRunning):
		return running{fmt.Sprintf("operation %s is still running after %s%s", id, timeout, lastEntry(records, id))}
	case err != nil:
		return err
	case rec.Status == engine.Abandoned:
		return fmt.Errorf("operation %s was abandoned", id)
	case rec.Status == engine.Unfinished:
		return fmt.Errorf("operation %s is unfinished: %s. %s", id, cmp.Or(rec.Failure, gone(rec)), engine.GoOn(id))
	}

	a.say(operationKind, fmt.Sprintf("operation %s: done", id))

	return nil
}

// gone says that the process of rec, which left no failure, is gone, and where its output is when a file has it.
func gone(rec engine.Record) string {
	text := "its process is gone"

	path := detachedOutput("", rec)
	if path != "" {
		text += ". Its output is in " + path
	}

	return text
}

// lastEntry is ", at <kind> <name>" of the last line of operation id's log, "" when it has none or can't be read.
func lastEntry(records *engine.Records, id string) string {
	log, err := records.Log(id)
	if err != nil || len(log) == 0 {
		return ""
	}

	last := log[len(log)-1]

	return fmt.Sprintf(", at %s %s", last.Kind, last.Name)
}

// running is engine.ErrRunning of an operation in its own words.
type running struct {
	text string
}

func (r running) Error() string {
	return r.text
}

func (running) Unwrap() error {
	return engine.ErrRunning
}

func (a *app) operationResumeCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "resume <id> [flags]",
		Short: "Go on with an unfinished operation",
		Long: `Go on with an unfinished operation, for example one that failed or was interrupted.
Virga skips the steps that are done and carries out the rest. A real cluster needs your
confirmation again, or --yes.

Virga checks as much as in the first run. It reads the cluster, checks every gate again,
and prints the plan with what is done and what is left. A gate is a condition that must
be true before anything changes.

Virga makes the plan from the state of the cluster that it saved at the start, and from
the arguments of the last run. If you give a flag here, it replaces the saved value. The
positional arguments, such as the name of a member, can't change.

You can give the flags of the operation itself, which virga <module> <operation> --help
lists, and also --dry-run, --yes, --detach and --format.

Virga works on the cluster that the record names: an environment by its name, and a real
cluster by its Incus remote. If a real cluster had no remote yet when the operation
began, Virga uses the addresses in the topology.

Exit codes:
  0  done, or started in the background with --detach
  1  failed, and still unfinished, so you can resume it again
  2  refused with nothing changed: a usage error, an unknown id, an operation that is
     done, was abandoned or still runs, one whose environment or remote is another
     cluster by now, one of a module or an
     operation that isn't loaded here, or one whose record lacks a module that is
     loaded here`,
		Example: `  virga operation resume ` + exampleID + `
  virga operation resume ` + exampleID + ` --dry-run
  virga operation resume ` + exampleID + ` --yes --format json`,
		DisableFlagParsing: true,
		RunE:               a.runs(a.resume),
	}

	// Only for the help: resume parses its flags itself, once it knows the operation's.
	addRunFlags(cmd.Flags(), &runFlags{})

	return cmd
}

// resume goes on with the unfinished operation whose id is args' first, with the operation's flags after it set over its last arguments.
func (a *app) resume(cmd *cobra.Command, args []string) error {
	if slices.Contains(args, "--help") || slices.Contains(args, "-h") {
		return cmd.Help()
	}

	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return usage{fmt.Errorf("%s takes the operation's id, then its flags", cmd.CommandPath())}
	}

	id := args[0]

	rec, err := engine.OpenRecords("").Get(id)
	if err != nil {
		return err
	}

	d, ok := op.Find(a.modules, rec.Operation)
	if !ok {
		return fmt.Errorf("%w: this virga has no operation %s. The record is from a virga with other modules", engine.ErrRefused, rec.Operation)
	}

	var run runFlags

	flags := pflag.NewFlagSet(cmd.CommandPath(), pflag.ContinueOnError)
	addArgFlags(flags, d.Args())
	addRunFlags(flags, &run)
	flags.Var(&a.format, "format", "the format of the output, one of "+strings.Join(formats, ", "))
	hideFlags(flags, targetFlags...)

	err = flags.Parse(args[1:])
	if err != nil {
		return usage{fmt.Errorf("%w. virga %s --help lists the flags of %s", err, strings.Replace(rec.Operation, ".", " ", 1), rec.Operation)}
	}

	err = refuseFlags(flags, cmd.CommandPath(), namesItsCluster, targetFlags...)
	if err != nil {
		return usage{err}
	}

	if flags.NArg() > 0 {
		return usage{fmt.Errorf("operation %s takes flags after its id, not %s. Its positional arguments can't change", id, flags.Arg(0))}
	}

	err = run.check()
	if err != nil {
		return err
	}

	intent, err := d.Parse(lastArgs(rec), values(flags, d.Args(), nil))
	if err != nil {
		return usage{fmt.Errorf("operation %s, %s: %w", id, rec.Operation, err)}
	}

	a.detaches = run.detach

	r, _, e, err := a.startRecorded(rec, d.Forms())
	if err != nil {
		return err
	}

	return a.operate(cmd, r, e, engine.Request{Name: rec.Operation, Intent: intent, DryRun: run.dryRun, Yes: run.yes, Resume: id}, run.detach)
}

// lastArgs are the arguments of the record's last run, nil when it has none.
func lastArgs(rec engine.Record) json.RawMessage {
	if len(rec.Args) == 0 {
		return nil
	}

	return rec.Args[len(rec.Args)-1]
}

// startRecorded starts a run on the cluster the record names: the environment by its name, the cluster its operation forms by the topology it began on, or another real cluster by its remote.
func (a *app) startRecorded(rec engine.Record, forms bool) (*engine.Run, *module.Target, *env.Env, error) {
	switch {
	case rec.Virtual:
		return a.startEnv(rec.Target)
	case forms && rec.Cluster == module.RemoteID(rec.Target):
		return a.startUnremoted(rec.Target)
	default:
		return a.startRemote(rec.Target, false)
	}
}

func (a *app) operationAbandonCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "abandon <id>",
		Short: "Give up an unfinished operation",
		Long: `Give up an unfinished operation, so that you can start another one on its cluster.
Nothing changes on the cluster, so whatever the operation did stays. You can't resume
the operation afterwards, but its record stays.

If a process on this host still runs the operation, the command is refused. If the
operation has ended already, nothing changes, and Virga says so.

Exit codes:
  0  the operation is given up, or it had ended already
  1  the record couldn't be written
  2  refused with nothing changed: a usage error, an unknown id, or an operation that a
     process on this host still runs`,
		Example: `  virga operation abandon ` + exampleID,
		Args:    cobra.ExactArgs(1),
		RunE: a.runs(func(_ *cobra.Command, args []string) error {
			return a.abandon(args[0])
		}),
	}
}

// abandon gives up the unfinished operation id, or says that it ended already.
func (a *app) abandon(id string) error {
	records := engine.OpenRecords("")

	rec, err := records.Get(id)
	if err != nil {
		return err
	}

	if rec.Status != engine.Unfinished {
		a.say(operationKind, fmt.Sprintf("operation %s had ended already, it is %s", id, rec.Status))

		return nil
	}

	err = records.Abandon(id)
	if err != nil {
		return err
	}

	a.say(operationKind, fmt.Sprintf("operation %s is abandoned", id))

	return nil
}

func (a *app) operationDeleteCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "delete <id>",
		Short: "Delete the record of an operation",
		Long: `Delete the record of an operation: the state of the cluster that it saved, its arguments
and its log. Nothing changes on the cluster.

If the operation is unfinished, the command is refused. Give the operation up first with
virga operation abandon.

Exit codes:
  0  the record is gone
  1  the record couldn't be deleted
  2  refused with nothing changed: a usage error, an unknown id, or an unfinished
     operation`,
		Example: `  virga operation delete ` + exampleID,
		Args:    cobra.ExactArgs(1),
		RunE: a.runs(func(_ *cobra.Command, args []string) error {
			err := engine.OpenRecords("").Delete(args[0])
			if err != nil {
				return err
			}

			a.say(operationKind, fmt.Sprintf("operation %s is deleted", args[0]))

			return nil
		}),
	}
}
