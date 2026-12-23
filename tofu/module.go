// Package tofu is the module that applies a repository's infrastructure code to an environment.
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

// Module runs tofu on the staged copy of the repository.
type Module struct{}

var (
	_ module.Module = Module{}
	_ op.Owner      = Module{}
	_ seam.User     = Module{}
)

// Name is the key of its part in the model.
func (Module) Name() string {
	return moduleName
}

// Reads names incusos, whose part tells an environment from a real cluster.
func (Module) Reads() []string {
	return []string{"incusos"}
}

// Observe is an empty part, since the state it keeps may hold secrets.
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

// Operations are apply.
func (Module) Operations() []op.Definition {
	return []op.Definition{Apply}
}

// StagedCopy marks the module's steps as ones that work on the staged copy.
func (Module) StagedCopy() {}
