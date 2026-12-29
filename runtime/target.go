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
	"hosaka.cc/virga/seam"
	"hosaka.cc/virga/topology"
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

// FactsOf are what the machines of an environment have, without the cluster's address, which each staging finds.
func FactsOf(e *env.Env) seam.Facts {
	facts := seam.Facts{Name: e.Name, Domain: e.Topology.Domain, Subnet: e.Subnet, Gateway: e.Gateway(), Release: e.Release}

	for _, n := range e.Topology.Nodes {
		drives := map[string]string{}
		for _, d := range n.Drives {
			drives[d.Name] = topology.VirtualDriveID(d)
		}

		facts.Nodes = append(facts.Nodes, seam.Node{Name: n.Name, Address: e.NodeAddress(n.Name).Addr(), MAC: e.MAC(n.Name), Drives: drives})
	}

	return facts
}

// ForTopology is the target of the real cluster name before the Incus client has a remote for it, its nodes at t's addresses with their servers unverified. It has the client's own certificate, connects to nothing and keeps in FileKeeper's files under module.RemoteID.
func ForTopology(conf *cliconfig.Config, name string, t *topology.Topology) (*module.Target, error) {
	if !t.Real() {
		return nil, refused(fmt.Sprintf("Virga reaches the nodes of the new cluster %s at their addresses in the topology, but the nodes of the topology %s have no address. Give each node its address there", name, t.Name))
	}

	err := checkRemoteName(name)
	if err != nil {
		return nil, err
	}

	cert, key, keyFile, err := clientCertificate(conf, name)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRefused, err)
	}

	if cert == "" || key == "" {
		return nil, refused(fmt.Sprintf("the Incus client has no certificate to reach %s with. incus remote generate-certificate makes one", name))
	}

	addresses := map[string]string{}
	for _, n := range t.Nodes {
		addresses[n.Name] = n.Endpoint()
	}

	return &module.Target{
		Name:              name,
		Topology:          t,
		Addresses:         addresses,
		Config:            conf.ConfigPath("config.yml"),
		ClientCertificate: cert,
		ClientKey:         key,
		ClientKeyFile:     keyFile,
		Insecure:          true,
		ID:                module.RemoteID(name),
		Keeper:            FileKeeper(""),
	}, nil
}

// checkRemoteName refuses a name that no cluster can have as its remote, or that FileKeeper can't make a directory of.
func checkRemoteName(name string) error {
	why := reservedRemote(name)

	switch {
	case why != "":
		return refused(why + ". Give the cluster another name")
	case name == "" || strings.ContainsAny(name, ":=/"):
		return refused(fmt.Sprintf(`%q can't name a cluster's remote, which has a name without ":", "=" or "/"`, name))
	}

	return nil
}

// ForRemote is the target of a real cluster behind an Incus remote, read from the client's configuration and connecting to nothing. It has t when t's nodes have addresses. It names the configuration's file, and the key's when that holds the key as it is, and keeps in FileKeeper's files.
func ForRemote(conf *cliconfig.Config, remote string, t *topology.Topology) (*module.Target, error) {
	r, ok := conf.Remotes[remote]
	if !ok {
		return nil, noRemote(remote)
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

	cert, key, keyFile, err := clientCertificate(conf, remote)
	if err != nil {
		return nil, err
	}

	server, err := os.ReadFile(conf.ServerCertPath(remote))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("the server certificate of remote %s: %w", remote, err)
	}

	if !t.Real() {
		t = nil
	}

	return &module.Target{
		Name:              remote,
		Topology:          t,
		Entries:           entries,
		Config:            conf.ConfigPath("config.yml"),
		ClientCertificate: cert,
		ClientKey:         key,
		ClientKeyFile:     keyFile,
		ServerCertificate: string(server),
		Keeper:            FileKeeper(""),
	}, nil
}

// ClientCertificate is the PEM certificate the client presents to the remote, its own one for "". It reads no key, and is "" when the certificate or its key is missing.
func ClientCertificate(conf *cliconfig.Config, remote string) (string, error) {
	_, known := conf.Remotes[remote]
	if remote != "" && !known {
		return "", fmt.Errorf("%w: %w", ErrRefused, noRemote(remote))
	}

	certFile, keyFile := clientFiles(conf, remote)

	cert, err := os.ReadFile(certFile)
	if err == nil {
		_, err = os.Stat(keyFile)
	}

	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}

	if err != nil {
		return "", err
	}

	return string(cert), nil
}

func noRemote(remote string) error {
	return fmt.Errorf("the Incus client has no remote %s. incus remote list shows the ones it has", remote)
}

// clientCertificate is the certificate and key the client presents to the remote, "" for those it lacks, and the file that holds the key as it is, "" when none does.
func clientCertificate(conf *cliconfig.Config, remote string) (cert, key, keyFile string, err error) {
	// Before GetClientCertificate, which caches the key in the remote's TLS.
	keyFile = clientKeyFile(conf, remote)

	cert, key, _, err = conf.GetClientCertificate(remote)
	if err != nil {
		return "", "", "", fmt.Errorf("the client certificate of remote %s: %w", remote, err)
	}

	// A key with a password is decrypted, so a command given its file would be asked for it.
	if !holdsKey(keyFile, key) {
		keyFile = ""
	}

	return cert, key, keyFile, nil
}

// clientKeyFile is the file cliconfig reads the remote's client key from, "" when the remote holds the key itself.
func clientKeyFile(conf *cliconfig.Config, remote string) string {
	if conf.Remotes[remote].TLS != nil {
		return ""
	}

	_, key := clientFiles(conf, remote)

	return key
}

// clientFiles are the files cliconfig reads the client's certificate and key for the remote from: the remote's own when it has both.
func clientFiles(conf *cliconfig.Config, remote string) (cert, key string) {
	if conf.HasRemoteClientCertificate(remote) {
		return conf.ConfigPath("clientcerts", remote+".crt"), conf.ConfigPath("clientcerts", remote+".key")
	}

	return conf.ConfigPath("client.crt"), conf.ConfigPath("client.key")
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
