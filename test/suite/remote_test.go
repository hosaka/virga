package suite

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/lxc/incus/v7/shared/cliconfig"

	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/topology"
)

func TestWriteRemoteHasTheClusterAndNoRemoteOfTheUsers(t *testing.T) {
	// The user's own configuration has the remote virga.
	fake.NewNode(t).AsRemote(t)

	cert, key := fake.ClientCertificate(t)
	urls := []string{"https://10.0.0.11:8443", "https://10.0.0.12:8443"}
	dir := t.TempDir()

	err := writeRemote(dir, &module.Target{Name: "sys-1", ClientCertificate: cert, ClientKey: key}, urls, "the cluster's certificate")
	if err != nil {
		t.Fatalf("writeRemote: %v", err)
	}

	for _, kv := range engine.ClientEnv(dir) {
		name, value, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "INCUS_") {
			t.Setenv(name, value)
		}
	}

	conf, err := cliconfig.LoadConfig("")
	if err != nil {
		t.Fatal(err)
	}

	// The client itself adds its static remotes to every configuration.
	maps.DeleteFunc(conf.Remotes, func(name string, _ cliconfig.Remote) bool {
		_, static := cliconfig.StaticRemotes[name]

		return static
	})

	if len(conf.Remotes) != 1 {
		t.Fatalf("the configuration has the remotes %v, want sys-1 alone", slices.Sorted(maps.Keys(conf.Remotes)))
	}

	target, err := engine.ForRemote(conf, "sys-1", topology.Reference())
	if err != nil {
		t.Fatalf("ForRemote: %v", err)
	}

	if !slices.Equal(target.Entries, urls) || target.ClientCertificate != cert || target.ClientKey != key || target.ServerCertificate != "the cluster's certificate" {
		t.Fatalf("the target of sys-1 is at %v with the server %q, want %v, the client's certificate and the cluster's", target.Entries, target.ServerCertificate, urls)
	}
}
