// Package layer declares the layers of a virtual cluster and computes their keys.
package layer

import (
	"fmt"
	"regexp"
	"slices"

	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
)

// Layer is the state of a whole virtual cluster at one point of its build.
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

// The engine's layers.
var (
	Empty     = Layer{&declaration{name: "empty"}}
	Installed = Layer{&declaration{name: "installed", below: Empty}}
)

// validName is a layer name: lower-case letters, digits and hyphens, starting with a letter.
var validName = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// New declares a layer: its name, the layer below it and the intents that build it, in order. It panics on a zero Layer below.
func New(name string, below Layer, intents ...op.Intent) Layer {
	if below.d == nil {
		panic(fmt.Sprintf("layer.New: layer %s is on the zero Layer", name))
	}

	return Layer{&declaration{name: name, below: below, intents: slices.Clone(intents)}}
}

// Named declares a layer a test takes with c.Snapshot on below, which harness.Start restores and never builds. It panics on a zero below.
func Named(name string, below Layer) Layer {
	if below.d == nil {
		panic(fmt.Sprintf("layer.Named: layer %s is on the zero Layer", name))
	}

	return Layer{&declaration{name: name, below: below, named: true}}
}

// Name is the layer's name.
func (l Layer) Name() string {
	return l.d.name
}

// IsNamed reports whether the layer is one a test takes.
func (l Layer) IsNamed() bool {
	return l.d.named
}

// Below is the layer it is built on, false for Empty.
func (l Layer) Below() (Layer, bool) {
	return l.d.below, l.d.below.d != nil
}

// Intents are what builds the layer, in order.
func (l Layer) Intents() []op.Intent {
	return slices.Clone(l.d.intents)
}

// Chain is the layer and every layer below it, Empty first and l last.
func (l Layer) Chain() []Layer {
	var chain []Layer
	for c, ok := l, true; ok; c, ok = c.Below() {
		chain = append(chain, c)
	}

	slices.Reverse(chain)

	return chain
}

// Check refuses a layer the binary can't build: a name twice, one of the engine's names, a name that isn't lower-case letters, digits and hyphens starting with a letter, a named layer, a layer with no intent, an intent no module owns, and a layer below that isn't the engine's or one of layers.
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

// CheckName refuses a name no layer can have, one that isn't lower-case letters, digits and hyphens starting with a letter.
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

// Find is the layer of that name among the engine's and layers.
func Find(layers []Layer, name string) (Layer, bool) {
	for _, l := range append([]Layer{Empty, Installed}, layers...) {
		if l.Name() == name {
			return l, true
		}
	}

	return Layer{}, false
}
