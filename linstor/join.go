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
)

// onControllersVersion ends the name of the gate on a joining node's satellite.
const onControllersVersion = "'s satellite is the controller's version"

// BeforeJoin adds what makes the node a.Node a satellite with its storage,
// before the node joins the cluster. Virga calls it for the plan of virga
// cluster join and for each join of a bootstrap. BeforeJoin adds nothing when
// the topology has no section for linstor.
//
// The gates make sure of four things:
//
//   - The section is valid.
//   - The node has the version of the controller staged.
//   - LINSTOR lists no old storage pool on the node.
//   - The Incus pool on LINSTOR takes the node. The source that the plan joins
//     the node with must be the resource group of the pool, and that group must
//     place volumes on the storage pool that the node gets.
//
// The steps are those that [Module.ClusterFormed] has for the founder, without
// the controller and the Incus pool. They create the IncusOS pool, switch on
// the LINSTOR service, pin the application, register the satellite, wait until
// it is ONLINE, and create the storage pool of LINSTOR. A diskless node gets no
// IncusOS pool and no storage pool.
func (Module) BeforeJoin(p *plan.Plan, c *model.Cluster, a cluster.JoinArgs) {
	s := sectionGate(p, c, "the linstor section, for "+a.Node)
	if s == nil {
		return
	}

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

// OwnDrives returns the drives of node that the IncusOS pool for LINSTOR is on,
// by their names in the topology. They are the Drives of the [Settings]. It
// returns nil for a diskless node, and when the topology has no section for
// linstor. It returns an error when the section isn't valid, as [Settings]
// says.
func (Module) OwnDrives(c *model.Cluster, node string) ([]string, error) {
	s, err := settingsOf(c.Topology)
	if s == nil || s.isDiskless(node) {
		return nil, err
	}

	return s.Drives, nil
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

// matchesControllerIfAny holds when node has the controller's version staged, and while the cluster's Incus uses no controller, as before a bootstrap brings one.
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

// noOldStoragePool holds when node has the IncusOS pool for LINSTOR or LINSTOR lists no storage pool on it, and while the cluster's Incus uses no controller, as before a bootstrap brings one.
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
		case slices.ContainsFunc(incusos.From(c).Nodes[node].Pools, func(p incusos.Pool) bool { return p.Name == settings.OSPool }):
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
