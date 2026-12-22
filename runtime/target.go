package runtime

import (
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"slices"
	"strings"

	"github.com/lxc/incus/v7/shared/api"
	"github.com/lxc/incus/v7/shared/cliconfig"

	"hosaka.cc/virga/env"
	"hosaka.cc/virga/module"
)

// incusPort is the port of a node's Incus API.
const incusPort = 8443

// ForEnv is the target of an environment's nodes, each at its own address. It is named by the environment's name and id, and keeps on its project.
func ForEnv(e *env.Env) *module.Target {
	addresses := map[string]string{}
	for _, n := range e.Topology.Nodes {
		addresses[n.Name] = netip.AddrPortFrom(e.NodeAddress(n.Name).Addr(), incusPort).String()
	}

	return &module.Target{
		Name:              e.Name,
		Virtual:           true,
		Topology:          e.Topology,
		Addresses:         addresses,
		ClientCertificate: string(e.ClientCertificate),
		ClientKey:         string(e.ClientKey),
		Insecure:          true,
		ID:                "env:" + e.Name + ":" + e.ID,
		Keeper:            e.Keeper(),
	}
}

// ForRemote is the target of a real cluster behind an Incus remote, read from the client's configuration and connecting to nothing. It names the configuration's file, and the key's when that holds the key as it is, and keeps in FileKeeper's files.
func ForRemote(conf *cliconfig.Config, remote string) (*module.Target, error) {
	r, ok := conf.Remotes[remote]
	if !ok {
		return nil, fmt.Errorf("the Incus client has no remote %s. incus remote list shows the ones it has", remote)
	}

	if r.Protocol != "incus" {
		return nil, fmt.Errorf("remote %s speaks %s, not the Incus API. Name the remote of an Incus cluster, incus remote list shows each one's protocol", remote, r.Protocol)
	}

	if r.AuthType == api.AuthenticationMethodOIDC {
		return nil, fmt.Errorf("remote %s logs in with OIDC, and Virga uses a remote's client certificate. Add the cluster under another name with incus remote add <name> <address> --auth-type tls", remote)
	}

	entries := entries(r)
	for _, entry := range entries {
		if !strings.HasPrefix(entry, "https://") {
			return nil, fmt.Errorf("remote %s is at %s, and Virga reaches a cluster only over https://. Name a remote whose addresses are all https://", remote, entry)
		}
	}

	// Before GetClientCertificate, which caches the key in the remote's TLS.
	keyFile := clientKeyFile(conf, remote)

	cert, key, _, err := conf.GetClientCertificate(remote)
	if err != nil {
		return nil, fmt.Errorf("the client certificate of remote %s: %w", remote, err)
	}

	// A key with a password is decrypted, so a command given its file would be asked for it.
	if !holdsKey(keyFile, key) {
		keyFile = ""
	}

	server, err := os.ReadFile(conf.ServerCertPath(remote))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("the server certificate of remote %s: %w", remote, err)
	}

	return &module.Target{
		Name:              remote,
		Entries:           entries,
		Config:            conf.ConfigPath("config.yml"),
		ClientCertificate: cert,
		ClientKey:         key,
		ClientKeyFile:     keyFile,
		ServerCertificate: string(server),
		Keeper:            FileKeeper(""),
	}, nil
}

// clientKeyFile is the file cliconfig reads the remote's client key from, "" when the remote holds the key itself.
func clientKeyFile(conf *cliconfig.Config, remote string) string {
	if conf.Remotes[remote].TLS != nil {
		return ""
	}

	path := conf.ConfigPath("client.key")
	if conf.HasRemoteClientCertificate(remote) {
		path = conf.ConfigPath("clientcerts", remote+".key")
	}

	return path
}

// holdsKey is whether file's bytes are key, false when it can't be read.
func holdsKey(file, key string) bool {
	data, err := os.ReadFile(file)

	return err == nil && string(data) == key
}

// entries are the remote's last working address, then its addresses in order, none twice.
func entries(r cliconfig.Remote) []string {
	var urls []string

	for _, url := range append([]string{r.LastWorkingAddr}, r.Addrs...) {
		if url != "" && !slices.Contains(urls, url) {
			urls = append(urls, url)
		}
	}

	return urls
}
