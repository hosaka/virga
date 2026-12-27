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

// ControllerHost is a module that brings the LINSTOR controller, since where it runs is the repository's to decide.
type ControllerHost interface {
	// Controller adds what makes storage.linstor.controller_connection name a controller that answers at the satellites' version. a.Founder is set whether --founder named it or not.
	Controller(p *plan.Plan, c *model.Cluster, a cluster.BootstrapArgs)
}

var (
	_ cluster.Bootstrapper = Module{}
	_ op.Through           = Module{}
)

// TakesPartThrough reports whether m brings the controller in a bootstrap, or upgrades it in an update.
func (Module) TakesPartThrough(d op.Definition, m module.Module) bool {
	_, hosts := m.(ControllerHost)
	_, upgrades := m.(ControllerUpgrader)

	return hosts && d == cluster.Bootstrap || upgrades && d == incusos.Update
}

// ClusterFormed brings the founder's satellite up, has the repository's modules bring the controller, and creates the pools on the founder.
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
	s, err := SettingsOf(c.Topology)
	if s == nil && err == nil {
		return nil
	}

	p.Gate(name, func(c *model.Cluster) error {
		_, err := SettingsOf(c.Topology)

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

// Version is the one satellite version every member of c has staged, every node before there are members, and an error that names the nodes when they differ or one is unread.
func Version(c *model.Cluster) (string, error) {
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
		on := From(c).Members[node].Staged
		differ = differ || (version != "" && on != version)
		version = on
		each = append(each, node+" "+on)
	}

	if differ {
		return "", fmt.Errorf("%w: %s", errVersionsDiffer, strings.Join(each, ", "))
	}

	return version, nil
}

// controllerWait waits for the controller the cluster's Incus uses, and says how to go on while it uses none.
func controllerWait(c *model.Cluster) plan.Wait {
	version, _ := Version(c) // a gate refuses the plan without one

	return plan.Wait{
		Name: "the controller answers",
		Check: func(c *model.Cluster) error {
			err := ControllerAnswers(c)
			if errors.Is(err, errUnset) {
				return unset(version)
			}

			return err
		},
		Deadline: controllerDeadline,
	}
}

// unset is errUnset with what gets past it, a controller of version.
func unset(version string) error {
	return fmt.Errorf("%w. Set it to the address of a controller of version %s, incus config set <remote>: %s=http://<address>:%s, and resume the operation", errUnset, version, connectionKey, controllerPort)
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
		errs = append(errs, satelliteOnline(s, member))
	}

	return report(errs)
})
