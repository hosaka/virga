package topology_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"hosaka.cc/virga/topology"
)

func require(t *testing.T, ok bool) {
	t.Helper()

	if !ok {
		t.Fatalf("requirement failed")
	}
}

func TestReferenceTopology(t *testing.T) {
	r := topology.Reference()
	require(t, r.Name == "reference" && r.Domain == "virga.test" && r.Timezone == "UTC")
	require(t, len(r.Nodes) == 3 && r.Nodes[0].Name == "node-1")
	require(t, r.Nodes[2].Drives[0].Name == "data")
	require(t, r.Virtual.CPU == 2 && r.Virtual.Memory == "4GiB" && r.Virtual.Root == "50GiB")
	require(t, r.DriveSize("data") == "4GiB")
}

func TestReferenceIsAFreshCopy(t *testing.T) {
	r := topology.Reference()
	r.Nodes[0].Name = "changed"
	require(t, topology.Reference().Nodes[0].Name == "node-1")
}

func TestParseAppliesDefaults(t *testing.T) {
	got, err := topology.Parse([]byte("name: one\nnodes: [{name: a, drives: [{name: d1}]}]\n"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	require(t, got.Virtual.CPU == 2 && got.Virtual.Memory == "4GiB" && got.Virtual.Root == "50GiB")
	require(t, got.DriveSize("d1") == "4GiB")
	require(t, got.Timezone == "UTC")
}

func TestRoundTrip(t *testing.T) {
	data, err := topology.Reference().YAML()
	if err != nil {
		t.Fatalf("YAML: %v", err)
	}

	got, err := topology.Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v\n%s", err, data)
	}

	if !reflect.DeepEqual(got, topology.Reference()) {
		t.Fatalf("round trip differs:\n%s", data)
	}
}

func TestValidateRefuses(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*topology.Topology)
		want   string
	}{
		{"empty name", func(r *topology.Topology) { r.Name = "" }, "name"},
		{"empty node name", func(r *topology.Topology) { r.Nodes[1].Name = "" }, "name"},
		{"duplicate node", func(r *topology.Topology) { r.Nodes[1].Name = "node-1" }, "node-1"},
		{"hyphen in drive", func(r *topology.Topology) { r.Nodes[0].Drives[0].Name = "my-data" }, "letters and digits"},
		{"long drive", func(r *topology.Topology) { r.Nodes[0].Drives[0].Name = strings.Repeat("d", 31) }, "30"},
		{"drive root", func(r *topology.Topology) { r.Nodes[0].Drives[0].Name = "root" }, "reserved"},
		{"drive vtpm", func(r *topology.Topology) { r.Nodes[0].Drives[0].Name = "vtpm" }, "reserved"},
		{"drive eth0", func(r *topology.Topology) { r.Nodes[0].Drives[0].Name = "eth0" }, "reserved"},
		{"drive install", func(r *topology.Topology) { r.Nodes[0].Drives[0].Name = "install" }, "reserved"},
		{"drive seed", func(r *topology.Topology) { r.Nodes[0].Drives[0].Name = "seed" }, "reserved"},
		{"small root", func(r *topology.Topology) { r.Virtual.Root = "20GiB" }, "50GiB"},
		{"bad memory", func(r *topology.Topology) { r.Virtual.Memory = "lots" }, "memory"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := topology.Reference()
			c.mutate(r)

			err := r.Validate()
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Validate() = %v, want an error containing %q", err, c.want)
			}
		})
	}

	_, err := topology.Parse([]byte("name: one\nnodez: []\n"))
	if err == nil {
		t.Fatalf("Parse accepted the unknown key nodez")
	}
}

func TestJSONMatchesYAML(t *testing.T) {
	data, err := json.Marshal(topology.Reference())
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}

	keys := map[string]json.RawMessage{}

	err = json.Unmarshal(data, &keys)
	if err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}

	for _, key := range []string{"name", "nodes", "virtual", "modules"} {
		_, ok := keys[key]
		require(t, ok)
	}

	got := &topology.Topology{}

	err = json.Unmarshal(data, got)
	if err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}

	gotYAML, err := got.YAML()
	if err != nil {
		t.Fatalf("YAML: %v", err)
	}

	wantYAML, err := topology.Reference().YAML()
	if err != nil {
		t.Fatalf("YAML: %v", err)
	}

	if string(gotYAML) != string(wantYAML) {
		t.Fatalf("the topology read back from JSON differs:\n%s\nwant:\n%s", gotYAML, wantYAML)
	}
}

func TestSection(t *testing.T) {
	type pool struct {
		Name, Driver string
		Drives       []string
	}

	var full struct{ Pools []pool }

	found, err := topology.Reference().Section("cluster", &full)
	if err != nil || !found || !reflect.DeepEqual(full.Pools, []pool{{"data", "zfs", []string{"data"}}}) {
		t.Fatalf("Section(cluster) = %v, %v and pools %v, want found and the pool data", found, err, full.Pools)
	}

	var short struct{ Pools []struct{ Name string } }

	_, err = topology.Reference().Section("cluster", &short)
	if err == nil || !strings.Contains(err.Error(), "cluster") {
		t.Fatalf("Section(cluster) into a type without driver and drives = %v, want an error naming cluster", err)
	}

	found, err = topology.Reference().Section("linstor", &full)
	if err != nil || found {
		t.Fatalf("Section(linstor) = %v, %v, want not found and no error", found, err)
	}
}

func TestCheckModules(t *testing.T) {
	err := topology.Reference().CheckModules([]string{"incusos"})
	if err == nil || !strings.Contains(err.Error(), "cluster") {
		t.Fatalf("CheckModules([incusos]) = %v, want an error naming cluster", err)
	}

	err = topology.Reference().CheckModules([]string{"incusos", "cluster"})
	if err != nil {
		t.Fatalf("CheckModules([incusos cluster]) = %v, want nil", err)
	}
}
