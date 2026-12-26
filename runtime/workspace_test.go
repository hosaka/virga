package runtime_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"hosaka.cc/virga/env"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/runtime"
	"hosaka.cc/virga/seam"
	"hosaka.cc/virga/topology"
)

// adapterIn writes a repository with files and an adapter in virga/, and is the adapter's directory. It isn't a git checkout.
func adapterIn(t *testing.T, files map[string]string) string {
	t.Helper()

	repo := t.TempDir()
	write(t, filepath.Join(repo, "virga", "go.mod"), "module example.test/virga\n")

	for name, content := range files {
		write(t, filepath.Join(repo, name), content)
	}

	return filepath.Join(repo, "virga")
}

// checkout is adapterIn a git checkout, with the developer's git configuration out of the way.
func checkout(t *testing.T, files map[string]string) string {
	t.Helper()

	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)

	dir := adapterIn(t, files)

	// Under git rebase --exec GIT_DIR names the developer's own repository.
	git := exec.CommandContext(t.Context(), "git", "init", "--quiet", filepath.Dir(dir))
	git.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "GIT_") })

	out, err := git.CombinedOutput()
	if err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}

	return dir
}

// infra is the manifest of a root infra with a placement file and an environment file that has the cluster's name and address.
func infra() *seam.Manifest {
	return &seam.Manifest{Root: "infra", Placement: "placement.auto.tfvars", Environment: []seam.File{{Path: "environment.auto.tfvars", Write: nameAndAddress}}}
}

func nameAndAddress(f seam.Facts) ([]byte, error) {
	return []byte(f.Name + " at " + f.Address), nil
}

// infraFiles are the files of a repository that infra fits.
func infraFiles() map[string]string {
	return map[string]string{
		"infra/main.tf":                 "main",
		"infra/placement.auto.tfvars":   "app = \"node-1\"\n",
		"infra/environment.auto.tfvars": "production",
		"README.md":                     "read me",
	}
}

// doIn carries out an operation whose one step is do in a run of o.
func doIn(t *testing.T, o runtime.Options, do func(ctx context.Context, a *plan.Action) error) (*runtime.Run, *bytes.Buffer, error) {
	t.Helper()

	o.Modules = []module.Module{worldModule{w: newWorld()}}
	r, out := start(t, o)

	return r, out, r.Operate(t.Context(), runtime.Request{Name: "test.op", Intent: intent(func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "s", Do: do})
	})})
}

// oneStep is an operation whose one step is do, in which the modules takesPart holds for take part.
func oneStep(name string, do func(ctx context.Context, a *plan.Action) error, takesPart func(m module.Module) bool) *op.Operation[struct{}] {
	return op.New(op.Spec[struct{}]{
		Name:      name,
		Plan:      func(p *plan.Plan, _ *model.Cluster, _ struct{}) { p.Step(plan.Step{Name: "s", Do: do}) },
		TakesPart: takesPart,
	})
}

// stager is a module that works on the staged copy, owns apply and answers an opener's hook with the step do.
type stager struct {
	worldModule

	do    func(ctx context.Context, a *plan.Action) error
	apply *op.Operation[struct{}]
}

// newStager is a stager whose apply has the one step do.
func newStager(do func(ctx context.Context, a *plan.Action) error) stager {
	return stager{worldModule: worldModule{w: newWorld()}, do: do, apply: oneStep("apply", do, nil)}
}

func (stager) Name() string {
	return "stager"
}

func (stager) StagedCopy() {}

func (s stager) Operations() []op.Definition {
	return []op.Definition{s.apply}
}

// request runs apply with q's settings.
func (s stager) request(q runtime.Request) runtime.Request {
	q.Name, q.Intent = "stager.apply", s.apply.With(struct{}{})

	return q
}

func (s stager) Opened(p *plan.Plan) {
	p.Step(plan.Step{Name: "answer", Do: s.do})
}

// answerer is the hook of an opener's part in an operation.
type answerer interface {
	Opened(p *plan.Plan)
}

// opener is a module whose part in the operation opened has a hook of its own.
type opener struct{ worldModule }

func (opener) Name() string {
	return "opener"
}

func (opener) TakesPartThrough(_ op.Definition, m module.Module) bool {
	_, ok := m.(answerer)

	return ok
}

// opened is an operation in which an opener alone takes part directly.
var opened = op.New(op.Spec[struct{}]{
	Name: "opened",
	Plan: func(p *plan.Plan, _ *model.Cluster, _ struct{}) {
		for _, h := range plan.Hooks[answerer](p) {
			h.Opened(p)
		}
	},
	TakesPart: func(m module.Module) bool {
		_, ok := m.(opener)

		return ok
	},
})

func TestFactsOf(t *testing.T) {
	e := &env.Env{Name: "lab", ID: "1a2b3c4d", Release: "202612151427", Topology: topology.Reference(), Subnet: netip.MustParsePrefix("10.171.4.0/24")}
	facts := runtime.FactsOf(e)

	if facts.Name != "lab" || facts.Domain != "virga.test" || facts.Subnet != e.Subnet || facts.Gateway != e.Gateway() || facts.Release != e.Release || facts.Address != "" {
		t.Fatalf("FactsOf() = %+v, want the environment's name, domain, subnet, gateway and release and no address", facts)
	}

	if len(facts.Nodes) != len(e.Topology.Nodes) {
		t.Fatalf("FactsOf() has the nodes %+v, want the topology's", facts.Nodes)
	}

	for i, n := range facts.Nodes {
		name := e.Topology.Nodes[i].Name
		if n.Name != name || n.Address != e.NodeAddress(name).Addr() || n.MAC != e.MAC(name) || len(n.Drives) != 1 ||
			n.Drives["data"] != "/dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_incus_data" {
			t.Fatalf("FactsOf() has the node %+v, want %s with its address, MAC and drive", n, name)
		}
	}
}

func TestStagedGivesOneInputPerFile(t *testing.T) {
	if runtime.Staged(nil, "") != nil {
		t.Fatal("Staged(nil) isn't nil")
	}

	dir := checkout(t, infraFiles())
	repo := filepath.Dir(dir)

	inputs, roots, err := runtime.Staged(infra(), dir)(t.Context())
	if err != nil {
		t.Fatalf("Staged: %v", err)
	}

	entries, err := seam.List(t.Context(), repo)
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	var want []layer.Input

	for _, e := range entries {
		sum, err := seam.Sum(repo, e)
		if err != nil {
			t.Fatalf("Sum(%s): %v", e.Path, err)
		}

		if e.Path != "infra/environment.auto.tfvars" && e.Path != "virga/go.mod" {
			want = append(want, layer.Input{Name: "file " + e.Path, Hash: sum})
		}
	}

	if len(want) != 3 || !slices.Equal(inputs, want) || !slices.Equal(roots, infra().Packages()) {
		t.Fatalf("Staged() = %+v and the roots %q, want %+v and the manifest's packages", inputs, roots, want)
	}
}

func TestWorkspaceStages(t *testing.T) {
	target, tmp := served(t)
	dir := checkout(t, infraFiles())
	manifest := infra()
	manifest.Providers = []string{"lxc/incus"}
	o := runtime.Options{Target: target, Dir: dir, Seam: manifest, Facts: &seam.Facts{Name: "lab"}}

	_, _, err := doIn(t, o, func(ctx context.Context, a *plan.Action) error {
		first, err := a.Workspace(ctx)
		if err != nil {
			return err
		}

		if !slices.Equal(first.Providers, manifest.Providers) {
			t.Errorf("the workspace names the providers %q, want the manifest's %q", first.Providers, manifest.Providers)
		}

		base := filepath.Dir(first.Dir)
		if filepath.Base(first.Dir) != "copy" || filepath.Base(base) != "workspace" || first.Root != filepath.Join(first.Dir, "infra") || first.Scratch != filepath.Join(base, "scratch") {
			t.Errorf("the workspace is %+v, want copy and scratch in the run's workspace, and the root infra in the copy", first)
		}

		info, err := os.Stat(first.Scratch)
		if err != nil || info.Mode().Perm() != 0o700 {
			t.Errorf("the scratch is %v, %v, want mode 0700", info, err)
		}

		address := "https://" + target.Addresses["node-1"]

		environment, err := os.ReadFile(filepath.Join(first.Root, "environment.auto.tfvars"))
		if err != nil || first.Facts.Address != address || string(environment) != "lab at "+address {
			t.Errorf("the environment file is %q, %v, with the facts %+v, want lab at %s", environment, err, first.Facts, address)
		}

		i := slices.IndexFunc(first.Env, func(kv string) bool { return strings.HasPrefix(kv, "INCUS_CONF="+tmp) })
		if i < 0 || loadClientConfig(t, strings.TrimPrefix(first.Env[i], "INCUS_CONF=")).DefaultRemote != "lab" {
			t.Errorf("the environment is %q, want INCUS_CONF to name a configuration of lab in %s", first.Env, tmp)
		}

		write(t, filepath.Join(first.Scratch, "state"), "kept")
		write(t, filepath.Join(first.Dir, "left"), "gone")

		err = first.Close()
		if err != nil {
			return err
		}

		left, err := os.ReadDir(tmp)
		if err != nil || len(left) != 0 {
			t.Errorf("%s has %v, %v after Close, want the client configuration gone", tmp, left, err)
		}

		second, err := a.Workspace(ctx)
		if err != nil {
			return err
		}

		if exists(filepath.Join(second.Scratch, "state"))(nil) != nil || exists(filepath.Join(second.Dir, "left"))(nil) == nil {
			t.Errorf("a second staging lost the scratch's file or kept the copy's")
		}

		return second.Close()
	})
	if err != nil {
		t.Fatalf("Operate() = %v", err)
	}
}

func TestWorkspaceHoldsInterrupts(t *testing.T) {
	target, tmp := served(t)
	o := runtime.Options{Target: target, Dir: checkout(t, infraFiles()), Seam: infra(), Facts: &seam.Facts{Name: "lab"}}
	o.Modules = []module.Module{worldModule{w: newWorld()}}

	r, _ := start(t, o)
	ctx, cancel := context.WithCancel(t.Context())

	_ = r.Operate(ctx, runtime.Request{Name: "test.op", Intent: intent(func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "s", Do: func(ctx context.Context, a *plan.Action) error {
			w, err := a.Workspace(ctx)
			if err != nil {
				t.Errorf("Workspace: %v", err)

				return err
			}

			cancel()
			until(t, "the run holds interrupts", func() bool { return strings.Contains(runLog(t, r), "interrupts are held") })

			return w.Close()
		}})
	})})

	left, err := os.ReadDir(tmp)
	if err != nil || len(left) != 0 {
		t.Fatalf("%s has %v, %v, want the client configuration gone", tmp, left, err)
	}
}

func TestWorkspaceRefuses(t *testing.T) {
	for want, o := range map[string]runtime.Options{
		"this setup has no seam manifest":                                        {Target: lab(), Facts: &seam.Facts{}},
		"the workspace is staged for an environment, and home is a real cluster": {Target: &module.Target{Name: "home"}, Seam: infra()},
	} {
		r, _ := start(t, o)

		_, err := r.Workspace(t.Context())
		if err == nil || err.Error() != want || !plan.IsFinal(err) {
			t.Errorf("Workspace() = %v, want the final error %q", err, want)
		}
	}
}

func TestWorkspaceWithoutFacts(t *testing.T) {
	r, _ := start(t, runtime.Options{Target: lab(), Seam: infra()})

	_, err := r.Workspace(t.Context())

	want := "this run has no facts of environment lab, so its workspace can't be staged"
	if err == nil || err.Error() != want || !plan.IsFinal(err) {
		t.Fatalf("Workspace() = %v, want the final error %q", err, want)
	}
}

// hangingGit puts a git that sleeps first on the path.
func hangingGit(t *testing.T) {
	t.Helper()

	bin := t.TempDir()

	err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nexec sleep 60\n"), 0o700)
	if err != nil {
		t.Fatalf("writing git: %v", err)
	}

	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestStagedEndsWithItsContext(t *testing.T) {
	dir := checkout(t, infraFiles())
	s := newStager(nil)
	platform := layer.New("platform", layer.Installed, s.apply.With(struct{}{}))

	hangingGit(t)

	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(100*time.Millisecond, cancel)

	staged := runtime.Staged(infra(), dir)

	_, _, err := staged(ctx)
	if !errors.Is(err, context.Canceled) || runtime.Unstageable(err) {
		t.Fatalf("Staged() with a context that ended = %v, want context.Canceled and no refusal of the repository", err)
	}

	data := layer.Data{Topology: topology.Reference(), Staged: func() ([]layer.Input, []string, error) { return staged(ctx) }}

	_, err = layer.Wanted(platform, data, []module.Module{s}, coder{})
	if !errors.Is(err, context.Canceled) || errors.Is(err, layer.ErrNoStagedCopy) {
		t.Fatalf("Wanted() with a context that ended = %v, want context.Canceled and not ErrNoStagedCopy", err)
	}
}

func TestStagedGivesUpOnAGitThatHangs(t *testing.T) {
	dir := checkout(t, infraFiles())

	repo, err := filepath.EvalSymlinks(filepath.Dir(dir))
	if err != nil {
		t.Fatalf("EvalSymlinks: %v", err)
	}

	hangingGit(t)
	runtime.SetListDeadline(t, 200*time.Millisecond)

	_, _, err = runtime.Staged(infra(), dir)(t.Context())

	want := "listing " + repo + " with git took over 200ms"
	if err == nil || err.Error() != want || !runtime.Unstageable(err) {
		t.Fatalf("Staged() with a git that hangs = %v, want a refusal of the repository, %q", err, want)
	}
}

func TestAPanicInWriteLeavesNoConfiguration(t *testing.T) {
	target, tmp := served(t)
	manifest := infra()
	manifest.Environment[0].Write = func(seam.Facts) ([]byte, error) { panic("boom") }

	r, _ := start(t, runtime.Options{Target: target, Dir: checkout(t, infraFiles()), Seam: manifest, Facts: &seam.Facts{Name: "lab"}})

	recovered := func() (recovered any) {
		defer func() { recovered = recover() }()

		_, _ = r.Workspace(t.Context())

		return nil
	}()

	left, err := os.ReadDir(tmp)
	if recovered != "boom" || err != nil || len(left) != 0 {
		t.Fatalf("Workspace() panicked with %v and %s has %v, %v, want boom and the client configuration gone", recovered, tmp, left, err)
	}
}

// named is a module of a name with operations, which doesn't work on the staged copy.
type named struct {
	worldModule

	name string
	ops  []op.Definition
}

func (n named) Name() string {
	return n.name
}

func (n named) Operations() []op.Definition {
	return n.ops
}

func TestWorkspaceOfAnOperationWithoutAUser(t *testing.T) {
	run := oneStep("run", func(ctx context.Context, a *plan.Action) error {
		_, err := a.Workspace(ctx)

		return err
	}, func(m module.Module) bool { return m.Name() == "helper" })

	w := worldModule{w: newWorld()}
	owner, helper := named{worldModule: w, name: "owner", ops: []op.Definition{run}}, named{worldModule: w, name: "helper"}

	for name, tc := range map[string]struct {
		modules []module.Module
		says    string
	}{
		"alone":          {[]module.Module{owner}, "its module owner doesn't say so"},
		"with one in it": {[]module.Module{owner, helper}, "none of its modules owner and helper says so"},
	} {
		target, _ := served(t)
		target.ID = "env:lab:1"

		r, _ := start(t, runtime.Options{Target: target, Modules: tc.modules, Dir: checkout(t, infraFiles()), Seam: infra(), Facts: &seam.Facts{Name: "lab"}})

		err := r.Operate(t.Context(), runtime.Request{Name: "owner.run", Intent: run.With(struct{}{})})

		want := "owner.run works on the staged copy, and " + tc.says + ". The one that calls Workspace needs the method StagedCopy"
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: Operate() = %v, want %q", name, err, want)
		}

		if exists(filepath.Join(r.Dir, "workspace"))(nil) == nil {
			t.Errorf("%s: the run's directory has a workspace, want nothing staged", name)
		}
	}
}

func TestWorkspaceAppliesTheRunsPlacement(t *testing.T) {
	target, _ := served(t)
	o := runtime.Options{Target: target, Dir: checkout(t, infraFiles()), Seam: infra(), Facts: &seam.Facts{Name: "lab"}}

	r, _ := start(t, o)
	r.SetPlacement([]seam.Edit{{Name: "app", Member: "node-3"}})

	w, err := r.Workspace(t.Context())
	if err != nil {
		t.Fatalf("Workspace: %v", err)
	}

	t.Cleanup(func() { _ = w.Close() })

	placement, err := os.ReadFile(filepath.Join(w.Root, "placement.auto.tfvars"))
	if err != nil || string(placement) != "app = \"node-3\"\n" {
		t.Fatalf("the copy's placement file is %q, %v, want app on node-3", placement, err)
	}
}

func TestKept(t *testing.T) {
	target := lab()
	target.ID, target.Keeper = "env:lab:1", runtime.FileKeeper(t.TempDir())

	var before, after json.RawMessage

	_, _, err := doIn(t, runtime.Options{Target: target}, func(ctx context.Context, a *plan.Action) error {
		var err error

		before, err = a.Kept(ctx, "m")
		if err != nil {
			return err
		}

		err = a.Keep("m", struct{ N int }{1})
		if err != nil {
			return err
		}

		after, err = a.Kept(ctx, "m")

		return err
	})
	if err != nil || before != nil || string(after) != `{"N":1}` {
		t.Fatalf("Operate() = %v with m keeping %s, then %s, want nothing and then the document Keep saved", err, before, after)
	}
}

func TestAnOperationOfASeamUserChecksTheRepositoryFirst(t *testing.T) {
	dir := checkout(t, infraFiles())
	ran := 0
	do := func(context.Context, *plan.Action) error {
		ran++

		return errors.New("boom")
	}

	s := newStager(do)
	takesPart := oneStep("op", do, func(m module.Module) bool { return m.Name() == s.Name() }).With(struct{}{})
	takesNoPart := oneStep("op", do, nil).With(struct{}{})

	target := func() *module.Target {
		target := lab()
		target.ID = "env:lab:1"

		return target
	}

	state := t.TempDir()
	options := func(m *seam.Manifest) runtime.Options {
		return runtime.Options{Target: target(), Modules: []module.Module{s, opener{s.worldModule}}, Dir: dir, Seam: m}
	}

	// The repository fits, so the step runs, and nothing was staged for the check.
	first := options(infra())
	first.StateDir = state
	r, _ := start(t, first)

	err := r.Operate(t.Context(), s.request(runtime.Request{}))
	if err == nil || errors.Is(err, runtime.ErrRefused) || ran != 1 || exists(filepath.Join(r.Dir, "workspace"))(nil) == nil {
		t.Fatalf("Operate() on a repository that fits = %v after %d steps, want the step's failure and nothing staged", err, ran)
	}

	resumed := r.ID

	write(t, filepath.Join(filepath.Dir(dir), "infra", "prod.auto.tfvars"), "production")

	for name, q := range map[string]runtime.Request{
		"its own":                          s.request(runtime.Request{}),
		"a dry run":                        s.request(runtime.Request{DryRun: true}),
		"a resume":                         s.request(runtime.Request{Resume: resumed}),
		"it takes part in":                 {Name: "test.op", Intent: takesPart},
		"it takes part in through another": {Name: "test.op", Intent: opened.With(struct{}{})},
	} {
		o := options(infra())
		o.StateDir = t.TempDir()
		records := 0

		if q.Resume != "" {
			o.StateDir, records = state, 1
		}

		r, out := start(t, o)

		err := r.Operate(t.Context(), q)
		if !errors.Is(err, runtime.ErrRefused) || !strings.Contains(err.Error(), "infra/prod.auto.tfvars holds values") || ran != 1 {
			t.Errorf("%s: Operate() = %v with %d steps run, want it refused for the forgotten file and the first run's step alone", name, err, ran)
		}

		if strings.Contains(err.Error()+out.String(), "gate ") {
			t.Errorf("%s: Operate() = %v with the output %q, want no gate named, since the plan has none for it", name, err, out)
		}

		list, err := r.Records().List()
		if err != nil || len(list) != records || records == 1 && len(list[0].Runs) != 1 {
			t.Errorf("%s: the records are %+v, %v, want nothing written", name, list, err)
		}
	}

	// A failed gate refuses before the check.
	gated := op.New(op.Spec[struct{}]{
		Name: "op",
		Plan: func(p *plan.Plan, _ *model.Cluster, _ struct{}) {
			p.Gate("never", func(*model.Cluster) error { return errors.New("not here") })
		},
		TakesPart: func(m module.Module) bool { return m.Name() == s.Name() },
	}).With(struct{}{})

	r, _ = start(t, options(infra()))

	err = r.Operate(t.Context(), runtime.Request{Name: "test.op", Intent: gated})
	if !errors.Is(err, runtime.ErrRefused) || !strings.HasSuffix(err.Error(), "gate never: not here") {
		t.Errorf("Operate() with a gate that fails = %v, want the gate's refusal alone", err)
	}

	t.Setenv("PATH", "")

	r, _ = start(t, options(infra()))

	err = r.Operate(t.Context(), s.request(runtime.Request{}))
	if !errors.Is(err, runtime.ErrRefused) || !strings.Contains(err.Error(), "git") {
		t.Errorf("Operate() without git = %v, want it refused naming git", err)
	}

	// Neither needs git.
	for name, o := range map[string]struct {
		manifest *seam.Manifest
		q        runtime.Request
	}{
		"no such module takes part": {infra(), runtime.Request{Name: "test.op", Intent: takesNoPart}},
		"no manifest":               {nil, s.request(runtime.Request{})},
	} {
		before := ran
		r, _ = start(t, options(o.manifest))

		err = r.Operate(t.Context(), o.q)
		if errors.Is(err, runtime.ErrRefused) || ran != before+1 {
			t.Errorf("%s: Operate() without git = %v, want its step run", name, err)
		}
	}
}

func TestAModuleThatTakesPartThroughAnotherGetsItsWorkspace(t *testing.T) {
	target, _ := served(t)
	s := newStager(func(ctx context.Context, a *plan.Action) error {
		w, err := a.Workspace(ctx)
		if err != nil {
			return err
		}

		return errors.Join(exists(filepath.Join(w.Root, "environment.auto.tfvars"))(nil), w.Close())
	})

	r, _ := start(t, runtime.Options{Target: target, Modules: []module.Module{s, opener{s.worldModule}}, Dir: checkout(t, infraFiles()), Seam: infra(), Facts: &seam.Facts{Name: "lab"}})

	err := r.Operate(t.Context(), runtime.Request{Name: "test.opened", Intent: opened.With(struct{}{})})
	if err != nil {
		t.Fatalf("Operate() = %v, want the module's step given the staged copy", err)
	}
}

func TestARepositoryThatChangesAfterTheCheckFailsItsStep(t *testing.T) {
	dir := checkout(t, infraFiles())
	s := newStager(func(ctx context.Context, a *plan.Action) error {
		write(t, filepath.Join(filepath.Dir(dir), "infra", "prod.auto.tfvars"), "production")

		_, err := a.Workspace(ctx)

		return err
	})

	r, _ := start(t, runtime.Options{Target: lab(), Modules: []module.Module{s}, Dir: dir, Seam: infra(), Facts: &seam.Facts{Name: "lab"}})
	r.Target().ID = "env:lab:1"

	err := r.Operate(t.Context(), s.request(runtime.Request{}))
	if err == nil || errors.Is(err, runtime.ErrRefused) || !strings.Contains(err.Error(), "infra/prod.auto.tfvars holds values") || !strings.Contains(err.Error(), "is unfinished") {
		t.Fatalf("Operate() = %v, want the step failed and the operation unfinished", err)
	}
}

func TestCheckSeam(t *testing.T) {
	needs, other := []module.Module{newStager(nil)}, []module.Module{worldModule{}}

	for _, tc := range []struct {
		manifest *seam.Manifest
		modules  []module.Module
		want     string // "" for none
	}{
		{nil, other, ""},
		{nil, needs, "module stager works on the staged copy and the setup has no seam manifest"},
		{infra(), needs, ""},
		{&seam.Manifest{Root: "../elsewhere"}, other, "../elsewhere"},
	} {
		err := runtime.CheckSeam(tc.manifest, tc.modules)
		if (err == nil) != (tc.want == "") || err != nil && !strings.Contains(err.Error(), tc.want) {
			t.Errorf("CheckSeam(%+v) = %v, want %q", tc.manifest, err, tc.want)
		}
	}
}
