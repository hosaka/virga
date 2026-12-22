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
		Short: "Record a cluster's model for a decide test",
		Long: `Record a cluster's model for a decide test.

Exit codes:
  0  done
  2  a usage error`,
		Example: `  virga model record node-3-offline.json`,
		Args:    cobra.NoArgs,
		RunE:    help,
	}

	group.AddCommand(&cobra.Command{
		Use:   "record <file>",
		Short: "Observe the cluster once and write its model to a file",
		Long: `Observe the cluster once and write its model to a file, for a decide test to read.

The file is the model's JSON document: the core, then each module's part under the
module's name. Like virga status --format json, it holds no secret.

Exit codes:
  0  the model was written
  1  the observation or the write failed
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
