package cluster_test

import (
	"testing"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/test/hooked"
)

// rebootPlan is the plan of member's reboot built from c, with the modules incusos, cluster and extra.
func rebootPlan(c *model.Cluster, member string, extra ...module.Module) *plan.Plan {
	p := plan.New(append([]module.Module{incusos.Module{}, cluster.Module{}}, extra...))
	incusos.Reboot.With(incusos.RebootArgs{Member: member}).Plan(p, c)

	return p
}

// postOf is the check of p's postcondition name.
func postOf(t *testing.T, p *plan.Plan, name string) model.Check {
	t.Helper()

	for _, post := range p.Posts() {
		if post.Name == name {
			return post.Check
		}
	}

	t.Fatalf("the plan has no postcondition %s, it has %v", name, namesOf(p.Posts()))

	return nil
}

// inStatus is i with status.
func inStatus(i cluster.Instance, status string) cluster.Instance {
	i.Status = status

	return i
}

// threeFormed is three formed members, Online.
func threeFormed() *model.Cluster {
	return formed(nodes(3), "node-1", "node-2", "node-3")
}

func TestRunsAgain(t *testing.T) {
	planned := withInstances(threeFormed(), on("web", "node-2"), inStatus(on("idle", "node-2"), "Stopped"), on("other", "node-1"))
	check := postOf(t, rebootPlan(planned, "node-2"), "what ran on node-2 runs again")

	err := check(withInstances(threeFormed(), on("web", "node-3"), inStatus(on("idle", "node-2"), "Stopped"), inStatus(on("other", "node-1"), "Stopped")))
	if err != nil {
		t.Fatalf("with web Running on node-3: %v, want it to hold", err)
	}

	requireFails(t, check(withInstances(threeFormed(), inStatus(on("web", "node-2"), "Stopped"))), "default/web is Stopped on node-2")
	requireFails(t, check(withInstances(threeFormed(), inStatus(on("idle", "node-2"), "Stopped"))), "default/web")

	unread := withInstances(threeFormed(), on("web", "node-2"))
	cluster.From(unread).Unread = "boom"
	requireFails(t, check(unread), "weren't read", "boom")

	err = check(withInstances(threeFormed(), inStatus(on("web", "node-2"), "Ready")))
	if err != nil {
		t.Errorf("with web Ready on node-2: %v, want it to hold", err)
	}

	ready := postOf(t, rebootPlan(withInstances(threeFormed(), inStatus(on("web", "node-2"), "Ready")), "node-2"), "what ran on node-2 runs again")
	requireFails(t, ready(withInstances(threeFormed(), inStatus(on("web", "node-2"), "Stopped"))), "default/web is Stopped on node-2")
}

func TestEvacuationNotes(t *testing.T) {
	db := on("db", "node-2")
	db.Evacuate = "stop"

	gone := inStatus(on("gone", "node-2"), "Stopped")
	gone.Evacuate = "force-stop"

	gpu := on("gpu", "node-2")
	gpu.FixedBy = []string{"gpu0"}

	nas := on("nas", "node-2")
	nas.Evacuate, nas.FixedBy = "migrate", []string{"share"}

	web := on("web", "node-2", "local")

	remote := on("api", "node-2", "linstor")

	c := withInstances(threeFormed(), web, remote, nas, gpu, gone, db, on("other", "node-1"))
	cluster.From(c).Drivers = map[string]cluster.Driver{"local": {Name: "zfs"}, "linstor": {Name: "linstor", Remote: true}}

	requireNames(t, "notes", rebootPlan(c, "node-2").Notes(), []string{
		"evacuating node-2 stops 1 instance until the restore, by its cluster.evacuate: default/db",
		"evacuating node-2 stops 1 instance until the restore, kept there by a device: default/gpu (device gpu0)",
		"1 instance on node-2 is stopped already and stays so: default/gone",
		"evacuating node-2 may fail on 1 instance, whose cluster.evacuate asks for a move that a device can't make: default/nas (device share)",
		"evacuating node-2 moves 1 instance to another member with a copy of its data on a local pool, and the restore copies it back: default/web (pool local)",
		"evacuating node-2 moves 1 instance to another member with nothing to copy: default/api",
	})
	requireSummary(t, rebootPlan(c, "node-2"), "reboots node-2",
		"node-2: 2 instances stop, and are down until it is restored, 2 instances move to other members and back, 1 of them with a copy of its data, 1 instance may fail to move")

	requireNames(t, "notes", rebootPlan(c, "node-3").Notes(), nil)
	requireSummary(t, rebootPlan(c, "node-3"), "reboots node-3", "node-3: no instance runs on it")

	stops := hooked.Module{Label: "a", Mode: func(on *model.Cluster, member string) (string, string) {
		if on != c || member != "node-2" {
			return "", ""
		}

		return "stop", "node-1's satellite is VERSION_MISMATCH"
	}}
	requireNames(t, "notes", rebootPlan(c, "node-2", stops).Notes(), []string{"evacuating node-2 stops every instance on it: node-1's satellite is VERSION_MISMATCH"})
	requireSummary(t, rebootPlan(c, "node-2", stops), "reboots node-2", "node-2: 5 instances stop, and are down until it is restored")

	cluster.From(c).PoolsUnread = "no pools"
	requireNames(t, "notes", rebootPlan(c, "node-2").Notes(), []string{"what evacuating node-2 moves and stops isn't known, the cluster's pools weren't read: no pools"})
	requireSummary(t, rebootPlan(c, "node-2"), "reboots node-2", "node-2: which of its instances stop and which move isn't known")

	cluster.From(c).Unread = "boom"
	requireNames(t, "notes", rebootPlan(c, "node-2").Notes(), []string{"what evacuating node-2 moves and stops isn't known, the cluster's instances weren't read: boom"})

	stopsAny := hooked.Module{Label: "a", Mode: func(*model.Cluster, string) (string, string) { return "stop", "it isn't known" }}
	requireSummary(t, rebootPlan(c, "node-2", stopsAny), "reboots node-2", "node-2: every instance on it stops, and is down until it is restored")
}

// requireSummary fails the test unless p's summary is the lines want.
func requireSummary(t *testing.T, p *plan.Plan, want ...string) {
	t.Helper()

	var lines []string

	for _, l := range p.Summaries() {
		text := l.Text
		if l.Caution {
			text = "caution: " + text
		}

		lines = append(lines, text)
	}

	requireNames(t, "lines of the summary", lines, want)
}

func TestTheSummaryOfAnEvacuationSaysWhatWasNotRead(t *testing.T) {
	const moves = "node-2: 1 instance moves to another member and back"

	c := withInstances(threeFormed(), on("web", "node-2", "linstor"))
	cluster.From(c).Drivers = map[string]cluster.Driver{"linstor": {Name: "linstor", Remote: true}}

	cluster.From(c).VolumesUnread = "boom"
	requireSummary(t, rebootPlan(c, "node-2"), "reboots node-2", moves, "caution: more of node-2's instances may be copied, since the pools' volumes weren't all listed")
	requireSummary(t, rebootPlan(c, "node-3"), "reboots node-3", "node-3: no instance runs on it")

	cluster.From(c).NetworksUnread = "boom"
	requireSummary(t, rebootPlan(c, "node-2"), "reboots node-2", moves,
		"caution: more of node-2's instances may be copied, since the pools' volumes weren't all listed",
		"caution: more of node-2's instances may stop, since the cluster's networks weren't read")

	stops := hooked.Module{Label: "a", Mode: func(*model.Cluster, string) (string, string) { return "stop", "it has to" }}
	requireSummary(t, rebootPlan(c, "node-2", stops), "reboots node-2", "node-2: 1 instance stops, and is down until it is restored")
}

func TestAMemberWhoseRebootIsOverIsNotSummedUp(t *testing.T) {
	c := withInstances(threeFormed(), on("web", "node-2"))

	p := plan.New([]module.Module{incusos.Module{}, cluster.Module{}})
	p.SetFinished(map[string]bool{"restore node-2": true})
	incusos.Reboot.With(incusos.RebootArgs{Member: "node-2"}).Plan(p, c)

	requireSummary(t, p, "reboots node-2")
}

func TestEvacuationNotesLeaveAStoppedInstance(t *testing.T) {
	gpu := inStatus(on("gpu", "node-2"), "Stopped")
	gpu.FixedBy, gpu.Autostart = []string{"gpu0"}, "true"

	boot := inStatus(on("boot", "node-2"), "Stopped")
	boot.Autostart = "true"

	c := withInstances(threeFormed(), inStatus(on("gone", "node-2", "data"), "Stopped"), gpu, boot)
	cluster.From(c).Drivers = map[string]cluster.Driver{"data": {Name: "zfs"}}

	requireNames(t, "notes", rebootPlan(c, "node-2").Notes(), []string{
		"2 instances on node-2 are stopped already and stay so: default/gone, default/gpu",
		"evacuating node-2 starts 1 stopped instance on the member it moves to, by its boot.autostart: default/boot",
		"evacuating node-2 moves 1 instance to another member with a copy of its data on a local pool, and the restore copies it back: default/gone (pool data)",
		"evacuating node-2 moves 1 instance to another member with nothing to copy: default/boot",
	})
}

func TestEvacuationNotesSayTheVolumesWerentListed(t *testing.T) {
	c := withInstances(threeFormed(), on("web", "node-2"))
	cluster.From(c).VolumesUnread = "pool local: boom"

	requireNames(t, "notes", rebootPlan(c, "node-2").Notes(), []string{
		"evacuating node-2 moves 1 instance to another member with nothing to copy: default/web",
		"the pools' volumes weren't all listed, so which instances a device keeps on node-2 and which are copied isn't known: pool local: boom",
	})

	cluster.From(c).VolumesUnread, cluster.From(c).NetworksUnread = "", "boom"
	requireNames(t, "notes", rebootPlan(c, "node-2").Notes(), []string{
		"evacuating node-2 moves 1 instance to another member with nothing to copy: default/web",
		"the networks of the cluster weren't read, so an instance on a bridge can stop where this says that it moves: boom",
	})
}

func TestStays(t *testing.T) {
	cases := []struct {
		evacuate string
		fixedBy  []string
		want     bool
	}{
		{"stop", nil, true},
		{"stateful-stop", nil, true},
		{"force-stop", nil, true},
		{"", []string{"gpu0"}, true},
		{"auto", []string{"gpu0"}, true},
		{"", nil, false},
		{"auto", nil, false},
		{"migrate", []string{"gpu0"}, false},
		{"live-migrate", []string{"gpu0"}, false},
	}

	for _, tc := range cases {
		got := cluster.Instance{Evacuate: tc.evacuate, FixedBy: tc.fixedBy}.StopsOnEvacuation()
		if got != tc.want {
			t.Fatalf("with cluster.evacuate %q and fixed_by %q StopsOnEvacuation = %t, want %t", tc.evacuate, tc.fixedBy, got, tc.want)
		}
	}
}
