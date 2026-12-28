package cli_test

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/internal/fake"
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
	if code != 0 || !strings.Contains(stdout, " step mark a: done\n") || !strings.Contains(stdout, " step fail: failed, it fails\n") || !strings.Contains(stdout, "\nfull log: "+runtime.RunDir("", id)+"/log\n") {
		t.Fatalf("operation log %s = %d, %q, %q, want each outcome's line and where the full log is", id, code, stdout, stderr)
	}
}

// setRemote gives the test's Incus client the remote home at node, with the certificate server pinned.
func setRemote(t *testing.T, node *fake.Node, server string) {
	t.Helper()

	dir := os.Getenv("INCUS_CONF")

	write(t, filepath.Join(dir, "config.yml"), "remotes:\n  home:\n    addr: "+node.URL()+"\n")
	write(t, filepath.Join(dir, "servercerts", "home.crt"), server)
}

func TestResumeOfAFormingOperationIsBuiltFromTheTopology(t *testing.T) {
	nodes := lab(t)
	o := newOps()
	c := opsAt(o, nodes...)

	code, _, stderr := runWith(t, c, "ops", "forms", "--fail", "--cluster", "home", "--yes")

	list := records(t)
	if code != 1 || len(list) != 1 || list[0].Cluster != "remote:home" || list[0].Target != "home" {
		t.Fatalf("ops forms --fail --cluster home = %d, %q with the records %+v, want 1 and one of remote:home", code, stderr, list)
	}

	// Through the remote the cluster would have its certificate's fingerprint for an identity.
	setRemote(t, nodes[0], nodes[0].Certificate())

	code, stdout, stderr := runWith(t, c, "operation", "resume", list[0].ID, "--fail=false", "--yes")
	if code != 0 || !strings.Contains(stdout, "operation "+list[0].ID+": done\n") {
		t.Fatalf("operation resume %s = %d, %q, %q, want 0 and it done", list[0].ID, code, stdout, stderr)
	}
}

func TestResumeOfAnyOtherOperationPinsTheCertificate(t *testing.T) {
	clientConfig(t, "remotes: {}\n", nil)

	node := fake.NewNode(t)
	standalone(node, "node-1")
	setRemote(t, node, node.Certificate())

	c := opsAt(newOps(), node)

	code, _, stderr := runWith(t, c, "ops", "mark", "a", "--fail", "--cluster", "home", "--yes")

	list := records(t)
	if code != 1 || len(list) != 1 || list[0].Cluster != "remote:home" {
		t.Fatalf("ops mark a --fail --cluster home = %d, %q with the records %+v, want 1 and one of remote:home", code, stderr, list)
	}

	setRemote(t, node, fake.NewNode(t).Certificate())

	code, _, stderr = runWith(t, c, "operation", "resume", list[0].ID, "--fail=false", "--yes")
	if code != 1 || !strings.Contains(stderr, "certificate") {
		t.Fatalf("operation resume %s of a server with another certificate = %d, %q, want 1 for its certificate", list[0].ID, code, stderr)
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

// thisProcess is the holder that names this test's process, as a record names the process that runs it.
func thisProcess(t *testing.T) runtime.Holder {
	t.Helper()

	host, err := os.Hostname()
	if err != nil {
		t.Fatalf("Hostname: %v", err)
	}

	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}

	stat, err := os.ReadFile("/proc/self/stat")
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}

	// The start is field 22, counted after the command in parentheses.
	fields := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))

	start, err := strconv.ParseUint(fields[19], 10, 64)
	if err != nil {
		t.Fatalf("the start in /proc/self/stat: %v", err)
	}

	return runtime.Holder{Host: host, PID: os.Getpid(), Boot: strings.TrimSpace(string(boot)), Start: start}
}

// hold rewrites the record of operation id as held by holder.
func hold(t *testing.T, id string, holder runtime.Holder) {
	t.Helper()

	amend(t, id, func(rec *runtime.Record) { rec.Holder = holder })
}

// amend rewrites the record of operation id with change.
func amend(t *testing.T, id string, change func(*runtime.Record)) {
	t.Helper()

	rec, err := runtime.OpenRecords("").Get(id)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	change(&rec)

	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}

	write(t, filepath.Join(os.Getenv("XDG_STATE_HOME"), "virga", "operations", id, "record.json"), string(data))
}

func TestWaitSaysWhereADeadDetachedProcessPrinted(t *testing.T) {
	lab(t)
	t.Cleanup(cli.WaitForChildren)

	o := newOps()

	code, stdout, stderr := withOps(t, o, nil, "ops", "mark", "dies", "--fail", "--cluster", "lab", "--detach", "--yes")
	if code != 0 {
		t.Fatalf("ops mark dies --detach = %d, %q, %q, want 0", code, stdout, stderr)
	}

	cli.WaitForChildren()

	id := records(t)[0].ID
	printed := filepath.Join(os.Getenv("XDG_STATE_HOME"), "virga", "runs", id, "detached.stderr")

	code, _, stderr = withOps(t, o, nil, "operation", "wait", id)
	if code != 1 || !strings.Contains(stderr, "its process is gone. Its output is in "+printed+". ") {
		t.Fatalf("operation wait %s = %d, %q, want 1 saying its process is gone and its output is in %s", id, code, stderr, printed)
	}

	// A resume in the foreground that dies leaves no failure, and what it printed is in no file.
	code, _, stderr = withOps(t, o, nil, "operation", "resume", id, "--yes")
	if code != 1 {
		t.Fatalf("operation resume %s = %d, %q, want 1", id, code, stderr)
	}

	amend(t, id, func(rec *runtime.Record) { rec.Failure = "" })

	code, _, stderr = withOps(t, o, nil, "operation", "wait", id)
	if code != 1 || !strings.Contains(stderr, "its process is gone") || strings.Contains(stderr, printed) {
		t.Fatalf("operation wait %s after a resume = %d, %q, want 1 without %s", id, code, stderr, printed)
	}
}

func TestOperationWait(t *testing.T) {
	lab(t)
	o := newOps()

	code, _, stderr := withOps(t, o, nil, "ops", "mark", "a", "--cluster", "lab", "--yes")
	if code != 0 {
		t.Fatalf("ops mark a = %d, %q, want 0", code, stderr)
	}

	done := listed(t, o)[0][0]

	code, stdout, stderr := withOps(t, o, nil, "operation", "wait", done)
	if code != 0 || stdout != "operation "+done+": done\n" {
		t.Fatalf("operation wait of the done %s = %d, %q, %q, want 0 and it done", done, code, stdout, stderr)
	}

	id := failed(t, o, "b")

	code, _, stderr = withOps(t, o, nil, "operation", "wait", id)
	if code != 1 || !strings.Contains(stderr, "operation "+id+" is unfinished") || !strings.Contains(stderr, "it fails") || !strings.Contains(stderr, "virga operation resume "+id) {
		t.Fatalf("operation wait of the unfinished %s = %d, %q, want 1 with its failure and how to go on", id, code, stderr)
	}

	for _, holder := range []runtime.Holder{thisProcess(t), {Host: "elsewhere", PID: 1}} {
		hold(t, id, holder)

		code, _, stderr = withOps(t, o, nil, "operation", "wait", id, "--timeout", "100ms")
		if code != 3 || !strings.Contains(stderr, "operation "+id+" is still running after 100ms, at step fail") {
			t.Fatalf("operation wait of %s held on %s = %d, %q, want 3 with the timeout and its last step", id, holder.Host, code, stderr)
		}
	}

	code, _, stderr = withOps(t, o, nil, "operation", "abandon", id)
	if code != 0 {
		t.Fatalf("operation abandon %s = %d, %q, want 0", id, code, stderr)
	}

	code, _, stderr = withOps(t, o, nil, "operation", "wait", id)
	if code != 1 || !strings.Contains(stderr, "operation "+id+" was abandoned") {
		t.Fatalf("operation wait of the abandoned %s = %d, %q, want 1 saying it was abandoned", id, code, stderr)
	}

	for _, args := range [][]string{{"20261219-101530-00000000"}, {id, "--timeout", "0"}, {id, "--timeout", "nonsense"}} {
		code, _, stderr = withOps(t, o, nil, append([]string{"operation", "wait"}, args...)...)
		if code != 2 {
			t.Fatalf("operation wait %v = %d, %q, want 2", args, code, stderr)
		}
	}

	code, stdout, _ = withOps(t, o, nil, "operation", "wait", "--help")
	for _, want := range []string{"\n  0  ", "\n  1  ", "\n  2  ", "\n  3  "} {
		if code != 0 || !strings.Contains(stdout, want) {
			t.Fatalf("operation wait --help = %d, %q, want the exit codes 0, 1, 2 and 3", code, stdout)
		}
	}
}
