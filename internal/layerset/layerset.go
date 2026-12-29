// Package layerset checks the layers that a setup lists and finds one of them by its name.
package layerset

import (
	"fmt"
	"regexp"
	"slices"

	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
)

// validName is a layer name: lower-case letters, digits and hyphens, starting with a letter.
var validName = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// Check refuses the first of layers that Virga can't build with modules, and a name that layers has twice.
func Check(layers []layer.Layer, modules []module.Module) error {
	seen := map[string]bool{}

	for _, l := range layers {
		err := check(l, layers, modules)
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

// CheckName refuses a name that no layer can have, and accepts those of the engine's layers.
func CheckName(name string) error {
	if !validName.MatchString(name) {
		return fmt.Errorf("layer %q: a layer's name is lower-case letters, digits and hyphens, starting with a letter", name)
	}

	return nil
}

// check refuses l when it can't be one of layers.
func check(l layer.Layer, layers []layer.Layer, modules []module.Module) error {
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
	case len(l.Intents()) == 0:
		return fmt.Errorf("layer %s has no intent", l.Name())
	}

	for _, i := range l.Intents() {
		_, _, owned := op.OwnerOf(modules, i.Definition())
		if !owned {
			return fmt.Errorf("layer %s: no module owns its operation %s", l.Name(), i.Definition().Name())
		}
	}

	below, _ := l.Below()
	if below != layer.Empty && below != layer.Installed && !slices.Contains(layers, below) {
		return fmt.Errorf("layer %s is on layer %s, which isn't listed", l.Name(), below.Name())
	}

	return nil
}

// Find is the first layer named name among the engine's two and then layers.
func Find(layers []layer.Layer, name string) (layer.Layer, bool) {
	for _, l := range append([]layer.Layer{layer.Empty, layer.Installed}, layers...) {
		if l.Name() == name {
			return l, true
		}
	}

	return layer.Layer{}, false
}
