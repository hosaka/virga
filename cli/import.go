package cli

import (
	"context"
	"errors"
	"io"

	"hosaka.cc/virga/internal/adapter"
	"hosaka.cc/virga/module"
)

// ImportInput is what Config.Import reads a topology from.
type ImportInput struct {
	Target *module.Target // the cluster behind the remote
	Name   string         // the topology's
	Dir    string         // the working directory
}

// Imported is the topology of a running cluster, for virga init --cluster.
type Imported struct {
	Topology []byte                  // the content of topology.yaml
	Modules  []string                // Virga's modules that main.go loads beside incusos and cluster
	Print    func(w io.Writer) error // writes the command's output, once virga/ is there
}

// ImportRefusal is an error of Config.Import that refuses the cluster. The command prints its lines as they are and exits with 2.
type ImportRefusal struct {
	Err error
}

func (r ImportRefusal) Error() string { return r.Err.Error() }

func (r ImportRefusal) Unwrap() error { return r.Err }

// importInto gives o the topology of the cluster behind the remote and the modules it needs, and returns what prints the command's output. It refuses what Init would refuse before it asks the cluster.
func (a *app) importInto(ctx context.Context, o *adapter.InitOptions, remote string) (func(w io.Writer) error, error) {
	if a.imports == nil {
		return nil, refusal{errors.New("this virga was built from a virga/ directory, and it can't read a topology from a cluster. Run the virga command itself, in a directory with no virga/ in it or in a parent directory")}
	}

	err := adapter.Check(*o)
	if err != nil {
		return nil, err
	}

	_, target, _, err := a.startRemote(remote, false)
	if err != nil {
		return nil, err
	}

	imported, err := a.imports(ctx, ImportInput{Target: target, Name: o.Name, Dir: o.In})
	if err != nil {
		return nil, err
	}

	o.Topology, o.Modules = imported.Topology, imported.Modules

	return imported.Print, nil
}
