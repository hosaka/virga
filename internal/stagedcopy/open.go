//go:build darwin || linux

package stagedcopy

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

// changedErrors are what the system says of a path that has another kind of file on it than the list had.
var changedErrors = []error{unix.ENOENT, unix.ENOTDIR, unix.ELOOP, unix.EINVAL}

// openRepo opens the repository's directory, which every entry is reached from.
func openRepo(repo string) (*os.File, error) {
	dir, err := os.OpenFile(repo, os.O_RDONLY|unix.O_DIRECTORY, 0) //nolint:gosec // the repository is the caller's choice
	if err != nil {
		return nil, fmt.Errorf("opening the repository: %w", err)
	}

	return dir, nil
}

// openEntry opens the regular file e lists, following no link on the way.
func openEntry(repo *os.File, e Entry) (*os.File, error) {
	dir, err := openParent(repo, e)
	if err != nil {
		return nil, err
	}

	defer dir.Close()

	// Without O_NONBLOCK a pipe put there since would block the open.
	file, err := openAt(dir, path.Base(e.Path), unix.O_NONBLOCK)
	if err != nil {
		return nil, entryError(e, err)
	}

	info, err := file.Stat()
	if err != nil {
		file.Close()

		return nil, entryError(e, err)
	}

	if !info.Mode().IsRegular() || info.Mode()&0o100 != e.Mode&0o100 {
		file.Close()

		return nil, changed(e)
	}

	return file, nil
}

// checkLink refuses a link that doesn't have the target e lists.
func checkLink(repo *os.File, e Entry) error {
	dir, err := openParent(repo, e)
	if err != nil {
		return err
	}

	defer dir.Close()

	// One byte more than the target, so a longer one differs.
	target := make([]byte, len(e.Link)+1)
	read := 0

	err = uninterrupted(func() (err error) {
		read, err = unix.Readlinkat(int(dir.Fd()), path.Base(e.Path), target)

		return err
	})
	if err != nil {
		return entryError(e, err)
	}

	if string(target[:read]) != e.Link {
		return changed(e)
	}

	return nil
}

// openParent opens the directory e is in, one directory after another from the repository's.
func openParent(repo *os.File, e Entry) (*os.File, error) {
	if !filepath.IsLocal(e.Path) {
		return nil, fmt.Errorf("%s leaves the repository", e.Path)
	}

	dir, err := openAt(repo, ".", unix.O_DIRECTORY)
	if err != nil {
		return nil, entryError(e, err)
	}

	elements := strings.Split(e.Path, "/")
	for _, element := range elements[:len(elements)-1] {
		next, err := openAt(dir, element, unix.O_DIRECTORY)
		dir.Close()

		if err != nil {
			return nil, entryError(e, err)
		}

		dir = next
	}

	return dir, nil
}

// openAt opens name in dir to read it, and fails when it's a link.
func openAt(dir *os.File, name string, flags int) (*os.File, error) {
	opened := -1

	err := uninterrupted(func() (err error) {
		opened, err = unix.Openat(int(dir.Fd()), name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|flags, 0)

		return err
	})
	if err != nil {
		return nil, err
	}

	return os.NewFile(uintptr(opened), name), nil
}

// uninterrupted repeats a system call that a signal cut short.
func uninterrupted(call func() error) error {
	for {
		err := call()
		if !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}

func entryError(e Entry, err error) error {
	if slices.ContainsFunc(changedErrors, func(target error) bool { return errors.Is(err, target) }) {
		return changed(e)
	}

	return fmt.Errorf("reading %s: %w", e.Path, err)
}

func changed(e Entry) error { return fmt.Errorf("%s changed while it was staged", e.Path) }
