package seam

// User is a module whose steps work on the staged copy, which is then data of every layer the module helps build.
type User interface{ StagedCopy() }

// IsUser reports whether v is a User.
func IsUser(v any) bool {
	_, ok := v.(User)

	return ok
}

// Workspace is a run's staged copy and the directory beside it that a tool keeps its own files in.
type Workspace struct {
	Dir       string   // the staged repository
	Root      string   // the root in it, where the tool runs
	Scratch   string   // kept across the run's stagings
	Env       []string // the environment of a process that reaches the cluster
	Facts     Facts
	Providers []string // the providers the manifest names

	closed func() error
}

// NewWorkspace is a workspace that names no provider and whose Close runs closed, nil for nothing to run.
func NewWorkspace(dir, root, scratch string, env []string, f Facts, closed func() error) *Workspace {
	return &Workspace{Dir: dir, Root: root, Scratch: scratch, Env: env, Facts: f, closed: closed}
}

// Close gives up what the workspace's environment needed, the first time it's called.
func (w *Workspace) Close() error {
	closed := w.closed
	w.closed = nil

	if closed == nil {
		return nil
	}

	return closed()
}
