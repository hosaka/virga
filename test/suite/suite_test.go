package suite

import (
	"slices"
	"strings"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/internal/substrate"
)

func TestKeptPlace(t *testing.T) {
	for name, want := range map[string]int{"sys-kept": 1, "sys-kept-2": 2, "sys-kept-12": 12} {
		number, ok := KeptPlace(name)
		if !ok || number != want {
			t.Errorf("KeptPlace(%q) = %d, %v, want %d", name, number, ok, want)
		}
	}

	for _, name := range []string{"sys-kept-", "sys-kept-0", "sys-kept-1", "sys-kept-02", "sys-kept-x", "sys-kept2", "sys-1a2b3c4d"} {
		number, ok := KeptPlace(name)
		if ok {
			t.Errorf("KeptPlace(%q) = %d, want none", name, number)
		}
	}
}

func TestStopLeftSaysHowToDeleteWhatItCantOpen(t *testing.T) {
	for what, tc := range map[string]struct{ schema, topology, want string }{
		"another schema":   {"0", "", "Delete the environment with virga env delete sys-kept and create it again"},
		"an unknown field": {env.Schema, "colour: red\n", "Delete it on the branch that created it: go run ./cmd/virga env delete sys-kept"},
	} {
		t.Run(what, func(t *testing.T) {
			project := api.Project{Name: env.ProjectName("sys-kept"), ProjectPut: api.ProjectPut{Config: map[string]string{
				substrate.OwnedKey:    "true",
				"user.virga.schema":   tc.schema,
				"user.virga.topology": tc.topology,
			}}}

			node := fake.NewNode(t)
			node.Handle("/1.0/projects", []api.Project{project})
			node.Handle("/1.0/projects/"+project.Name, project)
			node.AsRemote(t, "projects")

			err := stopLeft(claimIn(t, t.TempDir(), 1, "x"), 1)
			if err == nil || !strings.HasSuffix(err.Error(), tc.want) || strings.Count(err.Error(), "env delete") != 1 {
				t.Fatalf("stopLeft = %v, want one env delete, at the end: %s", err, tc.want)
			}
		})
	}
}

func TestLines(t *testing.T) {
	printed := `2 gates ok

[1/2] node-2
  note node-2 stops 3 instances:
      default/a, default/b,
      default/c
  note a word on its own
  step evacuate node-2: done, 4m12s
  wait node-2 is back: done, 1h0m3s
operation 1: done
`

	want := []string{
		"2 gates ok", "", "[1/2] node-2", "note node-2 stops 3 instances: default/a, default/b, default/c", "note a word on its own",
		"step evacuate node-2: done", "wait node-2 is back: done", "operation 1: done", "",
	}

	if !slices.Equal(Lines(printed), want) {
		t.Errorf("Lines() = %q, want %q", Lines(printed), want)
	}

	if !HasLine(printed, "step evacuate node-2: done") || HasLine(printed, "step evacuate node-2") {
		t.Error("HasLine() goes by something else than a whole line")
	}
}
