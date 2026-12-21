package env

import (
	"testing"
)

func TestSnapshotName(t *testing.T) {
	got := SnapshotName(LayerRef{Name: "clustered", Key: "0123456789abcdef0123456789abcdef"})
	if got != "clustered-0123456789ab" {
		t.Fatalf("SnapshotName(clustered) = %q, want clustered-0123456789ab", got)
	}

	got = SnapshotName(LayerRef{Name: "empty", Key: "0123456789abcdef"})
	if got != "empty" {
		t.Fatalf("SnapshotName(empty) = %q, want empty", got)
	}
}

func TestManifestKey(t *testing.T) {
	ref := LayerRef{Name: "clustered", Key: "0123456789abcdef"}

	key := manifestKey(ref)
	if key != "user.virga.manifest.clustered.0123456789abcdef" {
		t.Fatalf("manifestKey(%+v) = %q", ref, key)
	}

	back, ok := manifestRef(key)
	if !ok || back != ref {
		t.Fatalf("manifestRef(%q) = %+v, %v, want %+v", key, back, ok, ref)
	}

	for _, key := range []string{"user.virga.manifest.x", "user.virga.kept.incusos"} {
		ref, ok := manifestRef(key)
		if ok {
			t.Fatalf("manifestRef(%q) = %+v, want no manifest's key", key, ref)
		}
	}
}
