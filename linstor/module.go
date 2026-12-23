// Package linstor is the module that owns a cluster's LINSTOR storage.
package linstor

import (
	"context"
	"encoding/json"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/topology"
)

// moduleName is the key of the module's part in the model and of its section in the topology.
const moduleName = "linstor"

// application is the IncusOS application that brings the LINSTOR satellite.
const application = "incus-linstor"

// Module is Virga's linstor module.
type Module struct{}

var (
	_ module.Module = Module{}
	_ module.Seeder = Module{}
)

// Name is the key of its part in the model.
func (Module) Name() string {
	return moduleName
}

// Reads names incusos and cluster, so it observes after them.
func (Module) Reads() []string {
	return []string{"incusos", "cluster"}
}

// Observe is an empty part.
func (Module) Observe(context.Context, *module.Target, *model.Cluster, json.RawMessage) (any, error) {
	return struct{}{}, nil
}

// DecodePart reads the empty part from a recorded model, refusing any field.
func (Module) DecodePart(data []byte) (any, error) {
	var part struct{}

	err := model.UnmarshalStrict(data, &part)
	if err != nil {
		return nil, err
	}

	return part, nil
}

// Checks are none.
func (Module) Checks() []model.NamedCheck {
	return nil
}

// Seeds is the satellite's application on every node, the diskless ones included, when the topology has the module's section.
func (Module) Seeds(t *topology.Topology, _ string) module.Seeds {
	_, found := t.Modules[moduleName]
	if !found {
		return module.Seeds{}
	}

	return module.Seeds{Applications: []string{application}}
}
