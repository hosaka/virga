// Package release keeps IncusOS releases on the machine that runs Virga and serves them to nodes.
package release

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/mail"
	"slices"

	"github.com/lxc/incus-os/incus-osd/api/images"
)

// StableChannel is the channel of IncusOS's stable releases.
const StableChannel = "stable"

// Index is a release index and the signed message it was read from.
type Index struct {
	images.Index

	// Signed is index.sjson exactly as fetched.
	Signed []byte
}

// ReadIndex reads <serverURL>/index.sjson through client, http.DefaultClient when nil.
func ReadIndex(ctx context.Context, client *http.Client, serverURL string) (*Index, error) {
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

	return ParseIndex(data)
}

// ParseIndex reads the JSON index out of a signed index.sjson. It doesn't verify the signature, nodes do.
func ParseIndex(sjson []byte) (*Index, error) {
	msg, err := mail.ReadMessage(bytes.NewReader(sjson))
	if err != nil {
		return nil, fmt.Errorf("index.sjson: %w", err)
	}

	mediaType, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil {
		return nil, fmt.Errorf("index.sjson: %w", err)
	}

	if mediaType != "multipart/signed" || params["boundary"] == "" {
		return nil, fmt.Errorf("index.sjson: a %s message, not multipart/signed", mediaType)
	}

	part, err := multipart.NewReader(msg.Body, params["boundary"]).NextPart()
	if err != nil {
		return nil, fmt.Errorf("index.sjson: %w", err)
	}

	data, err := io.ReadAll(part)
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

// Stable lists the versions on the stable channel, in index order, newest first.
func (i *Index) Stable() []string {
	var versions []string

	for _, u := range i.Updates {
		if slices.Contains(u.Channels, StableChannel) {
			versions = append(versions, u.Version)
		}
	}

	return versions
}

// Newest is the first version in index order that carries channel, the newest on it.
func (i *Index) Newest(channel string) (string, bool) {
	for _, u := range i.Updates {
		if slices.Contains(u.Channels, channel) {
			return u.Version, true
		}
	}

	return "", false
}

// Update is the index's entry for a version.
func (i *Index) Update(version string) (images.UpdateFull, bool) {
	for _, u := range i.Updates {
		if u.Version == version {
			return u, true
		}
	}

	return images.UpdateFull{}, false
}

// File is a version's entry for a file.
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
