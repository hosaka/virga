// Package controller is this repository's own module. It brings the LINSTOR controller and upgrades it, where the linstor module asks for that.
package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/gohcl"
	"github.com/hashicorp/hcl/v2/hclparse"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/seam"
	"hosaka.cc/virga/tofu"
)

// placementFile is the root's placement file, as the seam manifest names it.
const placementFile = "placement.auto.tfvars"

// Module brings the LINSTOR controller and upgrades it: an instance the tofu code makes, with the package this module installs.
type Module struct{}

var (
	_ module.Module              = Module{}
	_ linstor.ControllerHost     = Module{}
	_ linstor.ControllerUpgrader = Module{}
	_ seam.User                  = Module{}
)

// Name is the key of its part in the model.
func (Module) Name() string {
	return "controller"
}

// Reads names the modules whose work this one builds on.
func (Module) Reads() []string {
	return []string{"incusos", "cluster", "linstor", "tofu"}
}

// Observe is an empty part, since the linstor module observes the controller.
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

// StagedCopy marks the module's steps as ones that work on the staged copy.
func (Module) StagedCopy() {}

// Controller makes the controller's instance on the founder, installs the satellites' version in it and points Incus at it.
func (Module) Controller(p *plan.Plan, c *model.Cluster, a cluster.BootstrapArgs) {
	version, _ := linstor.StagedVersion(c) // a gate of linstor's refuses the plan without one

	p.Step(placementStep(a.Founder))
	tofu.Entries(p, c, tofu.ApplyArgs{Targets: []string{"incus_instance.linstor_controller"}})
	p.Step(installStep(c, version))
	tofu.Entries(p, c, tofu.ApplyArgs{Targets: []string{"incus_server.linstor"}})
}

// UpgradeController installs the version the members' new satellites have in the controller's instance.
func (Module) UpgradeController(p *plan.Plan, c *model.Cluster, _ incusos.UpdateArgs) {
	p.Step(upgradeStep(c))
}

// placementStep holds the placement file to the founder, the only member there is when the controller's instance is made.
func placementStep(founder string) plan.Step {
	return plan.Step{
		Name: "the controller's placement names the founder",
		Say:  fmt.Sprintf("check that %s puts the LINSTOR controller on %s, the only member until the others join", placementFile, founder),
		Do:   func(ctx context.Context, a *plan.Action) error { return plan.Final(checkPlacement(ctx, a, founder)) },
	}
}

// checkPlacement refuses a placement file that puts the controller on another member than founder.
func checkPlacement(ctx context.Context, a *plan.Action, founder string) (err error) {
	w, err := a.Workspace(ctx)
	if err != nil {
		return err
	}

	defer func() { err = errors.Join(err, w.Close()) }()

	member, err := placedOn(filepath.Join(w.Root, placementFile))
	if err != nil {
		return err
	}

	if member != founder {
		return fmt.Errorf("%s puts the LINSTOR controller on %s, and the founder is %s. Set linstor_controller_member to %s there and resume the operation, or bootstrap new nodes with --founder %s", placementFile, member, founder, founder, member)
	}

	return nil
}

// placedOn is the member the placement file at path puts the controller on.
func placedOn(path string) (string, error) {
	file, diags := hclparse.NewParser().ParseHCLFile(path)
	if diags.HasErrors() {
		return "", diags
	}

	var placement struct {
		Member string   `hcl:"linstor_controller_member"`
		Rest   hcl.Body `hcl:",remain"`
	}

	diags = gohcl.DecodeBody(file.Body, nil, &placement)
	if diags.HasErrors() {
		return "", diags
	}

	return placement.Member, nil
}
