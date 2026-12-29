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
	return []model.NamedCheck{
		{
			Name:    "linstor.synced",
			Check:   Synced,
			Summary: "Check that every LINSTOR satellite is online and every replica is in sync",
			Covers: `A satellite is the LINSTOR service on a node. The check passes when every satellite is
online, every disk and every connection that the satellites report is in sync, and no
replica is being deleted.

A satellite of another version than LINSTOR's controller reports nothing about its
replicas. If it is on a member, the check accepts it, so the state of those replicas isn't
known.

On a cluster without LINSTOR the check passes, unless the topology has a section for
linstor.`,
		},
		{
			Name:    "linstor.agrees",
			Check:   Agrees,
			Summary: "Check that Incus and LINSTOR list the same volumes and snapshots",
			Covers: `The check passes when every volume and snapshot that Incus has on LINSTOR exists in
LINSTOR, and the other way around. It ignores a resource that Incus didn't create.

It only compares the two lists. virga linstor synced checks the replicas.

On a cluster without LINSTOR the check passes, unless the topology has a section for
linstor.`,
		},
	}
}

// Seeds is the satellite's application on every node, the diskless ones included, when the topology has the module's section.
func (Module) Seeds(t *topology.Topology, _ string) module.Seeds {
	_, found := t.Modules[moduleName]
	if !found {
		return module.Seeds{}
	}

	return module.Seeds{Applications: []string{application}}
}
