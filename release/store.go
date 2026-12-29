package release

import (
	"bytes"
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

// Upstream is the URL of the server on which the IncusOS project publishes its
// releases. It is the usual value for the Upstream of a [Store].
const Upstream = "https://images.linuxcontainers.org/os"

const (
	indexFile    = "index.sjson"
	newestPrefix = "newest-"
	maxIndexSize = 64 << 20
)

// namePattern is what a version or a channel matches before it becomes part of a path.
var namePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// Store is a release store: a directory that keeps the releases that Virga
// downloaded, with one directory for each release. Make one with its fields:
//
//	store := &release.Store{Dir: release.DefaultDir(), Upstream: release.Upstream}
//
// A Store has no state beside the directory, so two values with the same Dir
// work on the same releases.
//
// For each release, the store keeps an index that lists the release, and the
// files of the release that something asked for. Call [Store.Ensure] first to
// store the index. Then [Store.File], [Store.ISO], [Store.Raw] and
// [Store.Package] download what the store doesn't have yet.
//
// The methods that take a ctx can send requests to Upstream, and ctx ends such
// a request. The store sets no time limit of its own. [Store.Index],
// [Store.Newest], [Store.OfferChannel], [Store.List] and [Store.Delete] read
// and change the directory only.
type Store struct {
	// Dir is the directory of the store. DefaultDir returns the one of the
	// user's store. The directory doesn't have to exist.
	Dir string

	// Upstream is the base URL of the server that the store downloads from,
	// without a slash at its end. The constant Upstream is the server of
	// the IncusOS project.
	Upstream string

	// Client sends the requests to Upstream. If it is nil, the store uses
	// http.DefaultClient.
	Client *http.Client

	// Channel is the channel whose newest release Resolve returns when the
	// caller names no version. If it is "", the channel is stable.
	Channel string
}

// Stored is what [Store.List] says about one release in the store.
type Stored struct {
	// Version is the version of the release, which is also the name of its
	// directory in the store.
	Version string `json:"version"`

	// Channels are the channels that the stored index lists the release on.
	// It is nil when the index of the release can't be read.
	Channels []string `json:"channels"`

	// ISO is true when the store has the install ISO of the release for the
	// architecture of this machine, decompressed.
	ISO bool `json:"iso"`

	// Bytes is the size of all files in the directory of the release, in
	// bytes.
	Bytes int64 `json:"bytes"`
}

// DefaultDir returns the directory of the user's release store. It is
// virga/releases under $XDG_CACHE_HOME, or under ~/.cache when that variable is
// empty. DefaultDir creates nothing.
func DefaultDir() string {
	cache := os.Getenv("XDG_CACHE_HOME")
	if cache == "" {
		home, _ := os.UserHomeDir()
		cache = filepath.Join(home, ".cache")
	}

	return filepath.Join(cache, "virga", "releases")
}

// Fetch reads the current index of Upstream, as [ReadIndex] does, and returns
// it. It downloads no release, stores nothing and doesn't verify the signature
// of the index.
func (s *Store) Fetch(ctx context.Context) (*Index, error) {
	return ReadIndex(ctx, s.Client, s.Upstream)
}

// Resolve returns the version of the release to use, for a version that the
// user named or left out. It downloads no release and stores nothing.
//
// If want is "", Resolve reads the index of Upstream and returns the newest
// release on the Channel of the store. It returns an error when no release is
// on that channel, and the error lists the channels that the index has.
//
// If want is a version, Resolve returns it when the store has an index of that
// release, and then it sends no request. Otherwise it reads the index of
// Upstream, and returns want when the index lists it and an error when it
// doesn't.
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
		channel := cmp.Or(s.Channel, StableChannel)

		on := idx.On(channel)
		if len(on) == 0 {
			return "", fmt.Errorf("%s lists no release on channel %s, its channels are %s", s.Upstream, channel, strings.Join(idx.Channels(), ", "))
		}

		return on[0], nil
	}

	_, ok := idx.Update(want)
	if !ok {
		return "", fmt.Errorf("release %s is neither upstream nor in the store at %s", want, s.Dir)
	}

	return want, nil
}

// StableBefore returns the newest release on the channel stable that is older
// than version. It looks at the releases that the index of Upstream lists and
// at the releases in the store.
//
// If no such release exists, StableBefore returns "" and a nil error. If the
// index of Upstream can't be read, the releases in the store alone answer, and
// StableBefore returns an error when the store has no such release either. It
// also returns an error when the store can't be read.
func (s *Store) StableBefore(ctx context.Context, version string) (string, error) {
	var stable []string

	// An upstream that can't be read leaves the store's releases to answer.
	idx, fetchErr := s.Fetch(ctx)
	if fetchErr == nil {
		stable = idx.On(StableChannel)
	}

	stored, err := s.List()
	if err != nil {
		return "", err
	}

	for _, r := range stored {
		if slices.Contains(r.Channels, StableChannel) {
			stable = append(stable, r.Version)
		}
	}

	before := ""

	for _, v := range stable {
		if v < version && v > before {
			before = v
		}
	}

	if before == "" && fetchErr != nil {
		return "", fmt.Errorf("no stable release older than %s is in the store at %s, and upstream's index failed: %w", version, s.Dir, fetchErr)
	}

	return before, nil
}

// Ensure makes sure that the store has an index of the release version, and
// returns that index. Call it before the methods that read the stored index:
// [Store.Index], [Store.File], [Store.ISO], [Store.Raw] and [Store.Package].
// Ensure downloads no file of the release.
//
// Ensure reads the current index of Upstream. If that index lists the release,
// Ensure stores it in place of the one that the store had, and returns it. If
// Upstream can't be read, or doesn't list the release any longer, Ensure
// returns the index that the store has. It returns an error when neither has
// the release.
//
// The store also keeps, for each channel, the last index in which the release
// was the newest on that channel. [Store.Newest] returns that index.
func (s *Store) Ensure(ctx context.Context, version string) (*Index, error) {
	_, err := s.versionDir(version)
	if err != nil {
		return nil, err
	}

	idx, fetchErr := s.Fetch(ctx)
	if fetchErr == nil {
		_, ok := idx.Update(version)
		if ok {
			err := s.keep(version, idx)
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

// keep stores idx as version's index, and as its newest index on each channel it is the newest on in idx.
func (s *Store) keep(version string, idx *Index) error {
	dir, err := s.versionDir(version)
	if err != nil {
		return err
	}

	index := filepath.Join(dir, indexFile)
	paths := []string{index}
	u, _ := idx.Update(version)

	for _, channel := range u.Channels {
		newest, _ := idx.Newest(channel)
		if newest != version {
			continue
		}

		path, err := s.newestPath(version, channel)
		if err != nil {
			return err
		}

		paths = append(paths, path)
	}

	err = os.MkdirAll(dir, 0o755)
	if err != nil {
		return err
	}

	// An index.sjson that can't be read holds nothing to save, and is replaced below.
	stored, err := readStored(index, version)
	if err == nil {
		err = s.saveNewest(version, stored, idx)
		if err != nil {
			return err
		}
	}

	for _, path := range paths {
		err = writeAtomic(path, bytes.NewReader(idx.Signed), nil)
		if err != nil {
			return err
		}
	}

	return nil
}

// saveNewest keeps stored as version's newest index on each channel where it shows version the newest, fetched doesn't, and none is kept.
func (s *Store) saveNewest(version string, stored, fetched *Index) error {
	u, _ := stored.Update(version)

	for _, channel := range u.Channels {
		was, _ := stored.Newest(channel)
		is, _ := fetched.Newest(channel)

		if was != version || is == version {
			continue
		}

		path, err := s.newestPath(version, channel)
		if err != nil {
			return err
		}

		_, err = os.Stat(path)
		if !errors.Is(err, fs.ErrNotExist) {
			continue
		}

		err = writeAtomic(path, bytes.NewReader(stored.Signed), nil)
		if err != nil {
			return err
		}
	}

	return nil
}

// Index returns the stored index of the release version, which is the index
// that [Store.Ensure] stored last. It sends no request.
//
// If the store has no index of the release, the error wraps [fs.ErrNotExist].
// Index also returns an error when version can't be the name of a release, and
// when the stored index doesn't list the release.
func (s *Store) Index(version string) (*Index, error) {
	dir, err := s.versionDir(version)
	if err != nil {
		return nil, err
	}

	return readStored(filepath.Join(dir, indexFile), version)
}

// Newest returns the stored index in which the release version is the newest
// release on channel. A mirror serves this index to offer the release to the
// nodes that follow the channel, also when upstream has a newer release by now.
//
// Newest returns an error when the store has no such index. That is the case
// when the release was not the newest on the channel at any time that
// [Store.Ensure] stored its index.
func (s *Store) Newest(version, channel string) (*Index, error) {
	idx, ok, err := s.newest(version, channel)
	if err != nil {
		return nil, err
	}

	if !ok {
		return nil, s.neverNewest(version, channel)
	}

	return idx, nil
}

// OfferChannel returns a channel on which the store can offer the release
// version as the newest, which is a channel that [Store.Newest] has an index
// for. It tries stable first, and then the other channels that the stored index
// lists the release on, in the order of that list.
//
// OfferChannel returns an error when the store has no index of the release, and
// when the release is the newest on none of these channels in any stored index.
func (s *Store) OfferChannel(version string) (string, error) {
	stored, err := s.Index(version)
	if err != nil {
		return "", err
	}

	u, _ := stored.Update(version)
	channels := []string{StableChannel}

	for _, channel := range u.Channels {
		if channel != StableChannel {
			channels = append(channels, channel)
		}
	}

	for _, channel := range channels {
		_, ok, err := s.newest(version, channel)
		if err != nil {
			return "", err
		}

		if ok {
			return channel, nil
		}
	}

	return "", s.neverNewest(version, strings.Join(channels, " or "))
}

func (s *Store) neverNewest(version, channels string) error {
	return fmt.Errorf("release %s is in no index in the store at %s as the newest on %s", version, s.Dir, channels)
}

// newest is the index Newest gives, and whether the store holds one.
func (s *Store) newest(version, channel string) (*Index, bool, error) {
	kept, err := s.newestPath(version, channel)
	if err != nil {
		return nil, false, err
	}

	for _, path := range []string{kept, filepath.Join(filepath.Dir(kept), indexFile)} {
		idx, err := readStored(path, version)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}

		if err != nil {
			return nil, false, err
		}

		newest, _ := idx.Newest(channel)
		if newest == version {
			return idx, true, nil
		}
	}

	return nil, false, nil
}

// newestPath is where the store keeps the index in which version was the newest on channel.
func (s *Store) newestPath(version, channel string) (string, error) {
	dir, err := s.versionDir(version)
	if err != nil {
		return "", err
	}

	// The channel becomes part of a file's name, so it takes the characters a version does.
	if !namePattern.MatchString(channel) {
		return "", fmt.Errorf("%q isn't a channel name", channel)
	}

	return filepath.Join(dir, newestPrefix+channel+".sjson"), nil
}

// readStored reads an index of the store, which has to list version.
func readStored(path, version string) (*Index, error) {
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

// File returns the path of one file of the release version in the store.
// filename is the name of the file as the stored index of the release lists it.
//
// If the store doesn't have the file in the size that the index gives, File
// downloads it from Upstream first. The file gets its place in the store only
// when it is complete and has the SHA-256 that the index gives, so a download
// that fails puts no file at the path.
//
// File returns an error when the store has no index of the release, when the
// index doesn't list the file, and when the download fails.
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

	info, err := os.Stat(path)
	if err == nil && info.Size() == f.Size {
		return path, nil
	}

	err = s.download(ctx, version, f, path)
	if err != nil {
		return "", err
	}

	return path, nil
}

// ISO returns the path of the install ISO of the release version for the
// architecture of this machine, decompressed. If the store doesn't have it yet,
// ISO downloads it as [Store.File] does and decompresses it. It returns an
// error when the stored index lists no ISO for the architecture.
func (s *Store) ISO(ctx context.Context, version string) (string, error) {
	return s.image(ctx, version, images.UpdateFileTypeImageISO, hostArch())
}

// Raw returns the path of the raw image of the release version for
// architecture, decompressed. architecture is "x86_64" or "aarch64", and ""
// means the architecture of this machine. If the store doesn't have the image
// yet, Raw downloads it as [Store.File] does and decompresses it. It returns an
// error when the stored index lists no raw image for the architecture.
func (s *Store) Raw(ctx context.Context, version, architecture string) (string, error) {
	return s.image(ctx, version, images.UpdateFileTypeImageRaw, cmp.Or(images.UpdateFileArchitecture(architecture), hostArch()))
}

// Package returns the version of the Debian package name in the OS image of the
// release version, such as "1:26.09.0-1". It reads the manifest of the image
// for the architecture of this machine, which lists the packages of the image.
// If the store doesn't have the manifest yet, Package downloads it as
// [Store.File] does.
//
// Package reads the stored index, so call [Store.Ensure] first. It returns an
// error when the stored index lists no manifest of the OS image for the
// architecture, and when the manifest doesn't list the package.
func (s *Store) Package(ctx context.Context, version, name string) (string, error) {
	idx, err := s.Index(version)
	if err != nil {
		return "", err
	}

	f, err := idx.manifest(version, hostArch(), images.UpdateFileComponentOS)
	if err != nil {
		return "", err
	}

	path, err := s.decompressed(ctx, version, f.Filename)
	if err != nil {
		return "", err
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}

	found, ok, err := packageIn(data, name)

	switch {
	case err != nil:
		return "", fmt.Errorf("%s: %w", path, err)
	case !ok:
		return "", fmt.Errorf("release %s has no package %s", version, name)
	}

	return found, nil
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

// List returns the releases in the store, the newest first. It returns an empty
// list when the directory of the store doesn't exist. A release whose index
// can't be read is in the list too, without its channels, so that the user can
// see and delete it.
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
		if !entry.IsDir() || !namePattern.MatchString(entry.Name()) {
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

// Delete removes the release version from the store, with its index and all its
// files. It returns an error when the store has no directory of that release.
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
	if !namePattern.MatchString(version) {
		return "", fmt.Errorf("%q isn't a release version", version)
	}

	return filepath.Join(s.Dir, version), nil
}

func (s *Store) path(version, filename string) (string, error) {
	dir, err := s.versionDir(version)
	if err != nil {
		return "", err
	}

	name := filepath.Clean(filepath.FromSlash(filename))
	if !filepath.IsLocal(filename) || name == indexFile || strings.HasPrefix(name, newestPrefix) {
		return "", fmt.Errorf("release %s: the file name %q leaves the release's directory", version, filename)
	}

	return filepath.Join(dir, name), nil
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

	// Unsynced, a power cut soon after the rename leaves an empty file at path.
	err = errors.Join(tmp.Sync(), tmp.Close())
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
