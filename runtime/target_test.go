package runtime_test

import (
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/lxc/incus/v7/shared/api"
	"github.com/lxc/incus/v7/shared/cliconfig"
	incustls "github.com/lxc/incus/v7/shared/tls"

	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/runtime"
	"hosaka.cc/virga/topology"
)

// answerAsCluster makes the fakes answer as the members of one cluster, node-1 first.
func answerAsCluster(t *testing.T, nodes []*fake.Node) {
	t.Helper()

	fingerprint, err := incustls.CertFingerprintStr(nodes[0].Certificate())
	if err != nil {
		t.Fatalf("CertFingerprintStr: %v", err)
	}

	var members []api.ClusterMember

	for i, n := range nodes {
		members = append(members, api.ClusterMember{ServerName: fmt.Sprintf("node-%d", i+1), URL: n.URL(), Status: "Online"})
	}

	for i, n := range nodes {
		s := api.Server{}
		s.APIExtensions = []string{"clustering"}
		s.Environment.ServerClustered = true
		s.Environment.ServerName = fmt.Sprintf("node-%d", i+1)
		s.Environment.ServerVersion = "7.8"
		s.Environment.CertificateFingerprint = fingerprint

		n.Handle("/1.0", s)
		n.Handle("/1.0/cluster/members", members)
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()

	err := os.MkdirAll(filepath.Dir(path), 0o700)
	if err == nil {
		err = os.WriteFile(path, []byte(content), 0o600)
	}

	if err != nil {
		t.Fatalf("writing %s: %v", path, err)
	}
}

// addressed is the reference topology with an address on every node.
func addressed() *topology.Topology {
	top := topology.Reference()
	for i := range top.Nodes {
		top.Nodes[i].Address = fmt.Sprintf("10.0.0.1%d", i+1)
	}

	return top
}

// clientWithoutRemotes is an Incus client's configuration in a new directory, with files in it and no remote of its own.
func clientWithoutRemotes(t *testing.T, files map[string]string) (conf *cliconfig.Config, dir string) {
	t.Helper()

	dir = t.TempDir()

	write(t, filepath.Join(dir, "config.yml"), "remotes: {}\n")

	for name, content := range files {
		write(t, filepath.Join(dir, name), content)
	}

	t.Setenv("INCUS_GLOBAL_CONF", t.TempDir())

	conf, err := cliconfig.LoadConfig(filepath.Join(dir, "config.yml"))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}

	return conf, dir
}

func TestForTopology(t *testing.T) {
	cert, key := fake.ClientCertificate(t)
	conf, dir := clientWithoutRemotes(t, map[string]string{"client.crt": cert, "client.key": key})
	top := addressed()

	target, err := runtime.ForTopology(conf, "home", top)
	if err != nil {
		t.Fatalf("ForTopology(home): %v", err)
	}

	if target.Name != "home" || target.Topology != top || target.Virtual || !target.Insecure || len(target.Entries) != 0 || target.ServerCertificate != "" ||
		target.ClientCertificate != cert || target.ClientKey != key || target.ClientKeyFile != filepath.Join(dir, "client.key") ||
		target.Config != filepath.Join(dir, "config.yml") || target.Keeper == nil {
		t.Fatalf("ForTopology(home) = %+v, want the topology under that name, the client's certificate, key and configuration, a keeper and no server verified", target)
	}

	want := map[string]string{"node-1": "10.0.0.11:8443", "node-2": "10.0.0.12:8443", "node-3": "10.0.0.13:8443"}
	if !maps.Equal(target.Addresses, want) {
		t.Fatalf("ForTopology(home).Addresses = %v, want %v", target.Addresses, want)
	}

	formed := model.New()
	formed.Server = &model.Server{Fingerprint: "f00d"}

	for _, c := range []*model.Cluster{model.New(), formed} {
		if target.Identity(c) != "remote:home" {
			t.Fatalf("ForTopology(home).Identity() with the server %v = %q, want remote:home", c.Server, target.Identity(c))
		}
	}
}

func TestForTopologyRefuses(t *testing.T) {
	cert, key := fake.ClientCertificate(t)
	withCertificate := map[string]string{"client.crt": cert, "client.key": key}

	cases := []struct {
		name  string
		files map[string]string
		top   *topology.Topology
		want  string
	}{
		{"home", withCertificate, topology.Reference(), "the nodes of the topology reference have no address. Give each node its address there"},
		{"local", withCertificate, addressed(), "local"},
		{"images", withCertificate, addressed(), "images"},
		{"", withCertificate, addressed(), "can't name a cluster's remote"},
		{"a:b", withCertificate, addressed(), "can't name a cluster's remote"},
		{"a=b", withCertificate, addressed(), "can't name a cluster's remote"},
		{"a/b", withCertificate, addressed(), "can't name a cluster's remote"},
		{"home", nil, addressed(), "incus remote generate-certificate"},
	}

	for _, tc := range cases {
		conf, _ := clientWithoutRemotes(t, tc.files)

		target, err := runtime.ForTopology(conf, tc.name, tc.top)
		if target != nil || !errors.Is(err, runtime.ErrRefused) || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("ForTopology(%q) = %+v, %v, want ErrRefused with %q", tc.name, target, err, tc.want)
		}
	}
}

func TestForRemote(t *testing.T) {
	nodes := fake.NewCluster(t, 3)
	homeCert := fake.NewNode(t).Certificate()

	answerAsCluster(t, nodes)
	nodes[0].Stop()

	dir := t.TempDir()
	cert, key := fake.ClientCertificate(t)

	write(t, filepath.Join(dir, "client.crt"), cert)
	write(t, filepath.Join(dir, "client.key"), key)
	write(t, filepath.Join(dir, "servercerts", "home.crt"), homeCert)
	write(t, filepath.Join(dir, "servercerts", "three.crt"), nodes[0].Certificate())
	write(t, filepath.Join(dir, "config.yml"), `remotes:
  home:
    addr: https://10.0.0.1:8443
  three:
    addr: `+nodes[0].URL()+","+nodes[1].URL()+","+nodes[2].URL()+`
  mixed:
    addr: https://10.0.0.1:8443,unix://
  sock:
    addr: unix://
  sso:
    addr: https://10.0.0.2:8443
    auth_type: oidc
  images:
    addr: https://images.example.org
    protocol: simplestreams
    public: true
`)

	t.Setenv("INCUS_GLOBAL_CONF", t.TempDir())

	conf, err := cliconfig.LoadConfig(filepath.Join(dir, "config.yml"))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}

	home, err := runtime.ForRemote(conf, "home", topology.Reference())
	if err != nil {
		t.Fatalf("ForRemote(home): %v", err)
	}

	if home.Name != "home" || !slices.Equal(home.Entries, []string{"https://10.0.0.1:8443"}) || home.ClientCertificate != cert || home.ClientKey != key ||
		home.ServerCertificate != homeCert || home.Virtual || home.Insecure || len(home.Addresses) != 0 || home.Topology != nil {
		t.Fatalf("ForRemote(home) = %+v, want the remote's address, its client certificate and its server's, and not the reference topology", home)
	}

	top := addressed()

	home, err = runtime.ForRemote(conf, "home", top)
	if err != nil || home.Topology != top || len(home.Addresses) != 0 || home.Insecure || home.ServerCertificate != homeCert {
		t.Fatalf("ForRemote(home) with a topology of addressed nodes = %+v, %v, want the topology, no addresses and its server's certificate pinned", home, err)
	}

	three, err := runtime.ForRemote(conf, "three", topology.Reference())
	if err != nil {
		t.Fatalf("ForRemote(three): %v", err)
	}

	urls := []string{nodes[0].URL(), nodes[1].URL(), nodes[2].URL()}
	if !slices.Equal(three.Entries, urls) {
		t.Fatalf("ForRemote(three).Entries = %v, want %v", three.Entries, urls)
	}

	c, err := module.Observe(t.Context(), three, nil)
	asked := slices.ContainsFunc(nodes[1:], func(n *fake.Node) bool { return slices.Contains(n.Requests(), "GET /1.0/cluster/members?recursion=1") })
	if err != nil || len(c.Members) != 3 || !asked {
		t.Fatalf("Observe on three read the members %v, %v, want three from the second or third address", c, err)
	}

	remote := conf.Remotes["three"]
	remote.LastWorkingAddr = nodes[2].URL()
	conf.Remotes["three"] = remote

	three, err = runtime.ForRemote(conf, "three", topology.Reference())
	if err != nil || !slices.Equal(three.Entries, []string{urls[2], urls[0], urls[1]}) {
		t.Fatalf("ForRemote(three) with the third address last working = %v, %v, want it first", three, err)
	}

	refused := []struct {
		remote string
		want   []string
	}{
		{"mixed", []string{"mixed", "https"}},
		{"nope", []string{"nope", "incus remote list"}},
		{"sock", []string{"sock", "https"}},
		{"sso", []string{"sso", "certificate"}},
		{"images", []string{"images"}},
	}

	for _, tc := range refused {
		target, err := runtime.ForRemote(conf, tc.remote, topology.Reference())
		if err == nil || target != nil {
			t.Fatalf("ForRemote(%s) = %+v, want it refused", tc.remote, target)
		}

		for _, want := range tc.want {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("ForRemote(%s) = %v, want %q in it", tc.remote, err, want)
			}
		}
	}
}

func TestForRemoteKeepsInFiles(t *testing.T) {
	dir := t.TempDir()
	cert, key := fake.ClientCertificate(t)

	write(t, filepath.Join(dir, "client.crt"), cert)
	write(t, filepath.Join(dir, "client.key"), key)
	write(t, filepath.Join(dir, "config.yml"), "remotes:\n  home:\n    addr: https://10.0.0.1:8443\n")

	t.Setenv("INCUS_GLOBAL_CONF", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())

	conf, err := cliconfig.LoadConfig(filepath.Join(dir, "config.yml"))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}

	home, err := runtime.ForRemote(conf, "home", topology.Reference())
	if err != nil || home.ID != "" || home.Keeper == nil {
		t.Fatalf("ForRemote(home) = %+v, %v, want a keeper and no ID", home, err)
	}

	err = home.Keeper.Save(t.Context(), "f1", "incusos", []byte("{}"))
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	_, err = os.Stat(filepath.Join(os.Getenv("XDG_STATE_HOME"), "virga", "clusters", "f1", "incusos.json"))
	if err != nil {
		t.Fatalf("the kept document isn't in the state directory: %v", err)
	}
}

func TestForRemoteNamesItsConfig(t *testing.T) {
	dir := t.TempDir()
	cert, key := fake.ClientCertificate(t)
	labCert, labKey := fake.ClientCertificate(t)

	write(t, filepath.Join(dir, "client.crt"), cert)
	write(t, filepath.Join(dir, "client.key"), key)
	write(t, filepath.Join(dir, "clientcerts", "lab.crt"), labCert)
	write(t, filepath.Join(dir, "clientcerts", "lab.key"), labKey)
	write(t, filepath.Join(dir, "config.yml"), "remotes:\n  home:\n    addr: https://10.0.0.1:8443\n  lab:\n    addr: https://10.0.0.2:8443\n  held:\n    addr: https://10.0.0.3:8443\n")

	t.Setenv("INCUS_GLOBAL_CONF", t.TempDir())

	conf, err := cliconfig.LoadConfig(filepath.Join(dir, "config.yml"))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}

	held := conf.Remotes["held"]
	held.TLS = &cliconfig.RemoteTLS{Certificate: cert, Key: key}
	conf.Remotes["held"] = held

	for remote, want := range map[string]string{"home": filepath.Join(dir, "client.key"), "lab": filepath.Join(dir, "clientcerts", "lab.key"), "held": ""} {
		target, err := runtime.ForRemote(conf, remote, topology.Reference())
		if err != nil {
			t.Fatalf("ForRemote(%s): %v", remote, err)
		}

		if target.Config != filepath.Join(dir, "config.yml") || target.ClientKeyFile != want {
			t.Fatalf("ForRemote(%s) has the configuration %s and the key file %q, want %s and %q", remote, target.Config, target.ClientKeyFile, filepath.Join(dir, "config.yml"), want)
		}
	}
}

func TestForEnv(t *testing.T) {
	cert, key := fake.ClientCertificate(t)
	e := &env.Env{
		Name:              "test",
		ID:                "1a2b3c4d",
		Topology:          topology.Reference(),
		Subnet:            netip.MustParsePrefix("10.171.4.0/24"),
		ClientCertificate: []byte(cert),
		ClientKey:         []byte(key),
	}

	target := runtime.ForEnv(e)

	if target.Name != "test" || target.Topology != e.Topology || !target.Virtual || !target.Insecure || len(target.Entries) != 0 ||
		target.ClientCertificate != cert || target.ClientKey != key || target.ServerCertificate != "" {
		t.Fatalf("ForEnv() = %+v, want the environment's name, topology and certificate, virtual and insecure", target)
	}

	if target.ID != "env:test:1a2b3c4d" || target.Keeper == nil {
		t.Fatalf("ForEnv() has the ID %q and the keeper %v, want env:test:1a2b3c4d and the environment's", target.ID, target.Keeper)
	}

	want := map[string]string{"node-1": "10.171.4.11:8443", "node-2": "10.171.4.12:8443", "node-3": "10.171.4.13:8443"}
	if !maps.Equal(target.Addresses, want) {
		t.Fatalf("ForEnv().Addresses = %v, want %v", target.Addresses, want)
	}
}
