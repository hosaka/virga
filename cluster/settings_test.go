package cluster_test

import (
	"reflect"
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

	want := cluster.Settings{Pools: []cluster.PoolSettings{{Name: "data", Driver: "zfs", Drives: []string{"data"}}}}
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
}
