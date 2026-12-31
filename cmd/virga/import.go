package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/cmd/virga/internal/intake"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/adapter"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/ovn"
)

// importTopology is the Import of the virga command. It observes the cluster with every module that a new virga directory can load, whatever this binary loads itself.
func importTopology(ctx context.Context, in cli.ImportInput) (cli.Imported, error) {
	c, err := module.Observe(ctx, in.Target, []module.Module{incusos.Module{}, cluster.Module{}, linstor.Module{}, ovnConnection{}})
	if err != nil {
		return cli.Imported{}, err
	}

	hardware := func(ctx context.Context, node string, skip []string) (incusos.Hardware, error) {
		return incusos.ReadHardware(ctx, in.Target, c, node, skip)
	}

	result, err := intake.Build(ctx, in.Name, c, hardware)

	switch {
	case errors.Is(err, intake.ErrRefused):
		return cli.Imported{}, cli.ImportRefusal{Err: err}
	case err != nil:
		return cli.Imported{}, err
	}

	file, err := intake.YAML(result, adapter.TopologyComment)
	if err != nil {
		return cli.Imported{}, err
	}

	members, err := c.MemberNames()
	if err != nil {
		return cli.Imported{}, err
	}

	var code intake.Code

	code.Roots, code.Tracked, code.Unlisted = intake.Roots(ctx, in.Dir, members)

	return cli.Imported{
		Topology: file,
		Modules:  result.Modules,
		Print:    func(w io.Writer) error { return intake.Print(w, in.Target.Name, result, code) },
	}, ctx.Err()
}

// ovnConnection is the ovn module that reads the connection alone. The Observe of ovn runs commands in the centrals, which takes POST requests, and an import sends GET requests alone.
type ovnConnection struct {
	ovn.Module
}

// Observe returns an *ovn.State with the Connection alone.
func (ovnConnection) Observe(_ context.Context, _ *module.Target, c *model.Cluster, _ json.RawMessage) (any, error) {
	if c.Server == nil {
		return &ovn.State{}, nil
	}

	return &ovn.State{Connection: c.Server.Config["network.ovn.northbound_connection"]}, nil
}
