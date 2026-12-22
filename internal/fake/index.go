package fake

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/lxc/incus-os/incus-osd/api/images"
)

// SignedIndex frames an index the way upstream's index.sjson is framed, with a dummy signature.
func SignedIndex(t testing.TB, idx images.Index) []byte {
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
