package cluster_test

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/topology"
)

// withSection is the reference topology with a second drive fast on every node and section, YAML, as its cluster section.
func withSection(t *testing.T, section string) *topology.Topology {
	t.Helper()

	ref := topology.Reference()
	for i := range ref.Nodes {
		ref.Nodes[i].Drives = append(ref.Nodes[i].Drives, topology.Drive{Name: "fast"})
	}

	var s any

	err := yaml.Unmarshal([]byte(section), &s)
	if err != nil {
		t.Fatalf("the section %q: %v", section, err)
	}

	ref.Modules["cluster"] = s

	return ref
}

func TestSettingsOf(t *testing.T) {
	s, err := cluster.SettingsOf(topology.Reference())

	want := cluster.Settings{Pools: []cluster.PoolSettings{{Name: "data", Driver: "zfs", Drives: []string{"data"}}}, Networks: []cluster.NetworkSettings{{Name: "uplink", Parent: "uplink"}}}
	if err != nil || !reflect.DeepEqual(s, want) {
		t.Fatalf("SettingsOf(Reference()) = %+v, %v, want %+v", s, err, want)
	}

	bare := topology.Reference()
	delete(bare.Modules, "cluster")

	s, err = cluster.SettingsOf(bare)
	if err != nil || len(s.Pools) != 0 {
		t.Fatalf("SettingsOf() of a topology without the section = %+v, %v, want no pools", s, err)
	}

	for _, tc := range []struct {
		section string
		want    []string // what the error contains, nil for none
	}{
		{"pools: [{name: data, driver: btrfs, drives: [data]}]", []string{"data", "btrfs"}},
		{"pools: [{name: data, driver: zfs, drives: [data, nope]}]", []string{"nope"}},
		{"pools: [{name: data, driver: zfs, drives: [data, fast]}]", []string{"layout"}},
		{"pools: [{name: data, driver: zfs, drives: [data, fast], layout: zfs-raid1}]", nil},
		{"pools: [{name: data, driver: zfs, drives: [data, fast], layout: mirror}]", []string{"mirror"}},
		{"pools: [{name: data, driver: zfs, drives: [data]}, {name: data, driver: zfs, drives: [fast]}]", []string{"data"}},
		{"pools: [{name: data, driver: zfs, drives: [data, fast], layout: zfs-raid1}, {name: quick, driver: zfs, drives: [fast]}]", []string{"drive fast", "data", "quick"}},
		{"pools: [{name: data, driver: zfs, drives: [data], size: 4GiB}]", []string{"cluster", "size"}},
		{`pools: [{name: "a_b.c:d-e", driver: zfs, drives: [data], in_local: [node-2]}]`, nil},
		{"pools: [{name: 1data, driver: zfs, drives: [data], in_local: [node-2]}]", []string{`pool 1data has in_local, and its name must then be a letter, then letters, digits, "_", ".", ":" or "-"`}},
		{"pools:\n  -\n", []string{"a pool has no name"}},
		{"pools:\n  - {name: data, driver: zfs, drives: [data]}\n  -\n", []string{"a pool has no name"}},
	} {
		_, err := cluster.SettingsOf(withSection(t, tc.section))

		if tc.want == nil {
			if err != nil {
				t.Fatalf("SettingsOf() of %s = %v, want no error", tc.section, err)
			}

			continue
		}

		for _, part := range tc.want {
			if err == nil || !strings.Contains(err.Error(), part) {
				t.Fatalf("SettingsOf() of %s = %v, want an error containing %q", tc.section, err, part)
			}
		}
	}
}

func TestSettingsOfAPoolInLocal(t *testing.T) {
	const emptyQuota = "pool data has an empty local_quota, and a quota is a size such as 20GiB"

	s, err := cluster.SettingsOf(withSection(t, "pools: [{name: data, driver: zfs, drives: [data], in_local: [node-2, node-3], local_quota: 20GiB, created_by: code}]"))

	want := cluster.Settings{Pools: []cluster.PoolSettings{{Name: "data", Driver: "zfs", Drives: []string{"data"}, InLocal: []string{"node-2", "node-3"}, LocalQuota: "20GiB", CreatedBy: cluster.CreatedByCode}}}
	if err != nil || !reflect.DeepEqual(s, want) {
		t.Fatalf("SettingsOf() of a pool with all keys = %+v, %v, want %+v", s, err, want)
	}

	for _, tc := range []struct {
		section string
		lacking string // the node that lacks the drive data, "" for none
		want    string // the error after its prefix, "" for none
	}{
		{section: "pools: [{name: local, driver: zfs, drives: [data]}]", want: "pool local has the name of IncusOS's own pool"},
		{section: "pools: [{name: data, driver: zfs, drives: [data], in_local: [node-9]}]", want: "pool data has node-9 in in_local, which isn't a node of the topology"},
		{section: "pools: [{name: data, driver: zfs, drives: [data], in_local: [node-2, node-2]}]", want: "pool data has node-2 in in_local twice"},
		{section: "pools: [{name: data, driver: zfs, drives: [data], local_quota: 20GiB}]", want: "pool data has local_quota and no node in in_local"},
		{section: "pools: [{name: data, driver: zfs, drives: [data], in_local: [node-2], local_quota: big}]", want: `pool data has local_quota "big", which isn't a size such as 20GiB`},
		{section: `pools: [{name: data, driver: zfs, drives: [data], in_local: [node-2], local_quota: "0"}]`, want: `pool data has local_quota "0", and a quota is above zero`},
		{section: "pools: [{name: data, driver: zfs, drives: [data], in_local: [node-2], local_quota: -1GiB}]", want: `pool data has local_quota "-1GiB", and a quota is above zero`},
		{section: "pools: [{name: data, driver: zfs, drives: [data], in_local: [node-2], local_quota: 20}]", want: `pool data has local_quota "20", and a quota needs a unit, as in 20GiB`},
		{section: "pools: [{name: data, driver: zfs, drives: [data], in_local: [node-2], local_quota: 20B}]"},
		{section: `pools: [{name: data, driver: zfs, drives: [data], in_local: [node-2], local_quota: ""}]`, want: emptyQuota},
		{section: "pools: [{name: data, driver: zfs, drives: [data], in_local: [node-2], local_quota: }]", want: emptyQuota},
		{section: `pools: [{name: data, driver: zfs, drives: [data], local_quota: ""}]`, want: emptyQuota},
		{section: "pools: [{name: data, driver: zfs, drives: [data], local_quota: }]", want: emptyQuota},
		{section: "pools:\n  -\n  - {name: data, driver: zfs, drives: [data], in_local: [node-1], local_quota: }\n  - {name: two, driver: zfs, drives: [fast]}", want: "a pool has no name"},
		{section: "pools:\n  -\n  - {name: data, driver: zfs, drives: [data], in_local: [node-1], local_quota: }", want: "a pool has no name"},
		{section: "pools: [{name: data, driver: zfs, drives: [data], created_by: virga}]", want: `pool data has created_by "virga", and the only value is code`},
		{section: `pools: [{name: "my_pool!", driver: zfs, drives: [data], in_local: [node-2]}]`, want: `pool my_pool! has in_local, and its name must then be a letter, then letters, digits, "_", ".", ":" or "-"`},
		{section: `pools: [{name: "my_pool!", driver: zfs, drives: [data]}]`},
		{section: "pools: [{name: data, driver: zfs, drives: [data], in_local: [node-2]}]", lacking: "node-3", want: "pool data is on drive data, which node node-3 lacks"},
		{section: "pools: [{name: data, driver: zfs, drives: [data], in_local: [node-3]}]", lacking: "node-3"},
		{section: "pools: [{name: data, driver: zfs, in_local: [node-1, node-2]}]", want: "pool data has no drives, and node-3 isn't in in_local"},
		{section: "pools: [{name: data, driver: zfs}]", want: "pool data has no drives"},
		{section: "pools: [{name: data, driver: zfs, in_local: [node-1, node-2, node-3]}]"},
	} {
		topo := withSection(t, tc.section)

		for i, n := range topo.Nodes {
			if n.Name == tc.lacking {
				topo.Nodes[i].Drives = slices.DeleteFunc(n.Drives, func(d topology.Drive) bool { return d.Name == "data" })
			}
		}

		_, err := cluster.SettingsOf(topo)

		got := ""
		if err != nil {
			got = err.Error()
		}

		want := tc.want
		if want != "" {
			want = "topology " + topo.Name + ": the section of module cluster: " + want
		}

		if got != want {
			t.Fatalf("SettingsOf() of %s = %q, want %q", tc.section, got, want)
		}
	}
}

func TestSource(t *testing.T) {
	s, err := cluster.SettingsOf(withSection(t, "pools: [{name: data, driver: zfs, drives: [data], in_local: [node-2, node-3]}]"))
	if err != nil {
		t.Fatalf("SettingsOf: %v", err)
	}

	for _, tc := range []struct {
		pool, node, want string
		ok               bool
	}{
		{"data", "node-1", "data/incus", true},
		{"data", "node-2", "local/data", true},
		{"bulk", "node-1", "", false},
	} {
		got, ok := s.Source(tc.pool, tc.node)
		if got != tc.want || ok != tc.ok {
			t.Fatalf("Source(%s, %s) = %q, %t, want %q, %t", tc.pool, tc.node, got, ok, tc.want, tc.ok)
		}
	}
}

func TestPoolSpecs(t *testing.T) {
	ref := topology.Reference()

	s, err := cluster.SettingsOf(ref)
	if err != nil {
		t.Fatalf("SettingsOf: %v", err)
	}

	got := s.PoolSpecs(ref, true, "node-2")
	want := []incusos.PoolSpec{{Name: "data", Type: "zfs-raid0", Drives: []incusos.DriveSpec{{Name: "data", ID: "/dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_incus_data"}}}}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("PoolSpecs(node-2) of the reference topology = %+v, want %+v", got, want)
	}

	mirrored := withSection(t, "pools: [{name: data, driver: zfs, drives: [data, fast], layout: zfs-raid1}]")

	s, err = cluster.SettingsOf(mirrored)
	if err != nil {
		t.Fatalf("SettingsOf: %v", err)
	}

	got = s.PoolSpecs(mirrored, true, "node-2")
	if len(got) != 1 || got[0].Type != "zfs-raid1" || len(got[0].Drives) != 2 {
		t.Fatalf("PoolSpecs(node-2) of a mirrored pool = %+v, want one zfs-raid1 pool on two drives", got)
	}

	local := withSection(t, "pools: [{name: data, driver: zfs, drives: [data], in_local: [node-2], local_quota: 2GiB}]")

	s, err = cluster.SettingsOf(local)
	if err != nil {
		t.Fatalf("SettingsOf: %v", err)
	}

	got = s.PoolSpecs(local, true, "node-2")

	inLocal := []incusos.PoolSpec{{Name: "local", Volume: "data", Quota: 2147483648}}
	if !reflect.DeepEqual(got, inLocal) {
		t.Fatalf("PoolSpecs(node-2) of a pool in local = %+v, want %+v", got, inLocal)
	}

	got = s.PoolSpecs(local, true, "node-1")

	onDrives := []incusos.PoolSpec{{Name: "data", Type: "zfs-raid0", Drives: []incusos.DriveSpec{{Name: "data", ID: "/dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_incus_data"}}}}
	if !reflect.DeepEqual(got, onDrives) {
		t.Fatalf("PoolSpecs(node-1) of a pool that is in local on node-2 = %+v, want %+v", got, onDrives)
	}

	unlimited := withSection(t, "pools: [{name: data, driver: zfs, drives: [data], in_local: [node-2]}]")

	s, err = cluster.SettingsOf(unlimited)
	if err != nil {
		t.Fatalf("SettingsOf: %v", err)
	}

	got = s.PoolSpecs(unlimited, true, "node-2")

	withoutQuota := []incusos.PoolSpec{{Name: "local", Volume: "data", Quota: 0}}
	if !reflect.DeepEqual(got, withoutQuota) {
		t.Fatalf("PoolSpecs(node-2) of a pool in local without a quota = %+v, want %+v", got, withoutQuota)
	}
}

func TestSettingsReadTheNetworks(t *testing.T) {
	s, err := cluster.SettingsOf(withSection(t, "networks: [{name: uplink, parent: br0}, {name: dmz, parent: br0}]"))

	want := []cluster.NetworkSettings{{Name: "uplink", Parent: "br0"}, {Name: "dmz", Parent: "br0"}}
	if err != nil || !reflect.DeepEqual(s.Networks, want) {
		t.Fatalf("SettingsOf() = %+v, %v, want the networks %+v", s, err, want)
	}

	got := s.Parents()
	if !reflect.DeepEqual(got, []string{"br0"}) {
		t.Fatalf("Parents() = %q, want br0 once", got)
	}

	s, err = cluster.SettingsOf(withSection(t, "pools: []"))
	if err != nil || len(s.Networks) != 0 || len(s.Parents()) != 0 {
		t.Fatalf("SettingsOf() of a section without networks = %+v, %v, want no networks and no parents", s, err)
	}

	s = cluster.Settings{Networks: []cluster.NetworkSettings{{Name: "a", Parent: "br1"}, {Name: "b", Parent: "br0"}, {Name: "c", Parent: "br1"}}}
	got = s.Parents()
	if !reflect.DeepEqual(got, []string{"br1", "br0"}) {
		t.Fatalf("Parents() = %q, want br1 and br0 in the order of the list", got)
	}
}

func TestSettingsRefuseANetwork(t *testing.T) {
	const noName = "a network of the cluster section has no name"

	for _, tc := range []struct {
		section string
		want    string // the error after its prefix
	}{
		{"networks: [{parent: br0}]", noName},
		{"networks:\n  -\n", noName},
		{"networks: [{name: uplink}]", "network uplink has no parent"},
		{"networks: [{name: uplink, parent: br0}, {name: uplink, parent: br1}]", "network uplink is in the cluster section twice"},
	} {
		topo := withSection(t, tc.section)

		_, err := cluster.SettingsOf(topo)

		want := "topology " + topo.Name + ": the section of module cluster: " + tc.want
		if err == nil || err.Error() != want {
			t.Fatalf("SettingsOf() of %s = %v, want %q", tc.section, err, want)
		}
	}
}
