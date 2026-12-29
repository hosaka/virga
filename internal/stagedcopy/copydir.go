package stagedcopy

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// checkCopyDir refuses a dir that isn't the staged copy's own, since staging empties it.
func checkCopyDir(repo, dir string) error {
	info, err := os.Lstat(filepath.Clean(dir))

	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return fmt.Errorf("staging into %s: %w", dir, err)
	case !info.IsDir():
		return fmt.Errorf("%s isn't a directory, and the staged copy needs one of its own", dir)
	}

	_, err = os.Lstat(filepath.Join(dir, ".git"))

	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return fmt.Errorf("staging into %s: %w", dir, err)
	default:
		return fmt.Errorf("the staged copy %s has a .git, so it is a checkout and staging would empty it", dir)
	}

	realRepo, err := realPath(repo)
	if err != nil {
		return fmt.Errorf("staging %s: %w", repo, err)
	}

	realDir, err := realPath(dir)
	if err != nil {
		return fmt.Errorf("staging into %s: %w", dir, err)
	}

	if within(realRepo, realDir) || within(realDir, realRepo) {
		return fmt.Errorf("the repository %s and the staged copy %s overlap, and staging empties the copy", repo, dir)
	}

	// With the two swapped, repo is an earlier copy.
	if !inCheckout(realRepo) {
		return fmt.Errorf("%s isn't in a git checkout, so it isn't a repository to stage", repo)
	}

	return nil
}

// realPath is p with every link in it resolved, and the end that doesn't exist yet as it is.
func realPath(p string) (string, error) {
	p, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}

	resolved, err := filepath.EvalSymlinks(p)
	if !errors.Is(err, fs.ErrNotExist) {
		return resolved, err
	}

	parent, err := realPath(filepath.Dir(p))

	return filepath.Join(parent, filepath.Base(p)), err
}

// within reports a p that is dir or below it.
func within(p, dir string) bool {
	relative, err := filepath.Rel(dir, p)

	return err == nil && filepath.IsLocal(relative)
}

// inCheckout reports a .git in dir or above it.
func inCheckout(dir string) bool {
	for {
		_, err := os.Lstat(filepath.Join(dir, ".git"))
		if err == nil {
			return true
		}

		if dir == filepath.Dir(dir) {
			return false
		}

		dir = filepath.Dir(dir)
	}
}

// openEmptied opens dir, made when it's missing, with nothing left in it.
func openEmptied(dir string) (*os.Root, error) {
	err := os.MkdirAll(dir, 0o700)
	if err != nil {
		return nil, err
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}

	left, err := fs.ReadDir(root.FS(), ".")
	for _, entry := range left {
		err = errors.Join(err, root.RemoveAll(entry.Name()))
	}

	if err != nil {
		return nil, errors.Join(err, root.Close())
	}

	return root, nil
}
