package cluster

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/topology"
)

// singleDrive is the IncusOS pool type of a pool of one drive.
const singleDrive = "zfs-raid0"

// layouts are the IncusOS pool types a pool's layout can name.
var layouts = []string{singleDrive, "zfs-raid1", "zfs-raid10", "zfs-raidz1", "zfs-raidz2", "zfs-raidz3"}

// Settings is the section of the cluster module in a topology, which is under
// the key cluster of its modules. [SettingsOf] reads it from a topology.
type Settings struct {
	// Pools are the storage pools that the bootstrap creates and that every
	// member gets. A topology without the section has none.
	Pools []PoolSettings `json:"pools" yaml:"pools"`
}

// PoolSettings describes one storage pool that every member has. On each node,
// IncusOS makes a pool of the same name from the node's drives, and the Incus
// pool has its source there.
type PoolSettings struct {
	// Name is the name of the storage pool in Incus, and of the IncusOS
	// pool on each node.
	Name string `json:"name" yaml:"name"`

	// Driver is the storage driver of the Incus pool. It must be "zfs",
	// because Virga creates no other kind.
	Driver string `json:"driver" yaml:"driver"`

	// Drives are the drives that the pool is on, by their names in the
	// topology. Every node of the topology must have each of them, and no
	// drive can be in two pools.
	Drives []string `json:"drives" yaml:"drives"`

	// Layout is the IncusOS pool type: "zfs-raid0", "zfs-raid1",
	// "zfs-raid10", "zfs-raidz1", "zfs-raidz2" or "zfs-raidz3". A pool of
	// more than one drive must have a layout. A pool of one drive can leave
	// it out, and is then "zfs-raid0".
	Layout string `json:"layout,omitempty" yaml:"layout,omitempty"`
}

// SettingsOf reads the section of the cluster module from the topology t and
// returns it. If t has no such section, it returns the zero Settings, which has
// no pools. t can't be nil.
//
// It returns an error when the section has a key that [Settings] doesn't have,
// and when a pool breaks a rule that [PoolSettings] gives for its fields. It
// also returns an error when a pool has no name, has no drives, or is listed
// twice.
func SettingsOf(t *topology.Topology) (Settings, error) {
	var s Settings

	_, err := t.Section(moduleName, &s)
	if err != nil {
		return Settings{}, err
	}

	err = checkPools(t, s.Pools)
	if err != nil {
		return Settings{}, fmt.Errorf("topology %s: the section of module %s: %w", t.Name, moduleName, err)
	}

	return s, nil
}

// checkPools refuses a pool listed twice, a drive in two pools, and a pool Virga can't create on every node of t.
func checkPools(t *topology.Topology, pools []PoolSettings) error {
	seen := map[string]bool{}
	poolOf := map[string]string{} // by drive

	for _, p := range pools {
		if seen[p.Name] {
			return fmt.Errorf("pool %s is listed twice", p.Name)
		}

		seen[p.Name] = true

		err := p.check(t)
		if err != nil {
			return err
		}

		for _, d := range p.Drives {
			other, taken := poolOf[d]
			if taken {
				return fmt.Errorf("drive %s is in pool %s and in pool %s", d, other, p.Name)
			}

			poolOf[d] = p.Name
		}
	}

	return nil
}

// check refuses a pool Virga can't create on every node of t.
func (p PoolSettings) check(t *topology.Topology) error {
	switch {
	case p.Name == "":
		return errors.New("a pool has no name")
	case p.Driver != "zfs":
		return fmt.Errorf("pool %s has driver %q, and Virga creates zfs pools only", p.Name, p.Driver)
	case len(p.Drives) == 0:
		return fmt.Errorf("pool %s has no drives", p.Name)
	}

	for _, n := range t.Nodes {
		for _, name := range p.Drives {
			if !slices.ContainsFunc(n.Drives, func(d topology.Drive) bool { return d.Name == name }) {
				return fmt.Errorf("pool %s is on drive %s, which node %s lacks", p.Name, name, n.Name)
			}
		}
	}

	return CheckLayout(p.Name, p.Drives, p.Layout)
}

// CheckLayout returns an error when layout can't be the Layout of a
// [PoolSettings] with these drives. That is the case when drives has more than
// one drive and layout is "", and when layout is neither "" nor an IncusOS pool
// type. pool is the name of the pool, for the text of the error.
func CheckLayout(pool string, drives []string, layout string) error {
	switch {
	case len(drives) > 1 && layout == "":
		return fmt.Errorf("pool %s has %d drives and no layout, which more than one drive needs: one of %s", pool, len(drives), strings.Join(layouts, ", "))
	case layout != "" && !slices.Contains(layouts, layout):
		return fmt.Errorf("pool %s has layout %q, which isn't one of %s", pool, layout, strings.Join(layouts, ", "))
	}

	return nil
}

// PoolSpecs returns the IncusOS pools that node needs for the Pools of s, in
// their order. Each has the name of its pool, the Layout as its type or
// "zfs-raid0" without one, and its drives as node has them in the topology t.
//
// virtual says that the node is a virtual machine of an environment, where a
// drive has another id than on hardware. Give the result to
// [incusos.StorageGates] and [incusos.StorageSteps].
func (s Settings) PoolSpecs(t *topology.Topology, virtual bool, node string) []incusos.PoolSpec {
	drives := map[string]topology.Drive{}

	for _, n := range t.Nodes {
		if n.Name == node {
			for _, d := range n.Drives {
				drives[d.Name] = d
			}
		}
	}

	specs := make([]incusos.PoolSpec, len(s.Pools))

	for i, p := range s.Pools {
		specs[i] = incusos.PoolSpec{Name: p.Name, Type: cmp.Or(p.Layout, singleDrive)}

		for _, name := range p.Drives {
			specs[i].Drives = append(specs[i].Drives, incusos.DriveSpec{Name: name, ID: incusos.DriveID(virtual, drives[name])})
		}
	}

	return specs
}
