package probe

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/klauspost/pgzip"
	"github.com/lxc/incus/v7/shared/osarch"
)

// entry is a file or, when its name ends in a slash, a directory of the image's tarball.
type entry struct {
	name    string
	mode    int64
	content []byte
}

// image is the probe's image of the executable at path, and its fingerprint. It refuses a binary that isn't statically linked.
func image(path string, mtime time.Time) (data []byte, fingerprint string, err error) {
	exe, err := os.ReadFile(path)
	if err != nil {
		return nil, "", fmt.Errorf("the probe's executable: %w", err)
	}

	err = static(path, exe)
	if err != nil {
		return nil, "", err
	}

	arch, err := architecture()
	if err != nil {
		return nil, "", fmt.Errorf("the probe's architecture: %w", err)
	}

	// Whole seconds, so the entries and creation_date agree.
	mtime = time.Unix(mtime.Unix(), 0)

	data, err = pack(mtime, []entry{
		{"metadata.yaml", 0o644, fmt.Appendf(nil, "architecture: %s\ncreation_date: %d\n", arch, mtime.Unix())},
		{"rootfs/", 0o755, nil},
		{"rootfs/dev/", 0o755, nil},
		{"rootfs/proc/", 0o555, nil},
		{"rootfs/sys/", 0o555, nil},
		{"rootfs/tmp/", 0o1777, nil},
		{"rootfs/etc/", 0o755, nil},
		{"rootfs/data/", 0o755, nil},
		{"rootfs/sbin/", 0o755, nil},
		{"rootfs/sbin/init", 0o755, exe},
	})
	if err != nil {
		return nil, "", fmt.Errorf("packing the probe's image: %w", err)
	}

	sum := sha256.Sum256(data)

	return data, hex.EncodeToString(sum[:]), nil
}

// architecture is Incus's name for the architecture the running executable was built for.
func architecture() (string, error) {
	id, err := osarch.ArchitectureID(runtime.GOARCH)
	if err != nil {
		return "", err
	}

	return osarch.ArchitectureName(id)
}

// pack is the gzipped tarball of entries, each root's with mtime.
func pack(mtime time.Time, entries []entry) ([]byte, error) {
	var buf bytes.Buffer

	zw := pgzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)

	for _, e := range entries {
		header := &tar.Header{Name: e.name, Typeflag: tar.TypeReg, Mode: e.mode, Size: int64(len(e.content)), ModTime: mtime}
		if strings.HasSuffix(e.name, "/") {
			header.Typeflag = tar.TypeDir
		}

		err := tw.WriteHeader(header)
		if err == nil {
			_, err = tw.Write(e.content)
		}

		if err != nil {
			return nil, fmt.Errorf("%s: %w", e.name, err)
		}
	}

	err := tw.Close()
	if err == nil {
		err = zw.Close()
	}

	if err != nil {
		return nil, err
	}

	return buf.Bytes(), nil
}

// static refuses an executable that asks for a dynamic loader or a shared library, since the image has neither.
func static(path string, exe []byte) error {
	f, err := elf.NewFile(bytes.NewReader(exe))
	if err != nil {
		return fmt.Errorf("the probe's executable %s: %w", path, err)
	}

	var needs []string

	for _, prog := range f.Progs {
		if prog.Type != elf.PT_INTERP {
			continue
		}

		interpreter, err := io.ReadAll(prog.Open())
		if err != nil {
			return fmt.Errorf("the interpreter of the probe's executable %s: %w", path, err)
		}

		needs = append(needs, strings.TrimRight(string(interpreter), "\x00"))
	}

	libraries, err := f.ImportedLibraries()
	if err != nil {
		return fmt.Errorf("the libraries of the probe's executable %s: %w", path, err)
	}

	needs = append(needs, libraries...)

	if len(needs) > 0 {
		return fmt.Errorf("the probe's executable %s isn't statically linked, it needs %s. Build it with CGO_ENABLED=0", path, strings.Join(needs, ", "))
	}

	return nil
}
