package linstor_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/runtime"
)

// rebootLab is a cluster of three fakes that do what a reboot of node-1, where LINSTOR's controller runs, asks of them. LINSTOR stays in sync, and Incus's own start of the app fails.
type rebootLab struct {
	nodes  []*fake.Node
	state  string
	keeper module.Keeper

	mu        sync.Mutex
	status    string                   // node-1's
	boot      string                   // the id of node-1's boot
	instances map[string]*api.Instance // by name
	ran       map[string]bool          // the instances Incus starts on node-1 again
	refused   string                   // why Incus ends a start of the app in failure, "" for one that works
	ends      bool                     // whether the app ends again right after a start that works
	hidden    bool                     // whether no member can connect to node-1, so its instances are in Error
	printed   func(line string)        // called with each line of a run, holding mu
	kill      context.CancelFunc       // ends the run under way
}

// newRebootLab is a rebootLab with the app, other and away running on node-1 beside the controller, and idle stopped there. The evacuation moves away to node-2, where it stays.
func newRebootLab(t *testing.T) *rebootLab {
	t.Helper()

	linstor.ShortenStart(t, 100*time.Millisecond, 10*time.Millisecond)

	state := t.TempDir()
	l := &rebootLab{
		nodes: threeNodes(t), state: state, keeper: runtime.FileKeeper(state),
		status: "Online", boot: "first", instances: map[string]*api.Instance{}, ran: map[string]bool{}, printed: func(string) {},
	}

	for name, status := range map[string]api.StatusCode{"linstor-controller": api.Running, "app": api.Running, "other": api.Running, "away": api.Running, "idle": api.Stopped} {
		l.instances[name] = &api.Instance{Name: name, Project: "default", Type: "container", Location: "node-1", Status: status.String()}
	}

	l.instances["linstor-controller"].ExpandedConfig = api.ConfigMap{"cluster.evacuate": "stop"}

	for i, n := range l.nodes {
		l.serve(n, server([]string{"node-1", "node-2", "node-3"}[i], nil))
	}

	return l
}

// serve makes n answer as the member that root is of.
func (l *rebootLab) serve(n *fake.Node, root api.Server) {
	root.Environment.Certificate = n.Certificate()

	n.Handle("/1.0", root)
	n.Handle("/1.0/certificates", []api.Certificate{})
	n.Handle("/1.0/storage-pools", []api.StoragePool{})
	n.HandleFunc("/1.0/cluster/members", l.locked(func(*http.Request) (int, any) { return http.StatusOK, l.members() }))
	n.HandleFunc("/1.0/cluster/members/node-1", l.locked(func(*http.Request) (int, any) { return http.StatusOK, l.members()[0] }))
	n.HandleFunc("/1.0/cluster/members/node-1/state", l.locked(func(r *http.Request) (int, any) {
		var change api.ClusterMemberStatePost

		err := json.NewDecoder(r.Body).Decode(&change)
		if err != nil {
			return http.StatusBadRequest, err.Error()
		}

		l.change(change)

		return goesOn("member")
	}))
	n.Handle("/1.0/operations/member/wait", endedFor(""))
	n.Handle("/os/1.0", map[string]any{})
	n.HandleFunc("/os/1.0/system/:reboot", l.locked(func(*http.Request) (int, any) {
		l.boot = "second"

		return http.StatusOK, nil
	}))
	n.HandleFunc("/1.0/instances", l.locked(func(*http.Request) (int, any) {
		var all []api.Instance
		for _, i := range l.instances {
			listed := *i
			if l.hidden && i.Location == "node-1" {
				listed.Status = api.Error.String()
			}

			all = append(all, listed)
		}

		return http.StatusOK, all
	}))

	for name := range l.instances {
		n.HandleFunc("/1.0/instances/"+name, l.locked(func(*http.Request) (int, any) {
			if l.hidden && l.instances[name].Location == "node-1" {
				return http.StatusServiceUnavailable, "no connection to node-1"
			}

			return http.StatusOK, *l.instances[name]
		}))
		n.HandleFunc("/1.0/instances/"+name+"/state", l.locked(func(*http.Request) (int, any) {
			l.start(name)

			return goesOn(name)
		}))
		n.HandleFunc("/1.0/operations/"+name+"/wait", l.locked(func(*http.Request) (int, any) {
			if name == "app" {
				return http.StatusOK, endedFor(l.refused)
			}

			return http.StatusOK, endedFor("")
		}))
	}
}

// goesOn is Incus's answer to a change that goes on as the operation id.
func goesOn(id string) (int, any) {
	return http.StatusAccepted, api.Operation{ID: id, Class: api.OperationClassTask, Status: api.Running.String(), StatusCode: api.Running}
}

// endedFor is an operation that ended in failure for reason, or in success for "".
func endedFor(reason string) api.Operation {
	if reason != "" {
		return api.Operation{Class: api.OperationClassTask, Status: api.Failure.String(), StatusCode: api.Failure, Err: reason}
	}

	return api.Operation{Class: api.OperationClassTask, Status: api.Success.String(), StatusCode: api.Success}
}

// locked is answer, called with mu held.
func (l *rebootLab) locked(answer func(r *http.Request) (int, any)) func(r *http.Request) (int, any) {
	return func(r *http.Request) (int, any) {
		l.mu.Lock()
		defer l.mu.Unlock()

		return answer(r)
	}
}

// members are the cluster's, node-1 first.
func (l *rebootLab) members() []api.ClusterMember {
	return []api.ClusterMember{
		{ServerName: "node-1", URL: l.nodes[0].URL(), Status: l.status},
		{ServerName: "node-2", URL: l.nodes[1].URL(), Status: "Online"},
		{ServerName: "node-3", URL: l.nodes[2].URL(), Status: "Online"},
	}
}

// change evacuates node-1, or restores it, which starts nothing in mode skip.
func (l *rebootLab) change(change api.ClusterMemberStatePost) {
	switch {
	case change.Action == "evacuate":
		l.status = "Evacuated"

		for name, i := range l.instances {
			if i.Location != "node-1" || i.Status != "Running" {
				continue
			}

			if name == "away" {
				i.Location = "node-2"
			} else {
				i.Status, l.ran[name] = "Stopped", true
			}
		}
	case change.Mode == "skip":
		l.status = "Online"
	default:
		l.status = "Online"
		l.startWhatRan()
	}
}

// start starts the instance name. With the controller LINSTOR's pool is there, so Incus starts what ran, and records the app, whose container ends, as stopped.
func (l *rebootLab) start(name string) {
	if name == "app" && (l.refused != "" || l.ends) {
		return
	}

	l.instances[name].Status = "Running"

	if name == "linstor-controller" {
		l.ran["app"] = false
		l.startWhatRan()
	}
}

// startWhatRan starts what Incus has as running on node-1.
func (l *rebootLab) startWhatRan() {
	for name, ran := range l.ran {
		if ran {
			l.instances[name].Status = "Running"
		}
	}
}

// booting is the incusos module with its part from the recorded model and node-1's boot from the lab.
type booting struct {
	incusos.Module

	lab  *rebootLab
	from *model.Cluster
}

func (b booting) Observe(context.Context, *module.Target, *model.Cluster, json.RawMessage) (any, error) {
	b.lab.mu.Lock()
	defer b.lab.mu.Unlock()

	part := *incusos.From(b.from)
	part.Nodes = map[string]incusos.Node{}

	for name, n := range incusos.From(b.from).Nodes {
		if name == "node-1" {
			n.BootID = b.lab.boot
		}

		part.Nodes[name] = n
	}

	return &part, nil
}

// keeping is the module with LINSTOR in sync and what it keeps as the run has it.
type keeping struct {
	linstor.Module

	from *model.Cluster
}

func (k keeping) Observe(_ context.Context, _ *module.Target, _ *model.Cluster, kept json.RawMessage) (any, error) {
	part := *linstor.From(k.from)
	if len(kept) == 0 {
		return &part, nil
	}

	return &part, json.Unmarshal(kept, &part.Kept)
}

// run reboots node-1 as q says, and is the run's id, what it printed and its error. A run that waits on its postconditions is ended there.
func (l *rebootLab) run(t *testing.T, q runtime.Request) (id string, lines []string, err error) {
	t.Helper()

	target := newTarget(t)
	target.ID, target.Addresses, target.Keeper = "env:test:1", map[string]string{}, l.keeper

	for i, n := range l.nodes {
		target.Addresses[l.members()[i].ServerName] = n.Addr()
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	l.kill = cancel

	out := printed(func(p []byte) {
		l.mu.Lock()
		defer l.mu.Unlock()

		line := strings.TrimSuffix(string(p), "\n")
		lines = append(lines, line)

		if strings.HasPrefix(line, "wait postconditions: waiting") {
			l.kill()
		}

		l.printed(line)
	})

	c := on(l.nodes, inSync(t))

	r, err := runtime.Start(runtime.Options{StateDir: l.state, Out: out, Target: target, Modules: []module.Module{booting{lab: l, from: c}, cluster.Module{}, keeping{from: c}}})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	q.Name, q.Yes = "incusos.reboot", true
	q.Intent = incusos.Reboot.With(incusos.RebootArgs{Member: "node-1"})
	err = r.Operate(ctx, q)

	closed := r.Close()
	if closed != nil {
		t.Fatalf("Close: %v", closed)
	}

	return r.ID, lines, err
}

// kept is what module keeps, "" for nothing.
func (l *rebootLab) kept(t *testing.T, name string) string {
	t.Helper()

	docs, err := l.keeper.Load(t.Context(), "env:test:1")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	return string(docs[name])
}

// starts are the instances that were asked to start, in order.
func (l *rebootLab) starts() []string {
	var names []string

	for _, n := range l.nodes {
		for _, r := range n.Requests() {
			name, ok := strings.CutPrefix(r, "PUT /1.0/instances/")
			if ok {
				names = append(names, strings.TrimSuffix(name, "/state?project=default"))
			}
		}
	}

	return names
}

// cutAfter cuts operation id's log right after the line of the step's outcome, as a process killed there leaves it.
func (l *rebootLab) cutAfter(t *testing.T, id, step, outcome string) {
	t.Helper()

	path := filepath.Join(l.state, "operations", id, "log.jsonl")

	log, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the operation's log: %v", err)
	}

	lines := strings.SplitAfter(string(log), "\n")
	at := slices.IndexFunc(lines, func(line string) bool {
		return strings.Contains(line, `"name":"`+step+`","outcome":"`+outcome+`"`)
	})

	if at < 0 {
		t.Fatalf("the log has no step %s %s", step, outcome)
	}

	err = os.WriteFile(path, []byte(strings.Join(lines[:at+1], "")), 0o600)
	if err != nil {
		t.Fatalf("cutting the operation's log: %v", err)
	}
}

// The names of the steps around node-1's reboot.
const (
	noteRan      = "note what runs on node-1"
	startStopped = "start what stopped on node-1"
	noted        = `{"ran":{"node-1":[{"project":"default","name":"app"},{"project":"default","name":"away"},{"project":"default","name":"other"}]}}`
)

func TestAnAppThatFailedInIncussOwnStartIsStarted(t *testing.T) {
	l := newRebootLab(t)

	var before string // what was kept as node-1 was evacuated

	l.printed = func(line string) {
		if line == "step evacuate node-1: done" {
			before = l.kept(t, "linstor")
		}
	}

	_, lines, err := l.run(t, runtime.Request{})
	if err != nil {
		t.Fatalf("the reboot = %v, want it done:\n%s", err, strings.Join(lines, "\n"))
	}

	requireNames(t, "starts", l.starts(), []string{"linstor-controller", "app"})

	if !slices.Contains(lines, "step "+startStopped+": started: default/app, it didn't run") {
		t.Errorf("the reboot doesn't say that it started the app:\n%s", strings.Join(lines, "\n"))
	}

	if before != noted {
		t.Errorf("node-1 was evacuated with %s kept, want %s", before, noted)
	}

	for name, want := range map[string]string{"app": "Running on node-1", "other": "Running on node-1", "away": "Running on node-2", "idle": "Stopped on node-1"} {
		got := l.instances[name].Status + " on " + l.instances[name].Location
		if got != want {
			t.Errorf("%s is %s, want it %s", name, got, want)
		}
	}
}

func TestTheListEndsWithTheReboot(t *testing.T) {
	const poweredOff = `{"stopped":[{"project":"default","name":"idle","last_used":"2026-10-24T08:00:00Z"}]}`

	l := newRebootLab(t)

	// node-2 had the controller in a reboot that was abandoned, and a power-off kept its own list.
	for name, doc := range map[string]string{"linstor": `{"ran":{"node-2":[{"project":"default","name":"idle"}]}}`, "cluster": poweredOff} {
		err := l.keeper.Save(t.Context(), "env:test:1", name, []byte(doc))
		if err != nil {
			t.Fatalf("Save: %v", err)
		}
	}

	var during string

	l.printed = func(line string) {
		if line == "step restore node-1: done" {
			during = l.kept(t, "linstor")
		}
	}

	_, lines, err := l.run(t, runtime.Request{})
	if err != nil {
		t.Fatalf("the reboot = %v, want it done:\n%s", err, strings.Join(lines, "\n"))
	}

	if during != noted {
		t.Errorf("after the restore linstor keeps %s, want %s", during, noted)
	}

	if l.kept(t, "linstor") != "" || l.kept(t, "cluster") != poweredOff {
		t.Errorf("after the reboot linstor keeps %q and cluster %s, want nothing and %s", l.kept(t, "linstor"), l.kept(t, "cluster"), poweredOff)
	}
}

func TestAResumeStillStartsIt(t *testing.T) {
	for name, tc := range map[string]struct {
		refused string
		ends    bool
		why     string
	}{
		"one whose start fails":     {"Failed to run: forkstart", false, "Failed to run: forkstart"},
		"one that ends right after": {"", true, "it was started and stopped again"},
	} {
		t.Run(name, func(t *testing.T) {
			l := newRebootLab(t)
			l.refused, l.ends = tc.refused, tc.ends

			// The app was started after the plan was made, so the check of what ran by the plan passes it over.
			l.instances["app"].Status = "Stopped"
			l.printed = func(line string) {
				if strings.HasPrefix(line, "gate ") && l.status == "Online" && l.boot == "first" {
					l.instances["app"].Status = "Running"
				}
			}

			id, lines, err := l.run(t, runtime.Request{})
			l.printed = func(string) {}

			requireContains(t, err, "step "+startStopped+": default/app: "+tc.why+". Operation "+id+" is unfinished")

			if l.kept(t, "linstor") != noted {
				t.Fatalf("after the failed start linstor keeps %s, want %s:\n%s", l.kept(t, "linstor"), noted, strings.Join(lines, "\n"))
			}

			_, _, err = l.run(t, runtime.Request{Resume: id})
			requireContains(t, err, "step "+startStopped+": default/app: "+tc.why+". Operation "+id+" is unfinished")

			l.refused, l.ends = "", false

			_, lines, err = l.run(t, runtime.Request{Resume: id})
			if err != nil || l.instances["app"].Status != "Running" || l.kept(t, "linstor") != "" {
				t.Fatalf("the resume = %v with the app %s and %q kept, want it done, Running and nothing:\n%s", err, l.instances["app"].Status, l.kept(t, "linstor"), strings.Join(lines, "\n"))
			}
		})
	}
}

func TestARebootThatCantReadWhatRunsEvacuatesNothing(t *testing.T) {
	l := newRebootLab(t)
	l.printed = func(line string) {
		if strings.HasPrefix(line, "gate ") {
			l.hidden = true
		}

		if strings.HasPrefix(line, "step evacuate node-1: ") {
			l.kill()
		}
	}

	id, lines, err := l.run(t, runtime.Request{})
	requireContains(t, err, "step "+noteRan+": what Incus lists in Error on node-1 wasn't read: ")
	requireContains(t, err, "default/app: no connection to node-1")

	if l.status != "Online" || l.kept(t, "linstor") != "" {
		t.Fatalf("node-1 is %s with %q kept, want it Online and nothing:\n%s", l.status, l.kept(t, "linstor"), strings.Join(lines, "\n"))
	}

	l.printed, l.hidden = func(string) {}, false

	_, lines, err = l.run(t, runtime.Request{Resume: id})
	if err != nil {
		t.Fatalf("the resume = %v, want it done:\n%s", err, strings.Join(lines, "\n"))
	}

	requireNames(t, "starts", l.starts(), []string{"linstor-controller", "app"})
}

func TestAKilledRebootStillStartsIt(t *testing.T) {
	for name, tc := range map[string]struct {
		step, outcome string // the last line of the log, of the step after which the cluster stays as it is
		again         bool   // whether the resume notes what runs once more
	}{
		"as it noted":               {noteRan, "started", true},
		"before the evacuation":     {noteRan, "done", true},
		"after the evacuation":      {"evacuate node-1", "done", false},
		"after the restore":         {"restore node-1", "done", false},
		"once the list was removed": {startStopped, "started", false},
		"after the app's start":     {startStopped, "done", false},
	} {
		t.Run(name, func(t *testing.T) {
			l := newRebootLab(t)

			l.printed = func(line string) {
				if line == "step "+tc.step+": done" {
					l.kill()
				}
			}

			id, lines, err := l.run(t, runtime.Request{})
			if err == nil {
				t.Fatalf("the reboot ended as done, want it killed:\n%s", strings.Join(lines, "\n"))
			}

			l.cutAfter(t, id, tc.step, tc.outcome)
			l.printed = func(string) {}

			_, lines, err = l.run(t, runtime.Request{Resume: id})
			if err != nil || l.kept(t, "linstor") != "" {
				t.Fatalf("the resume = %v with %q kept, want it done and nothing:\n%s", err, l.kept(t, "linstor"), strings.Join(lines, "\n"))
			}

			requireNames(t, "starts", l.starts(), []string{"linstor-controller", "app"})

			if slices.Contains(lines, "step "+noteRan+": done") != tc.again {
				t.Errorf("the resume noted what runs: %t, want %t:\n%s", !tc.again, tc.again, strings.Join(lines, "\n"))
			}
		})
	}
}

// continued is a person who goes on at once.
type continued struct{}

func (continued) Pause() error             { return nil }
func (continued) Continued() (bool, error) { return true, nil }
func (continued) Unpause() error           { return nil }

// Who carries the reboot out does both steps, so Virga keeps no list that nothing would remove.
func TestACarriedRebootKeepsNoList(t *testing.T) {
	l := newRebootLab(t)

	_, lines, err := l.run(t, runtime.Request{By: runtime.ByHand{Env: continued{}}})
	if err != nil || l.kept(t, "linstor") != "" {
		t.Fatalf("the reboot = %v with %s kept, want it done and nothing:\n%s", err, l.kept(t, "linstor"), strings.Join(lines, "\n"))
	}

	at := -1

	for _, step := range []string{"note the instances that run on node-1 beside default/linstor-controller", "evacuate node-1 ", "restore node-1 ", "start through Incus each instance that ran on node-1 before its evacuation"} {
		before := at

		at = slices.IndexFunc(lines, func(line string) bool {
			_, text, _ := strings.Cut(line, ". ")

			return strings.HasPrefix(text, step)
		})

		if at <= before {
			t.Errorf("the runbook has %q in line %d, want it after line %d:\n%s", step, at, before, strings.Join(lines, "\n"))
		}
	}
}
