package example

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// put writes the file at path below dir, making the directories it needs.
func put(t *testing.T, dir, path, content string) {
	t.Helper()

	full := filepath.Join(dir, path)

	err := errors.Join(os.MkdirAll(filepath.Dir(full), 0o755), os.WriteFile(full, []byte(content), 0o600))
	if err != nil {
		t.Fatal(err)
	}
}

// held is files of dir.
func held(t *testing.T, dir string) map[string]string {
	t.Helper()

	found, err := files(dir)
	if err != nil {
		t.Fatalf("files: %v", err)
	}

	return found
}

func TestFiles(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside")

	put(t, dir, "sub/plain", "content")
	put(t, dir, "locked", "secret")
	put(t, dir, ".git/config", "git's own")

	err := errors.Join(os.Chmod(filepath.Join(dir, "locked"), 0), os.Symlink(filepath.Dir(outside), filepath.Join(dir, "link")))
	if err != nil {
		t.Fatal(err)
	}

	found := held(t, dir)

	paths := []string{}
	for path := range found {
		paths = append(paths, path)
	}

	slices.Sort(paths)

	want := []string{"link", "locked", "sub/plain"}
	if !slices.Equal(paths, want) {
		t.Fatalf("files lists %q, want %q", paths, want)
	}

	// The SHA-256 of "content".
	plain := "-rw------- 7 ed7002b439e9ac845f22357d822bac1444730fbdb6016d3ec9432297b9ec9f73"
	if found["sub/plain"] != plain {
		t.Errorf("sub/plain = %q, want %q", found["sub/plain"], plain)
	}

	if !strings.HasSuffix(found["link"], " "+filepath.Dir(outside)) {
		t.Errorf("link = %q, want what it points to", found["link"])
	}

	info, err := os.Lstat(filepath.Join(dir, "locked"))
	if err != nil {
		t.Fatal(err)
	}

	if info.Mode().Perm() != 0 {
		t.Errorf("files left the mode of locked at %s", info.Mode())
	}

	// Root opens a file of mode 0.
	if os.Geteuid() != 0 {
		locked := "---------- 6 " + info.ModTime().Format(changeTime)
		if found["locked"] != locked {
			t.Errorf("locked = %q, want %q", found["locked"], locked)
		}
	}

	_, err = files(filepath.Join(dir, "gone"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("files of a directory that isn't there = %v, want that it doesn't exist", err)
	}
}

func TestChanges(t *testing.T) {
	dir := t.TempDir()

	put(t, dir, "edited", "before")
	put(t, dir, "removed", "content")
	put(t, dir, "locked", "secret")
	put(t, dir, ".git/index", "before")

	err := os.Chmod(filepath.Join(dir, "locked"), 0)
	if err != nil {
		t.Fatal(err)
	}

	before := held(t, dir)

	same := changes(before, held(t, dir))
	if len(same) != 0 {
		t.Fatalf("changes of a directory nothing touched = %q", same)
	}

	put(t, dir, "new/below/added", "content")
	put(t, dir, "edited", "after!")
	put(t, dir, ".git/index", "after!")

	err = os.Remove(filepath.Join(dir, "removed"))
	if err != nil {
		t.Fatal(err)
	}

	got := changes(before, held(t, dir))

	want := []string{"edited changed", "new/below/added added", "removed removed"}
	if !slices.Equal(got, want) {
		t.Errorf("changes = %q, want %q", got, want)
	}
}

func TestChangesBesideTheDriversOwn(t *testing.T) {
	dir := t.TempDir()

	put(t, dir, "listed", "content")

	copied := held(t, dir)

	// As a command writes a file that it shouldn't, before the driver edits the copy itself.
	put(t, dir, "stray", "content")
	put(t, dir, "own", "marker")

	want := withOwn(copied, held(t, dir), "own")

	put(t, dir, "listed", "after!!")

	got := changes(want, held(t, dir))
	if !slices.Equal(got, []string{"listed changed", "stray added"}) {
		t.Errorf("changes = %q, want the stray file and the changed one, and not the driver's own", got)
	}

	put(t, dir, "own", "after!")

	got = changes(want, held(t, dir))
	if !slices.Contains(got, "own changed") {
		t.Errorf("changes = %q, want a change of the driver's own file too", got)
	}
}
