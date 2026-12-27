// Package centrals is this repository's own module. It brings OVN up, whose central services run in instances that the tofu code makes, and applies the rest of the root.
package centrals

import (
	"context"
	"encoding/json"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/ovn"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/seam"
	"hosaka.cc/virga/tofu"
)

// Module owns the operation that brings OVN up.
type Module struct{}

var (
	_ module.Module = Module{}
	_ op.Owner      = Module{}
	_ seam.User     = Module{}
)

// SetupArgs are what a setup takes, nothing.
type SetupArgs struct{}

// Setup brings OVN up on an environment and applies the repository's root.
var Setup = op.New(op.Spec[SetupArgs]{
	Name:    "setup",
	Summary: "Bring OVN up on an environment and apply the repository's tofu root",
	Description: `Bring OVN up on an environment and apply the repository's tofu root. It makes the
instances of OVN's centrals, installs OVN in them at the series the members run, switches on
each member's OVN service and applies the whole root, which has the networks and the apps.
Run again it changes nothing on a cluster whose OVN works, and installs the members' series
once an update has brought another, one central after the other. A real cluster is refused,
since Virga applies tofu code to an environment alone.`,
	Examples: []string{"virga centrals setup"},
	Plan:     planSetup,
})

// Name is the key of its part in the model.
func (Module) Name() string {
	return "centrals"
}

// Reads names the modules whose work this one builds on.
func (Module) Reads() []string {
	return []string{"incusos", "cluster", "ovn", "tofu"}
}

// Observe is an empty part, since the ovn module observes the centrals.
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

// Operations are Setup alone.
func (Module) Operations() []op.Definition {
	return []op.Definition{Setup}
}

// StagedCopy marks the module's steps as ones that work on the staged copy.
func (Module) StagedCopy() {}

// planSetup makes the centrals, installs OVN in them, points each member's OVN service at them and applies the whole root.
func planSetup(p *plan.Plan, c *model.Cluster, _ SetupArgs) {
	p.Gate("the cluster is healthy", cluster.Healthy)

	tofu.Entries(p, c, tofu.ApplyArgs{Targets: []string{"incus_instance.ovn_central"}})
	p.Step(installStep(c))
	ovn.ServiceEntries(p, c, southboundOf)
	tofu.Entries(p, c, tofu.ApplyArgs{})

	p.Post("OVN is complete", ovn.RaftComplete)
	p.Post("every member is a chassis", ovn.ChassisComplete)
	p.Post("every OVN network has started", ovn.NetworksStarted)
}
