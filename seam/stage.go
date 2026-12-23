package seam

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
)

// Stage makes dir the staged copy: the staged files of repo, the environment files written from f, and the edits made in the placement file.
func (m Manifest) Stage(repo, dir string, staged []Entry, f Facts, edits []Edit) error {
	if len(edits) > 0 && m.Placement == "" {
		return errors.New("the seam manifest names no placement file")
	}

	from, err := os.OpenRoot(repo)
	if err != nil {
		return fmt.Errorf("opening the repository: %w", err)
	}

	defer func() { _ = from.Close() }()

	to, err := openEmptied(dir)
	if err != nil {
		return fmt.Errorf("emptying the staged copy: %w", err)
	}

	defer func() { _ = to.Close() }()

	for _, e := range staged {
		err := copyEntry(from, to, e)
		if err != nil {
			return err
		}
	}

	for _, file := range m.Environment {
		name := path.Join(m.Root, file.Path)

		content, err := file.Write(f)
		if err != nil {
			return fmt.Errorf("writing %s from the facts: %w", name, err)
		}

		err = create(to, name, 0o600, bytes.NewReader(content))
		if err != nil {
			return err
		}
	}

	if len(edits) == 0 {
		return nil
	}

	return editFile(to, path.Join(m.Root, m.Placement), edits)
}

// Sum is the hash of a staged file: its mode and content, or a link's target.
func Sum(repo string, e Entry) (string, error) {
	from, err := os.OpenRoot(repo)
	if err != nil {
		return "", fmt.Errorf("opening the repository: %w", err)
	}

	defer func() { _ = from.Close() }()

	sum := sha256.New()
	_, _ = fmt.Fprintf(sum, "%o\x00%s\x00", e.Mode, e.Link)

	if e.Mode == fs.ModeSymlink {
		_, err := lstatEntry(from, e)
		if err != nil {
			return "", err
		}

		return hex.EncodeToString(sum.Sum(nil)), nil
	}

	file, err := openEntry(from, e)
	if err != nil {
		return "", err
	}

	defer file.Close()

	_, err = io.Copy(sum, file)
	if err != nil {
		return "", fmt.Errorf("reading %s: %w", e.Path, err)
	}

	return hex.EncodeToString(sum.Sum(nil)), nil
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

func copyEntry(from, to *os.Root, e Entry) error {
	if e.Mode == fs.ModeSymlink {
		_, err := lstatEntry(from, e)
		if err != nil {
			return err
		}

		err = to.MkdirAll(path.Dir(e.Path), 0o700)
		if err == nil {
			err = to.Symlink(e.Link, e.Path)
		}

		if err != nil {
			return fmt.Errorf("staging the link %s: %w", e.Path, err)
		}

		return nil
	}

	file, err := openEntry(from, e)
	if err != nil {
		return err
	}

	defer file.Close()

	return create(to, e.Path, e.Mode, file)
}

// openEntry opens the regular file e lists.
func openEntry(repo *os.Root, e Entry) (*os.File, error) {
	listed, err := lstatEntry(repo, e)
	if err != nil {
		return nil, err
	}

	file, err := repo.Open(e.Path)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", e.Path, err)
	}

	opened, err := file.Stat()
	if err != nil {
		file.Close()

		return nil, fmt.Errorf("reading %s: %w", e.Path, err)
	}

	// Open follows a link put there since.
	if !os.SameFile(listed, opened) {
		file.Close()

		return nil, changed(e)
	}

	return file, nil
}

// lstatEntry is what is at e's path, refused when the list no longer describes it.
func lstatEntry(repo *os.Root, e Entry) (fs.FileInfo, error) {
	blocked, err := underNonDirectory(repo.Name(), e.Path)
	if err != nil {
		return nil, err
	}

	if blocked {
		return nil, changed(e)
	}

	info, err := repo.Lstat(e.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, changed(e)
	}

	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", e.Path, err)
	}

	if info.Mode().Type() != e.Mode.Type() {
		return nil, changed(e)
	}

	if e.Mode != fs.ModeSymlink {
		return info, nil
	}

	target, err := repo.Readlink(e.Path)
	if err != nil {
		return nil, fmt.Errorf("reading the link %s: %w", e.Path, err)
	}

	if target != e.Link {
		return nil, changed(e)
	}

	return info, nil
}

func changed(e Entry) error { return fmt.Errorf("%s changed while it was staged", e.Path) }

// create writes a file the staged copy doesn't have yet.
func create(to *os.Root, name string, mode fs.FileMode, content io.Reader) error {
	err := to.MkdirAll(path.Dir(name), 0o700)
	if err != nil {
		return fmt.Errorf("staging %s: %w", name, err)
	}

	file, err := to.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return fmt.Errorf("staging %s: %w", name, err)
	}

	_, err = io.Copy(file, content)
	// The umask took bits from the mode it was made with.
	err = errors.Join(err, file.Chmod(mode), file.Close())
	if err != nil {
		return fmt.Errorf("staging %s: %w", name, err)
	}

	return nil
}

// editFile makes the edits in the copy's placement file.
func editFile(to *os.Root, name string, edits []Edit) error {
	content, err := to.ReadFile(name)
	if err != nil {
		return fmt.Errorf("editing %s: %w", name, err)
	}

	edited, err := edit(name, content, edits)
	if err != nil {
		return err
	}

	err = to.WriteFile(name, edited, 0o600)
	if err != nil {
		return fmt.Errorf("editing %s: %w", name, err)
	}

	return nil
}
