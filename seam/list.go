// Package seam reads a user's repository as git sees it, so no file git ignores is ever opened.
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
	"syscall"
)

// ErrNotACheckout means the repository isn't in a git checkout, or git isn't on the path.
var ErrNotACheckout = errors.New("not a git checkout")

// notACheckout is a refusal with its own wording that is still ErrNotACheckout.
type notACheckout string

func (e notACheckout) Error() string { return string(e) }

func (notACheckout) Unwrap() error { return ErrNotACheckout }

// Entry is a file git lists.
type Entry struct {
	Path string      // slash-separated, relative to the repository
	Mode fs.FileMode // 0o644 or 0o755, or fs.ModeSymlink
	Link string      // a link's target
}

// Locate is the repository and the adapter's directory in it, from dir, "" for the working directory.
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

// List is every file of repo git would commit, sorted by path.
func List(ctx context.Context, repo string) ([]Entry, error) {
	paths, err := gitPaths(ctx, repo)
	if err != nil {
		return nil, err
	}

	entries := make([]Entry, 0, len(paths))

	for _, p := range paths {
		entry, ok, err := read(repo, p)
		if err != nil {
			return nil, err
		}

		if ok {
			entries = append(entries, entry)
		}
	}

	return entries, nil
}

// gitPaths is what git would commit under repo, sorted, including files deleted since the last commit.
func gitPaths(ctx context.Context, repo string) ([]string, error) {
	git, err := exec.LookPath("git")
	if err != nil {
		return nil, notACheckout(fmt.Sprintf("Virga needs git to list %s, and it isn't on the path", repo))
	}

	var stdout, stderr bytes.Buffer

	cmd := exec.CommandContext(ctx, git, "-C", repo, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	cmd.Env = gitEnv()
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	err = cmd.Run()
	if err != nil {
		if strings.Contains(stderr.String(), "not a git repository") {
			return nil, notACheckout(repo + " isn't in a git checkout, and Virga stages only what git lists. Run git init there, nothing needs committing")
		}

		return nil, fmt.Errorf("listing %s with git: %w: %s", repo, err, strings.TrimSpace(stderr.String()))
	}

	paths := strings.FieldsFunc(stdout.String(), func(r rune) bool { return r == 0 })
	slices.Sort(paths)

	return slices.Compact(paths), nil
}

// gitEnv keeps the caller's git variables from pointing git at another checkout.
func gitEnv() []string {
	env := slices.DeleteFunc(os.Environ(), func(v string) bool {
		name, _, _ := strings.Cut(v, "=")

		return slices.Contains([]string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_PREFIX"}, name)
	})

	// The C locale keeps git's messages the ones gitPaths looks for.
	return append(env, "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C")
}

// read is the entry at p, and false when the working tree no longer has it.
func read(repo, p string) (Entry, bool, error) {
	// git ends a nested repository it doesn't track with a slash.
	p = strings.TrimSuffix(p, "/")
	file := filepath.Join(repo, filepath.FromSlash(p))

	linked, err := behindLink(repo, p)
	if err != nil || linked {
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
		return Entry{}, false, fmt.Errorf("%s is a submodule or a nested repository, which Virga can't stage", p)
	case mode&fs.ModeSymlink != 0:
		return readLink(file, p)
	case !mode.IsRegular():
		return Entry{}, false, fmt.Errorf("%s is neither a regular file nor a link", p)
	case mode&0o111 != 0:
		return Entry{Path: p, Mode: 0o755}, true, nil
	default:
		return Entry{Path: p, Mode: 0o644}, true, nil
	}
}

// behindLink reports a link or a file where p has a directory, which git counts as p being deleted.
func behindLink(repo, p string) (bool, error) {
	for dir := path.Dir(p); dir != "."; dir = path.Dir(dir) {
		info, err := os.Lstat(filepath.Join(repo, filepath.FromSlash(dir)))

		switch {
		case errors.Is(err, fs.ErrNotExist):
		case errors.Is(err, syscall.ENOTDIR):
			return true, nil
		case err != nil:
			return false, fmt.Errorf("reading %s: %w", dir, err)
		case !info.IsDir():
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
