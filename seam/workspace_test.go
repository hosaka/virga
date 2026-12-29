package seam_test

import (
	"strings"
	"testing"

	"hosaka.cc/virga/seam"
)

func TestWorkspaceClosesOnce(t *testing.T) {
	closed := 0
	workspace := seam.NewWorkspace("", "", "", nil, seam.Facts{}, func() error {
		closed++

		return nil
	})

	must(t, workspace.Close())
	must(t, workspace.Close())

	if closed != 1 {
		t.Fatalf("closed ran %d times", closed)
	}

	must(t, seam.NewWorkspace("", "", "", nil, seam.Facts{}, nil).Close())
}

func must(t *testing.T, err error) {
	t.Helper()

	if err != nil {
		t.Fatal(err)
	}
}

func wantError(t *testing.T, err error, want string) {
	t.Helper()

	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %v, want one with %q", err, want)
	}
}
