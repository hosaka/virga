// Package release keeps releases of IncusOS on the machine that runs Virga,
// reads the index that lists them, and serves them to the nodes of an
// environment.
//
// A release is one version of IncusOS with its applications. Its version is a
// timestamp such as "202612151427", so versions sort as text and the greater
// one is the newer. The IncusOS project publishes the releases on a server,
// which this package calls upstream, together with a signed index that lists
// every release with its files and its channels. A release is on one or more
// channels, such as stable, and a node takes its updates from one channel.
//
// The release store is the directory that keeps the releases that Virga
// downloaded, so that Virga downloads a file once and can install a release
// that upstream deleted.
//
// # What a module author does with it
//
// Virga itself uses most of this package, to install the nodes of an
// environment and to build the image that installs a real node. A module author
// imports it rarely, when a module must know what is in a release. For example,
// a step of an operation can read which version of a Debian package the OS
// image of a release has:
//
//	store := &release.Store{Dir: release.DefaultDir(), Upstream: release.Upstream}
//
//	_, err := store.Ensure(ctx, version)
//	if err != nil {
//		return err
//	}
//
//	found, err := store.Package(ctx, version, "ovn-host")
//
// A local command of a module gets the store of the user in the Store of its
// [hosaka.cc/virga/op.LocalInput].
//
// Read [Store] first, and then [Store.Ensure].
//
// # The index
//
// [ReadIndex] reads the index of a server and [ParseIndex] reads one from
// bytes. Neither verifies the signature. [ReadVerifiedIndex] and
// [ParseVerifiedIndex] do, under a root certificate such as [Root]. The methods
// of [Index] find the releases of a channel and the files of a release.
//
// # The mirror
//
// The mirror is the part of Virga that serves a release to the nodes of an
// environment. [StartMirror] starts one from a store, and Virga calls it.
package release

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/mail"
	"slices"

	"github.com/lxc/incus-os/incus-osd/api/images"
)

// StableChannel is the name of the channel that the stable releases of IncusOS
// are on.
const StableChannel = "stable"

// Index is the index of the releases on a server, with the signed message that
// it came in.
type Index struct {
	// Index is the index in the type of IncusOS. Its Updates has one entry
	// for each release.
	images.Index

	// Signed is the whole message that the index was read from, which is
	// the content of the file index.sjson, byte for byte.
	// ParseVerifiedIndex verifies it.
	Signed []byte
}

// ReadIndex reads the index of the server at serverURL, with a GET of
// <serverURL>/index.sjson. serverURL has no slash at its end. The request goes
// through client, or through [http.DefaultClient] when client is nil, and ctx
// ends it.
//
// ReadIndex doesn't verify the signature of the index. [ReadVerifiedIndex]
// does. It returns an error when the server doesn't answer with the status 200,
// and when the answer is not a signed index.
func ReadIndex(ctx context.Context, client *http.Client, serverURL string) (*Index, error) {
	data, err := fetchIndex(ctx, client, serverURL)
	if err != nil {
		return nil, err
	}

	return ParseIndex(data)
}

func fetchIndex(ctx context.Context, client *http.Client, serverURL string) ([]byte, error) {
	url := serverURL + "/" + indexFile

	body, err := get(ctx, client, url)
	if err != nil {
		return nil, err
	}

	defer body.Close()

	data, err := io.ReadAll(io.LimitReader(body, maxIndexSize))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", url, err)
	}

	return data, nil
}

// ParseIndex reads the index from sjson, which is the content of a file
// index.sjson: a message of the type multipart/signed whose first part is the
// index as JSON. The Signed of the result is sjson itself.
//
// ParseIndex doesn't verify the signature. [ParseVerifiedIndex] does.
func ParseIndex(sjson []byte) (*Index, error) {
	body, boundary, err := signedBody(sjson)
	if err != nil {
		return nil, fmt.Errorf("index.sjson: %w", err)
	}

	part, err := multipart.NewReader(body, boundary).NextPart()
	if err != nil {
		return nil, fmt.Errorf("index.sjson: %w", err)
	}

	return decodeIndex(part, sjson)
}

// signedBody gives the body of a multipart/signed message and the boundary between its parts.
func signedBody(sjson []byte) (body io.Reader, boundary string, err error) {
	if len(sjson) == 0 {
		return nil, "", errors.New("the message is empty")
	}

	msg, err := mail.ReadMessage(bytes.NewReader(sjson))
	if err != nil {
		return nil, "", fmt.Errorf("the message's header: %w", err)
	}

	mediaType, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil {
		return nil, "", fmt.Errorf("the message's Content-Type: %w", err)
	}

	if mediaType != "multipart/signed" || params["boundary"] == "" {
		return nil, "", fmt.Errorf("a %s message, not multipart/signed", mediaType)
	}

	return msg.Body, params["boundary"], nil
}

// decodeIndex reads the JSON index in content, which the message sjson carried.
func decodeIndex(content io.Reader, sjson []byte) (*Index, error) {
	data, err := io.ReadAll(content)
	if err != nil {
		return nil, fmt.Errorf("index.sjson: %w", err)
	}

	idx := &Index{Signed: sjson}

	err = json.Unmarshal(data, &idx.Index)
	if err != nil {
		return nil, fmt.Errorf("index.sjson: %w", err)
	}

	return idx, nil
}

// On returns the versions of the releases that are on channel, in the order of
// the index. Virga takes that order as the order from the newest release to the
// oldest. On returns nil when no release is on channel.
func (i *Index) On(channel string) []string {
	var versions []string

	for _, u := range i.Updates {
		if slices.Contains(u.Channels, channel) {
			versions = append(versions, u.Version)
		}
	}

	return versions
}

// Channels returns every channel that a release of the index is on, sorted and
// each one once.
func (i *Index) Channels() []string {
	var channels []string

	for _, u := range i.Updates {
		channels = append(channels, u.Channels...)
	}

	slices.Sort(channels)

	return slices.Compact(channels)
}

// Newest returns the version of the first release in the index that is on
// channel. Virga takes it as the newest release on the channel, because it
// takes the order of the index as the order from the newest release to the
// oldest. Newest returns "" and false when no release is on channel.
func (i *Index) Newest(channel string) (string, bool) {
	for _, u := range i.Updates {
		if slices.Contains(u.Channels, channel) {
			return u.Version, true
		}
	}

	return "", false
}

// Update returns the entry of the index for the release version. The entry has
// the channels and the files of the release. Update returns false when the
// index doesn't list the release.
func (i *Index) Update(version string) (images.UpdateFull, bool) {
	for _, u := range i.Updates {
		if u.Version == version {
			return u, true
		}
	}

	return images.UpdateFull{}, false
}

// File returns the entry that the release version has for the file named
// filename. The entry has the size and the SHA-256 of the file. File returns
// false when the index doesn't list the release, and when the release has no
// file of that name.
func (i *Index) File(version, filename string) (images.UpdateFile, bool) {
	u, ok := i.Update(version)
	if !ok {
		return images.UpdateFile{}, false
	}

	for _, f := range u.Files {
		if f.Filename == filename {
			return f, true
		}
	}

	return images.UpdateFile{}, false
}
