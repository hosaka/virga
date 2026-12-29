package release_test

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lxc/incus-os/incus-osd/api/images"

	"hosaka.cc/virga/internal/release"
)

func TestReadPackage(t *testing.T) {
	const version = "202612240411"

	manifest := gzipped(`{"manifest_version":1,"packages":[{"type":"deb","name":"linstor-common","version":"0"},{"type":"deb","name":"linstor-satellite","version":"1.36.0-1"}]}`)
	sum := sha256.Sum256(manifest)

	file := func(architecture images.UpdateFileArchitecture, component images.UpdateFileComponent, digest string) images.UpdateFile {
		return images.UpdateFile{
			Filename:     string(architecture) + "/" + string(component) + ".manifest.json.gz",
			Type:         images.UpdateFileTypeImageManifest,
			Component:    component,
			Architecture: architecture,
			Sha256:       digest,
		}
	}

	const linstor, ceph, incus = images.UpdateFileComponentIncusLinstor, images.UpdateFileComponentIncusCeph, images.UpdateFileComponentIncus

	idx := &release.Index{Index: images.Index{Updates: []images.UpdateFull{update(version, []string{"stable"},
		file("x86_64", linstor, hex.EncodeToString(sum[:])),
		file("x86_64", ceph, "another"),
		file("x86_64", incus, "missing"),
	)}}}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/incus.manifest.json.gz") || !strings.HasPrefix(r.URL.Path, "/os/"+version+"/x86_64/") {
			http.NotFound(w, r)

			return
		}

		_, _ = w.Write(manifest)
	}))
	defer server.Close()

	for name, tc := range map[string]struct {
		architecture string
		component    images.UpdateFileComponent
		pkg          string
		want, err    string
	}{
		"the package":                       {"x86_64", linstor, "linstor-satellite", "1.36.0-1", ""},
		"a package it lacks":                {"x86_64", linstor, "linstor-controller", "", "release 202612240411 has no package linstor-controller in incus-linstor"},
		"an architecture it lacks":          {"aarch64", linstor, "linstor-satellite", "", "release 202612240411 has no image-manifest of incus-linstor for aarch64"},
		"a manifest that isn't the index's": {"x86_64", ceph, "linstor-satellite", "", "the index says another"},
		"a manifest that isn't there":       {"x86_64", incus, "linstor-satellite", "", "404"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := idx.ReadPackage(t.Context(), server.Client(), server.URL+"/os", version, tc.architecture, tc.component, tc.pkg)

			switch {
			case tc.err == "" && err != nil:
				t.Fatalf("ReadPackage: %v", err)
			case tc.err != "" && (err == nil || !strings.Contains(err.Error(), tc.err)):
				t.Fatalf("ReadPackage = %q, %v, want an error with %q", got, err, tc.err)
			case got != tc.want:
				t.Fatalf("ReadPackage = %q, want %q", got, tc.want)
			}
		})
	}
}
