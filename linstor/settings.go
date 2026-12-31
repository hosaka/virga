package linstor

import (
	"cmp"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/topology"
)

// defaultPlaceCount is how many replicas a volume has when the section doesn't say.
const defaultPlaceCount = 2

// defaultPool names the IncusOS pool for LINSTOR and LINSTOR's storage pool on it when the section doesn't.
const defaultPool = "linstor"

// CreatedByCode is the CreatedBy of a [Settings] whose Incus pool the code of
// the repository creates, and not Virga. It is the same value that a pool of
// the cluster section has.
const CreatedByCode = cluster.CreatedByCode

// systemPool is IncusOS's own pool, on the boot drive.
const systemPool = "local"

// ZFS's rules for a pool's name, which IncusOS passes on to zpool create.
var (
	zfsName     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.: -]*$`)
	zfsReserved = regexp.MustCompile(`^(log$|mirror|raidz|draid|spare)`)
)

// LINSTOR's rules for a storage pool's name, which needs a letter besides.
var (
	storagePoolName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]{2,47}$`)
	letter          = regexp.MustCompile(`[A-Za-z]`)
)

// Settings is the linstor section of a topology. It names the Incus pool on
// LINSTOR and the drives that each node gives to LINSTOR:
//
//	modules:
//	  linstor:
//	    pool: remote
//	    drives: [linstor]
//
// The linstor module reads the section when it reads the cluster, sets the
// defaults of PlaceCount, OSPool and StoragePool, and makes sure that the
// section is valid. Settings of [State] has the result. A gate of each
// operation of the module refuses the plan when the section isn't valid.
//
// The section isn't valid when it can't be decoded, when the cluster section of
// the topology isn't valid, and when the section breaks a rule. The rules are
// those in the comments of the fields. In addition, OSPool must be a name that
// ZFS takes for a pool, StoragePool must be a name that LINSTOR takes for a
// storage pool, and Diskless can name only nodes of the topology.
type Settings struct {
	// Pool is the name of the Incus pool on LINSTOR. CreatedBy says who
	// creates the pool. Pool must be set, and no pool of the cluster
	// section can have the same name.
	Pool string `json:"pool" yaml:"pool"`

	// Drives are the drives that each node gives to LINSTOR, by their names
	// in the topology. Every node that Diskless doesn't list must have each
	// of them, and no pool of the cluster section can be on one of them.
	Drives []string `json:"drives" yaml:"drives"`

	// Layout is the IncusOS pool type for the drives, such as "zfs-raid1".
	// It must be set when Drives has more than one drive.
	Layout string `json:"layout,omitempty" yaml:"layout,omitempty"`

	// Diskless are the names of the nodes that give no drive to LINSTOR.
	// Such a node runs a satellite, and it gets no storage pool of LINSTOR.
	Diskless []string `json:"diskless,omitempty" yaml:"diskless,omitempty"`

	// PlaceCount is how many replicas LINSTOR makes of a volume in the
	// pool. If the section doesn't set it, it is 2. It can't be more than
	// the number of nodes that Diskless doesn't list.
	PlaceCount int `json:"place_count,omitempty" yaml:"place_count,omitempty"`

	// OSPool is the name of the IncusOS pool that Virga creates on the
	// Drives of a node. If the section doesn't set it, it is "linstor". It
	// can't be "local", which is the pool that IncusOS keeps on the boot
	// drive, and it can't be the name of a pool of the cluster section.
	OSPool string `json:"os_pool,omitempty" yaml:"os_pool,omitempty"`

	// StoragePool is the name of the storage pool that LINSTOR gets on that
	// IncusOS pool. If the section doesn't set it, it is "linstor".
	StoragePool string `json:"storage_pool,omitempty" yaml:"storage_pool,omitempty"`

	// CreatedBy says who creates the Incus pool. If it is [CreatedByCode],
	// the code of the repository creates the pool. If it is "", Virga
	// creates it. It can have no other value.
	CreatedBy string `json:"created_by,omitempty" yaml:"created_by,omitempty"`
}

// SettingsOf reads the section of the linstor module from the topology t and
// returns it with the defaults of PlaceCount, OSPool and StoragePool set. If t
// is nil or has no such section, it returns nil and no error.
//
// It returns an error when the section or the cluster section of t isn't valid,
// by the rules in the comment of [Settings].
func SettingsOf(t *topology.Topology) (*Settings, error) {
	if t == nil {
		return nil, nil
	}

	var s Settings

	found, err := t.Section(moduleName, &s)
	if err != nil || !found {
		return nil, err
	}

	local, err := cluster.SettingsOf(t)
	if err != nil {
		return nil, err
	}

	s.PlaceCount = cmp.Or(s.PlaceCount, defaultPlaceCount)
	s.OSPool = cmp.Or(s.OSPool, defaultPool)
	s.StoragePool = cmp.Or(s.StoragePool, defaultPool)

	err = s.check(t, local.Pools)
	if err != nil {
		return nil, fmt.Errorf("topology %s: the section of module %s: %w", t.Name, moduleName, err)
	}

	return &s, nil
}

// check refuses a pool name or a drive that is taken, and storage Virga can't create on every node of t that isn't diskless.
func (s Settings) check(t *topology.Topology, local []cluster.PoolSettings) error {
	if s.Pool == "" {
		return errors.New("the pool has no name")
	}

	if s.PlaceCount < 0 {
		return fmt.Errorf("place_count is %d, and a volume has at least one replica", s.PlaceCount)
	}

	if s.CreatedBy != "" && s.CreatedBy != CreatedByCode {
		return fmt.Errorf("created_by is %q, and the only value is %s", s.CreatedBy, CreatedByCode)
	}

	err := s.checkPoolNames()
	if err != nil {
		return err
	}

	for _, p := range local {
		switch p.Name {
		case s.Pool:
			return fmt.Errorf("pool %s is in the section of module cluster too", s.Pool)
		case s.OSPool:
			return fmt.Errorf("pool %s of module cluster and LINSTOR's storage would both be the IncusOS pool %s on a member", p.Name, s.OSPool)
		}

		for _, d := range s.Drives {
			if slices.Contains(p.Drives, d) {
				return fmt.Errorf("drive %s is in pool %s of module cluster", d, p.Name)
			}
		}
	}

	for _, name := range s.Diskless {
		if !hasNode(t, name) {
			return fmt.Errorf("diskless names %s, which is no node", name)
		}
	}

	withStorage := 0

	for _, n := range t.Nodes {
		if s.isDiskless(n.Name) {
			continue
		}

		withStorage++

		err = s.checkNode(n)
		if err != nil {
			return err
		}
	}

	err = s.checkPlaceCount(withStorage)
	if err != nil {
		return err
	}

	return cluster.CheckLayout(s.Pool, s.Drives, s.Layout)
}

// hasNode reports whether t has the node name.
func hasNode(t *topology.Topology, name string) bool {
	return slices.ContainsFunc(t.Nodes, func(n topology.Node) bool { return n.Name == name })
}

// checkPoolNames refuses a name that IncusOS or LINSTOR wouldn't create a pool of.
func (s Settings) checkPoolNames() error {
	switch {
	case !zfsName.MatchString(s.OSPool):
		return fmt.Errorf("os_pool is %q, and a ZFS pool's name begins with a letter and has only letters, digits, spaces and _ - . :", s.OSPool)
	case zfsReserved.MatchString(s.OSPool):
		return fmt.Errorf("os_pool is %q, and ZFS reserves log and the names that begin with mirror, raidz, draid or spare", s.OSPool)
	case s.OSPool == systemPool:
		return fmt.Errorf("os_pool is %s, the pool IncusOS keeps on a node's boot drive. Name another pool for the section's drives, it needn't be the one the other members use, since a LINSTOR storage pool has a dataset of its own on each node", systemPool)
	case !storagePoolName.MatchString(s.StoragePool) || !letter.MatchString(s.StoragePool):
		return fmt.Errorf("storage_pool is %q, and LINSTOR takes a storage pool's name of 3 to 48 characters, the first a letter or _, the rest letters, digits, _ or -, and at least one a letter", s.StoragePool)
	case strings.EqualFold(s.StoragePool, disklessPool):
		return fmt.Errorf("storage_pool is %s, which LINSTOR has on every node for replicas without a disk", s.StoragePool)
	}

	return nil
}

// checkPlaceCount refuses more replicas than nodes with LINSTOR storage, on which no volume can be created.
func (s Settings) checkPlaceCount(nodes int) error {
	switch {
	case s.PlaceCount <= nodes:
		return nil
	case nodes == 1:
		return fmt.Errorf("place_count is %d, and 1 node has LINSTOR storage. Set place_count: 1 for volumes without a second replica", s.PlaceCount)
	}

	return fmt.Errorf("place_count is %d, and %d nodes have LINSTOR storage", s.PlaceCount, nodes)
}

// isDiskless reports whether node is listed as one without LINSTOR storage.
func (s Settings) isDiskless(node string) bool {
	return slices.Contains(s.Diskless, node)
}

// checkNode refuses a node with LINSTOR storage that lacks a drive for it.
func (s Settings) checkNode(n topology.Node) error {
	if len(s.Drives) == 0 {
		return fmt.Errorf("pool %s has no drives, and node %s isn't diskless", s.Pool, n.Name)
	}

	for _, name := range s.Drives {
		if !slices.ContainsFunc(n.Drives, func(d topology.Drive) bool { return d.Name == name }) {
			return fmt.Errorf("pool %s is on drive %s, which node %s lacks", s.Pool, name, n.Name)
		}
	}

	return nil
}
