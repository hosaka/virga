package cli_test

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/fake"
)

func TestEnvCommandsNeedTheVirgaRemote(t *testing.T) {
	prod := fake.NewNode(t)
	clientConfig(t, "default-remote: prod\nremotes:\n  prod:\n    addr: "+prod.URL()+"\n", map[string]string{"prod": prod.Certificate()})

	for _, args := range [][]string{
		{"env", "start"},
		{"env", "stop"},
		{"env", "stop", "--force"},
		{"env", "rebuild", "clustered"},
		{"env", "snapshot", "create", "mine"},
		{"env", "snapshot", "restore", "clustered"},
		{"env", "snapshot", "list"},
		{"env", "snapshot", "delete", "clustered"},
		{"env", "snapshot", "prune"},
		{"env", "shell", "--", "true"},
		{"env", "continue"},
	} {
		code, _, stderr := virga(t, args...)
		if code != 2 || !strings.Contains(stderr, "incus remote add virga unix://") {
			t.Fatalf("%v without a virga remote = %d, %q, want 2 and how to add it", args, code, stderr)
		}
	}

	if len(prod.Requests()) != 0 {
		t.Fatalf("the default remote saw %v, want nothing", prod.Requests())
	}
}

func TestEnvCommandUsage(t *testing.T) {
	for _, args := range [][]string{
		{"env", "rebuild"},
		{"env", "snapshot", "restore"},
		{"env", "snapshot", "create"},
		{"env", "snapshot", "delete"},
		{"env", "start", "a", "b"},
		{"env", "shell", "a", "b"},
		{"env", "shell", "a", "b", "--", "true"},
		{"env", "continue", "a", "b"},
		{"env", "snapshot", "list", "--cluster", "home"},
		{"env", "stop", "--env", "lab"},
		{"env", "create", "--layer", "empty"},
	} {
		code, _, stderr := virga(t, args...)
		if code != 2 || !strings.Contains(stderr, "--help shows its usage") {
			t.Fatalf("%v = %d, %q, want 2 naming --help", args, code, stderr)
		}
	}
}

func TestSnapshotColumns(t *testing.T) {
	taken := time.Date(2026, 12, 20, 10, 15, 30, 0, time.UTC)
	states := []engine.LayerState{
		{Layer: "clustered", Key: "0123456789abcdef", Below: "installed", Taken: taken, Current: true, Running: true},
		{Layer: "installed", Key: "fedcba9876543210", Below: "empty", Taken: taken.Add(-time.Hour), Changed: []string{"the release changed"}},
		{Layer: "platform", Below: "clustered"},
	}

	header, rows, err := cli.SnapshotTable(states, "")
	want := [][]string{
		{"clustered", "0123456789ab", "installed", "2026-12-20T10:15:30Z", "current", "yes"},
		{"installed", "fedcba987654", "empty", "2026-12-20T09:15:30Z", "stale", ""},
		{"platform", "-", "clustered", "-", "not built", ""},
	}

	if err != nil || !reflect.DeepEqual(header, []string{"LAYER", "KEY", "BELOW", "TAKEN", "STATE", "RUNS"}) || !reflect.DeepEqual(rows, want) {
		t.Fatalf("the table is %v, %v, %v, want every column of %v", header, rows, err, want)
	}

	header, rows, err = cli.SnapshotTable(states, "ls")
	want = [][]string{{"clustered", "current"}, {"installed", "stale"}, {"platform", "not built"}}

	if err != nil || !reflect.DeepEqual(header, []string{"LAYER", "STATE"}) || !reflect.DeepEqual(rows, want) {
		t.Fatalf("-c ls gives %v, %v, %v, want LAYER and STATE alone, %v", header, rows, err, want)
	}
}
