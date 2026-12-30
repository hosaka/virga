package cli

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/release"
)

// ownNouns are Virga's own commands, which no module may be named as.
var ownNouns = []string{"status", "model", "env", "release", "operation", "init", "test", "help", "completion"}

// operationExitCodes are the exit codes of every operation, the end of its description.
const operationExitCodes = `Exit codes:
  0  done, or started in the background with --detach
  1  failed, and unfinished. virga operation resume goes on with it
  2  refused with nothing changed`

// commandExitCodes are the exit codes of an operation an external command carries out, which leaves no record.
const commandExitCodes = `Exit codes:
  0  done
  1  failed: the external command failed, or the result isn't as it must be
  2  refused with nothing changed, by Virga or by the exit code 2 of the command`

// localExitCodes are the exit codes of every local command, the end of its description.
const localExitCodes = `Exit codes:
  0  done
  1  failed
  2  refused with nothing changed`

// checkNouns refuses a module named as one of Virga's own commands, and one with two of a status, an operation, a check and a local command of one name.
func checkNouns(modules []module.Module) error {
	for _, m := range modules {
		if slices.Contains(ownNouns, m.Name()) {
			return fmt.Errorf("module %s is named as Virga's own command virga %s. Give the module another name", m.Name(), m.Name())
		}

		err := checkStatusName(m)
		if err != nil {
			return err
		}

		for _, d := range operationsOf(m) {
			if hasCheck(m, d.Name()) {
				return sameName(m, "an operation and a check", d.Name())
			}
		}

		for _, l := range localsOf(m) {
			if hasCheck(m, l.Name) {
				return sameName(m, "a check and a local command", l.Name)
			}

			if slices.ContainsFunc(operationsOf(m), func(d op.Definition) bool { return d.Name() == l.Name }) {
				return sameName(m, "an operation and a local command", l.Name)
			}
		}
	}

	return nil
}

// checkStatusName refuses m when it has a status and another command named status.
func checkStatusName(m module.Module) error {
	_, ok := statusOf(m)
	if !ok {
		return nil
	}

	var other string

	switch {
	case hasCheck(m, statusName):
		other = "a check"
	case slices.ContainsFunc(operationsOf(m), func(d op.Definition) bool { return d.Name() == statusName }):
		other = "an operation"
	case slices.ContainsFunc(localsOf(m), func(l op.Local) bool { return l.Name == statusName }):
		other = "a local command"
	default:
		return nil
	}

	return fmt.Errorf("the %s module has a status and %s named status, and virga %s status can be only one of them", m.Name(), other, m.Name())
}

// hasCheck is whether m has a check whose command is name.
func hasCheck(m module.Module, name string) bool {
	return slices.ContainsFunc(module.ChecksOf(m), func(check model.NamedCheck) bool { return checkName(m, check) == name })
}

// sameName is the refusal of m for having both, two kinds of command, under one name.
func sameName(m module.Module, both, name string) error {
	return fmt.Errorf("module %s has %s named %s, and virga %s %s can't be both", m.Name(), both, name, m.Name(), name)
}

// operationsOf are the operations m owns, none when it owns none.
func operationsOf(m module.Module) []op.Definition {
	owner, ok := m.(op.Owner)
	if !ok {
		return nil
	}

	return owner.Operations()
}

// localsOf are the local commands m has, none when it has none.
func localsOf(m module.Module) []op.Local {
	owner, ok := m.(op.LocalOwner)
	if !ok {
		return nil
	}

	return owner.Locals()
}

// checkName is the check's command, its name without the module's prefix.
func checkName(m module.Module, check model.NamedCheck) string {
	return strings.TrimPrefix(check.Name, m.Name()+".")
}

// planFirst says what every operation does before it changes anything.
const planFirst = `Virga prints a plan before it changes anything. The plan has conditions that must be
true first, called gates. If one of them isn't, the command is refused and nothing
changes. Before Virga changes a real cluster, it asks you to confirm, unless you give
--yes. With --dry-run Virga prints the plan and stops there.`

// aboutOperations says what an operation does, in the help of a module that has one.
const aboutOperations = `An operation changes the cluster. Virga prints a plan before it changes anything. The
plan has three parts:
  - the gates, the conditions that must be true before anything changes. If one isn't,
    the command is refused
  - the steps, and what Virga waits for between them
  - the postconditions, the conditions that must be true after the last step

With --dry-run Virga prints the plan and stops there. With --detach the operation goes
on in the background.`

// aboutChecks says what a check does, in the help of a module that has one.
const aboutChecks = `A check reads the cluster once, changes nothing, and says whether the cluster passes.`

// aboutLocalCommands says what a local command does, in the help of a module that has one.
const aboutLocalCommands = `A local command works on this machine only. It reaches no cluster and has no plan.`

// aboutStatus says what a module's status does, in the help of a module that has one.
const aboutStatus = `A status reads the cluster once, changes nothing, and shows more about the module's part
of it than virga status does.`

// contents names the kinds of command m's group holds, at least one, and says what each of them does.
func contents(m module.Module) (kinds, about string) {
	var names, says []string

	if len(operationsOf(m)) > 0 {
		names, says = append(names, "operations"), append(says, aboutOperations)
	}

	if len(module.ChecksOf(m)) > 0 {
		names, says = append(names, "checks"), append(says, aboutChecks)
	}

	if len(localsOf(m)) > 0 {
		names, says = append(names, "local commands"), append(says, aboutLocalCommands)
	}

	_, ok := statusOf(m)
	if ok {
		names, says = append(names, "a status"), append(says, aboutStatus)
	}

	last := len(names) - 1

	kinds = names[last]
	if last > 0 {
		kinds = strings.Join(names[:last], ", ") + " and " + kinds
	}

	return strings.ToUpper(kinds[:1]) + kinds[1:], strings.Join(says, "\n\n")
}

func (a *app) moduleCommand(m module.Module) *cobra.Command {
	var examples []string

	for _, d := range operationsOf(m) {
		examples = append(examples, d.Examples()...)
	}

	for _, check := range module.ChecksOf(m) {
		examples = append(examples, "virga "+m.Name()+" "+checkName(m, check))
	}

	for _, l := range localsOf(m) {
		examples = append(examples, l.Examples...)
	}

	status, hasStatus := statusOf(m)
	if hasStatus {
		examples = append(examples, "virga "+m.Name()+" status")
	}

	kinds, about := contents(m)

	group := &cobra.Command{
		Use:     m.Name(),
		GroupID: modulesGroup,
		Short:   kinds + " of the " + m.Name() + " module",
		Long: kinds + ` of the ` + m.Name() + ` module.

` + about + `

Exit codes:
  0  done
  2  a usage error`,
		Example: indent(examples),
		Args:    cobra.NoArgs,
		RunE:    help,
	}

	for _, d := range operationsOf(m) {
		group.AddCommand(a.operationCommand(m, d))
	}

	for _, check := range module.ChecksOf(m) {
		group.AddCommand(a.checkCommand(m, check))
	}

	for _, l := range localsOf(m) {
		group.AddCommand(a.localCommand(l))
	}

	if hasStatus {
		group.AddCommand(a.moduleStatusCommand(m, status))
	}

	return group
}

func (a *app) localCommand(l op.Local) *cobra.Command {
	cmd := &cobra.Command{
		Use:     use(l.Name, l.Args),
		Short:   l.Summary,
		Long:    l.Description + "\n\n" + positionalsHelp(l.Args) + localExitCodes,
		Example: indent(l.Examples),
		Args:    positionals(l.Args),
		RunE: a.runs(func(cmd *cobra.Command, args []string) error {
			given := values(cmd.Flags(), l.Args, args)

			for _, arg := range positionalsOf(l.Args) {
				if strings.Join(given[arg.Name], "") == "" {
					return usage{fmt.Errorf("argument %s is missing", arg.Name)}
				}
			}

			seeds := func(node string) module.Seeds { return module.SeedsOf(a.modules, a.given, node) }

			return l.Run(cmd.Context(), op.LocalInput{Topology: a.given, Store: (*release.Store)(store()), Seeds: seeds, ClientCertificate: a.clientCertificate, Out: a.stdout}, given)
		}),
	}

	takesNoTarget(cmd, "It reaches no cluster")
	addArgFlags(cmd.Flags(), l.Args)

	return cmd
}

func (a *app) operationCommand(owner module.Module, d op.Definition) *cobra.Command {
	var run runFlags

	cmd := &cobra.Command{
		Use:     use(d.Name(), d.Args()),
		Short:   d.Summary(),
		Long:    a.operationHelp(owner, d),
		Example: indent(d.Examples()),
		Args:    positionals(d.Args()),
		RunE: a.runs(func(cmd *cobra.Command, args []string) error {
			err := run.check()
			if err != nil {
				return err
			}

			intent, err := d.Parse(nil, values(cmd.Flags(), d.Args(), args))
			if err != nil {
				return usage{err}
			}

			a.detaches = run.detach

			r, _, e, err := a.start(cmd, d.Forms())
			if err != nil {
				return err
			}

			return a.operate(cmd, r, e, engine.Request{Name: owner.Name() + "." + d.Name(), Intent: intent, DryRun: run.dryRun, Yes: run.yes}, run.detach)
		}),
	}

	addArgFlags(cmd.Flags(), d.Args())
	addRunFlags(cmd.Flags(), &run)

	return cmd
}

// operate runs q on r's cluster, recording on the environment e that q changes it and holding e's lock unless q is a dry run, and releasing it when q returns. With detach it hands the record over to a process of its own once the lock is released.
func (a *app) operate(cmd *cobra.Command, r *engine.Run, e *env.Env, q engine.Request, detach bool) error {
	q.Confirm = a.confirm

	var id string
	if detach {
		q.Detach = func(detached string) { id = detached }
	}

	if e != nil {
		q.Begins = func(again bool) error { return usedByOperation(e, q.Name, again) }
	}

	operate := func() error { return r.Operate(cmd.Context(), q) }

	var err error
	if e == nil || q.DryRun {
		err = operate()
	} else {
		err = a.locked(cmd, e, operate)
	}

	if err != nil || id == "" {
		return err
	}

	return a.handOver(cmd, id)
}

// usedByOperation records on the environment e that a person's operation, cluster.bootstrap for one, changes its cluster. One that goes on again with what a test began leaves the cluster the test's.
func usedByOperation(e *env.Env, operation string, again bool) error {
	if again {
		use, err := e.Use()
		if err != nil || use != nil && use.Test {
			return err
		}
	}

	return usedByHand(e, "virga "+strings.Replace(operation, ".", " ", 1))
}

// use is the command's name, then each of its positionals.
func use(name string, args []op.Arg) string {
	parts := []string{name}
	for _, arg := range positionalsOf(args) {
		parts = append(parts, placeholder(arg))
	}

	return strings.Join(parts, " ")
}

// positionalsOf are the positionals among args, in order.
func positionalsOf(args []op.Arg) []op.Arg {
	var list []op.Arg

	for _, arg := range args {
		if arg.Positional {
			list = append(list, arg)
		}
	}

	return list
}

// positionalsHelp is the help's section on the positionals among args, empty when there is none.
func positionalsHelp(args []op.Arg) string {
	positional := positionalsOf(args)
	if len(positional) == 0 {
		return ""
	}

	width := 0
	for _, arg := range positional {
		width = max(width, len(placeholder(arg)))
	}

	var text strings.Builder

	text.WriteString("Arguments:\n")

	for _, arg := range positional {
		fmt.Fprintf(&text, "  %-*s  %s\n", width, placeholder(arg), arg.Help)
	}

	text.WriteString("\n")

	return text.String()
}

// placeholder is a positional as its usage shows it, <name>, or <name>... for a list.
func placeholder(arg op.Arg) string {
	if arg.List {
		return "<" + arg.Name + ">..."
	}

	return "<" + arg.Name + ">"
}

// operationHelp is the operation's description, the external command that carries it out, its positionals, the other loaded modules that take part in it and its exit codes.
func (a *app) operationHelp(owner module.Module, d op.Definition) string {
	var text strings.Builder

	text.WriteString(d.Description() + "\n\n" + planFirst + "\n\n")

	if d.Command() != "" {
		text.WriteString("The external command " + d.Command() + " carries this operation out.\nIt gets the arguments as JSON on stdin. Virga checks the result.\n\n")
	}

	text.WriteString(positionalsHelp(d.Args()))

	var taking []string

	for _, m := range op.TakingPart(a.modules, d) {
		if m.Name() != owner.Name() {
			taking = append(taking, m.Name())
		}
	}

	if len(taking) == 0 {
		text.WriteString("No other module takes part.\n\n")
	} else {
		text.WriteString("Modules that take part: " + strings.Join(taking, ", ") + "\n\n")
	}

	if d.Command() != "" {
		text.WriteString(commandExitCodes)
	} else {
		text.WriteString(operationExitCodes)
	}

	return text.String()
}

// positionals refuses more arguments than the operation's positionals take. Parse names one that is missing.
func positionals(args []op.Arg) cobra.PositionalArgs {
	n := 0

	for _, arg := range args {
		switch {
		case arg.Positional && arg.List:
			return cobra.ArbitraryArgs
		case arg.Positional:
			n++
		}
	}

	return cobra.MaximumNArgs(n)
}

// addArgFlags adds a flag per argument that isn't a positional: a bool, a list of strings or a string.
func addArgFlags(flags *pflag.FlagSet, args []op.Arg) {
	for _, arg := range args {
		if arg.Positional {
			continue
		}

		switch {
		case arg.Bool:
			flags.Bool(arg.Name, false, arg.Help)
		case arg.List:
			flags.StringArray(arg.Name, nil, arg.Help)
		default:
			flags.String(arg.Name, "", arg.Help)
		}
	}
}

// runFlags are the flags every operation has.
type runFlags struct {
	dryRun, yes, detach bool
}

// addRunFlags adds the flags every operation has, for a run that changes nothing, one that needs no confirmation and one in the background.
func addRunFlags(flags *pflag.FlagSet, f *runFlags) {
	flags.BoolVar(&f.dryRun, "dry-run", false, "print the plan, and change nothing")
	flags.BoolVar(&f.yes, "yes", false, "change a real cluster without asking you to confirm")
	flags.BoolVar(&f.detach, "detach", false, "go on in the background, and print the id for virga operation wait")
}

// check refuses --detach with --dry-run.
func (f runFlags) check() error {
	if f.detach && f.dryRun {
		return usage{errors.New("--detach runs in the background and --dry-run changes nothing. Give one of them")}
	}

	return nil
}

// values are the positionals given, in order, and the flags that were set, by argument name. A positional that isn't given is left out.
func values(flags *pflag.FlagSet, args []op.Arg, given []string) map[string][]string {
	byName := map[string][]string{}

	for _, arg := range args {
		switch {
		case arg.Positional && len(given) > 0:
			n := 1
			if arg.List {
				n = len(given)
			}

			byName[arg.Name], given = given[:n], given[n:]
		case !arg.Positional && flags.Changed(arg.Name):
			byName[arg.Name] = flagValues(flags.Lookup(arg.Name))
		}
	}

	return byName
}

// flagValues are the values a flag was given, each of a list's.
func flagValues(f *pflag.Flag) []string {
	list, ok := f.Value.(pflag.SliceValue)
	if ok {
		return list.GetSlice()
	}

	return []string{f.Value.String()}
}

func (a *app) checkCommand(m module.Module, check model.NamedCheck) *cobra.Command {
	name := checkName(m, check)
	line := "virga " + m.Name() + " " + name

	summary := cmp.Or(check.Summary, "Run the check "+check.Name)

	covers := ""
	if check.Covers != "" {
		covers = check.Covers + "\n\n"
	}

	return &cobra.Command{
		Use:   name,
		Short: summary,
		Long: summary + `.

` + covers + readsOnly(a.modules) + `

It prints "ok    ` + check.Name + `" or "fail  ` + check.Name + `: <reason>".
json and yaml print the result as a document. A check that fails prints nothing on stderr.

Exit codes:
  0  the check passes
  1  the check fails, or the cluster couldn't be read
` + refusedBeforeReading,
		Example: "  " + line + "\n  " + line + " --cluster home --format json",
		Args:    cobra.NoArgs,
		RunE: a.runs(func(cmd *cobra.Command, _ []string) error {
			return a.check(cmd, check)
		}),
	}
}

// check observes the cluster once and prints what check says of it, and is errDoesntHold when it doesn't hold.
func (a *app) check(cmd *cobra.Command, check model.NamedCheck) error {
	r, _, _, err := a.start(cmd, false)
	if err != nil {
		return err
	}

	c, err := r.Observe(cmd.Context())
	if err != nil {
		return err
	}

	res := judge(check, c)

	if a.format == formatJSON || a.format == formatYAML {
		err = render(a.stdout, a.format, nil, nil, res)
	} else {
		_, err = io.WriteString(a.stdout, checkLines([]result{res}))
	}

	switch {
	case err != nil:
		return err
	case !res.Holds:
		return errDoesntHold
	default:
		return nil
	}
}

// indent is the command lines as a command's examples.
func indent(lines []string) string {
	indented := make([]string, 0, len(lines))
	for _, line := range lines {
		indented = append(indented, "  "+line)
	}

	return strings.Join(indented, "\n")
}
