package harness

import (
	"strings"
	"testing"

	"hosaka.cc/virga/env"
	"hosaka.cc/virga/topology"
)

func TestOptionsFor(t *testing.T) {
	top := topology.Reference()

	for _, name := range []string{"VIRGA_ENV", "VIRGA_RELEASE", "VIRGA_POOL", "VIRGA_SECUREBOOT", "VIRGA_REUSE_STALE"} {
		t.Setenv(name, "")
	}

	o, err := optionsFor(top)
	if err != nil || o != (options{env: top.Name}) {
		t.Fatalf("unset: %+v, %v", o, err)
	}

	t.Setenv("VIRGA_ENV", "lab")
	t.Setenv("VIRGA_RELEASE", "1")
	t.Setenv("VIRGA_POOL", "fast")
	t.Setenv("VIRGA_SECUREBOOT", "true")
	t.Setenv("VIRGA_REUSE_STALE", "1")

	want := options{env: "lab", release: "1", settings: env.Settings{Pool: "fast", SecureBoot: true}, reuseStale: true}

	o, err = optionsFor(top)
	if err != nil || o != want {
		t.Fatalf("set: %+v, %v, want %+v", o, err, want)
	}

	t.Setenv("VIRGA_REUSE_STALE", "maybe")

	_, err = optionsFor(top)
	if err == nil || !strings.Contains(err.Error(), "VIRGA_REUSE_STALE") {
		t.Fatalf("maybe: %v, want an error naming VIRGA_REUSE_STALE", err)
	}
}
