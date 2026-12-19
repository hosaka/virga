package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lxc/incus-os/incus-osd/api/images"

	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/topology"
)

// storeReleases makes XDG_CACHE_HOME a release store holding 200, on testing and stable, and 100, each with its signed index listing an ISO per architecture, and returns the store's directory.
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

		for _, arch := range []images.UpdateFileArchitecture{images.UpdateFileArchitecture64BitX86, images.UpdateFileArchitecture64BitARM} {
			u.Files = append(u.Files, images.UpdateFile{Architecture: arch, Filename: isoFile(arch, version) + ".gz", Type: images.UpdateFileTypeImageISO})
		}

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

// isoFile is the decompressed install ISO of the release for arch, as the store names it.
func isoFile(arch images.UpdateFileArchitecture, version string) string {
	return string(arch) + "/IncusOS_" + version + ".iso"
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

	_, stdout, _ := virga(t, "env", "show", "--help")
	if !strings.Contains(stdout, `yaml or json (default "yaml")`) || strings.Contains(stdout, "table") {
		t.Fatalf("env show --help is %q, want yaml its default, json the other and no table", stdout)
	}
}

// event is the one JSON line out holds, which has to be an event of kind.
func event(t *testing.T, out, kind string) string {
	t.Helper()

	var e struct {
		Time    time.Time `json:"time"`
		Kind    string    `json:"kind"`
		Message string    `json:"message"`
	}

	err := json.Unmarshal([]byte(out), &e)
	if err != nil || strings.Count(out, "\n") != 1 || e.Kind != kind || e.Time.IsZero() {
		t.Fatalf("the output is %q, %v, want one JSON line of an event of kind %s", out, err, kind)
	}

	return e.Message
}

func TestLinesAreEventsInJSON(t *testing.T) {
	lab(t)

	dir := storeReleases(t)
	for _, arch := range []images.UpdateFileArchitecture{images.UpdateFileArchitecture64BitX86, images.UpdateFileArchitecture64BitARM} {
		write(t, filepath.Join(dir, "200", isoFile(arch, "200")), "iso")
	}

	file := filepath.Join(t.TempDir(), "lab.json")

	code, stdout, stderr := virga(t, "model", "record", file, "--cluster", "lab", "--format", "json")
	if code != 0 || event(t, stdout, "model") != "recorded 3 nodes of lab to "+file {
		t.Fatalf("model record --format json = %d, %q, %q, want what it recorded as an event", code, stdout, stderr)
	}

	code, stdout, stderr = virga(t, "release", "delete", "100", "--format", "json")
	if code != 0 || event(t, stdout, "release") != "release 100 is deleted from the store" {
		t.Fatalf("release delete 100 --format json = %d, %q, %q, want the deleted release as an event", code, stdout, stderr)
	}

	// Cancelled, fetch asks nothing of upstream and finds the stored release.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	var out, errOut bytes.Buffer

	code = cli.Run(ctx, cli.Config{Modules: []module.Module{incusos.Module{}, cluster.Module{}}, Topology: topology.Reference()}, []string{"release", "fetch", "200", "--format", "json"}, &out, &errOut)
	if code != 0 || !strings.HasPrefix(event(t, out.String(), "release"), "release 200 is in the store, its install ISO at "+filepath.Join(dir, "200")) {
		t.Fatalf("release fetch 200 --format json = %d, %q, %q, want the release and its ISO as an event", code, out.String(), errOut.String())
	}
}
