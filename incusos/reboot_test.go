package incusos_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
)

// booted is when the nodes of the reboot tests booted, as the plan's model has it.
var booted = time.Date(2026, 12, 22, 8, 0, 0, 0, time.UTC)

// rebootPlan is the plan of member's reboot built from c, with the modules incusos and cluster, after an earlier run began the steps began.
func rebootPlan(c *model.Cluster, member string, began ...string) *plan.Plan {
	p := plan.New([]module.Module{incusos.Module{}, cluster.Module{}})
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

	requireNames(t, "gates", checkNames(p.Gates()), []string{"node-2 is a member and answers", "every member but node-2 is online", "no node runs incus-linstor", "the instances on node-2 were read"})
	requireNames(t, "entries", entryKinds(p), []string{
		"wait every member but node-2 is online",
		"step evacuate node-2",
		"step reboot node-2",
		"wait node-2 is ready and back in the cluster",
		"step restore node-2",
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

		if deadline != 15*time.Minute {
			t.Fatalf("the %s %s has the deadline %s, want 15m", e.Kind(), e.Name(), deadline)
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

	unread := withNode(recorded(t, "clustered.json"), "node-2", func(n *incusos.Node) { n.Unread = "connection refused" })
	requireFails(t, gateOf(t, rebootPlan(c, "node-2"), "node-2 is a member and answers")(unread), "node-2")

	err := gateOf(t, rebootPlan(c, "node-2", "reboot node-2"), "node-2 is a member and answers")(unread)
	if err != nil {
		t.Fatalf("with node-2 unread once its reboot began, the gate: %v, want it to hold", err)
	}

	linstor := recorded(t, "clustered.json")
	for _, node := range []string{"node-1", "node-3"} {
		withNode(linstor, node, func(n *incusos.Node) { n.Applications["incus-linstor"] = incusos.Application{Version: "1.0"} })
	}

	err = gateOf(t, rebootPlan(c, "node-2"), "no node runs incus-linstor")(linstor)
	requireFails(t, err, "node-1, node-3 run incus-linstor")
	requireFails(t, err, "linstor module")
}

func TestRebooted(t *testing.T) {
	planned := withNode(recorded(t, "clustered.json"), "node-2", func(n *incusos.Node) { n.Booted = booted })
	done := stepOf(t, rebootPlan(planned, "node-2"), "reboot node-2").Done

	cases := []struct {
		booted time.Time
		spread time.Duration
		done   bool
	}{
		{booted, time.Second, false},
		{booted.Add(time.Second), time.Second, false},
		{booted.Add(35 * time.Second), time.Second, true},
		{booted.Add(35 * time.Second), 40 * time.Second, false},
		{booted.Add(2 * time.Minute), 2 * time.Second, true},
	}

	for _, tc := range cases {
		err := done(withNode(recorded(t, "clustered.json"), "node-2", func(n *incusos.Node) { n.Booted, n.BootSpread = tc.booted, tc.spread }))
		if (err == nil) != tc.done {
			t.Fatalf("with node-2 booted at %s at the latest and %s earlier at the earliest the step's Done = %v, want it done %t", tc.booted, tc.spread, err, tc.done)
		}
	}

	unread := withNode(recorded(t, "clustered.json"), "node-2", func(n *incusos.Node) {
		n.Booted, n.Unread = booted.Add(2*time.Minute), "connection refused"
	})
	requireFails(t, done(unread), "node-2")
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

// memberStates are the actions of the member state changes the fakes saw for node-2.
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

			actions = append(actions, post.Action)
		}
	}

	return actions
}

func TestRebootSteps(t *testing.T) {
	nodes := fake.NewCluster(t, 3)
	c := recorded(t, "clustered.json")

	for i, n := range nodes {
		name := fmt.Sprintf("node-%d", i+1)
		c.Nodes[name] = model.Node{Address: n.Addr()}
		n.Handle("/1.0", incusRoot(name))
		n.Operation("/1.0/cluster/members/node-2/state", nil)
	}

	answerRoot(nodes[1])
	nodes[1].HandleFunc("/os/1.0/system/:reboot", func(*http.Request) (int, any) { return http.StatusOK, nil })

	a, _ := action(newTarget(t, true))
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
			<-r.Context().Done()

			return http.StatusOK, nil
		})
	}

	// Bounded, so a wait that outlasts the deadline fails the test rather than hanging it.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	start := time.Now()

	err = stepOf(t, p, "restore node-2").Do(ctx, a)
	if err == nil || plan.IsFinal(err) || time.Since(start) > 5*time.Second {
		t.Fatalf("a restore whose operation doesn't end = %v after %s, want an error that isn't final within the deadline", err, time.Since(start))
	}

	// A member that just booted is offline to the others until a heartbeat reaches it, and Incus answers 503.
	incusos.ShortenMemberRetry(t, time.Millisecond)

	for _, n := range nodes {
		n.HandleFunc("/1.0/cluster/members/node-2/state", func(*http.Request) (int, any) {
			n.Operation("/1.0/cluster/members/node-2/state", nil)

			return http.StatusServiceUnavailable, `Cluster member "node-2" is offline`
		})
	}

	err = stepOf(t, p, "restore node-2").Do(t.Context(), a)
	if err != nil {
		t.Fatalf("a restore Incus answers 503 first = %v, want it asked again and done", err)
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
