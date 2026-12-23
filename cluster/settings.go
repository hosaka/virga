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

// Settings is the cluster module's section of a topology.
type Settings struct {
	Pools []PoolSettings `json:"pools" yaml:"pools"`
}

// PoolSettings is a pool every member has: an Incus pool on a local pool of the node's drives.
type PoolSettings struct {
	Name   string   `json:"name" yaml:"name"`
	Driver string   `json:"driver" yaml:"driver"`
	Drives []string `json:"drives" yaml:"drives"`
	Layout string   `json:"layout,omitempty" yaml:"layout,omitempty"`
}

// SettingsOf reads and checks the topology's cluster section. A topology without one has no pools.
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

// CheckLayout refuses a pool of more than one drive without a layout, and a layout that is no IncusOS pool type.
func CheckLayout(pool string, drives []string, layout string) error {
	switch {
	case len(drives) > 1 && layout == "":
		return fmt.Errorf("pool %s has %d drives and no layout, which more than one drive needs: one of %s", pool, len(drives), strings.Join(layouts, ", "))
	case layout != "" && !slices.Contains(layouts, layout):
		return fmt.Errorf("pool %s has layout %q, which isn't one of %s", pool, layout, strings.Join(layouts, ", "))
	}

	return nil
}

// PoolSpecs are the settings' pools as node has them.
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
