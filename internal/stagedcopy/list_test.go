package stagedcopy_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"hosaka.cc/virga/internal/stagedcopy"
)

// newCheckout is an empty checkout, with the developer's git configuration out of the way.
func newCheckout(t *testing.T) string {
	t.Helper()

	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	dir := t.TempDir()
	git(t, dir, "init", "--quiet")

	return dir
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()

	args = append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.test", "-c", "commit.gpgsign=false"}, args...)

	cmd := exec.CommandContext(t.Context(), "git", args...)
	// Under git rebase --exec these name the developer's own repository.
	cmd.Env = slices.DeleteFunc(os.Environ(), func(v string) bool {
		name, _, _ := strings.Cut(v, "=")

		return slices.Contains(stagedcopy.LocalEnvVars, name)
	})

	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

func write(t *testing.T, dir, name, content string) {
	t.Helper()

	path := filepath.Join(dir, name)
	must(t, os.MkdirAll(filepath.Dir(path), 0o750))
	must(t, os.WriteFile(path, []byte(content), 0o600))
}

func must(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatal(err)
	}
}

func commit(t *testing.T, dir string) {
	t.Helper()
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "--quiet", "-m", "c")
}

func list(t *testing.T, repo string) []stagedcopy.Entry {
	t.Helper()

	entries, err := stagedcopy.List(t.Context(), repo)
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	return entries
}

func wantPaths(t *testing.T, entries []stagedcopy.Entry, want ...string) {
	t.Helper()

	got := make([]string, 0, len(entries))
	for _, e := range entries {
		got = append(got, e.Path)
	}

	if !slices.Equal(got, want) {
		t.Fatalf("paths = %q, want %q", got, want)
	}
}

func TestListTakesTrackedAndUntracked(t *testing.T) {
	repo := newCheckout(t)
	write(t, repo, ".gitignore", "secret\n")
	write(t, repo, "tracked.tf", "a")
	commit(t, repo)
	write(t, repo, "sub/untracked.sh", "b")
	write(t, repo, "secret", "c")
	must(t, os.Chmod(filepath.Join(repo, "sub/untracked.sh"), 0o700))
	// git looks at the owner's bit alone.
	must(t, os.Chmod(filepath.Join(repo, "tracked.tf"), 0o611))

	got := list(t, repo)
	wantPaths(t, got, ".gitignore", "sub/untracked.sh", "tracked.tf")

	if got[1].Mode != 0o755 || got[2].Mode != 0o644 {
		t.Fatalf("modes = %v, %v", got[1].Mode, got[2].Mode)
	}
}

func TestListTakesTheWorkingTree(t *testing.T) {
	repo := newCheckout(t)
	write(t, repo, "gone", "a")
	write(t, repo, "changed", "a")
	commit(t, repo)
	must(t, os.Remove(filepath.Join(repo, "gone")))
	write(t, repo, "changed", "b")

	wantPaths(t, list(t, repo), "changed")
}

func TestListTakesAFileThatReplacedADirectory(t *testing.T) {
	repo := newCheckout(t)
	write(t, repo, "dir/file", "a")
	commit(t, repo)
	must(t, os.RemoveAll(filepath.Join(repo, "dir")))
	write(t, repo, "dir", "b")

	wantPaths(t, list(t, repo), "dir")
}

// forbidding fails the test that goes on to open path or, for a directory, anything in it.
type forbidding func(t *testing.T, path string)

// unreadable forbids by mode, which doesn't hold as root.
func unreadable(t *testing.T, path string) {
	t.Helper()
	must(t, os.Chmod(path, 0))
	t.Cleanup(func() { must(t, os.Chmod(path, 0o700)) }) //nolint:gosec // the owner needs a directory back to remove it
}

func TestListSkipsFilesBehindALink(t *testing.T) { listSkipsFilesBehindALink(t, unreadable) }

func listSkipsFilesBehindALink(t *testing.T, forbid forbidding) {
	t.Helper()

	repo := newCheckout(t)
	write(t, repo, "a/b/c.tf", "a")
	commit(t, repo)
	write(t, repo, ".gitignore", "ignored/\n")
	write(t, repo, "ignored/b/c.tf", "secret")
	must(t, os.RemoveAll(filepath.Join(repo, "a")))
	must(t, os.Symlink("ignored", filepath.Join(repo, "a")))

	// A stat through the link would fail on a directory nothing may search.
	forbid(t, filepath.Join(repo, "ignored"))

	wantPaths(t, list(t, repo), ".gitignore", "a")
}

func TestListTakesADirectoryThatReplacedAFile(t *testing.T) {
	repo := newCheckout(t)
	write(t, repo, "mod", "a")
	write(t, repo, "m/main.tf", "a")
	must(t, os.Symlink("m", filepath.Join(repo, "app")))
	commit(t, repo)
	must(t, os.Remove(filepath.Join(repo, "mod")))
	write(t, repo, "mod/main.tf", "b")
	must(t, os.Remove(filepath.Join(repo, "app")))
	write(t, repo, "app/main.tf", "b")

	wantPaths(t, list(t, repo), "app/main.tf", "m/main.tf", "mod/main.tf")
}

func TestListOfASubdirectory(t *testing.T) {
	top := newCheckout(t)
	write(t, top, ".gitignore", "secret\n")
	write(t, top, "repo/main.tf", "a")
	write(t, top, "repo/secret", "b")
	write(t, top, "sibling/other.tf", "c")
	commit(t, top)
	write(t, top, "repo/new.tf", "d")

	wantPaths(t, list(t, filepath.Join(top, "repo")), "main.tf", "new.tf")
}

func TestListNeverOpensAnIgnoredFile(t *testing.T) { listNeverOpensAnIgnoredFile(t, unreadable) }

func listNeverOpensAnIgnoredFile(t *testing.T, forbid forbidding) {
	t.Helper()

	repo := newCheckout(t)
	write(t, repo, ".gitignore", "secret\n")
	write(t, repo, "secret", "a")
	forbid(t, filepath.Join(repo, "secret"))

	wantPaths(t, list(t, repo), ".gitignore")
}

func TestListReadsOddNames(t *testing.T) {
	repo := newCheckout(t)
	write(t, repo, "a b.tf", "")
	write(t, repo, "é.tf", "")
	commit(t, repo)
	write(t, repo, "line\nbreak.tf", "")

	wantPaths(t, list(t, repo), "a b.tf", "line\nbreak.tf", "é.tf")
}

func TestListIgnoresTheCallersGitVariables(t *testing.T) {
	repo := newCheckout(t)
	other := newCheckout(t)
	write(t, repo, "mine", "a")
	write(t, other, "theirs", "b")
	commit(t, other)

	t.Setenv("GIT_DIR", filepath.Join(other, ".git"))
	t.Setenv("GIT_WORK_TREE", other)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(other, ".git", "index"))

	wantPaths(t, list(t, repo), "mine")
}

func TestListDropsEveryLocalVariable(t *testing.T) {
	out, err := exec.CommandContext(t.Context(), "git", "rev-parse", "--local-env-vars").Output()
	must(t, err)

	for _, name := range strings.Fields(string(out)) {
		if !slices.Contains(stagedcopy.LocalEnvVars, name) {
			t.Errorf("%s is local to a repository and isn't dropped", name)
		}
	}
}

func TestListUnderGitTrace(t *testing.T) {
	for _, name := range []string{"GIT_TRACE", "GIT_TRACE_SETUP", "GIT_TRACE2"} {
		t.Run(name, func(t *testing.T) {
			repo := newCheckout(t)
			write(t, repo, "tracked.tf", "a")
			commit(t, repo)
			write(t, repo, "untracked.tf", "b")

			want := list(t, repo)

			t.Setenv(name, "1")

			got := list(t, repo)
			if !slices.Equal(got, want) {
				t.Fatalf("entries = %+v, want %+v", got, want)
			}
		})
	}
}

func TestListIgnoresTheCallersCommonDir(t *testing.T) {
	repo := newCheckout(t)
	other := newCheckout(t)
	write(t, repo, ".git/info/exclude", "secret\n")
	write(t, repo, "secret", "a")
	write(t, repo, "mine", "a")
	t.Setenv("GIT_COMMON_DIR", filepath.Join(other, ".git"))

	wantPaths(t, list(t, repo), "mine")
}

func TestListRefusesWhenGitWarns(t *testing.T) {
	repo := newCheckout(t)
	write(t, repo, "patterns", "secret\n")
	write(t, repo, "secret", "a")
	// git won't follow a linked .gitignore, and warns whoever runs it.
	must(t, os.Symlink("patterns", filepath.Join(repo, ".gitignore")))

	_, err := stagedcopy.List(t.Context(), repo)
	want := "git warned while listing " + repo + ", and Virga stages only a list git is sure of: "

	if err == nil || !strings.HasPrefix(err.Error(), want) || !strings.Contains(err.Error(), "unable to access '.gitignore'") {
		t.Fatalf("List = %v, want git's warning refused", err)
	}
}

func TestListTakesAnIgnoredDirectoryNothingMayRead(t *testing.T) {
	listTakesAnIgnoredDirectory(t, unreadable)
}

func listTakesAnIgnoredDirectory(t *testing.T, forbid forbidding) {
	t.Helper()

	repo := newCheckout(t)
	write(t, repo, ".gitignore", "ignored/\n")
	write(t, repo, "ignored/secret", "a")

	forbid(t, filepath.Join(repo, "ignored"))

	wantPaths(t, list(t, repo), ".gitignore")
}

func TestListRefusesAnEmptyList(t *testing.T) {
	top := newCheckout(t)
	write(t, top, ".gitignore", "*\n")
	write(t, top, "repo/main.tf", "a")
	repo := filepath.Join(top, "repo")

	_, err := stagedcopy.List(t.Context(), repo)
	want := "git lists no file under " + repo + ". A checkout above it may ignore the directory, and git init there gives it a list of its own"

	if err == nil || err.Error() != want {
		t.Fatalf("List = %v, want %q", err, want)
	}
}

func TestListStopsWithItsContext(t *testing.T) {
	bin := t.TempDir()
	must(t, os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nwhile :; do :; done\n"), 0o700)) //nolint:gosec // it has to run
	t.Setenv("PATH", bin)

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()

	_, err := stagedcopy.List(ctx, bin)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("List = %v, want the context's error", err)
	}
}

// replacedByRepository commits what tracked makes at mod, then puts a repository of its own there.
func replacedByRepository(tracked func(t *testing.T, mod string), then ...string) func(*testing.T, string) {
	return func(t *testing.T, repo string) {
		t.Helper()

		mod := filepath.Join(repo, "mod")
		tracked(t, mod)
		write(t, repo, "z", "a")
		commit(t, repo)
		must(t, os.Remove(mod))
		write(t, repo, "mod/file", "a")
		git(t, mod, "init", "--quiet")

		if slices.Contains(then, "commit") {
			commit(t, mod)
		}
	}
}

func TestListRefuses(t *testing.T) {
	link := func(target string) func(*testing.T, string) {
		return func(t *testing.T, repo string) {
			t.Helper()
			must(t, os.Symlink(target, filepath.Join(repo, "bad")))
		}
	}

	tests := map[string]struct {
		make func(t *testing.T, repo string)
		want string
	}{
		"nested repository": {func(t *testing.T, repo string) {
			t.Helper()
			write(t, repo, "nested/file", "a")
			git(t, filepath.Join(repo, "nested"), "init", "--quiet")
		}, "nested is a nested repository"},
		"repository where a file was": {replacedByRepository(func(t *testing.T, mod string) {
			t.Helper()
			must(t, os.WriteFile(mod, []byte("a"), 0o600))
		}), "mod is a nested repository"},
		"repository with a commit where a link was": {replacedByRepository(func(t *testing.T, mod string) {
			t.Helper()
			must(t, os.Symlink("z", mod))
		}, "commit"), "mod is a nested repository"},
		"submodule": {func(t *testing.T, repo string) {
			t.Helper()
			write(t, repo, "nested/file", "a")
			git(t, filepath.Join(repo, "nested"), "init", "--quiet")
			commit(t, filepath.Join(repo, "nested"))
			commit(t, repo)
		}, "nested is a submodule"},
		"absolute link":      {link("/etc/hostname"), "bad points to /etc/hostname, which is absolute"},
		"link to the parent": {link(".."), "bad points to .., which is absolute or leaves"},
		"link to outside":    {link("../outside"), "bad points to ../outside, which is absolute or leaves"},
		"link that climbs after a name": {func(t *testing.T, repo string) {
			t.Helper()
			must(t, os.Symlink(".", filepath.Join(repo, "d")))
			must(t, os.Symlink("d/../outside", filepath.Join(repo, "x")))
		}, "x points to d/../outside, which has .."},
		"link that climbs and stays": {link("sub/../file"), "bad points to sub/../file, which has .."},
		"fifo": {func(t *testing.T, repo string) {
			t.Helper()
			write(t, repo, "pipe", "a")
			commit(t, repo)
			must(t, os.Remove(filepath.Join(repo, "pipe")))
			must(t, syscall.Mkfifo(filepath.Join(repo, "pipe"), 0o600))
		}, "pipe is neither"},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			repo := newCheckout(t)
			tc.make(t, repo)

			_, err := stagedcopy.List(t.Context(), repo)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("List = %v, want an error with %q", err, tc.want)
			}
		})
	}
}

func TestListRefusesOutsideACheckout(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))

	_, err := stagedcopy.List(t.Context(), dir)
	want := dir + " isn't in a git checkout, and Virga stages only what git lists. Run git init there, nothing needs committing"

	if !errors.Is(err, stagedcopy.ErrNotACheckout) || err.Error() != want {
		t.Fatalf("List = %v, want %q wrapping ErrNotACheckout", err, want)
	}
}

func TestListTakesALinkInside(t *testing.T) {
	repo := newCheckout(t)
	write(t, repo, "modules/app/main.tf", "a")
	must(t, os.Symlink("modules/app", filepath.Join(repo, "app")))

	got := list(t, repo)
	wantPaths(t, got, "app", "modules/app/main.tf")

	if got[0].Mode != fs.ModeSymlink || got[0].Link != "modules/app" {
		t.Fatalf("link = %+v", got[0])
	}
}

func TestListTakesALinkThatClimbsFirst(t *testing.T) {
	repo := newCheckout(t)
	write(t, repo, "modules/app/main.tf", "a")
	must(t, os.MkdirAll(filepath.Join(repo, "envs/prod"), 0o750))
	must(t, os.Symlink("../../modules/app", filepath.Join(repo, "envs/prod/mod")))

	got := list(t, repo)
	wantPaths(t, got, "envs/prod/mod", "modules/app/main.tf")

	if got[0].Link != "../../modules/app" {
		t.Fatalf("link = %+v", got[0])
	}
}

func TestListWithoutGit(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", "")

	_, err := stagedcopy.List(t.Context(), dir)
	if !errors.Is(err, stagedcopy.ErrNotACheckout) || !strings.Contains(err.Error(), "needs git") {
		t.Fatalf("List = %v, want ErrNotACheckout naming git", err)
	}
}

func TestLocate(t *testing.T) {
	repo, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	write(t, repo, "virga/go.mod", "module x\n")
	write(t, repo, "virga/sub/main.go", "")

	for _, dir := range []string{"virga", "virga/sub"} {
		gotRepo, adapter, err := stagedcopy.Locate(filepath.Join(repo, dir))
		if err != nil || gotRepo != repo || adapter != "virga" {
			t.Fatalf("Locate(%s) = %q, %q, %v", dir, gotRepo, adapter, err)
		}
	}

	t.Chdir(filepath.Join(repo, "virga", "sub"))

	gotRepo, adapter, err := stagedcopy.Locate("")
	if err != nil || gotRepo != repo || adapter != "virga" {
		t.Fatalf("Locate of the working directory = %q, %q, %v", gotRepo, adapter, err)
	}

	_, _, err = stagedcopy.Locate(t.TempDir())
	if err == nil {
		t.Fatal("Locate without a go.mod succeeded")
	}
}
