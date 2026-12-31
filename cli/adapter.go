package cli

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"hosaka.cc/virga/internal/adapter"
)

// develVersion is Go's version of a module built from a directory.
const develVersion = "(devel)"

// version is the version of Virga in this binary.
var version = func() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return develVersion
	}

	return versionOf(info)
}

// versionOf is the version of Virga in the build info, its replacement's when it is replaced, "(devel)" when it has none.
func versionOf(info *debug.BuildInfo) string {
	modules := append([]*debug.Module{&info.Main}, info.Deps...)

	i := slices.IndexFunc(modules, func(m *debug.Module) bool { return m.Path == adapter.Own })
	if i < 0 {
		return develVersion
	}

	m := modules[i]
	if m.Replace != nil {
		m = m.Replace
	}

	return cmp.Or(m.Version, develVersion)
}

func (a *app) initCommand() *cobra.Command {
	var name, checkout, remote string

	cmd := &cobra.Command{
		Use:   "init",
		Short: "Create a virga/ directory with a topology and a first test",
		Long: `Create a virga/ directory in the working directory, with a topology of three nodes and a
first test. The test builds that cluster on virtual machines and checks that it is
healthy. Run it with virga test.

It creates these files in virga/:

  topology.yaml    the cluster: its nodes, their drives and the settings of each module
  main.go          the setup: the modules that Virga loads, the topology and the layers
  cluster_test.go  the first test, TestClusterForms
  go.mod           the version of Virga that this repository uses
  go.sum           the checksums of Virga and of the Go modules it needs

Inside this repository, the virga command builds virga/ and runs the result, so it has
your topology and your modules. That needs the go tool.

If there is a virga/ already, the command is refused and changes nothing.

The command also adds the line *.img to the .gitignore beside virga/. It creates the file
if there is none, and changes nothing if the line is there. virga incusos media writes
install images into the working directory, and they may hold a password or a private key.

Later you can add to virga/:
  - more tests, in files that end in _test.go
  - a module of your own, in a directory such as backup/
  - another module of Virga, such as linstor. Import it in main.go, add it to Modules
    there, and run go mod tidy in virga/. Without go mod tidy the build fails with
    "missing go.sum entry".

The topology gets the name that you give with --name. Without it, the name is that of the
working directory in lower case, with - in place of each character that isn't a letter, a
digit or a hyphen.

virga/go.mod names the version of Virga that you run now, and the go tool downloads it.
You don't have to install anything else. Only a virga that you built from source code
yourself may have no version that can be downloaded. Then give the directory of that
source code with --virga.

With --cluster, the topology describes a cluster that runs already, in place of the three
nodes. Give the Incus remote of that cluster. Virga only reads the cluster, so it doesn't
ask you to confirm. Without --name, the topology gets the name of the remote, changed in
the same way as that of a directory.

The topology then has the IncusOS configuration of each node under hardware, without its
secrets. Virga puts left-out-by-virga-init in the place of each secret and names the
field in the output. The output also says what the topology doesn't describe, and what a
test needs from the infrastructure code in this repository.

If the topology can't describe the cluster, the command is refused and names every
reason. This is the case while a member isn't Online, for example.

Exit codes:
  0  created
  1  go mod tidy failed or .gitignore couldn't be written, and virga/ was removed. With
     --cluster also: the cluster, a node or LINSTOR's controller couldn't be read, and
     nothing changed
  2  refused with nothing changed. With --cluster also: the topology can't describe the
     cluster`,
		Example: `  virga init
  virga init --name lab --virga ../virga-checkout
  virga init --cluster home`,
		Args: cobra.NoArgs,
		RunE: a.runs(func(cmd *cobra.Command, _ []string) error {
			return a.initDir(cmd, name, checkout, remote)
		}),
	}

	takesNo(cmd, "It never reads an environment", "env")

	flags := cmd.Flags()
	flags.StringVar(&remote, "cluster", "", "read the topology from the running cluster that has this Incus remote")
	flags.StringVar(&name, "name", "", "the name of the topology (default the working directory's, or the remote's with --cluster)")
	flags.StringVar(&checkout, "virga", "", "the directory of Virga's source code, to use in place of a released version")

	return cmd
}

func (a *app) testCommand() *cobra.Command {
	var reuseStale, replace bool

	cmd := &cobra.Command{
		Use:   "test [--reuse-stale] [--replace] [-- <go test flags>]",
		Short: "Run the tests in virga/ on a virtual cluster",
		Long: `Run the tests in virga/ on a virtual cluster. You don't have to prepare anything. A test
builds the cluster that it needs, and the cluster keeps running when the test ends. The
next test replaces it.

The first run creates a virtual machine for each node of the topology, installs IncusOS
on them and forms the cluster. A machine has 4 GiB of memory, unless the topology sets
another size. This virtual cluster is called an environment, and it has the topology's
name.

Virga saves the environment as a snapshot at each point of the build, called a layer.
The next run goes back to the last layer that is still current and builds only what
comes after it. A layer is no longer current once the release, the topology or the code
that built it changes. virga env snapshot list shows the layers.

A test replaces the cluster in the environment, because it goes back to a layer first. If
you were the last to change the cluster, the test is refused, so that your work isn't
lost. That is the case after an operation that you ran changed the cluster, or after you
opened virga env shell on a cluster that no test had used. You can keep your work as a
layer with virga env snapshot create, or let the tests replace it with --replace.

After some changes to the topology, a test has to create the environment again, which
deletes all of its layers. If one of them is from virga env snapshot create, the test is
refused too, unless you give --replace.

These variables change what a test runs on:

  VIRGA_ENV         the environment to use, else the one with the topology's name
  VIRGA_RELEASE     the IncusOS release to build the cluster on
  VIRGA_CHANNEL     the channel whose newest release a new environment gets, else stable.
                    It counts only without VIRGA_RELEASE and a release in the topology
  VIRGA_POOL        the storage pool for a new environment, else Virga's own
  VIRGA_SECUREBOOT  true or false, whether the machines of a new environment get Incus's
                    Secure Boot firmware. Without it Virga finds out which one works

An environment keeps its storage pool and its firmware. To change them, delete it with
virga env delete.

The tests are Go tests with the build tag virga. This command runs them with go test -v,
one package at a time, so it needs the go tool. It gives everything after -- to go test.

If you interrupt the command, the tests stop. Whatever still runs after 45 seconds is
killed.

The exit codes are those of go test, so 2 doesn't always mean that nothing changed:
  0  every test that ran passed
  1  a test failed, the tests didn't build, go test didn't know a flag, or the run was
     interrupted
  2  go test refused the value of a flag, or virga refused before any test ran: a usage
     error, no virga/ directory or no go tool`,
		Example: `  virga test
  virga test -- -run TestClusterForms
  virga test --reuse-stale -- -failfast`,
		Args: func(cmd *cobra.Command, args []string) error {
			return cobra.NoArgs(cmd, beforeDash(cmd, args))
		},
		RunE: a.runs(func(cmd *cobra.Command, args []string) error {
			return a.testDir(cmd, adapter.TestOptions{ReuseStale: reuseStale, Replace: replace, Args: args})
		}),
	}

	takesNoTarget(cmd, "The tests run in the environment that VIRGA_ENV names, else in the one with the topology's name")

	cmd.Flags().BoolVar(&reuseStale, "reuse-stale", false, "go back to a layer that isn't current too. The same as VIRGA_REUSE_STALE=1")
	cmd.Flags().BoolVar(&replace, "replace", false, "let the tests replace a cluster and delete layers that you made by hand. The same as VIRGA_REPLACE=1")

	return cmd
}

// testDir runs the scenarios of the virga directory as o says, their output going to the command's, and is go test's exit code as a childExit unless it's 0.
func (a *app) testDir(cmd *cobra.Command, o adapter.TestOptions) error {
	if a.dir == "" {
		return refusal{errors.New("this repository has no virga/ directory. Use virga init to create one")}
	}

	// A second interrupt would otherwise end virga and leave the tests running.
	_, release := holdSignals()
	defer release()

	o.Stdout, o.Stderr = a.stdout, cmd.ErrOrStderr()
	code, err := adapter.Test(cmd.Context(), a.dir, o)

	switch {
	case errors.Is(err, adapter.ErrNoGo):
		return refusal{err}
	case err != nil:
		return err
	case code != 0:
		return childExit{code: code}
	}

	return nil
}

// initDir creates virga/ in the working directory, requiring the binary's own version of Virga unless checkout replaces it. With --cluster its topology is the one of the cluster behind the remote.
func (a *app) initDir(cmd *cobra.Command, name, checkout, remote string) error {
	if a.dir != "" {
		return refusal{fmt.Errorf("this repository has a virga/ directory already, at %s", a.dir)}
	}

	in, err := os.Getwd()
	if err != nil {
		return err
	}

	importing := cmd.Flags().Changed("cluster")

	switch {
	case cmd.Flags().Changed("name"):
	case importing:
		name = defaultName(remote)
	default:
		name = defaultName(filepath.Base(in))
	}

	o := adapter.InitOptions{In: in, Name: name, Replace: checkout, Stderr: cmd.ErrOrStderr()}
	if checkout == "" {
		o.Version = version()
		if o.Version == develVersion || strings.Contains(o.Version, "+dirty") {
			return refusal{errors.New("this virga was built from source code and has no released version, so virga/go.mod can't name one. Give the directory of that source code with --virga")}
		}
	}

	printOutput := func(w io.Writer) error {
		_, err := fmt.Fprintf(w, "created virga/ with the topology %s and one test. Use virga test to run it\n", name)

		return err
	}

	if importing {
		printOutput, err = a.importInto(cmd.Context(), &o, remote)
		if err != nil {
			return initError(err)
		}
	}

	err = adapter.Init(cmd.Context(), o)
	if err != nil {
		return initError(err)
	}

	return printOutput(a.stdout)
}

// initError is err as the command's, a refusal for what adapter.Check refuses.
func initError(err error) error {
	switch {
	case errors.Is(err, adapter.ErrName):
		return refusal{fmt.Errorf("%w. Give one with --name", err)}
	case errors.Is(err, adapter.ErrExists), errors.Is(err, adapter.ErrNotCheckout), errors.Is(err, adapter.ErrNoGo):
		return refusal{err}
	default:
		return err
	}
}

// defaultName is the topology's name after the name of a directory or a remote.
func defaultName(name string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' {
			return r
		}

		return '-'
	}, strings.ToLower(name))
}
