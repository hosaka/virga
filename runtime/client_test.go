package runtime_test

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/lxc/incus/v7/shared/api"
	"github.com/lxc/incus/v7/shared/cliconfig"
	incustls "github.com/lxc/incus/v7/shared/tls"

	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/runtime"
	"hosaka.cc/virga/topology"
)

// loadClientConfig loads the configuration in dir as an incus run with ClientEnv(dir) does.
func loadClientConfig(t *testing.T, dir string) *cliconfig.Config {
	t.Helper()

	t.Setenv("INCUS_GLOBAL_CONF", filepath.Join(dir, "global"))
	t.Setenv("INCUS_REMOTE", "")

	conf, err := cliconfig.LoadConfig(filepath.Join(dir, "config.yml"))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}

	return conf
}

func TestClientConfigOfAnEnvironment(t *testing.T) {
	node := fake.NewNode(t)
	cert, key := fake.ClientCertificate(t)

	s := api.Server{}
	s.Auth = "trusted"
	s.Environment.Certificate = node.Certificate()
	node.Handle("/1.0", s)

	target := &module.Target{Name: "lab", Addresses: map[string]string{"node-1": node.Addr()}, ClientCertificate: cert, ClientKey: key, Insecure: true}
	c := model.New()
	c.Server = &model.Server{Address: node.Addr()}
	c.Members = map[string]model.Member{
		"node-0": {Address: "10.0.0.10:8443", Status: model.Online},
		"node-1": {Address: node.Addr(), Status: model.Online},
		"node-2": {Address: "10.0.0.12:8443", Status: model.Offline},
		"node-3": {Address: "10.0.0.13:8443", Status: model.Online},
	}

	dir, remote, err := runtime.ClientConfig(t.Context(), target, c)
	if err != nil {
		t.Fatalf("ClientConfig: %v", err)
	}

	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	conf := loadClientConfig(t, dir)

	// The server that answered first, then the other members online.
	addrs := []string{node.URL(), "https://10.0.0.10:8443", "https://10.0.0.13:8443"}

	if remote != "lab" || conf.DefaultRemote != "lab" || !slices.Equal(slices.Sorted(maps.Keys(conf.Remotes)), []string{"images", "lab", "local"}) ||
		!slices.Equal(conf.Remotes["lab"].Addrs, addrs) {
		t.Fatalf("ClientConfig gave the remote %s and the configuration %+v, want lab at %v as its default, beside images and the static local", remote, conf, addrs)
	}

	server, err := os.ReadFile(filepath.Join(dir, "servercerts", "lab.crt"))
	if err != nil || string(server) != node.Certificate() {
		t.Fatalf("servercerts/lab.crt = %q, %v, want the node's certificate", server, err)
	}

	info, err := os.Lstat(filepath.Join(dir, "client.key"))
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		t.Fatalf("client.key is %v, %v, want a file of mode 0600", info, err)
	}

	info, err = os.Stat(dir)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("the configuration's directory is %v, %v, want mode 0700", info, err)
	}

	// The configuration reaches the node as incus does, with the environment's client certificate.
	before := len(node.Requests())
	_, err = conf.GetInstanceServer("lab")

	fingerprint, _ := incustls.CertFingerprintStr(cert)
	if err != nil || len(node.Requests()) == before || node.Peer() != fingerprint {
		t.Fatalf("GetInstanceServer(lab) = %v, the node saw %v from %s, want it reached with the client certificate %s", err, node.Requests()[before:], node.Peer(), fingerprint)
	}
}

func TestClientConfigListsTheImageServer(t *testing.T) {
	target := &module.Target{Name: "home", Entries: []string{"https://10.0.0.1:8443"}}

	dir, _, err := runtime.ClientConfig(t.Context(), target, model.New())
	if err != nil {
		t.Fatalf("ClientConfig: %v", err)
	}

	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	conf := loadClientConfig(t, dir)
	images := conf.Remotes["images"]

	if !slices.Equal(images.Addrs, []string{"https://images.linuxcontainers.org"}) || images.Protocol != "simplestreams" || !images.Public || conf.DefaultRemote != "home" {
		t.Fatalf("the configuration has images %+v and the default remote %s, want the public image server and home", images, conf.DefaultRemote)
	}
}

func TestClientConfigOfARealCluster(t *testing.T) {
	nodes := fake.NewCluster(t, 2)
	cert, key := fake.ClientCertificate(t)

	keyFile := filepath.Join(t.TempDir(), "client.key")
	write(t, keyFile, key)

	target := &module.Target{
		Name:              "home",
		Entries:           []string{nodes[1].URL(), nodes[0].URL()},
		ClientCertificate: cert,
		ClientKey:         key,
		ClientKeyFile:     keyFile,
		ServerCertificate: nodes[0].Certificate(),
	}

	dir, _, err := runtime.ClientConfig(t.Context(), target, model.New())
	if err != nil {
		t.Fatalf("ClientConfig: %v", err)
	}

	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	conf := loadClientConfig(t, dir)

	if conf.DefaultRemote != "home" || !slices.Equal(conf.Remotes["home"].Addrs, target.Entries) {
		t.Fatalf("the configuration is %+v, want home at %v as its default", conf, target.Entries)
	}

	server, err := os.ReadFile(filepath.Join(dir, "servercerts", "home.crt"))
	if err != nil || string(server) != target.ServerCertificate {
		t.Fatalf("servercerts/home.crt = %q, %v, want the pinned certificate", server, err)
	}

	seen := slices.Concat(nodes[0].Requests(), nodes[1].Requests())
	if len(seen) != 0 {
		t.Fatalf("the cluster saw %v, want nothing", seen)
	}

	link, err := os.Readlink(filepath.Join(dir, "client.key"))
	if err != nil || link != keyFile {
		t.Fatalf("client.key links to %q, %v, want %s", link, err, keyFile)
	}

	err = os.RemoveAll(dir)
	if err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}

	kept, err := os.ReadFile(keyFile)
	if err != nil || string(kept) != key {
		t.Fatalf("the remote's key after the directory went is %q, %v, want it as it was", kept, err)
	}
}

func TestClientConfigOfAPasswordProtectedKey(t *testing.T) {
	dir := t.TempDir()
	cert, key := fake.ClientCertificate(t)

	write(t, filepath.Join(dir, "client.crt"), cert)
	write(t, filepath.Join(dir, "client.key"), fake.PasswordKey(t, key, "secret"))
	write(t, filepath.Join(dir, "config.yml"), "remotes:\n  home:\n    addr: https://10.0.0.1:8443\n")

	t.Setenv("INCUS_GLOBAL_CONF", t.TempDir())

	conf, err := cliconfig.LoadConfig(filepath.Join(dir, "config.yml"))
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}

	conf.PromptPassword = func(string) (string, error) { return "secret", nil }

	target, err := runtime.ForRemote(conf, "home", topology.Reference())
	if err != nil || target.ClientKeyFile != "" {
		t.Fatalf("ForRemote(home) = %+v, %v, want no key file", target, err)
	}

	written, _, err := runtime.ClientConfig(t.Context(), target, model.New())
	if err != nil {
		t.Fatalf("ClientConfig: %v", err)
	}

	t.Cleanup(func() { _ = os.RemoveAll(written) })

	info, err := os.Lstat(filepath.Join(written, "client.key"))
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		t.Fatalf("client.key is %v, %v, want a file of mode 0600", info, err)
	}

	// The command has no helper to ask for a password with.
	_, got, _, err := loadClientConfig(t, written).GetClientCertificate("home")
	if err != nil || got != target.ClientKey {
		t.Fatalf("GetClientCertificate(home) = %v, want the key without a password", err)
	}
}

func TestClientEnv(t *testing.T) {
	t.Setenv("INCUS_REMOTE", "prod")
	t.Setenv("INCUS_CONF", "/home/x")
	t.Setenv("INCUS_GLOBAL_CONF", "/etc/x")

	dir := t.TempDir()
	environ := runtime.ClientEnv(dir)

	values := map[string][]string{}

	for _, kv := range environ {
		name, value, _ := strings.Cut(kv, "=")
		values[name] = append(values[name], value)
	}

	want := map[string][]string{"INCUS_REMOTE": nil, "INCUS_CONF": {dir}, "INCUS_GLOBAL_CONF": {filepath.Join(dir, "global")}, "PATH": {os.Getenv("PATH")}}
	for name, value := range want {
		if !slices.Equal(values[name], value) {
			t.Errorf("ClientEnv(%s) has %s %q, want %q", dir, name, values[name], value)
		}
	}
}

func TestClientEnvLeavesTheCallersProject(t *testing.T) {
	t.Setenv("INCUS_PROJECT", "mine")

	environ := runtime.ClientEnv(t.TempDir())
	if slices.ContainsFunc(environ, func(kv string) bool { return strings.HasPrefix(kv, "INCUS_PROJECT=") }) {
		t.Fatal("ClientEnv() has the caller's INCUS_PROJECT, want none")
	}
}

func TestClientConfigRefusesALocalName(t *testing.T) {
	refusesName(t, "local")
}

func TestAnEnvironmentNamedImagesIsRefused(t *testing.T) {
	refusesName(t, "images")
}

// refusesName fails the test unless ClientConfig refuses a cluster of the name and writes nothing.
func refusesName(t *testing.T, name string) {
	t.Helper()

	target := &module.Target{Name: name, Entries: []string{"https://10.0.0.1:8443"}}

	dir, _, err := runtime.ClientConfig(t.Context(), target, model.New())
	if !errors.Is(err, runtime.ErrRefused) || dir != "" || !strings.Contains(err.Error(), name) {
		t.Fatalf("ClientConfig of a cluster named %s = %q, %v, want it refused", name, dir, err)
	}
}
