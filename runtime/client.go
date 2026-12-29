package runtime

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/lxc/incus/v7/shared/api"
	"github.com/lxc/incus/v7/shared/cliconfig"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

// globalDir is the empty directory of a client configuration that INCUS_GLOBAL_CONF names, so no system-wide remote is merged in.
const globalDir = "global"

// imagesRemote is the remote of the public image server in every client configuration, as in the Incus client's own first one.
const imagesRemote = "images"

// ClientConfig writes an Incus client configuration for the cluster of the
// target t, so that another program, such as incus or tofu, can reach the
// cluster. It returns the directory of the configuration and the name of the
// cluster's remote in it, which is the Name of t. c is a model of the cluster.
// Give the directory to [ClientEnv].
//
// The directory is new, and only this user can read it. The configuration has
// the cluster as its default remote and the public image server as the remote
// images. It has the client certificate of t. The client key is a link to the
// ClientKeyFile of t when t has one, and a copy of the key otherwise. So the
// caller must remove dir when the program ended.
//
// If t has Entries, they are the URLs of the remote, and ClientConfig sends no
// request. Otherwise ClientConfig asks the nodes. For a formed cluster, the
// remote gets the server of c and every other member that is online, when one
// of them answers. Before a cluster is formed, the remote gets the first node
// that answers. In both cases the configuration verifies the servers with the
// ServerCertificate of t. If t has none and ClientConfig asked the nodes, it
// uses the certificate that the answering server gave.
//
// ClientConfig returns an error that wraps [ErrRefused] when the Name of t is
// local or images, which the Incus client has as remotes of its own. It returns
// another error when no node answers.
func ClientConfig(ctx context.Context, t *module.Target, c *model.Cluster) (dir, remote string, err error) {
	dir, _, err = clientConfig(ctx, t, c)
	if err != nil {
		return "", "", err
	}

	return dir, t.Name, nil
}

// clientConfig is ClientConfig's directory and the addresses its remote of t's cluster has.
func clientConfig(ctx context.Context, t *module.Target, c *model.Cluster) (dir string, addrs []string, err error) {
	why := reservedRemote(t.Name)
	if why != "" {
		return "", nil, refused(fmt.Sprintf("%s, so no configuration can name %s's cluster by it", why, t.Name))
	}

	addrs, server, err := endpoint(ctx, t, c)
	if err != nil {
		return "", nil, err
	}

	dir, err = os.MkdirTemp("", "virga-incus-")
	if err != nil {
		return "", nil, fmt.Errorf("the client configuration of %s: %w", t.Name, err)
	}

	err = writeClientConfig(dir, t, t.Name, addrs, server)
	if err != nil {
		return "", nil, errors.Join(fmt.Errorf("the client configuration of %s: %w", t.Name, err), os.RemoveAll(dir))
	}

	return dir, addrs, nil
}

// removeAll removes a client configuration's directory, a test sets it to one that fails.
var removeAll = os.RemoveAll

// removeClientConfig removes the client configuration in dir, which reaches t's cluster.
func removeClientConfig(dir string, t *module.Target) error {
	err := removeAll(dir)
	if err != nil {
		return fmt.Errorf("%s, which holds the client key of %s, couldn't be deleted. Delete it yourself: %w", dir, t.Name, err)
	}

	return nil
}

// reservedRemote is why no cluster can have the remote name in a client configuration, "" when one can.
func reservedRemote(name string) string {
	_, static := cliconfig.StaticRemotes[name]

	switch {
	case static:
		return fmt.Sprintf("the Incus client keeps the remote name %s for itself", name)
	case name == imagesRemote:
		return fmt.Sprintf("the remote name %s is the public image server's", name)
	default:
		return ""
	}
}

// ClientEnv returns the environment variables for a process that reaches the
// cluster through the configuration in dir, which [ClientConfig] wrote:
//
//	cmd.Env = runtime.ClientEnv(dir)
//
// The result is the environment of this process with four changes. INCUS_CONF
// is dir. INCUS_GLOBAL_CONF is an empty directory in dir, so the Incus client
// merges no system-wide remote in. The result has no INCUS_REMOTE and no
// INCUS_PROJECT, so the process uses the default remote and the default project
// of the configuration.
func ClientEnv(dir string) []string {
	environ := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")

		return name == "INCUS_REMOTE" || name == "INCUS_PROJECT" || name == "INCUS_CONF" || name == "INCUS_GLOBAL_CONF"
	})

	return append(environ, "INCUS_CONF="+dir, "INCUS_GLOBAL_CONF="+filepath.Join(dir, globalDir))
}

// endpoint is where a configuration reaches t's cluster and the certificate it pins, "" for the system's roots: t's entries, or without any the members online once one answers, or before there are members the first node that answers.
func endpoint(ctx context.Context, t *module.Target, c *model.Cluster) ([]string, string, error) {
	if len(t.Entries) > 0 {
		return t.Entries, t.ServerCertificate, nil
	}

	var urls []string

	if c.Server != nil {
		urls = memberURLs(c)
	} else {
		for _, node := range slices.Sorted(maps.Keys(t.Addresses)) {
			urls = append(urls, "https://"+t.Addresses[node])
		}
	}

	var reasons []error

	for _, url := range urls {
		server, err := serverCertificate(ctx, t, url)
		if err != nil {
			reasons = append(reasons, fmt.Errorf("%s: %w", url, err))

			continue
		}

		// A cluster's members share its certificate, and a node of no cluster is reached alone.
		if c.Server == nil {
			urls = []string{url}
		}

		return urls, cmp.Or(t.ServerCertificate, server), nil
	}

	return nil, "", fmt.Errorf("no node of %s answers: %w", t.Name, errors.Join(reasons...))
}

// memberURLs are the URLs of c's server, then of its other members online by name.
func memberURLs(c *model.Cluster) []string {
	urls := []string{"https://" + c.Server.Address}

	for _, name := range slices.Sorted(maps.Keys(c.Members)) {
		m := c.Members[name]
		if m.Status == model.Online && m.Address != "" && m.Address != c.Server.Address {
			urls = append(urls, "https://"+m.Address)
		}
	}

	return urls
}

// serverCertificate is the certificate the server at url presents, its own or its cluster's, once its GET /1.0 answers within module.RequestTimeout.
func serverCertificate(ctx context.Context, t *module.Target, url string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	srv, err := t.Incus(ctx, url)
	if err != nil {
		return "", err
	}

	server, _, err := srv.GetServer()
	if err != nil {
		return "", err
	}

	if server.Environment.Certificate == "" {
		return "", errors.New("it gives no certificate")
	}

	return server.Environment.Certificate, nil
}

// writeClientConfig writes the configuration of remote at addrs, and of the public image server, into dir, with t's client certificate and server pinned unless it's "".
func writeClientConfig(dir string, t *module.Target, remote string, addrs []string, server string) error {
	conf := cliconfig.NewConfig(dir, false)
	conf.Remotes = map[string]cliconfig.Remote{
		remote:       {Addrs: addrs, Protocol: "incus", AuthType: api.AuthenticationMethodTLS},
		imagesRemote: cliconfig.ImagesRemote,
	}

	conf.SetDefaultRemote(remote)

	err := os.WriteFile(conf.ConfigPath("client.crt"), []byte(t.ClientCertificate), 0o600)
	if err != nil {
		return err
	}

	err = writeClientKey(conf.ConfigPath("client.key"), t)
	if err != nil {
		return err
	}

	if server != "" {
		err = os.Mkdir(conf.ConfigPath("servercerts"), 0o700)
		if err == nil {
			err = os.WriteFile(conf.ServerCertPath(remote), []byte(server), 0o600)
		}

		if err != nil {
			return err
		}
	}

	err = os.Mkdir(conf.ConfigPath(globalDir), 0o700)
	if err != nil {
		return err
	}

	return conf.SaveConfig(conf.ConfigPath("config.yml"))
}

// writeClientKey links path to the file that holds t's key, so removing the configuration leaves it, or writes the key there when no file does.
func writeClientKey(path string, t *module.Target) error {
	if t.ClientKeyFile == "" {
		return os.WriteFile(path, []byte(t.ClientKey), 0o600)
	}

	file, err := filepath.Abs(t.ClientKeyFile)
	if err != nil {
		return err
	}

	return os.Symlink(file, path)
}
