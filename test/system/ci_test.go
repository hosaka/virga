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

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/env"
	"hosaka.cc/virga/substrate"
)

// TestCIClean runs test/ci clean, which deletes every environment on the virga remote, so it skips where the remote holds one it didn't make.
func TestCIClean(t *testing.T) {
	h := host(t)
	r := raw(t)

	skipOverOthers(t, h, "")

	tmp := t.TempDir()
	cleaned := filepath.Join(tmp, "virga-system")
	suiteState := os.Getenv("XDG_STATE_HOME")

	for _, dir := range []string{filepath.Join(cleaned, "state"), suiteState} {
		err := os.MkdirAll(dir, 0o755)
		if err != nil {
			t.Fatal(err)
		}
	}

	err := os.WriteFile(filepath.Join(cleaned, "state", "marker"), nil, 0o644)
	if err != nil {
		t.Fatal(err)
	}

	n := name(t)

	e, err := env.Create(h, env.Spec{Topology: oneNodeTopology(n), Release: "test", Settings: settings(t), Command: "test"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	// A holder on another host, whose lock only an unlock removes.
	setHolder(t, n, `{"host":"elsewhere","pid":1}`)

	other := n + "-other"

	err = r.CreateProject(api.ProjectsPost{Name: other})
	if err != nil {
		t.Fatalf("raw CreateProject: %v", err)
	}

	t.Cleanup(func() { _ = r.DeleteProject(other) })

	// Again, since clean deletes whatever the remote holds by now.
	skipOverOthers(t, h, n)

	clean := func() (string, error) {
		cmd := exec.CommandContext(t.Context(), "go", "run", "./test/ci", "clean")
		cmd.Dir = checkout(t)
		cmd.Env = append(cmd.Environ(), "TMPDIR="+tmp)

		out, err := cmd.CombinedOutput()

		return string(out), err
	}

	out, err := clean()
	if err != nil || out != "environment "+n+" is deleted\n" {
		t.Fatalf("test/ci clean = %q, %v, want a line for %s alone", out, err, n)
	}

	requireGone(t, n, e.Settings.Pool)

	_, _, err = r.GetProject(other)
	if err != nil {
		t.Fatalf("the project %s, which isn't Virga's, is gone: %v", other, err)
	}

	_, err = os.Stat(cleaned)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s is still there: %v", cleaned, err)
	}

	_, err = os.Stat(suiteState)
	if err != nil {
		t.Fatalf("the suite's state directory is gone: %v", err)
	}

	out, err = clean()
	if err != nil || out != "" {
		t.Fatalf("test/ci clean again = %q, %v, want nothing to do and nothing said", out, err)
	}
}

// skipOverOthers skips the test when the virga remote holds an environment other than mine.
func skipOverOthers(t *testing.T, h *substrate.Host, mine string) {
	t.Helper()

	list, err := env.List(h)
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	var others []string

	for _, e := range list {
		if e.Name != mine {
			others = append(others, e.Name)
		}
	}

	if len(others) != 0 {
		t.Skipf("the virga remote holds environments this test didn't make (%s), and test/ci clean would delete them", strings.Join(others, ", "))
	}
}
