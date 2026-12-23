// Package linstor is the module that owns a cluster's LINSTOR storage.
package linstor

import (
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

// DecodePart reads the part from a recorded model, refusing a field it doesn't know.
func (Module) DecodePart(data []byte) (any, error) {
	var s State

	err := model.UnmarshalStrict(data, &s)
	if err != nil {
		return nil, err
	}

	return &s, nil
}

// Checks are linstor.synced and linstor.agrees.
func (Module) Checks() []model.NamedCheck {
	return []model.NamedCheck{{Name: "linstor.synced", Check: Synced}, {Name: "linstor.agrees", Check: Agrees}}
}

// Seeds is the satellite's application on every node, the diskless ones included, when the topology has the module's section.
func (Module) Seeds(t *topology.Topology, _ string) module.Seeds {
	_, found := t.Modules[moduleName]
	if !found {
		return module.Seeds{}
	}

	return module.Seeds{Applications: []string{application}}
}
