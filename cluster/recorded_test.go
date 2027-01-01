package cluster_test

import (
	"slices"
	"strings"
	"testing"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
)

// recorded is a model a system test recorded of its virtual nodes, TestEnvCLI of one, TestClusterBootstrap and TestClusterRemoveAndRejoin of three.
func recorded(t *testing.T, file string) *model.Cluster {
	t.Helper()

	c, err := model.Load("../test/models/"+file, module.Codec([]module.Module{incusos.Module{}, cluster.Module{}}))
	if err != nil {
		t.Fatal(err)
	}

	return c
}

// stepsDone are the names of p's steps that have a Done, those it holds for on c and the others.
func stepsDone(p *plan.Plan, c *model.Cluster) (done, left []string) {
	for _, e := range p.Entries() {
		switch {
		case e.Step == nil || e.Step.Done == nil:
		case e.Step.Done(c) == nil:
			done = append(done, e.Step.Name)
		default:
			left = append(left, e.Step.Name)
		}
	}

	return done, left
}

// requireDone fails the test unless every step of p that has a Done is done on c.
func requireDone(t *testing.T, p *plan.Plan, c *model.Cluster) {
	t.Helper()

	_, left := stepsDone(p, c)
	if len(left) > 0 {
		t.Fatalf("the steps %q aren't done", left)
	}
}

func TestALostMembersInstanceIsMarked(t *testing.T) {
	lost := 0

	for _, i := range cluster.From(recorded(t, "lost.json")).Instances {
		onLost := i.Member == "node-1"
		if i.ConfigUnread != onLost {
			t.Fatalf("%s on %s has ConfigUnread %t, want %t", i.Name, i.Member, i.ConfigUnread, onLost)
		}

		if onLost {
			lost++
		}
	}

	if lost == 0 {
		t.Fatal("lost.json has no instance on node-1")
	}
}

func TestDecideOnRecordedModels(t *testing.T) {
	installed := recorded(t, "three-installed.json")

	p := bootstrapPlan(installed, cluster.BootstrapArgs{})
	requireHold(t, p.Gates(), installed)

	done, _ := stepsDone(p, installed)
	if len(done) > 0 {
		t.Fatalf("the steps %q are done on three-installed.json, want none", done)
	}

	err := p.Validate()
	if err != nil {
		t.Fatalf("the plan of bootstrap on three-installed.json: %v", err)
	}

	join := joinPlan(installed, cluster.JoinArgs{Node: "node-3"})
	requireFails(t, gateOf(t, join, "the cluster is formed")(installed), "no cluster is formed")

	founded := recorded(t, "founded.json")

	p = bootstrapPlan(founded, cluster.BootstrapArgs{})
	requireHold(t, p.Gates(), founded)

	for step, want := range map[string]bool{"form the cluster on node-1": true, "create pool data": true, "join node-2": false} {
		err := stepOf(t, p, step).Done(founded)
		if (err == nil) != want {
			t.Fatalf("step %s on founded.json: Done is %v, want it to hold %t", step, err, want)
		}
	}

	requireHold(t, joinPlan(founded, cluster.JoinArgs{Node: "node-2"}).Gates(), founded)

	// node-1 formed the cluster, and node-2 would form a second one, on a first run and on a resume of a run planned before.
	for _, from := range []*model.Cluster{founded, installed} {
		p = bootstrapPlan(from, cluster.BootstrapArgs{Founder: "node-2"})
		requireFails(t, gateOf(t, p, "node-2 founds the cluster")(founded), "node-1", "node-2", "--founder")
	}

	clustered := recorded(t, "clustered.json")

	p = bootstrapPlan(clustered, cluster.BootstrapArgs{})
	requireHold(t, p.Gates(), clustered)
	requireDone(t, p, clustered)
	requireHold(t, p.Posts(), clustered)

	join = joinPlan(clustered, cluster.JoinArgs{Node: "node-3"})
	err = gateOf(t, join, "node node-3 can join")(clustered)
	if err != nil {
		t.Fatalf("the gate node node-3 can join on clustered.json: %v, want it to hold", err)
	}

	requireDone(t, join, clustered)

	p = bootstrapPlan(clustered, cluster.BootstrapArgs{Founder: "node-2"})
	requireHold(t, p.Gates(), clustered)
	requireDone(t, p, clustered)

	// node-3's own Incus says it isn't clustered, and the cluster still has a member of its name.
	s := cluster.From(clustered)
	n := s.Nodes["node-3"]
	n.Clustered = false
	s.Nodes["node-3"] = n

	join = joinPlan(clustered, cluster.JoinArgs{Node: "node-3"})
	requireFails(t, gateOf(t, join, "node node-3 can join")(clustered), "virga cluster remove node-3")
}

func TestChecksOnRecordedModels(t *testing.T) {
	installed := recorded(t, "installed.json")
	requireError(t, cluster.Healthy(installed), "no cluster is formed")

	n := cluster.From(installed).Nodes["node-1"]
	if n != (cluster.Node{Answers: true}) {
		t.Fatalf("node-1 on installed.json is %+v, want it answering and not clustered", n)
	}

	paused := recorded(t, "paused.json")

	n = cluster.From(paused).Nodes["node-1"]
	if n.Answers {
		t.Fatalf("node-1 answers on paused.json: %+v", n)
	}

	fallback := recorded(t, "fallback.json")

	// A refused connection is what tells a stopped Incus from a node that doesn't answer at all.
	n = cluster.From(fallback).Nodes["node-1"]
	if n.Answers || !strings.Contains(n.Unread, "connection refused") {
		t.Fatalf("node-1 on fallback.json is %+v, want its Incus stopped", n)
	}

	for file, c := range map[string]*model.Cluster{"installed.json": installed, "paused.json": paused, "fallback.json": fallback} {
		err := cluster.MemberIs("node-1", cluster.Online)(c)
		if err == nil || err.Error() != "node-1 isn't a member" {
			t.Fatalf("MemberIs(node-1, Online) on %s = %v, want node-1 isn't a member", file, err)
		}
	}
}

func TestRemoveOnRecordedModels(t *testing.T) {
	lost := recorded(t, "lost.json")

	p := removePlan(lost, "node-1")
	requireHold(t, p.Gates(), lost)

	remove := stepOf(t, p, "remove node-1")
	if remove.Done(lost) == nil {
		t.Fatal("remove node-1 is done on lost.json, want it not done")
	}

	// A resume plans from the model before the removal and finds node-1 gone.
	removed := recorded(t, "removed.json")
	requireHold(t, p.Gates(), removed)

	err := remove.Done(removed)
	if err != nil {
		t.Fatalf("remove node-1 on removed.json: %v, want it done", err)
	}

	requireHold(t, p.Posts(), removed)

	p = removePlan(removed, "node-1")
	requireFails(t, gateOf(t, p, "node-1 is lost")(removed), "node-1 isn't a member of the cluster")
}

func TestPowerOnRecordedModels(t *testing.T) {
	clustered := recorded(t, "clustered.json")

	p := powerOffPlan(clustered)
	requireHold(t, p.Gates(), clustered)

	var off []string

	for _, name := range entryNames(p) {
		if strings.HasPrefix(name, "power off ") {
			off = append(off, name)
		}
	}

	leader := ""

	for name, m := range clustered.Members {
		if slices.Contains(m.Roles, "database-leader") {
			leader = name
		}
	}

	if leader == "" || len(off) != len(clustered.Members) || off[len(off)-1] != "power off "+leader {
		t.Fatalf("the power-off steps on clustered.json are %q, want one per member, the database leader %q last", off, leader)
	}

	done, _ := stepsDone(p, clustered)
	if len(done) > 0 {
		t.Fatalf("the steps %q of poweroff are done on clustered.json, want none", done)
	}

	err := p.Validate()
	if err != nil {
		t.Fatalf("the plan of poweroff on clustered.json: %v", err)
	}

	p = powerOnPlan(clustered, cluster.PowerOnArgs{})
	requireHold(t, p.Gates(), clustered)

	err = waitOf(t, p, "every member is online and answers for its pools").Check(clustered)
	if err != nil {
		t.Fatalf("every member is online and answers for its pools on clustered.json: %v, want it to hold", err)
	}

	starts := slices.DeleteFunc(entryNames(p), func(name string) bool { return !strings.HasPrefix(name, "start the apps") })
	if len(starts) > 0 || len(p.Notes()) != 1 || !strings.Contains(p.Notes()[0], "--all-stopped") {
		t.Fatalf("poweron on clustered.json has the start steps %q and the notes %q, want none and one that names --all-stopped", starts, p.Notes())
	}

	installed := recorded(t, "three-installed.json")
	requireFails(t, gateOf(t, powerOffPlan(installed), "a cluster to power off")(installed), "no cluster is formed")
	requireFails(t, gateOf(t, powerOnPlan(installed, cluster.PowerOnArgs{}), "the cluster is formed and its instances were read")(installed), "no cluster is formed")
}
