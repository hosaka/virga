package stagedcopy_test

import (
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"

	"hosaka.cc/virga/internal/stagedcopy"
	"hosaka.cc/virga/seam"
)

// tree is every file under dir by its path, as its mode and content or a link's target.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()

	found := map[string]string{}

	must(t, fs.WalkDir(os.DirFS(dir), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}

		file := filepath.Join(dir, path)

		if d.Type() == fs.ModeSymlink {
			target, err := os.Readlink(file)
			found[path] = "to " + target

			return err
		}

		info, err := d.Info()
		if err != nil {
			return err
		}

		content, err := os.ReadFile(file) //nolint:gosec // a file of this test's own directory
		found[path] = fmt.Sprintf("%#o %s", info.Mode().Perm(), content)

		return err
	}))

	return found
}

// stage stages and fails the test unless the hashes of what was copied are the ones Sum gives for the repository's files.
func stage(t *testing.T, m seam.Manifest, repo, dir string, staged []stagedcopy.Entry, f seam.Facts, edits []seam.Edit) {
	t.Helper()

	got, err := stagedcopy.Stage(m, repo, dir, staged, f, edits)
	must(t, err)

	var want []string

	for _, e := range staged {
		sum, err := stagedcopy.Sum(repo, e)
		must(t, err)

		want = append(want, sum)
	}

	if !slices.Equal(got, want) {
		t.Fatalf("Stage's hashes of %+v = %q, want Sum's, %q", staged, got, want)
	}
}

func TestStage(t *testing.T) { stageCopies(t, unreadable) }

func stageCopies(t *testing.T, forbid forbidding) {
	t.Helper()

	repo := newCheckout(t)
	write(t, repo, ".gitignore", "secret\n")
	write(t, repo, "main.tf", "structure")
	write(t, repo, "sub/run.sh", "script")
	must(t, os.Chmod(filepath.Join(repo, "sub/run.sh"), 0o700)) //nolint:gosec // the test's point is its exec bit
	write(t, repo, "environment.auto.tfvars", "production")
	forbid(t, filepath.Join(repo, "environment.auto.tfvars"))
	write(t, repo, "secret", "production")
	forbid(t, filepath.Join(repo, "secret"))
	must(t, os.Symlink("secret", filepath.Join(repo, "link")))

	dir := filepath.Join(t.TempDir(), "copy")
	write(t, dir, "old/left.tf", "earlier")
	write(t, dir, "environment.auto.tfvars", "earlier")

	manifest := seam.Manifest{Environment: environment("environment.auto.tfvars", "envs/more.auto.tfvars")}
	staged := stagedcopy.Staged(manifest, list(t, repo), "virga")
	stage(t, manifest, repo, dir, staged, seam.Facts{Name: "made-up"}, nil)

	got := tree(t, dir)
	want := map[string]string{
		".gitignore":              "0644 secret\n",
		"main.tf":                 "0644 structure",
		"sub/run.sh":              "0755 script",
		"link":                    "to secret",
		"environment.auto.tfvars": "0600 made-up",
		"envs/more.auto.tfvars":   "0600 made-up",
	}

	if !maps.Equal(got, want) {
		t.Fatalf("copy = %q, want %q", got, want)
	}
}

// TestStageWritesASecretsFileGitIgnores has a real secrets file that no one can open and its listed example, which is a file like any other.
func TestStageWritesASecretsFileGitIgnores(t *testing.T) {
	stageWritesASecretsFile(t, unreadable)
}

func stageWritesASecretsFile(t *testing.T, forbid forbidding) {
	t.Helper()

	repo := newCheckout(t)
	write(t, repo, ".gitignore", "secrets.auto.tfvars\n")
	write(t, repo, "secrets.auto.tfvars.example", "example")
	write(t, repo, "secrets.auto.tfvars", "production")
	forbid(t, filepath.Join(repo, "secrets.auto.tfvars"))

	manifest := seam.Manifest{Environment: environment("secrets.auto.tfvars")}
	entries := list(t, repo)
	wantPaths(t, entries, ".gitignore", "secrets.auto.tfvars.example")
	must(t, stagedcopy.Check(manifest, entries))

	dir := filepath.Join(t.TempDir(), "copy")
	stage(t, manifest, repo, dir, stagedcopy.Staged(manifest, entries, "virga"), seam.Facts{Name: "made-up"}, nil)

	got := tree(t, dir)
	want := map[string]string{
		".gitignore":                  "0644 secrets.auto.tfvars\n",
		"secrets.auto.tfvars.example": "0644 example",
		"secrets.auto.tfvars":         "0600 made-up",
	}

	if !maps.Equal(got, want) {
		t.Fatalf("copy = %q, want %q", got, want)
	}
}

func TestStageAppliesEdits(t *testing.T) {
	const content = "# where the app runs\napp_member = \"node-2\"\ndb_member  = \"node-1\"\n"

	repo := newCheckout(t)
	write(t, repo, "infra/placement.auto.tfvars", content)

	var placement seam.Placement
	placement.Set("app_member", "node-3")

	dir := t.TempDir()
	manifest := seam.Manifest{Root: "infra", Placement: "placement.auto.tfvars"}
	stage(t, manifest, repo, dir, list(t, repo), seam.Facts{}, placement.Edits())

	want := map[string]string{
		"infra/placement.auto.tfvars": "0644 # where the app runs\napp_member = \"node-3\"\ndb_member  = \"node-1\"\n",
	}

	got := tree(t, dir)
	if !maps.Equal(got, want) {
		t.Fatalf("copy = %q, want %q", got, want)
	}

	kept, err := os.ReadFile(filepath.Join(repo, "infra/placement.auto.tfvars")) //nolint:gosec // a file of this test's own checkout
	if err != nil || string(kept) != content {
		t.Fatalf("the repository's file = %q, %v", kept, err)
	}

	_, err = stagedcopy.Stage(seam.Manifest{}, repo, dir, list(t, repo), seam.Facts{}, placement.Edits())
	wantError(t, err, "the seam manifest names no placement file")
}

func TestStageRefusesWhatChanged(t *testing.T) {
	tests := map[string]struct {
		path   string
		change func(t *testing.T, repo string)
	}{
		"file is gone": {"mod/main.tf", func(t *testing.T, repo string) {
			t.Helper()
			must(t, os.Remove(filepath.Join(repo, "mod/main.tf")))
		}},
		"file became a link": {"mod/main.tf", func(t *testing.T, repo string) {
			t.Helper()
			must(t, os.Remove(filepath.Join(repo, "mod/main.tf")))
			must(t, os.Symlink("../ignored/main.tf", filepath.Join(repo, "mod/main.tf")))
		}},
		"file became a pipe": {"mod/main.tf", func(t *testing.T, repo string) {
			t.Helper()
			must(t, os.Remove(filepath.Join(repo, "mod/main.tf")))
			must(t, syscall.Mkfifo(filepath.Join(repo, "mod/main.tf"), 0o600))
		}},
		"file became executable": {"mod/main.tf", func(t *testing.T, repo string) {
			t.Helper()
			must(t, os.Chmod(filepath.Join(repo, "mod/main.tf"), 0o700)) //nolint:gosec // the test's point is its exec bit
		}},
		"file became a directory": {"mod/main.tf", func(t *testing.T, repo string) {
			t.Helper()
			must(t, os.Remove(filepath.Join(repo, "mod/main.tf")))
			write(t, repo, "mod/main.tf/new", "b")
		}},
		"directory became a link": {"mod/main.tf", func(t *testing.T, repo string) {
			t.Helper()
			must(t, os.RemoveAll(filepath.Join(repo, "mod")))
			must(t, os.Symlink("ignored", filepath.Join(repo, "mod")))
		}},
		"directory above became a link": {"deep/mod/main.tf", func(t *testing.T, repo string) {
			t.Helper()
			must(t, os.RemoveAll(filepath.Join(repo, "deep")))
			must(t, os.Symlink("ignored", filepath.Join(repo, "deep")))
		}},
		"link points elsewhere": {"app", func(t *testing.T, repo string) {
			t.Helper()
			must(t, os.Remove(filepath.Join(repo, "app")))
			must(t, os.Symlink("module", filepath.Join(repo, "app")))
		}},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			repo := newCheckout(t)
			write(t, repo, ".gitignore", "ignored/\n")
			write(t, repo, "ignored/main.tf", "secret")
			write(t, repo, "ignored/mod/main.tf", "secret")
			write(t, repo, "mod/main.tf", "a")
			write(t, repo, "deep/mod/main.tf", "a")
			must(t, os.Symlink("mod", filepath.Join(repo, "app")))

			entries := list(t, repo)
			changed := entries[slices.IndexFunc(entries, func(e stagedcopy.Entry) bool { return e.Path == tc.path })]
			tc.change(t, repo)

			dir := t.TempDir()
			want := tc.path + " changed while it was staged"
			_, err := stagedcopy.Stage(seam.Manifest{}, repo, dir, entries, seam.Facts{}, nil)
			wantError(t, err, want)

			for path, content := range tree(t, dir) {
				if path == tc.path || strings.Contains(content, "secret") {
					t.Errorf("the copy has %s: %s", path, content)
				}
			}

			_, err = stagedcopy.Sum(repo, changed)
			wantError(t, err, want)
		})
	}
}

func TestStageUnderASwap(t *testing.T) {
	repo := newCheckout(t)
	write(t, repo, "infra/a.tf", "mine")

	entries := list(t, repo)
	outside, spare := t.TempDir(), t.TempDir()
	write(t, outside, "secret", "secret")

	file, next := filepath.Join(repo, "infra/a.tf"), filepath.Join(spare, "next")
	swaps := []func() error{
		func() error { return os.Symlink(filepath.Join(outside, "secret"), next) },
		func() error { return os.WriteFile(next, []byte("mine"), 0o600) },
	}

	var swapping sync.WaitGroup

	stop := make(chan struct{})
	swapping.Go(func() {
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}

			err := swaps[i%len(swaps)]()
			if err == nil {
				err = os.Rename(next, file)
			}

			if err != nil {
				t.Error(err)

				return
			}
		}
	})

	defer swapping.Wait()
	defer close(stop)

	manifest := seam.Manifest{Root: "infra"}
	dir := t.TempDir()
	copies := 0

	for range 200 {
		_, stageErr := stagedcopy.Stage(manifest, repo, dir, entries, seam.Facts{}, nil)

		content, err := os.ReadFile(filepath.Join(dir, "infra/a.tf")) //nolint:gosec // a file of this test's own directory
		if string(content) == "secret" {
			t.Fatalf("the copy holds the file outside the repository, Stage = %v", stageErr)
		}

		if stageErr != nil {
			wantError(t, stageErr, "infra/a.tf changed while it was staged")

			continue
		}

		if err != nil || string(content) != "mine" {
			t.Fatalf("the copy = %q, %v, want mine", content, err)
		}

		copies++
	}

	if copies == 0 {
		t.Error("no staging left a copy")
	}
}

func TestStageNeedsAFileUnderTheRoot(t *testing.T) {
	repo := newCheckout(t)
	write(t, repo, "main.tf", "a")
	write(t, repo, "virga/infra/main.tf", "a")

	manifest := seam.Manifest{Root: "virga/infra"}
	staged := stagedcopy.Staged(manifest, list(t, repo), "virga")

	_, err := stagedcopy.Stage(manifest, repo, t.TempDir(), staged, seam.Facts{}, nil)
	wantError(t, err, "nothing under virga/infra is staged")
}

func TestStageEmptiesOnlyACopy(t *testing.T) {
	const overlap = "overlap"

	tests := map[string]struct {
		paths func(t *testing.T, repo, copied string) (from, to string)
		want  string
	}{
		"swapped": {func(t *testing.T, repo, copied string) (string, string) {
			t.Helper()

			return copied, repo
		}, "isn't in a git checkout"},
		"the repository": {func(t *testing.T, repo, _ string) (string, string) {
			t.Helper()

			return repo, repo
		}, overlap},
		"around the repository": {func(t *testing.T, repo, _ string) (string, string) {
			t.Helper()

			return repo, filepath.Dir(repo)
		}, overlap},
		"inside the repository": {func(t *testing.T, repo, _ string) (string, string) {
			t.Helper()

			return repo, filepath.Join(repo, "new/copy")
		}, overlap},
		"inside through a link": {func(t *testing.T, repo, copied string) (string, string) {
			t.Helper()
			must(t, os.Symlink(repo, filepath.Join(copied, "link")))

			return repo, filepath.Join(copied, "link", "new")
		}, overlap},
		"a link": {func(t *testing.T, repo, copied string) (string, string) {
			t.Helper()

			link := filepath.Join(t.TempDir(), "link")
			must(t, os.Symlink(copied, link))

			return repo, link
		}, "isn't a directory"},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			// Neither repo nor the directory around it holds the .git.
			repo, copied := filepath.Join(newCheckout(t), "projects", "repo"), t.TempDir()
			write(t, repo, "main.tf", "a")
			write(t, copied, "main.tf", "a")

			entries := list(t, repo)
			from, to := tc.paths(t, repo, copied)
			before := []map[string]string{tree(t, repo), tree(t, copied)}

			_, err := stagedcopy.Stage(seam.Manifest{}, from, to, entries, seam.Facts{}, nil)
			wantError(t, err, tc.want)

			if !maps.Equal(tree(t, repo), before[0]) || !maps.Equal(tree(t, copied), before[1]) {
				t.Error("Stage changed a directory it refused")
			}
		})
	}
}

func TestStageRefusesACopyThatIsACheckout(t *testing.T) {
	tests := map[string]func(t *testing.T) string{
		"a .git directory": func(t *testing.T) string {
			t.Helper()

			repo := newCheckout(t)
			write(t, repo, "main.tf", "a")

			return repo
		},
		"a worktree's .git file": func(t *testing.T) string {
			t.Helper()

			main := newCheckout(t)
			write(t, main, "main.tf", "a")
			commit(t, main)

			worktree := filepath.Join(t.TempDir(), "worktree")
			git(t, main, "worktree", "add", "--quiet", worktree)

			return worktree
		},
	}

	for name, checkout := range tests {
		t.Run(name, func(t *testing.T) {
			dir := checkout(t)
			// The two are swapped: an earlier copy inside another checkout stands where the repository goes.
			copied := filepath.Join(newCheckout(t), "copy")
			write(t, copied, "main.tf", "a")

			entries := list(t, copied)
			before := tree(t, dir)

			_, err := stagedcopy.Stage(seam.Manifest{}, copied, dir, entries, seam.Facts{}, nil)

			after := tree(t, dir)
			if !maps.Equal(after, before) {
				t.Errorf("the checkout has %d files, want the %d it had", len(after), len(before))
			}

			wantError(t, err, "the staged copy "+dir+" has a .git, so it is a checkout and staging would empty it")
		})
	}
}

func TestReadFollowsNoLink(t *testing.T) {
	repo := newCheckout(t)
	write(t, repo, ".gitignore", "secret\n")
	write(t, repo, "secret", "s")
	write(t, repo, "file", "a")

	entries := list(t, repo)
	wantPaths(t, entries, ".gitignore", "file")

	content, err := stagedcopy.Read(repo, entries[1])
	if err != nil || string(content) != "a" {
		t.Fatalf("Read(file) = %q, %v, want its content", content, err)
	}

	must(t, os.Remove(filepath.Join(repo, "file")))
	must(t, os.Symlink("secret", filepath.Join(repo, "file")))

	_, err = stagedcopy.Read(repo, entries[1])
	wantError(t, err, "file changed while it was staged")
}

func TestSum(t *testing.T) {
	repo := newCheckout(t)
	file, link := filepath.Join(repo, "file"), filepath.Join(repo, "link")
	write(t, repo, "file", "a")
	must(t, os.Symlink("file", link))

	sums := func() (string, string) {
		entries := list(t, repo)
		wantPaths(t, entries, "file", "link")

		ofFile, err := stagedcopy.Sum(repo, entries[0])
		must(t, err)

		ofLink, err := stagedcopy.Sum(repo, entries[1])
		must(t, err)

		return ofFile, ofLink
	}

	first, firstLink := sums()

	write(t, repo, "file", "b")

	second, secondLink := sums()
	if second == first || secondLink != firstLink {
		t.Errorf("new content: file %s to %s, link %s to %s", first, second, firstLink, secondLink)
	}

	must(t, os.Chmod(file, 0o700)) //nolint:gosec // the test's point is its exec bit

	third, _ := sums()
	if third == second {
		t.Errorf("the exec bit leaves the hash at %s", third)
	}

	must(t, os.Remove(link))
	must(t, os.Symlink("gone", link))

	fourth, fourthLink := sums()
	if fourth != third || fourthLink == firstLink {
		t.Errorf("new target: file %s to %s, link %s to %s", third, fourth, firstLink, fourthLink)
	}
}
