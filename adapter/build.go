package adapter

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// ErrNoGo means there is no go tool on PATH to build with.
var ErrNoGo = errors.New("no go tool on PATH")

// CacheDir is the user's cache directory, $XDG_CACHE_HOME or ~/.cache.
func CacheDir() string {
	cache := os.Getenv("XDG_CACHE_HOME")
	if cache == "" {
		home, _ := os.UserHomeDir()
		cache = filepath.Join(home, ".cache")
	}

	return cache
}

// Build has the go tool bring dir's binary in cache up to date, printing to stderr, and is the binary's path. It waits for another build of dir to end first.
func Build(ctx context.Context, dir, cache string, stderr io.Writer) (binary string, err error) {
	goTool, err := exec.LookPath("go")
	if err != nil {
		return "", ErrNoGo
	}

	builds, err := buildDir(dir, cache)
	if err != nil {
		return "", err
	}

	lock, err := lockFile(filepath.Join(builds, "lock"))
	if err != nil {
		return "", err
	}

	// Closing the file releases its lock.
	defer lock.Close()

	removeWork(builds)

	binary = filepath.Join(builds, "virga")

	cmd := exec.CommandContext(ctx, goTool, "build", "-o", binary, ".")
	cmd.Dir = dir
	// From a directory of the same file system go renames the binary into place, so an interrupted build can't leave part of one.
	cmd.Env = append(cmd.Environ(), "CGO_ENABLED=0", "GOTMPDIR="+builds)
	cmd.Stdout, cmd.Stderr = stderr, stderr

	err = cmd.Run()
	if err != nil {
		return "", fmt.Errorf("go build: %w", err)
	}

	err = os.Chmod(binary, 0o700)
	if err != nil {
		return "", err
	}

	return binary, nil
}

// buildDir makes the directory in cache that dir's build is in, one per directory with symlinks resolved. Only the user can read it, since an embedded topology can hold secrets.
func buildDir(dir, cache string) (string, error) {
	source, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}

	source, err = filepath.EvalSymlinks(source)
	if err != nil {
		return "", err
	}

	sum := sha256.Sum256([]byte(source))

	// The go tool runs in dir, so a relative cache would be another directory there.
	builds, err := filepath.Abs(filepath.Join(cache, "virga", "builds", hex.EncodeToString(sum[:8])))
	if err != nil {
		return "", err
	}

	err = os.MkdirAll(builds, 0o700)
	if err != nil {
		return "", err
	}

	return builds, os.Chmod(builds, 0o700)
}

// removeWork removes the go tool's work directories in builds, which an interrupted build leaves. One that can't be removed stops no build.
func removeWork(builds string) {
	left, _ := fs.Glob(os.DirFS(builds), "go-build*")
	for _, name := range left {
		_ = os.RemoveAll(filepath.Join(builds, name))
	}
}

// lockFile opens the file at path and waits until it holds its lock.
func lockFile(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}

	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
	for errors.Is(err, syscall.EINTR) {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
	}

	if err != nil {
		return nil, errors.Join(fmt.Errorf("locking %s: %w", path, err), f.Close())
	}

	return f, nil
}
