package fake

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/lxc/incus-os/incus-osd/api/images"
	"github.com/smallstep/pkcs7"
)

// SignedIndex frames an index the way upstream's index.sjson is framed, with a dummy signature.
func SignedIndex(t testing.TB, idx images.Index) []byte {
	t.Helper()

	return signedMessage(indexPart(t, idx), []byte{0, 0, 0})
}

// SignedIndexBy frames an index like SignedIndex, signed by a certificate that a root of its own signed.
func SignedIndexBy(t testing.TB, idx images.Index) (sjson []byte, root *x509.Certificate) {
	t.Helper()

	root, rootKey := certificate(t, &x509.Certificate{
		Subject:               pkix.Name{CommonName: "Fake root"},
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}, nil, nil)

	leaf, leafKey := certificate(t, &x509.Certificate{
		Subject:  pkix.Name{CommonName: "Fake update"},
		KeyUsage: x509.KeyUsageDigitalSignature,
	}, root, rootKey)

	part := indexPart(t, idx)

	signed, err := pkcs7.NewSignedData(part)
	if err != nil {
		t.Fatalf("sign index: %v", err)
	}

	signed.SetDigestAlgorithm(pkcs7.OIDDigestAlgorithmSHA256)

	err = signed.AddSigner(leaf, leafKey, pkcs7.SignerInfoConfig{})
	if err != nil {
		t.Fatalf("sign index: %v", err)
	}

	signed.Detach()

	signature, err := signed.Finish()
	if err != nil {
		t.Fatalf("sign index: %v", err)
	}

	return signedMessage(part, signature), root
}

// indexPart is the part of index.sjson that its signature covers.
func indexPart(t testing.TB, idx images.Index) []byte {
	t.Helper()

	data, err := json.Marshal(idx)
	if err != nil {
		t.Fatalf("marshal index: %v", err)
	}

	return slices.Concat([]byte("Content-Type: text/plain\r\n\r\n"), data, []byte("\r\n"))
}

// signedMessage frames a part and its signature as S/MIME.
func signedMessage(part, signature []byte) []byte {
	var b bytes.Buffer
	b.WriteString("MIME-Version: 1.0\n")
	b.WriteString(`Content-Type: multipart/signed; protocol="application/x-pkcs7-signature"; micalg="sha-256"; boundary="----B"` + "\n\n")
	b.WriteString("This is an S/MIME signed message\n\n")
	b.WriteString("------B\n")
	b.Write(part)
	b.WriteString("\n------B\n")
	b.WriteString(`Content-Type: application/x-pkcs7-signature; name="smime.p7s"` + "\n")
	b.WriteString("Content-Transfer-Encoding: base64\n\n")

	for line := range slices.Chunk([]byte(base64.StdEncoding.EncodeToString(signature)), 64) {
		b.Write(line)
		b.WriteString("\n")
	}

	b.WriteString("\n------B--\n")

	return b.Bytes()
}

// certificate makes a key and a certificate for it that is valid now, signed by parent, or by itself without one.
func certificate(t testing.TB, template, parent *x509.Certificate, parentKey *ecdsa.PrivateKey) (*x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}

	if parent == nil {
		parent, parentKey = template, key
	}

	template.NotBefore = time.Now().Add(-time.Hour)
	template.NotAfter = time.Now().Add(time.Hour)

	der, err := x509.CreateCertificate(rand.Reader, template, parent, key.Public(), parentKey)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}

	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}

	return cert, key
}
