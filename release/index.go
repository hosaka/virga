// Package release keeps IncusOS releases on the machine that runs Virga and serves them to nodes.
package release

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"slices"

	"github.com/lxc/incus-os/incus-osd/api/images"
)

const stableChannel = "stable"

// Index is a release index and the signed message it was read from.
type Index struct {
	images.Index

	// Signed is index.sjson exactly as fetched.
	Signed []byte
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
		if slices.Contains(u.Channels, stableChannel) {
			versions = append(versions, u.Version)
		}
	}

	return versions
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
