package cluster

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/topology"
)

// Imported is what [Import] reads from a model of a cluster: the section of the
// cluster module, and what a topology needs beside it.
type Imported struct {
	// Settings is the section of the cluster module. Its Pools and its
	// Networks are sorted by name.
	Settings

	// Drives are the drives that the Pools are on, by the name of the node.
	Drives map[string][]topology.Drive

	// LeftOut are the pools that the section doesn't get, sorted by name.
	LeftOut []LeftOutPool

	// Quotas has one sentence for each volume of a pool whose volumes don't
	// all have the same quota. Such a pool has no LocalQuota.
	Quotas []string

	// LeftOutNetworks are the physical networks that the section doesn't
	// get, sorted by name.
	LeftOutNetworks []LeftOutNetwork

	// Refusals say why the topology can't describe the cluster. A pool with
	// a refusal is not in Pools.
	Refusals []error
}

// LeftOutPool is a storage pool of the cluster that the section of the cluster
// module doesn't list.
type LeftOutPool struct {
	// Name is the name of the pool.
	Name string

	// Driver is the storage driver of the pool.
	Driver string

	// Sources has the source of the pool on each member, by the name of the
	// member. It is nil when every member has the same source.
	Sources map[string]string
}

// LeftOutNetwork is a physical network of the cluster that the section of the
// cluster module doesn't list, because it isn't Created for the cluster, or
// because the members don't all have one parent that was read.
type LeftOutNetwork struct {
	// Name is the name of the network.
	Name string

	// Status is the status of the network for the cluster, as
	// NetworkStatuses of the [State] has it. It is "Created" when the model has
	// none.
	Status string

	// Parents has the parent of the network on each member on which it was
	// read, by the name of the member. It is "" on a member that has none.
	Parents map[string]string

	// Unread has each member whose parent wasn't read, with the reason, which
	// is "" when the model has none. It is nil when every parent was read.
	Unread map[string]string
}

// Import reads the section of the cluster module from the model c. The section
// lists each pool with the driver zfs, apart from IncusOS's pool local and the
// pools in skip, which are the Incus pools that another module owns. It also
// lists each physical network that is Created for the cluster and has one
// parent, which was read on every member.
//
// c must have the parts of the modules cluster and incusos. A part of the
// cluster that couldn't be read gives a refusal. Import doesn't judge the
// status of a member.
func Import(c *model.Cluster, skip []string) Imported {
	s := From(c)
	got := Imported{Drives: map[string][]topology.Drive{}}

	if s.PoolsUnread != "" {
		got.Refusals = []error{fmt.Errorf("the storage pools of the cluster couldn't be read: %s", s.PoolsUnread)}

		return got
	}

	members := slices.Sorted(maps.Keys(c.Members))
	got.addNetworks(s, members)

	taken := map[string]bool{} // the names of the drives

	for _, name := range slices.Sorted(maps.Keys(s.Pools)) {
		sources, refusals := sourcesOf(name, s.Pools[name], members)
		if len(refusals) > 0 {
			got.Refusals = append(got.Refusals, refusals...)

			continue
		}

		driver := s.Drivers[name].Name
		if name == localPool || driver != "zfs" || slices.Contains(skip, name) {
			got.LeftOut = append(got.LeftOut, leftOutPool(name, driver, sources))

			continue
		}

		got.add(c, name, members, sources, taken)
	}

	return got
}

// addNetworks puts each physical network that the section can describe into it, and leaves the others out.
func (got *Imported) addNetworks(s *State, members []string) {
	for _, name := range s.PhysicalNetworks {
		left := leftOutNetwork(s, name, members)
		parents := slices.Compact(slices.Sorted(maps.Values(left.Parents)))

		if left.Status == api.NetworkStatusCreated && left.Unread == nil && len(parents) == 1 && parents[0] != "" {
			got.Networks = append(got.Networks, NetworkSettings{Name: name, Parent: parents[0]})
		} else {
			got.LeftOutNetworks = append(got.LeftOutNetworks, left)
		}
	}
}

// leftOutNetwork is what s has on the parent of the network on each of members.
func leftOutNetwork(s *State, name string, members []string) LeftOutNetwork {
	n := LeftOutNetwork{Name: name, Status: networkStatus(s, name), Parents: map[string]string{}}

	for _, member := range members {
		parent, read := s.PhysicalParents[name][member]
		if read {
			n.Parents[member] = parent

			continue
		}

		if n.Unread == nil {
			n.Unread = map[string]string{}
		}

		n.Unread[member] = s.ParentsUnread[name][member]
	}

	return n
}

// sourcesOf is the source of the pool on each member, and a refusal for each member on which it wasn't read.
func sourcesOf(pool string, on map[string]Pool, members []string) (map[string]string, []error) {
	sources := map[string]string{}

	var refusals []error

	for _, member := range members {
		p, there := on[member]

		switch {
		case !there:
			refusals = append(refusals, fmt.Errorf("the model has nothing on pool %s for %s", pool, member))
		case p.Unread != "":
			refusals = append(refusals, fmt.Errorf("pool %s couldn't be read on %s: %s", pool, member, p.Unread))
		default:
			sources[member] = p.Source
		}
	}

	return sources, refusals
}

func leftOutPool(name, driver string, sources map[string]string) LeftOutPool {
	p := LeftOutPool{Name: name, Driver: driver}
	if len(slices.Compact(slices.Sorted(maps.Values(sources)))) > 1 {
		p.Sources = sources
	}

	return p
}

// add puts the pool into the section with the drives that it needs, or says why it can't.
func (got *Imported) add(c *model.Cluster, name string, members []string, sources map[string]string, taken map[string]bool) {
	p := PoolSettings{Name: name, Driver: "zfs"}
	onDrives := map[string]incusos.Pool{}

	var refusals []error

	quotas := map[string]int64{} // of the volumes in local, 0 for a volume without one

	for _, member := range members {
		var err error

		switch source := sources[member]; source {
		case name + "/" + incusos.IncusVolume:
			onDrives[member], err = incusOSPool(c, member, name, name, source)
		case localPool + "/" + name:
			var local incusos.Pool

			local, err = incusOSPool(c, member, localPool, name, source)
			p.InLocal = append(p.InLocal, member)
			quotas[member] = local.Quotas[name]
		default:
			err = otherSource(name, member, source)
		}

		if err != nil {
			refusals = append(refusals, err)
		}
	}

	if len(refusals) == 0 {
		refusals = CheckSameDrives(name, onDrives)
	}

	if len(refusals) > 0 {
		got.Refusals = append(got.Refusals, refusals...)

		return
	}

	got.addDrives(c, &p, onDrives, taken)
	got.addQuota(&p, quotas)
	got.Pools = append(got.Pools, p)
}

// incusOSPool is the IncusOS pool under the Incus pool incus, which has the source on node.
func incusOSPool(c *model.Cluster, node, pool, incus, source string) (incusos.Pool, error) {
	n, there := incusos.From(c).Nodes[node]

	switch {
	case !there:
		return incusos.Pool{}, fmt.Errorf("the model has nothing on IncusOS on %s for pool %s", node, incus)
	case n.Unread != "":
		return incusos.Pool{}, fmt.Errorf("IncusOS on %s couldn't be read for pool %s: %s", node, incus, n.Unread)
	}

	i := slices.IndexFunc(n.Pools, func(p incusos.Pool) bool { return p.Name == pool })
	if i < 0 {
		return incusos.Pool{}, fmt.Errorf("IncusOS on %s has no pool %s, and the Incus pool %s has the source %s there", node, pool, incus, source)
	}

	return n.Pools[i], nil
}

func otherSource(pool, member, source string) error {
	has := "no source"
	if source != "" {
		has = "the source " + source
	}

	return fmt.Errorf("pool %s has %s on %s. Virga expects %s/%s there, for a pool on the node's drives, or %s/%s, for a volume in the pool local of IncusOS",
		pool, has, member, pool, incusos.IncusVolume, localPool, pool)
}

// CheckSameDrives returns an error for each way in which the IncusOS pools
// under one pool differ between the nodes: in the number of drives, and in the
// type. A topology names the same drives for a pool on every node and gives it
// one layout, so it can't describe such a pool. on has the IncusOS pool of each
// node, by the name of the node. pool is the name of the pool, for the text of
// the errors. When the pools don't differ, it returns nil.
func CheckSameDrives(pool string, on map[string]incusos.Pool) []error {
	var refusals []error

	for _, rule := range []struct {
		of        func(incusos.Pool) string
		what, why string
	}{
		{func(p incusos.Pool) string { return strconv.Itoa(len(p.Drives)) }, "number of drives", "A topology names the same drives for a pool on every node"},
		{func(p incusos.Pool) string { return p.Type }, "type", "A topology gives a pool one layout"},
	} {
		var values, each []string

		for _, node := range slices.Sorted(maps.Keys(on)) {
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

// TopologyDrives returns the drives of the IncusOS pool p as a topology has
// them on one node. drives are all the drives of that node. The ID of a drive is
// the one that IncusOS lists the drive with, without "/dev/disk/by-id/". The
// pool can name the drive by another link. When TopologyDrives can't tell which
// drive such a link is, the ID is the link of the pool.
//
// The drives are in the order of their IDs, and the first one gets the first of
// names. names must have a name for each drive of p.
func TopologyDrives(p incusos.Pool, drives []incusos.Drive, names []string) []topology.Drive {
	var named []topology.Drive

	for i, id := range poolDriveIDs(p, drives) {
		named = append(named, topology.Drive{Name: names[i], ID: id})
	}

	return named
}

// addDrives names the drives of the pool, which every node in onDrives has in the same number and type.
func (got *Imported) addDrives(c *model.Cluster, p *PoolSettings, onDrives map[string]incusos.Pool, taken map[string]bool) {
	for node, pool := range onDrives {
		if p.Drives == nil {
			p.Drives = driveNames(p.Name, len(pool.Drives), taken)

			if len(pool.Drives) > 1 || pool.Type != singleDrive {
				p.Layout = pool.Type
			}
		}

		got.Drives[node] = append(got.Drives[node], TopologyDrives(pool, incusos.From(c).Nodes[node].Drives, p.Drives)...)
	}
}

// addQuota gives the pool the quota that all its volumes in local have, or names each volume when they differ.
func (got *Imported) addQuota(p *PoolSettings, quotas map[string]int64) {
	switch values := slices.Compact(slices.Sorted(maps.Values(quotas))); {
	case len(values) == 1 && values[0] > 0:
		p.LocalQuota = incusos.ByteSize(values[0])
	case len(values) > 1:
		for _, node := range p.InLocal {
			quota := "no quota"
			if quotas[node] > 0 {
				quota = "a quota of " + incusos.ByteSize(quotas[node])
			}

			got.Quotas = append(got.Quotas, fmt.Sprintf("the volume %s in local on %s has %s", p.Name, node, quota))
		}
	}
}

// DriveNames returns the names that a topology gives the count drives of the
// IncusOS pool named pool. The name of one drive is the name of the pool, and
// the names of several drives have a number after it. A name has the letters and
// digits of pool alone, 30 characters at most, and isn't one of the names that a
// topology keeps for the devices of a virtual machine.
func DriveNames(pool string, count int) []string {
	return driveNames(pool, count, map[string]bool{})
}

// driveNames is DriveNames without the names in taken, to which it adds the ones it returns.
func driveNames(pool string, count int, taken map[string]bool) []string {
	base := strings.Map(func(r rune) rune {
		if r <= unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			return r
		}

		return -1
	}, pool)
	if base == "" {
		base = "drive"
	}

	cut := func(length int) string { return base[:min(len(base), length)] }

	whole := cut(topology.MaxDriveName)
	if count == 1 && !taken[whole] && !topology.ReservedDrive(whole) {
		taken[whole] = true

		return []string{whole}
	}

	var names []string

	for n := 1; len(names) < count; n++ {
		number := strconv.Itoa(n)

		name := cut(topology.MaxDriveName-len(number)) + number
		if !taken[name] && !topology.ReservedDrive(name) {
			taken[name] = true
			names = append(names, name)
		}
	}

	return names
}
