package cluster_test

import (
	"errors"
	"slices"
	"testing"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/topology"
)

// describedCase is a change to the recorded cluster of three members and what Described says of it.
type describedCase struct {
	section string // the cluster section, "" for the recorded one
	change  func(c *model.Cluster)
	want    string // "" when the check holds
}

const (
	dataDrive = "scsi-0QEMU_QEMU_HARDDISK_incus_data"
	fastDrive = "scsi-0QEMU_QEMU_HARDDISK_incus_fast"
)

// inPool gives node the drive id in the IncusOS pool named pool, in none when it is "", without a change to the pool.
func inPool(c *model.Cluster, node, pool, id string) {
	changeNode(c, node, func(n *incusos.Node) {
		n.Drives = append(slices.Clone(n.Drives), incusos.Drive{ID: byID + id, MemberPool: pool})
	})
}

const (
	bulkByCode = `pools:
  - {name: data, driver: zfs, drives: [data]}
  - {name: bulk, driver: zfs, in_local: [node-1, node-2, node-3], created_by: code}`
	bulkByBootstrap = `pools:
  - {name: data, driver: zfs, drives: [data]}
  - {name: bulk, driver: zfs, in_local: [node-1, node-2, node-3]}`
	dataInLocal = `pools:
  - {name: data, driver: zfs, drives: [data], in_local: [node-2]}`
)

// bulkVolumes gives nodes the volume bulk in IncusOS's pool local.
func bulkVolumes(nodes ...string) func(c *model.Cluster) {
	return func(c *model.Cluster) {
		for _, node := range nodes {
			volumeInLocal(c, node, "bulk", 0)
		}
	}
}

// withoutNode takes node out of c's topology.
func withoutNode(c *model.Cluster, node string) {
	c.Topology.Nodes = slices.DeleteFunc(slices.Clone(c.Topology.Nodes), func(n topology.Node) bool { return n.Name == node })
}

// differing are the changes that Described fails on for another reason than a cluster that isn't formed.
var differing = map[string]describedCase{
	"a node that hasn't joined": {
		change: func(c *model.Cluster) { delete(c.Members, "node-3") },
		want:   "node-3 is in the topology and isn't a member. Run virga cluster join node-3",
	},
	"two nodes that haven't joined": {
		change: func(c *model.Cluster) {
			delete(c.Members, "node-2")
			delete(c.Members, "node-3")
		},
		want: "node-2 and node-3 are in the topology and aren't members. Run virga cluster join for each of them",
	},
	"a node that hasn't joined and has no storage yet": {
		change: func(c *model.Cluster) {
			delete(c.Members, "node-3")
			changeNode(c, "node-3", func(n *incusos.Node) { n.Pools = nil })
		},
		want: "node-3 is in the topology and isn't a member. Run virga cluster join node-3",
	},
	"a member that the topology lacks": {
		change: func(c *model.Cluster) { withoutNode(c, "node-3") },
		want:   "node-3 is a member and isn't in the topology. Add it to the topology, or remove it from the cluster",
	},
	"two members that the topology lacks": {
		change: func(c *model.Cluster) {
			withoutNode(c, "node-2")
			withoutNode(c, "node-3")
		},
		want: "node-2 and node-3 are members and aren't in the topology. Add them to the topology, or remove them from the cluster",
	},
	"a pool left to the code before the code ran": {
		section: bulkByCode,
		change:  bulkVolumes("node-1", "node-2", "node-3"),
		want:    "Incus has no pool bulk, which the topology leaves to the code of this repository. Apply that code",
	},
	"a pool left to the code, whose storage a node lacks": {
		section: bulkByCode,
		change:  bulkVolumes("node-1", "node-3"),
		want: "Incus has no pool bulk, which the topology leaves to the code of this repository. Apply that code, " +
			"node-2 has no volume bulk in IncusOS's pool local, and the topology puts it there",
	},
	"a pool that Incus lacks": {
		change: func(c *model.Cluster) { delete(cluster.From(c).Pools, "data") },
		want:   "Incus has no pool data. Create it, or take it out of the topology",
	},
	"a pool that Incus lacks and no node has storage for": {
		section: bulkByBootstrap,
		want:    "Incus has no pool bulk. Create it, or take it out of the topology",
	},
	"another drive": {
		change: func(c *model.Cluster) {
			onDrives(c, "node-2", "data", "zfs-raid0", "nvme-b")
			inPool(c, "node-2", "", dataDrive)
		},
		want: "node-2's IncusOS pool data is on nvme-b, and the topology puts it on " + dataDrive,
	},
	"a drive that is in another pool": {
		change: func(c *model.Cluster) {
			onDrives(c, "node-2", "data", "zfs-raid0", "nvme-b")
			onDrives(c, "node-2", "tank", "zfs-raid0", dataDrive)
		},
		want: "node-2's IncusOS pool data is on nvme-b, and the topology puts it on " + dataDrive,
	},
	"a drive that the node doesn't have": {
		change: func(c *model.Cluster) { onDrives(c, "node-2", "data", "zfs-raid0", "nvme-b") },
		want:   "node-2's IncusOS pool data lacks the drive " + dataDrive + ", which IncusOS doesn't list on node-2",
	},
	"one drive of two that the node doesn't have": {
		section: "pools: [{name: data, driver: zfs, drives: [data, fast], layout: zfs-raid1}]",
		change: func(c *model.Cluster) {
			for _, node := range []string{"node-1", "node-2", "node-3"} {
				onDrives(c, node, "data", "zfs-raid1", dataDrive, fastDrive)
			}

			onDrives(c, "node-2", "data", "zfs-raid1", dataDrive)
		},
		want: "node-2's IncusOS pool data lacks the drive " + fastDrive + ", which IncusOS doesn't list on node-2",
	},
	"one drive of two, and the other is free": {
		section: "pools: [{name: data, driver: zfs, drives: [fast, data], layout: zfs-raid1}]",
		change: func(c *model.Cluster) {
			for _, node := range []string{"node-1", "node-2", "node-3"} {
				onDrives(c, node, "data", "zfs-raid1", dataDrive, fastDrive)
			}

			onDrives(c, "node-2", "data", "zfs-raid1", dataDrive)
			inPool(c, "node-2", "", fastDrive)
		},
		want: "node-2's IncusOS pool data is on " + dataDrive + ", and the topology puts it on " + dataDrive + " and " + fastDrive,
	},
	"an extra drive": {
		change: func(c *model.Cluster) { onDrives(c, "node-2", "data", "zfs-raid0", dataDrive, "nvme-b") },
		want:   "node-2's IncusOS pool data is on nvme-b and " + dataDrive + ", and the topology puts it on " + dataDrive,
	},
	"an extra drive beside one that the pool names by another link": {
		change: func(c *model.Cluster) {
			onDrives(c, "node-2", "data", "zfs-raid0", dataDrive, "nvme-b")
			underLink(c, "node-2", "data", dataDrive, "wwn-0x5000")
		},
		want: "node-2's IncusOS pool data is on nvme-b and " + dataDrive + ", and the topology puts it on " + dataDrive,
	},
	"a second drive and another type": {
		change: func(c *model.Cluster) {
			onDrives(c, "node-2", "data", "zfs-raid1", dataDrive, "nvme-b")
		},
		want: "node-2's IncusOS pool data has the type zfs-raid1, and the topology gives it zfs-raid0, " +
			"node-2's IncusOS pool data is on nvme-b and scsi-0QEMU_QEMU_HARDDISK_incus_data, and the topology puts it on scsi-0QEMU_QEMU_HARDDISK_incus_data",
	},
	"another type": {
		change: func(c *model.Cluster) {
			onDrives(c, "node-2", "data", "zfs-raid1", dataDrive)
		},
		want: "node-2's IncusOS pool data has the type zfs-raid1, and the topology gives it zfs-raid0",
	},
	"an IncusOS pool without a drive": {
		change: func(c *model.Cluster) {
			onDrives(c, "node-2", "data", "zfs-raid0")
			inPool(c, "node-2", "", dataDrive)
		},
		want: "node-2's IncusOS pool data is on no drive, and the topology puts it on scsi-0QEMU_QEMU_HARDDISK_incus_data",
	},
	"no IncusOS pool": {
		change: func(c *model.Cluster) { changeNode(c, "node-2", func(n *incusos.Node) { n.Pools = nil }) },
		want:   "node-2 has no IncusOS pool data, and the topology gives it one",
	},
	"a node in in_local without the volume": {
		section: dataInLocal,
		want:    "node-2 has no volume data in IncusOS's pool local, and the topology puts it there",
	},
	"a drive without an id on a real cluster": {
		change: func(c *model.Cluster) {
			onlyNode1Real(c, "10.171.0.11")
			c.Topology.Nodes[0].Drives[0].ID = ""
		},
		want: "node-1's IncusOS pool data is on ata-data, and the topology puts it on the drive data without an id",
	},
	"an address of a real cluster": {
		change: func(c *model.Cluster) { onlyNode1Real(c, "10.171.0.12") },
		want:   "node-1 has the address 10.171.0.11:8443 in the cluster, and the topology gives it 10.171.0.12:8443",
	},
	"a section that isn't valid, beside a node that hasn't joined": {
		section: "pools: [{name: data, driver: btrfs, drives: [data]}]",
		change:  func(c *model.Cluster) { delete(c.Members, "node-3") },
		want: "node-3 is in the topology and isn't a member. Run virga cluster join node-3, " +
			`topology reference: the section of module cluster: pool data has driver "btrfs", and Virga creates zfs pools only`,
	},
}

// onlyNode1Real makes c a real cluster of node-1 alone, whose topology gives it address and the drive that it has.
func onlyNode1Real(c *model.Cluster, address string) {
	incusos.From(c).Virtual = false

	for _, node := range []string{"node-2", "node-3"} {
		delete(c.Members, node)
		withoutNode(c, node)
	}

	c.Topology.Nodes[0].Address = address
	c.Topology.Nodes[0].Drives = slices.Clone(c.Topology.Nodes[0].Drives)
	c.Topology.Nodes[0].Drives[0].ID = "ata-data"

	onDrives(c, "node-1", "data", "zfs-raid0", "ata-data")
}

// model is the recorded cluster after the case's change.
func (tc describedCase) model(t *testing.T) *model.Cluster {
	t.Helper()

	c := recorded(t, "clustered.json")
	if tc.section != "" {
		c.Topology = withSection(t, tc.section)
	}

	if tc.change != nil {
		tc.change(c)
	}

	return c
}

func TestDescribed(t *testing.T) {
	for name, tc := range differing {
		t.Run(name, func(t *testing.T) {
			requireError(t, cluster.Described(tc.model(t)), tc.want)
		})
	}

	for name, tc := range map[string]describedCase{
		"as recorded": {},
		"the volume of a node in in_local": {
			section: dataInLocal,
			change:  func(c *model.Cluster) { volumeInLocal(c, "node-2", "data", 0) },
		},
		"the drives in another order": {
			section: "pools: [{name: data, driver: zfs, drives: [data, fast], layout: zfs-raid1}]",
			change: func(c *model.Cluster) {
				for _, node := range []string{"node-1", "node-2", "node-3"} {
					onDrives(c, node, "data", "zfs-raid1", fastDrive, dataDrive)
				}
			},
		},
		"a drive that the pool names by another link": {
			change: func(c *model.Cluster) { underLink(c, "node-2", "data", dataDrive, "wwn-0x5000") },
		},
		"a drive that the topology names by the pool's link": {
			change: func(c *model.Cluster) {
				onlyNode1Real(c, "10.171.0.11")
				underLink(c, "node-1", "data", "ata-data", "wwn-0x5000")
				c.Topology.Nodes[0].Drives[0].ID = "wwn-0x5000"
			},
		},
		"a cache drive, which the pool's drives leave out": {
			change: func(c *model.Cluster) { inPool(c, "node-2", "data", "nvme-cache") },
		},
		"a degraded drive, which the pool's drives leave out": {
			section: "pools: [{name: data, driver: zfs, drives: [data, fast], layout: zfs-raid1}]",
			change: func(c *model.Cluster) {
				for _, node := range []string{"node-1", "node-2", "node-3"} {
					onDrives(c, node, "data", "zfs-raid1", dataDrive)
					inPool(c, node, "data", fastDrive)
				}
			},
		},
		"another quota": {
			section: `pools: [{name: data, driver: zfs, drives: [data], in_local: [node-2], local_quota: 2GiB}]`,
			change:  func(c *model.Cluster) { volumeInLocal(c, "node-2", "data", gib) },
		},
		"a pool that the section lacks": {
			change: func(c *model.Cluster) { incusPool(c, "scratch", "dir", "/srv/a", "/srv/b", "/srv/a") },
		},
		"a pool that Incus lists as Pending": {
			section: bulkByCode,
			change: func(c *model.Cluster) {
				bulkVolumes("node-1", "node-2", "node-3")(c)
				givePool(cluster.From(c), "bulk", "Pending", map[string]cluster.Pool{"node-1": {Status: "Pending"}})
			},
		},
		"no section": {change: func(c *model.Cluster) { delete(c.Topology.Modules, "cluster") }},
	} {
		t.Run(name, func(t *testing.T) {
			requireCheck(t, cluster.Described(tc.model(t)), "")
		})
	}
}

func TestDescribedOnRecordedModels(t *testing.T) {
	for file, want := range map[string]string{
		"clustered.json":    "",
		"three-staged.json": "",
		"lost.json":         "",
		"founded.json":      "node-2 and node-3 are in the topology and aren't members. Run virga cluster join for each of them",
		"removed.json":      "node-1 is in the topology and isn't a member. Run virga cluster join node-1",
		"installed.json":    "no cluster is formed",
	} {
		t.Run(file, func(t *testing.T) {
			requireCheck(t, cluster.Described(recorded(t, file)), want)
		})
	}
}

func TestDescribedComparesAddresses(t *testing.T) {
	for _, tc := range []struct {
		topology, member string
		differs          bool
	}{
		{"10.0.0.11", "10.0.0.11:8443", false},
		{"10.0.0.11:8443", "10.0.0.11:8443", false},
		{"10.0.0.12", "10.0.0.11:8443", true},
		{"10.0.0.11", "10.0.0.11:9443", true},
		{"10.0.0.11:9443", "10.0.0.11:9443", false},
		{"2001:db8::1", "[2001:0db8:0:0:0:0:0:1]:8443", false},
		{"[2001:db8::1]:8443", "[2001:0db8:0:0:0:0:0:1]:8443", false},
		{"2001:db8::2", "[2001:db8::1]:8443", true},
		{"::ffff:10.0.0.11", "10.0.0.11:8443", false},
		{"10.0.0.11", "[::ffff:10.0.0.11]:8443", false},
		{"::ffff:10.0.0.12", "10.0.0.11:8443", true},
		{"node-1.example.org", "10.0.0.11:8443", false},
		{"10.0.0.11", "node-1.example.org:8443", false},
	} {
		c := describedCase{change: func(c *model.Cluster) {
			onlyNode1Real(c, tc.topology)
			c.Members["node-1"] = model.Member{Address: tc.member, Status: cluster.Online}
		}}.model(t)

		err := cluster.Described(c)
		if (err != nil) != tc.differs {
			t.Errorf("Described with the address %s in the topology and %s in the cluster = %v, want it to fail: %t", tc.topology, tc.member, err, tc.differs)
		}

		onDrives(c, "node-1", "data", "zfs-raid0", dataDrive)
		incusos.From(c).Virtual = true

		err = cluster.Described(c)
		if err != nil {
			t.Errorf("Described on a virtual cluster with %s and %s = %v, want it to hold", tc.topology, tc.member, err)
		}
	}
}

func TestDescribedWithoutATopology(t *testing.T) {
	c := recorded(t, "clustered.json")
	c.Topology = nil
	requireCheck(t, cluster.Described(c), "")

	c = recorded(t, "installed.json")
	c.Topology = nil
	requireCheck(t, cluster.Described(c), "no cluster is formed")
}

func TestDescribedPassesOverWhatWasntRead(t *testing.T) {
	for name, change := range map[string]func(c *model.Cluster){
		"a pool on one member": func(c *model.Cluster) {
			cluster.From(c).Pools["data"]["node-2"] = cluster.Pool{Unread: "no route"}
		},
		"every pool": func(c *model.Cluster) {
			s := cluster.From(c)
			s.Pools, s.PoolsUnread = map[string]map[string]cluster.Pool{}, "no route"
		},
		"a node": func(c *model.Cluster) {
			incusos.From(c).Nodes["node-2"] = incusos.Node{Unread: "no route"}
		},
		"a node that isn't ready": func(c *model.Cluster) {
			changeNode(c, "node-2", func(n *incusos.Node) { n.Ready, n.Pools = false, nil })
		},
	} {
		t.Run(name, func(t *testing.T) {
			requireCheck(t, cluster.Described(describedCase{change: change}.model(t)), "")
		})
	}
}

func TestDescribedWontRecover(t *testing.T) {
	for name, tc := range differing {
		err := cluster.Described(tc.model(t))
		if !errors.Is(err, model.ErrWontRecover) {
			t.Errorf("%s: %v isn't marked as one that waiting won't fix", name, err)
		}
	}

	err := cluster.Described(recorded(t, "installed.json"))
	if !errors.Is(err, model.ErrNoCluster) || !errors.Is(err, model.ErrWontRecover) {
		t.Errorf("Described without a cluster = %v, want ErrNoCluster, marked as one that waiting won't fix", err)
	}

	// Only this failure is one of a reading, which the next one can mend.
	err = cluster.Described(listless(recorded(t, "clustered.json")))
	if !errors.Is(err, model.ErrMembersUnread) || errors.Is(err, model.ErrWontRecover) {
		t.Errorf("Described with the member list unread = %v, want ErrMembersUnread without the mark", err)
	}
}

func TestHealthyLeavesTheDescriptionToDescribed(t *testing.T) {
	for _, name := range []string{"a node that hasn't joined", "another drive", "another type"} {
		requireCheck(t, cluster.Healthy(differing[name].model(t)), "")
	}
}

func TestQuotaDifferences(t *testing.T) {
	const (
		withQuota    = `pools: [{name: data, driver: zfs, drives: [data], in_local: [node-2], local_quota: 20GiB}]`
		withoutQuota = dataInLocal
		after        = ". Only a new volume gets the quota of the topology"
	)

	volume := func(quota int64) func(c *model.Cluster) {
		return func(c *model.Cluster) { volumeInLocal(c, "node-2", "data", quota) }
	}

	for name, tc := range map[string]describedCase{
		"another quota":                  {section: withQuota, change: volume(10 * gib), want: "the volume local/data on node-2 has a quota of 10GiB, and the topology gives it 20GiB"},
		"a quota where the key is unset": {section: withoutQuota, change: volume(10 * gib), want: "the volume local/data on node-2 has a quota of 10GiB, and the topology gives it none"},
		"no quota where the key is set":  {section: withQuota, change: volume(0), want: "the volume local/data on node-2 has no quota, and the topology gives it 20GiB"},
		"a quota with a decimal unit": {
			section: `pools: [{name: data, driver: zfs, drives: [data], in_local: [node-2], local_quota: 20GB}]`,
			change:  volume(10 * gib),
			want:    "the volume local/data on node-2 has a quota of 10GiB, and the topology gives it 20GB",
		},
		"the same quota":  {section: withQuota, change: volume(20 * gib)},
		"no quota at all": {section: withoutQuota, change: volume(0)},
		"no volume":       {section: withQuota},
		"a node that wasn't read": {section: withQuota, change: func(c *model.Cluster) {
			volume(10 * gib)(c)
			changeNode(c, "node-2", func(n *incusos.Node) { n.Unread = "no answer" })
		}},
		"no topology": {change: func(c *model.Cluster) { c.Topology = nil }},
		"no section":  {change: func(c *model.Cluster) { delete(c.Topology.Modules, "cluster") }},
		"as recorded": {},
	} {
		t.Run(name, func(t *testing.T) {
			var want []module.Line
			if tc.want != "" {
				want = []module.Line{{Label: "differs", Text: tc.want + after}}
			}

			got := cluster.Module{}.Differences(tc.model(t))
			if !slices.Equal(got, want) {
				t.Errorf("Differences = %q, want %q", got, want)
			}
		})
	}
}
