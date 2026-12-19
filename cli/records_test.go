package cli_test

import (
	"encoding/csv"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hosaka.cc/virga/runtime"
)

// listed are the rows of operation list --format csv.
func listed(t *testing.T, o ops) [][]string {
	t.Helper()

	code, stdout, stderr := withOps(t, o, nil, "operation", "list", "--format", "csv")
	if code != 0 {
		t.Fatalf("operation list = %d, %q, want 0", code, stderr)
	}

	rows, err := csv.NewReader(strings.NewReader(stdout)).ReadAll()
	if err != nil {
		t.Fatalf("operation list --format csv is %q: %v", stdout, err)
	}

	return rows
}

// failed runs ops mark key --fail on lab, and is the id of the operation it leaves unfinished.
func failed(t *testing.T, o ops, key string) string {
	t.Helper()

	code, _, stderr := withOps(t, o, nil, "ops", "mark", key, "--fail", "--cluster", "lab", "--yes")
	if code != 1 || !strings.Contains(stderr, "virga operation resume") {
		t.Fatalf("ops mark %s --fail = %d, %q, want 1 naming virga operation resume", key, code, stderr)
	}

	rows := listed(t, o)
	if len(rows) == 0 || len(rows[0]) != 5 || rows[0][1] != "ops.mark" || rows[0][2] != "lab" || rows[0][3] != "unfinished" {
		t.Fatalf("operation list is %q, want ops.mark on lab unfinished first", rows)
	}

	return rows[0][0]
}

func TestOperationFailsAndResumes(t *testing.T) {
	lab(t)
	o := newOps()
	id := failed(t, o, "a")

	code, _, stderr := withOps(t, o, nil, "ops", "mark", "b", "--cluster", "lab", "--yes")
	if code != 2 || !strings.Contains(stderr, "virga operation resume "+id) || !strings.Contains(stderr, "virga operation abandon "+id) || o.w.copy()["b"] {
		t.Fatalf("ops mark b beside an unfinished operation = %d, %q, want 2 naming resume and abandon %s", code, stderr, id)
	}

	code, stdout, stderr := withOps(t, o, nil, "operation", "resume", id, "--fail=false", "--also", "c", "--yes")
	if code != 0 || !o.w.copy()["a"] || !o.w.copy()["c"] {
		t.Fatalf("operation resume %s --fail=false --also c = %d, %q, %q, the world %v, want 0 with a and c set", id, code, stdout, stderr, o.w.copy())
	}

	code, stdout, stderr = withOps(t, o, nil, "operation", "show", id, "--format", "json")

	var rec runtime.Record

	err := json.Unmarshal([]byte(stdout), &rec)
	if code != 0 || err != nil || rec.Status != runtime.Done || len(rec.Args) != 2 {
		t.Fatalf("operation show %s = %d, %q, %q, %v, want it done with two runs' arguments", id, code, stdout, stderr, err)
	}

	code, stdout, stderr = withOps(t, o, nil, "operation", "log", id)
	if code != 0 || !strings.Contains(stdout, " step mark a: done\n") || !strings.Contains(stdout, " step fail: failed, it fails\n") {
		t.Fatalf("operation log %s = %d, %q, %q, want each outcome's line", id, code, stdout, stderr)
	}
}

func TestResumeRefusesOnTheCommandLine(t *testing.T) {
	lab(t)
	o := newOps()

	code, _, stderr := withOps(t, o, nil, "operation", "resume", "nope")
	if code != 2 || !strings.Contains(stderr, "no operation has that id") {
		t.Fatalf("operation resume nope = %d, %q, want 2 saying no operation has that id", code, stderr)
	}

	code, _, stderr = withOps(t, o, nil, "ops", "mark", "a", "--cluster", "lab", "--yes")
	if code != 0 {
		t.Fatalf("ops mark a = %d, %q, want 0", code, stderr)
	}

	done := listed(t, o)[0][0]

	code, _, stderr = withOps(t, o, nil, "operation", "resume", done, "--yes")
	if code != 2 || !strings.Contains(stderr, "done") {
		t.Fatalf("operation resume of the done %s = %d, %q, want 2 saying it is done", done, code, stderr)
	}

	id := failed(t, o, "b")

	code, _, stderr = withOps(t, o, nil, "operation", "resume", id, "extra", "--yes")
	if code != 2 || !strings.Contains(stderr, "extra") || !strings.Contains(stderr, "--help") {
		t.Fatalf("operation resume %s extra = %d, %q, want 2, a usage error naming extra", id, code, stderr)
	}

	code, _, stderr = withOps(t, o, nil, "operation", "resume", id, "--cluster", "lab", "--yes")
	if code != 2 || !strings.Contains(stderr, "takes no --cluster") {
		t.Fatalf("operation resume %s --cluster lab = %d, %q, want 2 saying it takes no --cluster", id, code, stderr)
	}

	code, _, stderr = withOps(t, o, nil, "operation", "resume", id)
	if code != 2 || !strings.Contains(stderr, "--yes") {
		t.Fatalf("operation resume %s without --yes = %d, %q, want 2 naming --yes", id, code, stderr)
	}

	gone := "20261219-101530-00000001"
	data, err := json.Marshal(runtime.Record{ID: gone, Operation: "gone.mark", Cluster: "x", Target: "lab", Status: runtime.Unfinished})
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}

	write(t, filepath.Join(os.Getenv("XDG_STATE_HOME"), "virga", "operations", gone, "record.json"), string(data))

	code, _, stderr = withOps(t, o, nil, "operation", "resume", gone, "--yes")
	if code != 2 || !strings.Contains(stderr, "this binary has no operation gone.mark") {
		t.Fatalf("operation resume of a gone.mark = %d, %q, want 2 naming gone.mark", code, stderr)
	}
}

func TestAbandonAndDelete(t *testing.T) {
	lab(t)
	o := newOps()
	id := failed(t, o, "a")

	code, _, stderr := withOps(t, o, nil, "operation", "delete", id)
	if code != 2 || !strings.Contains(stderr, "virga operation abandon "+id) {
		t.Fatalf("operation delete of the unfinished %s = %d, %q, want 2 naming abandon", id, code, stderr)
	}

	code, stdout, stderr := withOps(t, o, nil, "operation", "abandon", id)
	if code != 0 || stdout != "operation "+id+" is abandoned\n" {
		t.Fatalf("operation abandon %s = %d, %q, %q, want 0 and it abandoned", id, code, stdout, stderr)
	}

	code, stdout, stderr = withOps(t, o, nil, "operation", "abandon", id)
	if code != 0 || !strings.Contains(stdout, "ended already") {
		t.Fatalf("operation abandon %s again = %d, %q, %q, want 0 and that it ended already", id, code, stdout, stderr)
	}

	code, stdout, stderr = withOps(t, o, nil, "operation", "delete", id)
	if code != 0 || stdout != "operation "+id+" is deleted\n" {
		t.Fatalf("operation delete %s = %d, %q, %q, want 0 and it deleted", id, code, stdout, stderr)
	}

	code, _, stderr = withOps(t, o, nil, "operation", "show", id)
	if code != 2 || !strings.Contains(stderr, "no operation has that id") {
		t.Fatalf("operation show of the deleted %s = %d, %q, want 2 saying no operation has that id", id, code, stderr)
	}
}
