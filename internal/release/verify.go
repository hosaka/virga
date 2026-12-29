package release

import (
	"bytes"
	"context"
	"crypto/x509"
	_ "embed"
	"encoding/asn1"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"slices"
	"time"

	"github.com/smallstep/pkcs7"
)

// ErrSignature is the error that [ParseVerifiedIndex] and [ReadVerifiedIndex]
// wrap when an index has no signature, when its signature is malformed, and
// when the signature is not made under the root that it must be made under.
// Test for it with [errors.Is].
var ErrSignature = errors.New("no valid signature")

// maxSignatureSize bounds how deep wellNested and pkcs7 can recurse. Upstream's signature is 2 KiB.
const maxSignatureSize = 64 << 10

// rootE1 is the root that Operations Center embeds.
//
//go:embed root-E1.crt
var rootE1 []byte

// Root returns the root certificate under which the IncusOS project signs the
// index of its releases. Virga carries a copy of the certificate. Give it to
// [ReadVerifiedIndex] or to [ParseVerifiedIndex] as the root.
func Root() *x509.Certificate {
	block, _ := pem.Decode(rootE1)

	root, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		panic(err)
	}

	return root
}

// ReadVerifiedIndex reads the index of the server at serverURL as [ReadIndex]
// does, and verifies its signature as [ParseVerifiedIndex] does. It returns an
// error that wraps [ErrSignature] when the index is not signed under root.
func ReadVerifiedIndex(ctx context.Context, client *http.Client, serverURL string, root *x509.Certificate) (*Index, error) {
	data, err := fetchIndex(ctx, client, serverURL)
	if err != nil {
		return nil, err
	}

	return ParseVerifiedIndex(data, root)
}

// ParseVerifiedIndex reads the index from sjson, the content of a file
// index.sjson, as [ParseIndex] does. Before that, it makes sure that the
// signature of the message is valid and that the certificate of the signer
// leads to root. It reads the index from exactly the bytes that the signature
// covers.
//
// The certificates must be valid at the time of the call, whatever time the
// signature names. If the signature fails, the error wraps [ErrSignature].
func ParseVerifiedIndex(sjson []byte, root *x509.Certificate) (*Index, error) {
	content, err := verifiedPart(sjson, root)
	if err != nil {
		return nil, fmt.Errorf("index.sjson: %w: %w", ErrSignature, err)
	}

	part, err := mail.ReadMessage(bytes.NewReader(content))
	if err != nil {
		return nil, fmt.Errorf("index.sjson: %w", err)
	}

	return decodeIndex(part.Body, sjson)
}

// verifiedPart gives the signed part of a message, its header included, once its signature verifies under root.
func verifiedPart(sjson []byte, root *x509.Certificate) ([]byte, error) {
	content, signature, err := splitSigned(sjson)
	if err != nil {
		return nil, err
	}

	// Without this, pkcs7 reads elements that overlap over and over, until the memory runs out.
	err = wellNested(signature)
	if err != nil {
		return nil, fmt.Errorf("not well nested DER: %w", err)
	}

	signed, err := pkcs7.Parse(signature)
	if err != nil {
		return nil, err
	}

	signed.Content = content

	roots := x509.NewCertPool()
	roots.AddCert(root)

	// Like the nodes' openssl, this checks the certificates now and not at the time the signature claims.
	err = signed.VerifyWithChainAtTime(roots, time.Now())

	var mismatch *pkcs7.MessageDigestMismatchError
	if errors.As(err, &mismatch) {
		return nil, errors.New("the content isn't what was signed")
	}

	if err != nil {
		return nil, err
	}

	return content, nil
}

// wellNested fails unless each of the DER elements in data, at any depth, ends within the one around it.
func wellNested(data []byte) error {
	for len(data) > 0 {
		var element asn1.RawValue

		rest, err := asn1.Unmarshal(data, &element)
		if err != nil {
			return err
		}

		if element.IsCompound {
			err = wellNested(element.Bytes)
			if err != nil {
				return err
			}
		}

		data = rest
	}

	return nil
}

// splitSigned gives a message's signed part in canonical form, with CRLF line ends, and its decoded signature.
func splitSigned(sjson []byte) (content, signature []byte, err error) {
	reader, boundary, err := signedBody(sjson)
	if err != nil {
		return nil, nil, err
	}

	body, err := io.ReadAll(reader)
	if err != nil {
		return nil, nil, err
	}

	crlf := []byte("\r\n")
	body = bytes.ReplaceAll(body, crlf, []byte("\n"))
	body = bytes.ReplaceAll(body, []byte("\n"), crlf)

	// What precedes the first part, the two parts and what follows the last, each from the end of its boundary on.
	pieces := bytes.SplitN(slices.Concat(crlf, body), []byte("\r\n--"+boundary), 5)
	if len(pieces) != 4 || !bytes.HasPrefix(pieces[1], crlf) || !bytes.HasPrefix(pieces[2], crlf) || !bytes.HasPrefix(pieces[3], []byte("--")) {
		return nil, nil, errors.New("the message isn't one part and its signature")
	}

	_, encoded, _ := bytes.Cut(pieces[2], []byte("\r\n\r\n"))
	if len(encoded) > maxSignatureSize {
		return nil, nil, fmt.Errorf("a signature of %d bytes, more than the %d it may have", len(encoded), maxSignatureSize)
	}

	signature, err = base64.StdEncoding.DecodeString(string(encoded))
	if err != nil {
		return nil, nil, err
	}

	return pieces[1][len(crlf):], signature, nil
}
