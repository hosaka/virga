package controller

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/seam"
)

const satellite = "1.35.3"

// entries are what the module adds to a bootstrap from founder, with satellite staged on every node.
func entries(founder string) []plan.Entry {
	c := model.New()
	members := map[string]linstor.Member{}

	for _, node := range []string{"node-1", "node-2", "node-3"} {
		c.Nodes[node] = model.Node{}
		members[node] = linstor.Member{Staged: satellite}
	}

	c.SetPart("linstor", &linstor.State{Members: members})

	p := plan.New(nil)
	Module{}.Controller(p, c, cluster.BootstrapArgs{Founder: founder})

	return p.Entries()
}

// action is what a step works with, on a staged copy whose placement file has the controller on member.
func action(t *testing.T, member string) *plan.Action {
	t.Helper()

	root := t.TempDir()

	err := os.WriteFile(filepath.Join(root, placementFile), []byte("linstor_controller_member = \""+member+"\"\napp_member = \"node-2\"\n"), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	return &plan.Action{
		Target: &module.Target{},
		Log:    func(...string) {},
		Workspace: func(context.Context) (*seam.Workspace, error) {
			return seam.NewWorkspace(root, root, t.TempDir(), nil, seam.Facts{}, nil), nil
		},
	}
}

func TestControllerEntries(t *testing.T) {
	var names []string
	for _, e := range entries("node-1") {
		names = append(names, e.Name())
	}

	want := []string{
		"the controller's placement names the founder",
		"tofu apply -target=incus_instance.linstor_controller",
		"install linstor-controller 1.35.3",
		"tofu apply -target=incus_server.linstor",
	}

	if !slices.Equal(names, want) {
		t.Fatalf("the entries are %q, want %q", names, want)
	}
}

func TestPlacementMustNameTheFounder(t *testing.T) {
	a := action(t, "node-1")

	err := entries("node-1")[0].Step.Do(t.Context(), a)
	if err != nil {
		t.Fatalf("with the founder node-1: %v", err)
	}

	err = entries("node-2")[0].Step.Do(t.Context(), a)
	if err == nil || !plan.IsFinal(err) {
		t.Fatalf("with the founder node-2 the step returned %v, want a final error", err)
	}

	for _, part := range []string{"node-1", "node-2", "--founder", placementFile} {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("the error is %q, want one with %q", err, part)
		}
	}
}

func TestInstallRunsAgainAfterAFailure(t *testing.T) {
	saved := execute

	t.Cleanup(func() { execute = saved })

	step := entries("node-1")[2].Step
	if step.Done != nil {
		t.Fatal("the step has a Done, want the operation's record to decide whether it ran")
	}

	for _, run := range []struct {
		code   int
		stderr string
	}{
		{3, "W: a warning\npackages.linbit.com has no linstor-controller 1.35.3\n"},
		{100, "E: dpkg was interrupted"},
		{0, "W: a warning\n"},
	} {
		execute = func(_ context.Context, _ *plan.Action, _ *model.Cluster, command []string, stdin io.Reader, _, stderr io.Writer) (int, error) {
			script, err := io.ReadAll(stdin)
			if err != nil || string(script) != installScript {
				t.Errorf("stdin has %d bytes, %v, want install.sh", len(script), err)
			}

			if !slices.Equal(command, []string{"sh", "-s", satellite}) {
				t.Errorf("the command is %q", command)
			}

			_, err = io.WriteString(stderr, run.stderr)

			return run.code, err
		}

		err := step.Do(t.Context(), action(t, "node-1"))
		if run.code == 0 {
			if err != nil {
				t.Fatalf("with exit code 0: %v", err)
			}

			continue
		}

		if !plan.IsFinal(err) || !strings.HasSuffix(err.Error(), strings.TrimSpace(run.stderr)) {
			t.Fatalf("with exit code %d the step returned %v, want a final error that ends with %q", run.code, err, run.stderr)
		}
	}
}
