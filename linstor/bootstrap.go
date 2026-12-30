package linstor

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
)

// ControllerHost is a module that brings the LINSTOR controller in virga
// cluster bootstrap. The linstor module doesn't bring the controller, because
// the repository decides where the controller runs.
//
// Implement ControllerHost on a module of your own. The linstor module then
// calls Controller when it adds its own part to the plan of the bootstrap. The
// module needs nothing else to take part in the bootstrap.
type ControllerHost interface {
	// Controller adds to p the steps and the waits that bring the
	// controller. When they are done, the key
	// storage.linstor.controller_connection of Incus must name a controller
	// that answers and that runs the version of the satellites. After these
	// entries, the linstor module waits up to 5 minutes for such a
	// controller.
	//
	// c is the model that the plan is made from, and StagedVersion returns
	// the version of the satellites for it. A gate of the linstor module
	// refuses the plan when the nodes don't have one version staged, so
	// Controller can ignore the error of StagedVersion.
	//
	// a has the arguments of the command. a.Founder is always set, also
	// when --founder didn't name the founder.
	//
	// The entries run when the founder is the only member of the cluster
	// and Incus has no pool on LINSTOR yet.
	Controller(p *plan.Plan, c *model.Cluster, a cluster.BootstrapArgs)
}

var (
	_ cluster.Bootstrapper = Module{}
	_ op.Through           = Module{}
)

// TakesPartThrough reports whether the module m takes part in the operation d
// through the linstor module. It reports true when d is [cluster.Bootstrap] and
// m is a [ControllerHost], and when d is [incusos.Update] and m is a
// [ControllerUpgrader]. Virga calls it to find the modules that work in an
// operation.
func (Module) TakesPartThrough(d op.Definition, m module.Module) bool {
	_, hosts := m.(ControllerHost)
	_, upgrades := m.(ControllerUpgrader)

	return hosts && d == cluster.Bootstrap || upgrades && d == incusos.Update
}

// ClusterFormed adds what brings LINSTOR up on the founder to the plan of virga
// cluster bootstrap. Virga calls it when it makes that plan. a.Founder is the
// founder. ClusterFormed adds nothing when the topology has no section for
// linstor.
//
// The gates make sure that the section is valid, that every node has the
// application incus-linstor with one version of the satellite staged, and that
// LINSTOR lists no old storage pool on the founder. Then the steps and the
// waits come in this order:
//
//   - Create the IncusOS pool for LINSTOR on the drives of the founder. A drive
//     that --wipe names is erased first.
//   - Switch on the LINSTOR service of the founder, and pin the application
//     incus-linstor so that the satellite stays at its version.
//   - Run the entries of each [ControllerHost], and wait up to 5 minutes until
//     [ControllerAnswers] passes.
//   - Register the founder in LINSTOR as a satellite, wait up to 2 minutes
//     until the satellite is ONLINE, and create the storage pool of LINSTOR on
//     the founder.
//   - Create the Incus pool on LINSTOR.
//
// A diskless founder gets no IncusOS pool and no storage pool. The
// postcondition is that the satellite of every member is ONLINE.
func (Module) ClusterFormed(p *plan.Plan, c *model.Cluster, a cluster.BootstrapArgs) {
	s := sectionGate(p, c, "the linstor section")
	if s == nil {
		return
	}

	p.Gate("every node runs "+application, func(c *model.Cluster) error { return withApplication(unstaged(c, everyNode(c))...) })
	p.Gate("one satellite version", func(c *model.Cluster) error {
		_, err := versionOn(c, everyNode(c))

		return err
	})
	p.Gate("LINSTOR lists no old storage pool on "+a.Founder, unjudgedWithout(firstJoining(c, a.Founder)+onControllersVersion, noOldStoragePool(s, a.Founder)))

	storageEntries(p, c, s, a.Founder, a.Wipe)
	p.Step(enableStep(c, a.Founder))
	p.Step(pinStep(c, a.Founder))

	for _, h := range plan.Hooks[ControllerHost](p) {
		h.Controller(p, c, a)
	}

	p.Wait(controllerWait(c))
	satelliteEntries(p, c, s, a.Founder)
	p.Step(incusPoolStep(c, a.Founder, s))

	p.Post("every member's satellite is online", everySatelliteOnline)
}

// firstJoining is the node a bootstrap on founder joins first, "" when there is no other.
func firstJoining(c *model.Cluster, founder string) string {
	for _, n := range c.Topology.Nodes {
		if n.Name != founder {
			return n.Name
		}
	}

	return ""
}

// sectionGate adds the gate name over the topology's linstor section, none without a section. The settings are nil then, and when the gate fails on c.
func sectionGate(p *plan.Plan, c *model.Cluster, name string) *Settings {
	s, err := settingsOf(c.Topology)
	if s == nil && err == nil {
		return nil
	}

	p.Gate(name, func(c *model.Cluster) error {
		_, err := settingsOf(c.Topology)

		return err
	})

	return s
}

// withApplication is the report of errs, with how a node gets the application when one of them is that a node has no satellite staged.
func withApplication(errs ...error) error {
	err := report(errs)
	if !errors.Is(errors.Join(errs...), errNoneStaged) {
		return err
	}

	return fmt.Errorf("%w. A node without the application %s gets it with POST /1.0/applications on its IncusOS API, or from an image virga incusos media builds for this topology", err, application)
}

// everyNode are the nodes of c by name, those that are no members too.
func everyNode(c *model.Cluster) []string {
	return slices.Sorted(maps.Keys(c.Nodes))
}

// unstaged are why the staged satellite of one of nodes isn't known, for each such node.
func unstaged(c *model.Cluster, nodes []string) []error {
	var errs []error

	for _, node := range nodes {
		_, err := staged(From(c), node)
		if err != nil {
			errs = append(errs, err)
		}
	}

	return errs
}

// StagedVersion returns the version of the satellite that every member of c has
// staged, such as "1.35.3". This is the version that the controller must run.
// When c has no member yet, StagedVersion looks at every node of c.
//
// It returns an error when the staged satellite of one of them isn't known, and
// when they don't all have the same version staged. The error names the nodes.
// StagedVersion reads the model only, and it panics when c has no part of the
// linstor module.
func StagedVersion(c *model.Cluster) (string, error) {
	members := slices.Sorted(maps.Keys(c.Members))
	if len(members) == 0 {
		return versionOn(c, everyNode(c))
	}

	return versionOn(c, members)
}

// versionOn is the one satellite version nodes have staged, or why there is none.
func versionOn(c *model.Cluster, nodes []string) (string, error) {
	err := report(unstaged(c, nodes))
	if err != nil {
		return "", err
	}

	var each []string

	version, differ := "", false

	for _, node := range nodes {
		on := From(c).Nodes[node].Staged
		differ = differ || (version != "" && on != version)
		version = on
		each = append(each, node+" "+on)
	}

	if differ {
		return "", fmt.Errorf("%w: %s", errVersionsDiffer, strings.Join(each, ", "))
	}

	return version, nil
}

// controllerAnswers names the wait for the controller, and the setup's gate on it.
const controllerAnswers = "the controller answers"

// controllerWait waits for the controller the cluster's Incus uses, and says how to go on while it uses none.
func controllerWait(c *model.Cluster) plan.Wait {
	version, _ := StagedVersion(c) // a gate refuses the plan without one

	return plan.Wait{
		Name: controllerAnswers,
		Check: func(c *model.Cluster) error {
			return withWay(ControllerAnswers(c), version, onResume)
		},
		Deadline: controllerDeadline,
	}
}

// withWay is err, and with unset's way past it when it is errUnset.
func withWay(err error, version, next string) error {
	if errors.Is(err, errUnset) {
		return unset(version, next)
	}

	return err
}

// unset is errUnset with what gets past it, a controller of version, "" for one that isn't known, and then next.
func unset(version, next string) error {
	of := "version " + version
	if version == "" {
		of = "the satellites' version"
	}

	return fmt.Errorf("%w. Set it to the address of a controller of %s, incus config set <remote>: %s=http://<address>:%s, and %s", errUnset, of, connectionKey, controllerPort, next)
}

// everySatelliteOnline holds when every member's satellite is ONLINE.
var everySatelliteOnline = onCluster(func(c *model.Cluster, s *State) error {
	err := listsRead(c, s)
	if err != nil {
		return err
	}

	members, err := c.MemberNames()
	if err != nil {
		return err
	}

	var errs []error
	for _, member := range members {
		errs = append(errs, satelliteOnline(c, s, member))
	}

	return report(errs)
})
