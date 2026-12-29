// Package release gives a module the release store. A release is one version of
// IncusOS with its applications. Its version is a timestamp such as
// "202612151427", so versions sort as text and the greater one is the newer.
// The IncusOS project publishes the releases on a server, which this package
// calls upstream, together with a signed index that lists every release with
// its files.
//
// The release store is the directory that keeps the releases that Virga
// downloaded, so that Virga downloads a file once and can install a release
// that upstream deleted.
//
// A module imports this package rarely, when it must know what is in a release.
// For example, a step of an operation can read which version of a Debian
// package the OS image of a release has:
//
//	store := &release.Store{Dir: release.DefaultDir(), Upstream: release.Upstream}
//
//	err := store.Ensure(ctx, version)
//	if err != nil {
//		return err
//	}
//
//	ovn, err := store.Package(ctx, version, "ovn-host")
//
// A local command of a module gets the store of the user in its LocalInput,
// which is a type of [hosaka.cc/virga/op].
package release

import (
	"context"
	"net/http"

	"hosaka.cc/virga/internal/release"
)

// Upstream is the base URL of the server of the IncusOS project, which
// publishes the releases.
const Upstream = "https://images.linuxcontainers.org/os"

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
// store the index. Then [Store.Package] downloads what the store doesn't have
// yet.
//
// Both methods can send requests to Upstream, and their ctx ends such a
// request. The store sets no time limit of its own.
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

	// Channel is the channel whose newest release Virga takes when a
	// command names no version. If it is "", the channel is stable.
	Channel string
}

// DefaultDir returns the directory of the user's release store. It is
// virga/releases under $XDG_CACHE_HOME, or under ~/.cache when that variable is
// empty. DefaultDir creates nothing.
func DefaultDir() string {
	return release.DefaultDir()
}

// Ensure makes sure that the store has an index of the release version. Call it
// before [Store.Package], which reads the stored index. Ensure downloads no
// file of the release.
//
// Ensure reads the current index of Upstream. If that index lists the release,
// Ensure stores it in place of the one that the store had. If Upstream can't be
// read, or doesn't list the release any longer, the store keeps the index that
// it has. Ensure returns an error when neither has the release.
func (s *Store) Ensure(ctx context.Context, version string) error {
	_, err := (*release.Store)(s).Ensure(ctx, version)

	return err
}

// Package returns the version of the Debian package name in the OS image of the
// release version, such as "1:26.09.0-1". It reads the manifest of the image
// for the architecture of this machine, which lists the packages of the image.
// If the store doesn't have the manifest yet, Package downloads it.
//
// Package reads the stored index, so call [Store.Ensure] first. It returns an
// error when the stored index lists no manifest of the OS image for the
// architecture, and when the manifest doesn't list the package.
func (s *Store) Package(ctx context.Context, version, name string) (string, error) {
	return (*release.Store)(s).Package(ctx, version, name)
}
