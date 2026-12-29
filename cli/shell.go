package cli

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"syscall"

	"github.com/spf13/cobra"

	"hosaka.cc/virga/env"
	"hosaka.cc/virga/fault"
	"hosaka.cc/virga/install"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/runtime"
	"hosaka.cc/virga/topology"
)

func (a *app) envShellCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "shell [name] [-- <command>...]",
		Short: "Open a shell, or run a command, whose incus reaches an environment's cluster",
		Long: `Open a local shell, or run one command, whose Incus client reaches the environment's
cluster and no other.

shell writes an Incus client configuration whose default remote is the environment's
cluster under the environment's name, beside images, the public image server, and points
INCUS_CONF at it, as an external command gets its target. A plain incus then reaches the
cluster under test, whatever INCUS_REMOTE or a system-wide configuration says. Its
address is that of a member that answers, or on nodes that aren't clustered of the first
node by name that answers. It is a shell on this machine, not inside a node.

A command after -- runs in place of the shell, which is how a script or an agent uses
shell. Without one, shell runs $SHELL, /bin/sh when it's unset, and needs a terminal on
stdin. The configuration holds the environment's client key, in a directory only you
can read, and is removed when the shell or the command ends.

A shell on an environment no test has used counts as work by hand, which virga test
doesn't replace unasked. One on what a test left doesn't count, so the next virga test
replaces what you change there.

shell takes no lock, so it opens on an environment a test holds, such as one whose test
waits on a person for virga env continue. Run virga env continue outside this shell. A
virga started inside finds no virga remote, since the configuration has only the
environment's and images.

Exit codes:
  n  the shell's or the command's own exit code, once it ran
  1  the configuration couldn't be written, or the shell or the command couldn't
     start
  2  refused before anything ran: a usage error, no -- <command> on a stdin that
     isn't a terminal, no virga remote, an environment that doesn't exist or is of
     another schema, or an interrupt before the shell or the command started`,
		Example: `  virga env shell
  virga env shell lab
  virga env shell lab -- incus cluster list lab:
  virga env shell lab -- sh -c 'incus list lab: --all-projects'`,
		Args: func(cmd *cobra.Command, args []string) error {
			return cobra.MaximumNArgs(1)(cmd, beforeDash(cmd, args))
		},
		RunE: a.runs(func(cmd *cobra.Command, args []string) error {
			names := beforeDash(cmd, args)

			return a.envShell(cmd, argOr(names, a.topology.Name), args[len(names):])
		}),
	}
}

// beforeDash are the arguments before --, every one when there's none.
func beforeDash(cmd *cobra.Command, args []string) []string {
	dash := cmd.ArgsLenAtDash()
	if dash < 0 {
		return args
	}

	return args[:dash]
}

// errInterrupted is the end of a shell whose run was interrupted before it started.
var errInterrupted = refusal{errors.New("interrupted before the shell started")}

// removeConfig removes the client configuration of a shell that ended.
var removeConfig = os.RemoveAll

// envShell runs command, or a shell when there's none, on the environment name's cluster.
func (a *app) envShell(cmd *cobra.Command, name string, command []string) error {
	// Confirm is nil when stdin isn't a terminal.
	if len(command) == 0 && a.confirm == nil {
		return refusal{fmt.Errorf("stdin isn't a terminal, and a shell would wait on it. Give the command to run after --, as virga env shell %s -- <command>", name)}
	}

	_, target, e, err := a.startEnv(name)
	if err != nil {
		return err
	}

	// The core alone, which is all the configuration needs.
	c, err := module.Observe(cmd.Context(), target, nil)
	if cmd.Context().Err() != nil {
		return errInterrupted
	}

	if err != nil {
		return err
	}

	err = usedInShell(e)
	if err != nil {
		return err
	}

	return a.shellOn(cmd, name, target, c, command)
}

// usedInShell records on the environment e that a shell opens on it. It leaves a use there is, since a shell on what a test left is for looking, and an environment another process works on, since a shell takes no lock.
func usedInShell(e *env.Env) error {
	if e.Holder != nil {
		return nil
	}

	use, err := e.Use()
	if err != nil || use != nil {
		return err
	}

	return usedByHand(e, "virga env shell")
}

// shellOn runs command, or a shell when there's none, with an Incus client configuration that reaches t, the environment name's cluster, and removes the configuration once it ends. It holds the signals for the configuration's whole life.
func (a *app) shellOn(cmd *cobra.Command, name string, t *module.Target, c *model.Cluster, command []string) (err error) {
	signals, release := holdSignals()
	defer release()

	dir, _, err := runtime.ClientConfig(cmd.Context(), t, c)
	if err == nil {
		defer func() {
			removed := removeConfig(dir)
			if removed != nil {
				err = fmt.Errorf("%s holds the client key of environment %s and is left behind: %w", dir, name, removed)
			}
		}()
	}

	// An interrupt fails ClientConfig too, so it comes before err.
	select {
	case <-cmd.Context().Done():
		return errInterrupted
	case <-signals:
		return errInterrupted
	default:
	}

	if err != nil {
		return err
	}

	if len(command) == 0 {
		a.say(envKind, "incus in this shell reaches the virtual cluster in this environment. Try incus list, and exit to leave")
		command = []string{cmp.Or(os.Getenv("SHELL"), "/bin/sh")}
	}

	return runChild(cmd, command, runtime.ClientEnv(dir), signals)
}

// runChild runs argv with environ and the command's stdin, stdout and stderr, relays the SIGTERM and SIGHUP of signals to it, and is its exit code as a childExit unless it's 0.
func runChild(cmd *cobra.Command, argv, environ []string, signals <-chan os.Signal) error {
	child := exec.Command(argv[0], argv[1:]...)
	child.Env = environ
	child.Stdin, child.Stdout, child.Stderr = cmd.InOrStdin(), cmd.OutOrStdout(), cmd.ErrOrStderr()

	err := child.Start()
	if err != nil {
		return err
	}

	done := make(chan error, 1)
	go func() { done <- child.Wait() }()

	for {
		select {
		case sig := <-signals:
			// The terminal sends SIGINT and SIGQUIT to the child itself.
			if sig == syscall.SIGTERM || sig == syscall.SIGHUP {
				_ = child.Process.Signal(sig)
			}

		case err = <-done:
			return exitOf(err)
		}
	}
}

// exitOf is a child's end as a childExit: its exit code, or 128 and the signal that killed it. nil and an error that isn't an exit stay as they are.
func exitOf(err error) error {
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return err
	}

	status, ok := exit.Sys().(syscall.WaitStatus)
	if ok && status.Signaled() {
		return childExit{code: 128 + int(status.Signal())}
	}

	return childExit{code: exit.ExitCode()}
}

func (a *app) envContinueCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "continue [name]",
		Short: "Let a test go on that waits on a person",
		Long: `Let the test go on that waits on a person in the environment.

A test that leaves an operation to a person prints the operation's runbook and waits
until continue is run. Carry the operation out, with virga env shell for a shell on the
cluster meanwhile, then run continue: the test goes on and checks the operation's
postconditions. A person at a terminal and an agent finish the pause the same way.

continue takes no lock, since the test that waits holds it. It refuses when no test
waits, so a continue run too early or twice lets no later pause pass.

Exit codes:
  0  the test that waits goes on
  1  the continue failed
  2  refused with nothing changed: a usage error, no virga remote, an environment
     that doesn't exist or is of another schema, or no test waits on it`,
		Example: `  virga env continue
  virga env continue lab`,
		Args: cobra.MaximumNArgs(1),
		RunE: a.runs(func(_ *cobra.Command, args []string) error {
			return a.envContinue(argOr(args, a.topology.Name))
		}),
	}
}

// envContinue lets the test go on that waits on a person in the environment name.
func (a *app) envContinue(name string) error {
	h, _, err := a.hostRun()
	if err != nil {
		return err
	}

	e, err := env.Open(h, name)
	if err != nil {
		return err
	}

	err = e.Continue()
	if err != nil {
		return err
	}

	a.say(envKind, fmt.Sprintf("the test that waits on environment %s goes on", name))

	return nil
}

func (a *app) envReinstallCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "reinstall <node> [name]",
		Short: "Install a node of an environment again, its data drives as they were",
		Long: `Install IncusOS again on one of the environment's nodes, with the node's data drives
as they were, and leave the node running outside any cluster.

reinstall installs the release the environment's other nodes run, so a node rebuilt
after an update is on the release of the cluster it joins, and records that release as
the environment's. It refuses while those nodes run more than one release, and with
no other node that answers it installs the release the environment is recorded at.

reinstall destroys the node's system, a member's included: the node's root disk, TPM and
firmware variables go back to the layer empty and IncusOS is installed on them as create
installs it. Its data drives keep what they hold, so the node meets its old pool when it
joins again. It is how a node a fault destroyed is rebuilt: once reinstalled the node is
no longer lost, and virga env start starts it with the others. virga cluster join <node>
joins it, with --wipe <node>:<drive> for a drive that holds its old pool.

The environment is locked while reinstall runs.

Exit codes:
  0  the node is installed and runs
  1  the install failed
  2  refused with nothing changed: a usage error, a node the environment's topology
     lacks, other nodes that run more than one release, no virga remote, or an
     environment that doesn't exist, is of another schema or is in use`,
		Example: `  virga env reinstall node-3
  virga env reinstall node-3 lab`,
		Args: cobra.RangeArgs(1, 2),
		RunE: a.runs(func(cmd *cobra.Command, args []string) error {
			return a.envReinstall(cmd, args[0], argOr(args[1:], a.topology.Name))
		}),
	}
}

// envReinstall installs the node of the environment name again with its lock taken, and says how it joins.
func (a *app) envReinstall(cmd *cobra.Command, node, name string) error {
	r, _, e, err := a.startEnv(name)
	if err != nil {
		return err
	}

	if !slices.ContainsFunc(e.Topology.Nodes, func(n topology.Node) bool { return n.Name == node }) {
		return usage{fmt.Errorf("environment %s has no node %s", name, node)}
	}

	o := install.Options{Store: runStore(r), Log: r.Lines("install"), Wrap: r.Transport, Modules: a.modules}

	err = a.locked(cmd, e, func() error { return fault.Reinstall(cmd.Context(), e, node, o) })
	if err != nil {
		return err
	}

	a.say(envKind, fmt.Sprintf("node %s is installed at %s, its data drives as they were. virga cluster join %s --env %s joins it, with --wipe %s:<drive> for a drive that holds its old pool", node, e.Release, node, e.Name, node))

	return nil
}
