// Package cli is Virga's command tree: its commands, their formats and their help.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/fatih/color"
	"github.com/lxc/incus/v7/shared/cliconfig"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/install"
	"hosaka.cc/virga/internal/layerkey"
	"hosaka.cc/virga/internal/layerset"
	"hosaka.cc/virga/internal/substrate"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/seam"
	"hosaka.cc/virga/topology"
)

// Config is what the command tree is built with.
type Config struct {
	Modules []module.Module

	// Topology is the topology Virga's environments are made from, its name --env's default.
	Topology *topology.Topology

	// Layers are the layers above the engine's the binary knows, which env create --layer and env rebuild name.
	Layers []layer.Layer

	// Seam is the seam manifest of the repository, nil for a setup whose modules don't work on it.
	Seam *seam.Manifest

	// Dir is the adapter's directory, where a command spec's relative path is from, "" for the working directory.
	Dir string

	// Code hashes the code that builds a layer, nil for layerkey.NewHasher(Dir).
	Code layerkey.Coder

	// Confirm asks a yes-or-no question at the terminal. nil when stdin isn't one.
	Confirm func(prompt string) (bool, error)

	// Password asks for the password of a client key's file at the terminal. nil when stdin isn't one.
	Password func(file string) (string, error)

	// Import reads the topology of a running cluster for virga init --cluster. nil in a binary that can't.
	Import func(ctx context.Context, in ImportInput) (Imported, error)
}

// app is one invocation: its modules, its flags and the run its command started.
type app struct {
	modules  []module.Module    // in module order
	topology *topology.Topology // with no node's hardware
	given    *topology.Topology // as Config gave it, hardware and all
	layers   []layer.Layer
	seam     *seam.Manifest
	dir      string         // Config.Dir
	code     layerkey.Coder // nil until a command keys a layer, unless Config gave one
	confirm  func(prompt string) (bool, error)
	password func(file string) (string, error)
	imports  func(ctx context.Context, in ImportInput) (Imported, error)
	stdout   io.Writer
	detaches bool // the run is handed to a detached process, which has no terminal

	cluster string
	env     string
	format  format

	parsed bool        // cobra parsed the command line, and the command's own code ran
	run    *engine.Run // nil until the command starts one
}

// refusal is an error that refused a command before it changed anything.
type refusal struct {
	error
}

// usage is a usage error a command's own code found, which cobra's parsing couldn't.
type usage struct {
	error
}

// errDoesntHold is a check that doesn't hold, which its command printed on stdout already.
var errDoesntHold = errors.New("the check doesn't hold")

// childExit is the exit code of a process a command ran in its own place, which the command exits with.
type childExit struct {
	code int
}

func (c childExit) Error() string {
	return fmt.Sprintf("exit status %d", c.code)
}

// Run runs one command and returns its exit code.
func Run(ctx context.Context, c Config, args []string, stdout, stderr io.Writer) int {
	modules, err := module.Order(c.Modules)
	if err == nil {
		err = checkNouns(modules)
	}

	if err == nil {
		err = c.Topology.CheckModules(names(modules))
	}

	if err == nil {
		err = layerset.Check(c.Layers, modules)
	}

	if err == nil {
		err = engine.CheckSeam(c.Seam, modules)
	}

	if err != nil {
		_, _ = fmt.Fprintf(stderr, "Error: %v\n", err)

		return 2
	}

	// Only what reads app.given sees a node's hardware, which may hold secrets.
	given := c.Topology
	c.Topology = given.WithoutHardware()

	a := &app{modules: modules, topology: c.Topology, given: given, layers: c.Layers, seam: c.Seam, dir: c.Dir, code: c.Code, confirm: c.Confirm, password: c.Password, imports: c.Import, stdout: stdout, format: formatTable}

	root := a.root()
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)

	cmd, err := root.ExecuteContextC(ctx)
	if a.run != nil {
		err = errors.Join(err, a.run.Close())
	}

	if err == nil {
		return 0
	}

	var u usage

	// Every error cobra returns before a command's own code runs is a usage error.
	if !a.parsed || errors.As(err, &u) {
		_, _ = fmt.Fprintf(stderr, "Error: %s%s --help shows its usage\n", usageText(err), cmd.CommandPath())

		return 2
	}

	if errors.Is(err, errDoesntHold) {
		return 1
	}

	var child childExit
	if errors.As(err, &child) {
		return child.code
	}

	_, _ = fmt.Fprintf(stderr, "Error: %s\n", errorText(err))

	if a.run != nil {
		_, _ = fmt.Fprintf(stderr, "log: %s\n", filepath.Join(a.run.Dir, "log"))
	}

	return exitCode(err)
}

// exitCode is 3 for an operation a wait's timeout found still running, 2 for an error that refused the command before it changed anything, else 1.
func exitCode(err error) int {
	var (
		r refusal
		i ImportRefusal
	)

	switch {
	case errors.Is(err, engine.ErrRunning):
		return 3
	case errors.As(err, &r), errors.As(err, &i), errors.Is(err, substrate.ErrNoRemote), errors.Is(err, env.ErrLocked), errors.Is(err, env.ErrSchema), errors.Is(err, env.ErrExists),
		errors.Is(err, env.ErrNotFound), errors.Is(err, env.ErrNotWaiting), errors.Is(err, engine.ErrRefused), errors.Is(err, engine.ErrNoRecord), errors.Is(err, op.ErrRefused),
		errors.Is(err, install.ErrReleasesDiffer):
		return 2
	default:
		return 1
	}
}

// usageText is a usage error's text up to its hint, which follows a text of several lines, as cobra's suggestions are, after an empty line.
func usageText(err error) string {
	text := strings.TrimSpace(err.Error())
	if strings.Contains(text, "\n") {
		return text + "\n\n"
	}

	return text + ". "
}

// errorText is the error's text on one line, unless it is laid out around a command to copy or has a reason on each line.
func errorText(err error) string {
	var r ImportRefusal
	if errors.Is(err, substrate.ErrNoRemote) || errors.As(err, &r) {
		return err.Error()
	}

	return oneLine(err)
}

// oneLine is the error's text with its line breaks as commas, as a run prints an event.
func oneLine(err error) string {
	return strings.ReplaceAll(err.Error(), "\n", ", ")
}

// refusedBeforeReading is exit code 2 of a command that reads a cluster, the end of its description.
const refusedBeforeReading = `  2  refused before anything was read: a usage error, --cluster together with --env,
     a remote that Virga can't use, no remote named virga, or an environment that
     doesn't exist or that this version of Virga can't read`

func (a *app) root() *cobra.Command {
	root := &cobra.Command{
		Use:   "virga",
		Short: "Run routine operations on Incus and IncusOS clusters and test them on a virtual copy",
		Long: `Virga runs routine operations on Incus and IncusOS clusters, and tests them on a virtual
copy of the cluster.

Without --cluster, a command works on an environment. That is a virtual cluster that
Virga builds for tests, on the Incus server that your Incus client has as the remote
virga. --env names another one than the default.

A command works on a real cluster only if you name the Incus remote of that cluster with
--cluster. Virga never uses the default remote of your Incus client. Before Virga
changes a real cluster, it prints what it will do and asks you to confirm.

The topology describes the cluster: its nodes, their drives and the settings of each
module. It is the file virga/topology.yaml in your repository. Without a virga/
directory, Virga uses a topology of its own, with three nodes.

A module is the part of Virga for one kind of work, such as linstor for LINSTOR. The
file virga/main.go says which ones Virga loads.

Exit codes:
  0  done
  1  failed
  2  refused with nothing changed
  3  only from virga operation wait: the operation still ran when the timeout passed`,
		Example: `  virga status
  virga status --cluster home --format json`,
		SilenceUsage:      true,
		SilenceErrors:     true,
		CompletionOptions: cobra.CompletionOptions{HiddenDefaultCmd: true},
	}

	root.Version = strings.TrimPrefix(version(), "v")
	root.SetVersionTemplate("{{.Version}}\n")
	root.SetUsageTemplate(usageTemplate())

	// The root's alone, since a persistent one would be ignored by an operation, which then runs.
	root.Flags().Bool("version", false, "print the version of Virga that runs")

	flags := root.PersistentFlags()
	flags.StringVar(&a.cluster, "cluster", "", "work on the real cluster that has this Incus remote")
	flags.StringVar(&a.env, "env", a.topology.Name, "work on this environment")
	flags.Var(&a.format, "format", "the format of the output, one of "+strings.Join(formats, ", "))

	root.AddCommand(a.statusCommand(), a.modelCommand(), a.envCommand(), a.releaseCommand(), a.recordsCommand(), a.initCommand(), a.testCommand(), a.manpageCommand())

	for _, m := range a.modules {
		_, hasStatus := statusOf(m)
		if !hasStatus && len(operationsOf(m)) == 0 && len(module.ChecksOf(m)) == 0 && len(localsOf(m)) == 0 {
			continue
		}

		if !root.ContainsGroup(modulesGroup) {
			root.AddGroup(&cobra.Group{ID: modulesGroup, Title: heading("Modules:")})
		}

		root.AddCommand(a.moduleCommand(m))
	}

	return root
}

// targetFlags are the root's flags that name the cluster a command works on.
var targetFlags = []string{"cluster", "env"}

// takesNoTarget hides the root's --cluster and --env from parent and the commands under it, and refuses them with why.
func takesNoTarget(parent *cobra.Command, why string) {
	takesNo(parent, why, targetFlags...)
}

// takesNo hides the root's flags of these names from parent and the commands under it, and refuses them with why.
func takesNo(parent *cobra.Command, why string, names ...string) {
	// A persistent flag shadows the root's of the same name in the command and those under it.
	hideFlags(parent.PersistentFlags(), names...)

	parent.PersistentPreRunE = func(cmd *cobra.Command, _ []string) error {
		return refuseFlags(cmd.Flags(), cmd.CommandPath(), why, names...)
	}
}

// hideFlags adds flags of these names to flags, hidden, for refuseFlags.
func hideFlags(flags *pflag.FlagSet, names ...string) {
	for _, name := range names {
		flags.String(name, "", "")
		_ = flags.MarkHidden(name)
	}
}

// refuseFlags refuses the flags of these names when they were set, with why.
func refuseFlags(flags *pflag.FlagSet, command, why string, names ...string) error {
	for _, name := range names {
		if flags.Changed(name) {
			return fmt.Errorf("%s takes no --%s. %s", command, name, why)
		}
	}

	return nil
}

// runs is fn as a command's RunE, noting that the command line parsed.
func (a *app) runs(fn func(cmd *cobra.Command, args []string) error) func(cmd *cobra.Command, args []string) error {
	return func(cmd *cobra.Command, args []string) error {
		a.parsed = true

		return fn(cmd, args)
	}
}

// help is the RunE of a command that only groups others, so an argument it doesn't know is a usage error.
func help(cmd *cobra.Command, _ []string) error {
	return cmd.Help()
}

// start starts a run on the cluster the flags name, and is its environment when it's one. forms is startRemote's.
func (a *app) start(cmd *cobra.Command, forms bool) (*engine.Run, *module.Target, *env.Env, error) {
	if !cmd.Flags().Changed("cluster") {
		r, target, e, err := a.startEnv(a.env)
		if errors.Is(err, substrate.ErrNoRemote) {
			err = fmt.Errorf("%w\n\nA real cluster needs no such remote. --cluster <remote> names its own", err)
		}

		return r, target, e, err
	}

	if cmd.Flags().Changed("env") {
		return nil, nil, nil, refusal{errors.New("--cluster names a real cluster and --env an environment. Give one of them")}
	}

	return a.startRemote(a.cluster, forms)
}

// startEnv starts a run on the environment name, whose diagnosis reads its machines, with the host's trace in the run's log.
func (a *app) startEnv(name string) (*engine.Run, *module.Target, *env.Env, error) {
	h, err := substrate.Connect()
	if err != nil {
		return nil, nil, nil, err
	}

	e, err := env.Open(h, name)
	if err != nil {
		return nil, nil, nil, err
	}

	target, facts := engine.ForEnv(e), engine.FactsOf(e)

	r, err := a.startRun(engine.Options{Target: target, Facts: &facts, Machine: func(node string) engine.Machine { return e.Machine(node) }})
	if err != nil {
		return nil, nil, nil, err
	}

	err = trace(h, r)
	if err != nil {
		return nil, nil, nil, err
	}

	return r, target, e, nil
}

// startRemote starts a run on the real cluster behind the Incus remote. An operation that forms its cluster starts on the topology's nodes when the client has no such remote.
func (a *app) startRemote(remote string, forms bool) (*engine.Run, *module.Target, *env.Env, error) {
	conf, err := a.clientConfig()
	if err != nil {
		return nil, nil, nil, err
	}

	_, known := conf.Remotes[remote]
	if forms && !known {
		return a.startReal(engine.ForTopology(conf, remote, a.topology))
	}

	return a.startReal(engine.ForRemote(conf, remote, a.topology))
}

// startUnremoted starts a run on the topology's nodes as the real cluster name, whether or not the Incus client has a remote of that name.
func (a *app) startUnremoted(name string) (*engine.Run, *module.Target, *env.Env, error) {
	conf, err := a.clientConfig()
	if err != nil {
		return nil, nil, nil, err
	}

	return a.startReal(engine.ForTopology(conf, name, a.topology))
}

// clientConfig is the Incus client's configuration, which asks for a key's password as the command does.
func (a *app) clientConfig() (*cliconfig.Config, error) {
	conf, err := cliconfig.LoadConfig("")
	if err != nil {
		return nil, err
	}

	conf.PromptPassword = a.askPassword

	return conf, nil
}

// clientCertificate is the certificate the Incus client presents to the remote, as engine.ClientCertificate.
func (a *app) clientCertificate(remote string) (string, error) {
	conf, err := a.clientConfig()
	if err != nil {
		return "", err
	}

	return engine.ClientCertificate(conf, remote)
}

// startReal starts a run on a real cluster's target, and refuses the command when making the target failed with err.
func (a *app) startReal(target *module.Target, err error) (*engine.Run, *module.Target, *env.Env, error) {
	if err != nil {
		return nil, nil, nil, refusal{err}
	}

	r, err := a.startRun(engine.Options{Target: target})
	if err != nil {
		return nil, nil, nil, err
	}

	return r, target, nil, nil
}

// askPassword asks for the password of a client key's file, and is an error that says how to get asked when there's no terminal to ask at.
func (a *app) askPassword(file string) (string, error) {
	switch {
	case a.detaches:
		return "", fmt.Errorf("a detached run can't ask for the password of %s. Run it without --detach", file)
	case a.password == nil:
		return "", fmt.Errorf("stdin isn't a terminal to ask for the password of %s at. Run it at one", file)
	default:
		return a.password(file)
	}
}

// startRun starts the invocation's run on the target of o, none when it has none, with its events in JSON when --format is json.
func (a *app) startRun(o engine.Options) (*engine.Run, error) {
	o.Out, o.JSON, o.Color = a.stdout, a.format == formatJSON, !color.NoColor
	o.Modules, o.Seam, o.Dir = a.modules, a.seam, a.dir

	var err error

	a.run, err = engine.Start(o)

	return a.run, err
}

// say prints one of the command's lines as a run does, through its run when it started one so the run's log has the line too.
func (a *app) say(kind, text string) {
	if a.run != nil {
		a.run.Say(kind, text)

		return
	}

	engine.Say(a.stdout, a.format == formatJSON, kind, text)
}

// trace sends the requests, agent commands and console reads of the host to the run's log.
func trace(h *substrate.Host, r *engine.Run) error {
	return h.SetTrace(substrate.Trace{Wrap: r.Transport, Note: r.Log})
}

// names are the modules' names.
func names(modules []module.Module) []string {
	list := make([]string, 0, len(modules))
	for _, m := range modules {
		list = append(list, m.Name())
	}

	return list
}

// argOr is the command's optional argument, fallback when it isn't given.
func argOr(args []string, fallback string) string {
	if len(args) == 0 {
		return fallback
	}

	return args[0]
}
