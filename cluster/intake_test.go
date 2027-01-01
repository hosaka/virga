package cluster_test

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/topology"
)

const gib = 1 << 30

const byID = "/dev/disk/by-id/"

// onDrives gives node an IncusOS pool named pool of the type kind on the drives ids, in place of one of that name and its drives.
func onDrives(c *model.Cluster, node, pool, kind string, ids ...string) {
	n := incusos.From(c).Nodes[node]
	n.Pools = slices.DeleteFunc(slices.Clone(n.Pools), func(p incusos.Pool) bool { return p.Name == pool })
	n.Drives = slices.DeleteFunc(slices.Clone(n.Drives), func(d incusos.Drive) bool { return d.MemberPool == pool })

	paths := make([]string, len(ids))
	for i, id := range ids {
		paths[i] = byID + id
		n.Drives = append(n.Drives, incusos.Drive{ID: paths[i], MemberPool: pool})
	}

	n.Pools = append(n.Pools, incusos.Pool{Name: pool, Type: kind, Drives: paths})
	incusos.From(c).Nodes[node] = n
}

// underLink has node's IncusOS pool name its drive id by link, the one that the pool was created with. The drive keeps its id.
func underLink(c *model.Cluster, node, pool, id, link string) {
	changeNode(c, node, func(n *incusos.Node) {
		n.Pools = slices.Clone(n.Pools)

		p := &n.Pools[slices.IndexFunc(n.Pools, func(p incusos.Pool) bool { return p.Name == pool })]
		p.Drives = slices.Clone(p.Drives)
		p.Drives[slices.Index(p.Drives, byID+id)] = byID + link
	})
}

// withLinks is withTwoDrives whose pools name one drive of node-1 and both of node-2 by another link than its id.
func withLinks(t *testing.T) *model.Cluster {
	t.Helper()

	c := withTwoDrives(t)
	underLink(c, "node-1", "data", "nvme-a-node-1", "wwn-0x5001")
	underLink(c, "node-2", "data", "nvme-a-node-2", "wwn-0x5004")
	underLink(c, "node-2", "data", "nvme-b-node-2", "wwn-0x5003")

	return c
}

// volumeInLocal gives node the volume name in IncusOS's pool local, without a quota when quota is 0.
func volumeInLocal(c *model.Cluster, node, name string, quota int64) {
	n := incusos.From(c).Nodes[node]
	n.Pools = slices.Clone(n.Pools)

	i := slices.IndexFunc(n.Pools, func(p incusos.Pool) bool { return p.Name == "local" })
	n.Pools[i].Volumes = append(slices.Clone(n.Pools[i].Volumes), name)

	if quota > 0 {
		n.Pools[i].Quotas = map[string]int64{name: quota}
	}

	incusos.From(c).Nodes[node] = n
}

// incusPool gives the cluster a pool of the driver with the source of each member, in the order node-1, node-2, node-3.
func incusPool(c *model.Cluster, name, driver string, sources ...string) {
	s := cluster.From(c)
	s.Drivers[name] = cluster.Driver{Name: driver}
	s.Pools[name] = map[string]cluster.Pool{}

	for i, source := range sources {
		s.Pools[name][fmt.Sprintf("node-%d", i+1)] = cluster.Pool{Status: "Created", Source: source}
	}
}

// withLocalVolumes is clustered.json with data on the drive of node-1 and in local on node-2 and node-3.
func withLocalVolumes(t *testing.T, quota2, quota3 int64) *model.Cluster {
	t.Helper()

	c := recorded(t, "clustered.json")
	incusPool(c, "data", "zfs", "data/incus", "local/data", "local/data")
	volumeInLocal(c, "node-2", "data", quota2)
	volumeInLocal(c, "node-3", "data", quota3)

	return c
}

func withTwoDrives(t *testing.T) *model.Cluster {
	t.Helper()

	c := recorded(t, "clustered.json")
	for _, node := range []string{"node-1", "node-2", "node-3"} {
		onDrives(c, node, "data", "zfs-raid1", "nvme-b-"+node, "nvme-a-"+node)
	}

	return c
}

func requireNoRefusal(t *testing.T, got cluster.Imported) {
	t.Helper()

	if len(got.Refusals) > 0 {
		t.Fatalf("the refusals are %q, want none", got.Refusals)
	}
}

func requireRefusal(t *testing.T, got cluster.Imported, want string) {
	t.Helper()

	if len(got.Refusals) != 1 || got.Refusals[0].Error() != want {
		t.Fatalf("the refusals are %q, want %q", got.Refusals, want)
	}

	if len(got.Pools) != 0 || len(got.Drives) != 0 {
		t.Fatalf("a refused pool is in the section: %+v, drives %+v", got.Pools, got.Drives)
	}
}

func requirePools(t *testing.T, got []cluster.PoolSettings, want ...cluster.PoolSettings) {
	t.Helper()

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("the pools are %+v, want %+v", got, want)
	}
}

func TestImportWritesAPoolOnDrives(t *testing.T) {
	got := cluster.Import(recorded(t, "clustered.json"), nil)
	requireNoRefusal(t, got)
	requirePools(t, got.Pools, cluster.PoolSettings{Name: "data", Driver: "zfs", Drives: []string{"data"}})

	drive := []topology.Drive{{Name: "data", ID: "scsi-0QEMU_QEMU_HARDDISK_incus_data"}}
	want := map[string][]topology.Drive{"node-1": drive, "node-2": drive, "node-3": drive}

	if !reflect.DeepEqual(got.Drives, want) {
		t.Fatalf("the drives are %+v, want %+v", got.Drives, want)
	}

	if len(got.LeftOut) != 0 || len(got.Quotas) != 0 {
		t.Fatalf("left out %+v, quotas %q, want none", got.LeftOut, got.Quotas)
	}

	got = cluster.Import(withTwoDrives(t), nil)
	requireNoRefusal(t, got)
	requirePools(t, got.Pools, cluster.PoolSettings{Name: "data", Driver: "zfs", Drives: []string{"data1", "data2"}, Layout: "zfs-raid1"})

	two := []topology.Drive{{Name: "data1", ID: "nvme-a-node-2"}, {Name: "data2", ID: "nvme-b-node-2"}}
	if !reflect.DeepEqual(got.Drives["node-2"], two) {
		t.Fatalf("the drives of node-2 are %+v, want %+v", got.Drives["node-2"], two)
	}
}

func TestImportGivesADriveItsIDAndNotThePoolsLink(t *testing.T) {
	got := cluster.Import(withLinks(t), nil)
	requireNoRefusal(t, got)

	for _, node := range []string{"node-1", "node-2", "node-3"} {
		want := []topology.Drive{{Name: "data1", ID: "nvme-a-" + node}, {Name: "data2", ID: "nvme-b-" + node}}
		if !reflect.DeepEqual(got.Drives[node], want) {
			t.Errorf("the drives of %s are %+v, want %+v", node, got.Drives[node], want)
		}
	}
}

// TestDescribedHoldsOnWhatTheImportWrote has the check pass on a real cluster with the topology that an import wrote for it.
func TestDescribedHoldsOnWhatTheImportWrote(t *testing.T) {
	for name, c := range map[string]*model.Cluster{
		"a pool on a drive":     recorded(t, "clustered.json"),
		"two drives":            withTwoDrives(t),
		"drives by other links": withLinks(t),
		"volumes in local":      withLocalVolumes(t, 20*gib, 0),
		"names that would meet": withNamesThatMeet(t),
	} {
		t.Run(name, func(t *testing.T) {
			got := cluster.Import(c, nil)
			requireNoRefusal(t, got)

			incusos.From(c).Virtual = false
			c.Topology = &topology.Topology{Name: "imported", Modules: map[string]any{"cluster": cluster.Settings{Pools: got.Pools}}}

			for _, node := range []string{"node-1", "node-2", "node-3"} {
				c.Topology.Nodes = append(c.Topology.Nodes, topology.Node{Name: node, Address: c.Members[node].Address, Drives: got.Drives[node]})
			}

			requireCheck(t, cluster.Described(c), "")
		})
	}
}

func TestImportPutsLocalVolumesInLocal(t *testing.T) {
	got := cluster.Import(withLocalVolumes(t, 20*gib, 20*gib), nil)
	requireNoRefusal(t, got)
	requirePools(t, got.Pools, cluster.PoolSettings{
		Name: "data", Driver: "zfs", Drives: []string{"data"}, InLocal: []string{"node-2", "node-3"}, LocalQuota: "20GiB",
	})

	if len(got.Drives) != 1 || len(got.Drives["node-1"]) != 1 || len(got.Quotas) != 0 {
		t.Fatalf("the drives are %+v and the quotas %q, want a drive on node-1 alone and no quotas", got.Drives, got.Quotas)
	}

	for _, test := range []struct {
		quota2, quota3 int64
		want           []string
	}{
		{20 * gib, 30 * gib, []string{
			"the volume data in local on node-2 has a quota of 20GiB",
			"the volume data in local on node-3 has a quota of 30GiB",
		}},
		{20 * gib, 0, []string{
			"the volume data in local on node-2 has a quota of 20GiB",
			"the volume data in local on node-3 has no quota",
		}},
		{0, 0, nil},
	} {
		got = cluster.Import(withLocalVolumes(t, test.quota2, test.quota3), nil)
		requireNoRefusal(t, got)

		if len(got.Pools) != 1 || got.Pools[0].LocalQuota != "" || !slices.Equal(got.Quotas, test.want) {
			t.Fatalf("the pools are %+v and the quotas %q, want no local_quota and %q", got.Pools, got.Quotas, test.want)
		}
	}
}

func withPoolsToLeaveOut(t *testing.T) *model.Cluster {
	t.Helper()

	c := recorded(t, "clustered.json")
	incusPool(c, "local", "zfs", "local/incus", "local/incus", "local/incus")
	incusPool(c, "linstor", "linstor", "linstor", "linstor", "linstor")
	incusPool(c, "owned", "zfs", "tank/owned", "tank/owned", "tank/owned")
	incusPool(c, "scratch", "dir", "/srv/a", "/srv/b", "/srv/a")

	return c
}

// withNetwork is clustered.json with the physical network uplink and the parent of it on node-1, node-2 and node-3.
func withNetwork(t *testing.T, parents ...string) *model.Cluster {
	t.Helper()

	c := recorded(t, "clustered.json")
	s := cluster.From(c)
	s.PhysicalNetworks = []string{"uplink"}
	s.NetworkStatuses = map[string]string{"uplink": "Created"}
	s.PhysicalParents = map[string]map[string]string{"uplink": {}}

	for i, parent := range parents {
		s.PhysicalParents["uplink"][fmt.Sprintf("node-%d", i+1)] = parent
	}

	return c
}

func requireLeftOutNetwork(t *testing.T, got cluster.Imported, want cluster.LeftOutNetwork) {
	t.Helper()

	requireNoRefusal(t, got)

	if len(got.Networks) != 0 || !reflect.DeepEqual(got.LeftOutNetworks, []cluster.LeftOutNetwork{want}) {
		t.Fatalf("the networks are %+v and those left out %+v, want %+v left out alone", got.Networks, got.LeftOutNetworks, want)
	}
}

func TestImportWritesTheNetworks(t *testing.T) {
	c := withNetwork(t, "br0", "br0", "br0")
	s := cluster.From(c)
	s.PhysicalNetworks = []string{"dmz", "uplink"}
	s.PhysicalParents["dmz"] = map[string]string{"node-1": "vlan5", "node-2": "vlan5", "node-3": "vlan5"}

	got := cluster.Import(c, nil)
	requireNoRefusal(t, got)

	// A network without a status, as an earlier Virga recorded it, counts as Created.
	want := []cluster.NetworkSettings{{Name: "dmz", Parent: "vlan5"}, {Name: "uplink", Parent: "br0"}}
	if !reflect.DeepEqual(got.Networks, want) || len(got.LeftOutNetworks) != 0 {
		t.Fatalf("the networks are %+v and those left out %+v, want %+v", got.Networks, got.LeftOutNetworks, want)
	}
}

func TestImportLeavesOutANetworkWhoseParentsDiffer(t *testing.T) {
	requireLeftOutNetwork(t, cluster.Import(withNetwork(t, "br0", "br0", "bond0"), nil), cluster.LeftOutNetwork{
		Name:    "uplink",
		Status:  "Created",
		Parents: map[string]string{"node-1": "br0", "node-2": "br0", "node-3": "bond0"},
	})
}

func TestImportLeavesOutANetworkWithAnUnreadParent(t *testing.T) {
	want := cluster.LeftOutNetwork{
		Name:    "uplink",
		Status:  "Created",
		Parents: map[string]string{"node-1": "br0", "node-2": "br0"},
		Unread:  map[string]string{"node-3": "timed out"},
	}

	c := withNetwork(t, "br0", "br0")
	cluster.From(c).ParentsUnread = map[string]map[string]string{"uplink": {"node-3": "timed out"}}
	requireLeftOutNetwork(t, cluster.Import(c, nil), want)

	// A member without a parent and without a reason counts as unread.
	want.Unread["node-3"] = ""
	requireLeftOutNetwork(t, cluster.Import(withNetwork(t, "br0", "br0"), nil), want)
}

func TestImportLeavesOutANetworkThatIsNotCreated(t *testing.T) {
	c := withNetwork(t, "br0", "br0", "br0")
	cluster.From(c).NetworkStatuses["uplink"] = "Errored"
	requireLeftOutNetwork(t, cluster.Import(c, nil), cluster.LeftOutNetwork{
		Name:    "uplink",
		Status:  "Errored",
		Parents: map[string]string{"node-1": "br0", "node-2": "br0", "node-3": "br0"},
	})
}

func TestImportLeavesOutANetworkWithoutAParent(t *testing.T) {
	requireLeftOutNetwork(t, cluster.Import(withNetwork(t, "", "", ""), nil), cluster.LeftOutNetwork{
		Name:    "uplink",
		Status:  "Created",
		Parents: map[string]string{"node-1": "", "node-2": "", "node-3": ""},
	})
}

func TestImportLeavesPoolsOut(t *testing.T) {
	got := cluster.Import(withPoolsToLeaveOut(t), []string{"owned"})
	requireNoRefusal(t, got)
	requirePools(t, got.Pools, cluster.PoolSettings{Name: "data", Driver: "zfs", Drives: []string{"data"}})

	want := []cluster.LeftOutPool{
		{Name: "linstor", Driver: "linstor"},
		{Name: "local", Driver: "zfs"},
		{Name: "owned", Driver: "zfs"},
		{Name: "scratch", Driver: "dir", Sources: map[string]string{"node-1": "/srv/a", "node-2": "/srv/b", "node-3": "/srv/a"}},
	}

	if !reflect.DeepEqual(got.LeftOut, want) {
		t.Fatalf("the pools left out are %+v, want %+v", got.LeftOut, want)
	}
}

func TestImportRefusesAnotherSource(t *testing.T) {
	const forms = ". Virga expects data/incus there, for a pool on the node's drives, or local/data, for a volume in the pool local of IncusOS"

	for source, has := range map[string]string{"tank/incus": "the source tank/incus", "": "no source"} {
		c := recorded(t, "clustered.json")
		incusPool(c, "data", "zfs", "data/incus", source, "data/incus")
		requireRefusal(t, cluster.Import(c, nil), "pool data has "+has+" on node-2"+forms)
	}
}

func TestImportRefusesAModelItCannotRead(t *testing.T) {
	for want, change := range map[string]func(*model.Cluster){
		"the storage pools of the cluster couldn't be read: no answer": func(c *model.Cluster) {
			s := cluster.From(c)
			s.PoolsUnread, s.Pools, s.Drivers = "no answer", nil, nil
		},
		"pool data couldn't be read on node-2: no answer": func(c *model.Cluster) {
			cluster.From(c).Pools["data"]["node-2"] = cluster.Pool{Unread: "no answer"}
		},
		"the model has nothing on pool data for node-2": func(c *model.Cluster) {
			delete(cluster.From(c).Pools["data"], "node-2")
		},
		"IncusOS on node-2 couldn't be read for pool data: no answer": func(c *model.Cluster) {
			incusos.From(c).Nodes["node-2"] = incusos.Node{Unread: "no answer"}
		},
		"IncusOS on node-2 has no pool data, and the Incus pool data has the source data/incus there": func(c *model.Cluster) {
			n := incusos.From(c).Nodes["node-2"]
			n.Pools = nil
			incusos.From(c).Nodes["node-2"] = n
		},
	} {
		c := recorded(t, "clustered.json")
		change(c)
		requireRefusal(t, cluster.Import(c, nil), want)
	}

	c := withLocalVolumes(t, gib, gib)
	n := incusos.From(c).Nodes["node-3"]
	n.Pools = nil
	incusos.From(c).Nodes["node-3"] = n
	requireRefusal(t, cluster.Import(c, nil), "IncusOS on node-3 has no pool local, and the Incus pool data has the source local/data there")
}

func TestImportRefusesUnevenDrives(t *testing.T) {
	c := recorded(t, "clustered.json")
	onDrives(c, "node-1", "data", "zfs-raid0", "a", "b")
	requireRefusal(t, cluster.Import(c, nil),
		"pool data has another number of drives from node to node: 2 on node-1, 1 on node-2, 1 on node-3. A topology names the same drives for a pool on every node")

	c = recorded(t, "clustered.json")
	onDrives(c, "node-2", "data", "zfs-raid1", "a")
	requireRefusal(t, cluster.Import(c, nil),
		"pool data has another type from node to node: zfs-raid0 on node-1, zfs-raid1 on node-2, zfs-raid0 on node-3. A topology gives a pool one layout")
}

func TestDriveNames(t *testing.T) {
	for _, test := range []struct {
		pool  string
		count int
		want  []string
	}{
		{"data", 1, []string{"data"}},
		{"my-data", 2, []string{"mydata1", "mydata2"}},
		{"seed", 1, []string{"seed1"}},
		{"in_stall", 1, []string{"install1"}},
		{"_", 1, []string{"drive"}},
	} {
		got := cluster.DriveNames(test.pool, test.count)
		if !slices.Equal(got, test.want) {
			t.Fatalf("DriveNames(%q, %d) = %q, want %q", test.pool, test.count, got, test.want)
		}
	}

	long := strings.Repeat("a", 40)

	got := cluster.DriveNames(long, 12)
	if len(slices.Compact(slices.Sorted(slices.Values(got)))) != 12 || slices.ContainsFunc(got, func(n string) bool { return len(n) > 30 }) {
		t.Fatalf("DriveNames of 12 drives of a long name = %q, want 12 names of 30 characters at most", got)
	}

	one := cluster.DriveNames(long, 1)
	if !slices.Equal(one, []string{long[:30]}) {
		t.Fatalf("DriveNames of one drive of a long name = %q", one)
	}
}

// withNamesThatMeet is clustered.json with a second pool whose drive would get the name data too.
func withNamesThatMeet(t *testing.T) *model.Cluster {
	t.Helper()

	c := recorded(t, "clustered.json")
	incusPool(c, "da-ta", "zfs", "da-ta/incus", "da-ta/incus", "da-ta/incus")

	for _, node := range []string{"node-1", "node-2", "node-3"} {
		onDrives(c, node, "da-ta", "zfs-raid0", "nvme-"+node)
	}

	return c
}

func TestDriveNamesStayApart(t *testing.T) {
	got := cluster.Import(withNamesThatMeet(t), nil)
	requireNoRefusal(t, got)
	requirePools(t, got.Pools,
		cluster.PoolSettings{Name: "da-ta", Driver: "zfs", Drives: []string{"data"}},
		cluster.PoolSettings{Name: "data", Driver: "zfs", Drives: []string{"data1"}})

	want := []topology.Drive{{Name: "data", ID: "nvme-node-1"}, {Name: "data1", ID: "scsi-0QEMU_QEMU_HARDDISK_incus_data"}}
	if !reflect.DeepEqual(got.Drives["node-1"], want) {
		t.Fatalf("the drives of node-1 are %+v, want %+v", got.Drives["node-1"], want)
	}
}

func TestImportPassesItsOwnGate(t *testing.T) {
	for name, c := range map[string]*model.Cluster{
		"a pool on a drive":     recorded(t, "clustered.json"),
		"two drives":            withTwoDrives(t),
		"volumes in local":      withLocalVolumes(t, 20*gib, 20*gib),
		"other quotas":          withLocalVolumes(t, 20*gib, 0),
		"pools left out":        withPoolsToLeaveOut(t),
		"names that would meet": withNamesThatMeet(t),
	} {
		got := cluster.Import(c, []string{"owned"})
		requireNoRefusal(t, got)

		top := &topology.Topology{Name: "imported", Modules: map[string]any{"cluster": cluster.Settings{Pools: got.Pools}}}
		for _, node := range []string{"node-1", "node-2", "node-3"} {
			top.Nodes = append(top.Nodes, topology.Node{Name: node, Drives: got.Drives[node]})
		}

		data, err := yaml.Marshal(top)
		if err != nil {
			t.Fatal(err)
		}

		parsed, err := topology.Parse(data)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}

		_, err = cluster.SettingsOf(parsed)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func TestImportRefusesAnUnreadPoolThatItWouldLeaveOut(t *testing.T) {
	c := withPoolsToLeaveOut(t)
	for _, pool := range []string{"local", "owned", "scratch"} {
		cluster.From(c).Pools[pool]["node-2"] = cluster.Pool{Unread: "no answer"}
	}

	got := cluster.Import(c, []string{"owned"})

	var refusals []string
	for _, err := range got.Refusals {
		refusals = append(refusals, err.Error())
	}

	want := []string{
		"pool local couldn't be read on node-2: no answer",
		"pool owned couldn't be read on node-2: no answer",
		"pool scratch couldn't be read on node-2: no answer",
	}

	if !slices.Equal(refusals, want) {
		t.Fatalf("the refusals are %q, want %q", refusals, want)
	}

	if !reflect.DeepEqual(got.LeftOut, []cluster.LeftOutPool{{Name: "linstor", Driver: "linstor"}}) {
		t.Fatalf("the pools left out are %+v, want linstor alone", got.LeftOut)
	}
}

func TestCheckSameDrives(t *testing.T) {
	one := incusos.Pool{Type: "zfs-raid0", Drives: []string{byID + "a"}}
	two := incusos.Pool{Type: "zfs-raid1", Drives: []string{byID + "a", byID + "b"}}

	got := cluster.CheckSameDrives("data", map[string]incusos.Pool{"node-2": one, "node-1": one})
	if got != nil {
		t.Fatalf("CheckSameDrives of equal pools = %q, want nil", got)
	}

	got = cluster.CheckSameDrives("data", map[string]incusos.Pool{"node-2": one, "node-1": two})
	if len(got) != 2 {
		t.Fatalf("CheckSameDrives = %q, want a refusal for the number and one for the type", got)
	}

	requireFails(t, got[0], "number of drives from node to node: 2 on node-1, 1 on node-2")
	requireFails(t, got[1], "type from node to node: zfs-raid1 on node-1, zfs-raid0 on node-2")
}

func TestTopologyDrives(t *testing.T) {
	in := func(pool string, ids ...string) []incusos.Drive {
		var drives []incusos.Drive
		for _, id := range ids {
			drives = append(drives, incusos.Drive{ID: byID + id, MemberPool: pool})
		}

		return drives
	}

	for name, tc := range map[string]struct {
		paths  []string // of the pool's drives, as the pool names them
		drives []incusos.Drive
		want   []string // the ids, in the order of the names
	}{
		"by their ids":                         {[]string{"b", "a"}, in("data", "a", "b"), []string{"a", "b"}},
		"by other links":                       {[]string{"wwn-1", "wwn-2"}, in("data", "b", "a"), []string{"a", "b"}},
		"one by another link":                  {[]string{"wwn-1", "b"}, in("data", "a", "b"), []string{"a", "b"}},
		"beside the drives of another pool":    {[]string{"wwn-1"}, append(in("bulk", "b"), in("data", "a")...), []string{"a"}},
		"beside a cache drive":                 {[]string{"a"}, in("data", "a", "cache"), []string{"a"}},
		"a drive that the node doesn't list":   {[]string{"b", "a"}, in("data", "a"), []string{"a", "b"}},
		"a link that can be one of two drives": {[]string{"wwn-1"}, in("data", "a", "cache"), []string{"wwn-1"}},
	} {
		t.Run(name, func(t *testing.T) {
			pool := incusos.Pool{Name: "data"}
			for _, path := range tc.paths {
				pool.Drives = append(pool.Drives, byID+path)
			}

			before := slices.Clone(pool.Drives)
			got := cluster.TopologyDrives(pool, tc.drives, []string{"data1", "data2"})

			var want []topology.Drive
			for i, id := range tc.want {
				want = append(want, topology.Drive{Name: fmt.Sprintf("data%d", i+1), ID: id})
			}

			if !slices.Equal(got, want) {
				t.Fatalf("TopologyDrives = %+v, want %+v", got, want)
			}

			if !slices.Equal(pool.Drives, before) {
				t.Fatalf("TopologyDrives changed the drives of the pool to %q", pool.Drives)
			}
		})
	}
}
