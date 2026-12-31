package linstor

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/plan"
)

var (
	_ cluster.Joiner           = Module{}
	_ cluster.MemberConfigurer = Module{}
	_ cluster.DriveOwner       = Module{}
	_ cluster.WipeRefuser      = Module{}
)

// onControllersVersion ends the name of the gate on a joining node's satellite.
const onControllersVersion = "'s satellite is the controller's version"

// BeforeJoin adds the part of the module that comes before the node a.Node
// joins the cluster. Virga calls it for the plan of virga cluster join and for
// each join of a bootstrap.
//
// The part depends on the key storage.linstor.controller_connection of Incus,
// on the members of the cluster and on the section for linstor in the topology.
// BeforeJoin reads all of them in c, which is the model that the plan is made
// from.
//
// When the topology has no section, BeforeJoin adds at most one gate and no
// step. It adds the gate while the key is set and the node is no member of the
// cluster in c. The gate refuses the join, because the plan has no step that
// registers the node with LINSTOR. The error says to write the section. The
// gate holds once the node is a member, or while the key is unset.
//
// The rest of this comment is about a topology with the section.
//
// While the key is unset, the node joins without LINSTOR, and [Setup] brings
// LINSTOR to it later. BeforeJoin then adds two gates and no step. In virga
// cluster join it also adds a note that the satellite of the node waits for the
// setup. The gates make sure of these things:
//
//   - The section is valid.
//   - The key is still unset when the gates are judged. If somebody set it
//     after the plan was made, the join can fail, because Incus mounts its pool
//     on LINSTOR only on a node with a satellite, and the plan has no step that
//     makes one. The error says to abandon the operation and to run it again.
//     This gate also holds when the node is a member of the cluster by then.
//     Its join is done, and [Setup] brings LINSTOR to it.
//
// While the key is set, Incus uses a controller. If the node is a member of the
// cluster in c already, as in a bootstrap that somebody runs again, BeforeJoin
// adds only the gate that the section is valid. [Setup] brings LINSTOR to the
// members.
//
// If the node is no member in c, BeforeJoin adds what makes the node a
// satellite with its storage before it joins. The gates make sure of four
// things:
//
//   - The section is valid.
//   - The node has the version of the controller staged.
//   - LINSTOR lists no old storage pool on the node.
//   - The Incus pool on LINSTOR takes the node. The source that the plan joins
//     the node with must be the resource group of the pool, and that group must
//     place volumes on the storage pool that the node gets.
//
// The steps are those that [Entries] has for a member. They create the IncusOS
// pool, switch on the LINSTOR service, pin the application, register the
// satellite, wait until it is ONLINE, and create the storage pool of LINSTOR. A
// diskless node gets no IncusOS pool and no storage pool.
func (Module) BeforeJoin(p *plan.Plan, c *model.Cluster, a cluster.JoinArgs) {
	s := sectionGate(p, c, "the linstor section, for "+a.Node)
	_, member := c.Members[a.Node]
	_, written := c.Topology.Modules[moduleName]

	switch {
	case !written && !member && From(c).Controller.Connection != "":
		p.Gate("LINSTOR has a section, for "+a.Node, noSectionWhileSet(a.Node))
	case s == nil:
	case From(c).Controller.Connection == "":
		joinWithoutLINSTOR(p, a.Node)
	case !member:
		joinWithLINSTOR(p, c, s, a)
	}
}

// joinWithoutLINSTOR adds the part of node's join to a cluster whose Incus uses no controller. A bootstrap has the note once, from ClusterFormed.
func joinWithoutLINSTOR(p *plan.Plan, node string) {
	p.Gate("LINSTOR has no controller yet, for "+node, noControllerYet(node))

	if !cluster.Bootstraps(p) {
		p.Note(waitsForSetup(node+" joins", "Its satellite waits"))
	}
}

// noControllerYet refuses a plan that joins node without LINSTOR's steps once the cluster's Incus uses a controller. The join of a member is done, and the setup brings its LINSTOR.
func noControllerYet(node string) model.Check {
	return func(c *model.Cluster) error {
		_, joined := c.Members[node]
		if joined || From(c).Controller.Connection == "" {
			return nil
		}

		return fmt.Errorf("the plan joins %s without LINSTOR's steps, since %s was unset when it was made, and the key is set now. Abandon the operation and run it again. The new plan makes %s a satellite first", node, connectionKey, node)
	}
}

// noSectionWhileSet refuses a plan that joins node without a linstor section while the cluster's Incus uses a controller. The join of a member is done.
func noSectionWhileSet(node string) model.Check {
	return func(c *model.Cluster) error {
		_, joined := c.Members[node]
		if joined || From(c).Controller.Connection == "" {
			return nil
		}

		return fmt.Errorf("%s can't join: %s is set and the topology has no linstor section, so the join can't register %s with LINSTOR. Write the section, and run this again", node, connectionKey, node)
	}
}

// joinWithLINSTOR adds what makes a.Node a satellite with its storage, on a cluster whose Incus uses a controller.
func joinWithLINSTOR(p *plan.Plan, c *model.Cluster, s *Settings, a cluster.JoinArgs) {
	version, matches := a.Node+onControllersVersion, matchesControllerIfAny(a.Node)

	first := firstGate(p, func(name string) bool { return strings.HasSuffix(name, onControllersVersion) })
	if first == "" {
		first = version
		p.Gate(version, withUnread(matches))
	} else {
		p.Gate(version, unjudgedWithout(first, matches))
	}

	p.Gate("LINSTOR lists no old storage pool on "+a.Node, unjudgedWithout(first, noOldStoragePool(s, a.Node)))

	onPool := fmt.Sprintf("the pool %s ", s.Pool)
	joins := joinsWithGroup(c, s, a.Node, firstGate(p, func(name string) bool { return strings.HasPrefix(name, onPool) }))

	if s.isDiskless(a.Node) {
		p.Gate(onPool+"has a source for "+a.Node, joins)
	} else {
		p.Gate(onPool+"can place on "+a.Node, unjudgedWithout(first, placesOnStoragePool(s, a.Node, "a join", joins)))
	}

	storageEntries(p, c, s, a.Node, a.Wipe)
	p.Step(enableStep(c, a.Node))
	p.Step(pinStep(c, a.Node))
	satelliteEntries(p, c, s, a.Node)
}

// AfterJoin adds nothing. The module does all of its work for a join in
// [Module.BeforeJoin].
func (Module) AfterJoin(*plan.Plan, *model.Cluster, cluster.JoinArgs) {}

// MemberConfig returns the key that Incus takes from a node as it joins, for
// the Incus pool on LINSTOR. The key is the source of the pool, and its value
// is the resource group of the pool in LINSTOR. While the model has no resource
// group for the pool, the value is the name of the pool. A diskless node gets
// the same key.
//
// MemberConfig returns nil when the topology has no valid section for linstor.
func (Module) MemberConfig(c *model.Cluster, _ cluster.JoinArgs) []api.ClusterMemberConfigKey {
	s, err := settingsOf(c.Topology)
	if s == nil || err != nil {
		return nil
	}

	return []api.ClusterMemberConfigKey{{Entity: "storage-pool", Name: s.Pool, Key: sourceKey, Value: sourceOf(c, s.Pool)}}
}

// sourceOf is a member's source of the Incus pool on LINSTOR, its resource group, named after the pool while the model has none.
func sourceOf(c *model.Cluster, pool string) string {
	return cmp.Or(From(c).ResourceGroups[pool], pool)
}

// OwnDrives returns the drives of node that a join creates the IncusOS pool for
// LINSTOR on, by their names in the topology. They are the Drives of the
// [Settings].
//
// OwnDrives returns nil while the key storage.linstor.controller_connection of
// Incus is unset. A join and a bootstrap then create no pool for LINSTOR, so
// they must not accept --wipe for its drives. [Setup] creates the pool and
// takes --wipe itself. OwnDrives also returns nil for a diskless node, and when
// the topology has no section for linstor.
//
// It returns an error when the section isn't valid, as [Settings] says.
func (Module) OwnDrives(c *model.Cluster, node string) ([]string, error) {
	s, err := settingsOf(c.Topology)
	if s == nil || s.isDiskless(node) || From(c).Controller.Connection == "" {
		return nil, err
	}

	return s.Drives, nil
}

// RefuseWipe returns an error for a drive of the linstor section when [Setup]
// takes --wipe for that drive, and a join and a bootstrap don't. The error
// names the command virga linstor setup. This is so in two cases:
//
//   - The key storage.linstor.controller_connection of Incus is unset. A join
//     and a bootstrap then create no pool for LINSTOR.
//   - The key is set, and node is a member of the cluster already and has no
//     IncusOS pool for LINSTOR, because the setup didn't run yet. No bootstrap
//     and no join creates that pool on a member.
//
// RefuseWipe returns nil for every other drive, for a diskless node, and when
// the topology has no valid section for linstor.
func (Module) RefuseWipe(c *model.Cluster, node, drive string) error {
	s, err := settingsOf(c.Topology)
	if s == nil || err != nil {
		return nil // OwnDrives gives the error of a wrong section
	}

	hasDrive := !s.isDiskless(node) && slices.Contains(s.Drives, drive)
	if !hasDrive || !leftToSetup(c, s, node) {
		return nil
	}

	return fmt.Errorf("%s:%s is a drive of the linstor section, and virga linstor setup creates its pool. Give --wipe %s:%s to that command", node, drive, node, drive)
}

// leftToSetup reports whether the setup is what takes --wipe for node's drives for LINSTOR. No bootstrap and no join creates the IncusOS pool while the key is unset, nor on a member. Whether a member has the pool shows once it is ready.
func leftToSetup(c *model.Cluster, s *Settings, node string) bool {
	_, member := c.Members[node]

	return From(c).Controller.Connection == "" || member && incusos.NodeReady(node)(c) == nil && !hasOSPool(c, s, node)
}

// hasOSPool reports whether node has the IncusOS pool for LINSTOR.
func hasOSPool(c *model.Cluster, s *Settings, node string) bool {
	return slices.ContainsFunc(incusos.From(c).Nodes[node].Pools, func(p incusos.Pool) bool { return p.Name == s.OSPool })
}

// firstGate is the first of p's gates whose name is one of those named, "" before there is one. The later ones wait on it for a reason they all have.
func firstGate(p *plan.Plan, named func(name string) bool) string {
	for _, g := range p.Gates() {
		if named(g.Name) {
			return g.Name
		}
	}

	return ""
}

// withUnread is check, whose failure has why the controller gave no answer or no lists beside a reason of its own.
func withUnread(check model.Check) model.Check {
	return func(c *model.Cluster) error {
		err, s := check(c), From(c)
		if err == nil || gaveNothing(err) || s.Unread == "" {
			return err
		}

		return report([]error{listsUnread(s), err})
	}
}

// matchesControllerIfAny holds when node has the controller's version staged, and while the cluster's Incus uses no controller, which the step that registers node refuses.
func matchesControllerIfAny(node string) model.Check {
	return func(c *model.Cluster) error {
		s := From(c)
		if s.Controller.Connection == "" {
			return nil
		}

		version, err := staged(s, node)
		if err != nil {
			return withApplication(err)
		}

		err = StagedMatchesController(node)(c)
		if err == nil || s.Controller.Unread != "" {
			return err
		}

		// LINSTOR's database goes back to an older controller only from a copy.
		upgrade := ""
		if older(s.Controller.Version, version) {
			upgrade = ", or the controller upgraded to " + version
		}

		return fmt.Errorf("%w. The join needs %s to have %s staged%s", err, node, s.Controller.Version, upgrade)
	}
}

// noOldStoragePool holds when node has the IncusOS pool for LINSTOR or LINSTOR lists no storage pool on it, and while the cluster's Incus uses no controller, as before the steps of a plan bring one.
func noOldStoragePool(settings *Settings, node string) model.Check {
	return func(c *model.Cluster) error {
		s := From(c)

		if s.Controller.Connection == "" {
			return nil
		}

		// A node that isn't ready may still have to import its pools.
		err := incusos.NodeReady(node)(c)
		if err != nil {
			return fmt.Errorf("Virga can't tell whether %s has the IncusOS pool %s: %w", node, settings.OSPool, err)
		}

		switch {
		case hasOSPool(c, settings, node):
			return nil
		case s.Unread != "":
			return fmt.Errorf("Virga can't tell whether LINSTOR still lists an old storage pool on %s: %w", node, listsUnread(s))
		case !hasPool(s.Satellites[node].StoragePools, settings.StoragePool):
			return nil
		}

		wipe := fmt.Sprintf(", with --wipe %s:<drive> for a drive that still holds the old pool", node)
		if settings.isDiskless(node) {
			wipe = "" // the gate topology refuses it
		}

		return fmt.Errorf("LINSTOR lists the storage pool %s on %s, and %s has no IncusOS pool %s. For data that exists nowhere else, import the old pool with its key, POST /1.0/system/storage/:import-pool, and run this again. Otherwise remove LINSTOR's entry and its replicas there with linstor node lost %s on the controller, and run this again%s",
			settings.StoragePool, node, node, settings.OSPool, node, wipe)
	}
}

// joinsWithGroup holds when the source that planned has for node is the resource group of the Incus pool, which Incus refuses any other for, and once node is a member. It waits on the gate first unless that is "".
func joinsWithGroup(planned *model.Cluster, settings *Settings, node, first string) model.Check {
	return func(c *model.Cluster) error {
		s, source := From(c), sourceOf(planned, settings.Pool)
		group, read := s.ResourceGroups[settings.Pool]
		_, joined := c.Members[node]

		var err error

		switch {
		case joined:
			return nil
		case read && group != source:
			err = fmt.Errorf("the plan joins %s with the source %s for the pool %s, but the pool's resource group is %s now, so Incus would refuse the join. Abandon the operation and run it again. The new plan has the right group", node, source, settings.Pool, group)
		default:
			err = groupKnown(s, settings.Pool)
		}

		if first == "" {
			return err
		}

		return model.Unjudged(err, first)
	}
}

// groupKnown holds when the resource group of the Incus pool named pool was read, and when Incus was read and has no such pool.
func groupKnown(s *State, pool string) error {
	_, read := s.ResourceGroups[pool]
	if !read && s.IncusUnread != "" {
		return fmt.Errorf("the resource group of the pool %s isn't known, %w", pool, incusUnread(s))
	}

	return nil
}

// placesOnStoragePool holds when known does and the resource group of the Incus pool places on the storage pool that giver, a join or the setup, gives node, or the controller's lists have no word on the group.
func placesOnStoragePool(settings *Settings, node, giver string, known model.Check) model.Check {
	return func(c *model.Cluster) error {
		err := known(c)
		if err != nil {
			return err
		}

		s := From(c)
		if s.Unread != "" {
			return fmt.Errorf("Virga can't tell whether the pool %s can place on %s: %w", settings.Pool, node, listsUnread(s))
		}

		places := s.PlacesOn[settings.Pool]
		if len(places) == 0 || hasPool(places, settings.StoragePool) {
			return nil
		}

		named, way := "pool "+places[0], "Name it"
		if len(places) > 1 {
			named, way = "pools "+strings.Join(places, " and "), "Name one of them"
		}

		return fmt.Errorf("the pool %s places on LINSTOR's storage %s, and %s gives %s one named %s, which %s would never place on. %s in the linstor section, storage_pool: %s, with os_pool for the IncusOS pool it is on",
			settings.Pool, named, giver, node, settings.StoragePool, settings.Pool, way, places[0])
	}
}
