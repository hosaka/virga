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

	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/seam"
	"hosaka.cc/virga/topology"
)

// incusPort is the port of a node's Incus API.
const incusPort = 8443

// ForEnv returns the target of the environment e. The target reaches each node
// of the environment at the node's own address, on port 8443, and it presents
// the client certificate of the environment.
//
// In a test, get the environment from the harness and send requests through the
// target:
//
//	target := runtime.ForEnv(c.Env())
//	srv, err := target.Incus(ctx, "https://"+target.Addresses["node-1"])
//
// The target is virtual, it has the topology of the environment, which
// describes its nodes, and it doesn't verify the certificates of the nodes. Its
// ID is "env:<name>:<id>" with the name and the id of the environment. Its
// Keeper stores the documents that the modules keep on the Incus project of the
// environment.
//
// ForEnv sends no request. Each call returns a new target.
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

// FactsOf returns the facts of the environment e: its name, domain, subnet,
// gateway and release, and for each node the name, the address, the MAC address
// and the id of each drive. Virga writes the inputs of your OpenTofu code from
// these facts when it makes the staged copy.
//
// The Address of the result is empty. It is the address of the cluster's API,
// and Virga finds it anew for each staged copy.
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

// ForTopology returns the target of the real cluster name for the time in which
// the Incus client has no remote for it, as before the cluster is formed. The
// topology t is the description of the cluster and its nodes. The target
// reaches each node at its address in t, and it doesn't verify the certificates
// of the nodes.
//
// conf is the configuration of the Incus client. The target presents the
// certificate that the client presents to name, which is the client's own
// certificate unless a remote name has one. If the key of the certificate has a
// password, ForTopology asks the PromptPassword of conf for it. The ID of the
// target is [module.RemoteID] of name, and its Keeper is [FileKeeper].
// ForTopology sends no request.
//
// It returns an error that wraps [ErrRefused] in these cases:
//
//   - A node of t has no address.
//   - name can't be the name of a remote, because it is empty, has ":", "=" or
//     "/" in it, or is local or images, which the Incus client has as remotes
//     of its own.
//   - The client has no certificate, or the certificate can't be read.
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

// ForRemote returns the target of the real cluster behind remote, which is a
// remote of the Incus client. conf is the configuration of the client.
// ForRemote reads the configuration and its files, and it sends no request.
//
// The Entries of the target are the URLs of the remote, with the address that
// worked last in front. The target presents the certificate that the client
// presents to the remote. If the key of the certificate has a password,
// ForRemote asks the PromptPassword of conf for it. The target verifies the
// servers with the certificate that the client saved for the remote, or with
// the certificate authorities of the system when the client saved none. Its
// Keeper is [FileKeeper].
//
// t is the topology of the cluster, which is the description of the cluster and
// its nodes. The target has it only when every node of t has an address.
// Otherwise the Topology of the target is nil.
//
// ForRemote returns an error when the client has no such remote, when the
// remote is not of the Incus protocol, when it logs in with OIDC, when one of
// its URLs doesn't start with https://, and when a certificate can't be read.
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

// ClientCertificate returns the certificate that the Incus client presents to
// remote, as PEM. conf is the configuration of the client. If remote is "", the
// result is the client's own certificate, which the client presents to each
// remote that has no certificate of its own.
//
// It returns "" and no error when the file of the certificate or the file of
// its key doesn't exist. It doesn't read the key, so it never asks for the
// password of a key. If remote is not "" and the client has no such remote, the
// error wraps [ErrRefused].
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
