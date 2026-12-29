package main

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lxc/incus-os/incus-osd/api/images"
	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/internal/release"
	"hosaka.cc/virga/test/pick"
)

func on(version string, channels ...string) images.UpdateFull {
	u := images.UpdateFull{}
	u.Format = "1.0"
	u.Version = version
	u.Channels = channels

	return u
}

// served is the user's store under a temporary cache directory, empty, whose upstream lists updates.
func served(t *testing.T, updates ...images.UpdateFull) *release.Store {
	t.Helper()

	signed := fake.SignedIndex(t, images.Index{Format: "1.0", Updates: updates})

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/index.sjson" {
			http.NotFound(w, r)

			return
		}

		_, _ = w.Write(signed)
	}))
	t.Cleanup(server.Close)

	t.Setenv("XDG_CACHE_HOME", t.TempDir())

	return &release.Store{Dir: release.DefaultDir(), Upstream: server.URL}
}

func TestSkips(t *testing.T) {
	const version = "202612212004"

	file := filepath.Join(t.TempDir(), "passed-daily")

	if skips(file, version) {
		t.Fatal("skips is true with no file")
	}

	for _, c := range []struct {
		content string
		want    bool
	}{
		{"202612212004\n", true},
		{"", false},
		{"202612202004\n", false},
		{"202612212004 extra", false},
	} {
		err := os.WriteFile(file, []byte(c.content), 0o644)
		if err != nil {
			t.Fatal(err)
		}

		if skips(file, version) != c.want {
			t.Errorf("skips with the file %q and version %s = %t, want %t", c.content, version, !c.want, c.want)
		}
	}

	err := os.WriteFile(file, nil, 0o644)
	if err != nil {
		t.Fatal(err)
	}

	if skips(file, "") {
		t.Error("skips is true for an empty file and no version")
	}
}

func TestPassedFileIsBesideTheStore(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", "/xdg")

	got := passedFile("daily")
	if got != "/xdg/virga/passed-daily" {
		t.Fatalf("passedFile(daily) = %s, want /xdg/virga/passed-daily", got)
	}
}

func TestSummary(t *testing.T) {
	server := &api.Server{}
	server.Environment.ServerVersion = "7.6"
	server.Environment.Driver = "lxc | qemu"
	server.Environment.DriverVersion = "7.0.0 | 11.1.3"

	run := pick.Run{Channel: "daily", Release: "202612212004", Older: "202612192303"}

	got := summary(run, "f9bdae8", server, "")

	for _, want := range []string{"202612212004", "daily", "202612192303", "f9bdae8", "Incus: 7.6", "QEMU: 11.1.3", "Firmware: unknown"} {
		if !strings.Contains(got, want) {
			t.Errorf("the summary lacks %q:\n%s", want, got)
		}
	}

	got = summary(run, "f9bdae8", server, "edk2 2026.11")
	if !strings.Contains(got, "Firmware: edk2 2026.11") || strings.Contains(got, "unknown") {
		t.Errorf("the summary of a known firmware:\n%s", got)
	}
}

func TestTakenPrintsOutputLines(t *testing.T) {
	s := served(t, on("202612212004", "daily"), on("202612202004", "daily"), on("202612192303", "stable"))
	s.Channel = "daily"

	requireTaken := func(skipPassed bool, want string) {
		t.Helper()

		var out bytes.Buffer

		err := taken(t.Context(), s, "", skipPassed, &out)
		if err != nil || out.String() != want {
			t.Fatalf("taken, with --skip-passed %t = %q, %v, want %q", skipPassed, out.String(), err, want)
		}
	}

	const lines = "channel=daily\nrelease=202612212004\nolder=202612192303\nskip="

	requireTaken(true, lines+"false\n")

	err := os.MkdirAll(filepath.Dir(passedFile("daily")), 0o755)
	if err != nil {
		t.Fatal(err)
	}

	err = os.WriteFile(passedFile("daily"), []byte("202612202004\n"), 0o644)
	if err != nil {
		t.Fatal(err)
	}

	requireTaken(true, lines+"false\n")

	err = os.WriteFile(passedFile("daily"), []byte("202612212004\n"), 0o644)
	if err != nil {
		t.Fatal(err)
	}

	requireTaken(true, lines+"true\n")
	requireTaken(false, lines+"false\n")
}

func TestPassedPrunesAndRecords(t *testing.T) {
	s := served(t, on("30", "daily"), on("20", "daily"), on("15", "stable"), on("12", "stable"), on("10", "daily"), on("05", "stable"))

	for _, version := range []string{"05", "10", "12", "15", "20", "30"} {
		_, err := s.Ensure(t.Context(), version)
		if err != nil {
			t.Fatalf("Ensure: %v", err)
		}
	}

	t.Setenv("VIRGA_CI_PASSED", "1")

	var out bytes.Buffer

	err := passed(t.Context(), s, "30", &out)
	if err != nil || out.String() != "release 05 is deleted from the store\nrelease 10 is deleted from the store\nrelease 20 is deleted from the store\n" {
		t.Fatalf("passed = %q, %v, want a line for each of 05, 10 and 20", out.String(), err)
	}

	stored, err := s.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	var left []string

	for _, r := range stored {
		left = append(left, r.Version+" on "+strings.Join(r.Channels, " "))
	}

	if strings.Join(left, ", ") != "30 on daily, 15 on stable, 12 on stable" {
		t.Fatalf("the store holds %v, want 30 alone on daily, the stable 15 and the stable 12 before it", left)
	}

	record, err := os.ReadFile(passedFile("daily"))
	if err != nil || string(record) != "30\n" {
		t.Fatalf("passed-daily is %q, %v, want %q", record, err, "30\n")
	}
}

// passedOver is passed-daily after a run of 30 passed where the file held content.
func passedOver(t *testing.T, content string) string {
	t.Helper()

	s := served(t, on("40", "daily"), on("30", "daily"))

	err := os.MkdirAll(filepath.Dir(passedFile("daily")), 0o755)
	if err != nil {
		t.Fatal(err)
	}

	err = os.WriteFile(passedFile("daily"), []byte(content), 0o644)
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("VIRGA_CI_PASSED", "1")

	err = passed(t.Context(), s, "30", io.Discard)
	if err != nil {
		t.Fatalf("passed: %v", err)
	}

	record, err := os.ReadFile(passedFile("daily"))
	if err != nil {
		t.Fatal(err)
	}

	return string(record)
}

func TestPassedKeepsANewerRecord(t *testing.T) {
	got := passedOver(t, "40\n")
	if got != "40\n" {
		t.Fatalf("passed-daily is %q after 30 passed, want the newer 40 it held", got)
	}
}

func TestPassedOverwritesWhatIsNoVersion(t *testing.T) {
	got := passedOver(t, "not a version\n")
	if got != "30\n" {
		t.Fatalf("passed-daily is %q after 30 passed, want 30 in place of what was no version", got)
	}
}

// apart points a command at empty directories, so one that got past its refusal finds no remote and nothing of the developer's.
func apart(t *testing.T) {
	t.Helper()

	for _, variable := range []string{"INCUS_CONF", "INCUS_GLOBAL_CONF", "TMPDIR", "XDG_CACHE_HOME"} {
		t.Setenv(variable, t.TempDir())
	}
}

// refusal is what a command of root's says on stderr with variable at value, which has to make it exit 2 and print nothing.
func refusal(t *testing.T, command, variable, value string) string {
	t.Helper()
	t.Setenv(variable, value)

	var stdout, stderr bytes.Buffer

	cmd := root()
	cmd.SetArgs([]string{command})
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)

	err := cmd.ExecuteContext(t.Context())
	if exitCode(err) != 2 || stdout.Len() != 0 {
		t.Fatalf("%s with %s=%q exits %d and prints %q, %v, want 2 and nothing", command, variable, value, exitCode(err), stdout.String(), err)
	}

	return stderr.String()
}

func TestCleanRefusesWithoutItsVariable(t *testing.T) {
	apart(t)

	for _, value := range []string{"", "0", "yes"} {
		said := refusal(t, "clean", "VIRGA_CI_CLEAN", value)

		for _, want := range []string{"VIRGA_CI_CLEAN=1", "every environment on the virga remote"} {
			if !strings.Contains(said, want) {
				t.Errorf("the refusal with VIRGA_CI_CLEAN=%q lacks %q: %s", value, want, said)
			}
		}
	}
}

func TestPassedRefusesWithoutItsVariable(t *testing.T) {
	apart(t)

	s := served(t, on("30", "daily"), on("10", "daily"))

	for _, version := range []string{"10", "30"} {
		_, err := s.Ensure(t.Context(), version)
		if err != nil {
			t.Fatalf("Ensure: %v", err)
		}
	}

	t.Setenv("VIRGA_CHANNEL", "daily")
	t.Setenv("VIRGA_RELEASE", "30")

	for _, value := range []string{"", "0", "yes"} {
		said := refusal(t, "passed", "VIRGA_CI_PASSED", value)

		for _, want := range []string{"VIRGA_CI_PASSED=1", "deletes from the release store", "writes passed-<channel>"} {
			if !strings.Contains(said, want) {
				t.Errorf("the refusal with VIRGA_CI_PASSED=%q lacks %q: %s", value, want, said)
			}
		}
	}

	stored, err := s.List()
	if err != nil || len(stored) != 2 {
		t.Fatalf("after the refusals the store holds %+v, %v, want 10 and 30 as before", stored, err)
	}

	_, err = os.Stat(passedFile("daily"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("after the refusals passed-daily: %v, want no file", err)
	}
}
