package cli

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"hosaka.cc/virga/env"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/runtime"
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
		Short: "List, show, wait for, resume, abandon and delete the records of operations",
		Long: `List, show, wait for, resume, abandon and delete the records of operations.

Every run of an operation writes a record in <state>/virga/operations/<id>, <state>
being $XDG_STATE_HOME or else ~/.local/state: the model observed at its start, the
arguments of each run, and a log of every gate, step, wait and postcondition with its
outcome.
An operation is unfinished from its first step until it is done or abandoned, and a
cluster has at most one unfinished operation. A record names its cluster, so the
operation commands take no --cluster and no --env. An operation run with --detach
goes on in the background, and virga operation wait waits for it to end.

Exit codes:
  0  done
  2  a usage error
  3  virga operation wait's own: the operation was still running when its timeout
     passed`,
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
var recordColumns = []column[runtime.Record]{
	{'i', "ID", func(r runtime.Record) string { return r.ID }},
	{'o', "OPERATION", func(r runtime.Record) string { return r.Operation }},
	{'t', "TARGET", func(r runtime.Record) string { return r.Target }},
	{'s', "STATUS", func(r runtime.Record) string { return string(r.Status) }},
	{'S', "STARTED", func(r runtime.Record) string { return r.Started.Format(time.RFC3339) }},
}

func (a *app) operationListCommand() *cobra.Command {
	columns := newColumns(recordColumns...)

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the operations of this machine, newest first",
		Long: `List the operations this machine ran, newest first: each one's id, its operation,
the environment or remote it ran on, whether it is unfinished, done or abandoned,
and when it started.

` + columns.help() + `
json and yaml print every operation's whole record, whatever -c says.

Exit codes:
  0  listed
  1  a record couldn't be read
  2  a usage error`,
		Example: `  virga operation list
  virga operation list -c ios
  virga operation list --format json`,
		Args: cobra.NoArgs,
		RunE: a.runs(func(*cobra.Command, []string) error {
			list, err := runtime.OpenRecords("").List()
			if err != nil {
				return err
			}

			if list == nil {
				list = []runtime.Record{}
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
		Short: "Show an operation's record as a document",
		Long: `Show an operation's record as a YAML document, or JSON with --format json: its
operation, the cluster it is on and the environment or remote that names it, the
arguments and id of each run, its status, how its last run failed, when it started
and ended, and the process running it.

Exit codes:
  0  shown
  1  the record couldn't be read
  2  refused: a usage error, a format other than yaml and json, or an id no
     record has`,
		Example: `  virga operation show ` + exampleID + `
  virga operation show ` + exampleID + ` --format json`,
		Args: cobra.ExactArgs(1),
		RunE: a.runs(func(_ *cobra.Command, args []string) error {
			if f != formatYAML && f != formatJSON {
				return refusal{fmt.Errorf("operation show prints yaml or json, not %s", f)}
			}

			rec, err := runtime.OpenRecords("").Get(args[0])
			if err != nil {
				return err
			}

			return render(a.stdout, f, nil, nil, rec)
		}),
	}

	// It shadows the root's --format, whose default is table.
	cmd.Flags().Var(&f, "format", "the document's format, yaml or json")

	return cmd
}

func (a *app) operationLogCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "log <id>",
		Short: "Print an operation's log, a line per outcome",
		Long: `Print an operation's log, a line per gate, step, wait and postcondition of each
run as it ended: "<time> <kind> <name>: <outcome>, <message>". A step that ran also
has a line from when it began, with the outcome started. A step an earlier run
did is skipped in a later one, and its line says so. json and yaml print the outcomes
as a document.

Exit codes:
  0  printed
  1  the log couldn't be read
  2  refused: a usage error or an id no record has`,
		Example: `  virga operation log ` + exampleID + `
  virga operation log ` + exampleID + ` --format json`,
		Args: cobra.ExactArgs(1),
		RunE: a.runs(func(_ *cobra.Command, args []string) error {
			log, err := runtime.OpenRecords("").Log(args[0])
			if err != nil {
				return err
			}

			if a.format == formatJSON || a.format == formatYAML {
				return render(a.stdout, a.format, nil, nil, log)
			}

			var lines strings.Builder
			for _, out := range log {
				lines.WriteString(outcomeLine(out) + "\n")
			}

			_, err = io.WriteString(a.stdout, lines.String())

			return err
		}),
	}
}

// outcomeLine is "<time> <kind> <name>: <outcome>, <message>", without the message when it's empty.
func outcomeLine(out runtime.Outcome) string {
	line := fmt.Sprintf("%s %s %s: %s", out.Time.Format(time.RFC3339), out.Kind, out.Name, out.Outcome)
	if out.Message == "" {
		return line
	}

	return line + ", " + strings.ReplaceAll(out.Message, "\n", ", ")
}

func (a *app) operationWaitCommand() *cobra.Command {
	var timeout time.Duration

	cmd := &cobra.Command{
		Use:   "wait <id>",
		Short: "Wait for an operation to end, such as one run with --detach",
		Long: `Wait for an operation to end: done, abandoned, or unfinished with no process left
that runs it. It reads the record every second until then, or until --timeout passes.
An operation held by a process of another host counts as running, since this host
can't tell whether that process is gone.

A long operation is waited for in pieces that fit a tool's time limit, by running
wait again for as long as it exits 3.

Exit codes:
  0  the operation is done
  1  it ended unfinished or was abandoned, or its record couldn't be read
  2  refused: a usage error or an id no record has
  3  the operation was still running when the timeout passed`,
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
	records := runtime.OpenRecords("")

	rec, err := records.Wait(cmd.Context(), id, timeout)

	switch {
	case errors.Is(err, runtime.ErrRunning):
		return running{fmt.Sprintf("operation %s is still running after %s%s", id, timeout, lastEntry(records, id))}
	case err != nil:
		return err
	case rec.Status == runtime.Abandoned:
		return fmt.Errorf("operation %s was abandoned", id)
	case rec.Status == runtime.Unfinished:
		return fmt.Errorf("operation %s is unfinished: %s. %s", id, cmp.Or(rec.Failure, gone(rec)), runtime.GoOn(id))
	}

	a.say(operationKind, fmt.Sprintf("operation %s: done", id))

	return nil
}

// gone says that the process of rec, which left no failure, is gone, and where its output is when a file has it.
func gone(rec runtime.Record) string {
	text := "its process is gone"

	path := detachedOutput("", rec)
	if path != "" {
		text += ". Its output is in " + path
	}

	return text
}

// lastEntry is ", at <kind> <name>" of the last line of operation id's log, "" when it has none or can't be read.
func lastEntry(records *runtime.Records, id string) string {
	log, err := records.Log(id)
	if err != nil || len(log) == 0 {
		return ""
	}

	last := log[len(log)-1]

	return fmt.Sprintf(", at %s %s", last.Kind, last.Name)
}

// running is runtime.ErrRunning of an operation in its own words.
type running struct {
	text string
}

func (r running) Error() string {
	return r.text
}

func (running) Unwrap() error {
	return runtime.ErrRunning
}

func (a *app) operationResumeCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "resume <id> [flags]",
		Short: "Go on with an unfinished operation, with its flags changed or not",
		Long: `Go on with an unfinished operation, with its flags changed or not.

resume rebuilds the operation's plan from the model recorded at its start and the
arguments of its last run, each flag given here replacing the recorded value. Its
positional arguments can't change. It is checked as a first run is: it observes the
cluster, runs every gate again and prints the plan with what is done and what is left,
and a real cluster asks for a confirmation again, or needs --yes.

It takes the operation's own flags, which virga <module> <operation> --help lists,
--dry-run, --yes, --detach and --format. It works on the cluster the record names:
the environment by its name, the real cluster by its remote, or by the topology's
addresses for an operation that began on it before it had a remote.

Exit codes:
  0  done, or with --detach going on in the background
  1  failed, and left unfinished for virga operation resume
  2  refused with nothing changed: a usage error, an id no record has, an operation
     that is done or abandoned, one a process is still running, one of another
     cluster, one of an operation or module this binary lacks, or one whose
     recorded model lacks one of this binary's modules`,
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

	rec, err := runtime.OpenRecords("").Get(id)
	if err != nil {
		return err
	}

	d, ok := op.Find(a.modules, rec.Operation)
	if !ok {
		return fmt.Errorf("%w: this binary has no operation %s, the record was made with another set of modules", runtime.ErrRefused, rec.Operation)
	}

	var run runFlags

	flags := pflag.NewFlagSet(cmd.CommandPath(), pflag.ContinueOnError)
	addArgFlags(flags, d.Args())
	addRunFlags(flags, &run)
	flags.Var(&a.format, "format", "the output's format, one of "+strings.Join(formats, ", "))
	hideTarget(flags)

	err = flags.Parse(args[1:])
	if err != nil {
		return usage{fmt.Errorf("%w. virga %s --help lists the flags of %s", err, strings.Replace(rec.Operation, ".", " ", 1), rec.Operation)}
	}

	err = refuseTarget(flags, cmd.CommandPath(), namesItsCluster)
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

	return a.operate(cmd, r, e, runtime.Request{Name: rec.Operation, Intent: intent, DryRun: run.dryRun, Yes: run.yes, Resume: id}, run.detach)
}

// lastArgs are the arguments of the record's last run, nil when it has none.
func lastArgs(rec runtime.Record) json.RawMessage {
	if len(rec.Args) == 0 {
		return nil
	}

	return rec.Args[len(rec.Args)-1]
}

// startRecorded starts a run on the cluster the record names: the environment by its name, the cluster its operation forms by the topology it began on, or another real cluster by its remote.
func (a *app) startRecorded(rec runtime.Record, forms bool) (*runtime.Run, *module.Target, *env.Env, error) {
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
		Long: `Give up an unfinished operation, so its cluster can start another. Nothing on the
cluster changes, and the record stays readable. abandon refuses an operation a
process of this host is still running. An operation that ended already stays as it
is, with a line saying so.

Exit codes:
  0  the operation is abandoned, or it had ended already
  1  the record couldn't be written
  2  refused with nothing changed: a usage error, an id no record has, or an
     operation a process of this host is still running`,
		Example: `  virga operation abandon ` + exampleID,
		Args:    cobra.ExactArgs(1),
		RunE: a.runs(func(_ *cobra.Command, args []string) error {
			return a.abandon(args[0])
		}),
	}
}

// abandon gives up the unfinished operation id, or says that it ended already.
func (a *app) abandon(id string) error {
	records := runtime.OpenRecords("")

	rec, err := records.Get(id)
	if err != nil {
		return err
	}

	if rec.Status != runtime.Unfinished {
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
		Short: "Delete an operation's record",
		Long: `Delete an operation's record: its recorded model, its arguments and its log.
delete refuses an unfinished operation, which virga operation abandon gives up first.

Exit codes:
  0  the record is gone
  1  the delete failed
  2  refused with nothing changed: a usage error, an id no record has, or an
     unfinished operation`,
		Example: `  virga operation delete ` + exampleID,
		Args:    cobra.ExactArgs(1),
		RunE: a.runs(func(_ *cobra.Command, args []string) error {
			err := runtime.OpenRecords("").Delete(args[0])
			if err != nil {
				return err
			}

			a.say(operationKind, fmt.Sprintf("operation %s is deleted", args[0]))

			return nil
		}),
	}
}
