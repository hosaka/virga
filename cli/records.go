package cli

import (
	"encoding/json"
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
		Short: "List, show, resume, abandon and delete the records of operations",
		Long: `List, show, resume, abandon and delete the records of operations.

Every run of an operation writes a record in <state>/virga/operations/<id>, <state>
being $XDG_STATE_HOME or else ~/.local/state: the model observed at its start, the
arguments of each run, and a log of every gate, step, wait and postcondition with its
outcome.
An operation is unfinished from its first step until it is done or abandoned, and a
cluster has at most one unfinished operation. A record names its cluster, so the
operation commands take no --cluster and no --env.

Exit codes:
  0  done
  2  a usage error`,
		Example: `  virga operation list
  virga operation log ` + exampleID + `
  virga operation resume ` + exampleID + ` --yes`,
		Args: cobra.NoArgs,
		RunE: help,
	}

	takesNoTarget(group, namesItsCluster)
	group.AddCommand(a.operationListCommand(), a.operationShowCommand(), a.operationLogCommand(), a.operationResumeCommand(),
		a.operationAbandonCommand(), a.operationDeleteCommand())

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
--dry-run, --yes and --format. It works on the cluster the record names: the
environment by its name, the real cluster by its remote.

Exit codes:
  0  done
  1  failed, and left unfinished for virga operation resume
  2  refused with nothing changed: a usage error, an id no record has, an operation
     that is done or abandoned, one a process is still running, one of another
     cluster, or one of an operation or module this binary lacks`,
		Example: `  virga operation resume ` + exampleID + `
  virga operation resume ` + exampleID + ` --dry-run
  virga operation resume ` + exampleID + ` --yes --format json`,
		DisableFlagParsing: true,
		RunE:               a.runs(a.resume),
	}

	// Only for the help: resume parses its flags itself, once it knows the operation's.
	addRunFlags(cmd.Flags(), new(bool), new(bool))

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

	var dryRun, yes bool

	flags := pflag.NewFlagSet(cmd.CommandPath(), pflag.ContinueOnError)
	addArgFlags(flags, d.Args())
	addRunFlags(flags, &dryRun, &yes)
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

	intent, err := d.Parse(lastArgs(rec), values(flags, d.Args(), nil))
	if err != nil {
		return usage{fmt.Errorf("operation %s, %s: %w", id, rec.Operation, err)}
	}

	r, _, e, err := a.startRecorded(rec)
	if err != nil {
		return err
	}

	return a.operate(cmd, r, e, runtime.Request{Name: rec.Operation, Intent: intent, DryRun: dryRun, Yes: yes, Resume: id})
}

// lastArgs are the arguments of the record's last run, nil when it has none.
func lastArgs(rec runtime.Record) json.RawMessage {
	if len(rec.Args) == 0 {
		return nil
	}

	return rec.Args[len(rec.Args)-1]
}

// startRecorded starts a run on the cluster the record names, the environment by its name or the real cluster by its remote.
func (a *app) startRecorded(rec runtime.Record) (*runtime.Run, *module.Target, *env.Env, error) {
	if rec.Virtual {
		return a.startEnv(rec.Target)
	}

	return a.startRemote(rec.Target)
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
