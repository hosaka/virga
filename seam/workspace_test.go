package seam_test

import (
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
