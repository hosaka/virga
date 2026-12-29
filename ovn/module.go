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
	_ module.Executor        = Module{}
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
	return []model.NamedCheck{
		{
			Name:    "ovn.raft",
			Check:   RaftComplete,
			Summary: "Check that OVN's databases have a leader and all of their servers",
			Covers: `A central is an instance that serves OVN's two databases, northbound and southbound. The
centrals replicate each database among themselves. The check passes when, on every
central, both databases are part of their cluster, name a leader and list one server for
each central.

The check fails on a cluster without OVN, and when the centrals don't run in instances of
this cluster, because Virga can't read their databases then.`,
		},
		{
			Name:    "ovn.chassis",
			Check:   ChassisComplete,
			Summary: "Check that every member takes part in OVN, and no other host does",
			Covers: `A chassis is a host that OVN runs networks on. The check passes when every member has its
OVN service on and OVN lists a chassis for it. OVN must not list a chassis for a host that
isn't a member, such as a node that was removed.

The check fails on a cluster without OVN, and when the centrals, the instances that serve
OVN's databases, don't run in this cluster. Virga can't read the databases then.`,
		},
		{
			Name:    "ovn.networks",
			Check:   NetworksStarted,
			Summary: "Check that every OVN network started on every online member",
			Covers: `The check passes when Incus started every OVN network on every member that is online, and
each network has its port to the uplink there. It leaves out a network whose creation
failed or isn't finished, and it sends no traffic through a network.

The check fails on a cluster without OVN.`,
		},
	}
}

// Executes is how the centrals' databases are read.
func (Module) Executes() string {
	return "runs ovs-appctl and ovn-sbctl in the instances of OVN's centrals. Incus takes a POST request for that, but the commands only read"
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
