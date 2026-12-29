package cli

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/spf13/cobra"

	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

// SnapshotTable is env snapshot list's header and rows of states, in the columns letters picks, every one for "".
func SnapshotTable(states []engine.LayerState, letters string) ([]string, [][]string, error) {
	columns := newColumns(layerColumns...)

	if letters != "" {
		err := columns.Set(letters)
		if err != nil {
			return nil, nil, err
		}
	}

	header, rows := columns.table(states)

	return header, rows, nil
}

// EnvTable is env list's header and rows of list, in every column.
func EnvTable(list []env.Summary) ([]string, [][]string) {
	return newColumns(envColumns...).table(list)
}

// WaitForChildren waits until every process --detach started has ended.
func WaitForChildren() {
	children.Wait()
}

// ShellOn runs command as env shell does once it has the target and the model of the environment name, with stdout for its own line, and returns its exit code, and its error unless command ran.
func ShellOn(ctx context.Context, stdout io.Writer, name string, t *module.Target, c *model.Cluster, command []string) (int, error) {
	cmd := &cobra.Command{}
	cmd.SetContext(ctx)

	err := (&app{stdout: stdout}).shellOn(cmd, name, t, c, command)

	var child childExit

	switch {
	case err == nil:
		return 0, nil
	case errors.As(err, &child):
		return child.code, nil
	default:
		return exitCode(err), err
	}
}

// OperateOn carries q out through r on the environment e, as an operation's command does.
func OperateOn(ctx context.Context, r *engine.Run, e *env.Env, q engine.Request) error {
	cmd := &cobra.Command{}
	cmd.SetContext(ctx)

	return (&app{stdout: io.Discard}).operate(cmd, r, e, q, false)
}

// UsedInShell records on e that env shell opens on it.
func UsedInShell(e *env.Env) error {
	return usedInShell(e)
}

// SetRemoveConfig has env shell remove its configuration with remove.
func SetRemoveConfig(remove func(dir string) error) {
	removeConfig = remove
}

// HowToDelete is howToDelete.
var HowToDelete = howToDelete

// VersionOf is versionOf.
var VersionOf = versionOf

// SetVersion has virga init take v for its build's version until the test ends.
func SetVersion(t testing.TB, v string) {
	old := version
	t.Cleanup(func() { version = old })

	version = func() string { return v }
}
