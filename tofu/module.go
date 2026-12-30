// Package tofu is the module of Virga that applies the OpenTofu code of a
// repository to an environment. An environment is a virtual cluster that Virga
// builds for tests. The module refuses a real cluster, where you run tofu in
// your repository yourself.
//
// # Adding the module
//
// Add a [Module] to the Modules of your [hosaka.cc/virga.Setup], together with
// [incusos.Module], whose part of the model it reads. Set the Seam of the setup
// too. The seam is a [seam.Manifest]. It says where the root of your OpenTofu
// code is, which files Virga writes for an environment, and which providers the
// root needs.
//
// Virga then has the command virga tofu apply, which is the operation [Apply].
//
// # Using an apply
//
// An apply is useful in three places:
//
//   - In a layer, which is the saved state of an environment that tests start
//     from. The tests then start with the code applied. Give
//     [hosaka.cc/virga/layer.New] the intent tofu.Apply.With(tofu.ApplyArgs{}),
//     which is the operation with its arguments.
//   - In a test, to apply the code again after the test changed its inputs.
//     Give the same intent to Do of [hosaka.cc/virga/harness.Cluster].
//   - In the plan of a module of your own, to apply the root or a part of it
//     between your own steps. [Entries] adds the gates and the step of an apply
//     to a plan. A gate is a condition that must hold before the first step of
//     the plan, and a step is one change.
//
// # What an apply does
//
// Virga doesn't run tofu in your working tree. It makes the staged copy, which
// is a copy of the files that git lists in your repository. In the copy, it
// writes the files with the settings of the environment, such as addresses.
// Then it runs tofu init and tofu apply in the root of the copy.
//
// Virga keeps the state of tofu with the environment, and each apply starts
// from the state that the apply before it left. For that, Virga writes an
// override file with a local backend into the copy, and it removes the state
// files of your root from the copy, such as terraform.tfstate. The state can
// take 64 KiB in the form in which Virga keeps it, which is gzip and then
// base64. An apply that leaves a larger state fails, and its error names the
// file that has the state.
//
// An apply fails before tofu changes anything in these cases:
//
//   - The cluster is a real cluster.
//   - No tofu is on the PATH.
//   - The root has an override file that sets a backend, or a file named
//     virga_override with an extension that tofu loads.
//   - The root needs a provider that the Providers of the seam doesn't name.
//
// tofu gets few variables of the environment of Virga: PATH, HOME, TMPDIR, the
// proxy variables, SSL_CERT_FILE and SSL_CERT_DIR. Virga adds INCUS_CONF and
// INCUS_GLOBAL_CONF, which point the Incus client at the environment. tofu
// fetches each provider from its registry and caches the plugins under
// virga/tofu/plugins in the cache directory of the user.
package tofu

import (
	"context"
	"encoding/json"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/seam"
)

// moduleName is the key of the module's part in the model and of its kept document.
const moduleName = "tofu"

// Module is the module of Virga for OpenTofu. Add a Module to the Modules of
// your [hosaka.cc/virga.Setup], and set the Seam of the setup. Virga calls its
// methods, and a module of your own doesn't.
//
// Module implements [module.Module], [module.Observer] with an empty part, and
// [module.Checker] with no check. It implements [op.Owner] with the one
// operation [Apply]. It implements [seam.User], because the step of an apply
// works on the staged copy, which is the copy of your repository that Virga
// runs tofu on.
type Module struct{}

var (
	_ module.Module   = Module{}
	_ module.Observer = Module{}
	_ module.Checker  = Module{}
	_ op.Owner        = Module{}
	_ seam.User       = Module{}
)

// Name returns "tofu". It is the key of the module's part in the model, the
// word after virga in virga tofu apply, and the name under which the module
// keeps the state of tofu about an environment.
func (Module) Name() string {
	return moduleName
}

// Reads returns "incusos". The part of that module says whether the cluster is
// an environment or a real cluster, and an apply refuses a real one. So the
// setup must load [incusos.Module] too.
func (Module) Reads() []string {
	return []string{"incusos"}
}

// Observe returns an empty part, which is a struct{}, and reads nothing from
// the cluster. The module puts nothing of tofu's state into the model, because
// the state can hold secrets.
func (Module) Observe(context.Context, *module.Target, *model.Cluster, json.RawMessage) (any, error) {
	return struct{}{}, nil
}

// DecodePart reads the empty part from data, which is the JSON that a saved
// model has under "tofu". It returns a struct{}, as [Module.Observe] does. It
// returns an error when data has any field.
func (Module) DecodePart(data []byte) (any, error) {
	var part struct{}

	err := model.UnmarshalStrict(data, &part)
	if err != nil {
		return nil, err
	}

	return part, nil
}

// Checks returns nil, because the module has no check.
func (Module) Checks() []model.NamedCheck {
	return nil
}

// Operations returns [Apply] alone. It becomes the command virga tofu apply.
func (Module) Operations() []op.Definition {
	return []op.Definition{Apply}
}

// StagedCopy does nothing. The method makes Module a [seam.User], which tells
// Virga that a step of the module works on the staged copy of the repository.
// Virga then refuses a setup without a Seam, and the files of the staged copy
// are part of the key of each layer that the module helps build. A layer is the
// saved state of an environment, and Virga builds it again when its key
// changed.
func (Module) StagedCopy() {}
