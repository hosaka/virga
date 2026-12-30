// Package controller is this repository's own module. It sets LINSTOR up, whose controller runs in an instance that the tofu code makes, applies the rest of the root, and upgrades the controller in an update.
package controller

import (
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/seam"
	"hosaka.cc/virga/tofu"
)

// Module owns the operation that sets LINSTOR up, and upgrades LINSTOR's controller in an update.
type Module struct{}

var (
	_ module.Module              = Module{}
	_ op.Owner                   = Module{}
	_ linstor.ControllerUpgrader = Module{}
	_ seam.User                  = Module{}
)

// SetupArgs are what a setup takes, nothing.
type SetupArgs struct{}

// Setup sets LINSTOR up on an environment and applies the repository's root.
var Setup = op.New(op.Spec[SetupArgs]{
	Name:    "setup",
	Summary: "Set up LINSTOR on an environment and apply the repository's OpenTofu code",
	Description: `Set up LINSTOR on an environment and apply the repository's OpenTofu code. A real cluster
is refused, because Virga applies OpenTofu code only to an environment.

Virga creates the instance that runs LINSTOR's controller and installs the controller in
it, at the version of the members' satellites. A satellite is the LINSTOR service of a
member. Then Virga gives Incus the address of the controller and brings LINSTOR to every
member, as virga linstor setup does. At the end it applies all of the code, which has the
app.

You can run the command again. The controller keeps the version of the satellites, and
Virga passes over what the members have already.`,
	Examples: []string{"virga controller setup"},
	Plan:     planSetup,
})

// Name is the module's name, the word after virga in its commands.
func (Module) Name() string {
	return "controller"
}

// Reads names the modules whose work this one builds on.
func (Module) Reads() []string {
	return []string{"incusos", "cluster", "linstor", "tofu"}
}

// Operations are Setup alone.
func (Module) Operations() []op.Definition {
	return []op.Definition{Setup}
}

// StagedCopy marks the module's steps as ones that work on the staged copy.
func (Module) StagedCopy() {}

// UpgradeController installs the version the members' new satellites have in the controller's instance.
func (Module) UpgradeController(p *plan.Plan, c *model.Cluster, _ incusos.UpdateArgs) {
	p.Step(upgradeStep(c))
}

// planSetup brings the controller, sets LINSTOR up on every member and applies the whole root.
func planSetup(p *plan.Plan, c *model.Cluster, _ SetupArgs) {
	tofu.Entries(p, c, tofu.ApplyArgs{Targets: []string{"incus_instance.linstor_controller"}})
	p.Step(installStep(c))
	tofu.Entries(p, c, tofu.ApplyArgs{Targets: []string{"incus_server.linstor"}})
	linstor.Entries(p, c, linstor.SetupArgs{})
	tofu.Entries(p, c, tofu.ApplyArgs{})
}
