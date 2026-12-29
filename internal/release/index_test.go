package release_test

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/lxc/incus-os/incus-osd/api/images"

	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/internal/release"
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

// firstIndex lists 300 on daily and 200 and 100 on stable.
func firstIndex() images.Index {
	return images.Index{Format: "1.0", Updates: []images.UpdateFull{
		update("300", []string{"daily"}),
		update("200", []string{"stable"}),
		update("100", []string{"stable"}),
	}}
}

// secondIndex is firstIndex once upstream published 400 on daily and 250 on stable.
func secondIndex() images.Index {
	return images.Index{Format: "1.0", Updates: []images.UpdateFull{
		update("400", []string{"daily"}),
		update("300", []string{"daily"}),
		update("250", []string{"stable"}),
		update("200", []string{"stable"}),
		update("100", []string{"stable"}),
	}}
}

// thirdIndex is secondIndex once upstream pruned every release of firstIndex.
func thirdIndex() images.Index {
	return images.Index{Format: "1.0", Updates: []images.UpdateFull{
		update("400", []string{"daily"}),
		update("250", []string{"stable"}),
	}}
}

func TestParseIndex(t *testing.T) {
	signed := fake.SignedIndex(t, threeReleases())

	idx, err := release.ParseIndex(signed)
	if err != nil {
		t.Fatalf("ParseIndex: %v", err)
	}

	if !slices.Equal(idx.On(release.StableChannel), []string{"200", "100"}) {
		t.Fatalf("On(stable) = %v", idx.On(release.StableChannel))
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

func TestIndexOn(t *testing.T) {
	first, second := &release.Index{Index: firstIndex()}, &release.Index{Index: secondIndex()}

	if !slices.Equal(first.On("daily"), []string{"300"}) {
		t.Fatalf("first.On(daily) = %v, want 300", first.On("daily"))
	}

	if !slices.Equal(second.On("stable"), []string{"250", "200", "100"}) {
		t.Fatalf("second.On(stable) = %v, want 250, 200 and 100", second.On("stable"))
	}

	if !slices.Equal(first.Channels(), []string{"daily", "stable"}) {
		t.Fatalf("first.Channels() = %v, want daily and stable", first.Channels())
	}
}

func TestReadIndex(t *testing.T) {
	u := upstream(t, threeReleases(), incusFiles())

	idx, err := release.ReadIndex(context.Background(), nil, u.URL)
	if err != nil {
		t.Fatalf("ReadIndex: %v", err)
	}

	stable := idx.On(release.StableChannel)
	if !bytes.Equal(idx.Signed, u.signed()) || !slices.Equal(stable, []string{"200", "100"}) {
		t.Fatalf("ReadIndex gave stable %v and %d bytes, want 200 and 100 and the %d bytes served", stable, len(idx.Signed), len(u.signed()))
	}

	_, err = release.ReadIndex(context.Background(), nil, u.URL+"/nowhere")
	if err == nil || !strings.Contains(err.Error(), u.URL+"/nowhere/index.sjson") {
		t.Fatalf("ReadIndex of a 404 = %v, want an error that names the URL", err)
	}
}
