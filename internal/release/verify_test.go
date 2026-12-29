package release_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/smallstep/pkcs7"

	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/internal/release"
)

// replaced is a signed index with the first of an old text made new.
func replaced(t *testing.T, sjson []byte, old, text string) []byte {
	t.Helper()

	if !bytes.Contains(sjson, []byte(old)) {
		t.Fatalf("the signed index has no %q", old)
	}

	return bytes.Replace(sjson, []byte(old), []byte(text), 1)
}

// wantUnsigned fails the test unless err is ErrSignature, names the index and says why.
func wantUnsigned(t *testing.T, err error, why string) {
	t.Helper()

	if !errors.Is(err, release.ErrSignature) || !strings.Contains(err.Error(), "index.sjson") || !strings.Contains(err.Error(), why) {
		t.Fatalf("error = %v, want ErrSignature, the index's name and %q", err, why)
	}
}

// overlapping is a signature of 64 bytes whose elements run past their parents, so that pkcs7 reads each many times.
func overlapping() []byte {
	signature := make([]byte, 64)

	for i := 0; i < len(signature); i += 4 {
		copy(signature[i:], []byte{0x30, byte(len(signature) - i - 2), 0x30, 0x02})
	}

	// The innermost has no child.
	copy(signature[62:], []byte{0, 0})

	return signature
}

func TestParseVerifiedIndex(t *testing.T) {
	sjson, root := fake.SignedIndexBy(t, threeReleases())

	want, err := release.ParseIndex(sjson)
	if err != nil {
		t.Fatalf("ParseIndex: %v", err)
	}

	messages := map[string][]byte{
		"as signed":                   sjson,
		"with bare line feeds":        bytes.ReplaceAll(sjson, []byte("\r\n"), []byte("\n")),
		"with text outside its parts": slices.Concat(replaced(t, sjson, "This is", `{"format":"2.0"}`+"\nThis is"), []byte(`{"format":"2.0"}`)),
	}

	for name, message := range messages {
		t.Run(name, func(t *testing.T) {
			idx, err := release.ParseVerifiedIndex(message, root)
			if err != nil {
				t.Fatalf("ParseVerifiedIndex: %v", err)
			}

			if !reflect.DeepEqual(idx.Index, want.Index) {
				t.Fatalf("index = %+v, want %+v", idx.Index, want.Index)
			}

			if !bytes.Equal(idx.Signed, message) {
				t.Fatalf("Signed differs from the input")
			}
		})
	}
}

func TestReadVerifiedIndex(t *testing.T) {
	u := upstream(t, threeReleases(), incusFiles())

	_, err := release.ReadVerifiedIndex(context.Background(), nil, u.URL, release.Root())
	wantUnsigned(t, err, "not well nested DER")

	sjson, root := fake.SignedIndexBy(t, threeReleases())

	u.mu.Lock()
	u.index = sjson
	u.mu.Unlock()

	idx, err := release.ReadVerifiedIndex(context.Background(), nil, u.URL, root)
	if err != nil {
		t.Fatalf("ReadVerifiedIndex: %v", err)
	}

	if !bytes.Equal(idx.Signed, sjson) {
		t.Fatalf("Signed differs from what was served")
	}
}

func TestIndexSignedByAnother(t *testing.T) {
	sjson, _ := fake.SignedIndexBy(t, threeReleases())
	_, other := fake.SignedIndexBy(t, threeReleases())

	_, err := release.ParseVerifiedIndex(sjson, other)
	wantUnsigned(t, err, "unknown authority")
}

func TestIndexWhoseSignerExpired(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sjson, root := fake.SignedIndexBy(t, threeReleases())

		time.Sleep(24 * time.Hour)

		_, err := release.ParseVerifiedIndex(sjson, root)
		wantUnsigned(t, err, "certificate has expired")
	})
}

func TestIndexChangedAfterItWasSigned(t *testing.T) {
	sjson, root := fake.SignedIndexBy(t, threeReleases())
	unsigned := "------B\nContent-Type: text/plain\r\n\r\n" + `{"format":"2.0"}` + "\r\n\n"
	signature := sjson[bytes.LastIndex(sjson, []byte("------B\n")):bytes.LastIndex(sjson, []byte("------B--"))]

	tests := map[string]struct {
		message []byte
		why     string
	}{
		"a byte of its content":       {replaced(t, sjson, `"version":"200"`, `"version":"201"`), "the content isn't what was signed"},
		"a part ahead of the signed":  {replaced(t, sjson, "------B\n", unsigned+"------B\n"), "isn't one part and its signature"},
		"a part behind the signature": {replaced(t, sjson, "------B--", unsigned+"------B--"), "isn't one part and its signature"},
		"a second signature":          {replaced(t, sjson, "------B--", string(signature)+"------B--"), "isn't one part and its signature"},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := release.ParseVerifiedIndex(tt.message, root)
			wantUnsigned(t, err, tt.why)
		})
	}
}

func TestIndexWithNoSignature(t *testing.T) {
	_, root := fake.SignedIndexBy(t, threeReleases())
	dummy := fake.SignedIndex(t, threeReleases())

	noSigner, err := pkcs7.DegenerateCertificate(root.Raw)
	if err != nil {
		t.Fatalf("DegenerateCertificate: %v", err)
	}

	signature := func(der []byte) []byte {
		return replaced(t, dummy, "AAAA", base64.StdEncoding.EncodeToString(der))
	}

	tests := map[string]struct {
		message []byte
		why     string
	}{
		"a dummy":               {dummy, "not well nested DER"},
		"no signer":             {signature(noSigner), "no signers"},
		"elements that overlap": {signature(overlapping()), "not well nested DER"},
		"more than it may have": {signature(make([]byte, 64<<10)), "more than the 65536"},
		"not base64":            {replaced(t, dummy, "AAAA", "????"), "base64"},
		"no signature part":     {slices.Concat(dummy[:bytes.LastIndex(dummy, []byte("------B\n"))], []byte("------B--\n")), "isn't one part and its signature"},
		"plain JSON":            {[]byte(`{"format":"1.0","updates":[]}`), "Content-Type"},
		"nothing":               {nil, "empty"},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := release.ParseVerifiedIndex(tt.message, root)
			wantUnsigned(t, err, tt.why)
		})
	}
}

func TestRootIsUpstreams(t *testing.T) {
	const want = "10d0900012cf8e60e023b4c29632576359639ff9f25324684c744c8a0cec8d47"

	got := fmt.Sprintf("%x", sha256.Sum256(release.Root().Raw))
	if got != want {
		t.Fatalf("sha256 of the root = %s, want %s", got, want)
	}
}
