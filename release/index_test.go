package release_test

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/lxc/incus-os/incus-osd/api/images"

	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/release"
)

// update is an index entry whose files are x86_64 applications unless typed otherwise.
func update(version string, channels []string, files ...images.UpdateFile) images.UpdateFull {
	u := images.UpdateFull{}
	u.Format = "1.0"
	u.Version = version
	u.Channels = channels
	u.Files = files

	return u
}

func app(filename string) images.UpdateFile {
	return images.UpdateFile{
		Architecture: images.UpdateFileArchitecture64BitX86,
		Filename:     filename,
		Type:         images.UpdateFileTypeApplication,
	}
}

func threeReleases() images.Index {
	return images.Index{Format: "1.0", Updates: []images.UpdateFull{
		update("300", []string{"daily"}, app("x86_64/incus.raw.gz")),
		update("200", []string{"testing", "stable"}, app("x86_64/incus.raw.gz")),
		update("100", []string{"testing", "stable"}, app("x86_64/incus.raw.gz")),
	}}
}

func TestParseIndex(t *testing.T) {
	signed := fake.SignedIndex(t, threeReleases())

	idx, err := release.ParseIndex(signed)
	if err != nil {
		t.Fatalf("ParseIndex: %v", err)
	}

	if !slices.Equal(idx.Stable(), []string{"200", "100"}) {
		t.Fatalf("Stable() = %v", idx.Stable())
	}

	_, ok := idx.Update("300")
	if !ok {
		t.Fatalf("Update(300) not found")
	}

	_, ok = idx.Update("999")
	if ok {
		t.Fatalf("Update(999) found")
	}

	f, ok := idx.File("200", "x86_64/incus.raw.gz")
	if !ok || f.Filename != "x86_64/incus.raw.gz" {
		t.Fatalf("File(200, x86_64/incus.raw.gz) = %v, %v", f, ok)
	}

	_, ok = idx.File("200", "x86_64/nope.gz")
	if ok {
		t.Fatalf("File(200, x86_64/nope.gz) found")
	}

	if !bytes.Equal(idx.Signed, signed) {
		t.Fatalf("Signed differs from the input")
	}
}

func TestParseIndexRejectsPlainJSON(t *testing.T) {
	_, err := release.ParseIndex([]byte(`{"format":"1.0","updates":[]}`))
	if err == nil {
		t.Fatalf("ParseIndex accepted plain JSON")
	}
}

func TestNewest(t *testing.T) {
	idx := &release.Index{Index: threeReleases()}

	version, ok := idx.Newest(release.StableChannel)
	if !ok || version != "200" {
		t.Fatalf("Newest(stable) = %q, %v, want 200", version, ok)
	}

	version, ok = idx.Newest("virga-pinned")
	if ok || version != "" {
		t.Fatalf("Newest(virga-pinned) = %q, %v, want none", version, ok)
	}
}

func TestReadIndex(t *testing.T) {
	u := upstream(t, threeReleases(), incusFiles())

	idx, err := release.ReadIndex(context.Background(), nil, u.URL)
	if err != nil {
		t.Fatalf("ReadIndex: %v", err)
	}

	u.mu.Lock()
	served := u.index
	u.mu.Unlock()

	if !bytes.Equal(idx.Signed, served) || !slices.Equal(idx.Stable(), []string{"200", "100"}) {
		t.Fatalf("ReadIndex gave stable %v and %d bytes, want 200 and 100 and the %d bytes served", idx.Stable(), len(idx.Signed), len(served))
	}

	_, err = release.ReadIndex(context.Background(), nil, u.URL+"/nowhere")
	if err == nil || !strings.Contains(err.Error(), u.URL+"/nowhere/index.sjson") {
		t.Fatalf("ReadIndex of a 404 = %v, want an error that names the URL", err)
	}
}
