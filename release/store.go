package release

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/klauspost/pgzip"
	"github.com/lxc/incus-os/incus-osd/api/images"
)

// Upstream is where IncusOS publishes its releases.
const Upstream = "https://images.linuxcontainers.org/os"

const (
	indexFile    = "index.sjson"
	maxIndexSize = 64 << 20
)

var versionPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// Store keeps releases on disk, one directory per release.
type Store struct {
	// Dir is the store's root, DefaultDir for the user's store.
	Dir string

	// Upstream is the base URL releases are fetched from.
	Upstream string

	// Client fetches from Upstream, http.DefaultClient when nil.
	Client *http.Client
}

// Stored is a release in the store.
type Stored struct {
	Version string `json:"version"`

	// Channels are the channels the stored index lists the release on.
	Channels []string `json:"channels"`

	// ISO is whether the decompressed install ISO is in the store.
	ISO bool `json:"iso"`

	// Bytes is the size of the release's directory.
	Bytes int64 `json:"bytes"`
}

// DefaultDir is the user's release store, under $XDG_CACHE_HOME or ~/.cache.
func DefaultDir() string {
	cache := os.Getenv("XDG_CACHE_HOME")
	if cache == "" {
		home, _ := os.UserHomeDir()
		cache = filepath.Join(home, ".cache")
	}

	return filepath.Join(cache, "virga", "releases")
}

// Fetch reads upstream's current index and stores nothing.
func (s *Store) Fetch(ctx context.Context) (*Index, error) {
	return ReadIndex(ctx, s.Client, s.Upstream)
}

// Resolve names the release to use: want when the store or upstream has it, the newest stable when want is empty.
func (s *Store) Resolve(ctx context.Context, want string) (string, error) {
	if want != "" {
		_, err := s.Index(want)
		if err == nil {
			return want, nil
		}
	}

	idx, err := s.Fetch(ctx)
	if err != nil {
		return "", err
	}

	if want == "" {
		stable := idx.Stable()
		if len(stable) == 0 {
			return "", fmt.Errorf("%s lists no stable release", s.Upstream)
		}

		return stable[0], nil
	}

	_, ok := idx.Update(want)
	if !ok {
		return "", fmt.Errorf("release %s is neither upstream nor in the store at %s", want, s.Dir)
	}

	return want, nil
}

// Ensure stores upstream's index when it lists version, and otherwise falls back to the stored copy.
func (s *Store) Ensure(ctx context.Context, version string) (*Index, error) {
	dir, err := s.versionDir(version)
	if err != nil {
		return nil, err
	}

	idx, fetchErr := s.Fetch(ctx)
	if fetchErr == nil {
		_, ok := idx.Update(version)
		if ok {
			err := os.MkdirAll(dir, 0o755)
			if err != nil {
				return nil, err
			}

			err = writeAtomic(filepath.Join(dir, indexFile), strings.NewReader(string(idx.Signed)), nil)
			if err != nil {
				return nil, err
			}

			return idx, nil
		}
	}

	stored, err := s.Index(version)
	if err == nil {
		return stored, nil
	}

	if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}

	if fetchErr != nil {
		return nil, fmt.Errorf("release %s isn't in the store at %s, and upstream's index failed: %w", version, s.Dir, fetchErr)
	}

	return nil, fmt.Errorf("release %s is neither upstream nor in the store at %s", version, s.Dir)
}

// Index is the stored index of a release.
func (s *Store) Index(version string) (*Index, error) {
	dir, err := s.versionDir(version)
	if err != nil {
		return nil, err
	}

	path := filepath.Join(dir, indexFile)

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	idx, err := ParseIndex(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}

	_, ok := idx.Update(version)
	if !ok {
		return nil, fmt.Errorf("%s doesn't list release %s", path, version)
	}

	return idx, nil
}

// File is the path of a file the release's stored index lists, downloaded and checked the first time.
func (s *Store) File(ctx context.Context, version, filename string) (string, error) {
	idx, err := s.Index(version)
	if err != nil {
		return "", err
	}

	f, ok := idx.File(version, filename)
	if !ok {
		return "", fmt.Errorf("release %s lists no file %s", version, filename)
	}

	path, err := s.path(version, filename)
	if err != nil {
		return "", err
	}

	_, err = os.Stat(path)
	if err == nil {
		return path, nil
	}

	err = s.download(ctx, version, f, path)
	if err != nil {
		return "", err
	}

	return path, nil
}

// ISO is the path of the release's install ISO for this machine's architecture, decompressed.
func (s *Store) ISO(ctx context.Context, version string) (string, error) {
	return s.image(ctx, version, images.UpdateFileTypeImageISO, hostArch())
}

// Raw is the path of the release's raw image for the architecture, decompressed. An empty architecture is this machine's.
func (s *Store) Raw(ctx context.Context, version, architecture string) (string, error) {
	return s.image(ctx, version, images.UpdateFileTypeImageRaw, cmp.Or(images.UpdateFileArchitecture(architecture), hostArch()))
}

func (s *Store) image(ctx context.Context, version string, kind images.UpdateFileType, architecture images.UpdateFileArchitecture) (string, error) {
	idx, err := s.Index(version)
	if err != nil {
		return "", err
	}

	f, ok := imageFile(idx, version, kind, architecture)
	if !ok {
		return "", fmt.Errorf("release %s has no %s for %s", version, kind, architecture)
	}

	return s.decompressed(ctx, version, f.Filename)
}

// List is the releases in the store, newest first. A store that doesn't exist yet is empty.
func (s *Store) List() ([]Stored, error) {
	entries, err := os.ReadDir(s.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return []Stored{}, nil
	}

	if err != nil {
		return nil, err
	}

	list := []Stored{}

	for _, entry := range entries {
		if !entry.IsDir() || !versionPattern.MatchString(entry.Name()) {
			continue
		}

		r, err := s.stored(entry.Name())
		if err != nil {
			return nil, err
		}

		list = append(list, r)
	}

	// Versions are timestamps of one length, so they sort as text.
	slices.SortFunc(list, func(a, b Stored) int { return strings.Compare(b.Version, a.Version) })

	return list, nil
}

// stored reads a release's directory. One without a readable index is listed too, so it can be deleted.
func (s *Store) stored(version string) (Stored, error) {
	r := Stored{Version: version}

	idx, err := s.Index(version)
	if err == nil {
		u, _ := idx.Update(version)
		r.Channels = u.Channels

		f, ok := imageFile(idx, version, images.UpdateFileTypeImageISO, hostArch())
		if ok {
			r.ISO = s.exists(version, decompressedName(f.Filename))
		}
	}

	r.Bytes, err = dirSize(filepath.Join(s.Dir, version))

	return r, err
}

// Delete removes a release's directory from the store.
func (s *Store) Delete(version string) error {
	dir, err := s.versionDir(version)
	if err != nil {
		return err
	}

	// A release is a directory, as List reads them, so a link or a file isn't one.
	info, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && !info.IsDir()) {
		return fmt.Errorf("release %s isn't in the store at %s", version, s.Dir)
	}

	if err != nil {
		return err
	}

	return os.RemoveAll(dir)
}

func (s *Store) decompressed(ctx context.Context, version, filename string) (string, error) {
	path, err := s.path(version, decompressedName(filename))
	if err != nil {
		return "", err
	}

	_, err = os.Stat(path)
	if err == nil {
		return path, nil
	}

	compressed, err := s.File(ctx, version, filename)
	if err != nil || compressed == path {
		return compressed, err
	}

	f, err := os.Open(compressed)
	if err != nil {
		return "", err
	}

	defer f.Close()

	zr, err := pgzip.NewReader(f)
	if err != nil {
		return "", fmt.Errorf("%s: %w", compressed, err)
	}

	defer zr.Close()

	err = writeAtomic(path, zr, nil)
	if err != nil {
		return "", fmt.Errorf("%s: %w", compressed, err)
	}

	return path, nil
}

func (s *Store) download(ctx context.Context, version string, f images.UpdateFile, path string) error {
	err := os.MkdirAll(filepath.Dir(path), 0o755)
	if err != nil {
		return err
	}

	body, err := get(ctx, s.Client, s.Upstream+"/"+version+"/"+f.Filename)
	if err != nil {
		return fmt.Errorf("%s: %w", f.Filename, err)
	}

	defer body.Close()

	h := sha256.New()

	err = writeAtomic(path, io.TeeReader(body, h), func() error {
		sum := hex.EncodeToString(h.Sum(nil))
		if sum != f.Sha256 {
			return fmt.Errorf("sha256 %s, the index says %s", sum, f.Sha256)
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("release %s, %s: %w", version, f.Filename, err)
	}

	return nil
}

// get is the body of a 200 answer to a GET of url through client, http.DefaultClient when nil.
func get(ctx context.Context, client *http.Client, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}

	if client == nil {
		client = http.DefaultClient
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}

	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()

		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}

	return resp.Body, nil
}

func (s *Store) versionDir(version string) (string, error) {
	if !versionPattern.MatchString(version) {
		return "", fmt.Errorf("%q isn't a release version", version)
	}

	return filepath.Join(s.Dir, version), nil
}

func (s *Store) path(version, filename string) (string, error) {
	dir, err := s.versionDir(version)
	if err != nil {
		return "", err
	}

	if !filepath.IsLocal(filename) || filename == indexFile {
		return "", fmt.Errorf("release %s: the file name %q leaves the release's directory", version, filename)
	}

	return filepath.Join(dir, filepath.FromSlash(filename)), nil
}

// exists is whether a file of the release is in the store.
func (s *Store) exists(version, filename string) bool {
	path, err := s.path(version, filename)
	if err != nil {
		return false
	}

	_, err = os.Stat(path)

	return err == nil
}

// imageFile is the index's entry for the release's image of that kind for the architecture.
func imageFile(idx *Index, version string, kind images.UpdateFileType, architecture images.UpdateFileArchitecture) (images.UpdateFile, bool) {
	u, _ := idx.Update(version)

	for _, f := range u.Files {
		if f.Type == kind && f.Architecture == architecture {
			return f, true
		}
	}

	return images.UpdateFile{}, false
}

// decompressedName is the name a file is stored under once decompressed.
func decompressedName(filename string) string {
	return strings.TrimSuffix(filename, ".gz")
}

// dirSize is the size of the files under dir.
func dirSize(dir string) (int64, error) {
	var size int64

	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}

		// A download renames its file into place, so one read a moment ago may be gone.
		info, err := d.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}

		if err != nil {
			return err
		}

		size += info.Size()

		return nil
	})

	return size, err
}

// writeAtomic writes r to path through a temporary file, renamed into place only when check passes.
func writeAtomic(path string, r io.Reader, check func() error) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.part")
	if err != nil {
		return err
	}

	defer os.Remove(tmp.Name())

	_, err = io.Copy(tmp, r)
	if err != nil {
		tmp.Close()

		return err
	}

	err = tmp.Close()
	if err != nil {
		return err
	}

	if check != nil {
		err = check()
		if err != nil {
			return err
		}
	}

	return os.Rename(tmp.Name(), path)
}

func hostArch() images.UpdateFileArchitecture {
	switch runtime.GOARCH {
	case "amd64":
		return images.UpdateFileArchitecture64BitX86
	case "arm64":
		return images.UpdateFileArchitecture64BitARM
	default:
		return images.UpdateFileArchitecture(runtime.GOARCH)
	}
}
