package seam

// User is a module whose steps work on the staged copy, which is the copy of
// your repository that Virga makes for a test. A module says so with the method
// StagedCopy, which does nothing and which nobody calls:
//
//	func (Module) StagedCopy() {}
//
// The method has three effects:
//
//   - A step of an operation gets a [Workspace] only when the module that owns
//     the operation, or a module that takes part in it, is a User.
//   - A setup with a User must have a [Manifest] in its Seam, or Virga refuses
//     to start.
//   - The files of the staged copy are part of the key of every layer that the
//     User helps to build. A layer is a saved state of an environment, and it
//     is stale when its key changes. So a change to your OpenTofu code makes
//     Virga build those layers again.
//
// Implement User on a module of your own when one of its steps calls the
// Workspace of [hosaka.cc/virga/plan.Action]. That is also the case for a step
// that another module adds to the plan of your module, as Entries of the tofu
// module does.
type User interface{ StagedCopy() }

// IsUser reports whether v implements [User].
func IsUser(v any) bool {
	_, ok := v.(User)

	return ok
}

// Workspace is one staged copy of your repository, ready for a tool such as
// tofu, together with a directory where the tool keeps files of its own. A step
// of a plan gets it from the Workspace of [hosaka.cc/virga/plan.Action], and
// only for an environment, which is a virtual cluster that Virga builds for
// tests:
//
//	w, err := a.Workspace(ctx)
//	if err != nil {
//		return err
//	}
//
//	defer func() { err = errors.Join(err, w.Close()) }()
//
// Each call makes the copy anew: Virga empties Dir, copies the repository again
// and writes the environment files. So what a step wrote into the copy is gone
// after the next call. Keep a file that a later step needs in Scratch.
//
// The step must call [Workspace.Close] when it is done.
type Workspace struct {
	// Dir is the directory of the staged copy, which has the top of your
	// repository.
	Dir string

	// Root is the directory of the OpenTofu root in the copy, which is Dir
	// with the Root of the manifest. Run the tool here.
	Root string

	// Scratch is a directory outside the copy. Virga doesn't empty it when
	// it makes the copy anew, so it keeps its files for the whole run of a
	// command or a test.
	Scratch string

	// Env is the environment for a process that reaches the cluster, in the
	// form of os.Environ. It is the environment of Virga with INCUS_CONF
	// set to a configuration of the Incus client that Virga wrote for this
	// workspace. In that configuration the cluster is the default remote,
	// under the Name of Facts. Env has no INCUS_REMOTE and no
	// INCUS_PROJECT.
	Env []string

	// Facts are the facts of the environment, as the environment files of
	// this copy got them.
	Facts Facts

	// Providers are the Providers of the manifest, which are the OpenTofu
	// providers that the code can use.
	Providers []string

	closed func() error
}

// NewWorkspace returns a workspace with the given Dir, Root, Scratch, Env and
// Facts, and with no Providers. It copies nothing and writes no file.
// [Workspace.Close] calls closed once, and a nil closed means that Close does
// nothing.
//
// Virga calls it after it made the staged copy. A unit test of a step can call
// it too, to give the step a directory that the test prepared:
//
//	w := seam.NewWorkspace(dir, dir, t.TempDir(), nil, seam.Facts{}, nil)
//	a := &plan.Action{
//		Workspace: func(context.Context) (*seam.Workspace, error) {
//			return w, nil
//		},
//	}
func NewWorkspace(dir, root, scratch string, env []string, f Facts, closed func() error) *Workspace {
	return &Workspace{Dir: dir, Root: root, Scratch: scratch, Env: env, Facts: f, closed: closed}
}

// Close removes the configuration of the Incus client that Virga wrote for the
// workspace. That configuration holds the client key of the cluster, so call
// Close when the step is done, also when the step fails. After Close, Env no
// longer leads to the cluster. The staged copy and Scratch stay.
//
// From the moment at which the context of the step ends, an interrupt doesn't
// end Virga until Close ran. This keeps the client key from staying on the
// disk.
//
// Only the first call does something. Each later call returns nil.
func (w *Workspace) Close() error {
	closed := w.closed
	w.closed = nil

	if closed == nil {
		return nil
	}

	return closed()
}
