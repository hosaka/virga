package cli_test

import (
	"strings"
	"testing"

	"hosaka.cc/virga/internal/fake"
)

func TestShellRefusesWithoutATerminal(t *testing.T) {
	host := fake.NewNode(t)
	clientConfig(t, "remotes:\n  virga:\n    addr: "+host.URL()+"\n", map[string]string{"virga": host.Certificate()})

	code, _, stderr := virga(t, "env", "shell", "lab")
	if code != 2 || !strings.Contains(stderr, "-- <command>") {
		t.Fatalf("env shell lab on a stdin that isn't a terminal = %d, %q, want 2 naming -- <command>", code, stderr)
	}

	if len(host.Requests()) != 0 {
		t.Fatalf("the host saw %v, want nothing", host.Requests())
	}
}
