package runtime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/seam"
)

// filePrefix and a path make the name of the input that is a staged file.
const filePrefix = "file "

// namedChanges is how many of a repository's changed files an error names.
const namedChanges = 3

// listDeadline is how long git may take to list a repository, which tests shorten.
var listDeadline = 30 * time.Second

// unstageable is why a repository can't be staged, with the refusal's own text.
type unstageable struct {
	error
}

func (u unstageable) Unwrap() error {
	return u.error
}

// CheckSeam refuses a setup whose manifest m doesn't hold whatever the repository, or that has none while one of modules works on the staged copy.
func CheckSeam(m *seam.Manifest, modules []module.Module) error {
	if m != nil {
		return m.Validate()
	}

	for _, each := range modules {
		if seam.IsUser(each) {
			return fmt.Errorf("module %s works on a copy of the repository, and the setup doesn't describe that copy. Set Seam in virga/main.go", each.Name())
		}
	}

	return nil
}

// Repository is the repository whose adapter is at or above dir, "" for the working directory, and the files of it that m stages, once git's list has passed m's check. It copies nothing.
func Repository(ctx context.Context, m *seam.Manifest, dir string) (repo string, staged []seam.Entry, err error) {
	repo, adapter, err := seam.Locate(dir)
	if err != nil {
		return "", nil, err
	}

	entries, err := list(ctx, repo)
	if err != nil {
		return "", nil, err
	}

	err = m.Check(entries)
	if err != nil {
		return "", nil, err
	}

	return repo, m.Staged(entries, adapter), nil
}

// list is seam.List within listDeadline. A ctx that ended is the error, whether or not git was out of time too.
func list(ctx context.Context, repo string) ([]seam.Entry, error) {
	bounded, cancel := context.WithTimeout(ctx, listDeadline)
	defer cancel()

	entries, err := seam.List(bounded, repo)

	switch {
	case err == nil:
		return entries, nil
	case ctx.Err() != nil:
		return nil, fmt.Errorf("listing %s with git: %w", repo, ctx.Err())
	case bounded.Err() != nil:
		return nil, fmt.Errorf("listing %s with git took over %s", repo, listDeadline)
	default:
		return nil, err
	}
}

// fileInput is the input of a layer's key that is the staged file e with the hash sum.
func fileInput(e seam.Entry, sum string) layer.Input {
	return layer.Input{Name: filePrefix + e.Path, Hash: sum}
}

// Staged is Layers.Staged: an input "file <path>" for each file that m stages from the repository of dir, and the packages that write the environment files. It is nil for a nil m.
func Staged(m *seam.Manifest, dir string) func(ctx context.Context) ([]layer.Input, []string, error) {
	if m == nil {
		return nil
	}

	return func(ctx context.Context) ([]layer.Input, []string, error) {
		inputs, err := stagedInputs(ctx, m, dir)

		switch {
		case ctx.Err() != nil:
			return nil, nil, ctx.Err()
		case err != nil:
			return nil, nil, unstageable{err}
		}

		return inputs, m.Packages(), nil
	}
}

// stagedInputs is an input for each file that m stages from the repository of dir, until ctx ends.
func stagedInputs(ctx context.Context, m *seam.Manifest, dir string) ([]layer.Input, error) {
	repo, staged, err := Repository(ctx, m, dir)
	if err != nil {
		return nil, err
	}

	inputs := make([]layer.Input, 0, len(staged))

	for _, e := range staged {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		sum, err := seam.Sum(repo, e)
		if err != nil {
			return nil, err
		}

		inputs = append(inputs, fileInput(e, sum))
	}

	return inputs, nil
}

// checkRepository refuses d when a module that works on the staged copy owns it or takes part in it and the repository can't be staged.
func (r *Run) checkRepository(ctx context.Context, d op.Definition) error {
	if r.manifest == nil || !slices.ContainsFunc(op.Working(r.modules, d), isUser) {
		return nil
	}

	_, _, err := Repository(ctx, r.manifest, r.commandDir)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRefused, err)
	}

	return nil
}

func isUser(m module.Module) bool {
	return seam.IsUser(m)
}

// checkUser refuses a workspace to the running operation when none of its modules works on the staged copy.
func (r *Run) checkUser() error {
	_, name, ok := op.OwnerOf(r.modules, r.running)
	if !ok {
		return nil
	}

	working := op.Working(r.modules, r.running)
	if slices.ContainsFunc(working, isUser) {
		return nil
	}

	return fmt.Errorf("%s works on the staged copy, and %s. The one that calls Workspace needs the method StagedCopy", name, noneSays(working))
}

// noneSays says of an operation's modules that none of them works on the staged copy.
func noneSays(working []module.Module) string {
	names := make([]string, len(working))
	for i, m := range working {
		names[i] = m.Name()
	}

	last := len(names) - 1
	if last == 0 {
		return "its module " + names[0] + " doesn't say so"
	}

	return "none of its modules " + strings.Join(names[:last], ", ") + " and " + names[last] + " says so"
}

// SetPlacement gives the run the placement edits that each staging from now on makes, in place of the ones it had.
func (r *Run) SetPlacement(edits []seam.Edit) {
	r.placement = slices.Clone(edits)
}

// Placement is the placement edits that each staging makes.
func (r *Run) Placement() []seam.Edit {
	return slices.Clone(r.placement)
}

// workspace stages the repository anew for the run's environment. Its error is final, since no observation tells whether a copy was made.
func (r *Run) workspace(ctx context.Context) (*seam.Workspace, error) {
	switch {
	case r.manifest == nil:
		return nil, plan.Final(errors.New("this setup has no seam manifest"))
	case !r.target.Virtual:
		return nil, plan.Final(fmt.Errorf("the workspace is staged for an environment, and %s is a real cluster", r.target.Name))
	case r.facts == nil:
		return nil, plan.Final(fmt.Errorf("this run has no facts of environment %s, so its workspace can't be staged", r.target.Name))
	}

	err := r.checkUser()
	if err != nil {
		return nil, plan.Final(err)
	}

	w, err := r.stage(ctx)
	if errors.Is(err, ErrRefused) {
		// The operation has its record by now.
		err = afterChange(err)
	}

	if err != nil {
		return nil, plan.Final(fmt.Errorf("staging the workspace: %w", err))
	}

	return w, nil
}

// stage fills the run's workspace/copy from the repository, beside a workspace/scratch it leaves as it is, and writes a client configuration that the workspace's Close removes. Once ctx ends it holds interrupts until the configuration is gone.
func (r *Run) stage(ctx context.Context) (w *seam.Workspace, err error) {
	repo, staged, err := Repository(ctx, r.manifest, r.commandDir)
	if err != nil {
		return nil, err
	}

	dir, scratch := filepath.Join(r.Dir, "workspace", "copy"), filepath.Join(r.Dir, "workspace", "scratch")

	err = os.MkdirAll(scratch, 0o700)
	if err != nil {
		return nil, err
	}

	c, err := r.Observe(ctx)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	if err != nil {
		return nil, err
	}

	release := r.holdInterrupts(ctx)

	conf, addrs, err := clientConfig(ctx, r.target, c)
	if err != nil {
		release()

		return nil, err
	}

	closed := func() error {
		defer release()

		return removeClientConfig(conf, r.target)
	}

	// A failure, a panic in an environment file's Write included, leaves no workspace whose Close would run this.
	defer func() {
		if w == nil {
			err = errors.Join(err, closed())
		}
	}()

	facts := r.facts()
	facts.Address = addrs[0]

	sums, err := r.manifest.Stage(repo, dir, staged, facts, r.placement)
	if err == nil {
		err = r.holdToKey(staged, sums)
	}

	if err != nil {
		return nil, err
	}

	w = seam.NewWorkspace(dir, filepath.Join(dir, filepath.FromSlash(r.manifest.Root)), scratch, ClientEnv(conf), facts, closed)
	w.Providers = r.manifest.Providers

	return w, nil
}

// holdToKey fails when what was staged, with the hashes it was copied with, isn't what the key of the layer being built is made of. Outside a layer's build it holds nothing.
func (r *Run) holdToKey(staged []seam.Entry, sums []string) error {
	if r.building == nil {
		return nil
	}

	copied := *r.building
	copied.Inputs = slices.DeleteFunc(slices.Clone(copied.Inputs), func(in layer.Input) bool { return strings.HasPrefix(in.Name, filePrefix) })

	for i, e := range staged {
		copied.Inputs = append(copied.Inputs, fileInput(e, sums[i]))
	}

	changed := layer.Diff(*r.building, copied)
	if len(changed) == 0 {
		return nil
	}

	named := strings.Join(changed[:min(len(changed), namedChanges)], ", ")
	if len(changed) > namedChanges {
		named += fmt.Sprintf(" and %d more", len(changed)-namedChanges)
	}

	return r.sinceKey(named, "nothing was applied from the copy")
}

// holdCommand fails when the command that carries the operation o out isn't one the key of the layer being built is made of. Outside a layer's build it holds nothing.
func (r *Run) holdCommand(o op.Definition) error {
	if r.building == nil {
		return nil
	}

	_, commands, err := layer.Data{Dir: r.commandDir, Bound: r.boundFiles()}.Command(r.modules, o)
	if err != nil {
		return err
	}

	for _, c := range commands {
		if !slices.Contains(r.building.Inputs, c) {
			return r.sinceKey(c.Name+" changed", "it wasn't run")
		}
	}

	return nil
}

// sinceKey is the failure of a layer's build that met something else than its key has: what changed, what wasn't done because of it and the ways out. virga env rebuild is none for a run with a bound command, since it knows no binding and would build another layer.
func (r *Run) sinceKey(changed, undone string) error {
	again := "Run virga test again"
	if len(r.bound) == 0 {
		again += ", or virga env rebuild " + r.building.Layer
	}

	return fmt.Errorf("%s since the layer's key was taken, so %s. %s", changed, undone, again)
}
