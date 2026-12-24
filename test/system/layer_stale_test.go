//go:build system

package system

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/env"
	"hosaka.cc/virga/runtime"
)

// TestLayerOutsideItsSource runs command lines outside the repository, where the binary can't tell its code, so no layer has a key.
func TestLayerOutsideItsSource(t *testing.T) {
	keptAt(t, cluster.Clustered)

	c := kept()

	t.Chdir(t.TempDir())

	states := c.layers(t)
	if len(states) != 3 || slices.ContainsFunc(states, func(s runtime.LayerState) bool {
		return s.Current || len(s.Changed) != 1 || !strings.Contains(s.Changed[0], "outside its source")
	}) {
		t.Fatalf("outside the source the layers are %+v, want three, none current, each saying only that it runs outside its source", states)
	}

	code, stdout, stderr := c.virga(t, "env", "snapshot", "restore", "clustered")
	if code != 2 || !strings.Contains(stderr, "--reuse-stale") || !strings.Contains(stderr, "source tree") || strings.Contains(stderr, "virga env rebuild") {
		t.Fatalf("env snapshot restore clustered outside the source = %d, %q, %q, want 2 naming --reuse-stale and the source tree, not virga env rebuild", code, stdout, stderr)
	}

	code, stdout, stderr = c.virga(t, "env", "rebuild", "clustered")
	if code != 2 || !strings.Contains(stderr, "source tree") || strings.Contains(stderr, "--reuse-stale") {
		t.Fatalf("env rebuild clustered outside the source = %d, %q, %q, want 2 naming the source tree and no flag", code, stdout, stderr)
	}

	// A pool that isn't there fails a create that gets as far as checking it.
	other := name(t)
	missing := other + "-missing"

	code, stdout, stderr = c.virga(t, "env", "create", other, "--layer", "installed", "--pool", missing)
	if code != 2 || !strings.Contains(stderr, "source tree") {
		t.Fatalf("env create outside the source = %d, %q, %q, want 2 naming the source tree before the pool is checked", code, stdout, stderr)
	}

	_, _, err := raw(t).GetProject(env.ProjectName(other))
	if !api.StatusErrorCheck(err, http.StatusNotFound) {
		t.Fatalf("the refused env create left a project: %v", err)
	}
}
