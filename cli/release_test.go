package cli_test

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lxc/incus-os/incus-osd/api/images"
)

// storeReleases makes XDG_CACHE_HOME a release store holding 200, on testing and stable, and 100, each with its signed index, and returns the store's directory.
func storeReleases(t *testing.T) string {
	t.Helper()

	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)

	idx := images.Index{Format: "1.0"}

	for _, version := range []string{"200", "100"} {
		u := images.UpdateFull{}
		u.Format = "1.0"
		u.Version = version
		u.Channels = []string{"testing", "stable"}

		idx.Updates = append(idx.Updates, u)
	}

	data, err := json.Marshal(idx)
	if err != nil {
		t.Fatal(err)
	}

	// Upstream's index.sjson, with a dummy signature.
	signed := "MIME-Version: 1.0\nContent-Type: multipart/signed; protocol=\"application/x-pkcs7-signature\"; boundary=\"B\"\n\n" +
		"--B\nContent-Type: text/plain\n\n" + string(data) + "\n--B\nContent-Type: application/x-pkcs7-signature\n\nAAAA\n--B--\n"

	dir := filepath.Join(cache, "virga", "releases")
	for _, version := range []string{"200", "100"} {
		write(t, filepath.Join(dir, version, "index.sjson"), signed)
	}

	return dir
}

func TestReleaseList(t *testing.T) {
	storeReleases(t)

	code, stdout, stderr := virga(t, "release", "list")

	rows := cells(stdout)
	if code != 0 || len(rows) != 3 || rows[0][0] != "VERSION" || rows[1][0] != "200" || rows[2][0] != "100" {
		t.Fatalf("release list = %d, %q, %q, want a table with 200's row, then 100's", code, stdout, stderr)
	}

	code, stdout, stderr = virga(t, "release", "list", "-c", "v", "--format", "csv")
	if code != 0 || stdout != "200\n100\n" {
		t.Fatalf("release list -c v --format csv = %d, %q, %q, want the versions, newest first", code, stdout, stderr)
	}

	code, stdout, stderr = virga(t, "release", "list", "-c", "v", "--format", "json")

	var records []map[string]any

	err := json.Unmarshal([]byte(stdout), &records)
	if code != 0 || err != nil || len(records) != 2 || len(records[0]) != 4 || records[0]["channels"] == nil {
		t.Fatalf("release list -c v --format json = %d, %q, %q, want the whole records", code, stdout, stderr)
	}

	code, _, stderr = virga(t, "release", "list", "-c", "x")
	if code != 2 || !strings.Contains(stderr, "x") {
		t.Fatalf("release list -c x = %d, %q, want 2 naming the column", code, stderr)
	}
}

func TestReleaseDelete(t *testing.T) {
	dir := storeReleases(t)

	code, stdout, stderr := virga(t, "release", "delete", "100")
	if code != 0 {
		t.Fatalf("release delete 100 = %d, %q, %q, want 0", code, stdout, stderr)
	}

	_, err := os.Stat(filepath.Join(dir, "100"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("100's directory after release delete 100: %v", err)
	}

	code, _, stderr = virga(t, "release", "delete", "999")
	if code != 1 || !strings.Contains(stderr, "999") {
		t.Fatalf("release delete 999 = %d, %q, want 1 naming 999", code, stderr)
	}
}

func TestEnvRefusesEnvFlag(t *testing.T) {
	for _, args := range [][]string{{"env", "list", "--env", "x"}, {"env", "delete", "x", "--cluster", "lab"}, {"release", "list", "--env", "x"}} {
		code, _, stderr := virga(t, args...)

		flag := args[len(args)-2]
		if code != 2 || !strings.Contains(stderr, flag) || strings.Contains(stderr, "incus remote add") {
			t.Fatalf("%v = %d, %q, want 2 naming %s before reaching the host", args, code, stderr, flag)
		}
	}
}

func TestEnvShowFormat(t *testing.T) {
	code, _, stderr := virga(t, "env", "show", "--format", "table")
	if code != 2 || !strings.Contains(stderr, "yaml") || strings.Contains(stderr, "incus remote add") {
		t.Fatalf("env show --format table = %d, %q, want 2 naming yaml before reaching the host", code, stderr)
	}
}
