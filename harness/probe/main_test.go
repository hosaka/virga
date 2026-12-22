package probe

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteAndRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "m")

	var out bytes.Buffer

	code := run([]string{"write", path, "abc"}, &out)
	if code != 0 || out.String() != trailer {
		t.Fatalf("run(write) = %d with %q, want 0 with %q", code, out.String(), trailer)
	}

	out.Reset()

	code = run([]string{"read", path}, &out)
	if code != 0 || out.String() != "abc"+trailer {
		t.Fatalf("run(read) = %d with %q, want 0 with %q", code, out.String(), "abc"+trailer)
	}
}

func TestRunRefusesAnUnknownMode(t *testing.T) {
	var out bytes.Buffer

	code := run([]string{"dance"}, &out)
	if code != 2 || !strings.Contains(out.String(), "write <path> <text>") || !strings.Contains(out.String(), "read <path>") {
		t.Fatalf("run(dance) = %d with %q, want 2 with the modes there are", code, out.String())
	}
}
