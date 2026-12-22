package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"

	"github.com/spf13/cobra"

	"hosaka.cc/virga/adapter"
)

// version is the version of the module the binary was built from, "" when the build has none.
var version = func() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}

	return info.Main.Version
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

The topology's name is --name, else the working directory's name in lower case
with each character other than a-z, 0-9 and - replaced by -.

virga/go.mod requires this binary's own version of Virga. A build with no
released version needs --virga, a Virga checkout to use instead.

Exit codes:
  0  created
  1  go mod tidy failed, and virga/ was removed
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
		if o.Version == "" || o.Version == "(devel)" || strings.Contains(o.Version, "+dirty") {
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
