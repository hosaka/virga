package linstor_test

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/topology"
)

// withSection is a topology of three nodes, of which node-3 has no drive spare, with the cluster module's pool local on drive data and section, YAML, as its linstor section, "" for none.
func withSection(t *testing.T, local, section string) *topology.Topology {
	t.Helper()

	text := `
name: test
nodes:
  - name: node-1
    drives: [{name: data}, {name: linstor}, {name: spare}]
  - name: node-2
    drives: [{name: data}, {name: linstor}, {name: spare}]
  - name: node-3
    drives: [{name: data}, {name: linstor}]
modules:
  cluster: {pools: [{name: ` + local + `, driver: zfs, drives: [data]}]}
`
	if section != "" {
		text += "  linstor: " + section + "\n"
	}

	top, err := topology.Parse([]byte(text))
	if err != nil {
		t.Fatalf("the topology with the section %q: %v", section, err)
	}

	return top
}

func TestSettingsOf(t *testing.T) {
	s, err := linstor.SettingsOf(withSection(t, "data", "{pool: remote, drives: [linstor]}"))

	want := &linstor.Settings{Pool: "remote", Drives: []string{"linstor"}, PlaceCount: 2, OSPool: "linstor", StoragePool: "linstor"}
	if err != nil || !reflect.DeepEqual(s, want) {
		t.Fatalf("SettingsOf() = %+v, %v, want %+v", s, err, want)
	}

	s, err = linstor.SettingsOf(withSection(t, "data", ""))
	if err != nil || s != nil {
		t.Fatalf("SettingsOf() of a topology without the section = %+v, %v, want nil", s, err)
	}

	for _, tc := range []struct {
		local   string // the cluster module's pool
		section string
		want    []string // what the error contains, nil for none
	}{
		{"data", "{drives: [linstor]}", []string{"module linstor", "no name"}},
		{"data", "{pool: remote, drives: [linstor], place_count: -1}", []string{"place_count", "-1"}},
		{"data", "{pool: data, drives: [linstor]}", []string{"pool data", "cluster"}},
		{"data", "{pool: remote, diskless: [node-1, node-3]}", []string{"no drives", "node-2"}},
		{"data", "{pool: remote, diskless: [node-1, node-2, node-3]}", []string{"place_count is 2, and 0 nodes have LINSTOR storage"}},
		{"data", "{pool: remote, drives: [linstor], place_count: 4}", []string{"place_count is 4, and 3 nodes have LINSTOR storage"}},
		{"data", "{pool: remote, drives: [linstor], place_count: 3}", nil},
		{"data", "{pool: remote, drives: [linstor], diskless: [node-2, node-3]}", []string{"place_count is 2, and 1 node has LINSTOR storage. Set place_count: 1 for volumes without a second replica"}},
		{"data", "{pool: remote, drives: [linstor], diskless: [node-2, node-3], place_count: 1}", nil},
		{"data", "{pool: remote, drives: [spare]}", []string{"drive spare", "node-3"}},
		{"data", "{pool: remote, drives: [spare], diskless: [node-3]}", nil},
		{"data", "{pool: remote, drives: [data]}", []string{"drive data", "pool data"}},
		{"data", "{pool: remote, drives: [linstor, spare], diskless: [node-3]}", []string{"layout"}},
		{"data", "{pool: remote, drives: [linstor, spare], diskless: [node-3], layout: zfs-raid1}", nil},
		{"data", "{pool: remote, drives: [linstor, spare], diskless: [node-3], layout: mirror}", []string{"mirror", "zfs-raid1"}},
		{"data", "{pool: remote, drives: [linstor], diskless: [node-4]}", []string{"diskless", "node-4"}},
		{"linstor", "{pool: remote, drives: [linstor]}", []string{"IncusOS pool linstor"}},
	} {
		_, err := linstor.SettingsOf(withSection(t, tc.local, tc.section))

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

func TestSeeds(t *testing.T) {
	for section, want := range map[string][]string{"{pool: remote, drives: [linstor], diskless: [node-3]}": {"incus-linstor"}, "": nil} {
		top := withSection(t, "data", section)

		for _, n := range top.Nodes {
			got := linstor.Module{}.Seeds(top, n.Name).Applications
			if !slices.Equal(got, want) {
				t.Errorf("Seeds(%s) with the section %q = %q, want %q", n.Name, section, got, want)
			}
		}
	}
}

func TestCreatedByInTheSection(t *testing.T) {
	s, err := linstor.SettingsOf(withSection(t, "data", "{pool: remote, drives: [linstor], created_by: code}"))
	if err != nil || s.CreatedBy != linstor.CreatedByCode {
		t.Fatalf("SettingsOf() with created_by: code = %+v, %v, want it read", s, err)
	}

	const want = `the section of module linstor: the linstor section has created_by "tofu", and the only value is code`

	_, err = linstor.SettingsOf(withSection(t, "data", "{pool: remote, drives: [linstor], created_by: tofu}"))
	if err == nil || !strings.HasSuffix(err.Error(), want) {
		t.Errorf("SettingsOf() with created_by: tofu = %v, want it to end with %q", err, want)
	}

	// Another JSON would give the section's layers another key.
	data, err := json.Marshal(linstor.Settings{Pool: "remote", Drives: []string{"linstor"}})
	if err != nil || strings.Contains(string(data), "created_by") {
		t.Errorf("the JSON of a section without created_by is %s, %v, want no created_by", data, err)
	}
}

func TestSettingsNameThePools(t *testing.T) {
	for section, want := range map[string][2]string{
		"{pool: remote, drives: [linstor]}":                                          {"linstor", "linstor"},
		"{pool: remote, drives: [linstor], os_pool: data, storage_pool: fast}":       {"data", "fast"},
		"{pool: remote, drives: [linstor], os_pool: a.b_c-d:e, storage_pool: a_b-c}": {"a.b_c-d:e", "a_b-c"},
	} {
		s, err := linstor.SettingsOf(withSection(t, "bulk", section))
		if err != nil || s.OSPool != want[0] || s.StoragePool != want[1] {
			t.Errorf("SettingsOf() of %s = %+v, %v, want os_pool %s and storage_pool %s", section, s, err, want[0], want[1])
		}
	}

	_, err := linstor.SettingsOf(withSection(t, "data", "{pool: remote, drives: [linstor], os_pool: data}"))
	requireContains(t, err, "pool data of module cluster and LINSTOR's storage would both be the IncusOS pool data on a member")

	_, err = linstor.SettingsOf(withSection(t, "linstor", "{pool: remote, drives: [linstor], os_pool: data}"))
	requireNoError(t, "with a pool linstor of module cluster beside LINSTOR's pool data", err)
}

func TestSettingsRefuseAPoolName(t *testing.T) {
	const (
		characters  = ", and a ZFS pool's name begins with a letter and has only letters, digits, spaces and _ - . :"
		reserved    = ", and ZFS reserves log and the names that begin with mirror, raidz, draid or spare"
		linstorsAre = ", and LINSTOR takes a storage pool's name of 3 to 48 characters, the first a letter or _, the rest letters, digits, _ or -, and at least one a letter"
		boot        = "os_pool is local, the pool IncusOS keeps on a node's boot drive. Name another pool for the section's drives, it needn't be the one the other members use, since a LINSTOR storage pool has a dataset of its own on each node"
		diskless    = ", which LINSTOR has on every node for replicas without a disk"
	)

	longest := "a" + strings.Repeat("1", 47)

	for names, want := range map[string]string{
		`os_pool: 1data`:                      `os_pool is "1data"` + characters,
		`os_pool: a/b`:                        `os_pool is "a/b"` + characters,
		`os_pool: log`:                        `os_pool is "log"` + reserved,
		`os_pool: mirrored`:                   `os_pool is "mirrored"` + reserved,
		`os_pool: raidz2`:                     `os_pool is "raidz2"` + reserved,
		`os_pool: draid`:                      `os_pool is "draid"` + reserved,
		`os_pool: spare-1`:                    `os_pool is "spare-1"` + reserved,
		`os_pool: local`:                      boot,
		`storage_pool: DfltDisklessStorPool`:  "storage_pool is DfltDisklessStorPool" + diskless,
		`storage_pool: dfltdisklessstorpool`:  "storage_pool is dfltdisklessstorpool" + diskless,
		`storage_pool: ab`:                    `storage_pool is "ab"` + linstorsAre,
		`storage_pool: abc`:                   "",
		`storage_pool: ` + longest:            "",
		`storage_pool: ` + longest + `a`:      `storage_pool is "` + longest + `a"` + linstorsAre,
		`storage_pool: 1tank`:                 `storage_pool is "1tank"` + linstorsAre,
		`storage_pool: tank.1`:                `storage_pool is "tank.1"` + linstorsAre,
		`storage_pool: "fast pool"`:           `storage_pool is "fast pool"` + linstorsAre,
		`storage_pool: ___`:                   `storage_pool is "___"` + linstorsAre,
		`storage_pool: _a-1`:                  "",
		`os_pool: logs, storage_pool: mirror`: "",
	} {
		_, err := linstor.SettingsOf(withSection(t, "bulk", "{pool: remote, drives: [linstor], "+names+"}"))
		if want == "" {
			requireNoError(t, "with "+names, err)

			continue
		}

		if err == nil || !strings.HasSuffix(err.Error(), "the section of module linstor: "+want) {
			t.Errorf("SettingsOf() with %s = %v, want it to end with %q", names, err, want)
		}
	}
}

func TestASectionWithoutTheNamesKeepsItsKey(t *testing.T) {
	top := withSection(t, "data", "{pool: remote, drives: [linstor]}")

	_, err := linstor.SettingsOf(top)
	requireNoError(t, "of the section", err)

	for what, v := range map[string]any{
		"the topology": top,
		"the settings": linstor.Settings{Pool: "remote", Drives: []string{"linstor"}},
	} {
		data, err := json.Marshal(v)
		if err != nil || strings.Contains(string(data), "os_pool") || strings.Contains(string(data), "storage_pool") {
			t.Errorf("the JSON of %s is %s, %v, want neither os_pool nor storage_pool", what, data, err)
		}
	}
}
