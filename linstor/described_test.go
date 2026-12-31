package linstor_test

import (
	"errors"
	"slices"
	"testing"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/model"
)

const osDrive = "scsi-0QEMU_QEMU_HARDDISK_incus_linstor"

// asDescribed is the recorded cluster with section as its linstor section, the place count of the pool remote and the IncusOS pool under each storage pool.
func asDescribed(t *testing.T, section linstor.Settings) *model.Cluster {
	t.Helper()

	c := bootstrapped(t)
	c.Topology.Modules["linstor"] = section

	linstor.From(c).PlaceCounts = map[string]int{"remote": 2}

	for node := range c.Members {
		satellite(c, node, func(s *linstor.Satellite) { s.OSPools = map[string]string{"linstor": "linstor"} })
	}

	return c
}

// withoutIncusPool takes the pool remote out of what Incus and the model have of it.
func withoutIncusPool(c *model.Cluster) {
	local := cluster.From(c)
	delete(local.Pools, "remote")
	delete(local.Drivers, "remote")
	delete(local.PoolStatuses, "remote")
	delete(linstor.From(c).ResourceGroups, "remote")
}

// onOther puts node's IncusOS pool linstor on another drive.
func onOther(c *model.Cluster, node string) {
	onDrives(c, node, "linstor", "nvme-b")
	listed(c, node, "", osDrive)
}

func disklessInLINSTOR(c *model.Cluster, node string) {
	satellite(c, node, func(s *linstor.Satellite) { s.StoragePools, s.OSPools = []string{}, nil })
}

// describedCase is a change to asDescribed of the section and what Described says of it.
type describedCase struct {
	section linstor.Settings
	change  func(c *model.Cluster)
	want    string // "" when the check holds
}

func (tc describedCase) model(t *testing.T) *model.Cluster {
	t.Helper()

	c := asDescribed(t, tc.section)
	if tc.change != nil {
		tc.change(c)
	}

	return c
}

const (
	leftToTheCode = "Incus has no pool remote, which the topology leaves to the code of this repository. Apply that code"
	onOtherDrive  = "node-2's IncusOS pool linstor is on nvme-b, and the topology puts it on " + osDrive
)

// differing are the changes that Described fails on once LINSTOR is set up.
func differing() map[string]describedCase {
	return map[string]describedCase{
		"the pool before the code ran": {byCode(), withoutIncusPool, leftToTheCode},
		"the pool before the code ran, and another drive": {
			byCode(), func(c *model.Cluster) {
				withoutIncusPool(c)
				onOther(c, "node-2")
			}, leftToTheCode + ", " + onOtherDrive,
		},
		"no pool, which the setup creates": {remote, withoutIncusPool, "Incus has no pool remote. Run virga linstor setup"},
		"a pool of another driver": {
			remote, func(c *model.Cluster) { cluster.From(c).Drivers["remote"] = cluster.Driver{Name: "zfs"} },
			"the Incus pool remote has the driver zfs, and the topology has it on LINSTOR",
		},
		"another drive": {remote, func(c *model.Cluster) { onOther(c, "node-2") }, onOtherDrive},
		"a drive that the node doesn't have": {
			remote, func(c *model.Cluster) { onDrives(c, "node-2", "linstor", "nvme-b") },
			"node-2's IncusOS pool linstor lacks the drive " + osDrive + ", which IncusOS doesn't list on node-2",
		},
		"another type": {
			remote, func(c *model.Cluster) {
				underneath(c, "node-2", "linstor", func(p *incusos.Pool) { p.Type = "zfs-raid1" })
			}, "node-2's IncusOS pool linstor has the type zfs-raid1, and the topology gives it zfs-raid0",
		},
		"no IncusOS pool": {
			remote, func(c *model.Cluster) { withoutPools(c, "node-2", "linstor") },
			"node-2 has no IncusOS pool linstor, and the topology gives it one",
		},
		"another IncusOS pool under a storage pool in another case, on another drive": {
			linstor.Settings{Pool: "remote", Drives: []string{"linstor"}, StoragePool: "Linstor"}, func(c *model.Cluster) {
				onOther(c, "node-2")
				renamed(c, "node-2", "linstor", "tank")
				satellite(c, "node-2", func(s *linstor.Satellite) { s.OSPools = map[string]string{"linstor": "tank"} })
			}, "LINSTOR's storage pool linstor on node-2 is on the IncusOS pool tank, and the topology puts it on linstor, " +
				"node-2's IncusOS pool tank is on nvme-b, and the topology puts it on " + osDrive,
		},
		"a storage pool of another name": {
			remote, func(c *model.Cluster) {
				satellite(c, "node-2", func(s *linstor.Satellite) {
					s.StoragePools, s.OSPools = []string{"fast", "slow"}, map[string]string{"fast": "tank"}
				})
			}, "LINSTOR has no storage pool linstor on node-2, which the topology gives it. It has fast and slow there",
		},
		"a diskless member that the section gives storage": {
			remote, func(c *model.Cluster) { disklessInLINSTOR(c, "node-3") },
			"LINSTOR has no storage pool on node-3, and the topology doesn't list node-3 in diskless. Run virga linstor setup, or add node-3 to diskless",
		},
		"a member with storage that the section lists as diskless": {
			withoutStorage("node-3"), nil, "the topology lists node-3 in diskless, and LINSTOR has storage there, linstor",
		},
		"another place count": {
			remote, func(c *model.Cluster) { linstor.From(c).PlaceCounts["remote"] = 3 },
			"the pool remote has the place count 3 in LINSTOR, and the topology gives it 2",
		},
		"another place count of a group with a name of its own": {
			remote, func(c *model.Cluster) {
				s := linstor.From(c)
				s.ResourceGroups["remote"] = "ssd"
				s.PlaceCounts["ssd"] = 1
			}, "the pool remote has the place count 1 in LINSTOR, and the topology gives it 2",
		},
		"a section that isn't valid": {
			linstor.Settings{Drives: []string{"linstor"}}, nil, "topology cluster-linstor: the section of module linstor: the pool has no name",
		},
	}
}

func TestDescribed(t *testing.T) {
	for name, tc := range differing() {
		t.Run(name, func(t *testing.T) {
			requireError(t, linstor.Described(tc.model(t)), tc.want)
		})
	}

	for name, tc := range map[string]describedCase{
		"as the section has it": {section: remote},
		"a drive that the pool names by another link": {
			section: remote,
			change:  func(c *model.Cluster) { byAnotherLink(c, "node-2", "linstor", osDrive, "wwn-0x5000") },
		},
		"a diskless member that the section lists": {
			section: withoutStorage("node-3"),
			change: func(c *model.Cluster) {
				disklessInLINSTOR(c, "node-3")
				withoutPools(c, "node-3", "linstor")
			},
		},
		"a storage pool that LINSTOR writes in another case": {
			section: linstor.Settings{Pool: "remote", Drives: []string{"linstor"}, StoragePool: "Linstor"},
		},
		"a member that the topology lacks": {
			section: remote,
			change: func(c *model.Cluster) {
				c.Members["node-9"] = model.Member{Status: model.Online}
				linstor.From(c).Satellites["node-9"] = linstor.Satellite{Connection: "ONLINE"}
			},
		},
		"a node that hasn't joined": {
			section: remote,
			change: func(c *model.Cluster) {
				withoutPools(outside(c, "node-3"), "node-3", "linstor")
				delete(linstor.From(c).Satellites, "node-3")
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			requireNoError(t, "of Described", linstor.Described(tc.model(t)))
		})
	}
}

func TestDescribedBeforeTheSetup(t *testing.T) {
	for want, c := range map[string]*model.Cluster{
		"storage.linstor.controller_connection is unset, so LINSTOR isn't set up on this cluster. Bring the controller and run virga linstor setup": withoutLINSTOR(bootstrapped(t)),
		"LINSTOR doesn't list node-1, node-2 and node-3. Run virga linstor setup":                                                                   toSetUp(t, byCode()),
	} {
		err := linstor.Described(c)
		requireError(t, err, want)
		requireWontRecover(t, err, true)
		requireError(t, linstor.Synced(c), want)
	}

	// While one member isn't listed, the drives of the others aren't compared either.
	c := asDescribed(t, remote)
	onOther(c, "node-1")
	delete(linstor.From(c).Satellites, "node-2")
	requireError(t, linstor.Described(c), "LINSTOR doesn't list node-2. Run virga linstor setup")
}

func TestDescribedWithoutASection(t *testing.T) {
	c := asDescribed(t, remote)
	withoutIncusPool(c)
	delete(c.Topology.Modules, "linstor")
	requireNoError(t, "without a section", linstor.Described(c))

	c = withoutLINSTOR(bootstrapped(t))
	delete(c.Topology.Modules, "linstor")
	requireNoError(t, "without a section and a controller", linstor.Described(c))
}

func TestDescribedWithoutATopology(t *testing.T) {
	c := asDescribed(t, remote)
	c.Topology = nil
	requireNoError(t, "without a topology", linstor.Described(c))
}

func TestDescribedPassesOverWhatWasntRead(t *testing.T) {
	requireNoError(t, "on a model that has neither the place counts nor the IncusOS pools", linstor.Described(bootstrapped(t)))

	for name, change := range map[string]func(c *model.Cluster){
		"the lists of the controller": func(c *model.Cluster) {
			s := linstor.From(c)
			s.Unread, s.Satellites, s.PlaceCounts = "no route", map[string]linstor.Satellite{}, nil
			onOther(c, "node-2")
		},
		"the pools of Incus": func(c *model.Cluster) {
			s := cluster.From(c)
			s.PoolsUnread, s.Pools, s.Drivers = "no route", nil, nil
			linstor.From(c).ResourceGroups = nil
		},
		"the pool on one member": func(c *model.Cluster) {
			cluster.From(c).Pools["remote"]["node-2"] = cluster.Pool{Unread: "no route"}
		},
		"a node": func(c *model.Cluster) {
			incusos.From(c).Nodes["node-2"] = incusos.Node{Unread: "no route"}
		},
	} {
		c := asDescribed(t, remote)
		change(c)
		requireNoError(t, "with "+name+" unread", linstor.Described(c))
	}
}

func TestDescribedWontRecover(t *testing.T) {
	for name, tc := range differing() {
		err := linstor.Described(tc.model(t))
		if !errors.Is(err, model.ErrWontRecover) {
			t.Errorf("%s: %v isn't marked as one that waiting won't fix", name, err)
		}
	}

	none := model.New()
	none.SetPart("linstor", &linstor.State{})

	err := linstor.Described(none)
	if !errors.Is(err, model.ErrNoCluster) || !errors.Is(err, model.ErrWontRecover) {
		t.Errorf("Described without a cluster = %v, want ErrNoCluster, marked as one that waiting won't fix", err)
	}

	// Only this failure is one of a reading, which the next one can mend.
	unread := asDescribed(t, remote)
	unread.Server, unread.Members, unread.MembersUnread = nil, map[string]model.Member{}, "no quorum"

	err = linstor.Described(unread)
	requireContains(t, err, "no quorum")
	requireWontRecover(t, err, false)
}

func TestModuleListsItsChecks(t *testing.T) {
	names := checkNames(linstor.Module{}.Checks())
	if !slices.Equal(names, []string{"linstor.synced", "linstor.agrees", "linstor.described"}) {
		t.Fatalf("the module lists the checks %q, want synced, agrees and described", names)
	}
}
