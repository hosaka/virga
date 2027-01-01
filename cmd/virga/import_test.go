package main

import (
	"bytes"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	osapi "github.com/lxc/incus-os/incus-osd/api"
	"github.com/lxc/incus/v7/shared/api"
	incustls "github.com/lxc/incus/v7/shared/tls"

	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/topology"
)

// secret is in every secret value of the fake cluster.
const secret = "secret-value"

// importable is the cluster behind the remote virga: three members on IncusOS with the pool data on a drive each, OVN and secrets. Its Incus also has the keys in config. The working directory is a new one with a .gitignore, and the state is the test's own.
func importable(t *testing.T, config map[string]string) []*fake.Node {
	t.Helper()

	nodes := fake.NewCluster(t, 3)
	nodes[0].AsRemote(t)

	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	// A git hook sets these, and with them git would work on the developer's repository.
	for _, name := range []string{"GIT_DIR", "GIT_INDEX_FILE"} {
		t.Setenv(name, "") // restores the value after the test

		err := os.Unsetenv(name)
		if err != nil {
			t.Fatal(err)
		}
	}

	fingerprint, err := incustls.CertFingerprintStr(nodes[0].Certificate())
	if err != nil {
		t.Fatal(err)
	}

	members := make([]api.ClusterMember, len(nodes))
	for i, n := range nodes {
		members[i] = api.ClusterMember{ServerName: fmt.Sprintf("node-%d", i+1), URL: n.URL(), Status: "Online"}
	}

	for i, n := range nodes {
		serveIncus(n, members[i].ServerName, fingerprint, config)
		n.Handle("/1.0/cluster/members", members)
		serveIncusOS(n, members[i].ServerName)
	}

	t.Chdir(t.TempDir())

	err = os.WriteFile(".gitignore", []byte("dist/\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	return nodes
}

func serveIncus(n *fake.Node, name, fingerprint string, config map[string]string) {
	s := api.Server{}
	s.APIExtensions = []string{"clustering", "container_full", "instance_all_projects", "instances", "network", "network_state", "networks_all_projects", "storage", "storage_volumes_all_projects"}
	s.Auth = "trusted"
	s.Config = map[string]string{"network.ovn.northbound_connection": "tcp:10.171.2.101:6641", "network.ovn.client_key": secret + "-1"}
	maps.Copy(s.Config, config)
	s.Environment.ServerClustered = true
	s.Environment.ServerName = name
	s.Environment.CertificateFingerprint = fingerprint

	// The Observe of the ovn module runs commands in it.
	central := api.InstanceFull{
		Instance: api.Instance{Project: "default", Name: "ovn-1", Location: "node-1", Status: "Running", ExpandedDevices: map[string]map[string]string{"eth0": {"type": "nic", "network": "apps"}}},
		State:    &api.InstanceState{Network: map[string]api.InstanceStateNetwork{"eth0": {Addresses: []api.InstanceStateNetworkAddress{{Address: "10.171.2.101", Scope: "global"}}}}},
	}

	data := api.StoragePool{Name: "data", Driver: "zfs", Status: "Created", StoragePoolPut: api.StoragePoolPut{Config: map[string]string{"source": "data/incus"}}}

	n.Handle("/1.0", s)
	n.Handle("/1.0/certificates", []api.Certificate{})
	n.Handle("/1.0/instances", []api.InstanceFull{central})
	uplink := api.Network{Name: "uplink", Type: "physical", Managed: true, Status: "Created"}
	n.Handle("/1.0/networks", []api.Network{uplink})

	// Incus gives a network's parent with a target alone, and this one is the same on every member.
	uplink.Config = map[string]string{"parent": "br0"}
	n.Handle("/1.0/networks/uplink", uplink)
	n.HandleFunc("/1.0/storage-pools", func(r *http.Request) (int, any) {
		if r.URL.Query().Get("recursion") == "1" {
			return http.StatusOK, []api.StoragePool{data}
		}

		return http.StatusOK, []string{"/1.0/storage-pools/data"}
	})
	n.Handle("/1.0/storage-pools/data", data)
	n.Handle("/1.0/storage-pools/data/volumes", []api.StorageVolume{})
}

func serveIncusOS(n *fake.Node, name string) {
	const byID = "/dev/disk/by-id/"

	for path, metadata := range map[string]any{
		"":        map[string]any{"environment": map[string]any{"os_version": "202612252003", "system_is_ready": true, "uptime": 300}},
		"/system": []string{},
		"/system/network": osapi.SystemNetwork{Config: &osapi.SystemNetworkConfig{
			DNS:       &osapi.SystemNetworkDNS{Hostname: name, Domain: "home.test"},
			Wireguard: []osapi.SystemNetworkWireguard{{Name: "wg0", Port: 51820, PrivateKey: secret + "-2"}},
		}},
		"/system/update": osapi.SystemUpdate{Config: osapi.SystemUpdateConfig{Channel: "stable", CheckFrequency: "6h"}},
		"/system/provider": osapi.SystemProvider{Config: osapi.SystemProviderConfig{Name: "images", Config: map[string]string{
			"server_url": "https://virga:" + secret + "-3@images.test", "server_token": secret + "-4", "new_key": secret + "-5",
		}}},
		"/system/logging": osapi.SystemLogging{Config: osapi.SystemLoggingConfig{
			Syslog:        osapi.SystemLoggingSyslog{Address: secret + "-6"},
			JournalUpload: osapi.SystemLoggingJournalUpload{TLSClientKey: secret + "-7"},
		}},
		"/system/kernel":            osapi.SystemKernel{},
		"/system/power":             osapi.SystemPower{},
		"/system/fallback-listener": osapi.SystemFallbackListener{},
		"/system/security": osapi.SystemSecurity{
			Config: osapi.SystemSecurityConfig{EncryptionRecoveryKeys: []string{secret + "-8"}},
			State:  osapi.SystemSecurityState{PoolRecoveryKeys: map[string]string{"local": secret + "-9"}},
		},
		"/system/storage": osapi.SystemStorage{
			Config: osapi.SystemStorageConfig{Pools: []osapi.SystemStoragePool{
				{Name: "local", Type: "zfs-raid0", Devices: []string{byID + "root-" + name}},
				{Name: "data", Type: "zfs-raid0", Devices: []string{byID + "data-" + name}},
			}},
			State: osapi.SystemStorageState{Drives: []osapi.SystemStorageDrive{
				{ID: byID + "root-" + name, Boot: true, MemberPool: "local"},
				{ID: byID + "data-" + name, MemberPool: "data"},
			}},
		},
		"/applications":       []string{"/1.0/applications/incus"},
		"/applications/incus": osapi.Application{State: osapi.ApplicationState{Version: "202612252003"}},
		"/services":           []string{"/1.0/services/ovn", "/1.0/services/tailscale"},
		"/services/ovn":       osapi.ServiceOVN{Config: osapi.ServiceOVNConfig{TLSClientKey: secret + "-10"}},
		"/services/tailscale": osapi.ServiceTailscale{Config: osapi.ServiceTailscaleConfig{AuthKey: secret + "-11"}},
	} {
		n.Handle("/os/1.0"+path, metadata)
	}
}

// initCluster runs virga init --cluster virga with args as the virga command does, on this source code.
func initCluster(t *testing.T, args ...string) (int, string, string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	c := everyModule()
	c.Import = importTopology

	code := cli.Run(t.Context(), c, append([]string{"init", "--cluster", "virga", "--virga", source}, args...), &stdout, &stderr)

	return code, stdout.String(), stderr.String()
}

// source is the directory of Virga's source code, from before a test changes the working directory.
var source = func() string {
	dir, err := filepath.Abs("../..")
	if err != nil {
		panic(err)
	}

	return dir
}()

// requireNoSecret fails the test when a file under dir or one of the texts has a part of a secret value.
func requireNoSecret(t *testing.T, dir string, texts ...string) {
	t.Helper()

	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}

		content, err := os.ReadFile(path)
		if bytes.Contains(content, []byte(secret)) {
			t.Errorf("%s has a secret", path)
		}

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, text := range texts {
		if strings.Contains(text, secret) {
			t.Errorf("a secret was printed:\n%s", text)
		}
	}
}

// requireUntouched fails the test unless the working directory is as importable made it, and no secret is in Virga's state or in the texts.
func requireUntouched(t *testing.T, texts ...string) {
	t.Helper()

	entries, err := os.ReadDir(".")
	if err != nil || len(entries) != 1 {
		t.Errorf("the working directory has %v, %v, want .gitignore alone", entries, err)
	}

	ignored, err := os.ReadFile(".gitignore")
	if err != nil || string(ignored) != "dist/\n" {
		t.Errorf(".gitignore = %q, %v, want it unchanged", ignored, err)
	}

	requireNoSecret(t, os.Getenv("XDG_STATE_HOME"), texts...)
}

func git(t *testing.T, args ...string) {
	t.Helper()

	out, err := exec.CommandContext(t.Context(), "git", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// TestInitFromACluster needs the network as TestInit of the package adapter does.
func TestInitFromACluster(t *testing.T) {
	nodes := importable(t, nil)

	const code = "resource \"incus_storage_pool\" \"data\" {\n  target = \"node-2\"\n}\n"

	err := os.WriteFile("main.tf", []byte(code), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	git(t, "init", "-q")
	git(t, "add", "main.tf")

	exit, stdout, stderr := initCluster(t)
	if exit != 0 {
		t.Fatalf("init --cluster = %d, %q, %q", exit, stdout, stderr)
	}

	requireNoSecret(t, ".", stdout, stderr)
	requireNoSecret(t, os.Getenv("XDG_STATE_HOME"))

	document, err := os.ReadFile("virga/topology.yaml")
	if err != nil {
		t.Fatal(err)
	}

	top, err := topology.Parse(document)
	if err != nil {
		t.Fatalf("Parse(topology.yaml) = %v, of\n%s", err, document)
	}

	if top.Name != "virga" || top.Domain != "home.test" || len(top.Nodes) != 3 || !bytes.HasPrefix(document, []byte("# The cluster: ")) {
		t.Errorf("topology.yaml is\n%s\nwant the comment, the name of the remote, the domain and the three nodes", document)
	}

	section, err := cluster.SettingsOf(top)
	if err != nil || !slices.Equal(section.Networks, []cluster.NetworkSettings{{Name: "uplink", Parent: "br0"}}) {
		t.Errorf("SettingsOf(topology.yaml) = %+v, %v, want the network uplink with the parent br0", section, err)
	}

	for i, n := range top.Nodes {
		drives := []topology.Drive{{Name: "data", ID: "data-" + n.Name}}
		if n.Name != fmt.Sprintf("node-%d", i+1) || n.Address != nodes[i].Addr() || !slices.Equal(n.Drives, drives) || n.Hardware.Install.Target.ID != "root-"+n.Name {
			t.Errorf("node %d is %+v, want the member with its address and its drives", i, n)
		}
	}

	setup, err := os.ReadFile("virga/main.go")
	if err != nil || !strings.Contains(string(setup), "cluster.Module{}, ovn.Module{}}") {
		t.Errorf("main.go is\n%s\n%v, want the module ovn loaded", setup, err)
	}

	for _, want := range []string{
		"created virga/ with the topology virga and one test. The topology has 3 nodes\n",
		"  node-1: network.wireguard[0].private_key\n",
		"  node-3: provider.config.new_key\n",
		"bootstrap creates the pool data on a virtual copy",
		"incus_storage_pool resource in main.tf\n",
		"the members run IncusOS 202612252003. ",
		"  every node: logging.syslog.address\n",
		"placement file: main.tf:2\n",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("the output is\n%s\nwant %q", stdout, want)
		}
	}

	if !strings.HasSuffix(stdout, "\nnext: virga status --cluster virga compares the topology with the cluster, and virga test builds a virtual copy\n") {
		t.Errorf("the output ends with %q, want the next steps", stdout[max(0, len(stdout)-200):])
	}

	for i, n := range nodes {
		for _, request := range n.Requests() {
			if !strings.HasPrefix(request, "GET ") {
				t.Errorf("node-%d got %s, want GET requests alone", i+1, request)
			}
		}
	}
}

func TestInitRefusesAClusterThatNoTopologyDescribes(t *testing.T) {
	nodes := importable(t, nil)
	members := []api.ClusterMember{
		{ServerName: "node-1", URL: nodes[0].URL(), Status: "Online"},
		{ServerName: "node-2", URL: nodes[1].URL(), Status: "Evacuated"},
		{ServerName: "node-3", URL: nodes[2].URL(), Status: "Online"},
	}

	for _, n := range nodes {
		n.Handle("/1.0/cluster/members", members)
		n.Handle("/1.0/storage-pools/data", api.StoragePool{Name: "data", Driver: "zfs", Status: "Created", StoragePoolPut: api.StoragePoolPut{Config: map[string]string{"source": "tank/incus"}}})
	}

	code, stdout, stderr := initCluster(t)
	lines := strings.Split(stderr, "\n")

	if code != 2 || stdout != "" || len(lines) < 5 || lines[0] != "Error: the topology can't describe this cluster:" ||
		!strings.HasPrefix(lines[1], "node-2 is Evacuated, ") || !strings.HasPrefix(lines[2], "pool data has the source tank/incus on node-1. ") {
		t.Errorf("init of a cluster that no topology describes = %d, %q and\n%s\nwant 2 with each reason on a line", code, stdout, stderr)
	}

	requireUntouched(t, stderr)
}

func TestInitFailsOnANodeThatIsNotRead(t *testing.T) {
	nodes := importable(t, nil)
	nodes[1].HandleFunc("/os/1.0/system/kernel", func(*http.Request) (int, any) {
		return http.StatusInternalServerError, "the kernel has " + secret + "-12"
	})

	code, stdout, stderr := initCluster(t)
	if code != 1 || stdout != "" || !strings.HasPrefix(stderr, "Error: node node-2: ") {
		t.Errorf("init with a node that isn't read = %d, %q, %q, want 1 and the node", code, stdout, stderr)
	}

	_, path, _ := strings.Cut(strings.TrimSpace(stderr), "\nlog: ")

	log, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(log), "/os/1.0/system/kernel 500 ") {
		t.Errorf("the log at %s is %q, %v, want the request that failed", path, log, err)
	}

	requireUntouched(t, stderr)
}

func TestInitFailsOnAControllerThatDoesNotAnswer(t *testing.T) {
	importable(t, map[string]string{"storage.linstor.controller_connection": "http://127.0.0.1:1"})

	code, stdout, stderr := initCluster(t)
	if code != 1 || stdout != "" || !strings.Contains(stderr, "controller") {
		t.Errorf("init with a controller that doesn't answer = %d, %q, %q, want 1 and the controller", code, stdout, stderr)
	}

	requireUntouched(t, stderr)
}

func TestInitFailsOnAClusterThatDoesNotAnswer(t *testing.T) {
	for _, n := range importable(t, nil) {
		n.Stop()
	}

	code, stdout, stderr := initCluster(t)
	if code != 1 || stdout != "" || !strings.HasPrefix(stderr, "Error: ") {
		t.Errorf("init of a cluster that doesn't answer = %d, %q, %q, want 1", code, stdout, stderr)
	}

	requireUntouched(t, stderr)
}

func TestInitFromAClusterRemovesWhatItWroteWhenTidyFails(t *testing.T) {
	importable(t, nil)

	bin := t.TempDir()

	err := os.WriteFile(filepath.Join(bin, "go"), []byte("#!/bin/sh\nexit 1\n"), 0o700)
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", bin+string(filepath.ListSeparator)+os.Getenv("PATH"))

	code, stdout, stderr := initCluster(t)
	if code != 1 || stdout != "" || !strings.HasPrefix(stderr, "Error: go mod tidy: ") {
		t.Errorf("init whose go mod tidy fails = %d, %q, %q, want 1", code, stdout, stderr)
	}

	requireUntouched(t, stderr)
}

func TestInitRefusesAVirgaDirectoryBeforeAnyRequest(t *testing.T) {
	nodes := importable(t, nil)

	err := os.Mkdir("virga", 0o700)
	if err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := initCluster(t)
	if code != 2 || stdout != "" || !strings.Contains(stderr, "/virga exists already") {
		t.Errorf("init beside a virga/ = %d, %q, %q, want 2", code, stdout, stderr)
	}

	for i, n := range nodes {
		if len(n.Requests()) > 0 {
			t.Errorf("node-%d got %q, want no request", i+1, n.Requests())
		}
	}
}
