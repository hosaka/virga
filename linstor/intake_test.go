package linstor_test

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/topology"
)

const (
	byHand = "The linstor section has to be written by hand"
	noJoin = "Virga refuses a join until it is there"
)

// imported is the recorded cluster as an import reads it: without a topology, with the IncusOS pool under each storage pool and two places.
func imported(t *testing.T) *model.Cluster {
	t.Helper()

	c := bootstrapped(t)
	c.Topology = nil

	s := linstor.From(c)
	s.Settings = nil
	s.ResourceGroups = map[string]string{"remote": "remote"}
	s.PlaceCounts = map[string]int{"remote": 2}

	for name, satellite := range s.Satellites {
		satellite.OSPools = map[string]string{"linstor": "linstor"}
		s.Satellites[name] = satellite
	}

	return c
}

// satellite changes what LINSTOR lists about node.
func satellite(c *model.Cluster, node string, change func(s *linstor.Satellite)) {
	s := linstor.From(c).Satellites[node]
	change(&s)
	linstor.From(c).Satellites[node] = s
}

// stored gives node a storage pool of LINSTOR named name on the IncusOS pool os, or on none when os is "".
func stored(c *model.Cluster, node, name, os string) {
	satellite(c, node, func(s *linstor.Satellite) {
		s.StoragePools = append(slices.Clone(s.StoragePools), name)
		if os != "" {
			s.OSPools = map[string]string{"linstor": "linstor", name: os}
		}
	})
}

// underneath changes the IncusOS pool name of node.
func underneath(c *model.Cluster, node, name string, change func(p *incusos.Pool)) {
	n := incusos.From(c).Nodes[node]
	n.Pools = slices.Clone(n.Pools)

	i := slices.IndexFunc(n.Pools, func(p incusos.Pool) bool { return p.Name == name })
	change(&n.Pools[i])

	incusos.From(c).Nodes[node] = n
}

func secondPool(c *model.Cluster) {
	cluster.From(c).Drivers["other"] = cluster.Driver{Name: "linstor", Remote: true}
}

func requireNotes(t *testing.T, got linstor.Imported, want ...string) {
	t.Helper()

	notes := strings.Join(got.Notes, "\n")
	for _, w := range want {
		if !strings.Contains(notes, w) {
			t.Errorf("the notes are %q, want one with %q", got.Notes, w)
		}
	}
}

func requireWritten(t *testing.T, got linstor.Imported, want linstor.Settings) {
	t.Helper()

	if len(got.Refusals) > 0 || got.Unread != nil || got.Section == nil || !reflect.DeepEqual(*got.Section, want) {
		t.Fatalf("Import() = %+v (section %+v), want the section %+v", got, got.Section, want)
	}
}

func TestImportWritesTheSection(t *testing.T) {
	c := imported(t)

	got := linstor.Import(c)
	requireWritten(t, got, linstor.Settings{Pool: "remote", Drives: []string{"linstor"}})

	drive := []topology.Drive{{Name: "linstor", ID: "scsi-0QEMU_QEMU_HARDDISK_incus_linstor"}}
	want := map[string][]topology.Drive{"node-1": drive, "node-2": drive, "node-3": drive}

	if !got.Present || !slices.Equal(got.Pools, []string{"remote"}) || !reflect.DeepEqual(got.Drives, want) || len(got.Notes) > 0 {
		t.Errorf("Import() = %+v, want the pool remote, the drives %v and no note", got, want)
	}

	c = imported(t)
	linstor.From(c).PlaceCounts["remote"] = 1
	linstor.From(c).PlacesOn = map[string][]string{"remote": {"fast"}}
	satellite(c, "node-3", func(s *linstor.Satellite) { s.StoragePools, s.OSPools = []string{}, nil })

	for _, node := range []string{"node-1", "node-2"} {
		satellite(c, node, func(s *linstor.Satellite) {
			s.StoragePools, s.OSPools = []string{"fast"}, map[string]string{"fast": "tank"}
		})
		underneath(c, node, "linstor", func(p *incusos.Pool) {
			p.Name, p.Type = "tank", "zfs-raid1"
			p.Drives = []string{"/dev/disk/by-id/nvme-b-" + node, "/dev/disk/by-id/nvme-a-" + node}
		})
	}

	got = linstor.Import(c)
	requireWritten(t, got, linstor.Settings{
		Pool: "remote", StoragePool: "fast", OSPool: "tank", PlaceCount: 1,
		Drives: []string{"tank1", "tank2"}, Layout: "zfs-raid1", Diskless: []string{"node-3"},
	})

	drives := []topology.Drive{{Name: "tank1", ID: "nvme-a-node-2"}, {Name: "tank2", ID: "nvme-b-node-2"}}
	if !reflect.DeepEqual(got.Drives["node-2"], drives) || len(got.Drives["node-3"]) > 0 {
		t.Errorf("the drives are %v, want %v on node-2 and none on node-3", got.Drives, drives)
	}
}

func TestImportWithoutASection(t *testing.T) {
	for _, tc := range []struct {
		what   string
		change func(c *model.Cluster)
		pools  []string
		notes  []string
		join   bool
	}{
		{"two pools", secondPool, []string{"other", "remote"}, []string{"the pools other and remote on LINSTOR", byHand}, true},
		{"no pool", func(c *model.Cluster) { delete(cluster.From(c).Drivers, "remote") }, nil, []string{"Incus has no pool on LINSTOR", byHand}, true},
		{"the key unset", func(c *model.Cluster) {
			s := linstor.From(c)
			s.Controller, s.Satellites = linstor.Controller{}, map[string]linstor.Satellite{}
		}, []string{"remote"}, []string{"LINSTOR isn't set up", byHand}, false},
	} {
		c := imported(t)
		tc.change(c)

		got := linstor.Import(c)
		if !got.Present || got.Section != nil || got.Unread != nil || len(got.Refusals) > 0 || len(got.Drives) > 0 || !slices.Equal(got.Pools, tc.pools) {
			t.Errorf("%s: Import() = %+v, want LINSTOR with the pools %v and no section", tc.what, got, tc.pools)
		}

		requireNotes(t, got, tc.notes...)

		if strings.Contains(strings.Join(got.Notes, "\n"), noJoin) != tc.join {
			t.Errorf("%s: the notes are %q, want the sentence on a join: %t", tc.what, got.Notes, tc.join)
		}
	}
}

func TestImportRefusesUnlistedMembers(t *testing.T) {
	for _, change := range []func(c *model.Cluster){func(*model.Cluster) {}, secondPool} {
		c := imported(t)
		change(c)
		delete(linstor.From(c).Satellites, "node-2")

		got := linstor.Import(c)

		want := "LINSTOR doesn't list node-2. Run virga linstor setup"
		if got.Section != nil || len(got.Refusals) != 1 || got.Refusals[0].Error() != want {
			t.Errorf("Import() = %+v, want the refusal %q and no section", got, want)
		}
	}
}

func TestImportReportsWhatWasNotRead(t *testing.T) {
	for _, tc := range []struct {
		change func(s *linstor.State)
		want   string
	}{
		{func(s *linstor.State) { s.Controller.Unread, s.Unread = "no answer", "no answer" }, "the controller wasn't read: no answer"},
		{func(s *linstor.State) { s.Unread = "the resources: no answer" }, "the controller's lists weren't read: the resources: no answer"},
		{func(s *linstor.State) { s.ResourceGroups, s.IncusUnread = map[string]string{}, "no answer" }, "what Incus has in the LINSTOR pool wasn't read: no answer"},
	} {
		c := imported(t)
		tc.change(linstor.From(c))

		got := linstor.Import(c)
		if got.Unread == nil || got.Unread.Error() != tc.want {
			t.Errorf("Unread is %v, want %q", got.Unread, tc.want)
		}

		got.Unread = nil
		if !reflect.DeepEqual(got, linstor.Imported{Present: true}) {
			t.Errorf("Import() = %+v, want nothing but Present", got)
		}
	}
}

func TestImportNamesWhatItCantExpress(t *testing.T) {
	c := imported(t)
	linstor.From(c).PlacesOn = map[string][]string{"remote": {"linstor"}}
	stored(c, "node-2", "extra", "data")
	linstor.From(c).Satellites["node-4"] = linstor.Satellite{}

	got := linstor.Import(c)
	requireWritten(t, got, linstor.Settings{Pool: "remote", Drives: []string{"linstor"}})
	requireNotes(t, got, "the storage pool extra on node-2", "LINSTOR lists node-4, which isn't a member")

	// Without a dataset it is no candidate for the section's storage pool, also when the group places anywhere.
	c = imported(t)
	linstor.From(c).PlacesOn = map[string][]string{"remote": {}}
	stored(c, "node-2", "lvm", "")

	got = linstor.Import(c)
	requireWritten(t, got, linstor.Settings{Pool: "remote", Drives: []string{"linstor"}})
	requireNotes(t, got, "the storage pool lvm on node-2")
}

func TestImportWritesNoSectionThatWouldBeWrong(t *testing.T) {
	for _, tc := range []struct {
		what   string
		change func(c *model.Cluster)
		want   string
	}{
		{"two storage pools to choose from", func(c *model.Cluster) {
			linstor.From(c).PlacesOn = map[string][]string{"remote": {}}
			stored(c, "node-2", "extra", "data")
		}, "extra and linstor"},
		{"no dataset", func(c *model.Cluster) {
			satellite(c, "node-2", func(s *linstor.Satellite) { s.OSPools = nil })
		}, "storage pool linstor on node-2 isn't a ZFS dataset"},
		{"a member without the storage pool", func(c *model.Cluster) {
			linstor.From(c).PlacesOn = map[string][]string{"remote": {"linstor"}}
			satellite(c, "node-2", func(s *linstor.Satellite) { s.StoragePools, s.OSPools = []string{"extra"}, nil })
		}, "node-2 has no storage pool linstor"},
		{"no storage", func(c *model.Cluster) {
			for node := range linstor.From(c).Satellites {
				satellite(c, node, func(s *linstor.Satellite) { s.StoragePools, s.OSPools = []string{}, nil })
			}
		}, "no member has a storage pool"},
		{"two IncusOS pools", func(c *model.Cluster) {
			satellite(c, "node-2", func(s *linstor.Satellite) { s.OSPools = map[string]string{"linstor": "data"} })
		}, "data on node-2"},
		{"the pool local", func(c *model.Cluster) {
			for node := range linstor.From(c).Satellites {
				satellite(c, node, func(s *linstor.Satellite) { s.OSPools = map[string]string{"linstor": "local"} })
			}
		}, "os_pool is local"},
		{"more places than nodes", func(c *model.Cluster) { linstor.From(c).PlaceCounts["remote"] = 4 }, "place_count is 4"},
	} {
		c := imported(t)
		tc.change(c)

		got := linstor.Import(c)
		if got.Section != nil || len(got.Drives) > 0 || len(got.Refusals) > 0 {
			t.Errorf("%s: Import() = %+v, want no section and no refusal", tc.what, got)
		}

		requireNotes(t, got, tc.want, byHand, noJoin)
	}
}

func TestImportRefusesDrivesItCantName(t *testing.T) {
	for _, tc := range []struct {
		what   string
		change func(c *model.Cluster)
		want   string
	}{
		{"a node unread", func(c *model.Cluster) {
			n := incusos.From(c).Nodes["node-2"]
			n.Unread = "no answer"
			incusos.From(c).Nodes["node-2"] = n
		}, "IncusOS on node-2 couldn't be read for pool remote: no answer"},
		{"no such pool", func(c *model.Cluster) {
			underneath(c, "node-2", "linstor", func(p *incusos.Pool) { p.Name = "gone" })
		}, "IncusOS on node-2 has no pool linstor"},
		{"another number of drives", func(c *model.Cluster) {
			underneath(c, "node-2", "linstor", func(p *incusos.Pool) { p.Drives = append(slices.Clone(p.Drives), "/dev/disk/by-id/more") })
		}, "another number of drives from node to node: 1 on node-1, 2 on node-2, 1 on node-3"},
		{"another type", func(c *model.Cluster) {
			underneath(c, "node-2", "linstor", func(p *incusos.Pool) { p.Type = "zfs-raid1" })
		}, "another type from node to node"},
	} {
		c := imported(t)
		tc.change(c)

		got := linstor.Import(c)
		if got.Section != nil || len(got.Refusals) == 0 || !strings.Contains(errors.Join(got.Refusals...).Error(), tc.want) {
			t.Errorf("%s: Import() = %+v, want a refusal with %q", tc.what, got, tc.want)
		}
	}
}

func TestImportOnAClusterWithoutLINSTOR(t *testing.T) {
	c := imported(t)
	s := linstor.From(c)
	s.Controller, s.Satellites = linstor.Controller{}, map[string]linstor.Satellite{}

	for _, n := range incusos.From(c).Nodes {
		delete(n.Applications, "incus-linstor")
	}

	got := linstor.Import(c)
	if !reflect.DeepEqual(got, linstor.Imported{}) {
		t.Errorf("Import() = %+v, want the zero value", got)
	}
}

func TestImportPassesItsOwnGate(t *testing.T) {
	got := linstor.Import(imported(t))

	top := topology.Topology{Name: "test", Modules: map[string]any{"linstor": got.Section}}
	for _, name := range []string{"node-1", "node-2", "node-3"} {
		top.Nodes = append(top.Nodes, topology.Node{Name: name, Drives: got.Drives[name]})
	}

	s, err := linstor.SettingsOf(&top)
	if err != nil || s == nil {
		t.Fatalf("SettingsOf() of the written section = %+v, %v, want it valid", s, err)
	}
}
