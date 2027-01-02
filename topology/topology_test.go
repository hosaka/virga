package topology_test

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/lxc/incus-os/incus-osd/api/seed"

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

	empty, err := topology.Parse([]byte("name: one\nrelease: \"\"\nnodes: [{name: a, drives: [{name: d1}]}]\n"))
	require(t, err == nil && got.Release == "" && reflect.DeepEqual(empty, got))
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
}

func TestParseSaysWhereTheYAMLIsWrong(t *testing.T) {
	const node = "name: home\nnodes:\n  - name: node-1\n    hardware:\n      update:\n"

	// The YAML library's own errors quote a value, a tag or an anchor, which may be a secret of a node's hardware.
	for doc, want := range map[string]string{
		"name: one\nnodez: []\n": "topology: an unknown or repeated field or a wrong value at line 2",
		node + "        auto_reboot: PRIVATE\n        check: PRIVATE\n":    "topology: an unknown or repeated field or a wrong value at line 6, 7",
		node + "        check_frequency: !PRIVATE {a: 1}\n":                "topology: an unknown or repeated field or a wrong value at line 6",
		node + "        check_frequency: *PRIVATE\n":                       "topology: not valid YAML at line 6",
		node + "        check_frequency: [PRIVATE\n    address: PRIVATE\n": "topology: not valid YAML at line 7",
		"": "topology: not a YAML document",
	} {
		_, err := topology.Parse([]byte(doc))
		if err == nil || err.Error() != want {
			t.Errorf("Parse() of\n%s\n= %v, want %s", doc, err, want)
		}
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

	var full struct {
		Pools    []pool
		Networks []struct{ Name, Parent string }
	}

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

func TestEndpoint(t *testing.T) {
	for address, want := range map[string]string{
		"10.0.0.11":    "10.0.0.11:8443",
		"n1.home:9443": "n1.home:9443",
		"[fd00::11]":   "[fd00::11]:8443",
		"":             "",
	} {
		got := topology.Node{Address: address}.Endpoint()
		if got != want {
			t.Errorf("Endpoint() of %q = %q, want %q", address, got, want)
		}
	}
}

// addressed is the reference topology with an address on every node.
func addressed() *topology.Topology {
	r := topology.Reference()
	for i := range r.Nodes {
		r.Nodes[i].Address = fmt.Sprintf("10.0.0.1%d", i+1)
	}

	return r
}

func TestReal(t *testing.T) {
	require(t, !topology.Reference().Real())
	require(t, addressed().Real())
}

func TestValidateAddresses(t *testing.T) {
	r := topology.Reference()
	r.Nodes[0].Address = "10.0.0.11"

	err := r.Validate()
	if err == nil || !strings.Contains(err.Error(), "node-2 has no address and node-1 has one, a topology addresses every node or none") {
		t.Fatalf("Validate() with node-1 alone addressed = %v", err)
	}

	for _, address := range []string{
		"10.0.0.11 ", "n1 home", "n1.home:https", "[fd00::11]:x", "10.0.0.11/24", "[fd00::11", "fd00::11]", "[fd00::11:8443", "[n1.home]", "n1:", "[fd00::11]:", ":8443",
		"n1.home:0", "10.0.0.11:65536", "10.0.0.311", "https://n1.home", "n1_home", "-n1.home", "n1..home",
	} {
		r = addressed()
		r.Nodes[0].Address = address

		err = r.Validate()
		if err == nil || !strings.Contains(err.Error(), strconv.Quote(address)) {
			t.Errorf("Validate() with the address %q = %v, want an error naming it", address, err)
		}
	}

	for _, address := range []string{"n1", "n1.lab-2.home:9443", "n1.home.", "fd00::11", "[fd00::11]", "[fd00::11]:9443"} {
		r = addressed()
		r.Nodes[0].Address = address

		err = r.Validate()
		if err != nil {
			t.Errorf("Validate() with the address %q = %v, want nil", address, err)
		}
	}

	r = addressed()
	r.Nodes[2].Address = "10.0.0.11:8443"

	err = r.Validate()
	if err == nil || !strings.Contains(err.Error(), "node-1 and node-3 have the same address 10.0.0.11:8443") {
		t.Fatalf("Validate() with node-3 at node-1's address = %v, want an error naming both", err)
	}
}

func TestWithoutHardware(t *testing.T) {
	want, err := topology.Reference().YAML()
	if err != nil {
		t.Fatalf("YAML: %v", err)
	}

	bare, err := topology.Reference().WithoutHardware().YAML()
	if err != nil || string(bare) != string(want) {
		t.Fatalf("the reference without hardware is %s, %v, want %s", bare, err, want)
	}

	r := addressed()
	r.Nodes[0].Hardware.Network = &seed.Network{Version: "1"}

	got := r.WithoutHardware()
	require(t, got.Nodes[0].Hardware == topology.Hardware{})
	require(t, got.Nodes[0].Address == "10.0.0.11" && got.Nodes[0].Drives[0].Name == "data")
	require(t, r.Nodes[0].Hardware.Network != nil)

	got.Nodes[0].Drives[0].Name = "changed"
	got.Virtual.Drives["data"] = "changed"
	got.Modules["cluster"] = "changed"

	require(t, r.Nodes[0].Drives[0].Name == "data" && r.Virtual.Drives["data"] == "4GiB" && r.Modules["cluster"] != "changed")
}

func TestHardwareRoundTrips(t *testing.T) {
	want, err := topology.Parse([]byte(`name: home
nodes:
  - name: a
    address: 10.0.0.11
    hardware:
      update: {version: "1", channel: stable, check_frequency: 6h}
      provider: {version: "1", name: images}
      services: {version: "1", lvm: {enabled: true}}
      applications: {version: "1", applications: [{name: incus}]}
`))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	h := want.Nodes[0].Hardware
	require(t, h.Update.Channel == "stable" && h.Provider.Name == "images" && h.Services.LVM.Enabled && h.Applications.Applications[0].Name == "incus")

	data, err := want.YAML()
	if err != nil {
		t.Fatalf("YAML: %v", err)
	}

	got, err := topology.Parse(data)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip differs, %v:\n%s", err, data)
	}
}

func TestParseAcceptsLeftOutFields(t *testing.T) {
	got, err := topology.Parse([]byte(`name: home
nodes:
  - name: a
    address: 10.0.0.11
    hardware:
      network:
        version: "1"
        wireguard: [{name: wg0, private_key: left-out-by-virga-init}]
`))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	require(t, got.Nodes[0].Hardware.Network.Wireguard[0].PrivateKey == "left-out-by-virga-init")
}

func TestReservedDrive(t *testing.T) {
	for name, want := range map[string]bool{"root": true, "vtpm": true, "eth0": true, "install": true, "seed": true, "data": false, "seed1": false} {
		if topology.ReservedDrive(name) != want {
			t.Errorf("ReservedDrive(%q) = %t, want %t", name, !want, want)
		}
	}
}
