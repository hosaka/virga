// Package layer has the layers of an environment, and the keys that say whether
// a saved layer is still current.
//
// An environment is a virtual cluster that Virga builds for tests. A layer is
// the saved state of a whole environment at one point of its build. Virga keeps
// a layer as a snapshot of every machine and volume, which it takes while all
// machines are stopped. A test starts from a layer, and Virga goes back to the
// snapshot, which is faster than to build the cluster again.
//
// Every layer is built on the layer below it. Virga builds two layers itself:
// [Empty] has new machines without a system, and [Installed] has IncusOS on
// every node. All other layers are declared in Go, by a module or by your
// repository. An example is Clustered of [hosaka.cc/virga/cluster], which has
// the cluster formed.
//
// # What a module author does
//
// Declare a layer with [New]. Give it a name, the layer below it, and the
// operations that build it:
//
//	var platform = layer.New("platform", cluster.Clustered,
//		centrals.Setup.With(centrals.SetupArgs{}))
//
// Then list the layer in the Layers of your [hosaka.cc/virga.Setup], with every
// declared layer below it. After that, virga env create --layer platform builds
// the layer, and a test starts from it with [hosaka.cc/virga/harness.Start].
//
// A test can also save the state of its cluster under a name of its own. Such a
// layer is a named layer, and a later test asks for it with [Named].
//
// Read [New] first, and then [Layer].
//
// # Keys
//
// Each layer has a key. The key is a hash of everything that the layer is built
// from: the key of the layer below it, the data that the layer reads and the
// code that builds it. A saved layer is current while Virga computes the same
// key for it. If something that the layer is built from changes, the layer is
// stale and Virga doesn't go back to it. A test that starts from a stale layer
// makes Virga build the layer again.
//
// The key of a layer from [New] changes when one of these changes:
//
//   - the arguments of one of its operations
//   - the file of an external command that carries out one of its operations
//   - the section that the topology has for one of its modules
//   - the Go code of one of its modules, with every package that the code
//     imports, and the Go version
//   - a file of your repository that Virga copies for a test, if one of its
//     modules is a [seam.User], which is a module that works on that copy
//   - the key of the layer below
//
// Here the operations of a layer are the ones that you gave to New, and the two
// that power the cluster off and on, because Virga runs those in every build.
// The modules of a layer are the ones that own one of these operations or take
// part in it.
//
// # What Virga calls
//
// The rest of the package computes and compares the keys, and Virga itself
// calls it. [Wanted] returns a [Manifest] for each layer, which has the key and
// every [Input] that made it. [Diff] and [Explain] say what changed since Virga
// took a snapshot. [Hasher] hashes the Go code. [Check] makes sure that Virga
// can build the layers of a setup.
package layer

import (
	"fmt"
	"regexp"
	"slices"

	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
)

// Layer is one layer of an environment: a name, the layer below it and the
// operations that build it. Make a layer with [New] or [Named], or use [Empty],
// [Installed] or a layer that a module declares.
//
// Compare two layers with ==. Two layers are equal only when they come from the
// same call of [New] or [Named]. So declare a layer once, in a variable of a
// package, and use that variable wherever you name the layer.
//
// The zero Layer is no layer, and its methods panic.
type Layer struct {
	d *declaration
}

// declaration is what New was given. A Layer refers to it, so two layers are equal when they are the same declaration.
type declaration struct {
	name    string
	below   Layer // the zero Layer for Empty
	intents []op.Intent
	named   bool // a test takes it with c.Snapshot
}

// The layers that Virga builds itself. Every other layer is above them.
var (
	// Empty is the lowest layer, with the name "empty". It has the new
	// machines of the environment, which have no system yet, so a test
	// can't start from it.
	Empty = Layer{&declaration{name: "empty"}}

	// Installed is the layer "installed" on Empty. It has IncusOS on every
	// node. Clustered of the package cluster forms the cluster on it.
	Installed = Layer{&declaration{name: "installed", below: Empty}}
)

// validName is a layer name: lower-case letters, digits and hyphens, starting with a letter.
var validName = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// New declares a layer that Virga builds. name is the name of the layer, and
// below is the layer that it is built on. intents are the operations that build
// the layer, each with its arguments, in the order that Virga runs them. The
// With method of an operation makes an intent:
//
//	var Clustered = layer.New("clustered", layer.Installed,
//		Bootstrap.With(BootstrapArgs{}))
//
// To build the layer, Virga goes back to below, starts the cluster, runs each
// operation, stops the cluster and takes a snapshot.
//
// New panics when below is the zero Layer, and it looks at nothing else. Virga
// calls [Check] with the layers of a setup before it runs a command or a test.
// For Check to accept the layer:
//
//   - The name must have lower-case letters, digits and hyphens only, and start
//     with a letter. It can't be "empty" or "installed".
//   - The layer must have one intent or more.
//   - A module of the setup must own the operation of each intent.
//   - The Layers of the setup must list the layer, and they must list below
//     too, unless below is [Empty] or [Installed].
func New(name string, below Layer, intents ...op.Intent) Layer {
	if below.d == nil {
		panic(fmt.Sprintf("layer.New: layer %s is on the zero Layer", name))
	}

	return Layer{&declaration{name: name, below: below, intents: slices.Clone(intents)}}
}

// Named declares a named layer, which is a layer that a test saves and that
// Virga never builds. name is the name of the layer, and below is the layer
// that the test saves it on.
//
// One test saves the layer with [hosaka.cc/virga/harness.Cluster.Snapshot],
// while its cluster runs from below. A later test starts from the layer:
//
//	rejoined := layer.Named("rejoined", cluster.Clustered)
//	c := harness.Start(t, setup, rejoined, nil)
//
// The key of a named layer is made of its name, the key of below and the code
// of the test binary. Start goes back to the snapshot that has this key. If
// there is none, Start fails the test, because Virga can't build the layer.
//
// Don't list a named layer in the Layers of the setup, because [Check] refuses
// it there. The layer below must be [Empty], [Installed] or a layer that Layers
// lists. Named panics when below is the zero Layer.
func Named(name string, below Layer) Layer {
	if below.d == nil {
		panic(fmt.Sprintf("layer.Named: layer %s is on the zero Layer", name))
	}

	return Layer{&declaration{name: name, below: below, named: true}}
}

// Name returns the name of the layer, such as "clustered".
func (l Layer) Name() string {
	return l.d.name
}

// IsNamed reports whether the layer is a named layer, which is a layer from
// [Named] that a test saves and that Virga never builds.
func (l Layer) IsNamed() bool {
	return l.d.named
}

// Below returns the layer that l is built on. For [Empty], which has no layer
// below it, Below returns the zero Layer and false.
func (l Layer) Below() (Layer, bool) {
	return l.d.below, l.d.below.d != nil
}

// Intents returns the operations that build the layer, each with its arguments,
// in the order that Virga runs them. The result is a copy. It is empty for
// [Empty], for [Installed] and for a named layer.
func (l Layer) Intents() []op.Intent {
	return slices.Clone(l.d.intents)
}

// Chain returns l and every layer below it, in the order of the build: [Empty]
// first and l last.
func (l Layer) Chain() []Layer {
	var chain []Layer
	for c, ok := l, true; ok; c, ok = c.Below() {
		chain = append(chain, c)
	}

	slices.Reverse(chain)

	return chain
}

// Check returns an error when Virga can't build one of layers. Virga calls it
// with the Layers and the Modules of a setup, before it runs a command or a
// test. The error names the first layer that Check refuses. Check refuses:
//
//   - a name that [CheckName] refuses
//   - the name of [Empty] or of [Installed]
//   - a named layer, which is a layer from [Named]
//   - a layer without an intent
//   - an intent whose operation no module of modules owns
//   - a layer whose layer below is not Empty, Installed or one of layers
//   - a name that layers has twice
func Check(layers []Layer, modules []module.Module) error {
	seen := map[string]bool{}

	for _, l := range layers {
		err := l.check(layers, modules)
		if err != nil {
			return err
		}

		if seen[l.Name()] {
			return fmt.Errorf("layer %s is listed twice", l.Name())
		}

		seen[l.Name()] = true
	}

	return nil
}

// CheckName returns an error when name can't be the name of a layer. A name has
// lower-case letters, digits and hyphens only, and it starts with a letter.
// CheckName accepts "empty" and "installed", which [Check] refuses for a layer
// of a setup.
func CheckName(name string) error {
	if !validName.MatchString(name) {
		return fmt.Errorf("layer %q: a layer's name is lower-case letters, digits and hyphens, starting with a letter", name)
	}

	return nil
}

// check refuses l when it can't be one of layers.
func (l Layer) check(layers []Layer, modules []module.Module) error {
	err := CheckName(l.Name())
	if err != nil {
		return err
	}

	_, engine := Find(nil, l.Name())

	switch {
	case engine:
		return fmt.Errorf("layer %s: the engine has a layer of that name", l.Name())
	case l.IsNamed():
		return fmt.Errorf("layer %s is one a test takes with c.Snapshot, and a setup lists only layers it builds", l.Name())
	case len(l.d.intents) == 0:
		return fmt.Errorf("layer %s has no intent", l.Name())
	}

	for _, i := range l.d.intents {
		_, _, owned := op.OwnerOf(modules, i.Definition())
		if !owned {
			return fmt.Errorf("layer %s: no module owns its operation %s", l.Name(), i.Definition().Name())
		}
	}

	below, _ := l.Below()
	if below != Empty && below != Installed && !slices.Contains(layers, below) {
		return fmt.Errorf("layer %s is on layer %s, which isn't listed", l.Name(), below.Name())
	}

	return nil
}

// Find returns the layer with the name name. It looks at [Empty], at
// [Installed] and then at layers, and it returns the first that has the name.
// If none has it, Find returns the zero Layer and false.
func Find(layers []Layer, name string) (Layer, bool) {
	for _, l := range append([]Layer{Empty, Installed}, layers...) {
		if l.Name() == name {
			return l, true
		}
	}

	return Layer{}, false
}
