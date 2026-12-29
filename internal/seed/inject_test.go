package seed_test

import (
	"archive/tar"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/internal/seed"
)

// entries are the names in the tar archive r starts with, in order, each of which has to be of mode 0600.
func entries(t *testing.T, r io.Reader) []string {
	t.Helper()

	var names []string

	for tr := tar.NewReader(r); ; {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return names
		}

		if err != nil {
			t.Fatalf("the archive after %v: %v", names, err)
		}

		if h.Mode != 0o600 {
			t.Fatalf("%s has mode %o, want 600", h.Name, h.Mode)
		}

		names = append(names, h.Name)
	}
}

// archive is the tar of an install and a network seed.
func archive(t *testing.T) []byte {
	t.Helper()

	data, err := seed.Tar(map[string][]byte{"network.yaml": []byte("n"), "install.yaml": []byte("i")})
	if err != nil {
		t.Fatalf("Tar: %v", err)
	}

	return data
}

func TestTar(t *testing.T) {
	data := archive(t)

	if string(data[257:262]) != "ustar" {
		t.Fatalf("bytes 257 to 262 are %q, want ustar", data[257:262])
	}

	names := entries(t, bytes.NewReader(data))
	if !slices.Equal(names, []string{"install.yaml", "network.yaml"}) {
		t.Fatalf("the archive has %v, want install.yaml, then network.yaml", names)
	}
}

func TestInject(t *testing.T) {
	image := fake.GPTImage(t, "esp", "seed-data", "root")

	err := seed.Inject(image, image, archive(t))
	if err != nil {
		t.Fatalf("Inject: %v", err)
	}

	names := entries(t, io.NewSectionReader(image, (2048+2048)*512, 1<<20))
	if !slices.Equal(names, []string{"install.yaml", "network.yaml"}) {
		t.Fatalf("the seed partition has %v, want install.yaml and network.yaml", names)
	}
}

func TestInjectRefuses(t *testing.T) {
	plain, err := os.Create(filepath.Join(t.TempDir(), "plain.img"))
	if err == nil {
		err = plain.Truncate(4 << 20)
	}

	if err != nil {
		t.Fatalf("an image with no GPT: %v", err)
	}

	t.Cleanup(func() { plain.Close() })

	refusals := []struct {
		name  string
		image *os.File
		tar   []byte
		want  string // in the error
	}{
		{"no GPT", plain, archive(t), "GPT"},
		{"another label", fake.GPTImage(t, "esp", "other"), archive(t), "seed-data"},
		{"one partition", fake.GPTImage(t, "esp"), archive(t), "seed-data"},
		{"a tar larger than the partition", fake.GPTImage(t, "esp", "seed-data"), make([]byte, 2<<20), "larger"},
	}

	for _, r := range refusals {
		before, err := os.ReadFile(r.image.Name())
		if err != nil {
			t.Fatalf("%s: %v", r.name, err)
		}

		err = seed.Inject(r.image, r.image, r.tar)
		if err == nil || !strings.Contains(err.Error(), r.want) {
			t.Fatalf("%s: Inject = %v, want an error with %s in it", r.name, err, r.want)
		}

		after, err := os.ReadFile(r.image.Name())
		if err != nil || !bytes.Equal(before, after) {
			t.Fatalf("%s: the image changed, %v", r.name, err)
		}
	}
}
