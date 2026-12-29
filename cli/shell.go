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

	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/fault"
	"hosaka.cc/virga/internal/install"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/topology"
)

func (a *app) envShellCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "shell [name] [-- <command>...]",
		Short: "Open a shell where incus reaches the cluster of an environment",
		Long: `Open a shell where the incus command reaches the cluster of an environment, and no other
cluster. The shell runs on this machine, not on a node.

If you give a command after --, Virga runs that command in place of a shell. This is the
way for scripts and agents. Without a command, Virga starts $SHELL, or /bin/sh if SHELL
is unset. That needs a terminal.

In the shell, the cluster is the default remote, and it has the environment's name. So
incus list shows the instances of that cluster. INCUS_REMOTE and a system-wide
configuration don't change this. The only other remote is images, the public image
server.

To do this, Virga writes a configuration for the Incus client and sets INCUS_CONF to its
directory. The configuration holds the environment's client key, so only you can read
the directory. Virga deletes it when the shell or the command ends.

The address of the remote is that of a member that answers. If the nodes form no
cluster, it is that of the first node, by name, that answers.

This configuration has no remote named virga, so most virga commands don't work in the
shell. Run virga env continue outside of it, for example.

You can open a shell while a test uses the environment, because the shell doesn't take
the lock.

If no test has used the environment yet, Virga takes the shell as a sign that you
changed the cluster by hand. virga test then doesn't replace it, unless you give
--replace. After a test used the environment, a shell doesn't count, and the next test
replaces what you changed.

Exit codes:
  n  the exit code of the shell or of the command, if it ran
  1  the configuration couldn't be written, or the shell or the command couldn't start
  2  refused before anything ran: a usage error, no command and no terminal, no remote
     named virga, an environment that doesn't exist or that this version of Virga can't
     read, or an interrupt before the shell or the command started`,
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
		return refusal{fmt.Errorf("a shell needs a terminal, and stdin isn't one. Give a command to run after --, as in virga env shell %s -- <command>", name)}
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

	dir, _, err := engine.ClientConfig(cmd.Context(), t, c)
	if err == nil {
		defer func() {
			removed := removeConfig(dir)
			if removed != nil {
				err = fmt.Errorf("%s, which holds the client key of environment %s, couldn't be deleted. Delete it yourself: %w", dir, name, removed)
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

	return runChild(cmd, command, engine.ClientEnv(dir), signals)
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
		Short: "Let a test go on that waits for you",
		Long: `Let a test go on that waits for you. A test can leave an operation to a person. It
prints the steps to do, called the runbook, and waits. Do the steps, then run this
command. The test goes on and checks the result.

To reach the cluster while the test waits, use virga env shell. An AI agent can do the
steps and end the wait in the same way as a person.

If no test waits, the command is refused. So if you run it too early or twice, a later
wait isn't affected. The command works although the test has the environment locked.

Exit codes:
  0  the test goes on
  1  the test couldn't be told to go on
  2  refused with nothing changed: a usage error, no remote named virga, an environment
     that doesn't exist or that this version of Virga can't read, or no test that waits`,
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
		Short: "Install IncusOS again on a node of an environment",
		Long: `Install IncusOS again on one node of an environment. This deletes everything on the
node's root disk, also if the node is a member of the cluster. Its data drives keep what
they hold. The node is left running, outside any cluster. The command doesn't ask you to
confirm.

Use it to rebuild a node that a test destroyed. Virga calls such a node lost, and virga
env start leaves it off until it is reinstalled.

Virga sets the root disk, the TPM and the firmware variables of the node back to the
layer empty, a saved state without a system. Then it installs IncusOS as virga env
create does.

The node gets the release that the other nodes run, so that it can join them, also after
an update. Virga records that release as the environment's. If the other nodes run more
than one release, the command is refused. If none of them answers, the node gets the
release that is recorded for the environment.

To add the node to the cluster again, run virga cluster join <node>. If a data drive
still holds the node's old storage pool, give --wipe <node>:<drive> there.

While the command runs, the environment is locked, and other commands can't change it.

Exit codes:
  0  the node is installed and runs
  1  the installation failed
  2  refused with nothing changed: a usage error, a node that isn't in the environment's
     topology, other nodes that run more than one release, no remote named virga, an
     environment that doesn't exist or that this version of Virga can't read, or one
     that is in use`,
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
