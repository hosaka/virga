package cluster_test

import (
	"context"
	"reflect"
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
	"hosaka.cc/virga/test/hooked"
)

// powerOffPlan is the plan of a power-off built from c, after an earlier run began the steps began.
func powerOffPlan(c *model.Cluster, began ...string) *plan.Plan {
	p := plan.New([]module.Module{incusos.Module{}, cluster.Module{}})
	p.SetBegan(began)
	cluster.PowerOff.With(cluster.PowerOffArgs{}).Plan(p, c)

	return p
}

// app is the instance default/<name> on node-1, last used at t0.
func app(name, status, priority string) cluster.Instance {
	return cluster.Instance{Project: "default", Name: name, Type: "container", Member: "node-1", Status: status, StopPriority: priority, LastUsed: t0}
}

// poweredOn is three formed nodes, node-2 the database leader, with the apps a (stop priority 10), b (0) and c ("x") running and d stopped.
func poweredOn() *model.Cluster {
	c := formed(nodes(3), "node-1", "node-2", "node-3")

	leader := c.Members["node-2"]
	leader.Roles = []string{"database-leader"}
	c.Members["node-2"] = leader

	b := app("b", "Running", "0")
	b.HostShutdownTimeout = "90"

	return withInstances(c, app("a", "Running", "10"), b, app("c", "Running", "x"), app("d", "Stopped", ""))
}

// memberAs is c with member's status and whether something answers at its address.
func memberAs(c *model.Cluster, member string, status model.MemberStatus, answers bool) *model.Cluster {
	m := c.Members[member]
	m.Status, m.Message = status, "no heartbeat"
	c.Members[member] = m

	n := cluster.From(c).Nodes[member]
	n.Answers = answers
	cluster.From(c).Nodes[member] = n

	return c
}

func TestPowerOffPlan(t *testing.T) {
	c := poweredOn()
	p := powerOffPlan(c)

	requireNames(t, "gates", namesOf(p.Gates()), []string{"a cluster to power off", "every member is online", "the cluster's instances were read"})
	requireHold(t, p.Gates(), c)
	requireNames(t, "entries", entryNames(p), []string{
		"note the running apps",
		"stop the apps of priority 10", "stop the apps of priority 0",
		"power off node-1", "power off node-3", "power off node-2",
		"nothing answers at any member's address",
	})
	requireNames(t, "postconditions", namesOf(p.Posts()), []string{"no member answers"})

	for step, want := range map[string]time.Duration{"stop the apps of priority 10": 90 * time.Second, "stop the apps of priority 0": 150 * time.Second, "power off node-1": 15 * time.Minute} {
		got := stepOf(t, p, step).Deadline
		if got != want {
			t.Fatalf("the step %s has the deadline %s, want %s", step, got, want)
		}
	}

	err := p.Validate()
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestPowerOffGates(t *testing.T) {
	unread := poweredOn()
	cluster.From(unread).Unread = "boom"

	cases := []struct {
		c    *model.Cluster
		gate string
		want []string
	}{
		{nodes(3), "a cluster to power off", []string{"virga env stop"}},
		{memberAs(poweredOn(), "node-3", cluster.Offline, true), "every member is online", []string{"node-3", "Offline"}},
		{memberAs(poweredOn(), "node-3", cluster.Offline, false), "every member is online", []string{"node-3", "Offline"}},
		{memberAs(poweredOn(), "node-3", cluster.Evacuated, true), "every member is online", []string{"node-3", "Evacuated"}},
		{unread, "the cluster's instances were read", []string{"boom"}},
	}

	for _, tc := range cases {
		requireFails(t, gateOf(t, powerOffPlan(tc.c), tc.gate)(tc.c), tc.want...)
	}
}

func TestPowerOffGatesOnResume(t *testing.T) {
	live := memberAs(poweredOn(), "node-1", cluster.Offline, false)

	p := powerOffPlan(poweredOn(), "power off node-1")
	requireHold(t, p.Gates(), live)

	err := stepOf(t, p, "power off node-1").Done(live)
	if err != nil {
		t.Fatalf("power off node-1 with node-1 not answering: %v, want it done", err)
	}

	p = powerOffPlan(poweredOn(), "power off node-2")
	requireFails(t, gateOf(t, p, "every member is online")(live), "node-1")

	requireHold(t, powerOffPlan(poweredOn()).Gates(), memberAs(poweredOn(), "node-1", cluster.Online, false))

	dark := nodes(3)
	for name := range cluster.From(dark).Nodes {
		cluster.From(dark).Nodes[name] = cluster.Node{}
	}

	requireHold(t, powerOffPlan(poweredOn()).Gates(), dark)

	// node-1 and node-3 are off, and node-2 answers alone without a quorum, so no Server is read.
	alone := nodes(3)
	cluster.From(alone).Nodes["node-1"] = cluster.Node{}
	cluster.From(alone).Nodes["node-3"] = cluster.Node{}
	cluster.From(alone).Nodes["node-2"] = cluster.Node{Answers: true, Unread: "no quorum"}

	requireHold(t, powerOffPlan(poweredOn(), "power off node-1", "power off node-3", "power off node-2").Gates(), alone)
	requireHold(t, powerOffPlan(poweredOn(), "power off node-2").Gates(), alone)
	requireFails(t, gateOf(t, powerOffPlan(poweredOn()), "a cluster to power off")(alone), "virga env stop")
}

func TestPowerOffNotes(t *testing.T) {
	c := poweredOn()
	changeNode(c, "node-2", func(n *incusos.Node) { n.Release, n.NextRelease = "A", "B" })

	notes := powerOffPlan(c).Notes()
	if !slices.Equal(notes, []string{"node-2 runs A and boots B at its next power-on"}) {
		t.Fatalf("the notes are %q, want one for node-2 that names A and B", notes)
	}
}

// entry is the entry of default/<name> last used at lastUsed.
func entry(name string, lastUsed time.Time) cluster.StoppedApp {
	return cluster.StoppedApp{Project: "default", Name: name, LastUsed: lastUsed}
}

// noted is the list the step note the running apps keeps for a plan built from c, and what it says.
func noted(t *testing.T, c *model.Cluster) ([]cluster.StoppedApp, []string) {
	t.Helper()

	a, got := action(nil)

	err := stepOf(t, powerOffPlan(c), "note the running apps").Do(t.Context(), a)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}

	k, ok := got.kept["cluster"].(cluster.Kept)
	if !ok || k.Stopped == nil {
		t.Fatalf("the step kept %+v, want a cluster.Kept with a list", got.kept)
	}

	return k.Stopped, got.said
}

func TestNoteTheRunningApps(t *testing.T) {
	c := poweredOn()
	cluster.From(c).Instances[1].LastUsed = t0.Add(time.Minute)

	list, said := noted(t, c)

	want := []cluster.StoppedApp{entry("a", t0), entry("b", t0.Add(time.Minute)), entry("c", t0)}
	if !reflect.DeepEqual(list, want) || len(said) != 1 || !strings.Contains(said[0], "3") {
		t.Fatalf("the step kept %+v and said %q, want %+v and one line with 3", list, said, want)
	}

	c = withInstances(formed(nodes(3), "node-1", "node-2", "node-3"), app("d", "Stopped", ""))

	list, _ = noted(t, c)
	if len(list) != 0 {
		t.Fatalf("with no app running the step kept %+v, want an empty list", list)
	}

	t1, t2, t3 := t0.Add(time.Hour), t0.Add(2*time.Hour), t0.Add(3*time.Hour)

	earlier := func(z time.Time) *model.Cluster {
		c := poweredOn()
		cluster.From(c).Instances[0].LastUsed = t3

		y, zed := app("y", "Stopped", ""), app("z", "Stopped", "")
		y.LastUsed, zed.LastUsed = t2, t1

		withInstances(c, y, zed)
		cluster.From(c).Kept = &cluster.Kept{Stopped: []cluster.StoppedApp{entry("a", t0), entry("gone", t1), entry("y", t1), entry("z", z)}}

		return c
	}

	list, said = noted(t, earlier(t1))

	want = []cluster.StoppedApp{entry("a", t3), entry("b", t0), entry("c", t0), entry("z", t1)}
	if !reflect.DeepEqual(list, want) {
		t.Fatalf("with an earlier list the step kept %+v, want %+v", list, want)
	}

	for _, part := range []string{"apps running: 3", "kept from an earlier power-off's list: 1", "dropped from that list as started since or gone: 2"} {
		if len(said) != 1 || !strings.Contains(said[0], part) {
			t.Fatalf("with an earlier list the step said %q, want one line with %q", said, part)
		}
	}

	list, _ = noted(t, earlier(t1.In(time.FixedZone("CET", 3600))))
	if !slices.ContainsFunc(list, func(e cluster.StoppedApp) bool { return e.Name == "z" }) {
		t.Fatalf("with z's entry in another zone the step kept %+v, want z in it", list)
	}
}

// stopsOf are the bodies of the PUTs of a's state node saw.
func stopsOf(t *testing.T, node *fake.Node) []api.InstanceStatePut {
	t.Helper()

	var puts []api.InstanceStatePut

	for _, body := range node.Bodies("/1.0/instances/a/state") {
		var put api.InstanceStatePut

		decodeOne(t, []string{body}, &put)
		puts = append(puts, put)
	}

	return puts
}

func TestStopTheApps(t *testing.T) {
	stop := api.InstanceStatePut{Action: "stop", Timeout: 5}
	force := api.InstanceStatePut{Action: "stop", Timeout: 5, Force: true}

	cases := []struct {
		status string // a's, as GET /1.0/instances/a answers
		fails  bool   // every stop of a ends in failure
		began  []string
		puts   []api.InstanceStatePut
	}{
		{"Running", false, nil, []api.InstanceStatePut{stop}},
		{"Running", true, nil, []api.InstanceStatePut{stop, force}},
		{"Stopped", false, nil, nil},
		{"Running", false, []string{"power off node-1"}, nil},
	}

	for _, tc := range cases {
		node := fake.NewNode(t)
		node.Handle("/1.0", server("node-1", true))
		node.Handle("/1.0/instances/a", api.Instance{Name: "a", Project: "default", Status: tc.status})

		if tc.fails {
			node.FailedOperation("/1.0/instances/a/state", "it didn't stop in time")
		} else {
			node.Operation("/1.0/instances/a/state", nil)
		}

		a := app("a", "Running", "")
		a.HostShutdownTimeout = "5"
		c := at(withInstances(formed(nodes(3), "node-1", "node-2", "node-3"), a), "node-1", node)

		act, got := action(envTarget(t, []*fake.Node{node}))
		err := stepOf(t, powerOffPlan(c, tc.began...), "stop the apps of priority 0").Do(t.Context(), act)

		switch {
		case tc.fails && (!plan.IsFinal(err) || !strings.Contains(err.Error(), "it didn't stop in time")):
			t.Fatalf("with every stop failing Do = %v, want the failure, final", err)
		case !tc.fails && err != nil:
			t.Fatalf("with a %s and the steps %q begun Do = %v", tc.status, tc.began, err)
		case tc.fails && (len(got.said) != 1 || !strings.Contains(got.said[0], "default/a")):
			t.Fatalf("with the clean stop failing the step said %q, want one line that names default/a", got.said)
		}

		if !reflect.DeepEqual(stopsOf(t, node), tc.puts) {
			t.Fatalf("with a %s and the steps %q begun the PUTs carry %+v, want %+v", tc.status, tc.began, stopsOf(t, node), tc.puts)
		}

		if tc.puts != nil && !slices.Contains(node.Requests(), "PUT /1.0/instances/a/state?project=default") {
			t.Fatalf("the node saw %v, want a's state PUT in project default", node.Requests())
		}
	}
}

func TestStopTheAppsDone(t *testing.T) {
	// withA is three formed nodes with a in status, and without a when status is "".
	withA := func(status string) *model.Cluster {
		c := formed(nodes(3), "node-1", "node-2", "node-3")
		if status != "" {
			withInstances(c, app("a", status, ""))
		}

		return c
	}

	done := stepOf(t, powerOffPlan(withA("Running")), "stop the apps of priority 0").Done

	for _, status := range []string{"Stopped", ""} {
		err := done(withA(status))
		if err != nil {
			t.Fatalf("Done with a %q: %v, want it to hold", status, err)
		}
	}

	requireFails(t, done(withA("Running")), "default/a")
	requireFails(t, done(withA("Error")), "default/a")

	// node-1 was asked to power off, and a went down with it.
	done = stepOf(t, powerOffPlan(withA("Running"), "power off node-1"), "stop the apps of priority 0").Done

	err := done(withA("Error"))
	if err != nil {
		t.Fatalf("Done with node-1's power-off begun and a in Error: %v, want it to hold", err)
	}
}

// stopper is a module that adds the step <label> apps stopped once the apps have stopped.
type stopper struct {
	hooked.Module
}

var _ cluster.PowerOffer = stopper{}

// AppsStopped adds the step <label> apps stopped.
func (m stopper) AppsStopped(p *plan.Plan, _ *model.Cluster, _ cluster.PowerOffArgs) {
	p.Step(plan.Step{Name: m.Label + " apps stopped", Do: func(context.Context, *plan.Action) error { return nil }})
}

func TestPowerOffHook(t *testing.T) {
	s := stopper{hooked.Module{Label: "s"}}

	p := plan.New([]module.Module{incusos.Module{}, cluster.Module{}, s})
	cluster.PowerOff.With(cluster.PowerOffArgs{}).Plan(p, poweredOn())

	requireInOrder(t, "entries", entryNames(p), "stop the apps of priority 0", "s apps stopped", "power off node-1")

	if !cluster.PowerOff.TakesPart(s) || cluster.PowerOff.TakesPart(incusos.Module{}) {
		t.Fatalf("poweroff takes part: stopper %t, incusos %t, want stopper alone", cluster.PowerOff.TakesPart(s), cluster.PowerOff.TakesPart(incusos.Module{}))
	}
}
