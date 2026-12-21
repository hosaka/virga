package probe

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"
	"go.yaml.in/yaml/v4"
)

func TestImageOfAStaticBinary(t *testing.T) {
	exe := staticBinary(t)
	mtime := time.Date(2026, 12, 21, 9, 30, 0, 0, time.UTC)

	data, fingerprint, err := image(exe, mtime)
	if err != nil {
		t.Fatalf("image() = %v, want the image", err)
	}

	sum := sha256.Sum256(data)
	if fingerprint != hex.EncodeToString(sum[:]) {
		t.Errorf("fingerprint %s, want the SHA-256 of the tarball %x", fingerprint, sum)
	}

	names, files := readImage(t, data, mtime)

	want := []string{"metadata.yaml", "rootfs/", "rootfs/dev/", "rootfs/proc/", "rootfs/sys/", "rootfs/tmp/", "rootfs/etc/", "rootfs/data/", "rootfs/sbin/", "rootfs/sbin/init"}
	if !slices.Equal(names, want) {
		t.Errorf("the tarball's entries are %v, want %v", names, want)
	}

	binary, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}

	if !bytes.Equal(files["rootfs/sbin/init"], binary) {
		t.Error("rootfs/sbin/init isn't the executable's bytes")
	}

	var metadata api.ImageMetadata

	err = yaml.Unmarshal(files["metadata.yaml"], &metadata)
	if err != nil {
		t.Fatalf("metadata.yaml: %v", err)
	}

	if runtime.GOARCH == "amd64" && metadata.Architecture != "x86_64" {
		t.Errorf("metadata.yaml has architecture %q, want x86_64", metadata.Architecture)
	}

	if metadata.CreationDate != mtime.Unix() {
		t.Errorf("metadata.yaml has creation_date %d, want the mtime %d", metadata.CreationDate, mtime.Unix())
	}

	_, again, err := image(exe, mtime)
	if err != nil || again != fingerprint {
		t.Errorf("image() again = %s, %v, want the same fingerprint %s", again, err, fingerprint)
	}
}

func TestImageRefusesADynamicBinary(t *testing.T) {
	_, _, err := image("/bin/sh", time.Now())
	if err == nil || !strings.Contains(err.Error(), "CGO_ENABLED=0") {
		t.Fatalf("image(/bin/sh) = %v, want a refusal that names CGO_ENABLED=0", err)
	}
}

// staticBinary builds a main that does nothing with CGO_ENABLED=0 in a temporary module.
func staticBinary(t *testing.T) string {
	t.Helper()

	dir := t.TempDir()

	for name, content := range map[string]string{"go.mod": "module static\n\ngo 1.26\n", "main.go": "package main\n\nfunc main() {}\n"} {
		err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644)
		if err != nil {
			t.Fatal(err)
		}
	}

	exe := filepath.Join(dir, "static")

	build := exec.CommandContext(t.Context(), "go", "build", "-o", exe, ".")
	build.Dir = dir
	build.Env = append(os.Environ(), "CGO_ENABLED=0")

	out, err := build.CombinedOutput()
	if err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	return exe
}

// readImage reads a gzipped tarball's entries in order and their contents by name, and fails the test for an entry that isn't root's with mtime.
func readImage(t *testing.T, data []byte, mtime time.Time) ([]string, map[string][]byte) {
	t.Helper()

	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("the image isn't gzipped: %v", err)
	}

	var names []string

	files := map[string][]byte{}
	tr := tar.NewReader(zr)

	for {
		header, err := tr.Next()
		if err == io.EOF {
			return names, files
		}

		if err != nil {
			t.Fatalf("the image's tarball: %v", err)
		}

		if header.Uid != 0 || header.Gid != 0 || !header.ModTime.Equal(mtime) {
			t.Errorf("%s is %d:%d with mtime %s, want 0:0 with %s", header.Name, header.Uid, header.Gid, header.ModTime, mtime)
		}

		names = append(names, header.Name)

		files[header.Name], err = io.ReadAll(tr)
		if err != nil {
			t.Fatalf("%s: %v", header.Name, err)
		}
	}
}
