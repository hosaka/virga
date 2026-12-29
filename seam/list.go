// Package seam has the seam, which is the one way in which Virga gives the
// OpenTofu code of your repository its inputs in a test.
//
// A test never runs tofu in your repository. Virga makes a copy of the
// repository, called the staged copy, and a module such as
// [hosaka.cc/virga/tofu] runs tofu there on an environment, which is a virtual
// cluster that Virga builds for tests. Virga copies your code as it is. But the
// values that the code gets for your real cluster are wrong for a virtual one,
// so the files that hold values get into a test in two other ways:
//
//   - An environment file has the values that differ from one cluster to the
//     next, such as addresses, drives and secrets. Virga never copies it. A
//     function of yours writes it for each staged copy, from the [Facts] of the
//     environment.
//   - The placement file says which member of the cluster runs what. Virga
//     copies it, and a test can change it in the copy with a [Placement].
//
// # What a module author does
//
// Write a [Manifest] in the virga/ directory of your repository. It names the
// environment files and the placement file. Then give it to the Seam of your
// [hosaka.cc/virga.Setup]:
//
//	var seamManifest = seam.Manifest{
//		Placement: "placement.auto.tfvars",
//		Providers: []string{"lxc/incus"},
//		Environment: []seam.File{
//			{Path: "environment.auto.tfvars", Write: environment},
//		},
//	}
//
//	func environment(f seam.Facts) ([]byte, error) {
//		return seam.Values(map[string]any{"remote": f.Name})
//	}
//
// Read [Manifest] first, and then [Facts] and [Values].
//
// If a module of your own works on the staged copy, the module implements
// [User], and its steps get a [Workspace]. Read those two for such a module.
//
// # The staged copy
//
// Virga builds the staged copy from the files that git lists for the
// repository. These are the files that git tracks and the files that git
// doesn't ignore, as they are in the working tree, so the copy has the changes
// that you didn't commit yet. Virga never opens a file that git ignores. It
// leaves out the environment files and the virga/ directory. The repository
// must be in a git checkout, and it can't have a submodule or another
// repository inside it.
//
// # What Virga calls
//
// Virga itself calls the functions that build the staged copy: [Locate],
// [List], [Manifest.Validate], [Manifest.Check], [Manifest.Staged],
// [Manifest.Stage], [Sum], [Read] and [CheckEdits]. A module author doesn't
// call them.
package seam

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// ErrNotACheckout is the error of a repository that git can't list, because the
// repository isn't in a git checkout or because git isn't on the path. [List]
// returns an error that wraps it and says which of the two it is.
var ErrNotACheckout = errors.New("not a git checkout")

// notACheckout is a refusal with its own wording that is still ErrNotACheckout.
type notACheckout string

func (e notACheckout) Error() string { return string(e) }

func (notACheckout) Unwrap() error { return ErrNotACheckout }

// localEnvVars are what git rev-parse --local-env-vars prints in any version of git, each of which could point git elsewhere.
var localEnvVars = []string{
	"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_CONFIG", "GIT_CONFIG_PARAMETERS", "GIT_CONFIG_COUNT",
	"GIT_OBJECT_DIRECTORY", "GIT_DIR", "GIT_WORK_TREE", "GIT_IMPLICIT_WORK_TREE", "GIT_GRAFT_FILE",
	"GIT_INDEX_FILE", "GIT_NO_REPLACE_OBJECTS", "GIT_REPLACE_REF_BASE", "GIT_PREFIX", "GIT_SHALLOW_FILE",
	"GIT_COMMON_DIR", "GIT_INTERNAL_SUPER_PREFIX",
}

// submoduleMode is the mode git's index gives a submodule.
const submoduleMode = "160000"

// Entry is one file or one symbolic link of a repository, as [List] found it.
type Entry struct {
	// Path is the path of the file, relative to the top of the repository,
	// with slashes between its elements.
	Path string

	// Mode is 0o644 for a regular file, 0o755 for a regular file that its
	// owner can execute, and fs.ModeSymlink for a link.
	Mode fs.FileMode

	// Link is the target of a link, as the link has it. It is "" for a
	// regular file.
	Link string
}

// Locate finds the repository that dir belongs to. It looks for a go.mod file
// in dir and then in each directory above it, and the first directory that has
// one is the virga/ directory, which is the Go module with the setup. repo is
// the absolute path of the directory above the virga/ directory, and adapter is
// the name of the virga/ directory in it. A dir of "" is the working directory.
//
// Locate returns an error when no directory has a go.mod file. It doesn't look
// at git.
func Locate(dir string) (repo, adapter string, err error) {
	start, err := filepath.Abs(dir)
	if err == nil {
		start, err = filepath.EvalSymlinks(start)
	}

	if err != nil {
		return "", "", fmt.Errorf("locating the adapter: %w", err)
	}

	for at := start; at != filepath.Dir(at); at = filepath.Dir(at) {
		_, err := os.Lstat(filepath.Join(at, "go.mod"))
		if err == nil {
			return filepath.Dir(at), filepath.Base(at), nil
		}

		if !errors.Is(err, fs.ErrNotExist) {
			return "", "", fmt.Errorf("locating the adapter: %w", err)
		}
	}

	return "", "", fmt.Errorf("no go.mod in %s or above it, so it isn't in an adapter's directory", start)
}

// List returns the files of the repository in the directory repo that git
// lists, sorted by path. These are the files that git tracks, and the files
// that git doesn't track and doesn't ignore. A file that the working tree no
// longer has is not in the result. List runs git ls-files and looks at each
// file, but it opens none.
//
// List returns an error that wraps [ErrNotACheckout] when repo isn't in a git
// checkout and when git isn't on the path. It also returns an error for:
//
//   - a submodule, or another repository inside repo
//   - a file that is neither a regular file nor a link
//   - a link whose target is absolute, leaves the repository or has ".." after
//     a name
//   - a warning of git, because the list can be wrong then
//   - a list without any file
//
// If ctx ends before git answered, List returns an error that wraps the error
// of ctx.
func List(ctx context.Context, repo string) ([]Entry, error) {
	paths, err := gitPaths(ctx, repo)
	if err != nil {
		return nil, err
	}

	entries := make([]Entry, 0, len(paths))

	for _, p := range paths {
		entry, ok, err := entryAt(repo, p)
		if err != nil {
			return nil, err
		}

		if ok {
			entries = append(entries, entry)
		}
	}

	if len(entries) == 0 {
		return nil, fmt.Errorf("git lists no file under %s. A checkout above it may ignore the directory, and git init there gives it a list of its own", repo)
	}

	return entries, nil
}

// gitPaths is every path git tracks or would add under repo, sorted, deleted ones included.
func gitPaths(ctx context.Context, repo string) ([]string, error) {
	git, err := exec.LookPath("git")
	if err != nil {
		return nil, notACheckout(fmt.Sprintf("Virga needs git to list %s, and it isn't on the path", repo))
	}

	tracked, err := lsFiles(ctx, git, repo, "--stage")
	if err != nil {
		return nil, err
	}

	paths, err := lsFiles(ctx, git, repo, "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}

	for _, p := range paths {
		// git ends a nested repository it doesn't track with a slash.
		nested, found := strings.CutSuffix(p, "/")
		if found {
			return nil, nestedRepository(nested)
		}
	}

	for _, line := range tracked {
		meta, p, _ := strings.Cut(line, "\t")
		if strings.HasPrefix(meta, submoduleMode) {
			return nil, fmt.Errorf("%s is a submodule, which Virga can't stage", p)
		}

		paths = append(paths, p)
	}

	// A conflicted path is listed once per stage.
	slices.Sort(paths)

	return slices.Compact(paths), nil
}

// lsFiles is what one git ls-files prints, refused when git warns, since the list may then be wrong.
func lsFiles(ctx context.Context, git, repo string, args ...string) ([]string, error) {
	var stdout, stderr bytes.Buffer

	cmd := exec.CommandContext(ctx, git, append([]string{"-C", repo, "ls-files", "-z"}, args...)...)
	cmd.Env = gitEnv()
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = time.Second // for a child that keeps the pipe open

	err := cmd.Run()
	warned := strings.TrimSpace(stderr.String())

	switch {
	case ctx.Err() != nil:
		return nil, fmt.Errorf("listing %s with git: %w", repo, ctx.Err())
	case err != nil && strings.Contains(warned, "not a git repository"):
		return nil, notACheckout(repo + " isn't in a git checkout, and Virga stages only what git lists. Run git init there, nothing needs committing")
	case err != nil:
		return nil, fmt.Errorf("listing %s with git: %w: %s", repo, err, warned)
	case warned != "":
		return nil, fmt.Errorf("git warned while listing %s, and Virga stages only a list git is sure of: %s", repo, warned)
	}

	return strings.FieldsFunc(stdout.String(), func(r rune) bool { return r == 0 }), nil
}

// gitEnv keeps the caller's git variables from pointing git at another checkout or tracing to stderr.
func gitEnv() []string {
	env := slices.DeleteFunc(os.Environ(), func(v string) bool {
		name, _, _ := strings.Cut(v, "=")

		return slices.Contains(localEnvVars, name) || strings.HasPrefix(name, "GIT_TRACE")
	})

	// The C locale keeps git's messages the ones lsFiles looks for.
	return append(env, "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C")
}

// entryAt is the entry at p, and false when the working tree has no file or link there.
func entryAt(repo, p string) (Entry, bool, error) {
	file := filepath.Join(repo, filepath.FromSlash(p))

	blocked, err := underNonDirectory(repo, p)
	if err != nil || blocked {
		return Entry{}, false, err
	}

	info, err := os.Lstat(file)
	if errors.Is(err, fs.ErrNotExist) {
		return Entry{}, false, nil
	}

	if err != nil {
		return Entry{}, false, fmt.Errorf("reading %s: %w", p, err)
	}

	switch mode := info.Mode(); {
	case mode.IsDir():
		return Entry{}, false, refuseRepository(file, p)
	case mode&fs.ModeSymlink != 0:
		return readLink(file, p)
	case !mode.IsRegular():
		return Entry{}, false, fmt.Errorf("%s is neither a regular file nor a link", p)
	case mode&0o100 != 0:
		return Entry{Path: p, Mode: 0o755}, true, nil
	default:
		return Entry{Path: p, Mode: 0o644}, true, nil
	}
}

// refuseRepository refuses a repository where a tracked path was, which git's untracked list leaves out.
func refuseRepository(dir, p string) error {
	_, err := os.Lstat(filepath.Join(dir, ".git"))

	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return fmt.Errorf("reading %s: %w", p, err)
	default:
		return nestedRepository(p)
	}
}

func nestedRepository(p string) error {
	return fmt.Errorf("%s is a nested repository, which Virga can't stage", p)
}

// underNonDirectory reports a link or a plain file where p has a directory, looking at nothing past it.
func underNonDirectory(repo, p string) (bool, error) {
	elements := strings.Split(p, "/")
	dir := repo

	for _, element := range elements[:len(elements)-1] {
		dir = filepath.Join(dir, element)

		info, err := os.Lstat(dir)
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}

		if err != nil {
			return false, fmt.Errorf("reading %s: %w", p, err)
		}

		if !info.IsDir() {
			return true, nil
		}
	}

	return false, nil
}

func readLink(file, p string) (Entry, bool, error) {
	target, err := os.Readlink(file)
	if err != nil {
		return Entry{}, false, fmt.Errorf("reading the link %s: %w", p, err)
	}

	joined := path.Join(path.Dir(p), filepath.ToSlash(target))
	if filepath.IsAbs(target) || joined == ".." || strings.HasPrefix(joined, "../") {
		return Entry{}, false, fmt.Errorf("the link %s points to %s, which is absolute or leaves the repository", p, target)
	}

	if climbsAfterName(filepath.ToSlash(target)) {
		return Entry{}, false, fmt.Errorf("the link %s points to %s, which has .. after a name and could leave the repository", p, target)
	}

	return Entry{Path: p, Mode: fs.ModeSymlink, Link: target}, true, nil
}

// climbsAfterName reports a .. that follows a name, which path.Join resolves wrongly when the name is a link.
func climbsAfterName(target string) bool {
	named := false

	for element := range strings.SplitSeq(target, "/") {
		switch element {
		case "", ".":
		case "..":
			if named {
				return true
			}

		default:
			named = true
		}
	}

	return false
}
