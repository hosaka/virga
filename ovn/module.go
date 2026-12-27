// Package ovn is the module that reads and judges a cluster's OVN.
package ovn

import (
	"slices"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

// moduleName is the key of the module's part in the model.
const moduleName = "ovn"

// Module is Virga's ovn module.
type Module struct{}

var (
	_ module.Module          = Module{}
	_ cluster.Infrastructure = Module{}
)

// Name is the key of its part in the model.
func (Module) Name() string {
	return moduleName
}

// Reads names incusos and cluster, so it observes after them.
func (Module) Reads() []string {
	return []string{"incusos", "cluster"}
}

// DecodePart reads the part from a recorded model, refusing a field it doesn't know.
func (Module) DecodePart(data []byte) (any, error) {
	var s State

	err := model.UnmarshalStrict(data, &s)
	if err != nil {
		return nil, err
	}

	return &s, nil
}

// Checks are ovn.raft, ovn.chassis and ovn.networks.
func (Module) Checks() []model.NamedCheck {
	return []model.NamedCheck{{Name: "ovn.raft", Check: RaftComplete}, {Name: "ovn.chassis", Check: ChassisComplete}, {Name: "ovn.networks", Check: NetworksStarted}}
}

// Infrastructure are the instances of the centrals, those whose instance is known.
func (Module) Infrastructure(c *model.Cluster) []cluster.Instance {
	var instances []cluster.Instance

	for _, central := range From(c).Centrals {
		i := cluster.Instance{Project: central.Project, Name: central.Instance}
		if i.Name != "" && !slices.ContainsFunc(instances, named(i)) {
			instances = append(instances, i)
		}
	}

	return instances
}

// named is whether an instance has the project and the name of i.
func named(i cluster.Instance) func(cluster.Instance) bool {
	return func(other cluster.Instance) bool { return other.Project == i.Project && other.Name == i.Name }
}
