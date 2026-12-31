package linstor

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/topology"
)

// Imported is what [Import] reads from a model of a cluster: the section of the
// linstor module, and what a topology needs beside it.
type Imported struct {
	// Present is true when the cluster has LINSTOR: its Incus uses a
	// controller, or a member has the application incus-linstor. A program
	// then loads the linstor module for the topology.
	Present bool

	// Section is the section of the linstor module, without the keys that
	// have their default. It is nil when no section is written.
	Section *Settings

	// Pools are the Incus pools on LINSTOR, sorted. The section of the
	// cluster module leaves them out.
	Pools []string

	// Drives are the drives of LINSTOR's IncusOS pool on each node that has
	// one, by the name of the node. It is nil when Section is nil.
	Drives map[string][]topology.Drive

	// Notes say what the section can't express, and why no section was
	// written.
	Notes []string

	// Refusals say why the topology can't describe the cluster.
	Refusals []error

	// Unread is why the controller, its lists or an Incus pool on LINSTOR
	// weren't read. When it is set, only Present is set beside it.
	Unread error
}

// Import reads the section of the linstor module from the model c. It writes a
// section when Incus uses a controller and has one pool with the driver
// linstor.
//
// c must have the parts of the modules cluster, incusos and linstor. Import
// doesn't judge the status of a member, a satellite or a replica.
func Import(c *model.Cluster) Imported {
	s := From(c)
	if s.Controller.Connection == "" && !hasApplication(c) {
		return Imported{}
	}

	got := Imported{Present: true}

	// A section read from half of the controller's answers is a guess.
	switch {
	case s.Controller.Unread != "":
		got.Unread = controllerRead(s)
	case s.Unread != "":
		got.Unread = listsUnread(s)
	}

	if got.Unread != nil {
		return got
	}

	local := cluster.From(c)
	if local.PoolsUnread != "" {
		got.Refusals = []error{fmt.Errorf("the storage pools of the cluster couldn't be read: %s", local.PoolsUnread)}

		return got
	}

	for _, pool := range slices.Sorted(maps.Keys(local.Drivers)) {
		if local.Drivers[pool].Name == driver {
			got.Pools = append(got.Pools, pool)
		}
	}

	if s.Controller.Connection == "" {
		got.Notes = []string{fmt.Sprintf("a member has the application %s and %s is unset, so LINSTOR isn't set up. %s", application, connectionKey, byHand)}

		return got
	}

	err := unlisted(c, s, slices.Sorted(maps.Keys(c.Members)))
	if err != nil {
		got.Refusals = []error{err}

		return got
	}

	switch len(got.Pools) {
	case 0:
		got.withoutSection("Incus has no pool on LINSTOR")
	case 1:
		got.write(c, s, got.Pools[0])
	default:
		got.withoutSection(fmt.Sprintf("Incus has the pools %s on LINSTOR, and a linstor section names one pool", cluster.Enumerated(got.Pools)))
	}

	return got
}

// singleDrive is the IncusOS pool type that a section leaves out for one drive, as the cluster section does.
const singleDrive = "zfs-raid0"

// byHand is what a note says when the import leaves the section to the user.
const byHand = "The linstor section has to be written by hand"

// withoutSection notes why no section was written on a cluster whose Incus uses a controller.
func (got *Imported) withoutSection(why string) {
	got.Notes = append(got.Notes, why+". "+byHand+". Virga refuses a join until it is there")
}

// hasApplication reports whether a member of c has the application of the satellite.
func hasApplication(c *model.Cluster) bool {
	nodes := incusos.From(c).Nodes
	for member := range c.Members {
		_, installed := nodes[member].Applications[application]
		if installed {
			return true
		}
	}

	return false
}

// write puts the section for the Incus pool into got, or says why it can't.
func (got *Imported) write(c *model.Cluster, s *State, pool string) {
	group, known := s.ResourceGroups[pool]
	if !known && s.IncusUnread != "" {
		*got = Imported{Present: true, Unread: incusUnread(s)}

		return
	}

	members := slices.Sorted(maps.Keys(c.Members))

	name, err := sectionStoragePool(s, pool, members)
	if err != nil {
		got.withoutSection(err.Error())

		return
	}

	got.Notes = beyond(c, s, members, name)

	section := Settings{Pool: pool, StoragePool: name, PlaceCount: cmp.Or(s.PlaceCounts[cmp.Or(group, pool)], defaultPlaceCount)}

	var withStorage []string

	section.OSPool, withStorage, section.Diskless, err = underneath(s, name, members)
	if err == nil {
		err = errors.Join(section.checkPoolNames(), section.checkPlaceCount(len(withStorage)))
	}

	if err != nil {
		got.withoutSection(err.Error())

		return
	}

	onDrives, refusals := incusOSPools(c, pool, section.OSPool, withStorage)
	if len(refusals) > 0 {
		got.Refusals = refusals

		return
	}

	first := onDrives[withStorage[0]]
	section.Drives = cluster.DriveNames(section.OSPool, len(first.Drives))

	if len(first.Drives) > 1 || first.Type != singleDrive {
		section.Layout = first.Type
	}

	err = cluster.CheckLayout(pool, section.Drives, section.Layout)
	if err != nil {
		got.withoutSection(err.Error())

		return
	}

	got.Drives = drivesOf(onDrives, section.Drives)
	got.Section = withoutDefaults(section)
}

// sectionStoragePool is the storage pool of LINSTOR that the section of the Incus pool names.
func sectionStoragePool(s *State, pool string, members []string) (string, error) {
	placesOn := s.PlacesOn[pool]
	if len(placesOn) == 1 {
		return placesOn[0], nil
	}

	var names []string

	for _, member := range members {
		for name := range s.Satellites[member].OSPools {
			if len(placesOn) == 0 || slices.Contains(placesOn, name) {
				names = append(names, name)
			}
		}
	}

	slices.Sort(names)

	switch names = slices.Compact(names); len(names) {
	case 1:
		return names[0], nil
	case 0:
		return "", noDataset(s, members)
	}

	return "", fmt.Errorf("the pool %s places volumes on the storage pools %s, and a linstor section names one", pool, cluster.Enumerated(names))
}

// noDataset says why no storage pool of the members is one that a section can name.
func noDataset(s *State, members []string) error {
	var each []string

	for _, member := range members {
		for _, name := range s.Satellites[member].StoragePools {
			each = append(each, name+" on "+member)
		}
	}

	if len(each) == 0 {
		return errors.New("no member has a storage pool in LINSTOR")
	}

	return fmt.Errorf("a linstor section can express a ZFS dataset alone, and no storage pool is one: %s", strings.Join(each, ", "))
}

// underneath is the IncusOS pool under the storage pool name, the members that have it, and those without any storage pool.
func underneath(s *State, name string, members []string) (osPool string, withStorage, without []string, err error) {
	var each []string

	pools := map[string]bool{}

	for _, member := range members {
		satellite := s.Satellites[member]
		under, dataset := satellite.OSPools[name]

		switch {
		case len(satellite.StoragePools) == 0:
			without = append(without, member)

			continue
		case !slices.Contains(satellite.StoragePools, name):
			return "", nil, nil, fmt.Errorf("%s has no storage pool %s and isn't diskless", member, name)
		case !dataset:
			return "", nil, nil, fmt.Errorf("the storage pool %s on %s isn't a ZFS dataset, which is all that a linstor section can express", name, member)
		}

		osPool, pools[under] = under, true
		withStorage = append(withStorage, member)
		each = append(each, under+" on "+member)
	}

	switch {
	case len(withStorage) == 0:
		return "", nil, nil, errors.New("no member has a storage pool in LINSTOR")
	case len(pools) > 1:
		return "", nil, nil, fmt.Errorf("the storage pool %s is on another IncusOS pool from node to node: %s", name, strings.Join(each, ", "))
	}

	return osPool, withStorage, without, nil
}

// beyond are the notes on what LINSTOR has that a section with the storage pool name doesn't say.
func beyond(c *model.Cluster, s *State, members []string, name string) []string {
	var notes []string

	for _, member := range members {
		for _, other := range s.Satellites[member].StoragePools {
			if other != name {
				notes = append(notes, fmt.Sprintf("the linstor section doesn't describe the storage pool %s on %s", other, member))
			}
		}
	}

	for _, node := range slices.Sorted(maps.Keys(s.Satellites)) {
		_, member := c.Members[node]
		if !member {
			notes = append(notes, fmt.Sprintf("LINSTOR lists %s, which isn't a member of the cluster", node))
		}
	}

	return notes
}

// incusOSPools is the IncusOS pool named osPool on each of nodes, and why the section can't name its drives.
func incusOSPools(c *model.Cluster, pool, osPool string, nodes []string) (map[string]incusos.Pool, []error) {
	found := map[string]incusos.Pool{}

	var refusals []error

	for _, node := range nodes {
		n, there := incusos.From(c).Nodes[node]
		i := slices.IndexFunc(n.Pools, func(p incusos.Pool) bool { return p.Name == osPool })

		switch {
		case !there:
			refusals = append(refusals, fmt.Errorf("the model has nothing on IncusOS on %s for pool %s", node, pool))
		case n.Unread != "":
			refusals = append(refusals, fmt.Errorf("IncusOS on %s couldn't be read for pool %s: %s", node, pool, n.Unread))
		case i < 0:
			refusals = append(refusals, fmt.Errorf("IncusOS on %s has no pool %s, which LINSTOR has storage on there", node, osPool))
		default:
			found[node] = n.Pools[i]
		}
	}

	if len(refusals) > 0 {
		return nil, refusals
	}

	return found, unevenDrives(pool, nodes, found)
}

// unevenDrives refuses IncusOS pools that differ between the nodes in the number of drives or in the type.
func unevenDrives(pool string, nodes []string, on map[string]incusos.Pool) []error {
	var refusals []error

	for _, rule := range []struct {
		of        func(incusos.Pool) string
		what, why string
	}{
		{func(p incusos.Pool) string { return strconv.Itoa(len(p.Drives)) }, "number of drives", "A topology names the same drives for a pool on every node"},
		{func(p incusos.Pool) string { return p.Type }, "type", "A topology gives a pool one layout"},
	} {
		var values, each []string

		for _, node := range nodes {
			value := rule.of(on[node])
			values = append(values, value)
			each = append(each, value+" on "+node)
		}

		if len(slices.Compact(values)) > 1 {
			refusals = append(refusals, fmt.Errorf("pool %s has another %s from node to node: %s. %s", pool, rule.what, strings.Join(each, ", "), rule.why))
		}
	}

	return refusals
}

// drivesOf are the drives of each node's IncusOS pool under the names, in the order of their ids.
func drivesOf(on map[string]incusos.Pool, names []string) map[string][]topology.Drive {
	drives := map[string][]topology.Drive{}

	for node, pool := range on {
		for i, path := range slices.Sorted(slices.Values(pool.Drives)) {
			id := strings.TrimPrefix(path, incusos.DriveID(false, topology.Drive{}))
			drives[node] = append(drives[node], topology.Drive{Name: names[i], ID: id})
		}
	}

	return drives
}

// withoutDefaults is s without the keys that have the value the module sets when a section leaves them out.
func withoutDefaults(s Settings) *Settings {
	if s.PlaceCount == defaultPlaceCount {
		s.PlaceCount = 0
	}

	if s.OSPool == defaultPool {
		s.OSPool = ""
	}

	if s.StoragePool == defaultPool {
		s.StoragePool = ""
	}

	return &s
}
