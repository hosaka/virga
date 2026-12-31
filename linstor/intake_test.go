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

const byID = "/dev/disk/by-id/"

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
	changeNode(c, node, func(n *incusos.Node) {
		change(&n.Pools[slices.IndexFunc(n.Pools, func(p incusos.Pool) bool { return p.Name == name })])
	})
}

// onDrives puts the IncusOS pool name of node on the drives ids alone, which node lists as the pool's.
func onDrives(c *model.Cluster, node, name string, ids ...string) {
	changeNode(c, node, func(n *incusos.Node) {
		n.Drives = slices.DeleteFunc(n.Drives, func(d incusos.Drive) bool { return d.MemberPool == name })
	})

	var paths []string

	for _, id := range ids {
		paths = append(paths, byID+id)
		listed(c, node, name, id)
	}

	underneath(c, node, name, func(p *incusos.Pool) { p.Drives = paths })
}

// byAnotherLink has node's IncusOS pool name its drive id by link, the one that the pool was created with. The node lists the drive with its id.
func byAnotherLink(c *model.Cluster, node, name, id, link string) {
	underneath(c, node, name, func(p *incusos.Pool) {
		p.Drives = slices.Clone(p.Drives)
		p.Drives[slices.Index(p.Drives, byID+id)] = byID + link
	})
}

// withLinks is mirrored with a pool on each node that names a drive by another link than its id.
func withLinks(t *testing.T) *model.Cluster {
	t.Helper()

	c := mirrored(t)
	byAnotherLink(c, "node-1", "tank", "nvme-a-node-1", "wwn-0x5001")
	byAnotherLink(c, "node-2", "tank", "nvme-b-node-2", "wwn-0x5002")

	return c
}

// listed has node list the drive id in the IncusOS pool named pool, or in none when it is "".
func listed(c *model.Cluster, node, pool, id string) {
	changeNode(c, node, func(n *incusos.Node) {
		n.Drives = append(n.Drives, incusos.Drive{ID: byID + id, MemberPool: pool})
	})
}

// renamed gives the IncusOS pool name of node the name to.
func renamed(c *model.Cluster, node, name, to string) {
	underneath(c, node, name, func(p *incusos.Pool) { p.Name = to })
	changeNode(c, node, func(n *incusos.Node) {
		for i := range n.Drives {
			if n.Drives[i].MemberPool == name {
				n.Drives[i].MemberPool = to
			}
		}
	})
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

// mirrored is imported with no key of its section at the default: two drives in a mirror on node-1 and node-2, and node-3 without storage.
func mirrored(t *testing.T) *model.Cluster {
	t.Helper()

	c := imported(t)
	linstor.From(c).PlaceCounts["remote"] = 1
	linstor.From(c).PlacesOn = map[string][]string{"remote": {"fast"}}
	satellite(c, "node-3", func(s *linstor.Satellite) { s.StoragePools, s.OSPools = []string{}, nil })

	for _, node := range []string{"node-1", "node-2"} {
		satellite(c, node, func(s *linstor.Satellite) {
			s.StoragePools, s.OSPools = []string{"fast"}, map[string]string{"fast": "tank"}
		})
		onDrives(c, node, "linstor", "nvme-b-"+node, "nvme-a-"+node)
		renamed(c, node, "linstor", "tank")
		underneath(c, node, "tank", func(p *incusos.Pool) { p.Type = "zfs-raid1" })
	}

	return c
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

	c = mirrored(t)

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
	requireNotes(t, got, "a linstor section with the storage pool linstor doesn't describe the storage pool extra on node-2", "LINSTOR lists node-4, which isn't a member")

	// Without a dataset it is no candidate for the section's storage pool, also when the group places anywhere.
	c = imported(t)
	linstor.From(c).PlacesOn = map[string][]string{"remote": {}}
	stored(c, "node-2", "lvm", "")

	got = linstor.Import(c)
	requireWritten(t, got, linstor.Settings{Pool: "remote", Drives: []string{"linstor"}})
	requireNotes(t, got, "the storage pool lvm on node-2")

	c = imported(t)
	linstor.From(c).PlacesOn = map[string][]string{"remote": {"linstor", "lvm"}}

	got = linstor.Import(c)
	requireWritten(t, got, linstor.Settings{Pool: "remote", Drives: []string{"linstor"}})
	requireNotes(t, got, "the resource group of the pool remote also places volumes on the storage pool lvm, which a linstor section can't express")
}

// A note is also true where the import wrote no section, so none is about the section of the topology.
func TestImportNotesNoSectionThatIsntThere(t *testing.T) {
	for _, tc := range []struct {
		what   string
		change func(c *model.Cluster)
		want   []string
	}{
		{"two pools", secondPool, []string{"doesn't describe the storage pool extra on node-2"}},
		{"no pool", func(c *model.Cluster) { delete(cluster.From(c).Drivers, "remote") }, []string{"doesn't describe the storage pool extra on node-2"}},
		{"more places than nodes", func(c *model.Cluster) {
			linstor.From(c).PlacesOn = map[string][]string{"remote": {"linstor", "extra"}}
			linstor.From(c).PlaceCounts["remote"] = 4
		}, []string{"doesn't describe the storage pool extra on node-2", "also places volumes on the storage pool extra"}},
	} {
		c := imported(t)
		stored(c, "node-2", "extra", "")
		tc.change(c)

		got := linstor.Import(c)
		if got.Section != nil || len(got.Refusals) > 0 || got.Unread != nil {
			t.Errorf("%s: Import() = %+v, want no section and no refusal", tc.what, got)
		}

		requireNotes(t, got, append(tc.want, byHand)...)

		for _, note := range got.Notes {
			if strings.Contains(note, "the linstor section") {
				t.Errorf("%s: the note %q is about a section, and none was written", tc.what, note)
			}
		}
	}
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

func TestImportGivesADriveItsIDAndNotThePoolsLink(t *testing.T) {
	got := linstor.Import(withLinks(t))

	for _, node := range []string{"node-1", "node-2"} {
		want := []topology.Drive{{Name: "tank1", ID: "nvme-a-" + node}, {Name: "tank2", ID: "nvme-b-" + node}}
		if !reflect.DeepEqual(got.Drives[node], want) {
			t.Errorf("the drives of %s are %+v, want %+v", node, got.Drives[node], want)
		}
	}
}

// TestDescribedHoldsOnWhatTheImportWrote has the checks of both modules pass on a real cluster with the topology that an import wrote for it.
func TestDescribedHoldsOnWhatTheImportWrote(t *testing.T) {
	for name, c := range map[string]*model.Cluster{
		"a drive on each node":                   imported(t),
		"a mirror and a member without storage":  mirrored(t),
		"a mirror whose pool names another link": withLinks(t),
	} {
		t.Run(name, func(t *testing.T) {
			got := linstor.Import(c)
			pools := cluster.Import(c, got.Pools)

			if got.Section == nil || len(got.Refusals) > 0 || len(pools.Refusals) > 0 {
				t.Fatalf("the imports are %+v and %+v, want a section and no refusal", got, pools)
			}

			incusos.From(c).Virtual = false
			c.Topology = &topology.Topology{Name: "imported", Modules: map[string]any{
				"cluster": cluster.Settings{Pools: pools.Pools}, "linstor": got.Section,
			}}

			for _, node := range []string{"node-1", "node-2", "node-3"} {
				c.Topology.Nodes = append(c.Topology.Nodes, topology.Node{
					Name: node, Address: c.Members[node].Address, Drives: slices.Concat(pools.Drives[node], got.Drives[node]),
				})
			}

			requireNoError(t, "on what the import wrote", cluster.Described(c), linstor.Described(c))
		})
	}
}

func TestImportPassesItsOwnGate(t *testing.T) {
	for _, c := range []*model.Cluster{imported(t), mirrored(t)} {
		got := linstor.Import(c)
		if got.Section == nil {
			t.Fatalf("Import() = %+v, want a section", got)
		}

		top := topology.Topology{Name: "test", Modules: map[string]any{"linstor": got.Section}}
		for _, name := range []string{"node-1", "node-2", "node-3"} {
			top.Nodes = append(top.Nodes, topology.Node{Name: name, Drives: got.Drives[name]})
		}

		s, err := linstor.SettingsOf(&top)
		if err != nil || s == nil {
			t.Fatalf("SettingsOf() of the section %+v = %+v, %v, want it valid", got.Section, s, err)
		}
	}
}

func TestImportRefusesUnreadPools(t *testing.T) {
	c := imported(t)
	cluster.From(c).PoolsUnread = "no answer"

	got := linstor.Import(c)

	want := "the storage pools of the cluster couldn't be read: no answer"
	if got.Section != nil || len(got.Refusals) != 1 || got.Refusals[0].Error() != want {
		t.Errorf("Import() = %+v, want the refusal %q and no section", got, want)
	}
}

// places gives the resource group of the pool remote the storage pools names, and node-2 a ZFS dataset for each of datasets and no dataset for each of others.
func places(c *model.Cluster, names, datasets, others []string) {
	linstor.From(c).PlacesOn = map[string][]string{"remote": names}

	for _, name := range datasets {
		stored(c, "node-2", name, "linstor")
	}

	for _, name := range others {
		stored(c, "node-2", name, "")
	}
}

func TestImportNotesWhereTheGroupPlaces(t *testing.T) {
	c := imported(t)
	places(c, []string{"fast", "linstor", "slow"}, nil, nil)

	got := linstor.Import(c)
	requireWritten(t, got, linstor.Settings{Pool: "remote", Drives: []string{"linstor"}})
	requireNotes(t, got, "the resource group of the pool remote also places volumes on the storage pools fast and slow")

	c = imported(t)
	places(c, []string{"fast", "slow"}, nil, []string{"fast"})

	got = linstor.Import(c)
	requireNotes(t, got, "none of the storage pools fast and slow, which the resource group of the pool remote places on, is a ZFS dataset on a member", byHand)

	if got.Section != nil || strings.Contains(got.Notes[0], "linstor on node-1") {
		t.Errorf("Import() = %+v, want no section and a reason that doesn't list datasets", got)
	}
}

func TestImportNotesWhatItCantExpressWithoutASection(t *testing.T) {
	beside := "LINSTOR lists node-4, which isn't a member"

	for _, tc := range []struct {
		what   string
		change func(c *model.Cluster)
		want   []string
	}{
		{"two Incus pools", func(c *model.Cluster) {
			secondPool(c)
			stored(c, "node-2", "lvm", "")
		}, []string{"the storage pool lvm on node-2"}},
		{"no Incus pool", func(c *model.Cluster) {
			delete(cluster.From(c).Drivers, "remote")
			stored(c, "node-2", "lvm", "")
		}, []string{"the storage pool lvm on node-2"}},
		{"no Incus pool and two datasets", func(c *model.Cluster) {
			delete(cluster.From(c).Drivers, "remote")
			stored(c, "node-2", "extra", "data")
		}, []string{"the storage pool extra on node-2", "the storage pool linstor on node-1"}},
		{"an ambiguous storage pool", func(c *model.Cluster) {
			places(c, []string{}, []string{"extra"}, []string{"lvm"})
		}, []string{"the storage pool lvm on node-2", "the storage pool extra on node-2"}},
	} {
		c := imported(t)
		tc.change(c)
		linstor.From(c).Satellites["node-4"] = linstor.Satellite{}

		got := linstor.Import(c)
		if got.Section != nil {
			t.Errorf("%s: the section is %+v, want none", tc.what, got.Section)
		}

		requireNotes(t, got, append(tc.want, beside, byHand)...)
	}
}

func TestImportKeepsANoteOnOneLine(t *testing.T) {
	c := imported(t)
	linstor.From(c).PlaceCounts["remote"] = 4

	for node := range linstor.From(c).Satellites {
		satellite(c, node, func(s *linstor.Satellite) { s.OSPools = map[string]string{"linstor": "local"} })
	}

	got := linstor.Import(c)
	requireNotes(t, got, "os_pool is local", "place_count is 4")

	for _, note := range got.Notes {
		if strings.Contains(note, "\n") {
			t.Errorf("the note %q has a newline", note)
		}
	}
}
