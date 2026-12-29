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

// ClientConfig writes an Incus client configuration whose default remote is t's cluster under t's name, beside the public image server images, in a new directory only this user can read. The remote of a target without entries lists every member online. The caller removes dir.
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

// ClientEnv is this process's environment for a process that reaches the cluster through the configuration in dir: no INCUS_REMOTE or INCUS_PROJECT, INCUS_CONF dir and INCUS_GLOBAL_CONF an empty directory in it.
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
