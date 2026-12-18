package release

import (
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
	body, err := s.get(ctx, s.Upstream+"/"+indexFile)
	if err != nil {
		return nil, err
	}

	defer body.Close()

	data, err := io.ReadAll(io.LimitReader(body, maxIndexSize))
	if err != nil {
		return nil, fmt.Errorf("%s/%s: %w", s.Upstream, indexFile, err)
	}

	return ParseIndex(data)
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
	idx, err := s.Index(version)
	if err != nil {
		return "", err
	}

	u, _ := idx.Update(version)
	arch := hostArch()

	for _, f := range u.Files {
		if f.Type == images.UpdateFileTypeImageISO && f.Architecture == arch {
			return s.decompressed(ctx, version, f.Filename)
		}
	}

	return "", fmt.Errorf("release %s has no ISO for %s", version, arch)
}

func (s *Store) decompressed(ctx context.Context, version, filename string) (string, error) {
	path, err := s.path(version, strings.TrimSuffix(filename, ".gz"))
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

	body, err := s.get(ctx, s.Upstream+"/"+version+"/"+f.Filename)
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

func (s *Store) get(ctx context.Context, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}

	client := s.Client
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
