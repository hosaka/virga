package fake

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/lxc/incus/v7/shared/api"
)

// AsRemote serves /1.0 with the API extensions and points Incus's client configuration at the node as the remote virga.
func (n *Node) AsRemote(t testing.TB, extensions ...string) {
	t.Helper()

	n.Handle("/1.0", api.Server{ServerUntrusted: api.ServerUntrusted{APIExtensions: extensions, Auth: "trusted"}})

	dir := t.TempDir()
	cert, key := ClientCertificate(t)

	for name, content := range map[string]string{
		"config.yml":            "remotes:\n  virga:\n    addr: " + n.URL() + "\n",
		"client.crt":            cert,
		"client.key":            key,
		"servercerts/virga.crt": n.Certificate(),
	} {
		path := filepath.Join(dir, name)

		err := os.MkdirAll(filepath.Dir(path), 0o700)
		if err != nil {
			t.Fatal(err)
		}

		err = os.WriteFile(path, []byte(content), 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}

	t.Setenv("INCUS_CONF", dir)
	t.Setenv("INCUS_GLOBAL_CONF", t.TempDir())
}
