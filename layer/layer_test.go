package layer_test

import (
	"slices"
	"testing"

	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
)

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

func TestNamedLayer(t *testing.T) {
	mine := layer.Named("mine", layer.Installed)

	var names []string
	for _, l := range mine.Chain() {
		names = append(names, l.Name())
	}

	if !mine.IsNamed() || layer.Installed.IsNamed() || !slices.Equal(names, []string{"empty", "installed", "mine"}) {
		t.Errorf("Named(mine, installed) is named %t, installed %t, its chain %v, want a named layer on installed", mine.IsNamed(), layer.Installed.IsNamed(), names)
	}
}
