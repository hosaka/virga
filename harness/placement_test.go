package harness

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"hosaka.cc/virga"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/layerkey"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/seam"
	"hosaka.cc/virga/topology"
)

// stager is a module that works on the staged copy.
type stager struct{ module.Module }

func (stager) Name() string {
	return "stager"
}

func (stager) StagedCopy() {}

// repository makes a checkout of files, by path, whose adapter in virga becomes the working directory, and returns it.
func repository(t *testing.T, files map[string]string) string {
	t.Helper()

	repo := t.TempDir()

	for name, content := range files {
		path := filepath.Join(repo, name)

		err := os.MkdirAll(filepath.Dir(path), 0o750)
		if err == nil {
			err = os.WriteFile(path, []byte(content), 0o600)
		}

		if err != nil {
			t.Fatal(err)
		}
	}

	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)

	// Under git rebase --exec GIT_DIR names the developer's own repository.
	git := exec.CommandContext(t.Context(), "git", "init", "--quiet", repo)
	git.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "GIT_") })

	out, err := git.CombinedOutput()
	if err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}

	t.Chdir(filepath.Join(repo, "virga"))

	return repo
}

// placed calls Placement with the edits, by turns a name and a member, and returns what it failed with, "" when it didn't.
func placed(t *testing.T, c *Cluster, edits ...string) string {
	t.Helper()

	f := &fakeTB{TB: t}
	done := make(chan struct{})

	// Fatal ends the goroutine it is called on.
	go func() {
		defer close(done)

		c.Placement(f, func(p *seam.Placement) {
			for edit := range slices.Chunk(edits, 2) {
				p.Set(edit[0], edit[1])
			}
		})
	}()

	<-done

	return strings.Join(f.failed, "\n")
}

func TestPlacementFailsAtTheCall(t *testing.T) {
	const file = "infra/placement.auto.tfvars"

	repo := repository(t, map[string]string{
		"virga/go.mod":  "module example.test/virga\n",
		"infra/main.tf": "",
		file:            "vault_member = \"node-1\"\nproxy_member = \"node-2\"\ncount = 3\n",
	})

	// clusterOf is a test's cluster with the seam manifest m, and nothing to observe.
	clusterOf := func(m *seam.Manifest) *Cluster {
		out := &output{w: t.Output()}

		r, err := engine.Start(engine.Options{StateDir: t.TempDir(), Out: out, Seam: m})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}

		t.Cleanup(func() { _ = r.Close() })

		return &Cluster{run: r, out: out, seam: m}
	}

	manifest := &seam.Manifest{Root: "infra", Placement: "placement.auto.tfvars"}
	c := clusterOf(manifest)

	for _, edits := range [][]string{{"vault_member", "node-2", "proxy_member", "node-1"}, {"vault_member", "node-3"}} {
		failure := placed(t, c, edits...)
		if failure != "" {
			t.Fatalf("Placement(%q) failed with %q, want no failure", edits, failure)
		}
	}

	want := []seam.Edit{{Name: "proxy_member", Member: "node-1"}, {Name: "vault_member", Member: "node-3"}}
	if !slices.Equal(c.run.Placement(), want) {
		t.Errorf("the edits are %+v, want %+v, the later one of a name in place of the earlier", c.run.Placement(), want)
	}

	for _, tc := range []struct {
		c    *Cluster
		name string
		want string
	}{
		{clusterOf(nil), "vault_member", "this setup has no seam manifest"},
		{clusterOf(&seam.Manifest{Root: "infra"}), "vault_member", "the seam manifest names no placement file"},
		{c, "dns_member", file + " has no attribute dns_member to set"},
		{c, "count", "the attribute count in " + file + " is not a string"},
	} {
		failure := placed(t, tc.c, tc.name, "node-1")
		if !strings.Contains(failure, tc.want) {
			t.Errorf("Placement(%s) failed with %q, want %q", tc.name, failure, tc.want)
		}
	}

	if !slices.Equal(c.run.Placement(), want) {
		t.Errorf("the edits after the failures are %+v, want %+v still", c.run.Placement(), want)
	}

	// A file git ignores isn't opened, so its content is in no failure.
	err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("placement.auto.tfvars\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	failure := placed(t, c, "dns_member", "node-1")
	if !strings.Contains(failure, file) || strings.Contains(failure, "dns_member") {
		t.Errorf("Placement() with the file ignored failed with %q, want the repository's check to refuse it", failure)
	}
}

func TestStartRefusesASetupWhoseModuleNeedsASeam(t *testing.T) {
	s := virga.Setup{Modules: []module.Module{incusos.Module{}, cluster.Module{}, stager{}}, Layers: []layer.Layer{cluster.Clustered}, Topology: topology.Reference()}

	got := refusal(t, s, cluster.Clustered)
	if !strings.Contains(got, "module stager works on a copy of the repository, and the setup doesn't describe that copy") {
		t.Errorf("Start failed with %q, want it to name stager before connecting", got)
	}
}

func TestReuseHint(t *testing.T) {
	refused := fmt.Errorf("%w: %w", engine.ErrRefused, layerkey.ErrNoStagedCopy)

	for _, err := range []error{refused, layerkey.ErrUnknownCode} {
		got := reuseHint(err)
		if !errors.Is(got, err) || !strings.Contains(got.Error(), "VIRGA_REUSE_STALE=1") {
			t.Errorf("reuseHint(%v) = %v, want it to name VIRGA_REUSE_STALE=1", err, got)
		}
	}

	other := errors.New("no space left")

	got := reuseHint(other)
	if got.Error() != other.Error() {
		t.Errorf("reuseHint(%v) = %v, want it unchanged", other, got)
	}
}
