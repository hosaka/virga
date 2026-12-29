package stagedcopy

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path"

	"hosaka.cc/virga/seam"
)

// Stage makes the directory dir the staged copy of the repository repo. It
// deletes everything in dir, or creates dir. Then it copies each of staged,
// writes each environment file from the facts f, and makes edits in the copy of
// the placement file. staged is the result of [Staged].
//
// sums has the hash of each of staged, in the same order, as [Sum] returns it.
// Stage takes the hash from the bytes that it copies, before it makes the
// edits. So the caller knows exactly which content is in the copy.
//
// Stage refuses, with nothing changed, when:
//
//   - edits has an element and the manifest names no placement file
//   - staged has no file under the Root
//   - dir is not a directory, has a .git, or overlaps with repo
//   - repo is not in a git checkout
//
// Stage follows no link in repo. If a file changed its kind since git listed
// it, Stage returns an error. After an error that comes later than the
// refusals, dir can have a part of the copy.
func Stage(m seam.Manifest, repo, dir string, staged []Entry, f seam.Facts, edits []seam.Edit) (sums []string, err error) {
	if len(edits) > 0 && m.Placement == "" {
		return nil, errors.New("the seam manifest names no placement file")
	}

	root := path.Clean(m.Root)
	if !anyUnder(staged, root) {
		return nil, fmt.Errorf("nothing under %s is staged", root)
	}

	err = checkCopyDir(repo, dir)
	if err != nil {
		return nil, err
	}

	from, err := openRepo(repo)
	if err != nil {
		return nil, err
	}

	defer from.Close()

	to, err := openEmptied(dir)
	if err != nil {
		return nil, fmt.Errorf("emptying the staged copy: %w", err)
	}

	defer func() { _ = to.Close() }()

	for _, e := range staged {
		sum, err := copyEntry(from, to, e)
		if err != nil {
			return nil, err
		}

		sums = append(sums, sum)
	}

	for _, file := range m.Environment {
		name := path.Join(m.Root, file.Path)

		content, err := file.Write(f)
		if err != nil {
			return nil, fmt.Errorf("writing %s from the facts: %w", name, err)
		}

		err = create(to, name, 0o600, bytes.NewReader(content))
		if err != nil {
			return nil, err
		}
	}

	if len(edits) == 0 {
		return sums, nil
	}

	return sums, editFile(to, path.Join(m.Root, m.Placement), edits)
}

// Read returns the content of the regular file e in the repository repo. e is
// an entry from [List]. Read follows no link on the way to the file. It returns
// an error when the file is no longer a regular file with the mode that e has.
func Read(repo string, e Entry) ([]byte, error) {
	from, err := openRepo(repo)
	if err != nil {
		return nil, err
	}

	defer from.Close()

	file, err := openEntry(from, e)
	if err != nil {
		return nil, err
	}

	defer file.Close()

	content, err := io.ReadAll(file)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", e.Path, err)
	}

	return content, nil
}

// Sum returns the hash of the entry e in the repository repo, as SHA-256 in
// hexadecimal. For a regular file, the hash is of the mode and the content. For
// a link, it is of the target that e has, and Sum reads no file behind the
// link.
//
// Sum follows no link on the way to the file. It returns an error when the file
// changed its kind, its mode or the target of its link since [List] found it.
func Sum(repo string, e Entry) (string, error) {
	from, err := openRepo(repo)
	if err != nil {
		return "", err
	}

	defer from.Close()

	sum := newSum(e)

	if e.Mode == fs.ModeSymlink {
		err := checkLink(from, e)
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

// newSum is the hash of a staged file as far as its mode and a link's target go. A regular file's content follows.
func newSum(e Entry) hash.Hash {
	sum := sha256.New()
	_, _ = fmt.Fprintf(sum, "%o\x00%s\x00", e.Mode, e.Link)

	return sum
}

// copyEntry copies a staged file and is the hash of what it copied, as Sum gives it.
func copyEntry(from *os.File, to *os.Root, e Entry) (string, error) {
	sum := newSum(e)

	if e.Mode == fs.ModeSymlink {
		err := checkLink(from, e)
		if err != nil {
			return "", err
		}

		err = to.MkdirAll(path.Dir(e.Path), 0o700)
		if err == nil {
			err = to.Symlink(e.Link, e.Path)
		}

		if err != nil {
			return "", fmt.Errorf("staging the link %s: %w", e.Path, err)
		}

		return hex.EncodeToString(sum.Sum(nil)), nil
	}

	file, err := openEntry(from, e)
	if err != nil {
		return "", err
	}

	defer file.Close()

	err = create(to, e.Path, e.Mode, io.TeeReader(file, sum))
	if err != nil {
		return "", err
	}

	return hex.EncodeToString(sum.Sum(nil)), nil
}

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
func editFile(to *os.Root, name string, edits []seam.Edit) error {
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
