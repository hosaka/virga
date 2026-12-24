package tofu_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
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

	root, err := os.ReadFile("testdata/remote-backend/main.tf")
	if err != nil {
		t.Fatal(err)
	}

	b := newBench(t)
	b.write("infra/main.tf", string(root))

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

	for _, name := range []string{"main.tf", "names/main.tf", ".terraform.lock.hcl"} {
		content, err := os.ReadFile(filepath.Join("testdata/second-provider", name))
		if err != nil {
			t.Fatal(err)
		}

		b.write(filepath.Join("infra", name), string(content))
	}

	// Nothing answers there, so a fetch would fail and not be made.
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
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
