//go:build example

package example

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	golinstor "github.com/LINBIT/golinstor/client"
	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/env"
	"hosaka.cc/virga/linstor"
)

// syncedDeadline is how long LINSTOR has to copy the app's volume to another node.
const syncedDeadline = 10 * time.Minute

// refusedUnread has the power-off refuse while no container can read the size of the app's volume, then go on once the app runs again.
func (e *exampleTest) refusedUnread(t *testing.T) {
	if !e.unreadSize {
		return
	}

	e.leaveNode1(t)

	app := e.name + ":app"
	e.done(t, "env", "shell", e.name, "--", "incus", "stop", app)

	const want = "the size of containers/incus-volume-app wasn't read, no container runs on node-2 or node-3. Start any container on one of them"

	code, _, stderr := e.virga(t, "cluster", "poweroff", "--env", e.name)
	if code != 2 || !strings.Contains(stderr, want) {
		t.Fatalf("cluster poweroff = %d, %q, want 2 with %q", code, stderr, want)
	}

	e.requireMachinesRun(t)

	e.done(t, "env", "shell", e.name, "--", "incus", "start", app)
	e.done(t, "env", "stop", e.name)
	e.done(t, "env", "start", e.name)
	e.done(t, "linstor", "synced", "--env", e.name)
}

// leaveNode1 gives the app's volume a disk on node-2 and on node-3 and takes its replica off node-1, where the controller's container reads the size of every volume with one.
func (e *exampleTest) leaveNode1(t *testing.T) {
	state := e.linstorState(t)

	at := slices.IndexFunc(state.Resources, func(r linstor.Resource) bool { return r.IncusType == "containers" && r.IncusName == "incus-volume-app" })
	if at < 0 {
		t.Fatalf("LINSTOR has no volume of the app: %+v", state.Resources)
	}

	app := state.Resources[at]

	// A power-off asks for the size of no other volume.
	if !slices.ContainsFunc(state.Volumes, func(v linstor.VolumeDefinition) bool { return v.Resource == app.Name && v.Exact }) {
		t.Fatalf("the scenario left the app's volume without its exact size: %+v", state.Volumes)
	}

	controller, err := url.Parse(state.Controller.Connection)
	if err != nil {
		t.Fatal(err)
	}

	client, err := golinstor.NewClient(golinstor.BaseURL(controller), golinstor.Log(nil))
	if err != nil {
		t.Fatal(err)
	}

	// With it set LINSTOR puts a diskless replica back on node-1.
	err = client.ResourceDefinitions.Modify(e.ctx, app.Name, golinstor.GenericPropsModify{OverrideProps: golinstor.OverrideProps{"DrbdOptions/auto-add-quorum-tiebreaker": "false"}})
	if err != nil {
		t.Fatalf("switching the tie breaker off: %v", err)
	}

	for _, node := range []string{"node-2", "node-3"} {
		err := addDisk(e, client, app, node, state.Satellites[node].StoragePools[0])
		if err != nil {
			t.Fatalf("a disk of the app's volume on %s: %v", node, err)
		}
	}

	e.waitSynced(t)

	err = client.Resources.Delete(e.ctx, app.Name, "node-1")
	if err != nil {
		t.Fatalf("taking the app's volume off node-1: %v", err)
	}

	e.waitSynced(t)
}

// addDisk gives the volume a replica with a disk in pool on node, unless it has one there.
func addDisk(e *exampleTest, client *golinstor.Client, volume linstor.Resource, node, pool string) error {
	at := slices.IndexFunc(volume.Replicas, func(r linstor.Replica) bool { return r.Node == node })

	switch {
	case at < 0:
		return client.Resources.Create(e.ctx, golinstor.ResourceCreate{Resource: golinstor.Resource{Name: volume.Name, NodeName: node, Props: map[string]string{"StorPoolName": pool}}})
	case volume.Replicas[at].Diskless:
		return client.Resources.Diskful(e.ctx, volume.Name, node, pool, nil)
	default:
		return nil
	}
}

// linstorState is the linstor module's part of the cluster's model.
func (e *exampleTest) linstorState(t *testing.T) linstor.State {
	t.Helper()

	path := filepath.Join(t.TempDir(), "model.json")
	e.done(t, "model", "record", "--env", e.name, path)

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	var recorded struct {
		State linstor.State `json:"linstor"`
	}

	err = json.Unmarshal(data, &recorded)
	if err != nil {
		t.Fatalf("the recorded model: %v", err)
	}

	return recorded.State
}

// waitSynced waits until virga linstor synced passes.
func (e *exampleTest) waitSynced(t *testing.T) {
	t.Helper()

	end := time.Now().Add(syncedDeadline)

	for {
		code, stdout, _ := e.virga(t, "linstor", "synced", "--env", e.name)
		if code == 0 {
			return
		}

		if time.Now().After(end) {
			t.Fatalf("LINSTOR isn't in sync within %s: %s", syncedDeadline, stdout)
		}

		select {
		case <-e.ctx.Done():
		case <-time.After(5 * time.Second):
		}
	}
}

// requireMachinesRun fails the step unless every machine of the environment runs.
func (e *exampleTest) requireMachinesRun(t *testing.T) {
	t.Helper()

	var machines []api.Instance

	err := json.Unmarshal(e.command(t, "", "incus", "list", "virga:", "--project", env.ProjectName(e.name), "--format", "json"), &machines)
	if err != nil {
		t.Fatalf("incus list virga:: %v", err)
	}

	var states []string
	for _, m := range machines {
		states = append(states, fmt.Sprintf("%s %s", m.Name, m.Status))
	}

	if !slices.Equal(states, []string{"node-1 Running", "node-2 Running", "node-3 Running"}) {
		t.Fatalf("after the refusal the machines are %q, want every one Running", states)
	}
}

// done runs the launcher in the copy and fails the step unless it exits 0.
func (e *exampleTest) done(t *testing.T, args ...string) {
	t.Helper()

	code, _, stderr := e.virga(t, args...)
	if code != 0 {
		t.Fatalf("virga %s = %d, %q, want 0", strings.Join(args, " "), code, stderr)
	}
}
