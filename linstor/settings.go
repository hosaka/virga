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

// Settings is the linstor section of a topology.
type Settings struct {
	Pool       string   `json:"pool" yaml:"pool"`                                   // the Incus pool
	Drives     []string `json:"drives" yaml:"drives"`                               // each member's drives for LINSTOR
	Layout     string   `json:"layout,omitempty" yaml:"layout,omitempty"`           // the IncusOS pool type of more than one drive
	Diskless   []string `json:"diskless,omitempty" yaml:"diskless,omitempty"`       // the members without LINSTOR storage
	PlaceCount int      `json:"place_count,omitempty" yaml:"place_count,omitempty"` // 2 when 0

	OSPool      string `json:"os_pool,omitempty" yaml:"os_pool,omitempty"`           // the IncusOS pool on a member's drives, linstor when ""
	StoragePool string `json:"storage_pool,omitempty" yaml:"storage_pool,omitempty"` // LINSTOR's storage pool on it, linstor when ""
}

// SettingsOf reads and checks the topology's linstor section, nil without one or without a topology.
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
		if !slices.ContainsFunc(t.Nodes, func(n topology.Node) bool { return n.Name == name }) {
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
