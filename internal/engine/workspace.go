package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"hosaka.cc/virga/internal/layerkey"
	"hosaka.cc/virga/internal/stagedcopy"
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

// CheckSeam makes sure that the seam manifest m of a setup fits modules.
//
// If m is not nil, CheckSeam returns the error of its Validate, which doesn't
// look at a repository. If m is nil, it returns an error when one of modules
// works on the staged copy, which is a module that implements [seam.User]. Such
// a setup must have a manifest.
func CheckSeam(m *seam.Manifest, modules []module.Module) error {
	if m != nil {
		return stagedcopy.Validate(*m)
	}

	for _, each := range modules {
		if stagedcopy.IsUser(each) {
			return fmt.Errorf("module %s works on a copy of the repository, and the setup doesn't describe that copy. Set Seam in virga/main.go", each.Name())
		}
	}

	return nil
}

// Repository finds the repository that Virga makes the staged copy of. It
// returns the path of the repository and the files of it that the seam manifest
// m stages. It copies nothing.
//
// dir is the virga/ directory of the repository, or a directory in it. If dir
// is "", Repository starts from the working directory. The repository is the
// directory above the virga/ directory.
//
// Repository lists the files of the repository with git, which has 30 seconds
// for that. It returns an error when it finds no virga/ directory, when git
// fails, and when the list doesn't fit m. m must not be nil.
func Repository(ctx context.Context, m *seam.Manifest, dir string) (repo string, staged []stagedcopy.Entry, err error) {
	repo, adapter, err := stagedcopy.Locate(dir)
	if err != nil {
		return "", nil, err
	}

	entries, err := list(ctx, repo)
	if err != nil {
		return "", nil, err
	}

	err = stagedcopy.Check(*m, entries)
	if err != nil {
		return "", nil, err
	}

	return repo, stagedcopy.Staged(*m, entries, adapter), nil
}

// list is stagedcopy.List within listDeadline. A ctx that ended is the error, whether or not git was out of time too.
func list(ctx context.Context, repo string) ([]stagedcopy.Entry, error) {
	bounded, cancel := context.WithTimeout(ctx, listDeadline)
	defer cancel()

	entries, err := stagedcopy.List(bounded, repo)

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
func fileInput(e stagedcopy.Entry, sum string) layerkey.Input {
	return layerkey.Input{Name: filePrefix + e.Path, Hash: sum}
}

// Staged returns the function for the Staged of [Layers]. m is the seam
// manifest of the setup, and dir is as in [Repository]. Staged returns nil when
// m is nil, which is the right value for a setup without a seam manifest.
//
// The function reads the repository on each call. It returns an input for each
// file that m stages, with the name "file <path>" and the hash of the file. It
// also returns the import paths of the packages that write the environment
// files into the staged copy. The key of each layer that needs the staged copy
// is made of both.
func Staged(m *seam.Manifest, dir string) func(ctx context.Context) ([]layerkey.Input, []string, error) {
	if m == nil {
		return nil
	}

	return func(ctx context.Context) ([]layerkey.Input, []string, error) {
		inputs, err := stagedInputs(ctx, m, dir)

		switch {
		case ctx.Err() != nil:
			return nil, nil, ctx.Err()
		case err != nil:
			return nil, nil, unstageable{err}
		}

		return inputs, stagedcopy.Packages(*m), nil
	}
}

// stagedInputs is an input for each file that m stages from the repository of dir, until ctx ends.
func stagedInputs(ctx context.Context, m *seam.Manifest, dir string) ([]layerkey.Input, error) {
	repo, staged, err := Repository(ctx, m, dir)
	if err != nil {
		return nil, err
	}

	inputs := make([]layerkey.Input, 0, len(staged))

	for _, e := range staged {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		sum, err := stagedcopy.Sum(repo, e)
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
	return stagedcopy.IsUser(m)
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

// SetPlacement sets the placement edits of the run. A placement edit sets one
// placement attribute to a member of the cluster. From now on Virga makes these
// edits in the placement file of each staged copy of this run, in place of the
// edits that the run had before. The run keeps a copy of edits.
func (r *Run) SetPlacement(edits []seam.Edit) {
	r.placement = slices.Clone(edits)
}

// Placement returns a copy of the placement edits that Virga makes in each
// staged copy of this run, as [Run.SetPlacement] set them.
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

	sums, err := stagedcopy.Stage(*r.manifest, repo, dir, staged, facts, r.placement)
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
func (r *Run) holdToKey(staged []stagedcopy.Entry, sums []string) error {
	if r.building == nil {
		return nil
	}

	copied := *r.building
	copied.Inputs = slices.DeleteFunc(slices.Clone(copied.Inputs), func(in layerkey.Input) bool { return strings.HasPrefix(in.Name, filePrefix) })

	for i, e := range staged {
		copied.Inputs = append(copied.Inputs, fileInput(e, sums[i]))
	}

	changed := layerkey.Diff(*r.building, copied)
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

	_, commands, err := layerkey.Data{Dir: r.commandDir, Bound: r.boundFiles()}.Command(r.modules, o)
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
