package release_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"hosaka.cc/virga/internal/release"
)

// mirrored is a store that holds release 200's index, behind a mirror of 200.
func mirrored(t *testing.T) (*fakeUpstream, *release.Store, *httptest.Server) {
	t.Helper()

	u := upstream(t, threeReleases(), incusFiles())
	s := newStore(t, u)

	_, err := s.Ensure(context.Background(), "200")
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	m := httptest.NewServer(s.Handler("200", ""))
	t.Cleanup(m.Close)

	return u, s, m
}

func get(t *testing.T, url string) (int, []byte) {
	t.Helper()

	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}

	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}

	return resp.StatusCode, body
}

func TestMirrorServesTheSignedIndexUnchanged(t *testing.T) {
	_, s, m := mirrored(t)

	idx, err := s.Index("200")
	if err != nil {
		t.Fatalf("Index: %v", err)
	}

	code, body := get(t, m.URL+"/os/index.sjson")
	if code != http.StatusOK || !bytes.Equal(body, idx.Signed) {
		t.Fatalf("GET /os/index.sjson = %d, %d bytes, want the %d stored bytes", code, len(body), len(idx.Signed))
	}
}

func TestMirrorServesTheIndexOfItsChannel(t *testing.T) {
	s, first, second := ensuredTwice(t, "200", firstIndex(), secondIndex())

	for channel, want := range map[string][]byte{"stable": first, "": second} {
		m := httptest.NewServer(s.Handler("200", channel))
		t.Cleanup(m.Close)

		code, body := get(t, m.URL+"/os/index.sjson")
		if code != http.StatusOK || !bytes.Equal(body, want) {
			t.Fatalf("GET /os/index.sjson on channel %q = %d, %d bytes, want the %d of its index", channel, code, len(body), len(want))
		}
	}
}

func TestMirrorFetchesThrough(t *testing.T) {
	u, _, m := mirrored(t)

	for range 2 {
		code, body := get(t, m.URL+"/os/200/x86_64/incus.raw.gz")
		if code != http.StatusOK || string(body) != "incus 200" {
			t.Fatalf("GET = %d, %q", code, body)
		}
	}

	if u.requests("200/x86_64/incus.raw.gz") != 1 {
		t.Fatalf("upstream saw %d requests for the file over two GETs", u.requests("200/x86_64/incus.raw.gz"))
	}
}

func TestMirrorRefusesUnlistedPaths(t *testing.T) {
	u, s, m := mirrored(t)
	before := u.total()

	for _, path := range []string{"/os/200/x86_64/nope.gz", "/os/999/x86_64/incus.raw.gz", "/os/300/x86_64/incus.raw.gz", "/index.sjson"} {
		code, _ := get(t, m.URL+path)
		if code != http.StatusNotFound {
			t.Fatalf("GET %s = %d, want 404", path, code)
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.URL.Path = "/os/200/../../etc/passwd"
	rec := httptest.NewRecorder()
	s.Handler("200", "").ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "root:") {
		t.Fatalf("GET %s = %d", req.URL.Path, rec.Code)
	}

	if u.total() != before {
		t.Fatalf("upstream saw %d requests for unlisted paths", u.total()-before)
	}
}

func TestMirrorRefusesPost(t *testing.T) {
	_, _, m := mirrored(t)

	resp, err := http.Post(m.URL+"/os/index.sjson", "text/plain", strings.NewReader("x"))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}

	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST = %d, want 405", resp.StatusCode)
	}
}

func TestStartMirror(t *testing.T) {
	u := upstream(t, threeReleases(), incusFiles())
	s := newStore(t, u)

	_, err := s.Ensure(context.Background(), "200")
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	m, err := release.StartMirror(context.Background(), s, "200", "", "127.0.0.1")
	if err != nil {
		t.Fatalf("StartMirror: %v", err)
	}

	if !strings.HasPrefix(m.URL(), "http://127.0.0.1:") || !strings.HasSuffix(m.URL(), "/os") || m.Channel() != "" {
		t.Fatalf("URL() = %s, Channel() = %q, want no channel", m.URL(), m.Channel())
	}

	code, _ := get(t, m.URL()+"/index.sjson")
	if code != http.StatusOK {
		t.Fatalf("GET index.sjson = %d", code)
	}

	err = m.Close()
	if err != nil {
		t.Fatalf("Close: %v", err)
	}

	_, err = http.Get(m.URL() + "/index.sjson")
	if err == nil {
		t.Fatalf("the mirror still answers after Close")
	}
}

func TestStartMirrorNeedsTheStoredRelease(t *testing.T) {
	s := newStore(t, upstream(t, threeReleases(), incusFiles()))

	_, err := release.StartMirror(context.Background(), s, "200", "", "127.0.0.1")
	if err == nil {
		t.Fatalf("StartMirror succeeded without a stored index")
	}
}
