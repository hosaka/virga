package runtime_test

import (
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

	"hosaka.cc/virga/env"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/runtime"
	"hosaka.cc/virga/topology"
)

// answerAsCluster makes the fakes answer as the members of one cluster, node-1 first.
func answerAsCluster(nodes []*fake.Node) {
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

func TestForRemote(t *testing.T) {
	nodes := fake.NewCluster(t, 3)
	homeCert := fake.NewNode(t).Certificate()

	answerAsCluster(nodes)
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

	home, err := runtime.ForRemote(conf, "home")
	if err != nil {
		t.Fatalf("ForRemote(home): %v", err)
	}

	if home.Name != "home" || !slices.Equal(home.Entries, []string{"https://10.0.0.1:8443"}) || home.ClientCertificate != cert || home.ClientKey != key ||
		home.ServerCertificate != homeCert || home.Virtual || home.Insecure || len(home.Addresses) != 0 {
		t.Fatalf("ForRemote(home) = %+v, want the remote's address, its client certificate and its server's", home)
	}

	three, err := runtime.ForRemote(conf, "three")
	if err != nil {
		t.Fatalf("ForRemote(three): %v", err)
	}

	urls := []string{nodes[0].URL(), nodes[1].URL(), nodes[2].URL()}
	if !slices.Equal(three.Entries, urls) {
		t.Fatalf("ForRemote(three).Entries = %v, want %v", three.Entries, urls)
	}

	c, err := module.Observe(t.Context(), three, nil)
	if err != nil || len(c.Members) != 3 || !slices.Contains(nodes[1].Requests(), "GET /1.0/cluster/members?recursion=1") {
		t.Fatalf("Observe on three read the members %v, %v, want three from the second address", c, err)
	}

	remote := conf.Remotes["three"]
	remote.LastWorkingAddr = nodes[2].URL()
	conf.Remotes["three"] = remote

	three, err = runtime.ForRemote(conf, "three")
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
		target, err := runtime.ForRemote(conf, tc.remote)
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

func TestForEnv(t *testing.T) {
	cert, key := fake.ClientCertificate(t)
	e := &env.Env{
		Name:              "test",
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

	want := map[string]string{"node-1": "10.171.4.11:8443", "node-2": "10.171.4.12:8443", "node-3": "10.171.4.13:8443"}
	if !maps.Equal(target.Addresses, want) {
		t.Fatalf("ForEnv().Addresses = %v, want %v", target.Addresses, want)
	}
}
