package suite

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/lxc/incus/v7/shared/api"
	"github.com/lxc/incus/v7/shared/cliconfig"

	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/module"
)

// RemoteOf writes an Incus client configuration into a directory of the test's own, whose only remote is the environment at its members' addresses, and returns the directory and the remote. A command that gets the directory with engine.ClientEnv reaches the cluster as a real one, and no remote of the user's.
func RemoteOf(t *testing.T, e *env.Env) (incusConf, remote string) {
	t.Helper()

	target := engine.ForEnv(e)

	var urls []string
	for _, n := range e.Topology.Nodes {
		urls = append(urls, "https://"+target.Addresses[n.Name])
	}

	// The members of a cluster share its certificate.
	server, _, err := NodeClient(t, e, e.Topology.Nodes[0].Name).GetServer()
	if err == nil && (!server.Environment.ServerClustered || server.Environment.Certificate == "") {
		err = errors.New("it has no cluster or gives no certificate")
	}

	if err != nil {
		t.Fatalf("the cluster's certificate from %s: %v", e.Topology.Nodes[0].Name, err)
	}

	incusConf = t.TempDir()

	err = writeRemote(incusConf, target, urls, server.Environment.Certificate)
	if err != nil {
		t.Fatalf("the client configuration of %s: %v", e.Name, err)
	}

	return incusConf, e.Name
}

// CheckRemoteArgs returns an error if virga with args could reach a cluster of the user's, or change or record any cluster behind a remote. incusConf is the client configuration that the command gets, empty for the user's own.
func CheckRemoteArgs(incusConf string, args []string) error {
	if !hasFlag(args, "--cluster") {
		return nil
	}

	if incusConf == "" {
		return errors.New("--cluster would name a remote of the user's, it needs the client configuration from RemoteOf")
	}

	if hasFlag(args, "--yes") {
		return errors.New("a test never passes --yes with --cluster")
	}

	if slices.Contains(args, "model") && slices.Contains(args, "record") {
		return errors.New("a test never runs model record with --cluster")
	}

	return nil
}

// hasFlag reports whether args have flag, as its own word or with a value after =.
func hasFlag(args []string, flag string) bool {
	return slices.ContainsFunc(args, func(arg string) bool { return arg == flag || strings.HasPrefix(arg, flag+"=") })
}

// writeRemote writes the client configuration into dir, whose only remote is t's cluster at the urls, with t's client certificate and server as the cluster's.
func writeRemote(dir string, t *module.Target, urls []string, server string) error {
	conf := cliconfig.NewConfig(dir, false)
	conf.Remotes = map[string]cliconfig.Remote{t.Name: {Addrs: urls, Protocol: "incus", AuthType: api.AuthenticationMethodTLS}}
	conf.SetDefaultRemote(t.Name)

	pinned := conf.ServerCertPath(t.Name)

	return errors.Join(
		os.WriteFile(conf.ConfigPath("client.crt"), []byte(t.ClientCertificate), 0o600),
		os.WriteFile(conf.ConfigPath("client.key"), []byte(t.ClientKey), 0o600),
		os.Mkdir(filepath.Dir(pinned), 0o700),
		os.WriteFile(pinned, []byte(server), 0o600),
		conf.SaveConfig(conf.ConfigPath("config.yml")),
	)
}
