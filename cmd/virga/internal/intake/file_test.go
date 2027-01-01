package intake_test

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	osapi "github.com/lxc/incus-os/incus-osd/api"
	osseed "github.com/lxc/incus-os/incus-osd/api/seed"
	"go.yaml.in/yaml/v4"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/cmd/virga/internal/intake"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/seed"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/topology"
)

const (
	head      = "# The cluster, as a test writes it.\n"
	createdBy = `# created_by: code    # remove the first "#" if the code of this repository creates this pool`
	leftOut   = "left-out-by-virga-init # virga init left this secret out. Put the value in, or remove the field"
	newKey    = ". Without the field IncusOS makes a new key, which the peers don't know"
)

// marked is a node with a secret left out in each kind of place: in a list, in a list of a list, in a map whose key has dots, and in a map of texts.
func marked(ctx context.Context, node string, skip []string) (incusos.Hardware, error) {
	h, err := plain(ctx, node, skip)
	if node != "node-1" {
		return h, err
	}

	h.Seeds.Network.Proxy = &osapi.SystemNetworkProxy{Servers: map[string]osapi.SystemNetworkProxyServer{
		"open.test":  {Host: "open.test:3128"},
		"proxy.test": {Host: "proxy.test:3128", Username: "virga", Password: incusos.LeftOut},
	}}
	h.Seeds.Network.Wireguard = []osapi.SystemNetworkWireguard{
		{Name: "wg0", Port: 51820},
		{Name: "wg1", PrivateKey: incusos.LeftOut, Peers: []osapi.SystemNetworkWireguardPeer{{PublicKey: "public-1"}, {PublicKey: "public-2", PresharedKey: incusos.LeftOut}}},
	}

	h.Seeds.Provider = &osseed.Provider{SystemProviderConfig: osapi.SystemProviderConfig{Name: "images", Config: map[string]string{
		"server_url":         "https://images.test",
		"server_certificate": "-----BEGIN CERTIFICATE-----\npublic\n-----END CERTIFICATE-----\n",
		"token":              incusos.LeftOut,
		"new.key":            incusos.LeftOut,
	}}}
	h.Seeds.Services = &osseed.Services{Tailscale: &osapi.ServiceTailscaleConfig{AuthKey: incusos.LeftOut}, ISCSI: &osapi.ServiceISCSIConfig{Targets: []osapi.ServiceISCSITarget{}}}
	h.Seeds.Applications = &osseed.Applications{Applications: []osseed.Application{}}
	h.LeftOut = incusos.LeftOutIn(h.Seeds)

	return h, err
}

// written is a cluster with LINSTOR and secrets, as a result and as its file.
func written(t *testing.T) (intake.Result, string) {
	t.Helper()

	r, err := intake.Build(t.Context(), "lab", withLINSTOR(t), marked)
	if err != nil {
		t.Fatal(err)
	}

	data, err := intake.YAML(r, head)
	if err != nil {
		t.Fatal(err)
	}

	return r, string(data)
}

func TestYAMLReadsBack(t *testing.T) {
	r, file := written(t)
	if !strings.HasPrefix(file, head+"name: lab\n") {
		t.Errorf("the file doesn't start with the comment and the name:\n%s", file)
	}

	if strings.Contains(file, "virtual:") {
		t.Errorf("the file has the sizes of virtual machines, want the defaults to hold:\n%s", file)
	}

	got, err := topology.Parse([]byte(file))
	if err != nil {
		t.Fatalf("%v, of\n%s", err, file)
	}

	if !reflect.DeepEqual(got, r.Topology) {
		t.Errorf("the file reads back as\n%+v\nwant\n%+v", got, r.Topology)
	}
}

func TestYAMLMarksTheSecrets(t *testing.T) {
	r, file := written(t)

	for _, want := range []string{
		"private_key: " + leftOut + newKey + "\n",
		"preshared_key: " + leftOut + "\n",
		"password: " + leftOut + "\n",
		"token: " + leftOut + "\n",
		"new.key: " + leftOut + "\n",
		"auth_key: " + leftOut + "\n",
	} {
		if strings.Count(file, " "+want) != 1 {
			t.Errorf("the file doesn't have one line that ends in %q:\n%s", want, file)
		}
	}

	paths := r.Report.LeftOut["node-1"]
	if len(paths) != 6 || strings.Count(file, incusos.LeftOut) != 6 {
		t.Errorf("the report names %q, want the six marks of the file:\n%s", paths, file)
	}
}

func TestYAMLHasThePoolsInOrder(t *testing.T) {
	_, file := written(t)

	want := `modules:
    cluster:
        pools:
            - name: data
              driver: zfs
              drives:
                - data
             ` + createdBy + `
        networks:
            - name: uplink
              parent: uplink
    linstor:
        pool: remote
        drives:
            - linstor
       ` + createdBy + `
`
	if !strings.HasSuffix(file, want) {
		t.Errorf("the file doesn't end with\n%s\nit is\n%s", want, file)
	}
}

// The comment says to remove its first #, and nothing else. So the rest of the line must be a key of the pool then.
func TestYAMLTakesCreatedByWithoutTheHash(t *testing.T) {
	_, file := written(t)

	if strings.Count(file, createdBy) != 2 {
		t.Fatalf("the file doesn't have the comment on created_by twice:\n%s", file)
	}

	file = strings.ReplaceAll(file, createdBy, strings.TrimPrefix(createdBy, "#"))

	top, err := topology.Parse([]byte(file))
	if err != nil {
		t.Fatalf("%v, of\n%s", err, file)
	}

	local, err := cluster.SettingsOf(top)
	if err != nil || len(local.Pools) != 1 || local.Pools[0].CreatedBy != cluster.CreatedByCode {
		t.Errorf("the cluster section is %+v, %v, want the pool created by the code", local, err)
	}

	remote, err := linstor.SettingsOf(top)
	if err != nil || remote == nil || remote.CreatedBy != linstor.CreatedByCode {
		t.Errorf("the linstor section is %+v, %v, want the pool created by the code", remote, err)
	}
}

// configured is the hardware of a node as IncusOS returns it: every field of each service, most of them at the zero value of their types.
func configured() topology.Hardware {
	return topology.Hardware{
		Install: &osseed.Install{Target: &osseed.InstallTarget{ID: "nvme-root"}},
		Network: &osseed.Network{SystemNetworkConfig: osapi.SystemNetworkConfig{
			DNS:  &osapi.SystemNetworkDNS{Hostname: "node-1", Nameservers: []string{"10.0.0.1"}},
			Time: &osapi.SystemNetworkTime{NTPServers: []string{}},
			Interfaces: []osapi.SystemNetworkInterface{{
				Name: "lan", Hwaddr: "00:16:3e:12:34:56", Addresses: []string{"dhcp4"},
				Bridge: &osapi.SystemNetworkBridge{}, Ethernet: &osapi.SystemNetworkEthernet{DisableGRO: true},
			}},
			Wireguard: []osapi.SystemNetworkWireguard{{Name: "wg0", PrivateKey: incusos.LeftOut, Peers: []osapi.SystemNetworkWireguardPeer{{PublicKey: "public-1", AllowedIPs: []string{}}}}},
		}},
		Update: &osseed.Update{SystemUpdateConfig: osapi.SystemUpdateConfig{
			Channel:            "stable",
			CheckFrequency:     "6h",
			MaintenanceWindows: []osapi.SystemUpdateMaintenanceWindow{{}, {EndHour: 4}},
		}},
		Provider: &osseed.Provider{SystemProviderConfig: osapi.SystemProviderConfig{Name: "images", Config: map[string]string{
			"authentication_by_query_param": "false",
			"server_url":                    "https://images.test",
			"token":                         "",
		}}},
		Services: &osseed.Services{
			ISCSI:     &osapi.ServiceISCSIConfig{Targets: []osapi.ServiceISCSITarget{}},
			LVM:       &osapi.ServiceLVMConfig{SystemID: 3},
			Multipath: &osapi.ServiceMultipathConfig{WWNs: []string{}},
			Netbird:   &osapi.ServiceNetbirdConfig{ExternalIPMap: []string{}, ExtraDNSLabels: []string{}},
			NVME:      &osapi.ServiceNVMEConfig{},
			OVN:       &osapi.ServiceOVNConfig{Enabled: true, Database: "tcp:10.0.0.11:6642"},
			Tailscale: &osapi.ServiceTailscaleConfig{AdvertisedRoutes: []string{}},
			USBIP:     &osapi.ServiceUSBIPConfig{Targets: []osapi.ServiceUSBIPTarget{}},
		},
		Applications: &osseed.Applications{Applications: []osseed.Application{}},
	}
}

const configuredFile = `name: lab
domain: ""
timezone: UTC
nodes:
    - name: node-1
      hardware:
        install:
            target:
                id: nvme-root
        network:
            dns:
                hostname: node-1
                nameservers:
                    - 10.0.0.1
            interfaces:
                - addresses:
                    - dhcp4
                  ethernet:
                    disable_gro: true
                  hwaddr: 00:16:3e:12:34:56
                  name: lan
            wireguard:
                - name: wg0
                  peers:
                    - public_key: public-1
                  private_key: ` + leftOut + newKey + `
        update:
            channel: stable
            check_frequency: 6h
            maintenance_windows:
                - {}
                - end_hour: 4
        provider:
            name: images
            config:
                authentication_by_query_param: "false"
                server_url: https://images.test
        services:
            lvm:
                system_id: 3
            ovn:
                enabled: true
                database: tcp:10.0.0.11:6642
`

// labOf is a topology of node-1 with the hardware h.
func labOf(h topology.Hardware) *topology.Topology {
	return &topology.Topology{Name: "lab", Timezone: "UTC", Nodes: []topology.Node{{Name: "node-1", Hardware: h}}}
}

// requireFileOf holds the file of a topology whose node has the hardware h to want, and is what the file reads back as.
func requireFileOf(t *testing.T, h topology.Hardware, want string) *topology.Topology {
	t.Helper()

	file, err := intake.YAML(intake.Result{Topology: labOf(h)}, "")
	if err != nil {
		t.Fatal(err)
	}

	if string(file) != want {
		t.Errorf("the file is\n%s\nwant\n%s", file, want)
	}

	top, err := topology.Parse(file)
	if err != nil {
		t.Fatalf("%v, of\n%s", err, file)
	}

	return top
}

func TestYAMLLeavesZeroValuesOut(t *testing.T) {
	got := requireFileOf(t, configured(), configuredFile).Nodes[0].Hardware
	want := configured()

	if !reflect.DeepEqual(filled(got), filled(want)) {
		t.Errorf("the file reads back as another hardware, %+v, want %+v", got, want)
	}
}

// virga incusos media builds the seeds of a node from its hardware. They have to mean the same to IncusOS with the zero values and without them.
func TestYAMLKeepsTheSeedsOfANode(t *testing.T) {
	want := seedsOf(t, labOf(configured()))
	got := seedsOf(t, requireFileOf(t, configured(), configuredFile))

	if !reflect.DeepEqual(got, want) {
		t.Errorf("the seeds of the file are\n%+v\nwant\n%+v", got, want)
	}
}

// seedsOf are the seeds that the image of node-1 gets, as IncusOS decodes them, by the name of their file.
func seedsOf(t *testing.T, top *topology.Topology) map[string]any {
	t.Helper()

	files, err := seed.Real(top, "node-1", "PEM", module.Seeds{})
	if err != nil {
		t.Fatal(err)
	}

	seeds := map[string]any{
		"applications.yaml": decoded[osseed.Applications](t, files),
		"incus.yaml":        decoded[osseed.Incus](t, files),
		"install.yaml":      decoded[osseed.Install](t, files),
		"network.yaml":      decoded[osseed.Network](t, files),
		"provider.yaml":     decoded[osseed.Provider](t, files),
		"services.yaml":     decoded[osseed.Services](t, files),
		"update.yaml":       decoded[osseed.Update](t, files),
	}

	for name := range files {
		if seeds[name] == nil {
			t.Fatalf("the seeds have the file %s, which this test doesn't compare", name)
		}
	}

	return seeds
}

// decoded is the seed of the type T in files as IncusOS decodes it, filled. A file that isn't there is a seed without a value.
func decoded[T any](t *testing.T, files map[string][]byte) T {
	t.Helper()

	var s T

	name := strings.ToLower(reflect.TypeFor[T]().Name()) + ".yaml"

	err := yaml.Unmarshal(files[name], &s)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}

	return filled(s)
}

// filled is v with an empty value for each nil pointer, list and map in it, and without the empty texts of its maps. Two configurations that mean the same are equal then.
func filled[T any](v T) T {
	fill(reflect.ValueOf(&v).Elem())

	return v
}

func fill(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer:
		if v.IsNil() {
			v.Set(reflect.New(v.Type().Elem()))
		}

		fill(v.Elem())
	case reflect.Struct:
		for i := range v.NumField() {
			fill(v.Field(i))
		}

	case reflect.Slice:
		if v.IsNil() {
			v.Set(reflect.MakeSlice(v.Type(), 0, 0))
		}

		for i := range v.Len() {
			fill(v.Index(i))
		}

	case reflect.Map:
		if v.IsNil() {
			v.Set(reflect.MakeMap(v.Type()))
		}

		for _, key := range v.MapKeys() {
			if v.MapIndex(key).Kind() == reflect.String && v.MapIndex(key).IsZero() {
				v.SetMapIndex(key, reflect.Value{})
			}
		}
	}
}

// IncusOS or virga incusos media does something else without one of these parts than with an empty one.
func TestYAMLKeepsAnEmptyPartThatCounts(t *testing.T) {
	const node = "name: lab\ndomain: \"\"\ntimezone: UTC\nnodes:\n    - name: node-1\n"

	for _, tc := range []struct {
		what     string
		hardware topology.Hardware
		want     string
		holds    func(read topology.Hardware) bool
	}{
		{
			"install, which media asks for",
			topology.Hardware{Install: &osseed.Install{}},
			"      hardware:\n        install: {}\n",
			func(read topology.Hardware) bool { return read.Install != nil },
		},
		{
			"provider, whose default is images",
			topology.Hardware{Provider: &osseed.Provider{}},
			"      hardware:\n        provider: {}\n",
			func(read topology.Hardware) bool { return read.Provider != nil },
		},
		{
			"proxy, which starts the local one of IncusOS",
			topology.Hardware{Network: &osseed.Network{SystemNetworkConfig: osapi.SystemNetworkConfig{Proxy: &osapi.SystemNetworkProxy{}}}},
			"      hardware:\n        network:\n            proxy: {}\n",
			func(read topology.Hardware) bool { return read.Network != nil && read.Network.Proxy != nil },
		},
		{
			"a proxy server, whose name is a value",
			topology.Hardware{Network: &osseed.Network{SystemNetworkConfig: osapi.SystemNetworkConfig{Proxy: &osapi.SystemNetworkProxy{Servers: map[string]osapi.SystemNetworkProxyServer{"proxy.test": {}}}}}},
			"      hardware:\n        network:\n            proxy:\n                servers:\n                    proxy.test: {}\n",
			func(read topology.Hardware) bool {
				return read.Network != nil && read.Network.Proxy != nil && len(read.Network.Proxy.Servers) == 1
			},
		},
		{
			"no other part, and no hardware without a part",
			topology.Hardware{Network: &osseed.Network{}, Update: &osseed.Update{}, Services: &osseed.Services{OVN: &osapi.ServiceOVNConfig{}}, Applications: &osseed.Applications{}},
			"",
			func(read topology.Hardware) bool { return reflect.ValueOf(read).IsZero() },
		},
	} {
		t.Run(tc.what, func(t *testing.T) {
			got := requireFileOf(t, tc.hardware, node+tc.want).Nodes[0].Hardware
			if !tc.holds(got) {
				t.Errorf("the file reads back as %+v, which has another part or lacks this one", got)
			}

			// filled gives got the parts that it lacks, so it comes last.
			if !reflect.DeepEqual(filled(got), filled(tc.hardware)) {
				t.Errorf("the file reads back as another hardware, %+v, want %+v", got, tc.hardware)
			}
		})
	}
}

// decidedParts are the parts of the hardware that can be absent, by their path. For each, somebody read in IncusOS and in Virga what an empty one does. Where that isn't what an absent one does, the import writes the empty one, by countsEmpty.
var decidedParts = []string{
	"applications",
	"install",
	"install.security",
	"install.target",
	"network",
	"network.bonds[].bridge",
	"network.bonds[].ethernet",
	"network.bonds[].options",
	"network.dns",
	"network.interfaces[].bridge",
	"network.interfaces[].ethernet",
	"network.loopbacks[].dns",
	"network.proxy",
	"network.proxy.servers",
	"network.time",
	"provider",
	"provider.config",
	"services",
	"services.iscsi",
	"services.lvm",
	"services.multipath",
	"services.netbird",
	"services.nvme",
	"services.ovn",
	"services.tailscale",
	"services.usbip",
	"update",
}

func TestEveryPartThatCanBeAbsentIsDecided(t *testing.T) {
	got := absentParts(t, reflect.TypeFor[topology.Hardware](), "")
	slices.Sort(got)

	if !slices.Equal(got, decidedParts) {
		t.Errorf("the parts of the hardware that can be absent are\n%s\nwant\n%s\nFor a new part, read what IncusOS does with an empty one. If it isn't what it does without the part, add the part to partsThatCount. Then add it to decidedParts",
			strings.Join(got, "\n"), strings.Join(decidedParts, "\n"))
	}
}

// absentParts are the paths of the pointers and the maps in typ, which is at path.
func absentParts(t *testing.T, typ reflect.Type, path string) []string {
	t.Helper()

	switch typ.Kind() {
	case reflect.Pointer:
		return append([]string{path}, absentParts(t, typ.Elem(), path)...)
	case reflect.Map:
		return append([]string{path}, absentParts(t, typ.Elem(), path+".*")...)
	case reflect.Slice:
		return absentParts(t, typ.Elem(), path+"[]")
	case reflect.Struct:
		var parts []string

		for field := range typ.Fields() {
			name, _, _ := strings.Cut(field.Tag.Get("yaml"), ",")

			at := strings.TrimPrefix(path+"."+name, ".")
			if name == "" {
				at = path // the field is inline
			}

			parts = append(parts, absentParts(t, field.Type, at)...)
		}

		return parts
	case reflect.String, reflect.Bool, reflect.Int:
		return nil
	default:
		t.Fatalf("%s is a %s, which this walk doesn't know", path, typ.Kind())

		return nil
	}
}
