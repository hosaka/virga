package release

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"

	"github.com/klauspost/pgzip"
	"github.com/lxc/incus-os/incus-osd/api/images"
)

// maxManifestSize bounds a component's manifest, compressed and not. The OS image's is 32 KB.
const maxManifestSize = 1 << 20

// ReadPackage is the version of the Debian package name in version's component for the architecture, by the component's manifest. It reads that from serverURL through client, http.DefaultClient when nil, and refuses one that isn't the index's.
func (i *Index) ReadPackage(ctx context.Context, client *http.Client, serverURL, version, architecture string, component images.UpdateFileComponent, name string) (string, error) {
	f, err := i.manifest(version, images.UpdateFileArchitecture(architecture), component)
	if err != nil {
		return "", err
	}

	data, err := fetchManifest(ctx, client, serverURL+"/"+version+"/"+f.Filename, f.Sha256)
	if err != nil {
		return "", fmt.Errorf("release %s, %s: %w", version, f.Filename, err)
	}

	found, ok, err := packageIn(data, name)

	switch {
	case err != nil:
		return "", fmt.Errorf("release %s, %s: %w", version, f.Filename, err)
	case !ok:
		return "", fmt.Errorf("release %s has no package %s in %s", version, name, component)
	}

	return found, nil
}

// manifest is the entry of the manifest of version's component for the architecture.
func (i *Index) manifest(version string, architecture images.UpdateFileArchitecture, component images.UpdateFileComponent) (images.UpdateFile, error) {
	u, _ := i.Update(version)

	at := slices.IndexFunc(u.Files, func(f images.UpdateFile) bool {
		return f.Type == images.UpdateFileTypeImageManifest && f.Component == component && f.Architecture == architecture
	})
	if at < 0 {
		return images.UpdateFile{}, fmt.Errorf("release %s has no %s of %s for %s", version, images.UpdateFileTypeImageManifest, component, architecture)
	}

	return u.Files[at], nil
}

// fetchManifest is the manifest at url, decompressed, whose compressed bytes have the sha256 digest.
func fetchManifest(ctx context.Context, client *http.Client, url, digest string) ([]byte, error) {
	body, err := get(ctx, client, url)
	if err != nil {
		return nil, err
	}

	defer body.Close()

	compressed, err := io.ReadAll(io.LimitReader(body, maxManifestSize))
	if err != nil {
		return nil, err
	}

	sum := sha256.Sum256(compressed)
	if hex.EncodeToString(sum[:]) != digest {
		return nil, fmt.Errorf("sha256 %s, the index says %s", hex.EncodeToString(sum[:]), digest)
	}

	zr, err := pgzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, err
	}

	defer zr.Close()

	return io.ReadAll(io.LimitReader(zr, maxManifestSize))
}

// packageIn is the version of the package name in the manifest data, and whether it has one.
func packageIn(data []byte, name string) (version string, found bool, err error) {
	var manifest struct {
		Packages []struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"packages"`
	}

	err = json.Unmarshal(data, &manifest)
	if err != nil {
		return "", false, err
	}

	for _, p := range manifest.Packages {
		if p.Name == name {
			return p.Version, true, nil
		}
	}

	return "", false, nil
}
