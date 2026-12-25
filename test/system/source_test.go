//go:build system

package system

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// checkout is the root of the repository the test runs from.
func checkout(t *testing.T) string {
	t.Helper()

	top, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		t.Fatalf("the repository's root: %v", err)
	}

	return strings.TrimSpace(string(top))
}

// copySource copies the files git lists, but for the deleted ones, and the new ones it doesn't list yet to a temporary directory that becomes the test's working directory. The layers' keys are the checkout's at that time, and an edit in the checkout during the run changes none.
func copySource(t *testing.T) string {
	t.Helper()

	root := checkout(t)

	listed, err := exec.Command("git", "-C", root, "ls-files", "-z", "--cached", "--others", "--exclude-standard").Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}

	dir := t.TempDir()

	for _, file := range strings.Split(strings.TrimSuffix(string(listed), "\x00"), "\x00") {
		err := copyFile(filepath.Join(root, file), filepath.Join(dir, file))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("copying %s: %v", file, err)
		}
	}

	t.Chdir(dir)

	return dir
}

// copyFile copies the file from to the path to, with its mode, making the directories to needs.
func copyFile(from, to string) error {
	info, err := os.Stat(from)
	if err != nil {
		return err
	}

	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}

	err = os.MkdirAll(filepath.Dir(to), 0o755)
	if err != nil {
		return err
	}

	return os.WriteFile(to, data, info.Mode().Perm())
}

// appendLine appends line to the file at path, which has to exist.
func appendLine(t *testing.T, path, line string) {
	t.Helper()

	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}

	_, err = f.WriteString(line + "\n")
	if err != nil {
		_ = f.Close()
		t.Fatal(err)
	}

	err = f.Close()
	if err != nil {
		t.Fatal(err)
	}
}
