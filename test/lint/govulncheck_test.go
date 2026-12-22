package lint_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestGovulncheckFailsOnAFinding(t *testing.T) {
	out, err := runWithFakeGovulncheck(t, "echo 'Vulnerability #1: GO-0000-0000'\nexit 3\n")
	if err == nil {
		t.Fatalf("govulncheck.sh passed on a finding:\n%s", out)
	}
}

func TestGovulncheckPassesWithNone(t *testing.T) {
	out, err := runWithFakeGovulncheck(t, "exit 0\n")
	if err != nil {
		t.Fatalf("govulncheck.sh failed with no finding: %v\n%s", err, out)
	}
}

// runWithFakeGovulncheck runs govulncheck.sh with a govulncheck of the given shell body first on PATH.
func runWithFakeGovulncheck(t *testing.T, body string) ([]byte, error) {
	t.Helper()

	dir := t.TempDir()

	err := os.WriteFile(filepath.Join(dir, "govulncheck"), []byte("#!/bin/sh\n"+body), 0o700)
	if err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("./govulncheck.sh")
	cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"))

	return cmd.CombinedOutput()
}
