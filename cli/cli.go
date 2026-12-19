// Package cli is Virga's command tree: its commands, their formats and their help.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/lxc/incus/v7/shared/cliconfig"
	"github.com/spf13/cobra"

	"hosaka.cc/virga/env"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/runtime"
	"hosaka.cc/virga/substrate"
	"hosaka.cc/virga/topology"
)

// Config is what the command tree is built with.
type Config struct {
	Modules []module.Module

	// Topology is the topology Virga's environments are made from, its name --env's default.
	Topology *topology.Topology
}

// app is one invocation: its modules, its flags and the run its command started.
type app struct {
	modules  []module.Module // in module order
	topology *topology.Topology
	stdout   io.Writer

	cluster string
	env     string
	format  format

	parsed bool         // cobra parsed the command line, and the command's own code ran
	run    *runtime.Run // nil until the command starts one
}

// refusal is an error that refused a command before it changed anything.
type refusal struct {
	error
}

// Run runs one command and returns its exit code.
func Run(ctx context.Context, c Config, args []string, stdout, stderr io.Writer) int {
	modules, err := module.Order(c.Modules)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "Error: %v\n", err)

		return 2
	}

	a := &app{modules: modules, topology: c.Topology, stdout: stdout, format: formatTable}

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

	// Every error cobra returns before a command's own code runs is a usage error.
	if !a.parsed {
		_, _ = fmt.Fprintf(stderr, "Error: %v. %s --help shows its usage\n", err, cmd.CommandPath())

		return 2
	}

	_, _ = fmt.Fprintf(stderr, "Error: %v\n", err)

	if a.run != nil {
		_, _ = fmt.Fprintf(stderr, "log: %s\n", filepath.Join(a.run.Dir, "log"))
	}

	return exitCode(err)
}

// exitCode is 2 for an error that refused the command before it changed anything, else 1.
func exitCode(err error) int {
	var r refusal

	switch {
	case errors.As(err, &r), errors.Is(err, substrate.ErrNoRemote), errors.Is(err, env.ErrLocked), errors.Is(err, env.ErrSchema), errors.Is(err, env.ErrExists),
		errors.Is(err, env.ErrNotFound):
		return 2
	default:
		return 1
	}
}

// refusedBeforeReading is exit code 2 of a command that reads a cluster, the end of its description.
const refusedBeforeReading = `  2  refused before anything was read: a usage error, --cluster with --env,
     a remote Virga can't use, no virga remote, or an environment that doesn't
     exist or is of another schema`

func (a *app) root() *cobra.Command {
	root := &cobra.Command{
		Use:   "virga",
		Short: "Run routine operations on Incus and IncusOS clusters and test them on a virtual copy",
		Long: `Virga runs routine operations on Incus and IncusOS clusters and tests them on a virtual copy.

A command reaches a real cluster only when --cluster names its Incus remote, and never
through the Incus client's default remote. Without --cluster it works on the environment
--env names, a virtual cluster on the Incus server of the virga remote.

Exit codes:
  0  done
  1  failed
  2  refused with nothing changed`,
		Example: `  virga status
  virga status --cluster home --format json`,
		SilenceUsage:      true,
		SilenceErrors:     true,
		CompletionOptions: cobra.CompletionOptions{HiddenDefaultCmd: true},
	}

	flags := root.PersistentFlags()
	flags.StringVar(&a.cluster, "cluster", "", "the Incus remote of the real cluster to work on")
	flags.StringVar(&a.env, "env", a.topology.Name, "the environment to work on")
	flags.Var(&a.format, "format", "the output's format, one of "+strings.Join(formats, ", "))

	root.AddCommand(a.statusCommand(), a.modelCommand(), a.envCommand(), a.releaseCommand())

	return root
}

// takesNoTarget hides the root's --cluster and --env from the group's commands, and refuses them with why.
func takesNoTarget(group *cobra.Command, why string) {
	names := []string{"cluster", "env"}

	// A group's persistent flag shadows the root's of the same name in the group's commands.
	for _, name := range names {
		group.PersistentFlags().String(name, "", "")
		_ = group.PersistentFlags().MarkHidden(name)
	}

	group.PersistentPreRunE = func(cmd *cobra.Command, _ []string) error {
		for _, name := range names {
			if cmd.Flags().Changed(name) {
				return fmt.Errorf("%s takes no --%s. %s", cmd.CommandPath(), name, why)
			}
		}

		return nil
	}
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

// start starts a run on the cluster the flags name.
func (a *app) start(cmd *cobra.Command) (*runtime.Run, *module.Target, error) {
	if !cmd.Flags().Changed("cluster") {
		return a.startEnv()
	}

	target, err := a.remoteTarget(cmd)
	if err != nil {
		return nil, nil, err
	}

	r, err := a.startRun(target, nil)
	if err != nil {
		return nil, nil, err
	}

	return r, target, nil
}

// startEnv starts a run on --env's environment, whose diagnosis reads its machines, with the host's trace in the run's log.
func (a *app) startEnv() (*runtime.Run, *module.Target, error) {
	h, err := substrate.Connect()
	if err != nil {
		return nil, nil, err
	}

	e, err := env.Open(h, a.env)
	if err != nil {
		return nil, nil, err
	}

	target := runtime.ForEnv(e)

	r, err := a.startRun(target, func(node string) runtime.Machine { return e.Machine(node) })
	if err != nil {
		return nil, nil, err
	}

	err = trace(h, r)
	if err != nil {
		return nil, nil, err
	}

	return r, target, nil
}

// startRun starts the invocation's run, on target unless it's nil, with its events in JSON when --format is json.
func (a *app) startRun(target *module.Target, machine func(node string) runtime.Machine) (*runtime.Run, error) {
	var err error

	a.run, err = runtime.Start(runtime.Options{
		Out:     a.stdout,
		JSON:    a.format == formatJSON,
		Target:  target,
		Modules: a.modules,
		Machine: machine,
	})

	return a.run, err
}

// say prints one of the command's lines as a run does, through its run when it started one so the run's log has the line too.
func (a *app) say(kind, text string) {
	if a.run != nil {
		a.run.Say(kind, text)

		return
	}

	runtime.Say(a.stdout, a.format == formatJSON, kind, text)
}

// remoteTarget is the real cluster behind --cluster's remote.
func (a *app) remoteTarget(cmd *cobra.Command) (*module.Target, error) {
	if cmd.Flags().Changed("env") {
		return nil, refusal{errors.New("--cluster names a real cluster and --env an environment. Give one of them")}
	}

	conf, err := cliconfig.LoadConfig("")
	if err != nil {
		return nil, err
	}

	target, err := runtime.ForRemote(conf, a.cluster)
	if err != nil {
		return nil, refusal{err}
	}

	return target, nil
}

// trace sends the requests, agent commands and console reads of the host to the run's log.
func trace(h *substrate.Host, r *runtime.Run) error {
	return h.SetTrace(substrate.Trace{Wrap: r.Transport, Note: r.Log})
}

// argOr is the command's optional argument, fallback when it isn't given.
func argOr(args []string, fallback string) string {
	if len(args) == 0 {
		return fallback
	}

	return args[0]
}
