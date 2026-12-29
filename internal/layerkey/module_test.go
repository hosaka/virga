package layerkey_test

import (
	"context"
	"encoding/json"
	"slices"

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
