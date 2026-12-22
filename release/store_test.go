package release_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/lxc/incus-os/incus-osd/api/images"

	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/release"
)

// fakeUpstream serves /index.sjson and /<version>/<filename> and counts the requests for each.
type fakeUpstream struct {
	*httptest.Server

	mu    sync.Mutex
	index []byte
	files map[string][]byte
	hits  map[string]int
	cut   map[string]bool
}

// upstream serves idx and files, keyed "<version>/<filename>", with each file's sha256 and size in the index.
func upstream(t *testing.T, idx images.Index, files map[string][]byte) *fakeUpstream {
	t.Helper()

	u := &fakeUpstream{hits: map[string]int{}, cut: map[string]bool{}}
	u.set(t, idx, files)
	u.Server = httptest.NewServer(http.HandlerFunc(u.handle))
	t.Cleanup(u.Close)

	return u
}

func (u *fakeUpstream) set(t *testing.T, idx images.Index, files map[string][]byte) {
	t.Helper()

	for i := range idx.Updates {
		for j := range idx.Updates[i].Files {
			f := &idx.Updates[i].Files[j]

			content, ok := files[idx.Updates[i].Version+"/"+f.Filename]
			if !ok {
				continue
			}

			sum := sha256.Sum256(content)
			f.Sha256 = hex.EncodeToString(sum[:])
			f.Size = int64(len(content))
		}
	}

	signed := fake.SignedIndex(t, idx)

	u.mu.Lock()
	defer u.mu.Unlock()

	u.index = signed
	u.files = map[string][]byte{}

	for k, v := range files {
		u.files[k] = v
	}
}

// serve replaces what a path serves, leaving the index as it is.
func (u *fakeUpstream) serve(path string, content []byte) {
	u.mu.Lock()
	defer u.mu.Unlock()

	u.files[path] = content
}

// cutShort makes a path's response stop halfway.
func (u *fakeUpstream) cutShort(path string, cut bool) {
	u.mu.Lock()
	defer u.mu.Unlock()

	u.cut[path] = cut
}

func (u *fakeUpstream) requests(path string) int {
	u.mu.Lock()
	defer u.mu.Unlock()

	return u.hits[path]
}

func (u *fakeUpstream) total() int {
	u.mu.Lock()
	defer u.mu.Unlock()

	n := 0
	for _, v := range u.hits {
		n += v
	}

	return n
}

func (u *fakeUpstream) handle(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/")

	u.mu.Lock()
	u.hits[path]++
	index := u.index
	content, ok := u.files[path]
	cut := u.cut[path]
	u.mu.Unlock()

	if path == "index.sjson" {
		_, _ = w.Write(index)

		return
	}

	if !ok {
		http.NotFound(w, r)

		return
	}

	if cut {
		w.Header().Set("Content-Length", strconv.Itoa(len(content)))
		_, _ = w.Write(content[:len(content)/2])

		panic(http.ErrAbortHandler)
	}

	_, _ = w.Write(content)
}

func newStore(t *testing.T, u *fakeUpstream) *release.Store {
	t.Helper()

	return &release.Store{Dir: t.TempDir(), Upstream: u.URL}
}

func incusFiles() map[string][]byte {
	return map[string][]byte{
		"300/x86_64/incus.raw.gz": []byte("incus 300"),
		"200/x86_64/incus.raw.gz": []byte("incus 200"),
		"100/x86_64/incus.raw.gz": []byte("incus 100"),
	}
}

func TestDefaultDir(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", "/xdg")

	if release.DefaultDir() != "/xdg/virga/releases" {
		t.Fatalf("DefaultDir() = %s with XDG_CACHE_HOME", release.DefaultDir())
	}

	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("HOME", "/home/someone")

	if release.DefaultDir() != "/home/someone/.cache/virga/releases" {
		t.Fatalf("DefaultDir() = %s without XDG_CACHE_HOME", release.DefaultDir())
	}
}

func TestResolve(t *testing.T) {
	s := newStore(t, upstream(t, threeReleases(), incusFiles()))

	for want, expected := range map[string]string{"": "200", "100": "100"} {
		got, err := s.Resolve(context.Background(), want)
		if err != nil || got != expected {
			t.Fatalf("Resolve(%q) = %q, %v, want %q", want, got, err, expected)
		}
	}

	_, err := s.Resolve(context.Background(), "999")
	if err == nil || !strings.Contains(err.Error(), "999") {
		t.Fatalf("Resolve(999) = %v, want an error naming 999", err)
	}
}

func TestEnsureKeepsAPrunedRelease(t *testing.T) {
	u := upstream(t, threeReleases(), incusFiles())
	s := newStore(t, u)
	ctx := context.Background()

	_, err := s.Ensure(ctx, "100")
	if err != nil {
		t.Fatalf("Ensure(100): %v", err)
	}

	pruned := threeReleases()
	pruned.Updates = pruned.Updates[:2]
	u.set(t, pruned, incusFiles())

	_, err = s.Ensure(ctx, "100")
	if err != nil {
		t.Fatalf("Ensure(100) after upstream pruned it: %v", err)
	}

	idx, err := s.Index("100")
	if err != nil {
		t.Fatalf("Index(100): %v", err)
	}

	_, ok := idx.Update("100")
	if !ok {
		t.Fatalf("the stored index no longer lists 100")
	}

	_, err = s.Ensure(ctx, "050")
	if err == nil {
		t.Fatalf("Ensure(050) succeeded, the release is neither upstream nor stored")
	}
}

func TestFileDownloadsOnce(t *testing.T) {
	u := upstream(t, threeReleases(), incusFiles())
	s := newStore(t, u)
	ctx := context.Background()

	_, err := s.Ensure(ctx, "200")
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	first, err := s.File(ctx, "200", "x86_64/incus.raw.gz")
	if err != nil {
		t.Fatalf("File: %v", err)
	}

	second, err := s.File(ctx, "200", "x86_64/incus.raw.gz")
	if err != nil {
		t.Fatalf("File again: %v", err)
	}

	if first != second || first != filepath.Join(s.Dir, "200", "x86_64", "incus.raw.gz") {
		t.Fatalf("paths %s and %s", first, second)
	}

	content, err := os.ReadFile(first)
	if err != nil || string(content) != "incus 200" {
		t.Fatalf("content %q, %v", content, err)
	}

	if u.requests("200/x86_64/incus.raw.gz") != 1 {
		t.Fatalf("upstream saw %d requests for the file", u.requests("200/x86_64/incus.raw.gz"))
	}
}

func TestFileRejectsBadHash(t *testing.T) {
	u := upstream(t, threeReleases(), incusFiles())
	s := newStore(t, u)
	ctx := context.Background()

	_, err := s.Ensure(ctx, "200")
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	u.serve("200/x86_64/incus.raw.gz", []byte("tampered"))

	_, err = s.File(ctx, "200", "x86_64/incus.raw.gz")
	if err == nil || !strings.Contains(err.Error(), "x86_64/incus.raw.gz") {
		t.Fatalf("File = %v, want an error naming the file", err)
	}

	final := filepath.Join(s.Dir, "200", "x86_64", "incus.raw.gz")

	_, err = os.Stat(final)
	if !os.IsNotExist(err) {
		t.Fatalf("the final path exists after a bad hash: %v", err)
	}

	u.serve("200/x86_64/incus.raw.gz", []byte("incus 200"))

	_, err = s.File(ctx, "200", "x86_64/incus.raw.gz")
	if err != nil {
		t.Fatalf("File after upstream was fixed: %v", err)
	}
}

func TestFileCutShort(t *testing.T) {
	u := upstream(t, threeReleases(), incusFiles())
	s := newStore(t, u)
	ctx := context.Background()

	_, err := s.Ensure(ctx, "200")
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	u.cutShort("200/x86_64/incus.raw.gz", true)

	_, err = s.File(ctx, "200", "x86_64/incus.raw.gz")
	if err == nil {
		t.Fatalf("File succeeded on a cut download")
	}

	entries, _ := os.ReadDir(filepath.Join(s.Dir, "200", "x86_64"))
	if len(entries) != 0 {
		t.Fatalf("a cut download left %d files behind, the first %s", len(entries), entries[0].Name())
	}

	u.cutShort("200/x86_64/incus.raw.gz", false)

	_, err = s.File(ctx, "200", "x86_64/incus.raw.gz")
	if err != nil {
		t.Fatalf("File after the cut: %v", err)
	}
}

func TestISO(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("the test index lists an x86_64 ISO only")
	}

	iso := images.UpdateFile{
		Architecture: images.UpdateFileArchitecture64BitX86,
		Filename:     "x86_64/IncusOS_200.iso.gz",
		Type:         images.UpdateFileTypeImageISO,
	}

	idx := images.Index{Format: "1.0", Updates: []images.UpdateFull{
		update("200", []string{"stable"}, app("x86_64/incus.raw.gz"), iso),
	}}

	u := upstream(t, idx, map[string][]byte{"200/x86_64/IncusOS_200.iso.gz": gzipped("isobytes")})
	s := newStore(t, u)
	ctx := context.Background()

	_, err := s.Ensure(ctx, "200")
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	path, err := s.ISO(ctx, "200")
	if err != nil {
		t.Fatalf("ISO: %v", err)
	}

	if !strings.HasSuffix(path, "IncusOS_200.iso") {
		t.Fatalf("ISO path %s", path)
	}

	content, err := os.ReadFile(path)
	if err != nil || string(content) != "isobytes" {
		t.Fatalf("ISO content %q, %v", content, err)
	}

	before := u.total()

	again, err := s.ISO(ctx, "200")
	if err != nil || again != path || u.total() != before {
		t.Fatalf("ISO again = %s, %v, %d new requests", again, err, u.total()-before)
	}
}

func TestRaw(t *testing.T) {
	idx := images.Index{Format: "1.0", Updates: []images.UpdateFull{
		update("200", []string{"stable"},
			images.UpdateFile{Architecture: images.UpdateFileArchitecture64BitX86, Filename: "x86_64/IncusOS_200.img.gz", Type: images.UpdateFileTypeImageRaw},
			images.UpdateFile{Architecture: images.UpdateFileArchitecture64BitARM, Filename: "aarch64/IncusOS_200.img.gz", Type: images.UpdateFileTypeImageRaw},
		),
	}}

	s := newStore(t, upstream(t, idx, map[string][]byte{
		"200/x86_64/IncusOS_200.img.gz":  gzipped("x86_64 bytes"),
		"200/aarch64/IncusOS_200.img.gz": gzipped("aarch64 bytes"),
	}))
	ctx := context.Background()

	_, err := s.Ensure(ctx, "200")
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	path, err := s.Raw(ctx, "200", "aarch64")
	if err != nil || path != filepath.Join(s.Dir, "200", "aarch64", "IncusOS_200.img") {
		t.Fatalf("Raw(aarch64) = %s, %v, want the image's path in the store", path, err)
	}

	content, err := os.ReadFile(path)
	if err != nil || string(content) != "aarch64 bytes" {
		t.Fatalf("Raw(aarch64) holds %q, %v", content, err)
	}

	_, err = s.Raw(ctx, "200", "riscv64")
	if err == nil || !strings.Contains(err.Error(), "riscv64") {
		t.Fatalf("Raw(riscv64) = %v, want an error that names the architecture", err)
	}
}

func TestFileStaysInTheStore(t *testing.T) {
	idx := threeReleases()
	idx.Updates[1].Files = append(idx.Updates[1].Files, app("../../escape"))

	u := upstream(t, idx, map[string][]byte{"200/../../escape": []byte("outside")})
	s := newStore(t, u)
	ctx := context.Background()

	_, err := s.Ensure(ctx, "200")
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	_, err = s.File(ctx, "200", "../../escape")
	if err == nil {
		t.Fatalf("File accepted a name that leaves the store")
	}

	_, err = s.Ensure(ctx, "../200")
	if err == nil {
		t.Fatalf("Ensure accepted a version that leaves the store")
	}

	if u.total() != 1 {
		t.Fatalf("upstream saw %d requests, only the first index was expected", u.total())
	}
}

func gzipped(content string) []byte {
	var gz bytes.Buffer

	w := gzip.NewWriter(&gz)
	_, _ = w.Write([]byte(content))
	_ = w.Close()

	return gz.Bytes()
}

// twoReleases is a store holding 200, its index listing it on testing and stable and its decompressed ISO, and 100, its index alone.
func twoReleases(t *testing.T) *release.Store {
	t.Helper()

	if runtime.GOARCH != "amd64" {
		t.Skip("the test index lists an x86_64 ISO only")
	}

	iso := images.UpdateFile{
		Architecture: images.UpdateFileArchitecture64BitX86,
		Filename:     "x86_64/IncusOS_200.iso.gz",
		Type:         images.UpdateFileTypeImageISO,
	}

	idx := images.Index{Format: "1.0", Updates: []images.UpdateFull{
		update("200", []string{"testing", "stable"}, iso),
		update("100", []string{"testing", "stable"}),
	}}

	s := newStore(t, upstream(t, idx, map[string][]byte{"200/x86_64/IncusOS_200.iso.gz": gzipped("isobytes")}))
	ctx := context.Background()

	for _, version := range []string{"200", "100"} {
		_, err := s.Ensure(ctx, version)
		if err != nil {
			t.Fatalf("Ensure(%s): %v", version, err)
		}
	}

	_, err := s.ISO(ctx, "200")
	if err != nil {
		t.Fatalf("ISO(200): %v", err)
	}

	return s
}

func TestList(t *testing.T) {
	list, err := twoReleases(t).List()
	if err != nil || len(list) != 2 {
		t.Fatalf("List = %+v, %v, want two releases", list, err)
	}

	newest, oldest := list[0], list[1]
	if newest.Version != "200" || !slices.Equal(newest.Channels, []string{"testing", "stable"}) || !newest.ISO || newest.Bytes <= 0 {
		t.Fatalf("List()[0] = %+v, want 200 on testing and stable, with its ISO", newest)
	}

	if oldest.Version != "100" || oldest.ISO {
		t.Fatalf("List()[1] = %+v, want 100 without its ISO", oldest)
	}

	for _, dir := range []string{t.TempDir(), filepath.Join(t.TempDir(), "missing")} {
		list, err := (&release.Store{Dir: dir}).List()
		if err != nil || len(list) != 0 {
			t.Fatalf("List of %s = %+v, %v, want an empty list", dir, list, err)
		}
	}
}

func TestDelete(t *testing.T) {
	s := twoReleases(t)

	// What "../100" would reach if Delete left the store.
	outside := filepath.Join(filepath.Dir(s.Dir), "100")

	err := os.Mkdir(outside, 0o755)
	if err != nil {
		t.Fatal(err)
	}

	err = s.Delete("200")
	if err != nil {
		t.Fatalf("Delete(200): %v", err)
	}

	_, err = os.Stat(filepath.Join(s.Dir, "200"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("200's directory after Delete(200): %v", err)
	}

	for _, version := range []string{"999", "", "../100"} {
		err = s.Delete(version)
		if err == nil {
			t.Fatalf("Delete(%q) succeeded", version)
		}
	}

	for _, dir := range []string{filepath.Join(s.Dir, "100"), outside} {
		_, err = os.Stat(dir)
		if err != nil {
			t.Fatalf("%s after the deletes: %v", dir, err)
		}
	}
}
