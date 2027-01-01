package seed_test

import (
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"

	"hosaka.cc/virga/internal/seed"
	"hosaka.cc/virga/topology"
)

func node() seed.Node {
	return seed.Node{
		Name:              "node-1",
		Domain:            "virga.test",
		Timezone:          "UTC",
		MAC:               "02:76:67:00:00:01",
		Address:           netip.MustParsePrefix("10.171.0.11/24"),
		Gateway:           netip.MustParseAddr("10.171.0.1"),
		ClientCertificate: "PEM",
		MirrorURL:         "http://10.171.0.1:4000/os",
		Applications:      []string{"incus"},
	}
}

// at walks a decoded YAML document by map keys and list indexes.
func at(t *testing.T, doc any, path ...any) any {
	t.Helper()

	for _, step := range path {
		switch key := step.(type) {
		case string:
			m, ok := doc.(map[string]any)
			if !ok {
				t.Fatalf("%v: not a map at %q", path, key)
			}

			doc = m[key]
		case int:
			l, ok := doc.([]any)
			if !ok || key >= len(l) {
				t.Fatalf("%v: no item %d", path, key)
			}

			doc = l[key]
		}
	}

	return doc
}

func expect(t *testing.T, file string, doc any, want any, path ...any) {
	t.Helper()

	got := at(t, doc, path...)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s %v = %#v, want %#v", file, path, got, want)
	}
}

func TestFiles(t *testing.T) {
	files, err := seed.Files(node())
	if err != nil {
		t.Fatalf("Files: %v", err)
	}

	var names []string
	for name := range files {
		names = append(names, name)
	}

	slices.Sort(names)

	want := []string{"applications.yaml", "incus.yaml", "install.yaml", "network.yaml", "provider.yaml", "update.yaml"}
	if !slices.Equal(names, want) {
		t.Fatalf("files %v, want %v", names, want)
	}

	docs := map[string]any{}

	for name, content := range files {
		if strings.HasSuffix(name, ".yml") {
			t.Fatalf("%s: IncusOS ignores .yml", name)
		}

		var doc map[string]any

		err := yaml.Unmarshal(content, &doc)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}

		docs[name] = doc
		expect(t, name, doc, "1", "version")
	}

	expect(t, "install.yaml", docs["install.yaml"], "scsi-0QEMU_QEMU_HARDDISK_incus_root", "target", "id")

	net := docs["network.yaml"]
	expect(t, "network.yaml", net, "node-1", "dns", "hostname")
	expect(t, "network.yaml", net, "virga.test", "dns", "domain")
	expect(t, "network.yaml", net, []any{"10.171.0.1"}, "dns", "nameservers")
	expect(t, "network.yaml", net, "UTC", "time", "timezone")
	if len(at(t, net, "interfaces").([]any)) != 1 {
		t.Errorf("network.yaml: want one interface")
	}

	expect(t, "network.yaml", net, "uplink", "interfaces", 0, "name")
	expect(t, "network.yaml", net, "02:76:67:00:00:01", "interfaces", 0, "hwaddr")
	expect(t, "network.yaml", net, []any{"10.171.0.11/24"}, "interfaces", 0, "addresses")
	expect(t, "network.yaml", net, []any{map[string]any{"to": "0.0.0.0/0", "via": "10.171.0.1"}}, "interfaces", 0, "routes")
	expect(t, "network.yaml", net, []any{"management", "cluster", "instances"}, "interfaces", 0, "roles")

	incus := docs["incus.yaml"]
	expect(t, "incus.yaml", incus, false, "apply_defaults")
	if len(at(t, incus, "preseed", "certificates").([]any)) != 1 {
		t.Errorf("incus.yaml: want one certificate")
	}

	expect(t, "incus.yaml", incus, "virga", "preseed", "certificates", 0, "name")
	expect(t, "incus.yaml", incus, "client", "preseed", "certificates", 0, "type")
	expect(t, "incus.yaml", incus, "PEM", "preseed", "certificates", 0, "certificate")

	update := docs["update.yaml"]
	expect(t, "update.yaml", update, false, "auto_reboot")
	expect(t, "update.yaml", update, "virga-pinned", "channel")
	expect(t, "update.yaml", update, "never", "check_frequency")

	provider := docs["provider.yaml"]
	expect(t, "provider.yaml", provider, "images", "name")
	expect(t, "provider.yaml", provider, "http://10.171.0.1:4000/os", "config", "server_url")

	expect(t, "applications.yaml", docs["applications.yaml"], []any{map[string]any{"name": "incus"}}, "applications")
}

func TestInterfaceOfAVirtualNode(t *testing.T) {
	for _, tc := range []struct {
		names       []string
		want, fails string
	}{
		{nil, "uplink", ""},
		{[]string{"lan"}, "lan", ""},
		{[]string{"br0", "br1"}, "", "the modules name the interfaces br0 and br1 for node-1, and a virtual node has one interface"},
		{[]string{"br0", "br1", "br2"}, "", "the modules name the interfaces br0, br1 and br2 for node-1, and a virtual node has one interface"},
	} {
		got, err := seed.Interface("node-1", tc.names)

		fails := ""
		if err != nil {
			fails = err.Error()
		}

		if got != tc.want || fails != tc.fails {
			t.Errorf("Interface(%q) = %q, %q, want %q, %q", tc.names, got, fails, tc.want, tc.fails)
		}
	}
}

func TestSharedInterface(t *testing.T) {
	nodes := []topology.Node{{Name: "node-1"}, {Name: "node-2"}, {Name: "node-3"}}

	for _, tc := range []struct {
		names       []string // of each of nodes
		want, fails string
	}{
		{[]string{"lan", "lan", "lan"}, "lan", ""},
		{[]string{"br0", "br1", "br1"}, "", "the interface has the name br0 for node-1 and br1 for node-2, and the nodes of a virtual environment have one name for it"},
		{[]string{"uplink", "uplink", "br0"}, "", "the interface has the name uplink for node-1 and br0 for node-3, and the nodes of a virtual environment have one name for it. uplink is the default name, which a node has when no module names its interface"},
	} {
		names := map[string]string{}
		for i, n := range nodes {
			names[n.Name] = tc.names[i]
		}

		got, err := seed.SharedInterface(nodes, names)

		fails := ""
		if err != nil {
			fails = err.Error()
		}

		if got != tc.want || fails != tc.fails {
			t.Errorf("SharedInterface(%q) = %q, %q, want %q, %q", tc.names, got, fails, tc.want, tc.fails)
		}
	}
}

func TestFilesNameTheInterface(t *testing.T) {
	for given, want := range map[string]string{"": "uplink", "lan": "lan"} {
		n := node()
		n.Interface = given

		files, err := seed.Files(n)
		if err != nil {
			t.Fatalf("Files: %v", err)
		}

		var doc map[string]any

		err = yaml.Unmarshal(files["network.yaml"], &doc)
		if err != nil {
			t.Fatalf("network.yaml: %v", err)
		}

		if len(at(t, doc, "interfaces").([]any)) != 1 {
			t.Errorf("network.yaml: want one interface")
		}

		expect(t, "network.yaml", doc, want, "interfaces", 0, "name")
	}
}
