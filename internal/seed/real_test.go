package seed_test

import (
	"maps"
	"slices"
	"strings"
	"testing"

	osapi "github.com/lxc/incus-os/incus-osd/api"
	osseed "github.com/lxc/incus-os/incus-osd/api/seed"
	"go.yaml.in/yaml/v4"

	"hosaka.cc/virga/internal/seed"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/topology"
)

// home is a topology of node-1 with an install seed and a network seed, and node-2 with no hardware.
func home() *topology.Topology {
	return &topology.Topology{
		Name:     "home",
		Domain:   "home.arpa",
		Timezone: "Europe/Riga",
		Nodes: []topology.Node{
			{Name: "node-1", Hardware: topology.Hardware{
				Install: &osseed.Install{Version: "1", Target: &osseed.InstallTarget{ID: "nvme-root"}},
				Network: &osseed.Network{Version: "1", SystemNetworkConfig: osapi.SystemNetworkConfig{
					DNS: &osapi.SystemNetworkDNS{Nameservers: []string{"10.0.0.1"}},
				}},
			}},
			{Name: "node-2"},
		},
	}
}

// realSeeds are node-1's seeds in top with more, decoded, by file name.
func realSeeds(t *testing.T, top *topology.Topology, more module.Seeds) map[string]any {
	t.Helper()

	files, err := seed.Real(top, "node-1", "PEM", more)
	if err != nil {
		t.Fatalf("Real: %v", err)
	}

	docs := map[string]any{}

	for name, content := range files {
		var doc map[string]any

		err := yaml.Unmarshal(content, &doc)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}

		docs[name] = doc
	}

	return docs
}

// expectFiles fails the test unless docs are the files named, and no other.
func expectFiles(t *testing.T, docs map[string]any, want ...string) {
	t.Helper()

	names := slices.Sorted(maps.Keys(docs))
	if !slices.Equal(names, want) {
		t.Fatalf("files %v, want %v", names, want)
	}
}

func TestRealSeeds(t *testing.T) {
	top := home()
	docs := realSeeds(t, top, module.Seeds{})

	expectFiles(t, docs, "applications.yaml", "incus.yaml", "install.yaml", "network.yaml")

	expect(t, "install.yaml", docs["install.yaml"], "nvme-root", "target", "id")

	net := docs["network.yaml"]
	expect(t, "network.yaml", net, "node-1", "dns", "hostname")
	expect(t, "network.yaml", net, "home.arpa", "dns", "domain")
	expect(t, "network.yaml", net, []any{"10.0.0.1"}, "dns", "nameservers")
	expect(t, "network.yaml", net, "Europe/Riga", "time", "timezone")

	incus := docs["incus.yaml"]
	expect(t, "incus.yaml", incus, false, "apply_defaults")
	expect(t, "incus.yaml", incus, "virga", "preseed", "certificates", 0, "name")
	expect(t, "incus.yaml", incus, "client", "preseed", "certificates", 0, "type")
	expect(t, "incus.yaml", incus, "PEM", "preseed", "certificates", 0, "certificate")

	expect(t, "applications.yaml", docs["applications.yaml"], []any{map[string]any{"name": "incus"}}, "applications")

	given := top.Nodes[0].Hardware.Network
	if given.DNS.Hostname != "" || given.DNS.Domain != "" || given.Time != nil {
		t.Fatalf("Real changed the topology's network seed to %+v", given)
	}
}

func TestRealSeedsKeepWhatTheHardwareSets(t *testing.T) {
	top := home()
	hardware := &top.Nodes[0].Hardware
	hardware.Network.DNS.Hostname = "rack-7"
	hardware.Applications = &osseed.Applications{Version: "1", Applications: []osseed.Application{{Name: "gpu-support"}, {Name: "incus"}}}
	hardware.Update = &osseed.Update{Version: "1", SystemUpdateConfig: osapi.SystemUpdateConfig{Channel: "testing"}}
	hardware.Provider = &osseed.Provider{Version: "1", SystemProviderConfig: osapi.SystemProviderConfig{Name: "images"}}
	hardware.Services = &osseed.Services{Version: "1", OVN: &osapi.ServiceOVNConfig{Enabled: true, Database: "tcp:10.0.0.11:6642", TunnelAddress: "10.0.0.11", TunnelProtocol: "geneve"}}

	docs := realSeeds(t, top, module.Seeds{})

	expectFiles(t, docs, "applications.yaml", "incus.yaml", "install.yaml", "network.yaml", "provider.yaml", "services.yaml", "update.yaml")

	expect(t, "network.yaml", docs["network.yaml"], "rack-7", "dns", "hostname")
	expect(t, "applications.yaml", docs["applications.yaml"], []any{map[string]any{"name": "incus"}, map[string]any{"name": "gpu-support"}}, "applications")
	expect(t, "update.yaml", docs["update.yaml"], "testing", "channel")
	expect(t, "provider.yaml", docs["provider.yaml"], "images", "name")
	expect(t, "services.yaml", docs["services.yaml"], map[string]any{
		"enabled": true, "database": "tcp:10.0.0.11:6642", "tunnel_address": "10.0.0.11", "tunnel_protocol": "geneve",
	}, "ovn")
}

func TestRealSeedsTakeAModulesApplication(t *testing.T) {
	for _, named := range [][]osseed.Application{nil, {{Name: "incus-linstor"}}} {
		top := home()
		top.Nodes[0].Hardware.Applications = &osseed.Applications{Version: "1", Applications: named}

		docs := realSeeds(t, top, module.Seeds{Applications: []string{"incus-linstor"}})

		expect(t, "applications.yaml", docs["applications.yaml"], []any{map[string]any{"name": "incus"}, map[string]any{"name": "incus-linstor"}}, "applications")
	}
}

func TestRealSeedsRefuse(t *testing.T) {
	invalid := home()
	invalid.Nodes[0].Hardware.Update = &osseed.Update{SystemUpdateConfig: osapi.SystemUpdateConfig{CheckFrequency: "PRIVATE"}}

	refusals := []struct {
		name     string
		topology *topology.Topology
		node     string
		want     string // in the error
	}{
		{"an unknown node", home(), "node-9", "node-9"},
		{"a node with no hardware.install", home(), "node-2", "An image without it runs IncusOS from the stick and installs nothing"},
		{"an update seed IncusOS refuses", invalid, "node-1", "hardware.update"},
	}

	for _, r := range refusals {
		_, err := seed.Real(r.topology, r.node, "PEM", module.Seeds{})
		if err == nil || !strings.Contains(err.Error(), r.want) || strings.Contains(err.Error(), "PRIVATE") {
			t.Fatalf("%s: Real = %v, want an error with %q in it and no value of the hardware's", r.name, err, r.want)
		}
	}
}

func TestRealSeedsRefuseASecondPrimaryApplication(t *testing.T) {
	// The applications of incus-os's doc/reference/applications/ that non-primary.md there doesn't list, but for incus, at 464517a425e5e06992f4aa8e7ba1a450e34d06ef.
	for _, name := range []string{"incus-lts-7.0", "migration-manager", "operations-center"} {
		top := home()
		top.Nodes[0].Hardware.Applications = &osseed.Applications{Version: "1", Applications: []osseed.Application{{Name: "gpu-support"}, {Name: name}}}

		_, err := seed.Real(top, "node-1", "PEM", module.Seeds{})
		if err == nil || !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), "IncusOS takes one primary application, and that is Incus") {
			t.Fatalf("Real with %s = %v, want an error naming it that says IncusOS takes one primary application, and that is Incus", name, err)
		}
	}
}
