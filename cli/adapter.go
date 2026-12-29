package cli

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"hosaka.cc/virga/adapter"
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
	var name, checkout string

	cmd := &cobra.Command{
		Use:   "init",
		Short: "Create a virga directory with one passing scenario",
		Long: `Create virga/ in the working directory, a Go module that builds Virga with this
repository's topology, with one scenario that passes. It needs the go tool.

  main.go         the virga.Setup value: the module list, the topology and the
                  layers
  your modules    whatever your setup needs: backup/, or state/, which cleans
                  the tofu state after a member is removed
  topology.yaml   the topology, when it isn't built in Go
  *_test.go       the scenarios and their bindings
  go.mod, go.sum  the version of Virga and of every module, pinned

It also adds *.img to the .gitignore beside virga/, or creates that file, unless a line
of it is *.img already. virga incusos media writes an install image into the working
directory, and one may hold a password or a key.

The topology's name is --name, else the working directory's name in lower case
with each character other than a-z, 0-9 and - replaced by -.

virga/go.mod requires this binary's own version of Virga. A build with no
released version needs --virga, a Virga checkout to use instead.

Exit codes:
  0  created
  1  go mod tidy failed or .gitignore couldn't be written, and virga/ was removed
  2  refused with nothing changed`,
		Example: `  virga init
  virga init --name lab --virga ../virga-checkout`,
		Args: cobra.NoArgs,
		RunE: a.runs(func(cmd *cobra.Command, _ []string) error {
			return a.initDir(cmd, name, checkout)
		}),
	}

	takesNoTarget(cmd, "virga init works on the working directory alone")

	flags := cmd.Flags()
	flags.StringVar(&name, "name", "", "the topology's name")
	flags.StringVar(&checkout, "virga", "", "a Virga checkout for virga/ to use")

	return cmd
}

func (a *app) testCommand() *cobra.Command {
	var reuseStale, replace bool

	cmd := &cobra.Command{
		Use:   "test [--reuse-stale] [--replace] [-- <go test flags>]",
		Short: "Run the scenarios of this repository's virga directory",
		Long: `Run the scenarios of this repository's virga/, the tests behind the build tag virga,
one package at a time with go test -v. It needs the go tool. Flags after -- are go
test's own.

The scenarios run in the environment named after the topology, unless VIRGA_ENV names
another. VIRGA_RELEASE is the IncusOS release it runs. With no release named, a new
environment takes the newest on the channel VIRGA_CHANNEL names, stable when unset.

VIRGA_POOL is the storage pool of a new environment. Its Secure Boot setting is found
from the host's firmware, unless VIRGA_SECUREBOOT is true or false. An environment that
exists keeps its own, so delete it with virga env delete to change either.

A scenario replaces the cluster in that environment: it goes back to the layer the
scenario starts from, and stays as the scenario leaves it. A scenario refuses to when
you changed the cluster by hand last: an operation of yours changed it, or you opened
virga env shell on it before any test used it. virga env snapshot create keeps such work
as a layer. An edited topology can mean that the environment has to be created again,
which a scenario refuses while it has a layer you took.

--replace sets VIRGA_REPLACE=1, which lets the scenarios replace the cluster, and delete
the layers you took where the environment has to be created again.

--reuse-stale sets VIRGA_REUSE_STALE=1, which restores a snapshot whatever its key.

An interrupt tells the tests to end, and kills what is left of them 45 seconds later.

Exit codes are go test's own, so 2 doesn't always mean that nothing changed:
  0  every scenario that ran passed
  1  a scenario failed, the tests didn't build, go test didn't know a flag, or the
     run was interrupted
  2  go test refused a flag's value, or virga refused before any test ran: a usage
     error, no virga/ or no go tool`,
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

	takesNoTarget(cmd, "The environment of virga test is VIRGA_ENV's or the topology's")

	cmd.Flags().BoolVar(&reuseStale, "reuse-stale", false, "restore snapshots whose key no longer matches")
	cmd.Flags().BoolVar(&replace, "replace", false, "replace work done by hand, the cluster and the layers taken of it")

	return cmd
}

// testDir runs the scenarios of the virga directory as o says, their output going to the command's, and is go test's exit code as a childExit unless it's 0.
func (a *app) testDir(cmd *cobra.Command, o adapter.TestOptions) error {
	if a.dir == "" {
		return refusal{errors.New("this repository has no virga/. virga init creates one")}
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

// initDir creates virga/ in the working directory, requiring the binary's own version of Virga unless checkout replaces it.
func (a *app) initDir(cmd *cobra.Command, name, checkout string) error {
	if a.dir != "" {
		return refusal{fmt.Errorf("this repository has virga/ already, at %s", a.dir)}
	}

	in, err := os.Getwd()
	if err != nil {
		return err
	}

	if !cmd.Flags().Changed("name") {
		name = defaultName(in)
	}

	o := adapter.InitOptions{In: in, Name: name, Replace: checkout, Stderr: cmd.ErrOrStderr()}
	if checkout == "" {
		o.Version = version()
		if o.Version == develVersion || strings.Contains(o.Version, "+dirty") {
			return refusal{errors.New("this virga is a build with no released version for virga/ to require. Give --virga a Virga checkout")}
		}
	}

	err = adapter.Init(cmd.Context(), o)

	switch {
	case errors.Is(err, adapter.ErrName):
		return refusal{fmt.Errorf("%w. Give --name", err)}
	case errors.Is(err, adapter.ErrExists), errors.Is(err, adapter.ErrNotCheckout), errors.Is(err, adapter.ErrNoGo):
		return refusal{err}
	case err != nil:
		return err
	}

	_, err = fmt.Fprintf(a.stdout, "created virga/ with the topology %s and one scenario. virga test runs it\n", name)

	return err
}

// defaultName is the topology's name for a virga directory in dir.
func defaultName(dir string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' {
			return r
		}

		return '-'
	}, strings.ToLower(filepath.Base(dir)))
}
