package linstor

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/plan"
)

var _ cluster.Bootstrapper = Module{}

// ClusterFormed adds the gate "the linstor section" to the plan of virga
// cluster bootstrap. The gate refuses the plan when the section isn't valid, so
// the user learns that before the cluster is formed. ClusterFormed adds nothing
// when the topology has no section for linstor.
//
// A bootstrap brings no LINSTOR to the founder. It forms the cluster, and
// [Setup] brings LINSTOR to the members afterwards. While Incus uses no
// controller in the model c, as before every first bootstrap, the plan has a
// note that says so.
//
// Virga calls ClusterFormed when it makes the plan. The part of the other nodes
// is [Module.BeforeJoin].
func (Module) ClusterFormed(p *plan.Plan, c *model.Cluster, _ cluster.BootstrapArgs) {
	s := sectionGate(p, c, "the linstor section")
	if s != nil && From(c).Controller.Connection == "" {
		p.Note(waitsForSetup("the cluster forms", "Its satellites wait"))
	}
}

// waitsForSetup says that an operation leaves LINSTOR to the setup, since the key is unset: what happens without LINSTOR, then which satellites wait.
func waitsForSetup(happens, wait string) string {
	return fmt.Sprintf("%s is unset, so %s without LINSTOR. %s for virga linstor setup, which needs LINSTOR's controller", connectionKey, happens, wait)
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

// everySatelliteOnline holds when every member's satellite is ONLINE. It says of the members that LINSTOR doesn't list what Synced says.
var everySatelliteOnline = onCluster(func(c *model.Cluster, s *State) error {
	err := listsRead(c, s)
	if err != nil {
		return err
	}

	members, err := c.MemberNames()
	if err != nil {
		return err
	}

	errs := []error{membersListed(c, s, members)}

	for _, member := range members {
		if membersListed(c, s, []string{member}) == nil {
			errs = append(errs, satelliteOnline(c, s, member))
		}
	}

	return report(errs)
})
