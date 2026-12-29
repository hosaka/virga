package stagedcopy_test

import (
	"testing"

	"hosaka.cc/virga/internal/stagedcopy"
	"hosaka.cc/virga/seam"
)

func TestCheckEdits(t *testing.T) {
	file := []byte("app_member = \"node-1\"\nmembers = [\"node-1\"]\nother = \"${app_member}\"\n")

	tests := map[string]struct {
		attribute, want string
	}{
		"string":   {"app_member", ""},
		"missing":  {"db_member", "placement.auto.tfvars has no attribute db_member to set"},
		"list":     {"members", "members in placement.auto.tfvars is not a string"},
		"template": {"other", "other in placement.auto.tfvars is not a string"},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			err := stagedcopy.CheckEdits("placement.auto.tfvars", file, []seam.Edit{{Name: tc.attribute, Member: "node-2"}})
			if tc.want == "" {
				must(t, err)

				return
			}

			wantError(t, err, tc.want)
		})
	}
}
