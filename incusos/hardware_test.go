package incusos_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	osapi "github.com/lxc/incus-os/incus-osd/api"
	osseed "github.com/lxc/incus-os/incus-osd/api/seed"
	"go.yaml.in/yaml/v4"

	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/topology"
)

// plainNode answers what ReadHardware reads as a node with the values of a plain install, and with every service.
func plainNode(t *testing.T) *fake.Node {
	t.Helper()

	n := fake.NewNode(t)

	for path, metadata := range map[string]any{
		"/system/network":           osapi.SystemNetwork{Config: &osapi.SystemNetworkConfig{DNS: &osapi.SystemNetworkDNS{Hostname: "node-1"}}},
		"/system/update":            osapi.SystemUpdate{Config: osapi.SystemUpdateConfig{Channel: "stable", CheckFrequency: "6h"}},
		"/system/provider":          osapi.SystemProvider{Config: osapi.SystemProviderConfig{Name: "images"}},
		"/system/logging":           osapi.SystemLogging{},
		"/system/kernel":            osapi.SystemKernel{},
		"/system/power":             osapi.SystemPower{},
		"/system/fallback-listener": osapi.SystemFallbackListener{Config: osapi.SystemFallbackListenerConfig{TrustedClientCertificates: []string{"certificate"}}},
		"/system/security": osapi.SystemSecurity{
			Config: osapi.SystemSecurityConfig{EncryptionRecoveryKeys: []string{"secret-value-10"}},
			State:  osapi.SystemSecurityState{PoolRecoveryKeys: map[string]string{"local": "secret-value-11"}, DriveRecoveryKeys: map[string]string{"root": "secret-value-12"}},
		},
		"/system/storage": osapi.SystemStorage{
			Config: osapi.SystemStorageConfig{ScrubSchedule: "0 4 * * 0", TrimSchedule: "0 4 * * 6", Pools: []osapi.SystemStoragePool{{Name: "local", Type: "zfs-raid0"}}},
			State: osapi.SystemStorageState{Drives: []osapi.SystemStorageDrive{
				{ID: "/dev/disk/by-id/" + dataDrive, Bus: "scsi"},
				{ID: "/dev/disk/by-id/" + rootDrive, Bus: "sata", Boot: true, MemberPool: "local"},
			}},
		},
		"/applications":       []string{"/1.0/applications/incus"},
		"/services":           serviceURLs("ceph", "iscsi", "linstor", "lvm", "multipath", "netbird", "nvme", "ovn", "tailscale", "usbip"),
		"/services/ceph":      osapi.ServiceCeph{Config: osapi.ServiceCephConfig{Clusters: map[string]osapi.ServiceCephCluster{}}},
		"/services/iscsi":     osapi.ServiceISCSI{Config: osapi.ServiceISCSIConfig{Targets: []osapi.ServiceISCSITarget{}}},
		"/services/linstor":   osapi.ServiceLinstor{},
		"/services/lvm":       osapi.ServiceLVM{},
		"/services/multipath": osapi.ServiceMultipath{Config: osapi.ServiceMultipathConfig{WWNs: []string{}}},
		"/services/netbird":   osapi.ServiceNetbird{},
		"/services/nvme":      osapi.ServiceNVME{},
		"/services/ovn":       osapi.ServiceOVN{},
		"/services/tailscale": osapi.ServiceTailscale{},
		"/services/usbip":     osapi.ServiceUSBIP{},
	} {
		n.Handle("/os/1.0"+path, metadata)
	}

	return n
}

// serviceURLs are the services names as IncusOS lists them.
func serviceURLs(names ...string) []string {
	var urls []string
	for _, name := range names {
		urls = append(urls, "/1.0/services/"+name)
	}

	return urls
}

// modelOf is the model of node-1 at the address of n.
func modelOf(n *fake.Node) *model.Cluster {
	c := model.New()
	c.Nodes["node-1"] = model.Node{Address: n.Addr()}

	return c
}

// hardwareOf is what ReadHardware returns for n.
func hardwareOf(t *testing.T, n *fake.Node, skip ...string) incusos.Hardware {
	t.Helper()

	h, err := incusos.ReadHardware(t.Context(), newTarget(t, false), modelOf(n), "node-1", skip)
	if err != nil {
		t.Fatalf("ReadHardware: %v", err)
	}

	return h
}

// requireNoSecret fails when h has a part of a secret-value, in its fields or in its paths.
func requireNoSecret(t *testing.T, h incusos.Hardware) {
	t.Helper()

	asJSON, err := json.Marshal(h)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}

	asYAML, err := yaml.Marshal(h.Seeds)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}

	if strings.Contains(string(asJSON)+string(asYAML), "secret-value") {
		t.Fatalf("the hardware has a secret:\n%s", asYAML)
	}
}

func requirePaths(t *testing.T, what string, got []string, want ...string) {
	t.Helper()

	if !slices.Equal(got, want) {
		t.Fatalf("%s is\n%s\nwant\n%s", what, strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestReadHardwareReadsEveryPart(t *testing.T) {
	node := plainNode(t)
	c := modelOf(node)

	h, err := incusos.ReadHardware(t.Context(), newTarget(t, false), c, "node-1", nil)
	if err != nil {
		t.Fatalf("ReadHardware: %v", err)
	}

	for _, part := range []reflect.Value{reflect.ValueOf(h.Seeds), reflect.ValueOf(h.Seeds.Services).Elem()} {
		for i := range part.NumField() {
			if part.Field(i).Kind() == reflect.Pointer && part.Field(i).IsNil() {
				t.Errorf("%s has no %s, want what the node answered", part.Type(), part.Type().Field(i).Name)
			}
		}
	}

	if h.Seeds.Network.DNS.Hostname != "node-1" || h.Seeds.Update.CheckFrequency != "6h" || h.Seeds.Provider.Name != "images" {
		t.Errorf("the network, the update and the provider are %+v, %+v and %+v, want the node's", h.Seeds.Network, h.Seeds.Update, h.Seeds.Provider)
	}

	if !reflect.DeepEqual(c, modelOf(node)) {
		t.Errorf("the read changed the model to %+v", c)
	}

	for _, request := range node.Requests() {
		if !strings.HasPrefix(request, "GET ") {
			t.Errorf("the read sent %s, want GET requests alone", request)
		}
	}
}

func TestReadHardwareWithoutAService(t *testing.T) {
	node := plainNode(t)
	node.Handle("/os/1.0/services", serviceURLs("ovn", "later"))

	h := hardwareOf(t, node)
	if h.Seeds.Services.OVN == nil || h.Seeds.Services.Tailscale != nil {
		t.Fatalf("the services are %+v, want ovn alone, which the node lists", h.Seeds.Services)
	}
}

func TestReadHardwareTakesTheBootDrive(t *testing.T) {
	node := plainNode(t)

	want := &osseed.Install{Target: &osseed.InstallTarget{ID: rootDrive}}

	got := hardwareOf(t, node).Seeds.Install
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("install is %+v with the target %+v, want the id %s alone", got, got.Target, rootDrive)
	}

	node.Handle("/os/1.0/system/storage", osapi.SystemStorage{State: osapi.SystemStorageState{Drives: []osapi.SystemStorageDrive{{ID: dataDrive}}}})

	_, err := incusos.ReadHardware(t.Context(), newTarget(t, false), modelOf(node), "node-1", nil)
	requireFails(t, err, "node node-1: GET /1.0/system/storage: IncusOS marks no drive as the boot drive")
}

func TestReadHardwareLeavesSecretsOut(t *testing.T) {
	node := plainNode(t)
	node.Handle("/os/1.0/system/network", osapi.SystemNetwork{Config: &osapi.SystemNetworkConfig{
		Proxy: &osapi.SystemNetworkProxy{Servers: map[string]osapi.SystemNetworkProxyServer{
			"closed": {Host: "proxy.test:3128", Username: "virga", Password: "secret-value-1"},
			"open":   {Host: "open.test:3128"},
		}},
		Interfaces: []osapi.SystemNetworkInterface{{Name: "uplink", Ethernet: &osapi.SystemNetworkEthernet{WakeOnLANPassword: "secret-value-2"}}},
		Bonds:      []osapi.SystemNetworkBond{{Name: "bond"}, {Name: "storage", Ethernet: &osapi.SystemNetworkEthernet{WakeOnLANPassword: "secret-value-3"}}},
		Wireguard: []osapi.SystemNetworkWireguard{{Name: "wg0", PrivateKey: "secret-value-4", Peers: []osapi.SystemNetworkWireguardPeer{
			{PublicKey: "public-1"},
			{PublicKey: "public-2", PresharedKey: "secret-value-5"},
		}}},
	}})
	node.Handle("/os/1.0/system/provider", osapi.SystemProvider{Config: osapi.SystemProviderConfig{Name: "images", Config: map[string]string{"token": "secret-value-6", "server_token": "secret-value-7", "update_ca": "ca"}}})
	node.Handle("/os/1.0/services/netbird", osapi.ServiceNetbird{Config: osapi.ServiceNetbirdConfig{SetupKey: "secret-value-8"}})
	node.Handle("/os/1.0/services/tailscale", osapi.ServiceTailscale{Config: osapi.ServiceTailscaleConfig{AuthKey: "secret-value-9"}})
	node.Handle("/os/1.0/services/ovn", osapi.ServiceOVN{Config: osapi.ServiceOVNConfig{TLSClientCertificate: "certificate", TLSClientKey: "secret-value-13"}})

	h := hardwareOf(t, node)
	requireNoSecret(t, h)
	requirePaths(t, "LeftOut", h.LeftOut,
		"network.proxy.servers.closed.password",
		"network.interfaces[0].ethernet.wakeonlan_password",
		"network.bonds[1].ethernet.wakeonlan_password",
		"network.wireguard[0].peers[1].preshared_key",
		"network.wireguard[0].private_key",
		"provider.config.server_token",
		"provider.config.token",
		"services.netbird.setup_key",
		"services.ovn.tls_client_key",
		"services.tailscale.auth_key",
	)

	network, services := h.Seeds.Network, h.Seeds.Services

	for what, got := range map[string][2]string{
		"the proxy's password":            {network.Proxy.Servers["closed"].Password, incusos.LeftOut},
		"the open proxy's password":       {network.Proxy.Servers["open"].Password, ""},
		"the proxy's username":            {network.Proxy.Servers["closed"].Username, "virga"},
		"the interface's wake-on-LAN":     {network.Interfaces[0].Ethernet.WakeOnLANPassword, incusos.LeftOut},
		"the bond's wake-on-LAN":          {network.Bonds[1].Ethernet.WakeOnLANPassword, incusos.LeftOut},
		"the private key":                 {network.Wireguard[0].PrivateKey, incusos.LeftOut},
		"the peer without a key's key":    {network.Wireguard[0].Peers[0].PresharedKey, ""},
		"the preshared key":               {network.Wireguard[0].Peers[1].PresharedKey, incusos.LeftOut},
		"the peer's public key":           {network.Wireguard[0].Peers[1].PublicKey, "public-2"},
		"the provider's token":            {h.Seeds.Provider.Config["token"], incusos.LeftOut},
		"the provider's server_token":     {h.Seeds.Provider.Config["server_token"], incusos.LeftOut},
		"the provider's update_ca":        {h.Seeds.Provider.Config["update_ca"], "ca"},
		"NetBird's setup key":             {services.Netbird.SetupKey, incusos.LeftOut},
		"Tailscale's auth key":            {services.Tailscale.AuthKey, incusos.LeftOut},
		"OVN's client key":                {services.OVN.TLSClientKey, incusos.LeftOut},
		"the certificate of OVN's client": {services.OVN.TLSClientCertificate, "certificate"},
	} {
		if got[0] != got[1] {
			t.Errorf("%s is %q, want %q", what, got[0], got[1])
		}
	}

	requirePaths(t, "the LeftOut of a node without a secret", hardwareOf(t, plainNode(t)).LeftOut)
}

func TestReadHardwareLeavesSecretsOutUnderAnyName(t *testing.T) {
	servers := map[string]osapi.SystemNetworkProxyServer{}
	for _, name := range []string{"*", "*.host", "*.password", "a.b"} {
		servers[name] = osapi.SystemNetworkProxyServer{Password: "secret-value-1"}
	}

	node := plainNode(t)
	node.Handle("/os/1.0/system/network", osapi.SystemNetwork{Config: &osapi.SystemNetworkConfig{Proxy: &osapi.SystemNetworkProxy{Servers: servers}}})
	node.Handle("/os/1.0/system/provider", osapi.SystemProvider{Config: osapi.SystemProviderConfig{Config: map[string]string{"*": "secret-value-2", "": "secret-value-3"}}})

	h := hardwareOf(t, node)
	requireNoSecret(t, h)
	requirePaths(t, "LeftOut", h.LeftOut,
		"network.proxy.servers.*.password",
		"network.proxy.servers.*.host.password",
		"network.proxy.servers.*.password.password",
		"network.proxy.servers.a.b.password",
		"provider.config.",
		"provider.config.*",
	)
}

func TestReadHardwareMarksUnknownProviderKeys(t *testing.T) {
	node := plainNode(t)
	node.Handle("/os/1.0/system/provider", osapi.SystemProvider{Config: osapi.SystemProviderConfig{Name: "images", Config: map[string]string{
		"server_url":  "https://images.test/os",
		"new_key":     "secret-value-9",
		"another_key": "",
	}}})

	h := hardwareOf(t, node)
	requireNoSecret(t, h)
	requirePaths(t, "LeftOut", h.LeftOut, "provider.config.new_key")

	want := map[string]string{"server_url": "https://images.test/os", "new_key": incusos.LeftOut, "another_key": ""}
	if !reflect.DeepEqual(h.Seeds.Provider.Config, want) {
		t.Fatalf("the provider's config is %v, want %v", h.Seeds.Provider.Config, want)
	}
}

func TestReadHardwareMarksURLsWithPasswords(t *testing.T) {
	for _, tc := range []struct {
		name, url string
		marked    bool
	}{
		{name: "a password", url: "https://user:secret-value-8@host", marked: true},
		{name: "a password and a path", url: "http://user:secret-value-8@host:8080/os", marked: true},
		{name: "a user and an empty password", url: "https://secret-value-8:@host", marked: true},
		{name: "a password that doesn't parse", url: "https://user:secret-value-8%@host", marked: true},
		{name: "a password with a slash", url: "https://user:secret-value-8/9@host", marked: true},
		{name: "no scheme", url: "user:secret-value-8@host:3128", marked: true},
		{name: "no scheme and another URL in the query", url: "user:secret-value-8@proxy:3128/?next=http://x", marked: true},
		{name: "no scheme and a password with one in it", url: "user:secret-value-8://9@proxy:3128", marked: true},
		{name: "a user alone", url: "https://secret-value-8@host", marked: true},
		{name: "a password with a colon and a slash", url: "user:12/34@proxy:3128", marked: true},
		{name: "a password and an IPv6 host", url: "user:secret-value-8@[::1]:3128", marked: true},
		{name: "an @ in a query", url: "https://host:8443/os?at=user:x@y", marked: true},
		{name: "no @", url: "https://host:8443/os?at=user:x"},
		{name: "a host and a port", url: "host:3128"},
		{name: "an IPv6 address", url: "fd00::1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := plainNode(t)
			node.Handle("/os/1.0/system/network", osapi.SystemNetwork{Config: &osapi.SystemNetworkConfig{
				Time:  &osapi.SystemNetworkTime{NTPServers: []string{"ntp.test", tc.url}},
				Proxy: &osapi.SystemNetworkProxy{Servers: map[string]osapi.SystemNetworkProxyServer{"all": {Host: tc.url}}},
			}})
			node.Handle("/os/1.0/system/provider", osapi.SystemProvider{Config: osapi.SystemProviderConfig{Name: "images", Config: map[string]string{"server_url": tc.url}}})
			node.Handle("/os/1.0/services/netbird", osapi.ServiceNetbird{Config: osapi.ServiceNetbirdConfig{ManagementURL: tc.url}})

			h := hardwareOf(t, node)

			want, paths := tc.url, []string(nil)
			if tc.marked {
				want, paths = incusos.LeftOut, []string{"network.time.ntp_servers[1]", "network.proxy.servers.all.host", "provider.config.server_url", "services.netbird.management_url"}

				requireNoSecret(t, h)
			}

			requirePaths(t, "LeftOut", h.LeftOut, paths...)

			got := []string{h.Seeds.Network.Time.NTPServers[1], h.Seeds.Network.Proxy.Servers["all"].Host, h.Seeds.Provider.Config["server_url"], h.Seeds.Services.Netbird.ManagementURL}
			if slices.ContainsFunc(got, func(url string) bool { return url != want }) || h.Seeds.Network.Time.NTPServers[0] != "ntp.test" {
				t.Fatalf("the URLs are %v, want each %s", got, want)
			}
		})
	}
}

func TestReadHardwareSkipsApplications(t *testing.T) {
	node := plainNode(t)
	node.Handle("/os/1.0/applications", []string{"/1.0/applications/gpu-support", "/1.0/applications/incus", "/1.0/applications/incus-linstor"})

	for _, tc := range []struct{ skip, want []string }{
		{skip: []string{"incus-linstor"}, want: []string{"gpu-support"}},
		{want: []string{"gpu-support", "incus-linstor"}},
	} {
		var got []string
		for _, a := range hardwareOf(t, node, tc.skip...).Seeds.Applications.Applications {
			got = append(got, a.Name)
		}

		requirePaths(t, fmt.Sprintf("with %v skipped, applications", tc.skip), got, tc.want...)
	}
}

func TestReadHardwareNamesWhatIsOutside(t *testing.T) {
	requirePaths(t, "a plain node's Outside", hardwareOf(t, plainNode(t)).Outside)

	node := plainNode(t)
	node.Handle("/os/1.0/system/logging", osapi.SystemLogging{Config: osapi.SystemLoggingConfig{
		JournalUpload: osapi.SystemLoggingJournalUpload{TLSClientKey: "secret-value-1"},
		Syslog:        osapi.SystemLoggingSyslog{Address: "10.0.0.1:514"},
	}})
	node.Handle("/os/1.0/system/kernel", osapi.SystemKernel{Config: osapi.SystemKernelConfig{
		BlacklistModules: []string{"nouveau", "nvidia"},
		PCI:              &osapi.SystemKernelConfigPCI{SRIOV: []osapi.SystemKernelConfigPCISRIOV{{PCIAddress: "0000:01:00.0", VFCount: 4}}},
	}})
	node.Handle("/os/1.0/system/security", osapi.SystemSecurity{Config: osapi.SystemSecurityConfig{
		CustomCACerts:          []string{"certificate"},
		EncryptionRecoveryKeys: []string{"secret-value-2"},
	}})
	node.Handle("/os/1.0/system/power", osapi.SystemPower{Config: osapi.SystemPowerConfig{CPU: &osapi.SystemPowerConfigCPU{ScalingGovernor: "powersave"}}})
	node.Handle("/os/1.0/system/fallback-listener", osapi.SystemFallbackListener{Config: osapi.SystemFallbackListenerConfig{Persistent: true, TrustedClientCertificates: []string{"certificate"}}})
	node.Handle("/os/1.0/system/storage", osapi.SystemStorage{
		Config: osapi.SystemStorageConfig{ScrubSchedule: "0 5 * * 1", TrimSchedule: "0 5 * * 2", Pools: []osapi.SystemStoragePool{{Name: "local"}}},
		State:  osapi.SystemStorageState{Drives: []osapi.SystemStorageDrive{{ID: rootDrive, Boot: true}}},
	})
	node.Handle("/os/1.0/services/ceph", osapi.ServiceCeph{Config: osapi.ServiceCephConfig{Clusters: map[string]osapi.ServiceCephCluster{
		"ceph": {Keyrings: map[string]osapi.ServiceCephKeyring{"admin": {Key: "secret-value-3"}}, ClientConfig: map[string]string{"log_file": "none"}},
	}}})
	node.Handle("/os/1.0/services/linstor", osapi.ServiceLinstor{Config: osapi.ServiceLinstorConfig{Enabled: true, TLSServerKey: "secret-value-4"}})

	others := []string{
		"services.ceph.clusters.ceph.keyrings.admin.key",
		"services.ceph.clusters.ceph.client_config.log_file",
		"logging.journal_upload.tls_client_key",
		"logging.syslog.address",
		"security.custom_ca_certs",
		"kernel.blacklist_modules",
		"kernel.pci.sriov[0].pci_address",
		"kernel.pci.sriov[0].vf_count",
		"power.cpu.scaling_governor",
		"fallback_listener.persistent",
		"storage.scrub_schedule",
		"storage.trim_schedule",
	}

	h := hardwareOf(t, node)
	requireNoSecret(t, h)
	requirePaths(t, "Outside", h.Outside, append([]string{"services.linstor.enabled", "services.linstor.tls_server_key"}, others...)...)

	// The module sets the service's enabled itself when it has its section.
	h = hardwareOf(t, node, "incus-linstor")
	requireNoSecret(t, h)
	requirePaths(t, "with incus-linstor skipped, Outside", h.Outside, append([]string{"services.linstor.tls_server_key"}, others...)...)
}

func TestReadHardwareKeepsBondMembersAsMACs(t *testing.T) {
	members := []string{"00:16:3e:00:00:01", "00:16:3e:00:00:02"}

	node := plainNode(t)
	node.Handle("/os/1.0/system/network", osapi.SystemNetwork{Config: &osapi.SystemNetworkConfig{
		Bonds: []osapi.SystemNetworkBond{{Name: "uplink", Mode: "802.3ad", Members: members}},
	}})

	h := hardwareOf(t, node)
	if len(h.Seeds.Network.Bonds) != 1 || !slices.Equal(h.Seeds.Network.Bonds[0].Members, members) {
		t.Fatalf("the bonds are %+v, want one of %v", h.Seeds.Network.Bonds, members)
	}
}

func TestReadHardwareErrorsQuoteNoAnswer(t *testing.T) {
	const network, update = "/1.0/system/network", "/1.0/system/update"

	secret := osapi.SystemNetwork{Config: &osapi.SystemNetworkConfig{Wireguard: []osapi.SystemNetworkWireguard{{Name: "wg0", PrivateKey: "secret-value-1"}}}}

	body := func(text string) fake.Raw {
		return fake.Raw(fmt.Sprintf("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s", len(text), text))
	}

	for _, tc := range []struct {
		name       string
		network    any
		update     any    // what the next request gets once the network answered
		status     int    // of the update, 200 for 0
		path, want string // the request that the error names, and its kind of failure
	}{
		{name: "a value that doesn't decode", network: map[string]any{"config": map[string]any{"dns": "secret-value-1", "wireguard": "secret-value-1"}}, path: network, want: "the answer doesn't decode"},
		{name: "a number that doesn't decode", network: map[string]any{"config": map[string]any{"wireguard": []any{map[string]any{"private_key": "secret-value-1", "port": json.Number("65536000000000000000000")}}}}, path: network, want: "the answer doesn't decode"},
		{name: "a list for the answer", network: []string{"secret-value-1"}, path: network, want: "the answer doesn't decode"},
		{name: "no configuration", network: map[string]any{"state": "secret-value-1"}, path: network, want: "the answer doesn't decode"},
		{name: "a body that isn't JSON", network: body("secret-value-1"), path: network, want: "the answer doesn't decode"},
		{name: "a body that breaks off", network: fake.Raw("HTTP/1.1 200 OK\r\nContent-Length: 900\r\n\r\n{\"metadata\": \"secret-value-1"), path: network, want: "no whole answer came back"},
		{name: "an answer that isn't HTTP", network: fake.Raw("secret-value-1\r\n\r\n"), path: network, want: "no route answered"},
		{name: "a refusal after an answer", network: secret, status: http.StatusInternalServerError, update: "secret-value-1 failed", path: update, want: "the answer has the HTTP status 500"},
		{name: "a refusal", network: fake.Raw("HTTP/1.1 403 secret-value-1\r\nContent-Length: 0\r\n\r\n"), path: network, want: "the answer has the HTTP status 403"},
		{name: "an error with the status of a success", network: body(`{"type": "error", "error": "secret-value-1"}`), path: network, want: "the node answered with an error"},
		{name: "no route after an answer", network: secret, status: http.StatusBadGateway, update: "secret-value-1 failed", path: update, want: "the answer has the HTTP status 502"},
		{name: "a broken answer after an answer", network: secret, update: body("secret-value-1"), path: update, want: "the answer doesn't decode"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := plainNode(t)
			node.Handle("/os"+network, tc.network)

			if tc.update != nil {
				node.HandleFunc("/os"+update, func(*http.Request) (int, any) { return max(tc.status, http.StatusOK), tc.update })
			}

			var printed strings.Builder

			r, err := engine.Start(engine.Options{StateDir: t.TempDir(), Out: io.MultiWriter(t.Output(), &printed), Target: newTarget(t, false), Modules: []module.Module{incusos.Module{}}})
			if err != nil {
				t.Fatalf("Start: %v", err)
			}

			h, failed := incusos.ReadHardware(t.Context(), r.Target(), modelOf(node), "node-1", nil)

			err = r.Close()
			if err != nil {
				t.Fatalf("Close: %v", err)
			}

			want := "node node-1: GET " + tc.path + ": " + tc.want
			if failed == nil || failed.Error() != want {
				t.Fatalf("ReadHardware's error is %v, want %s", failed, want)
			}

			if !reflect.DeepEqual(h, incusos.Hardware{}) {
				t.Fatalf("ReadHardware returned %+v beside its error, want nothing", h)
			}

			log, err := os.ReadFile(filepath.Join(r.Dir, "log"))
			if err != nil {
				t.Fatalf("the log: %v", err)
			}

			if !strings.Contains(string(log), "/os"+tc.path) {
				t.Fatalf("the log has no request for %s:\n%s", tc.path, log)
			}

			for _, part := range []string{"secret-value", "wireguard", "private_key", "6553600"} {
				if strings.Contains(string(log)+printed.String(), part) || strings.Contains(fmt.Sprintf("%+v", failed), part) {
					t.Fatalf("the log or the error has %s, a part of an answer:\n%s\n%v", part, log, failed)
				}
			}
		})
	}
}

func TestReadHardwareRefusesAKeyThatCanHoldASecret(t *testing.T) {
	const key = "http://user:secret-value-1@proxy.test"

	ceph := func(clusters map[string]osapi.ServiceCephCluster) osapi.ServiceCeph {
		return osapi.ServiceCeph{Config: osapi.ServiceCephConfig{Clusters: clusters}}
	}

	for path, tc := range map[string]struct {
		at     string
		answer any
	}{
		"network.proxy.servers": {"/system/network", osapi.SystemNetwork{Config: &osapi.SystemNetworkConfig{Proxy: &osapi.SystemNetworkProxy{
			Servers: map[string]osapi.SystemNetworkProxyServer{"open": {Host: "open.test:3128"}, key: {Host: "proxy.test:3128", Password: "secret-value-2"}},
		}}}},
		"provider.config":        {"/system/provider", osapi.SystemProvider{Config: osapi.SystemProviderConfig{Config: map[string]string{key: "on"}}}},
		"services.ceph.clusters": {"/services/ceph", ceph(map[string]osapi.ServiceCephCluster{key: {}})},
		"services.ceph.clusters.ceph.keyrings": {"/services/ceph", ceph(map[string]osapi.ServiceCephCluster{
			"ceph": {Keyrings: map[string]osapi.ServiceCephKeyring{key: {Key: "secret-value-2"}}},
		})},
		"services.ceph.clusters.ceph.client_config": {"/services/ceph", ceph(map[string]osapi.ServiceCephCluster{
			"ceph": {ClientConfig: map[string]string{key: ""}},
		})},
	} {
		node := plainNode(t)
		node.Handle("/os/1.0"+tc.at, tc.answer)

		h, err := incusos.ReadHardware(t.Context(), newTarget(t, false), modelOf(node), "node-1", nil)

		want := "node node-1: a key in " + path + " has an @, so it can hold a password, and Virga would write it down. Change that key on the node, and run this again"
		if err == nil || err.Error() != want {
			t.Errorf("ReadHardware's error is %v, want %s", err, want)
		}

		if !reflect.DeepEqual(h, incusos.Hardware{}) {
			t.Errorf("ReadHardware returned %+v beside its error on %s, want nothing", h, path)
		}
	}
}

func TestReadHardwareNamesANodeThatDoesNotAnswer(t *testing.T) {
	node := plainNode(t)
	c := modelOf(node)
	node.Stop()

	_, err := incusos.ReadHardware(t.Context(), newTarget(t, false), c, "node-1", nil)
	requireFails(t, err, "node node-1: GET /1.0/system/network: no route answered")
}

func TestReadHardwareEndsWithItsContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := incusos.ReadHardware(ctx, newTarget(t, false), modelOf(plainNode(t)), "node-1", nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("with its context cancelled, ReadHardware returned %v, want that", err)
	}
}

func TestLeftOutIn(t *testing.T) {
	h := topology.Hardware{
		Network: &osseed.Network{SystemNetworkConfig: osapi.SystemNetworkConfig{
			Time:      &osapi.SystemNetworkTime{NTPServers: []string{"ntp.test", incusos.LeftOut}},
			Wireguard: []osapi.SystemNetworkWireguard{{Name: "wg0", PrivateKey: "secret-value-1"}, {Name: "wg1", PrivateKey: incusos.LeftOut}},
		}},
		Provider: &osseed.Provider{SystemProviderConfig: osapi.SystemProviderConfig{Config: map[string]string{"server_url": "https://images.test", "token": incusos.LeftOut, "new_key": incusos.LeftOut}}},
	}

	requirePaths(t, "LeftOutIn", incusos.LeftOutIn(h), "network.time.ntp_servers[1]", "network.wireguard[1].private_key", "provider.config.new_key", "provider.config.token")
	requirePaths(t, "LeftOutIn of nothing", incusos.LeftOutIn(topology.Hardware{}))

	if h.Network.Wireguard[0].PrivateKey != "secret-value-1" {
		t.Fatalf("LeftOutIn changed the hardware to %+v", h.Network)
	}
}
