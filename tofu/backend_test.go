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
	path, err := exec.LookPath("tofu")
	if err != nil {
		t.Fatal("tofu isn't on the path. Run mise install")
	}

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

	env, err := tofu.Environment(w.Env, dataDir)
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
