package cluster

import (
	"cmp"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/lxc/incus/v7/shared/units"

	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/topology"
)

// singleDrive is the IncusOS pool type of a pool of one drive.
const singleDrive = "zfs-raid0"

// localPool is the name of IncusOS's own pool, which every node has.
const localPool = "local"

// CreatedByCode is the CreatedBy of a [PoolSettings] whose Incus pool the code
// of the repository creates, and not the bootstrap.
const CreatedByCode = "code"

// volumeName matches the names that a pool with InLocal can have.
var volumeName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.:-]*$`)

// errNoName refuses a pool without a name.
var errNoName = errors.New("a pool has no name")

// errNoNetworkName refuses a network without a name.
var errNoNetworkName = errors.New("a network of the cluster section has no name")

// layouts are the IncusOS pool types a pool's layout can name.
var layouts = []string{singleDrive, "zfs-raid1", "zfs-raid10", "zfs-raidz1", "zfs-raidz2", "zfs-raidz3"}

// Settings is the section of the cluster module in a topology, which is under
// the key cluster of its modules. [SettingsOf] reads it from a topology.
type Settings struct {
	// Pools are the storage pools of the cluster, which every member gets.
	// The bootstrap creates each of them that has no CreatedBy. A topology
	// without the section has none.
	Pools []PoolSettings `json:"pools" yaml:"pools"`

	// Networks are the physical networks of the cluster, in the project
	// default. The code of the repository creates them, and Virga doesn't. A
	// topology without the key has none.
	Networks []NetworkSettings `json:"networks,omitempty" yaml:"networks,omitempty"`
}

// NetworkSettings describes one physical network of the cluster. Virga doesn't
// create the network, so the type has none of the other keys of the network.
type NetworkSettings struct {
	// Name is the name of the network in Incus. Each network must have a
	// name, and no two networks can have the same name.
	Name string `json:"name" yaml:"name"`

	// Parent is the device that is the parent of the network on every member.
	// It is one name for all members. On IncusOS it is an interface, a bond or
	// a VLAN of the network configuration of the node. The operator names each
	// of these, and Incus sees a device of that name, whatever the hardware
	// under it is. Each network must have a parent.
	Parent string `json:"parent" yaml:"parent"`
}

// Parents returns the parents of the Networks of s, each one time, in the order
// of the list.
func (s Settings) Parents() []string {
	var parents []string

	for _, n := range s.Networks {
		if !slices.Contains(parents, n.Parent) {
			parents = append(parents, n.Parent)
		}
	}

	return parents
}

// PoolSettings describes one storage pool that every member has. The storage
// under the Incus pool is different on two kinds of node. On a node that
// InLocal doesn't list, IncusOS makes a pool of the same name from the node's
// drives. On a node that InLocal lists, IncusOS makes a volume of the same name
// in its own pool local. [Settings.Source] gives the source of the Incus pool
// on a node.
type PoolSettings struct {
	// Name is the name of the storage pool in Incus, and of the IncusOS
	// pool or volume on each node. It can't be "local", which is the name
	// of IncusOS's own pool. If InLocal isn't empty, the name must be a
	// letter, then letters, digits, "_", ".", ":" or "-".
	Name string `json:"name" yaml:"name"`

	// Driver is the storage driver of the Incus pool, whoever creates the
	// pool. It must be "zfs", because Virga prepares a ZFS volume under the
	// pool.
	Driver string `json:"driver" yaml:"driver"`

	// Drives are the drives that the pool is on, by their names in the
	// topology, on the nodes that InLocal doesn't list. Each of those nodes
	// must have each of them, and no drive can be in two pools. Drives can
	// be empty only if InLocal lists every node.
	Drives []string `json:"drives" yaml:"drives"`

	// Layout is the IncusOS pool type: "zfs-raid0", "zfs-raid1",
	// "zfs-raid10", "zfs-raidz1", "zfs-raidz2" or "zfs-raidz3". A pool of
	// more than one drive must have a layout. A pool of one drive can leave
	// it out, and is then "zfs-raid0".
	Layout string `json:"layout,omitempty" yaml:"layout,omitempty"`

	// InLocal are the names of the nodes that have the pool as a volume in
	// IncusOS's pool local. Each must be a node of the topology, and can be
	// listed only once.
	InLocal []string `json:"in_local,omitempty" yaml:"in_local,omitempty"`

	// LocalQuota is the quota of the volume on the nodes that InLocal
	// lists, a size above zero with a unit, such as "20GiB". A pool with no
	// node in InLocal can't have it. If the section doesn't have the key,
	// LocalQuota is "" and the volume has no quota. The section can't have
	// the key without a value.
	LocalQuota string `json:"local_quota,omitempty" yaml:"local_quota,omitempty"`

	// CreatedBy says who creates the Incus pool. If it is [CreatedByCode],
	// the code of the repository creates the pool. If it is "", the
	// bootstrap creates it. It can have no other value.
	CreatedBy string `json:"created_by,omitempty" yaml:"created_by,omitempty"`
}

// SettingsOf reads the section of the cluster module from the topology t and
// returns it. If t has no such section, it returns the zero Settings, which has
// no pools and no networks. t can't be nil.
//
// It returns an error when the section has a key that [Settings] doesn't have,
// and when a pool or a network breaks a rule that [PoolSettings] or
// [NetworkSettings] gives for its fields. It also returns an error when a pool
// has no name or is listed twice. An empty entry in a list is a pool or a
// network without a name.
func SettingsOf(t *topology.Topology) (Settings, error) {
	var s Settings

	_, err := t.Section(moduleName, &s)
	if err != nil {
		return Settings{}, err
	}

	err = cmp.Or(checkPools(t, s.Pools), checkNetworks(s.Networks))
	if err != nil {
		return Settings{}, fmt.Errorf("topology %s: the section of module %s: %w", t.Name, moduleName, err)
	}

	return s, nil
}

// checkPools refuses a pool that is listed twice, a drive in two pools, and a pool whose own keys break a rule on t.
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

	return checkAsWritten(t)
}

// checkNetworks refuses a network without a name or a parent, and one that is in the list twice.
func checkNetworks(networks []NetworkSettings) error {
	seen := map[string]bool{}

	for _, n := range networks {
		switch {
		case n.Name == "":
			return errNoNetworkName
		case n.Parent == "":
			return fmt.Errorf("network %s has no parent", n.Name)
		case seen[n.Name]:
			return fmt.Errorf("network %s is in the cluster section twice", n.Name)
		}

		seen[n.Name] = true
	}

	return nil
}

// checkAsWritten refuses an empty entry in the pools or networks of t's section and a local_quota without a value, which the decoded Settings don't show.
func checkAsWritten(t *topology.Topology) error {
	var section struct {
		Pools    []map[string]any `yaml:"pools"`
		Networks []map[string]any `yaml:"networks"`
	}

	_, err := t.Section(moduleName, &section)
	if err != nil {
		return err
	}

	if slices.ContainsFunc(section.Networks, func(keys map[string]any) bool { return len(keys) == 0 }) {
		return errNoNetworkName
	}

	for _, keys := range section.Pools {
		if len(keys) == 0 {
			return errNoName
		}

		quota, there := keys["local_quota"]
		if there && (quota == nil || quota == "") {
			return fmt.Errorf("pool %v has an empty local_quota, and a quota is a size such as 20GiB", keys["name"])
		}
	}

	return nil
}

// check refuses a pool with a key that breaks a rule of PoolSettings, by itself or on the nodes of t.
func (p PoolSettings) check(t *topology.Topology) error {
	switch {
	case p.Name == "":
		return errNoName
	case p.Name == localPool:
		return fmt.Errorf("pool %s has the name of IncusOS's own pool", p.Name)
	case p.Driver != "zfs":
		return fmt.Errorf("pool %s has driver %q, and Virga creates zfs pools only", p.Name, p.Driver)
	case p.CreatedBy != "" && p.CreatedBy != CreatedByCode:
		return fmt.Errorf("pool %s has created_by %q, and the only value is %s", p.Name, p.CreatedBy, CreatedByCode)
	}

	err := p.checkInLocal(t)
	if err != nil {
		return err
	}

	err = p.checkQuota()
	if err != nil {
		return err
	}

	err = p.checkDrives(t)
	if err != nil {
		return err
	}

	return CheckLayout(p.Name, p.Drives, p.Layout)
}

// checkInLocal refuses an InLocal that t or the name of the pool can't have.
func (p PoolSettings) checkInLocal(t *topology.Topology) error {
	seen := map[string]bool{}

	for _, name := range p.InLocal {
		if !hasNode(t, name) {
			return fmt.Errorf("pool %s has %s in in_local, which isn't a node of the topology", p.Name, name)
		}

		if seen[name] {
			return fmt.Errorf("pool %s has %s in in_local twice", p.Name, name)
		}

		seen[name] = true
	}

	if len(p.InLocal) > 0 && !volumeName.MatchString(p.Name) {
		return fmt.Errorf(`pool %s has in_local, and its name must then be a letter, then letters, digits, "_", ".", ":" or "-"`, p.Name)
	}

	return nil
}

// hasNode says whether t has a node named name.
func hasNode(t *topology.Topology, name string) bool {
	return slices.ContainsFunc(t.Nodes, func(n topology.Node) bool { return n.Name == name })
}

// checkQuota refuses a LocalQuota without a volume to limit, and one that isn't a size above zero with a unit.
func (p PoolSettings) checkQuota() error {
	if p.LocalQuota == "" {
		return nil
	}

	if len(p.InLocal) == 0 {
		return fmt.Errorf("pool %s has local_quota and no node in in_local", p.Name)
	}

	// The parser takes no sign, and a size below zero needs its own refusal.
	size, negative := strings.CutPrefix(p.LocalQuota, "-")

	quota, err := units.ParseByteSizeString(size)
	if err != nil {
		return fmt.Errorf("pool %s has local_quota %q, which isn't a size such as 20GiB", p.Name, p.LocalQuota)
	}

	if negative || quota == 0 {
		return fmt.Errorf("pool %s has local_quota %q, and a quota is above zero", p.Name, p.LocalQuota)
	}

	if strings.Trim(size, "0123456789") == "" {
		return fmt.Errorf("pool %s has local_quota %q, and a quota needs a unit, as in 20GiB", p.Name, p.LocalQuota)
	}

	return nil
}

// checkDrives refuses a node outside InLocal that lacks the drives of the pool.
func (p PoolSettings) checkDrives(t *topology.Topology) error {
	for _, n := range t.Nodes {
		if p.inLocal(n.Name) {
			continue
		}

		switch {
		case len(p.Drives) == 0 && len(p.InLocal) == 0:
			return fmt.Errorf("pool %s has no drives", p.Name)
		case len(p.Drives) == 0:
			return fmt.Errorf("pool %s has no drives, and %s isn't in in_local", p.Name, n.Name)
		}

		for _, name := range p.Drives {
			if !slices.ContainsFunc(n.Drives, func(d topology.Drive) bool { return d.Name == name }) {
				return fmt.Errorf("pool %s is on drive %s, which node %s lacks", p.Name, name, n.Name)
			}
		}
	}

	return nil
}

// inLocal says whether node has the pool as a volume in IncusOS's pool local.
func (p PoolSettings) inLocal(node string) bool {
	return slices.Contains(p.InLocal, node)
}

// Source returns the source that the Incus pool named pool has on node. It is
// "local/<pool>" on a node that the InLocal of the pool lists, and
// "<pool>/incus" on any other node. If s has no such pool, ok is false.
//
// Source doesn't know the nodes of the topology, so it also returns
// "<pool>/incus" for a node that the topology lacks.
func (s Settings) Source(pool, node string) (source string, ok bool) {
	i := slices.IndexFunc(s.Pools, func(p PoolSettings) bool { return p.Name == pool })

	switch {
	case i < 0:
		return "", false
	case s.Pools[i].inLocal(node):
		return localPool + "/" + pool, true
	}

	return pool + "/" + incusos.IncusVolume, true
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

// PoolSpecs returns what node needs from IncusOS for the Pools of s, one spec
// for each pool, in their order. t is the topology that s is from.
//
// For a node that the InLocal of a pool doesn't list, the spec is an IncusOS
// pool. It has the name of the pool, the Layout as its type or "zfs-raid0"
// without one, and the drives as node has them in t. For a node that InLocal
// lists, the spec is a volume in IncusOS's pool local, which the node has
// already. The volume has the name of the pool, and LocalQuota as its quota.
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
		if p.inLocal(node) {
			// SettingsOf refuses a LocalQuota that doesn't parse, and "" parses as 0.
			quota, _ := units.ParseByteSizeString(p.LocalQuota)
			specs[i] = incusos.PoolSpec{Name: localPool, Volume: p.Name, Quota: quota}

			continue
		}

		specs[i] = incusos.PoolSpec{Name: p.Name, Type: cmp.Or(p.Layout, singleDrive)}

		for _, name := range p.Drives {
			specs[i].Drives = append(specs[i].Drives, incusos.DriveSpec{Name: name, ID: incusos.DriveID(virtual, drives[name])})
		}
	}

	return specs
}
