package runtime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/seam"
)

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
		_, user := each.(seam.User)
		if user {
			return fmt.Errorf("module %s works on the staged copy and the setup has no seam manifest", each.Name())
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

	entries, err := seam.List(ctx, repo)
	if err != nil {
		return "", nil, err
	}

	err = m.Check(entries)
	if err != nil {
		return "", nil, err
	}

	return repo, m.Staged(entries, adapter), nil
}

// Staged is layer.Data's: an input "file <path>" for each file that m stages from the repository of dir, and the packages that write the environment files. It is nil for a nil m.
func Staged(m *seam.Manifest, dir string) func() ([]layer.Input, []string, error) {
	if m == nil {
		return nil
	}

	return func() ([]layer.Input, []string, error) {
		repo, staged, err := Repository(context.Background(), m, dir)
		if err != nil {
			return nil, nil, unstageable{err}
		}

		inputs := make([]layer.Input, 0, len(staged))

		for _, e := range staged {
			sum, err := seam.Sum(repo, e)
			if err != nil {
				return nil, nil, unstageable{err}
			}

			inputs = append(inputs, layer.Input{Name: "file " + e.Path, Hash: sum})
		}

		return inputs, m.Packages(), nil
	}
}

// gateRepository adds the check of the repository to p's gates when a module that works on the staged copy owns d or takes part in it.
func (r *Run) gateRepository(ctx context.Context, p *plan.Plan, d op.Definition) {
	if r.manifest == nil || !slices.ContainsFunc(r.modules, func(m module.Module) bool { return stagesFor(m, d) }) {
		return
	}

	p.Gate("repository", func(*model.Cluster) error {
		_, _, err := Repository(ctx, r.manifest, r.commandDir)

		return err
	})
}

// stagesFor reports whether m works on the staged copy and owns d or takes part in it.
func stagesFor(m module.Module, d op.Definition) bool {
	_, user := m.(seam.User)
	_, _, owns := op.OwnerOf([]module.Module{m}, d)

	return user && (owns || d.TakesPart(m))
}

// SetPlacement gives the run the placement edits that each staging from now on makes, in place of the ones it had.
func (r *Run) SetPlacement(edits []seam.Edit) {
	r.placement = slices.Clone(edits)
}

// workspace stages the repository anew for the run's environment. Its error is final, since no observation tells whether a copy was made.
func (r *Run) workspace(ctx context.Context) (*seam.Workspace, error) {
	switch {
	case r.manifest == nil:
		return nil, plan.Final(errors.New("this setup has no seam manifest"))
	case !r.target.Virtual || r.facts == nil:
		return nil, plan.Final(fmt.Errorf("the workspace is staged for an environment, and %s is a real cluster", r.target.Name))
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
func (r *Run) stage(ctx context.Context) (*seam.Workspace, error) {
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

	facts := r.facts()
	facts.Address = addrs[0]

	err = r.manifest.Stage(repo, dir, staged, facts, r.placement)
	if err != nil {
		return nil, errors.Join(err, closed())
	}

	return seam.NewWorkspace(dir, filepath.Join(dir, filepath.FromSlash(r.manifest.Root)), scratch, ClientEnv(conf), facts, closed), nil
}
