package layer_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
)

// mod is a module with no part and no checks that owns ops.
type mod struct {
	name string
	ops  []op.Definition
}

func (m mod) Name() string {
	return m.name
}

func (mod) Reads() []string {
	return nil
}

func (mod) Observe(context.Context, *module.Target, *model.Cluster, json.RawMessage) (any, error) {
	return nil, nil
}

func (mod) DecodePart([]byte) (any, error) {
	return nil, nil
}

func (mod) Checks() []model.NamedCheck {
	return nil
}

func (m mod) Operations() []op.Definition {
	return m.ops
}

// power is a mod that powers a cluster off and on.
type power struct {
	mod
	off, on op.Intent
}

func (p power) PowerOff() op.Intent {
	return p.off
}

func (p power) PowerOn() op.Intent {
	return p.on
}

type args struct {
	Pool string `flag:"pool"`
}

// operation is an operation that plans nothing, in which the modules named takers take part.
func operation(name string, takers ...string) *op.Operation[args] {
	return op.New(op.Spec[args]{
		Name:      name,
		Plan:      func(*plan.Plan, *model.Cluster, args) {},
		TakesPart: func(m module.Module) bool { return slices.Contains(takers, m.Name()) },
	})
}

func TestChain(t *testing.T) {
	clustered := layer.New("clustered", layer.Installed, operation("bootstrap").With(args{}))

	var names []string
	for _, l := range clustered.Chain() {
		names = append(names, l.Name())
	}

	want := []string{"empty", "installed", "clustered"}
	if !slices.Equal(names, want) {
		t.Errorf("Chain() = %v, want %v", names, want)
	}

	below, ok := layer.Empty.Below()
	if ok {
		t.Errorf("Empty.Below() = %s, want none", below.Name())
	}
}

func TestCheck(t *testing.T) {
	bootstrap := operation("bootstrap")
	modules := []module.Module{mod{name: "m", ops: []op.Definition{bootstrap}}}
	boot := bootstrap.With(args{})
	clustered := layer.New("clustered", layer.Installed, boot)
	other := layer.New("other", layer.Installed, boot)

	for _, tc := range []struct {
		name   string
		layers []layer.Layer
		want   string // the layer the error names
	}{
		{"a name twice", []layer.Layer{clustered, layer.New("clustered", layer.Installed, boot)}, "clustered"},
		{"an engine's name", []layer.Layer{layer.New("installed", layer.Empty, boot)}, "installed"},
		{"a dot", []layer.Layer{layer.New("Has.Dot", layer.Installed, boot)}, "Has.Dot"},
		{"a digit first", []layer.Layer{layer.New("9lives", layer.Installed, boot)}, "9lives"},
		{"no intent", []layer.Layer{layer.New("idle", layer.Installed)}, "idle"},
		{"an intent no module owns", []layer.Layer{layer.New("orphaned", layer.Installed, operation("orphan").With(args{}))}, "orphaned"},
		{"a layer below that isn't listed", []layer.Layer{layer.New("above", other, boot)}, "above"},
	} {
		err := layer.Check(tc.layers, modules)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Check = %v, want an error that names %s", tc.name, err, tc.want)
		}
	}

	err := layer.Check([]layer.Layer{clustered, layer.New("platform", clustered, boot)}, modules)
	if err != nil {
		t.Errorf("Check(clustered, platform on clustered) = %v, want nil", err)
	}
}

func TestNamedLayer(t *testing.T) {
	mine := layer.Named("mine", layer.Installed)

	var names []string
	for _, l := range mine.Chain() {
		names = append(names, l.Name())
	}

	if !mine.IsNamed() || layer.Installed.IsNamed() || !slices.Equal(names, []string{"empty", "installed", "mine"}) {
		t.Errorf("Named(mine, installed) is named %t, installed %t, its chain %v, want a named layer on installed", mine.IsNamed(), layer.Installed.IsNamed(), names)
	}

	err := layer.Check([]layer.Layer{mine}, nil)
	if err == nil || !strings.Contains(err.Error(), "mine") || !strings.Contains(err.Error(), "c.Snapshot") {
		t.Errorf("Check(a named layer) = %v, want an error that names mine and c.Snapshot", err)
	}
}

func TestFind(t *testing.T) {
	clustered := layer.New("clustered", layer.Installed, operation("bootstrap").With(args{}))

	for _, want := range []layer.Layer{layer.Empty, layer.Installed} {
		l, ok := layer.Find(nil, want.Name())
		if !ok || l != want {
			t.Errorf("Find(nil, %s) = %v, %v, want the engine's", want.Name(), l, ok)
		}
	}

	l, ok := layer.Find([]layer.Layer{clustered}, "clustered")
	if !ok || l != clustered {
		t.Errorf("Find(clustered) = %v, %v, want the listed one", l, ok)
	}

	l, ok = layer.Find([]layer.Layer{clustered}, "nope")
	if ok {
		t.Errorf("Find(nope) = %s, want nothing", l.Name())
	}
}
