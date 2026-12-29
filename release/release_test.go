package release_test

import (
	"testing"

	internal "hosaka.cc/virga/internal/release"
	"hosaka.cc/virga/release"
)

func TestUpstreamIsTheStoresUpstream(t *testing.T) {
	if release.Upstream != internal.Upstream {
		t.Fatalf("Upstream = %q, want %q as the store of Virga's own packages has it", release.Upstream, internal.Upstream)
	}
}
