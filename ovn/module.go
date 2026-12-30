// Package ovn is the module of Virga for the OVN networks of a cluster. It
// reads the state of OVN into the model, it has the checks that judge that
// state, and it keeps OVN working through the operations that take a member
// down.
//
// The model is the state of one cluster as Virga read it at one moment, and a
// check is a Go function that judges a model. An operation is a command that
// changes a cluster, such as virga cluster join. It works by a plan with four
// kinds of entries. A gate is a condition on the model that must hold before
// the first step. A step is one change. A wait is a check that must hold within
// a deadline. A postcondition is a check that says that the operation worked.
// If an operation fails, virga operation resume goes on with it, which the
// comments here call a resume.
//
// Two words of OVN are in most comments of this package. A central is a server
// of OVN's two databases, northbound and southbound. The key
// network.ovn.northbound_connection of Incus has an address for each central. A
// chassis is a host that OVN runs networks on, and every member of the cluster
// must be one.
//
// # Adding the module
//
// Add a [Module] to the Modules of your [hosaka.cc/virga.Setup], together with
// [incusos.Module] and [cluster.Module], whose parts of the model it reads:
//
//	Modules: []module.Module{incusos.Module{}, cluster.Module{}, ovn.Module{}},
//
// Virga then has a command for each check, such as virga ovn raft, and virga
// status runs the checks. virga ovn status shows each node's OVN service, the
// centrals and the networks. The module also takes part in virga cluster join,
// virga incusos reboot, virga incusos update, virga cluster poweroff and virga
// cluster poweron. It adds gates, steps and waits to their plans, so that an
// operation doesn't take OVN's databases down, and so that it ends only when
// OVN is complete again. The methods of [Module] say what it adds to each plan.
// On a cluster without OVN it adds nothing.
//
// The package has no operation that installs OVN or creates the centrals. A
// module of your own does that.
//
// # In a module of your own
//
// A module that brings OVN up, or that builds on OVN, uses these names:
//
//   - [From] returns what this module read, as a [State]. Read [State] to learn
//     what Virga knows about the centrals, the chassis, the OVN service of each
//     node and the OVN networks.
//   - [RaftComplete], [ChassisComplete] and [NetworksStarted] are the three
//     checks. Use them as gates, waits and postconditions in a plan of your
//     own, and in a test to make sure that OVN works after an operation.
//     [HasLeader], [ChassisOn] and [NetworksStartedOn] ask for less.
//   - [ServiceEntries] adds the steps that switch on the OVN service of each
//     member, which makes the members chassis.
//
// A module that uses one of them names "ovn" in its Reads.
//
// # Centrals outside the cluster
//
// Virga reads OVN's databases with ovs-appctl and ovn-sbctl, which it runs in
// the instances of the centrals. It finds those instances by the addresses in
// the key of Incus. If no central runs in an instance of this cluster, Virga
// can't read the databases. The Outside of [State] is true then, the checks on
// the databases and the chassis fail, and the module judges only the networks
// in an operation.
package ovn

import (
	"slices"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

// moduleName is the key of the module's part in the model.
const moduleName = "ovn"

// Module is the module of Virga for OVN. Add a Module to the Modules of your
// [hosaka.cc/virga.Setup]. Virga calls its methods, and a module of your own
// doesn't.
//
// Module implements [module.Module]. It also implements these interfaces, which
// Virga looks for on every module:
//
//   - [module.Observer], to read its part of the model, which is a [State].
//   - [module.Checker], for its checks.
//   - [module.StatusOwner], for virga ovn status.
//   - [module.ExecDescriber], because it runs commands in the instances of the
//     centrals when it reads the cluster.
//   - [cluster.Infrastructure], to name the instances of the centrals as
//     instances that the cluster depends on.
//   - [cluster.Joiner], for its part in virga cluster join.
//   - [incusos.Rebooter], for its part in virga incusos reboot and in each
//     reboot of virga incusos update.
//   - [cluster.PowerOffer] and [cluster.PowerOner], for its part in virga
//     cluster poweroff and virga cluster poweron.
//
// The methods for the operations get the plan of the operation and the model
// that Virga made the plan from. They add nothing when the cluster has no OVN,
// which means that the key network.ovn.northbound_connection of Incus is unset.
type Module struct{}

var (
	_ module.Module          = Module{}
	_ module.Observer        = Module{}
	_ module.Checker         = Module{}
	_ module.ExecDescriber   = Module{}
	_ module.StatusOwner     = Module{}
	_ cluster.Infrastructure = Module{}
)

// Name returns "ovn". It is the key of the module's part in the model, and the
// word after virga in the commands of its checks, such as virga ovn raft.
func (Module) Name() string {
	return moduleName
}

// Reads returns "incusos" and "cluster". The module reads the parts of those
// two modules, so the setup must load both, and Virga observes them before this
// one.
func (Module) Reads() []string {
	return []string{"incusos", "cluster"}
}

// DecodePart reads the part of this module from data, which is the JSON that a
// saved model has under "ovn". It returns a *[State], as [Module.Observe] does.
// It returns an error when data has a field that [State] doesn't have.
func (Module) DecodePart(data []byte) (any, error) {
	var s State

	err := model.UnmarshalStrict(data, &s)
	if err != nil {
		return nil, err
	}

	return &s, nil
}

// Checks returns the three checks of the module: ovn.raft is [RaftComplete],
// ovn.chassis is [ChassisComplete] and ovn.networks is [NetworksStarted]. virga
// status runs them, and each one is a command too: virga ovn raft, virga ovn
// chassis and virga ovn networks.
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

// Executes returns the words with which the help of Virga's commands says what
// this module runs when it reads a cluster: ovs-appctl and ovn-sbctl in the
// instances of OVN's centrals. The commands only read, but Incus takes a POST
// request to run them.
func (Module) Executes() string {
	return "runs ovs-appctl and ovn-sbctl in the instances of OVN's centrals. Incus takes a POST request for that, but the commands only read"
}

// Infrastructure returns the instances of the centrals in the model c, each
// instance once. It leaves out a central whose instance Virga doesn't know.
//
// virga cluster poweroff doesn't stop these instances with the apps, so they
// run until their member powers off. virga cluster poweron waits until they run
// before it starts an app.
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
