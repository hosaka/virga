package cli

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/spf13/cobra"
)

// modelKind is the kind of the events the model commands print of their own.
const modelKind = "model"

func (a *app) modelCommand() *cobra.Command {
	group := &cobra.Command{
		Use:   "model",
		Short: "Save the state of a cluster to a file, for tests to read",
		Long: `Save the state of a cluster to a file, for tests to read.

Exit codes:
  0  done
  2  a usage error`,
		Example: `  virga model record node-3-offline.json`,
		Args:    cobra.NoArgs,
		RunE:    help,
	}

	group.AddCommand(&cobra.Command{
		Use:   "record <file>",
		Short: "Save the state of the cluster to a file, for tests to read",
		Long: `Save the state of the cluster to a file, for tests to read.

A test of a module of your own can load the file and check what the module would do on
that cluster, without a cluster to run on.

` + readsOnly(a.modules) + `

The file is JSON and is called the model. It has what every module read about the cluster,
under the module's name, and holds no secret. virga status --format json prints the same
state, with the results of the checks.

Exit codes:
  0  the file was written
  1  the cluster couldn't be read, or the file couldn't be written
` + refusedBeforeReading,
		Example: `  virga model record node-3-offline.json
  virga model record home.json --cluster home`,
		Args: cobra.ExactArgs(1),
		RunE: a.runs(a.record),
	})

	return group
}

// record observes the cluster once and writes the model's document to the file, indented.
func (a *app) record(cmd *cobra.Command, args []string) error {
	r, target, _, err := a.start(cmd, false)
	if err != nil {
		return err
	}

	c, err := r.Observe(cmd.Context())
	if err != nil {
		return err
	}

	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}

	err = os.WriteFile(args[0], append(data, '\n'), 0o644)
	if err != nil {
		return err
	}

	a.say(modelKind, fmt.Sprintf("recorded %d nodes of %s to %s", len(c.Nodes), target.Name, args[0]))

	return nil
}
