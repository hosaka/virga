package seed_test

import (
	"bytes"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/kdomanski/iso9660"

	"hosaka.cc/virga/internal/seed"
)

func TestImage(t *testing.T) {
	files, err := seed.Files(node())
	if err != nil {
		t.Fatalf("Files: %v", err)
	}

	var buf bytes.Buffer

	err = seed.Image(&buf, files)
	if err != nil {
		t.Fatalf("Image: %v", err)
	}

	img, err := iso9660.OpenImage(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatalf("OpenImage: %v", err)
	}

	label, err := img.Label()
	if err != nil || label != seed.Label {
		t.Fatalf("Label() = %q, %v", label, err)
	}

	root, err := img.RootDir()
	if err != nil {
		t.Fatalf("RootDir: %v", err)
	}

	children, err := root.GetChildren()
	if err != nil {
		t.Fatalf("GetChildren: %v", err)
	}

	var names []string

	for _, c := range children {
		name := strings.TrimSuffix(strings.ToLower(c.Name()), ";1")
		names = append(names, name)

		if name != "install.yaml" {
			continue
		}

		content, err := io.ReadAll(c.Reader())
		if err != nil || !bytes.Equal(content, files["install.yaml"]) {
			t.Fatalf("install.yaml reads back %q, %v", content, err)
		}
	}

	slices.Sort(names)

	want := []string{"applications.yaml", "incus.yaml", "install.yaml", "network.yaml", "provider.yaml", "update.yaml"}
	if !slices.Equal(names, want) {
		t.Fatalf("the image's root holds %v, want %v", names, want)
	}
}
