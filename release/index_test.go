package release_test

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"

	"github.com/lxc/incus-os/incus-osd/api/images"

	"hosaka.cc/virga/release"
)

// signedIndex frames an index the way upstream's index.sjson is framed, with a dummy signature.
func signedIndex(t *testing.T, idx images.Index) []byte {
	t.Helper()

	data, err := json.Marshal(idx)
	if err != nil {
		t.Fatalf("marshal index: %v", err)
	}

	var b bytes.Buffer
	b.WriteString("MIME-Version: 1.0\n")
	b.WriteString(`Content-Type: multipart/signed; protocol="application/x-pkcs7-signature"; micalg="sha-256"; boundary="----B"` + "\n\n")
	b.WriteString("This is an S/MIME signed message\n\n")
	b.WriteString("------B\n")
	b.WriteString("Content-Type: text/plain\r\n\r\n")
	b.Write(data)
	b.WriteString("\n------B\n")
	b.WriteString(`Content-Type: application/x-pkcs7-signature; name="smime.p7s"` + "\n")
	b.WriteString("Content-Transfer-Encoding: base64\n\n")
	b.WriteString("AAAA\n")
	b.WriteString("------B--\n")

	return b.Bytes()
}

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
	signed := signedIndex(t, threeReleases())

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
