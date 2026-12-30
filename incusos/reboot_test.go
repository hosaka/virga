package incusos_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/test/hooked"
)

// booted is when the nodes of the reboot tests booted, as the plan's model has it.
var booted = time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)

// rebootPlan is the plan of member's reboot built from c, with the modules incusos and cluster, after an earlier run began the steps began.
func rebootPlan(c *model.Cluster, member string, began ...string) *plan.Plan {
	p := plan.New([]module.Module{incusos.Module{}, cluster.Module{}})
	p.SetResumed(len(began) > 0)
	p.SetBegan(began)
	incusos.Reboot.With(incusos.RebootArgs{Member: member}).Plan(p, c)

	return p
}

// withNode is c with change applied to what its incusos part has of node.
func withNode(c *model.Cluster, node string, change func(n *incusos.Node)) *model.Cluster {
	n := incusos.From(c).Nodes[node]
	change(&n)
	incusos.From(c).Nodes[node] = n

	return c
}

// withStatus is c with member's status.
func withStatus(c *model.Cluster, member string, status model.MemberStatus) *model.Cluster {
	m := c.Members[member]
	m.Status = status
	c.Members[member] = m

	return c
}

func checkNames(checks []model.NamedCheck) []string {
	var names []string
	for _, c := range checks {
		names = append(names, c.Name)
	}

	return names
}

// entryKinds are p's entries, each as its kind and its name.
func entryKinds(p *plan.Plan) []string {
	var names []string
	for _, e := range p.Entries() {
		names = append(names, e.Kind()+" "+e.Name())
	}

	return names
}

// requireNames fails the test unless the names of what are want.
func requireNames(t *testing.T, what string, got, want []string) {
	t.Helper()

	if !slices.Equal(got, want) {
		t.Fatalf("the %s are\n%q\nwant\n%q", what, got, want)
	}
}

// gateOf is the check of p's gate name.
func gateOf(t *testing.T, p *plan.Plan, name string) model.Check {
	t.Helper()

	for _, g := range p.Gates() {
		if g.Name == name {
			return g.Check
		}
	}

	t.Fatalf("the plan has no gate %s, it has %v", name, checkNames(p.Gates()))

	return nil
}

func TestRebootPlan(t *testing.T) {
	c := recorded(t, "clustered.json")
	p := rebootPlan(c, "node-2")

	requireNames(t, "gates", checkNames(p.Gates()), []string{"node-2 is a member and answers", "node-2 is online or evacuated", "every member but node-2 is online", "no node runs incus-linstor", "the instances on node-2 were read"})
	requireNames(t, "entries", entryKinds(p), []string{
		"wait every member but node-2 is online",
		"step evacuate node-2",
		"wait every member but node-2 is still up",
		"step reboot node-2",
		"wait node-2 is ready and back in the cluster",
		"wait node-2 and the others reach each other",
		"step restore node-2",
		"wait every member reaches the others",
	})
	requireNames(t, "postconditions", checkNames(p.Posts()), []string{"node-2 is online", "what ran on node-2 runs again"})
	requireGatesHold(t, p, c)

	for _, e := range p.Entries() {
		var deadline time.Duration
		if e.Step != nil {
			deadline = e.Step.Deadline
		} else {
			deadline = e.Wait.Deadline
		}

		want := 15 * time.Minute
		if e.Name() == "every member reaches the others" {
			want = plan.PeersWait().Deadline
		}

		if deadline != want {
			t.Fatalf("the %s %s has the deadline %s, want %s", e.Kind(), e.Name(), deadline, want)
		}
	}

	says := map[string]string{
		"evacuate node-2": "evacuate node-2 through Incus, POST /1.0/cluster/members/node-2/state with action evacuate, each instance moving or stopping as its cluster.evacuate says",
		"reboot node-2":   "reboot node-2 with POST /1.0/system/:reboot on its IncusOS API, done once it has booted again",
		"restore node-2":  "restore node-2 through Incus, action restore, which brings back what the evacuation moved or stopped",
	}

	for step, want := range says {
		got := stepOf(t, p, step).Say
		if got != want {
			t.Fatalf("the step %s says %q, want %q", step, got, want)
		}
	}

	err := p.Validate()
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestRebootGates(t *testing.T) {
	c := recorded(t, "clustered.json")

	requireFails(t, gateOf(t, rebootPlan(c, "node-9"), "node-9 is a member and answers")(c), "node-9 isn't a member of the cluster")

	offline := withStatus(recorded(t, "clustered.json"), "node-3", model.Offline)
	requireFails(t, gateOf(t, rebootPlan(c, "node-2"), "every member but node-2 is online")(offline), "node-3")

	gate := gateOf(t, rebootPlan(c, "node-2"), "every member but node-2 is online")

	// Incus can list a member Online that is gone or still booting.
	gone := withNode(recorded(t, "clustered.json"), "node-3", func(n *incusos.Node) { n.Unread = "no route" })
	requireFails(t, gate(gone), "node-3 doesn't answer: no route")

	booting := withNode(recorded(t, "clustered.json"), "node-3", func(n *incusos.Node) { n.Ready = false })
	requireFails(t, gate(booting), "node-3 isn't ready yet")

	both := withStatus(withNode(recorded(t, "clustered.json"), "node-3", func(n *incusos.Node) { n.Unread = "no route" }), "node-3", model.Offline)
	err := gate(both)
	requireFails(t, err, "node-3 is Offline")

	if strings.Count(err.Error(), "node-3") != 1 {
		t.Fatalf("with node-3 Offline and unread the gate says %v, want node-3 named once", err)
	}

	unread := withNode(recorded(t, "clustered.json"), "node-2", func(n *incusos.Node) { n.Unread = "connection refused" })
	requireFails(t, gateOf(t, rebootPlan(c, "node-2"), "node-2 is a member and answers")(unread), "node-2")

	err = gateOf(t, rebootPlan(c, "node-2", "reboot node-2"), "node-2 is a member and answers")(unread)
	if err != nil {
		t.Fatalf("with node-2 unread once its reboot began, the gate: %v, want it to hold", err)
	}

	for _, tc := range []struct {
		status model.MemberStatus
		began  []string
		holds  bool
	}{
		{model.Offline, nil, false},
		{model.Offline, []string{"evacuate node-2"}, false},
		{model.Offline, []string{"evacuate node-2", "reboot node-2"}, true},
		{model.Evacuating, nil, false},
		{model.Evacuating, []string{"evacuate node-2"}, true},
		{model.Restoring, nil, false},
		{model.Restoring, []string{"evacuate node-2", "reboot node-2"}, true},
	} {
		live := withStatus(recorded(t, "clustered.json"), "node-2", tc.status)
		err := gateOf(t, rebootPlan(c, "node-2", tc.began...), "node-2 is online or evacuated")(live)

		if tc.holds {
			requireHolds(t, fmt.Sprintf("with node-2 %s once an earlier run began %q, its status's gate", tc.status, tc.began), err)
		} else {
			requireFails(t, err, fmt.Sprintf("node-2 is %s", tc.status))
		}
	}

	linstor := recorded(t, "clustered.json")
	for _, node := range []string{"node-1", "node-3"} {
		withNode(linstor, node, func(n *incusos.Node) { n.Applications["incus-linstor"] = incusos.Application{Version: "1.0"} })
	}

	err = gateOf(t, rebootPlan(c, "node-2"), "no node runs incus-linstor")(linstor)
	requireFails(t, err, "node-1, node-3 run incus-linstor")
	requireFails(t, err, "linstor module")
}

func TestRebootWaitsForTheOtherMembers(t *testing.T) {
	planned := withNode(recorded(t, "clustered.json"), "node-2", func(n *incusos.Node) { n.Booted, n.BootID = booted, "aaaa" })
	p := rebootPlan(planned, "node-2")

	// live is the cluster with node-3 Online and as change leaves its node, and node-2 in boot.
	live := func(boot string, change func(n *incusos.Node)) *model.Cluster {
		c := withNode(recorded(t, "clustered.json"), "node-2", func(n *incusos.Node) { n.Booted, n.BootID = booted, boot })

		return withNode(c, "node-3", change)
	}

	for _, name := range []string{"every member but node-2 is online", "every member but node-2 is still up"} {
		wait := waitOf(t, p, name)
		requireHolds(t, "with every member up, the wait "+name, wait.Check(live("aaaa", func(*incusos.Node) {})))

		for says, change := range map[string]func(n *incusos.Node){
			"node-3 doesn't answer: no route": func(n *incusos.Node) { n.Unread = "no route" },
			"node-3 isn't ready yet":          func(n *incusos.Node) { n.Ready = false },
		} {
			requireFails(t, wait.Check(live("aaaa", change)), says)
			requireHolds(t, "once node-2 has booted again, the wait "+name, wait.Check(live("bbbb", change)))
		}
	}
}

func TestRebooted(t *testing.T) {
	// Without a boot id, the check reads when node-2 booted.
	planned := withNode(recorded(t, "clustered.json"), "node-2", func(n *incusos.Node) { n.Booted, n.BootID = booted, "" })
	done := stepOf(t, rebootPlan(planned, "node-2"), "reboot node-2").Done

	cases := []struct {
		booted time.Time
		spread int64
		done   bool
	}{
		{booted, 1, false},
		{booted.Add(time.Second), 1, false},
		{booted.Add(35 * time.Second), 1, true},
		{booted.Add(35 * time.Second), 40, false},
		{booted.Add(2 * time.Minute), 2, true},
	}

	for _, tc := range cases {
		err := done(withNode(recorded(t, "clustered.json"), "node-2", func(n *incusos.Node) { n.Booted, n.BootSpread, n.BootID = tc.booted, tc.spread, "" }))
		if (err == nil) != tc.done {
			t.Fatalf("with node-2 booted at %s at the latest and %ds earlier at the earliest the step's Done = %v, want it done %t", tc.booted, tc.spread, err, tc.done)
		}
	}

	unread := withNode(recorded(t, "clustered.json"), "node-2", func(n *incusos.Node) {
		n.Booted, n.Unread = booted.Add(2*time.Minute), "connection refused"
	})
	requireFails(t, done(unread), "node-2")
}

func TestRebootedWithAClockThatSteps(t *testing.T) {
	cases := []struct {
		planned, live string
		booted        time.Time
		done          bool
	}{
		{"aaaa", "aaaa", booted.Add(time.Hour), false},
		{"aaaa", "bbbb", booted.Add(-time.Hour), true},
		{"", "bbbb", booted.Add(time.Hour), true},
		{"", "bbbb", booted.Add(-time.Hour), false},
		{"aaaa", "", booted.Add(time.Hour), true},
		{"aaaa", "", booted.Add(-time.Hour), false},
	}

	for _, tc := range cases {
		planned := withNode(recorded(t, "clustered.json"), "node-2", func(n *incusos.Node) { n.Booted, n.BootID = booted, tc.planned })
		live := withNode(recorded(t, "clustered.json"), "node-2", func(n *incusos.Node) { n.Booted, n.BootSpread, n.BootID = tc.booted, 1, tc.live })

		err := stepOf(t, rebootPlan(planned, "node-2"), "reboot node-2").Done(live)
		if (err == nil) != tc.done {
			t.Fatalf("with node-2 in boot %q since %s, planned in boot %q since %s, the step's Done = %v, want it done %t", tc.live, tc.booted, tc.planned, booted, err, tc.done)
		}
	}
}

func TestReadmissionIsNoRestore(t *testing.T) {
	c := recorded(t, "clustered.json")
	step := incusos.ReadmitStep(c, "node-2")
	back := rebootedOnto(recorded(t, "clustered.json"), "B", "node-2")

	requireHolds(t, "with node-2 Online after its reboot, the readmission's Done", step.Done(back))
	requireHolds(t, "without a readmission, the restore's Done", stepOf(t, rebootPlan(c, "node-2"), "restore node-2").Done(back))
	requireFails(t, step.Done(c), "node-2 hasn't booted again")
	requireFails(t, step.Done(withStatus(back, "node-2", model.Evacuated)), "node-2 is Evacuated, not Online")

	// A hook can leave the readmission out of a resume.
	if stepOf(t, rebootPlan(c, "node-2", "readmit node-2"), "restore node-2").Done != nil {
		t.Fatal("once an earlier run readmitted node-2 the restore has a Done, which holds before it ran, want none")
	}
}

func TestRebootOfAnEvacuatedMember(t *testing.T) {
	c := withStatus(recorded(t, "clustered.json"), "node-2", model.Evacuated)
	p := rebootPlan(c, "node-2")

	requireGatesHold(t, p, c)

	err := stepOf(t, p, "evacuate node-2").Done(c)
	if err != nil {
		t.Fatalf("with node-2 Evacuated the step evacuate node-2: %v, want it done", err)
	}
}

// incusRoot is what a member's Incus answers on GET /1.0.
func incusRoot(name string) api.Server {
	s := api.Server{}
	s.APIExtensions = []string{"clustering", "clustering_evacuation"}
	s.Auth = "trusted"
	s.Environment.ServerClustered = true
	s.Environment.ServerName = name

	return s
}

// memberStates are the member state changes the fakes saw for node-2, each as its action and, with one, its mode.
func memberStates(t *testing.T, nodes []*fake.Node) []string {
	t.Helper()

	var actions []string

	for _, n := range nodes {
		for _, body := range n.Bodies("/1.0/cluster/members/node-2/state") {
			var post api.ClusterMemberStatePost

			err := json.Unmarshal([]byte(body), &post)
			if err != nil {
				t.Fatalf("the body %q: %v", body, err)
			}

			actions = append(actions, strings.TrimSpace(post.Action+" "+post.Mode))
		}
	}

	return actions
}

// rebootable is the recorded cluster with fakes for its members, each of which changes node-2's state at once.
func rebootable(t *testing.T) ([]*fake.Node, *model.Cluster) {
	t.Helper()

	nodes := fake.NewCluster(t, 3)
	c := recorded(t, "clustered.json")

	for i, n := range nodes {
		name := fmt.Sprintf("node-%d", i+1)
		c.Nodes[name] = model.Node{Address: n.Addr()}
		n.Handle("/1.0", incusRoot(name))
		n.Operation("/1.0/cluster/members/node-2/state", nil)
	}

	return nodes, c
}

func TestRebootSteps(t *testing.T) {
	nodes, c := rebootable(t)

	answerRoot(nodes[1])
	nodes[1].HandleFunc("/os/1.0/system/:reboot", func(*http.Request) (int, any) { return http.StatusOK, nil })

	a, did := action(newTarget(t, true))
	p := rebootPlan(c, "node-2")

	for _, step := range []string{"evacuate node-2", "reboot node-2", "restore node-2"} {
		err := stepOf(t, p, step).Do(t.Context(), a)
		if err != nil {
			t.Fatalf("the step %s: %v", step, err)
		}
	}

	requireNames(t, "member state changes", memberStates(t, nodes), []string{"evacuate", "restore"})

	waited := slices.ContainsFunc(requestsOf(nodes), func(r string) bool { return strings.HasPrefix(r, "GET /1.0/operations/state/wait") })
	if !waited || !slices.Contains(nodes[1].Requests(), "POST /os/1.0/system/:reboot") {
		t.Fatalf("the fakes saw %v, want each state change waited for and node-2's IncusOS asked to reboot", requestsOf(nodes))
	}

	for _, n := range nodes {
		n.FailedOperation("/1.0/cluster/members/node-2/state", "an instance didn't move")
	}

	err := stepOf(t, p, "evacuate node-2").Do(t.Context(), a)
	if !plan.IsFinal(err) || !strings.Contains(err.Error(), "an instance didn't move") {
		t.Fatalf("an evacuation whose operation failed = %v, want the failure, final", err)
	}

	incusos.ShortenReboot(t, 200*time.Millisecond)

	for _, n := range nodes {
		n.Operation("/1.0/cluster/members/node-2/state", nil)
		n.HandleFunc("/1.0/operations/state/wait", func(r *http.Request) (int, any) {
			n.Operation("/1.0/cluster/members/node-2/state", nil) // the next wait finds it ended
			<-r.Context().Done()

			return http.StatusOK, nil
		})
	}

	// Bounded, so a wait that never ends fails the test rather than hanging it.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	err = stepOf(t, p, "restore node-2").Do(ctx, a)
	if err != nil || !did.saidContains("the restore of node-2 still runs") {
		t.Fatalf("a restore whose operation outlasts the deadline = %v, and it said %q, want it waited for and said to run", err, did.said)
	}

	incusos.ShortenMemberRetry(t, time.Millisecond)

	// What Incus answers for a member that just booted: 503 until a heartbeat reaches it, then 500 until the member asked listens to its events.
	for _, first := range []struct {
		status int
		text   string
	}{
		{http.StatusServiceUnavailable, `Cluster member "node-2" is offline`},
		{http.StatusInternalServerError, "Target cluster member is unavailable"},
	} {
		for _, n := range nodes {
			n.HandleFunc("/1.0/cluster/members/node-2/state", func(*http.Request) (int, any) {
				n.Operation("/1.0/cluster/members/node-2/state", nil)

				return first.status, first.text
			})
		}

		err = stepOf(t, p, "restore node-2").Do(t.Context(), a)
		if err != nil {
			t.Fatalf("a restore Incus answers %d %s first = %v, want it asked again and done", first.status, first.text, err)
		}
	}

	for _, n := range nodes {
		n.HandleFunc("/1.0/cluster/members/node-2/state", func(*http.Request) (int, any) {
			n.Operation("/1.0/cluster/members/node-2/state", nil)

			return http.StatusInternalServerError, "the member has no such state"
		})
	}

	err = stepOf(t, p, "restore node-2").Do(t.Context(), a)
	if !plan.IsFinal(err) || !strings.Contains(err.Error(), "the member has no such state") {
		t.Fatalf("a restore Incus answers another 500 = %v, want that failure, final and not asked again", err)
	}
}

func TestEvacuationMode(t *testing.T) {
	const (
		why  = "node-1's satellite is VERSION_MISMATCH"
		says = "every instance on node-2 stops where it is: " + why
	)

	planned, newest := recorded(t, "clustered.json"), recorded(t, "clustered.json")

	for name, tc := range map[string]struct {
		stops   *model.Cluster // the one model on which node-2 has to stop its instances
		earlier *model.Cluster // the run's newest model
		sent    string
		said    []string
	}{
		"the newest model says stop":              {newest, newest, "evacuate stop", []string{says}},
		"the plan's says so and the newest not":   {planned, newest, "evacuate", nil},
		"the plan's says so and there's no other": {planned, nil, "evacuate stop", []string{says}},
	} {
		t.Run(name, func(t *testing.T) {
			nodes, c := rebootable(t)
			planned.Nodes, newest.Nodes = c.Nodes, c.Nodes

			mode := func(c *model.Cluster, member string) (string, string) {
				if c != tc.stops || member != "node-2" {
					return "", ""
				}

				return "stop", why
			}

			p := plan.New([]module.Module{incusos.Module{}, cluster.Module{}, hooked.Module{Label: "a"}, hooked.Module{Label: "b", Mode: mode}})
			incusos.Reboot.With(incusos.RebootArgs{Member: "node-2"}).Plan(p, planned)

			// A runbook is printed from the plan's model.
			runbook := stepOf(t, p, "evacuate node-2").Say
			if strings.HasSuffix(runbook, "with action evacuate and mode stop, which stops every instance on it where it is: "+why) != (tc.stops == planned) {
				t.Errorf("the step says %q, want mode stop in it: %t", runbook, tc.stops == planned)
			}

			a, did := action(newTarget(t, true))
			a.Target.Earlier = tc.earlier

			requireHolds(t, "the step", stepOf(t, p, "evacuate node-2").Do(t.Context(), a))
			requireNames(t, "member state changes", memberStates(t, nodes), []string{tc.sent})
			requireNames(t, "lines said", did.said, tc.said)
		})
	}
}

func TestEvacuationOutlastsTheDeadline(t *testing.T) {
	incusos.ShortenReboot(t, 200*time.Millisecond)
	incusos.ShortenMemberRetry(t, 20*time.Millisecond)

	nodes, c := rebootable(t)
	ends := time.Now().Add(700 * time.Millisecond)

	// Incus answers a wait that is over before its operation with the operation as it is.
	state := func(*http.Request) (int, any) {
		if time.Now().Before(ends) {
			return http.StatusOK, api.Operation{ID: "state", Status: api.Running.String(), StatusCode: api.Running}
		}

		return http.StatusOK, api.Operation{ID: "state", Status: api.Success.String(), StatusCode: api.Success}
	}

	for _, n := range nodes {
		n.HandleFunc("/1.0/operations/state", state)
		n.HandleFunc("/1.0/operations/state/wait", state)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	a, did := action(newTarget(t, true))

	err := stepOf(t, rebootPlan(c, "node-2"), "evacuate node-2").Do(ctx, a)
	if err != nil || time.Now().Before(ends) || !did.saidContains("the evacuation of node-2 still runs") {
		t.Fatalf("an evacuation that outlasts the deadline = %v, and it said %q, want it waited for and said to run", err, did.said)
	}

	// Without an answer the evacuation may still run, which Done tells.
	stops := func(*http.Request) (int, any) {
		go nodes[0].Stop()

		return http.StatusOK, api.Operation{ID: "state", Status: api.Running.String(), StatusCode: api.Running}
	}

	nodes[0].HandleFunc("/1.0/operations/state", stops)
	nodes[0].HandleFunc("/1.0/operations/state/wait", stops)

	err = stepOf(t, rebootPlan(c, "node-2"), "evacuate node-2").Do(ctx, a)
	if err == nil || plan.IsFinal(err) || ctx.Err() != nil {
		t.Fatalf("an evacuation whose Incus goes away = %v, want an error that isn't final", err)
	}
}

func TestEvacuateWaitsForAnEvacuationUnderWay(t *testing.T) {
	const unread = "" // answered 500

	incusos.ShortenReboot(t, 200*time.Millisecond)
	incusos.ShortenMemberRetry(t, time.Millisecond)

	cases := []struct {
		name     string
		statuses []model.MemberStatus // of node-2 at each read, the last at every read after
		ok       bool
		final    bool
		says     string
	}{
		{name: "it ends", statuses: []model.MemberStatus{model.Evacuating, model.Evacuating, model.Evacuated}, ok: true},
		{name: "a read fails", statuses: []model.MemberStatus{model.Evacuating, unread, model.Evacuated}, ok: true},
		{name: "it fails", statuses: []model.MemberStatus{model.Evacuating, model.Online}, final: true, says: "the evacuation that was under way ended with the member Online"},
		{name: "every read fails", statuses: []model.MemberStatus{model.Evacuating, unread}, says: "no status"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			nodes, c := rebootable(t)

			var reads atomic.Int32

			// The cluster's API is node-1's, the first member online.
			nodes[0].HandleFunc("/1.0/cluster/members/node-2", func(*http.Request) (int, any) {
				status := tc.statuses[min(int(reads.Add(1)), len(tc.statuses))-1]
				if status == unread {
					return http.StatusInternalServerError, "no status"
				}

				return http.StatusOK, api.ClusterMember{ServerName: "node-2", Status: string(status)}
			})

			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()

			a, did := action(newTarget(t, true))

			err := stepOf(t, rebootPlan(c, "node-2"), "evacuate node-2").Do(ctx, a)
			if tc.ok {
				requireHolds(t, "the step", err)
			} else {
				requireFails(t, err, tc.says)
			}

			if plan.IsFinal(err) != tc.final {
				t.Fatalf("the step's error %v is final %t, want %t", err, plan.IsFinal(err), tc.final)
			}

			if !slices.Equal(did.said, []string{"node-2 is evacuating already, waiting for it"}) || len(memberStates(t, nodes)) > 0 {
				t.Fatalf("the step said %q and asked for %q, want it to say that it waits and to ask for nothing", did.said, memberStates(t, nodes))
			}
		})
	}
}

func TestEvacuationUnderWayOutlastsTheDeadline(t *testing.T) {
	incusos.ShortenReboot(t, 200*time.Millisecond)
	incusos.ShortenMemberRetry(t, 20*time.Millisecond)

	nodes, c := rebootable(t)
	ends := time.Now().Add(700 * time.Millisecond)

	// Incus shows a member that died while it evacuated as Evacuating, never as Offline.
	nodes[0].HandleFunc("/1.0/cluster/members/node-2", func(*http.Request) (int, any) {
		status := model.Evacuating
		if time.Now().After(ends) {
			status = model.Evacuated
		}

		return http.StatusOK, api.ClusterMember{ServerName: "node-2", Status: string(status)}
	})

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	a, did := action(newTarget(t, true))

	requireHolds(t, "the step", stepOf(t, rebootPlan(c, "node-2"), "evacuate node-2").Do(ctx, a))

	still := slices.DeleteFunc(slices.Clone(did.said), func(line string) bool { return line != "node-2 still evacuates" })
	if len(still) < 2 || len(still) > 3 {
		t.Fatalf("the step said %q, want it to say after each deadline that node-2 still evacuates", did.said)
	}
}

// requestsOf are the requests every fake saw.
func requestsOf(nodes []*fake.Node) []string {
	var seen []string
	for _, n := range nodes {
		seen = append(seen, n.Requests()...)
	}

	return seen
}

func TestTheLastWaitSaysThatTheWorkIsDone(t *testing.T) {
	for want, p := range map[string]*plan.Plan{
		"node-2 has rebooted and is restored. Only this wait is left": rebootPlan(updatable(t), "node-2"),
		"every member runs B. Only this wait is left":                 updatePlan(stagedOnAll(updatable(t), "B"), incusos.UpdateArgs{}, nil),
	} {
		w := waitOf(t, p, "every member reaches the others")
		if w.OnFailure == nil {
			t.Errorf("the last wait says nothing when it fails, want %q", want)

			continue
		}

		got := w.OnFailure(errors.New("node-1 to node-3: no route"))
		if got != want {
			t.Errorf("the last wait says %q when it fails, want %q", got, want)
		}
	}
}

func TestTheFirstWaitOfAResumedRebootNamesAWayOnByItsReport(t *testing.T) {
	first := waitOf(t, rebootPlan(updatable(t), "node-2", "evacuate node-2"), "every member but node-2 is online")

	offline := func() *model.Cluster { return withStatus(updatable(t), "node-3", model.Offline) }

	for what, tc := range map[string]struct {
		report error
		want   string // "" for no text
	}{
		"node-2 listed Evacuated": {first.Check(withStatus(offline(), "node-2", model.Evacuated)), "node-2 is still Evacuated. Once"},
		"an unread list":          {first.Check(listless(updatable(t))), "node-2 may still be Evacuated. Once"},
		"node-2 listed Online":    {first.Check(offline()), ""},
		"no observation in time":  {errors.New("no observation finished within 15m0s"), ""},
	} {
		got := first.OnFailure(tc.report)
		if tc.want == "" && got != "" || !strings.Contains(got, tc.want) {
			t.Errorf("with %s the wait's failure says %q, want %q", what, got, tc.want)
		}
	}
}

func TestAResumeOffersTheRestoreByHand(t *testing.T) {
	const (
		see  = "See to what the report names and resume the operation"
		hand = "incus cluster restore <remote>:node-2 brings back what can't wait"
	)

	for name, tc := range map[string]struct {
		began    string
		finished bool
		want     func(condition string) string
	}{
		"after a readmission": {"readmit node-2", true, func(condition string) string { return see + ", which restores node-2. " + condition + hand }},
		// A resume passes over a restore that left node-2 Online, whether or not everything on it came back.
		"after a restore that didn't finish": {"restore node-2", false, func(condition string) string { return see + ". " + condition + hand }},
		"after a restore that finished":      {"restore node-2", true, func(string) string { return "" }},
	} {
		t.Run(name, func(t *testing.T) {
			p := rebootPlan(updatable(t), "node-2", "evacuate node-2", "reboot node-2", tc.began)
			p.SetFinished(map[string]bool{tc.began: tc.finished})

			for wait, condition := range map[string]string{
				"node-2 is ready and back in the cluster": "Once its Incus answers, ",
				"node-2 and the others reach each other":  "Through a member that reaches it, ",
			} {
				got := waitOf(t, p, wait).OnFailure(errors.New("node-2 isn't ready yet"))
				if got != tc.want(condition) {
					t.Errorf("the wait %s says %q, want %q", wait, got, tc.want(condition))
				}
			}
		})
	}
}
