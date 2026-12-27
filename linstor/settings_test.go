package linstor_test

import (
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

	want := &linstor.Settings{Pool: "remote", Drives: []string{"linstor"}, PlaceCount: 2}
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
