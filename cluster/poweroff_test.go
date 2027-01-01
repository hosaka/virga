package cluster_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/engine"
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

// startingUp is c with member Online and its Incus still starting.
func startingUp(c *model.Cluster, member string) *model.Cluster {
	memberAs(c, member, cluster.Online, true)
	cluster.From(c).Nodes[member] = cluster.Node{Answers: true, Unread: "starting up"}

	return c
}

// listless is c when its cluster answers without the list of its members, as without a quorum.
func listless(c *model.Cluster) *model.Cluster {
	c.Server, c.Members = nil, map[string]model.Member{}
	c.MembersUnread = "https://10.171.0.12:8443: no quorum"

	return c
}

// dark is c with nothing answering at any node's address.
func dark(c *model.Cluster) *model.Cluster {
	for name := range cluster.From(c).Nodes {
		cluster.From(c).Nodes[name] = cluster.Node{}
	}

	return c
}

func TestPowerOffPlan(t *testing.T) {
	c := poweredOn()
	p := powerOffPlan(c)

	requireNames(t, "gates", namesOf(p.Gates()), []string{"a cluster to power off", "every member is online", "every member answers at its address", "the cluster's instances were read"})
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

func TestAPowerOffNotesTheInfrastructureThatStaysDown(t *testing.T) {
	ctl, db := app("ctl", "Running", ""), app("db", "Running", "")
	ctl.Autostart, db.Autostart = "false", "true"

	b := app("b", "Running", "")
	b.Autostart = "false"

	c := withInstances(formed(nodes(3), "node-1", "node-2", "node-3"), ctl, db, b)
	infra := hooked.Module{Label: "i", Infra: []cluster.Instance{{Project: "default", Name: "ctl"}, {Project: "default", Name: "db"}}}

	p := plan.New([]module.Module{incusos.Module{}, cluster.Module{}, infra})
	cluster.PowerOff.With(cluster.PowerOffArgs{}).Plan(p, c)

	requireNames(t, "notes", p.Notes(), []string{
		"the apps it stops: default/b", "the infrastructure it leaves running: default/ctl, default/db",
		"default/ctl has boot.autostart=false, so it won't start with its member. The power-on waits until someone starts it with incus start",
	})
}

func TestAPowerOffThatBeganStopsNoApp(t *testing.T) {
	members := []string{"power off node-1", "power off node-3", "power off node-2"}
	entries := slices.Concat([]string{"note the running apps"}, members, []string{"nothing answers at any member's address"})

	const (
		stops   = "the apps it stops: default/a, default/b, default/c"
		unnamed = "no module names any infrastructure"
		stopped = "the apps were stopped before the first member went off. One started since goes down with its member, and Incus starts it again with it unless its boot.autostart says otherwise"
	)

	for _, member := range members {
		p := powerOffPlan(poweredOn(), "note the running apps", "stop the apps of priority 10", "stop the apps of priority 0", member)
		requireNames(t, "entries once "+member+" began", entryNames(p), entries)
		requireNames(t, "notes once "+member+" began", p.Notes(), []string{stopped, unnamed})
	}

	requireNames(t, "notes of a first run", powerOffPlan(poweredOn()).Notes(), []string{stops, unnamed})
	requireNames(t, "notes of a resume before any power-off", powerOffPlan(poweredOn(), "note the running apps", "stop the apps of priority 10").Notes(), []string{stops, unnamed})

	p := plan.New([]module.Module{incusos.Module{}, cluster.Module{}, hooked.Module{Label: "i", Infra: []cluster.Instance{{Project: "default", Name: "c"}}}})
	p.SetBegan([]string{"power off node-1"})
	cluster.PowerOff.With(cluster.PowerOffArgs{}).Plan(p, poweredOn())
	requireNames(t, "notes with infrastructure once node-1's power-off began", p.Notes(), []string{stopped, "the infrastructure it leaves running: default/c"})

	c := poweredOn()

	for step, want := range map[string]bool{"power off node-2": true, "stop the apps of priority 0": false, "power off node-9": false} {
		if cluster.PowerOffBegan(powerOffPlan(c, step), c) != want {
			t.Errorf("PowerOffBegan() after a run that began %s = %t, want %t", step, !want, want)
		}
	}
}

func TestPowerOffGates(t *testing.T) {
	unread := poweredOn()
	cluster.From(unread).Unread = "boom"

	silent := memberAs(poweredOn(), "node-3", cluster.Online, false)

	cases := []struct {
		c    *model.Cluster
		gate string
		want []string
	}{
		{nodes(3), "a cluster to power off", []string{"virga env stop"}},
		{memberAs(poweredOn(), "node-3", cluster.Offline, true), "every member is online", []string{"node-3", "Offline"}},
		{memberAs(poweredOn(), "node-3", cluster.Offline, false), "every member is online", []string{"node-3", "Offline"}},
		{memberAs(poweredOn(), "node-3", cluster.Evacuated, true), "every member is online", []string{"node-3", "Evacuated"}},
		{silent, "every member answers at its address", []string{"node-3", "node-3:8443"}},
		{startingUp(poweredOn(), "node-3"), "every member answers at its address", []string{"node-3's Incus doesn't answer: starting up"}},
		{dark(nodes(3)), "a cluster to power off", []string{"nothing answers at any node's address"}},
		{unread, "the cluster's instances were read", []string{"boom"}},
	}

	for _, tc := range cases {
		requireFails(t, gateOf(t, powerOffPlan(tc.c), tc.gate)(tc.c), tc.want...)
	}
}

func TestPowerOffGatesOnResume(t *testing.T) {
	forget := fake.Names(t)
	forget() // the last wait dials the members, and no name of theirs resolves

	live := memberAs(poweredOn(), "node-1", cluster.Offline, false)

	p := powerOffPlan(poweredOn(), "power off node-1")
	requireHold(t, p.Gates(), live)

	err := stepOf(t, p, "power off node-1").Done(live)
	if err != nil {
		t.Fatalf("power off node-1 with node-1 not answering: %v, want it done", err)
	}

	p = powerOffPlan(poweredOn(), "power off node-2")
	requireFails(t, gateOf(t, p, "every member is online")(live), "node-1")

	starting := startingUp(poweredOn(), "node-3")
	requireFails(t, gateOf(t, p, "every member answers at its address")(starting), "node-3's Incus doesn't answer: starting up")
	requireHold(t, powerOffPlan(poweredOn(), "power off node-3").Gates(), starting)

	// node-3's Incus restarted while the others are off.
	const goOn = "An Incus that starts while the others are off waits for them. Switch the others on and resume the operation, or abandon it and power node-3 off by hand"

	err = gateOf(t, p, "every member answers at its address")(starting)
	if err == nil || !strings.HasSuffix(err.Error(), goOn) {
		t.Fatalf("every member answers at its address with node-3's Incus starting = %v, want it to end with %q", err, goOn)
	}

	err = gateOf(t, powerOffPlan(poweredOn(), "note the running apps"), "every member answers at its address")(starting)
	if err == nil || strings.Contains(err.Error(), goOn) {
		t.Fatalf("on a resume before any power-off the gate = %v, want a refusal without %q", err, goOn)
	}

	for what, c := range map[string]*model.Cluster{"silent": memberAs(poweredOn(), "node-3", cluster.Online, false), "unresolved": memberAs(poweredOn(), "node-3", cluster.Online, false)} {
		if what == "unresolved" {
			cluster.From(c).Nodes["node-3"] = cluster.Node{Unresolved: "node-3.home"}
		}

		err = gateOf(t, p, "every member answers at its address")(c)
		if err == nil || strings.Contains(err.Error(), "An Incus that starts") {
			t.Fatalf("every member answers at its address with node-3 %s = %v, want a refusal without the way out for a starting Incus", what, err)
		}
	}

	// Once no member answers none is listed, and node-2 is the one no earlier run asked.
	p = powerOffPlan(poweredOn(), "power off node-1", "power off node-3")
	off := dark(nodes(3))
	requireFails(t, gateOf(t, p, "every member answers at its address")(off), "nothing answers at node-2's address")
	requireFails(t, stepOf(t, p, "power off node-2").Done(off), "node-2 hasn't been asked to power off")
	requireFails(t, waitOf(t, p, "nothing answers at any member's address").Probe(t.Context(), nil), "node-2 hasn't been asked to power off")

	p = powerOffPlan(poweredOn(), "power off node-1", "power off node-3", "power off node-2")
	requireHold(t, p.Gates(), off)
	requireHold(t, p.Posts(), off)

	cluster.From(off).Nodes["node-3"] = cluster.Node{Unresolved: "node-3.home"}
	requireHold(t, p.Gates(), off)
	requireFails(t, stepOf(t, p, "power off node-3").Done(off), "the name node-3.home doesn't resolve, so Virga can't tell whether node-3 is off")
	requireFails(t, waitOf(t, p, "nothing answers at any member's address").Probe(t.Context(), nil), "the name node-3 doesn't resolve, so Virga can't tell whether node-3 is off")
	requireFails(t, p.Posts()[0].Check(off), "node-3.home")

	// node-1 and node-3 are off, and node-2 answers alone without a quorum, so it gives no list of the members.
	alone := listless(poweredOn())
	cluster.From(alone).Nodes["node-1"] = cluster.Node{}
	cluster.From(alone).Nodes["node-3"] = cluster.Node{}
	cluster.From(alone).Nodes["node-2"] = cluster.Node{Answers: true, Clustered: true}

	requireHold(t, powerOffPlan(poweredOn(), "power off node-1", "power off node-3").Gates(), alone)
	requireHold(t, powerOffPlan(poweredOn(), "power off node-1", "power off node-3", "power off node-2").Gates(), alone)

	// Without a power-off begun every member may still be up, and nothing says so.
	for _, gate := range []string{"a cluster to power off", "every member is online"} {
		for what, p := range map[string]*plan.Plan{"a first run": powerOffPlan(alone), "a resume before any power-off": powerOffPlan(poweredOn(), "note the running apps", "stop the apps of priority 10")} {
			err := gateOf(t, p, gate)(alone)
			if !errors.Is(err, model.ErrMembersUnread) || strings.Contains(err.Error(), "virga env stop") {
				t.Errorf("%s of %s = %v, want ErrMembersUnread", gate, what, err)
			}
		}
	}

	// node-3 is a member without an address.
	requireFails(t, stepOf(t, powerOffPlan(formed(nodes(2), "node-1", "node-2", "node-3"), "power off node-3"), "power off node-3").Probe(t.Context(), nil), "node-3 isn't in the model")
}

func TestPowerOffGatesAfterARefusedPowerOff(t *testing.T) {
	const answers = "every member answers at its address"

	p := plan.New([]module.Module{incusos.Module{}, cluster.Module{}})
	p.SetAnswered(map[string]string{"power off node-2": "502 Bad Gateway"})
	cluster.PowerOff.With(cluster.PowerOffArgs{}).Plan(p, poweredOn())

	off := memberAs(poweredOn(), "node-2", cluster.Offline, false)
	requireFails(t, gateOf(t, p, "every member is online")(off), "node-2 is Offline")

	removed := poweredOn()
	delete(removed.Members, "node-2")
	delete(removed.Nodes, "node-2")
	delete(cluster.From(removed).Nodes, "node-2")
	requireFails(t, gateOf(t, p, "every member is online")(removed), "node-2 isn't a member")

	cases := []struct {
		name string
		c    *model.Cluster
		want string
	}{
		{"off", off, "node-2 answered 502 Bad Gateway to its power-off and doesn't answer now. Switch it on and resume the operation, or abandon it"},
		{"starting", startingUp(poweredOn(), "node-2"), "node-2's Incus doesn't answer: starting up"},
		{"removed", removed, "node-2 isn't in the model"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := gateOf(t, p, answers)(tc.c)
			if err == nil || err.Error() != tc.want {
				t.Fatalf("%s = %v, want %s", answers, err, tc.want)
			}
		})
	}
}

func TestPowerOffNotes(t *testing.T) {
	c := poweredOn()
	changeNode(c, "node-2", func(n *incusos.Node) { n.Release, n.NextRelease = "A", "B" })

	requireNames(t, "notes", powerOffPlan(c).Notes(), []string{
		"node-2 runs A and boots B at its next power-on",
		"the apps it stops: default/a, default/b, default/c", "no module names any infrastructure",
	})

	p := plan.New([]module.Module{incusos.Module{}, cluster.Module{}, hooked.Module{Label: "i", Infra: []cluster.Instance{{Project: "default", Name: "c"}}}})
	cluster.PowerOff.With(cluster.PowerOffArgs{}).Plan(p, poweredOn())
	requireNames(t, "notes", p.Notes(), []string{"the apps it stops: default/a, default/b", "the infrastructure it leaves running: default/c"})

	// Without a cluster no app can be told, so the list an earlier power-off kept stays.
	p = powerOffPlan(nodes(3))
	requireNames(t, "notes", p.Notes(), nil)

	if slices.Contains(entryNames(p), "note the running apps") {
		t.Fatalf("with no cluster formed the entries are %q, want no note the running apps", entryNames(p))
	}
}

// entry is the entry of default/<name> last used at lastUsed.
func entry(name string, lastUsed time.Time) cluster.StoppedApp {
	return cluster.StoppedApp{Project: "default", Name: name, LastUsed: lastUsed}
}

// withPriority is e with the boot.autostart.priority priority.
func withPriority(e cluster.StoppedApp, priority string) cluster.StoppedApp {
	e.AutostartPriority = priority

	return e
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
	cluster.From(c).Instances[1].AutostartPriority = "7"

	list, said := noted(t, c)

	want := []cluster.StoppedApp{entry("a", t0), withPriority(entry("b", t0.Add(time.Minute)), "7"), entry("c", t0)}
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
		zed.AutostartPriority = "2"

		withInstances(c, y, zed)
		cluster.From(c).Kept = &cluster.Kept{Stopped: []cluster.StoppedApp{entry("a", t0), entry("gone", t1), entry("y", t1), entry("z", z)}}

		return c
	}

	list, said = noted(t, earlier(t1))

	want = []cluster.StoppedApp{entry("a", t3), entry("b", t0), entry("c", t0), withPriority(entry("z", t1), "2")}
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

func TestNoteTheInfrastructure(t *testing.T) {
	named := hooked.Module{Label: "i", Infra: []cluster.Instance{{Project: "default", Name: "c"}, {Project: "default", Name: "gone"}}}
	c := poweredOn()
	cluster.From(c).Kept = &cluster.Kept{Infrastructure: []cluster.KeptInstance{{Project: "default", Name: "b"}}}

	p := plan.New([]module.Module{incusos.Module{}, cluster.Module{}, named})
	cluster.PowerOff.With(cluster.PowerOffArgs{}).Plan(p, c)

	a, got := action(nil)

	err := stepOf(t, p, "note the running apps").Do(t.Context(), a)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}

	// b was infrastructure at an earlier power-off, and is an app now.
	want := cluster.Kept{Stopped: []cluster.StoppedApp{entry("a", t0), entry("b", t0)}, Infrastructure: []cluster.KeptInstance{{Project: "default", Name: "c"}}, ByPowerOff: true}
	if !reflect.DeepEqual(got.kept["cluster"], want) {
		t.Fatalf("the step kept %+v, want %+v", got.kept["cluster"], want)
	}
}

func TestNoteTakesTheAppsPriorityNow(t *testing.T) {
	t1 := t0.Add(time.Hour)

	z := app("z", "Stopped", "")
	z.LastUsed, z.AutostartPriority = t1, "7"

	c := withInstances(poweredOn(), z)
	cluster.From(c).Kept = &cluster.Kept{Stopped: []cluster.StoppedApp{withPriority(entry("z", t1), "3")}}

	list, _ := noted(t, c)

	i := slices.IndexFunc(list, func(e cluster.StoppedApp) bool { return e.Name == "z" })
	if i < 0 || list[i].AutostartPriority != "7" {
		t.Fatalf("the step kept %+v, want z with the autostart priority 7 its app has now", list)
	}
}

// inError is three formed nodes with the app a Running and x in Error, node-1 the fake.
func inError(node *fake.Node) *model.Cluster {
	return at(withInstances(formed(nodes(3), "node-1", "node-2", "node-3"), app("a", "Running", ""), app("x", "Error", "")), "node-1", node)
}

// notedThrough is the list the step note the running apps keeps for a plan built from c, reading through node, and what it says.
func notedThrough(t *testing.T, node *fake.Node, c *model.Cluster) ([]cluster.StoppedApp, []string) {
	t.Helper()

	a, got := action(envTarget(t, []*fake.Node{node}))

	err := stepOf(t, powerOffPlan(c), "note the running apps").Do(t.Context(), a)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}

	k, ok := got.kept["cluster"].(cluster.Kept)
	if !ok {
		t.Fatalf("the step kept %+v, want a cluster.Kept", got.kept)
	}

	return k.Stopped, got.said
}

func TestNoteAnAppInError(t *testing.T) {
	node := fake.NewNode(t)
	node.Handle("/1.0", server("node-1", true))
	served(node, "x", "Error", time.Time{})

	list, said := notedThrough(t, node, inError(node))

	if !reflect.DeepEqual(list, []cluster.StoppedApp{entry("a", t0)}) || len(said) != 1 || !strings.HasSuffix(said[0], ", not known whether they run: default/x") {
		t.Fatalf("the step kept %+v and said %q, want a alone and x named as not known", list, said)
	}

	cases := []struct {
		read, entry time.Time // x's last_used_at as its GET answers, and its earlier entry's
		named       bool
	}{
		{time.Time{}, t0, true},
		{time.Time{}, time.Time{}, true},
		{t0.Add(time.Hour), t0, true},
		{t0, t0, false},
	}

	for _, tc := range cases {
		served(node, "x", "Error", tc.read)

		c := inError(node)
		earlier := withPriority(entry("x", tc.entry), "3")
		cluster.From(c).Kept = &cluster.Kept{Stopped: []cluster.StoppedApp{earlier}}

		list, said = notedThrough(t, node, c)

		if !reflect.DeepEqual(list, []cluster.StoppedApp{entry("a", t0), earlier}) || len(said) != 1 || strings.Contains(said[0], "default/x") != tc.named {
			t.Fatalf("with x read as used %s and its entry %s the step kept %+v and said %q, want a, x's entry unchanged and x named: %t", tc.read, tc.entry, list, said, tc.named)
		}
	}
}

func TestAnInterruptedReadKeepsNoList(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	node := fake.NewNode(t)
	node.Handle("/1.0", server("node-1", true))
	node.HandleFunc("/1.0/instances/x", func(r *http.Request) (int, any) {
		cancel()
		<-r.Context().Done()

		return http.StatusInternalServerError, "gone"
	})

	act, got := action(envTarget(t, []*fake.Node{node}))
	err := stepOf(t, powerOffPlan(inError(node)), "note the running apps").Do(ctx, act)

	if !errors.Is(err, context.Canceled) || len(got.kept) != 0 || len(got.said) != 0 {
		t.Fatalf("Do = %v, said %q and kept %#v, want the interrupt and nothing said or kept", err, got.said, got.kept)
	}
}

func TestNoteReadsAnAppInErrorAgain(t *testing.T) {
	t1 := t0.Add(time.Hour)

	cases := []struct {
		status string // x's now, "" when Incus no longer has it
		want   []cluster.StoppedApp
	}{
		{"Running", []cluster.StoppedApp{entry("a", t0), withPriority(entry("x", t1), "4")}},
		{"Stopped", []cluster.StoppedApp{entry("a", t0)}},
		{"", []cluster.StoppedApp{entry("a", t0)}},
	}

	for _, tc := range cases {
		node := fake.NewNode(t)
		node.Handle("/1.0", server("node-1", true))

		if tc.status != "" {
			node.Handle("/1.0/instances/x", api.Instance{
				Name: "x", Project: "default", Status: tc.status, LastUsedAt: t1,
				ExpandedConfig: map[string]string{"boot.autostart.priority": "4"},
			})
		}

		list, said := notedThrough(t, node, inError(node))

		if !reflect.DeepEqual(list, tc.want) || len(said) != 1 || strings.Contains(said[0], "default/x") {
			t.Fatalf("with x %q now the step kept %+v and said %q, want %+v and x not named", tc.status, list, said, tc.want)
		}
	}
}

func TestReadInError(t *testing.T) {
	stuck := app("stuck", "Error", "")
	all := []cluster.Instance{app("a", "Running", ""), app("gone", "Error", ""), app("now", "Error", ""), stuck, app("unread", "Error", "")}

	node := fake.NewNode(t)
	node.Handle("/1.0", server("node-1", true))

	for name, status := range map[string]string{"now": "Running", "stuck": "Error"} {
		node.Handle("/1.0/instances/"+name, api.Instance{Name: name, Project: "default", Location: "node-1", Status: status})
	}

	node.HandleFunc("/1.0/instances/unread", func(*http.Request) (int, any) { return http.StatusServiceUnavailable, "no connection to node-2" })

	c := at(formed(nodes(3), "node-1", "node-2", "node-3"), "node-1", node)
	target := envTarget(t, []*fake.Node{node})

	left, err := cluster.ReadInError(t.Context(), target, c, all)
	if err == nil || err.Error() != "default/unread: no connection to node-2" {
		t.Errorf("ReadInError = %v, want default/unread with its reason alone", err)
	}

	var got []string
	for _, i := range left {
		got = append(got, i.Name+" "+i.Status)
	}

	requireNames(t, "instances", got, []string{"a Running", "now Running", "stuck Error", "unread Error"})

	// Without a member to ask none was read.
	for name, m := range c.Members {
		m.Status = "Offline"
		c.Members[name] = m
	}

	left, err = cluster.ReadInError(t.Context(), target, c, all)
	if err == nil || err.Error() != "default/gone, default/now, default/stuck, default/unread: no member is online" || !reflect.DeepEqual(left, all) {
		t.Errorf("ReadInError with no member online = %v, %v, want all as they are and each in Error named", left, err)
	}
}

// withBrokenApp gives h's cluster the app x beside a on node-1, which Incus refuses to stop cleanly. forced answers a forced stop of x, and x answers a GET of x.
func withBrokenApp(h *named, forced, x func() (int, any)) {
	a := func() api.Instance {
		status := api.Running
		if h.changes("a") > 0 {
			status = api.Stopped
		}

		return api.Instance{Name: "a", Project: "default", Type: "container", Location: "node-1", Status: status.String()}
	}

	for _, node := range h.nodes {
		node.HandleFunc("/1.0/instances", func(*http.Request) (int, any) {
			_, now := x()

			i, ok := now.(api.Instance)
			if !ok {
				i = api.Instance{Name: "x", Project: "default", Status: api.Error.String()}
			}

			i.Type, i.Location = "container", "node-1"

			return http.StatusOK, []api.Instance{a(), i}
		})
		node.HandleFunc("/1.0/instances/a", func(*http.Request) (int, any) { return http.StatusOK, a() })
		node.HandleFunc("/1.0/instances/x", func(*http.Request) (int, any) { return x() })
		node.HandleFunc("/1.0/instances/x/state", func(r *http.Request) (int, any) {
			var put api.InstanceStatePut
			if json.NewDecoder(r.Body).Decode(&put) == nil && put.Force {
				return forced()
			}

			return http.StatusBadRequest, "The instance is already stopped"
		})
	}
}

func TestAPowerOffPassesOverAnAppThatIsBroken(t *testing.T) {
	refused := func() (int, any) { return http.StatusBadRequest, "The instance is already stopped" }
	forcedStop := func() (int, any) {
		return http.StatusAccepted, api.Operation{ID: "state", Class: api.OperationClassTask, Status: api.Running.String(), StatusCode: api.Running}
	}

	is := func(status api.StatusCode) (int, any) {
		return http.StatusOK, api.Instance{Name: "x", Project: "default", Status: status.String()}
	}

	const passed = "default/x is in Error and can't be stopped, left as it is"

	cases := []struct {
		name   string
		forced func() (int, any)
		after  func() (int, any) // x's GET once its forced stop was tried
		passed bool
		fails  bool
	}{
		{"always in Error", refused, func() (int, any) { return is(api.Error) }, true, false},
		{"stopped by force", forcedStop, func() (int, any) { return is(api.Stopped) }, false, false},
		{"running after the stops failed", refused, func() (int, any) { return is(api.Running) }, false, true},
		{"unread after the stops failed", refused, func() (int, any) { return http.StatusInternalServerError, "boom" }, false, true},
	}

	for _, tc := range cases {
		h := newNamed(t, 3)
		for i, node := range h.nodes {
			h.poweredOff[fmt.Sprintf("node-%d", i+1)] = stops(node)
		}

		var tried atomic.Bool

		withBrokenApp(h,
			func() (int, any) {
				tried.Store(true)

				return tc.forced()
			},
			func() (int, any) {
				if tried.Load() {
					return tc.after()
				}

				return is(api.Error)
			})

		out, id, err := h.powerOff(t, "")

		switch {
		case tc.fails:
			requireFails(t, err, "default/x", "The instance is already stopped")
		case err != nil || !strings.Contains(out, "operation "+id+": done"):
			t.Fatalf("x %s: Operate() = %v, want done:\n%s", tc.name, err, out)
		}

		if strings.Contains(out, passed) != tc.passed || !tried.Load() || h.changes("a") == 0 {
			t.Fatalf("x %s: want the line %q: %t, a forced stop of x and a stop of a:\n%s", tc.name, passed, tc.passed, out)
		}
	}
}

func TestAStopWithoutAnAnswerPassesOverNothing(t *testing.T) {
	node := fake.NewNode(t)
	node.Handle("/1.0", server("node-1", true))
	served(node, "x", "Error", time.Time{})
	node.HandleFunc("/1.0/instances/x/state", func(r *http.Request) (int, any) {
		var put api.InstanceStatePut
		if json.NewDecoder(r.Body).Decode(&put) == nil && put.Force {
			panic(http.ErrAbortHandler) // the answer is lost
		}

		return http.StatusBadRequest, "The instance is already stopped"
	})

	c := at(withInstances(formed(nodes(3), "node-1", "node-2", "node-3"), app("x", "Error", "")), "node-1", node)
	step := stepOf(t, powerOffPlan(c), "stop the apps of priority 0")
	act, got := action(envTarget(t, []*fake.Node{node}))

	err := step.Do(t.Context(), act)

	requireFails(t, err, "default/x")

	if plan.IsFinal(err) || strings.Contains(strings.Join(got.said, "\n"), "left as it is") {
		t.Fatalf("Do = %v, final %t, and said %q, want an error that isn't final and no app left as it is", err, plan.IsFinal(err), got.said)
	}

	requireFails(t, step.Done(c), "default/x is Error")
}

func TestAResumeTriesTheStopOfAnAppPassedOverAgain(t *testing.T) {
	h := newNamed(t, 3)
	for i, node := range h.nodes {
		h.poweredOff[fmt.Sprintf("node-%d", i+1)] = stops(node)
	}

	h.poweredOff["node-1"] = boom

	refused := func() (int, any) { return http.StatusBadRequest, "The instance is already stopped" }
	withBrokenApp(h, refused, func() (int, any) {
		return http.StatusOK, api.Instance{Name: "x", Project: "default", Status: api.Error.String()}
	})

	_, id, err := h.powerOff(t, "")
	requireFails(t, err, "step power off node-1", "boom")

	tries := h.changes("x")
	h.poweredOff["node-1"] = stops(h.nodes[0])

	out, _, err := h.powerOff(t, id)

	after := h.changes("x")
	if err != nil || !strings.Contains(out, "operation "+id+": done") || tries != 2 || after != 4 {
		t.Fatalf("the resume = %v after %d stops of x, then %d, want done after 2, then 4:\n%s", err, tries, after, out)
	}
}

func TestAStopGoesByTheTimeoutReadBeforeIt(t *testing.T) {
	node := fake.NewNode(t)
	node.Handle("/1.0", server("node-1", true))
	node.Handle("/1.0/instances/x", api.Instance{
		Name: "x", Project: "default", Status: "Running",
		ExpandedConfig: map[string]string{"boot.host_shutdown_timeout": "600"},
	})
	node.Operation("/1.0/instances/x/state", nil)

	// The list has no config for an app in Error.
	c := at(withInstances(formed(nodes(3), "node-1", "node-2", "node-3"), app("x", "Error", "")), "node-1", node)

	act, _ := action(envTarget(t, []*fake.Node{node}))
	err := stepOf(t, powerOffPlan(c), "stop the apps of priority 0").Do(t.Context(), act)

	var put api.InstanceStatePut

	decodeOne(t, node.Bodies("/1.0/instances/x/state"), &put)

	if err != nil || put.Timeout != 600 {
		t.Fatalf("Do = %v and the stop carries the timeout %d, want nil and 600", err, put.Timeout)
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
		puts   []api.InstanceStatePut
	}{
		{"Running", false, []api.InstanceStatePut{stop}},
		{"Running", true, []api.InstanceStatePut{stop, force}},
		{"Stopped", false, nil},
	}

	for _, tc := range cases {
		node := fake.NewNode(t)
		node.Handle("/1.0", server("node-1", true))
		node.Handle("/1.0/instances/a", api.Instance{
			Name: "a", Project: "default", Status: tc.status,
			ExpandedConfig: map[string]string{"boot.host_shutdown_timeout": "5"},
		})

		if tc.fails {
			node.FailedOperation("/1.0/instances/a/state", "it didn't stop in time")
		} else {
			node.Operation("/1.0/instances/a/state", nil)
		}

		a := app("a", "Running", "")
		a.HostShutdownTimeout = "5"
		c := at(withInstances(formed(nodes(3), "node-1", "node-2", "node-3"), a), "node-1", node)

		act, got := action(envTarget(t, []*fake.Node{node}))
		err := stepOf(t, powerOffPlan(c), "stop the apps of priority 0").Do(t.Context(), act)

		switch {
		case tc.fails && (!plan.IsFinal(err) || !strings.Contains(err.Error(), "it didn't stop in time")):
			t.Fatalf("with every stop failing Do = %v, want the failure, final", err)
		case !tc.fails && err != nil:
			t.Fatalf("with a %s Do = %v", tc.status, err)
		case tc.fails && (len(got.said) != 1 || !strings.Contains(got.said[0], "default/a")):
			t.Fatalf("with the clean stop failing the step said %q, want one line that names default/a", got.said)
		}

		if !reflect.DeepEqual(stopsOf(t, node), tc.puts) {
			t.Fatalf("with a %s the PUTs carry %+v, want %+v", tc.status, stopsOf(t, node), tc.puts)
		}

		if tc.puts != nil && !slices.Contains(node.Requests(), "PUT /1.0/instances/a/state?project=default") {
			t.Fatalf("the node saw %v, want a's state PUT in project default", node.Requests())
		}
	}
}

func TestStopPassesOverAGoneApp(t *testing.T) {
	// a was deleted since the plan, so the node answers its GET with 404.
	node := fake.NewNode(t)
	node.Handle("/1.0", server("node-1", true))
	node.Handle("/1.0/instances/b", api.Instance{Name: "b", Project: "default", Status: "Running"})
	node.Operation("/1.0/instances/b/state", nil)

	c := at(withInstances(formed(nodes(3), "node-1", "node-2", "node-3"), app("a", "Running", ""), app("b", "Running", "")), "node-1", node)

	// The second run is a resume of the step.
	for run, began := range [][]string{nil, {"stop the apps of priority 0"}} {
		act, got := action(envTarget(t, []*fake.Node{node}))
		err := stepOf(t, powerOffPlan(c, began...), "stop the apps of priority 0").Do(t.Context(), act)

		puts := slices.DeleteFunc(node.Requests(), func(r string) bool { return !strings.HasPrefix(r, "PUT ") })
		if err != nil || !slices.Equal(puts, slices.Repeat([]string{"PUT /1.0/instances/b/state?project=default"}, run+1)) {
			t.Fatalf("run %d: Do = %v and the node saw the PUTs %v, want nil and one of b's state a run", run+1, err, puts)
		}

		requireNames(t, "lines the step said", got.said, []string{"passed over default/a, Incus no longer has it"})
	}
}

// deletedUnder are the ways Incus answers a state change of a when a was deleted under it.
var deletedUnder = []func(*fake.Node){
	func(n *fake.Node) {
		n.HandleFunc("/1.0/instances/a/state", func(*http.Request) (int, any) { return http.StatusNotFound, "Instance not found" })
	},
	func(n *fake.Node) { n.FailedOperation("/1.0/instances/a/state", "Instance not found") },
}

// cutCleanStop makes node cut the connection of each wait for a's stop until a stop with force came.
func cutCleanStop(node *fake.Node) {
	var forced atomic.Bool

	node.Operation("/1.0/instances/a/state", nil)
	node.HandleFunc("/1.0/operations/state/wait", func(*http.Request) (int, any) {
		if !forced.Load() {
			panic(http.ErrAbortHandler)
		}

		return http.StatusOK, api.Operation{ID: "state", Status: api.Success.String(), StatusCode: api.Success}
	})
	node.HandleFunc("/1.0/instances/a/state", func(r *http.Request) (int, any) {
		var put api.InstanceStatePut
		if json.NewDecoder(r.Body).Decode(&put) == nil && put.Force {
			forced.Store(true)
		}

		return http.StatusAccepted, api.Operation{ID: "state", Status: api.Running.String(), StatusCode: api.Running}
	})
}

func TestStopAppAfterACutConnection(t *testing.T) {
	stop := api.InstanceStatePut{Action: "stop"}
	force := api.InstanceStatePut{Action: "stop", Force: true}

	running := func() (int, any) {
		return http.StatusOK, api.Instance{Name: "a", Project: "default", Status: "Running", ExpandedConfig: map[string]string{"boot.host_shutdown_timeout": "0"}}
	}

	stopped := func() (int, any) {
		return http.StatusOK, api.Instance{Name: "a", Project: "default", Status: "Stopped"}
	}

	unread := func() (int, any) { return http.StatusInternalServerError, "boom" }
	missing := func() (int, any) { return http.StatusNotFound, "Instance not found" }

	const broke = "the connection broke while default/a was stopping, reading on until it is stopped"

	cases := []struct {
		name   string
		reads  []func() (int, any) // a's GETs in turn, the last one again for every later one
		cancel int                 // the GET that cancels the step's context, none when 0
		puts   []api.InstanceStatePut
		said   []string // the beginnings of the lines
	}{
		{"stopped two reads later", []func() (int, any){running, running, stopped}, 0, []api.InstanceStatePut{stop}, []string{broke}},
		{"unread for a moment", []func() (int, any){running, unread, stopped}, 0, []api.InstanceStatePut{stop}, []string{broke}},
		{"gone", []func() (int, any){running, running, missing}, 0, []api.InstanceStatePut{stop}, []string{broke, "passed over default/a, Incus no longer has it"}},
		{"never stops", []func() (int, any){running}, 0, []api.InstanceStatePut{stop, force}, []string{broke, "default/a didn't stop cleanly, stopping it by force"}},
		{"cancelled while it reads", []func() (int, any){running}, 3, []api.InstanceStatePut{stop}, []string{broke}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Only the clean stop that a forced one follows has to run out.
			deadline := time.Minute
			if len(tc.puts) == 2 {
				deadline = time.Second
			}

			cluster.ShortenStop(t, 10*time.Millisecond, deadline)

			node := fake.NewNode(t)
			node.Handle("/1.0", server("node-1", true))
			cutCleanStop(node)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			var gets atomic.Int32

			node.HandleFunc("/1.0/instances/a", func(*http.Request) (int, any) {
				n := int(gets.Add(1))
				if n == tc.cancel {
					cancel()
				}

				return tc.reads[min(n, len(tc.reads))-1]()
			})

			var wantErr error
			if tc.cancel > 0 {
				wantErr = context.Canceled
			}

			a := app("a", "Running", "")
			a.HostShutdownTimeout = "0"
			c := at(withInstances(formed(nodes(3), "node-1", "node-2", "node-3"), a), "node-1", node)

			act, got := action(envTarget(t, []*fake.Node{node}))
			began := time.Now()

			err := stepOf(t, powerOffPlan(c), "stop the apps of priority 0").Do(ctx, act)
			if !errors.Is(err, wantErr) || !reflect.DeepEqual(stopsOf(t, node), tc.puts) {
				t.Fatalf("Do = %v and the PUTs carry %+v, want %v and %+v", err, stopsOf(t, node), wantErr, tc.puts)
			}

			if !slices.EqualFunc(got.said, tc.said, strings.HasPrefix) {
				t.Fatalf("the step said %q, want lines that begin %q", got.said, tc.said)
			}

			if len(tc.puts) == 2 && time.Since(began) < deadline {
				t.Fatalf("the forced stop came after %s, want it once the clean stop's %s had passed", time.Since(began), deadline)
			}
		})
	}
}

// servedOnce makes node answer the first GET of a with it in status, last used at t0, and every later one with 404.
func servedOnce(node *fake.Node, status string) {
	var gets atomic.Int32

	node.HandleFunc("/1.0/instances/a", func(*http.Request) (int, any) {
		if gets.Add(1) > 1 {
			return http.StatusNotFound, "Instance not found"
		}

		return http.StatusOK, api.Instance{Name: "a", Project: "default", Status: status, LastUsedAt: t0}
	})
}

func TestStopPassesOverAnAppDeletedUnderIt(t *testing.T) {
	for n, deleted := range deletedUnder {
		node := fake.NewNode(t)
		node.Handle("/1.0", server("node-1", true))
		servedOnce(node, "Running")
		deleted(node)

		c := at(withInstances(formed(nodes(3), "node-1", "node-2", "node-3"), app("a", "Running", "")), "node-1", node)

		act, got := action(envTarget(t, []*fake.Node{node}))

		err := stepOf(t, powerOffPlan(c), "stop the apps of priority 0").Do(t.Context(), act)
		if err != nil || len(stopsOf(t, node)) != 1 {
			t.Fatalf("case %d: Do = %v and the PUTs carry %+v, want nil and one", n, err, stopsOf(t, node))
		}

		requireNames(t, "lines the step said", got.said, []string{"passed over default/a, Incus no longer has it"})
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
	requireFails(t, done(dark(nodes(3))), "the cluster wasn't read, so Virga can't tell whether the apps are stopped")
}

// named is a real cluster whose members are fakes at the names node-1.home and up, with the app a on node-1.
type named struct {
	nodes      []*fake.Node
	target     func() *module.Target
	state      string
	forget     func()                       // no name resolves after it
	poweredOff map[string]func() (int, any) // what a member answers to :poweroff, 200 without an entry
}

func newNamed(t *testing.T, n int) *named {
	t.Helper()

	h := &named{nodes: fake.NewCluster(t, n), state: t.TempDir(), forget: fake.Names(t), poweredOff: map[string]func() (int, any){}}

	var (
		entries []string
		members []api.ClusterMember
		stopped atomic.Bool
	)

	for i, node := range h.nodes {
		name := fmt.Sprintf("node-%d", i+1)

		m := member(name, node, "Online", "Fully operational")
		m.URL = strings.Replace(node.URL(), "127.0.0.1", name+".home", 1)

		entries, members = append(entries, m.URL), append(members, m)
	}

	a := func() api.Instance {
		status := api.Running
		if stopped.Load() {
			status = api.Stopped
		}

		return api.Instance{Name: "a", Project: "default", Type: "container", Location: "node-1", Status: status.String()}
	}

	for i, node := range h.nodes {
		answer := server(members[i].ServerName, true)
		answer.Environment.CertificateFingerprint = "f1"

		node.Handle("/1.0", answer)
		node.Handle("/1.0/cluster/members", members)
		node.Handle("/1.0/certificates", []api.Certificate{})
		node.HandleFunc("/1.0/instances", func(*http.Request) (int, any) { return http.StatusOK, []api.Instance{a()} })
		node.HandleFunc("/1.0/instances/a", func(*http.Request) (int, any) { return http.StatusOK, a() })
		node.Operation("/1.0/instances/a/state", nil)
		node.HandleFunc("/1.0/operations/state/wait", func(*http.Request) (int, any) {
			stopped.Store(true)

			return http.StatusOK, api.Operation{ID: "state", Status: api.Success.String(), StatusCode: api.Success}
		})
		listPools(node)

		node.Handle("/os/1.0", map[string]any{})
		node.HandleFunc("/os/1.0/system/:poweroff", func(*http.Request) (int, any) {
			answer, ok := h.poweredOff[members[i].ServerName]
			if !ok {
				return http.StatusOK, nil
			}

			return answer()
		})
	}

	cert, key := fake.ClientCertificate(t)
	h.target = func() *module.Target {
		return &module.Target{Name: "home", Entries: entries, ClientCertificate: cert, ClientKey: key, ServerCertificate: h.nodes[0].Certificate(), Keeper: engine.FileKeeper(h.state)}
	}

	return h
}

// changes is how many changes of the state of the instance name the members were asked for.
func (h *named) changes(name string) int {
	asked := 0
	for _, node := range h.nodes {
		asked += len(node.Bodies("/1.0/instances/" + name + "/state"))
	}

	return asked
}

// asEnv is an environment's target with target's entries as node-1, node-2 and on.
func asEnv(target *module.Target) *module.Target {
	env := &module.Target{Name: "test", Virtual: true, Insecure: true, ID: "env:test:1", Addresses: map[string]string{}, Keeper: target.Keeper}
	env.ClientCertificate, env.ClientKey = target.ClientCertificate, target.ClientKey

	for i, entry := range target.Entries {
		env.Addresses[fmt.Sprintf("node-%d", i+1)] = strings.TrimPrefix(entry, "https://")
	}

	return env
}

// powerOff runs a power-off of the cluster, or goes on with the operation resume, and is what it printed, its run's id and its error.
func (h *named) powerOff(t *testing.T, resume string) (string, string, error) {
	t.Helper()

	var out bytes.Buffer

	id, err := h.operate(t.Context(), t, &out, engine.Request{Resume: resume})

	return out.String(), id, err
}

// operate runs a power-off of the cluster as q says, printing to out, and is its run's id and its error.
func (h *named) operate(ctx context.Context, t *testing.T, out io.Writer, q engine.Request) (string, error) {
	t.Helper()

	q.Name, q.Intent = "cluster.poweroff", cluster.PowerOff.With(cluster.PowerOffArgs{})

	return h.run(ctx, t, out, q)
}

// run runs q on the cluster, printing to out, and is the run's id and its error.
func (h *named) run(ctx context.Context, t *testing.T, out io.Writer, q engine.Request) (string, error) {
	t.Helper()

	r, err := engine.Start(engine.Options{StateDir: h.state, Out: out, Target: h.target(), Modules: []module.Module{incusos.Module{}, cluster.Module{}}})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	q.Yes = true
	err = r.Operate(ctx, q)

	closed := r.Close()
	if closed != nil {
		t.Fatalf("Close: %v", closed)
	}

	return r.ID, err
}

// cutAnswers removes the answers from operation id's log, which one written before they were kept hasn't.
func (h *named) cutAnswers(t *testing.T, id string) {
	t.Helper()

	path := filepath.Join(h.state, "operations", id, "log.jsonl")

	log, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the operation's log: %v", err)
	}

	cut := regexp.MustCompile(`,"answer":"[^"]*"`).ReplaceAll(log, nil)
	if bytes.Equal(cut, log) {
		t.Fatalf("the operation's log has no answer to cut:\n%s", log)
	}

	err = os.WriteFile(path, cut, 0o600)
	if err != nil {
		t.Fatalf("cutting the operation's log: %v", err)
	}
}

// person carries a power-off out by hand, all of it while Virga first reads whether they continued.
type person func()

func (person) Pause() error   { return nil }
func (person) Unpause() error { return nil }

func (p person) Continued() (bool, error) {
	p()

	return true, nil
}

// onLine is an output that calls do at each line that has text.
type onLine struct {
	bytes.Buffer
	text string
	do   func()
}

func (w *onLine) Write(line []byte) (int, error) {
	if bytes.Contains(line, []byte(w.text)) {
		w.do()
	}

	return w.Buffer.Write(line)
}

func TestPowerOffByHand(t *testing.T) {
	cases := []struct {
		name    string
		person  func(h *named)
		waiting string // why the postcondition doesn't hold, "" when it does
	}{
		{"every member is off", func(h *named) { h.nodes[0].Stop(); h.nodes[1].Stop() }, ""},
		{"a member still answers", func(h *named) { h.nodes[0].Stop() }, "node-2 still answers at node-2.home"},
		{"no name resolves", func(h *named) { h.forget() }, "the name node-1.home doesn't resolve, so Virga can't tell whether node-1 is off"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newNamed(t, 2)

			// The postconditions have 5 minutes, and what they wait for shows at once.
			ctx, stop := context.WithCancel(t.Context())
			defer stop()

			out := &onLine{text: "wait postconditions: waiting", do: stop}
			_, err := h.operate(ctx, t, out, engine.Request{By: engine.ByHand{Env: person(func() { tc.person(h) })}})
			held := strings.Contains(out.String(), "post no member answers: ok")

			if tc.waiting == "" && (err != nil || !held) {
				t.Fatalf("Operate() = %v, want nil and the postcondition ok in\n%s", err, out)
			}

			if tc.waiting != "" && (err == nil || held || !strings.Contains(out.String(), "waiting, no member answers: "+tc.waiting)) {
				t.Fatalf("Operate() = %v, want an error and the postcondition waiting as %s in\n%s", err, tc.waiting, out)
			}
		})
	}
}

// stops answers a :poweroff with 200 and stops nodes, the last of them the one that answers.
func stops(nodes ...*fake.Node) func() (int, any) {
	return func() (int, any) {
		go func() {
			for _, node := range nodes {
				node.Stop()
			}
		}()

		return http.StatusOK, nil
	}
}

// boom answers a :poweroff with an error, which ends its step at once.
func boom() (int, any) {
	return http.StatusInternalServerError, "boom"
}

// saidOff are the lines of out that say a member, all of them or the operation is done.
func saidOff(out string) []string {
	lines := strings.Split(out, "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}

	return slices.DeleteFunc(lines, func(line string) bool {
		subject, status, _ := strings.Cut(line, ": ")
		said := status == "done" || status == "done already" || status == "ok"
		about := slices.ContainsFunc([]string{"step power off ", "wait nothing answers", "post ", "operation "}, func(prefix string) bool { return strings.HasPrefix(subject, prefix) })

		return !said || !about
	})
}

func TestPowerOffObservesNoClusterBetweenItsMembers(t *testing.T) {
	h := newNamed(t, 3)
	seen := make([]int, 3) // what each node had seen when node-1 was asked

	h.poweredOff["node-1"] = func() (int, any) {
		for i, node := range h.nodes {
			seen[i] = len(node.Requests())
		}

		return stops(h.nodes[0])()
	}

	h.poweredOff["node-2"] = stops(h.nodes[1])
	h.poweredOff["node-3"] = stops(h.nodes[2])

	out, id, err := h.powerOff(t, "")
	if err != nil {
		t.Fatalf("Operate() = %v, want nil", err)
	}

	requireNames(t, "lines that say off", saidOff(out), []string{
		"step power off node-1: done", "step power off node-2: done", "step power off node-3: done",
		"wait nothing answers at any member's address: done", "post no member answers: ok", "operation " + id + ": done",
	})

	// Every observation reads each node's GET /1.0.
	for i := 1; i < 3; i++ {
		for _, request := range h.nodes[i].Requests()[seen[i]:] {
			if strings.HasPrefix(request, "GET /1.0") {
				t.Errorf("node-%d was asked %s after node-1 was turned off, want no observation until every member is off", i+1, request)
			}
		}
	}
}

func TestPowerOffOfAMemberThatStaysOn(t *testing.T) {
	h := newNamed(t, 1)
	cluster.SetOffDeadline(t, 200*time.Millisecond)

	_, _, err := h.powerOff(t, "")

	requireFails(t, err, "step power off node-1", "didn't take effect within 200ms", "node-1 still answers at")
}

func TestAMemberNeverAskedIsNotOff(t *testing.T) {
	h := newNamed(t, 3)
	out := &onLine{text: "step stop the apps of priority 0: done", do: h.forget}

	_, err := h.operate(t.Context(), t, out, engine.Request{})

	requireNames(t, "lines that say off", saidOff(out.String()), []string{})
	requireFails(t, err, "step power off node-1", "lookup node-1.home")
}

func TestPowerOffEndsWhenTheNamesStopResolving(t *testing.T) {
	h := newNamed(t, 2)
	h.poweredOff["node-1"] = func() (int, any) {
		stops(h.nodes[0])()

		panic(http.ErrAbortHandler) // the answer is lost
	}

	h.poweredOff["node-2"] = func() (int, any) {
		h.forget()

		return http.StatusOK, nil
	}

	out, id, err := h.powerOff(t, "")
	if err != nil {
		t.Fatalf("with every member asked before the names stopped resolving Operate() = %v, want nil", err)
	}

	requireNames(t, "lines that say off", saidOff(out), []string{
		"step power off node-1: done", "step power off node-2: done", "wait nothing answers at any member's address: done", "post no member answers: ok", "operation " + id + ": done",
	})
}

func TestResumePowerOffWithoutTheNames(t *testing.T) {
	h := newNamed(t, 1)
	cluster.SetOffDeadline(t, 200*time.Millisecond)

	_, id, err := h.powerOff(t, "")
	requireFails(t, err, "step power off node-1", "node-1 still answers at")

	h.forget()

	out, _, err := h.powerOff(t, id)

	requireNames(t, "lines that say off", saidOff(out), []string{})
	requireFails(t, err, "the name node-1.home doesn't resolve, so Virga can't tell whether node-1 is off")
}

func TestResumePowerOffAsksAMemberThatDoesNotAnswer(t *testing.T) {
	h := newNamed(t, 2)
	h.poweredOff["node-1"] = boom

	_, id, err := h.powerOff(t, "")
	requireFails(t, err, "step power off node-1", "boom")

	h.poweredOff["node-1"] = stops(h.nodes[1], h.nodes[0])

	out, _, err := h.powerOff(t, id)

	requireNames(t, "lines that say off", saidOff(out), []string{"step power off node-1: done"})
	requireFails(t, err, "step power off node-2", "no route to node-2 answers", "connection refused")
}

// requireRefusedOver fails unless err refuses a resume by the gate that wants every member to answer, with text and nothing of node-1.
func requireRefusedOver(t *testing.T, err error, text string) {
	t.Helper()

	requireFails(t, err, "gate every member answers at its address: "+text)

	if !errors.Is(err, engine.ErrRefused) || strings.Contains(err.Error(), "node-1's address") {
		t.Fatalf("the resume's Operate() = %v, want it refused for node-2 alone", err)
	}
}

func TestResumePowerOffAfterARequestThatNeverLeft(t *testing.T) {
	h := newNamed(t, 2)
	h.poweredOff["node-1"] = stops(h.nodes[1], h.nodes[0])

	_, id, err := h.powerOff(t, "")
	requireFails(t, err, "step power off node-2", "no route to node-2 answers")

	_, _, err = h.powerOff(t, id)
	requireRefusedOver(t, err, "nothing answers at node-2's address")
}

func TestResumePowerOffAfterARefusedRequest(t *testing.T) {
	h := newNamed(t, 2)
	h.poweredOff["node-1"] = stops(h.nodes[0])
	h.poweredOff["node-2"] = boom

	_, id, err := h.powerOff(t, "")
	requireFails(t, err, "step power off node-2", "boom")

	h.nodes[1].Stop()

	_, _, err = h.powerOff(t, id)
	requireRefusedOver(t, err, "node-2 answered")
}

// loseList makes every member answer the list of the members with a 503, as one without a quorum does.
func (h *named) loseList() {
	for _, node := range h.nodes {
		node.HandleFunc("/1.0/cluster/members", func(*http.Request) (int, any) { return http.StatusServiceUnavailable, "RAFT cluster is unavailable" })
	}
}

func TestResumePowerOffWithoutAQuorum(t *testing.T) {
	// at is the target with the addresses of the members at alone.
	at := func(target *module.Target, members ...int) *module.Target {
		entries := target.Entries
		target.Entries = nil

		for _, i := range members {
			target.Entries = append(target.Entries, entries[i])
		}

		return target
	}

	for name, change := range map[string]func(target *module.Target) *module.Target{
		"a remote with every address": func(target *module.Target) *module.Target { return target },
		"a remote with node-3's":      func(target *module.Target) *module.Target { return at(target, 2) },
		"a remote with node-1's":      func(target *module.Target) *module.Target { return at(target, 0) },
		"an environment":              asEnv,
	} {
		t.Run(name, func(t *testing.T) {
			h := newNamed(t, 3)
			whole := h.target
			h.target = func() *module.Target { return change(whole()) }

			h.poweredOff["node-1"] = stops(h.nodes[0])
			h.poweredOff["node-2"] = stops(h.nodes[1])
			h.poweredOff["node-3"] = boom

			_, id, err := h.powerOff(t, "")
			requireFails(t, err, "step power off node-3", "boom")

			h.loseList() // the last of three has no quorum
			h.poweredOff["node-3"] = stops(h.nodes[2])

			out, _, err := h.powerOff(t, id)
			if err != nil {
				t.Fatalf("the resume with node-3 left alone = %v, want it done:\n%s", err, out)
			}

			requireNames(t, "lines that say off", saidOff(out), []string{
				"step power off node-1: done already", "step power off node-2: done already", // as listed
				"step power off node-1: done already", "step power off node-2: done already", "step power off node-3: done",
				"wait nothing answers at any member's address: done", "post no member answers: ok", "operation " + id + ": done",
			})

			if stopsOf(t, h.nodes[0]) == nil || len(h.nodes[2].Bodies("/1.0/instances/a/state")) > 0 {
				t.Errorf("the app was asked to stop %d times through node-1 and %d through node-3, want the first run's stop alone", len(stopsOf(t, h.nodes[0])), len(h.nodes[2].Bodies("/1.0/instances/a/state")))
			}
		})
	}
}

func TestResumePowerOffOnAnotherClusterWithoutAQuorum(t *testing.T) {
	h := newNamed(t, 3)
	whole := h.target

	h.poweredOff["node-1"] = stops(h.nodes[0])
	h.poweredOff["node-2"] = stops(h.nodes[1])
	h.poweredOff["node-3"] = boom

	_, id, err := h.powerOff(t, "")
	requireFails(t, err, "step power off node-3", "boom")

	// The machines are of the cluster f2 now, and so is the remote.
	other := fake.NewNode(t)
	answer := server("node-3", true)
	answer.Environment.CertificateFingerprint = "f2"

	h.loseList()
	h.nodes[2].Present(other)
	h.nodes[2].Handle("/1.0", answer)
	h.target = func() *module.Target {
		target := whole()
		target.ServerCertificate = other.Certificate()

		return target
	}

	asked := len(powerOffsAsked(h.nodes[2]))

	_, _, err = h.powerOff(t, id)
	requireFails(t, err, "answers as the cluster f2 and not as f1")

	if len(powerOffsAsked(h.nodes[2])) != asked {
		t.Errorf("node-3 of the cluster f2 was asked to power off by a resume of f1's power-off")
	}
}

// powerOffsAsked are the requests to power off that node saw.
func powerOffsAsked(node *fake.Node) []string {
	return slices.DeleteFunc(node.Requests(), func(r string) bool { return !strings.HasSuffix(r, "/system/:poweroff") })
}

// losingKeeper is a Keeper that calls lose once it saved a document.
type losingKeeper struct {
	module.Keeper
	lose func()
}

func (k losingKeeper) Save(ctx context.Context, id, name string, doc json.RawMessage) error {
	defer k.lose()

	return k.Keeper.Save(ctx, id, name, doc)
}

func TestPowerOffOfARealClusterThatLosesItsList(t *testing.T) {
	h := newNamed(t, 3)
	whole := h.target
	h.target = func() *module.Target {
		target := whole()
		target.Keeper = losingKeeper{target.Keeper, h.loseList}

		return target
	}

	for _, member := range []string{"node-1", "node-2", "node-3"} {
		h.poweredOff[member] = boom
	}

	_, _, err := h.powerOff(t, "")
	requireFails(t, err, "step stop the apps of priority 0", "the cluster didn't list its members")

	for _, node := range h.nodes {
		if slices.Contains(node.Requests(), "POST /os/1.0/system/:poweroff") {
			t.Errorf("a member was powered off with the app running, want none")
		}
	}
}

func TestPowerOffStopsNoAppUnseen(t *testing.T) {
	for name, tc := range map[string]struct {
		lose func(h *named)
		want string
	}{
		"no member gives the list": {(*named).loseList, "the cluster didn't list its members"},
		"no member answers as one": {func(h *named) {
			for _, node := range h.nodes {
				node.HandleFunc("/1.0", func(*http.Request) (int, any) { return http.StatusServiceUnavailable, "starting" })
			}
		}, "starting"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newNamed(t, 3)
			whole := h.target
			h.target = func() *module.Target {
				target := asEnv(whole())
				target.Keeper = losingKeeper{target.Keeper, func() { tc.lose(h) }}

				return target
			}

			for i, node := range h.nodes {
				h.poweredOff[fmt.Sprintf("node-%d", i+1)] = stops(node)
			}

			out, _, err := h.powerOff(t, "")
			requireFails(t, err, "step stop the apps of priority 0", tc.want)

			if strings.Contains(out, "step stop the apps of priority 0: done already") {
				t.Errorf("the run printed\n%s\nwant no app taken for stopped", out)
			}

			for _, node := range h.nodes {
				if len(powerOffsAsked(node)) > 0 {
					t.Errorf("a member was powered off with the app running, want none")
				}
			}
		})
	}
}

func TestAResumeSaysWhatARefusedPowerOffAnswered(t *testing.T) {
	const (
		goOn   = " to its power-off and doesn't answer now. Switch it on and resume the operation, or abandon it"
		silent = "nothing answers at node-2's address"
	)

	badGateway := func() (int, any) { return http.StatusBadGateway, "" }

	// neverLeaves makes node-2 answer no GET /os/1.0, by which the client finds its route, so the next run doesn't ask it.
	neverLeaves := func(t *testing.T, h *named, id string) {
		t.Helper()

		h.nodes[1].HandleFunc("/os/1.0", func(*http.Request) (int, any) { return http.StatusServiceUnavailable, "starting" })

		_, _, err := h.powerOff(t, id)
		requireFails(t, err, "step power off node-2", "no route to node-2 answers")
	}

	cases := []struct {
		name   string
		answer func() (int, any)
		before func(t *testing.T, h *named, id string) // what happens before node-2 goes off and the operation is resumed
		want   string
	}{
		{"a 502", badGateway, nil, "node-2 answered 502 Bad Gateway" + goOn},
		{"a 500 with a text", boom, nil, "node-2 answered 500 Internal Server Error boom" + goOn},
		{"a 502 and then a request that never left", badGateway, neverLeaves, "node-2 answered 502 Bad Gateway" + goOn},
		{"a log without the answer", badGateway, func(t *testing.T, h *named, id string) { t.Helper(); h.cutAnswers(t, id) }, silent},
		{"a name that doesn't resolve", badGateway, func(_ *testing.T, h *named, _ string) { h.forget() }, silent},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newNamed(t, 2)
			h.poweredOff["node-1"] = stops(h.nodes[0])
			h.poweredOff["node-2"] = tc.answer

			_, id, err := h.powerOff(t, "")
			requireFails(t, err, "step power off node-2")

			if tc.before != nil {
				tc.before(t, h, id)
			}

			h.nodes[1].Stop()

			_, _, err = h.powerOff(t, id)
			requireRefusedOver(t, err, tc.want)
		})
	}

	// The request alone that never left, though its GET was answered with an error.
	h := newNamed(t, 2)
	h.poweredOff["node-1"] = stops(h.nodes[0])

	h.nodes[1].HandleFunc("/os/1.0", func(*http.Request) (int, any) { return http.StatusServiceUnavailable, "starting" })

	_, id, err := h.powerOff(t, "")
	requireFails(t, err, "step power off node-2", "no route to node-2 answers")

	h.nodes[1].Stop()

	_, _, err = h.powerOff(t, id)
	requireRefusedOver(t, err, silent)
}

func TestResumePowerOffSkipsAMemberThatWentOff(t *testing.T) {
	h := newNamed(t, 2)
	h.poweredOff["node-1"] = func() (int, any) {
		stops(h.nodes[0])()

		panic(http.ErrAbortHandler) // the answer is lost
	}

	h.poweredOff["node-2"] = boom

	_, id, err := h.powerOff(t, "")
	requireFails(t, err, "step power off node-2", "boom")

	h.poweredOff["node-2"] = stops(h.nodes[1])
	asked := len(h.nodes[0].Requests())

	out, _, err := h.powerOff(t, id)
	if err != nil || len(h.nodes[0].Requests()) != asked {
		t.Fatalf("Operate() = %v after %d requests to node-1, want nil and none", err, len(h.nodes[0].Requests())-asked)
	}

	requireNames(t, "lines that say off", saidOff(out), []string{
		"step power off node-1: done already", // the plan's list, by its Done
		"step power off node-1: done already", // the run, by its probe
		"step power off node-2: done",
		"wait nothing answers at any member's address: done", "post no member answers: ok", "operation " + id + ": done",
	})
}

func TestACarriedPowerOffWithInstancesUnreadKeepsTheOlderList(t *testing.T) {
	c := poweredOn()
	cluster.From(c).Unread = "boom"
	cluster.From(c).Kept = &cluster.Kept{Stopped: []cluster.StoppedApp{entry("y", t0)}}

	for _, e := range powerOffPlan(c).Entries() {
		if e.Step != nil && e.Step.Keeps {
			t.Fatalf("the plan has the step %s, which would keep a list of unread instances", e.Name())
		}
	}
}
