package example

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"
)

// changeTime is how files writes the time of change of a file it can't open.
const changeTime = time.RFC3339Nano

// files is what a directory holds, by path from it, .git left out: a file's mode, size and SHA-256, and for one that can't be opened its time of change in place of the sum.
func files(dir string) (map[string]string, error) {
	found := map[string]string{}

	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case entry.Name() == ".git" && entry.IsDir():
			return filepath.SkipDir
		case entry.Name() == ".git" || entry.IsDir():
			return nil
		}

		name, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}

		info, err := entry.Info()
		if err != nil {
			return err
		}

		content, err := contentOf(path, info)
		if err != nil {
			return err
		}

		found[name] = fmt.Sprintf("%s %d %s", info.Mode(), info.Size(), content)

		return nil
	})

	return found, err
}

// contentOf tells one content of the file at path from another, without following a symlink or waiting on a pipe.
func contentOf(path string, info fs.FileInfo) (string, error) {
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		return os.Readlink(path)
	case !info.Mode().IsRegular():
		return "", nil
	}

	f, err := os.Open(path)
	if errors.Is(err, fs.ErrPermission) {
		return info.ModTime().Format(changeTime), nil
	}

	if err != nil {
		return "", err
	}

	defer f.Close()

	sum := sha256.New()
	_, err = io.Copy(sum, f)

	return fmt.Sprintf("%x", sum.Sum(nil)), err
}

// withOwn is before, one of files, with the paths own as after has them.
func withOwn(before, after map[string]string, own ...string) map[string]string {
	merged := maps.Clone(before)
	for _, path := range own {
		merged[path] = after[path]
	}

	return merged
}

// changes are the paths that differ between two of files, each with what happened to it: "added", "changed" or "removed", sorted.
func changes(before, after map[string]string) []string {
	var changed []string

	for path, was := range before {
		is, kept := after[path]

		switch {
		case !kept:
			changed = append(changed, path+" removed")
		case is != was:
			changed = append(changed, path+" changed")
		}
	}

	for path := range after {
		_, had := before[path]
		if !had {
			changed = append(changed, path+" added")
		}
	}

	slices.Sort(changed)

	return changed
}
