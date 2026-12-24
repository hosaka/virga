package tofu_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"hosaka.cc/virga/tofu"
)

// realTofuTimeout bounds each run of the real tofu, which would wait on a backend it can't reach.
const realTofuTimeout = 30 * time.Second

// TestTheOverrideReplacesARemoteBackend runs the real tofu on a root whose backend can't be reached.
func TestTheOverrideReplacesARemoteBackend(t *testing.T) {
	path := realTofu(t)

	b := newBench(t)
	b.takes("testdata/remote-backend")

	w, err := b.workspace(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	err = tofu.WriteOverride(w.Root, b.path())
	if err != nil {
		t.Fatal(err)
	}

	dataDir := filepath.Join(w.Scratch, "data")

	env, err := tofu.Environment(w, dataDir)
	if err != nil {
		t.Fatal(err)
	}

	runTofu(t, path, w.Root, env, "init", "-input=false", "-no-color")
	runTofu(t, path, w.Root, env, "validate", "-no-color")

	err = tofu.CheckBackend(dataDir, b.path())
	if err != nil {
		t.Fatal(err)
	}

	err = w.Close()
	if err != nil {
		t.Fatal(err)
	}

	// The whole step on the same root, which keeps the state it wrote.
	tofu.SetCommand(t, path)
	b.requireApplied()

	kept, state := b.keptNow()
	if kept.InFlight != "" || !strings.Contains(state, "terraform_data") {
		t.Fatalf("the module keeps the state %q with %q in flight, want one with the root's resource and none", state, kept.InFlight)
	}
}

// TestAProviderOfALocalModuleIsRefusedUnfetched runs the real tofu on a root whose lock file has the one provider the manifest names, and whose module needs another.
func TestAProviderOfALocalModuleIsRefusedUnfetched(t *testing.T) {
	b := newBench(t)
	b.takes("testdata/second-provider")
	offline(t)
	tofu.SetCommand(t, realTofu(t))

	err := b.apply(t.Context())
	if err == nil || err.Error() != secondProvider {
		t.Fatalf("the apply = %v, want %q", err, secondProvider)
	}

	b.requireNothingRan()

	fetched, err := os.ReadDir(filepath.Join(os.Getenv("XDG_CACHE_HOME"), "virga", "tofu", "plugins"))
	if err != nil || len(fetched) != 0 {
		t.Fatalf("the plugin cache has %v, %v, want nothing", fetched, err)
	}
}

// TestAPlantedProviderIsNeverStarted runs the real tofu on a root whose provider is also a script in each directory where tofu looks for one unless its CLI configuration says otherwise.
func TestAPlantedProviderIsNeverStarted(t *testing.T) {
	const plugin = "plugins/registry.opentofu.org/lxc/incus/1.2.1/" + goruntime.GOOS + "_" + goruntime.GOARCH + "/terraform-provider-incus_v1.2.1"

	for name, lock := range map[string]string{
		"no lock file":                "",
		"a lock file with no hashes":  "provider \"registry.opentofu.org/lxc/incus\" {\n  version = \"1.2.1\"\n}\n",
		"a lock file without its own": "provider \"registry.opentofu.org/hashicorp/random\" {\n  version = \"3.7.2\"\n}\n",
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t)
			b.takes("testdata/one-provider")

			if lock != "" {
				b.write("infra/.terraform.lock.hcl", lock)
			}

			home, started := t.TempDir(), filepath.Join(t.TempDir(), "started")
			t.Setenv("HOME", home)

			for _, dir := range []string{filepath.Join(b.repo, "infra", "terraform.d"), filepath.Join(home, ".terraform.d"), filepath.Join(home, ".local", "share", "terraform")} {
				path := filepath.Join(dir, plugin)

				err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte("#!/bin/sh\necho '"+dir+"' >>'"+started+"'\n"), 0o700))
				if err != nil {
					t.Fatal(err)
				}
			}

			offline(t)
			tofu.SetCommand(t, realTofu(t))

			err := b.apply(t.Context())

			by, readErr := os.ReadFile(started)
			if !errors.Is(readErr, fs.ErrNotExist) {
				t.Fatalf("the apply started %s, %v, want no planted provider", by, readErr)
			}

			requireParts(t, err, "tofu init: exit status 1", "Could not resolve provider lxc/incus", "127.0.0.1:1")
		})
	}
}

// offline has tofu fetch through a proxy that isn't there, so a fetch fails and nothing is downloaded.
func offline(t *testing.T) {
	t.Helper()

	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
		t.Setenv(name, "http://127.0.0.1:1")
	}

	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
}

// takes makes the files under the fixture dir the repository's root.
func (b *bench) takes(dir string) {
	b.t.Helper()

	fixture := os.DirFS(dir)

	err := fs.WalkDir(fixture, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}

		content, err := fs.ReadFile(fixture, name)
		if err == nil {
			b.write(filepath.Join("infra", name), string(content))
		}

		return err
	})
	if err != nil {
		b.t.Fatal(err)
	}
}

// realTofu is the path of the tofu that mise installs.
func realTofu(t *testing.T) string {
	t.Helper()

	path, err := exec.LookPath("tofu")
	if err != nil {
		t.Fatal("tofu isn't on the path. Run mise install")
	}

	return path
}

// runTofu runs the real tofu at path in dir and fails the test unless it exits 0 in time.
func runTofu(t *testing.T, path, dir string, env []string, args ...string) {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), realTofuTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir, cmd.Env = dir, env

	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		err = ctx.Err()
	}

	if err != nil {
		t.Fatalf("tofu %s: %v\n%s", args[0], err, out)
	}
}
