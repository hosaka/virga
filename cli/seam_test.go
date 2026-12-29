package cli_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/internal/layerkey"
	"hosaka.cc/virga/internal/stagedcopy"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/seam"
	"hosaka.cc/virga/topology"
)

// stager is a module that works on the staged copy and owns apply, whose one step fails.
type stager struct {
	bare

	apply *op.Operation[struct{}]
}

func newStager() stager {
	return stager{bare: "stager", apply: op.New(op.Spec[struct{}]{
		Name:    "apply",
		Summary: "Apply the staged copy",
		Plan: func(p *plan.Plan, _ *model.Cluster, _ struct{}) {
			p.Step(plan.Step{Name: "s", Do: func(context.Context, *plan.Action) error { return errors.New("the step ran") }})
		},
	})}
}

func (stager) StagedCopy() {}

func (s stager) Operations() []op.Definition {
	return []op.Definition{s.apply}
}

// coder is a layerkey.Coder of no code.
type coder struct{}

func (coder) Code(roots [][]string) ([][]layerkey.Input, error) {
	return make([][]layerkey.Input, len(roots)), nil
}

// staging is the configuration of Virga's modules and a stager, whose apply builds platform on clustered, with the adapter in dir.
func staging(dir string, m *seam.Manifest) cli.Config {
	s := newStager()

	return cli.Config{
		Modules:  []module.Module{incusos.Module{}, cluster.Module{}, s},
		Topology: topology.Reference(),
		Layers:   []layer.Layer{cluster.Clustered, layer.New("platform", cluster.Clustered, s.apply.With(struct{}{}))},
		Dir:      dir,
		Code:     coder{},
		Seam:     m,
	}
}

// repositories are the adapters of a repository outside any git checkout, and of a checkout with a file of values no manifest names, by what refuses each.
func repositories(t *testing.T) map[string]string {
	t.Helper()

	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)

	outside, forgotten := t.TempDir(), t.TempDir()
	for _, repo := range []string{outside, forgotten} {
		write(t, filepath.Join(repo, "virga", "go.mod"), "module example.test/virga\n")
		write(t, filepath.Join(repo, "prod.auto.tfvars"), "production")
	}

	// Under git rebase --exec GIT_DIR names the developer's own repository.
	git := exec.CommandContext(t.Context(), "git", "init", "--quiet", forgotten)
	git.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "GIT_") })

	out, err := git.CombinedOutput()
	if err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}

	return map[string]string{
		outside + " isn't in a git checkout, and Virga stages only what git lists. Run git init there, nothing needs committing": filepath.Join(outside, "virga"),
		"prod.auto.tfvars holds values": filepath.Join(forgotten, "virga"),
	}
}

func TestASetupWhoseModuleNeedsASeamIsRefused(t *testing.T) {
	code, _, stderr := runWith(t, staging("", nil), "--help")
	if code != 2 || !strings.Contains(stderr, "module stager works on a copy of the repository, and the setup doesn't describe that copy") {
		t.Fatalf("a setup with no seam manifest = %d, %q, want 2 naming stager", code, stderr)
	}
}

func TestASetupWhoseModulesNeedNoSeamIsAccepted(t *testing.T) {
	code, _, stderr := virga(t, "--help")
	if code != 0 {
		t.Fatalf("a setup of Virga's modules with no seam manifest = %d, %q, want 0", code, stderr)
	}
}

func TestASeamThatDoesNotValidateIsRefused(t *testing.T) {
	m := &seam.Manifest{Root: "../elsewhere"}
	c := cli.Config{Modules: []module.Module{incusos.Module{}, cluster.Module{}}, Topology: topology.Reference(), Seam: m}

	code, _, stderr := runWith(t, c, "--help")
	if code != 2 || !strings.Contains(stderr, stagedcopy.Validate(*m).Error()) {
		t.Fatalf("a setup whose seam leaves the repository = %d, %q, want 2 with %v", code, stderr, stagedcopy.Validate(*m))
	}
}

func TestEnvCreateOutsideACheckoutIsRefused(t *testing.T) {
	storeReleases(t)

	host := fake.NewNode(t)
	clientConfig(t, "remotes:\n  virga:\n    addr: "+host.URL()+"\n", map[string]string{"virga": host.Certificate()})

	s := api.Server{}
	s.APIExtensions, s.Auth = []string{"projects", "storage"}, "trusted"
	host.Handle("/1.0", s)

	asked := func() bool {
		return slices.ContainsFunc(host.Requests(), func(request string) bool { return strings.Contains(request, "/1.0/storage-pools") })
	}

	adapters := repositories(t)

	for want, dir := range adapters {
		code, _, stderr := runWith(t, staging(dir, &seam.Manifest{}), "env", "create", "lab", "--release", "200", "--layer", "platform")
		if code != 2 || !strings.Contains(stderr, want) || asked() {
			t.Errorf("env create --layer platform = %d, %q, and the host saw %v, want 2 with %q and no pool asked for", code, stderr, host.Requests(), want)
		}
	}

	// The fake has no pool, so a create that isn't refused fails there.
	for want, dir := range adapters {
		code, _, stderr := runWith(t, staging(dir, &seam.Manifest{}), "env", "create", "lab", "--release", "200", "--layer", "clustered")
		if code != 1 || strings.Contains(stderr, want) || !asked() {
			t.Errorf("env create --layer clustered = %d, %q, want it to get as far as the pool", code, stderr)
		}
	}
}

func TestAnOperationOutsideACheckoutIsRefused(t *testing.T) {
	lab(t)

	for want, dir := range repositories(t) {
		code, _, stderr := runWith(t, staging(dir, &seam.Manifest{}), "stager", "apply", "--cluster", "lab", "--yes")
		if code != 2 || !strings.Contains(stderr, want) || len(records(t)) != 0 {
			t.Errorf("stager apply = %d, %q, with the records %+v, want 2 with %q and none", code, stderr, records(t), want)
		}
	}
}
