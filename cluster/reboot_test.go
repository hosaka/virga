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
		"evacuating node-2 stops default/db, as their cluster.evacuate says, and the restore starts them",
		"evacuating node-2 stops default/gpu (device gpu0), which a device keeps on node-2, and the restore starts them",
		"default/gone is stopped already and stays so, the restore starts only what ran",
		"evacuating node-2 may fail on default/nas (device share), whose cluster.evacuate asks for a move that a device can't make",
		"evacuating node-2 moves default/web (pool local) to another member with a copy of their data on a local pool, and the restore copies them back",
		"evacuating node-2 moves default/api, whose volumes are on remote pools",
	})

	requireNames(t, "notes", rebootPlan(c, "node-3").Notes(), []string{"no instance is on node-3, so evacuating it moves and stops nothing"})

	stops := hooked.Module{Label: "a", Mode: func(on *model.Cluster, member string) (string, string) {
		if on != c || member != "node-2" {
			return "", ""
		}

		return "stop", "node-1's satellite is VERSION_MISMATCH"
	}}
	requireNames(t, "notes", rebootPlan(c, "node-2", stops).Notes(), []string{"evacuating node-2 stops every instance on it: node-1's satellite is VERSION_MISMATCH"})

	cluster.From(c).PoolsUnread = "no pools"
	requireNames(t, "notes", rebootPlan(c, "node-2").Notes(), []string{"the cluster's pools weren't read, so what evacuating node-2 moves and stops is unknown: no pools"})

	cluster.From(c).Unread = "boom"
	requireNames(t, "notes", rebootPlan(c, "node-2").Notes(), []string{"the cluster's instances weren't read, so what evacuating node-2 moves and stops is unknown: boom"})
}

func TestEvacuationNotesLeaveAStoppedInstance(t *testing.T) {
	gpu := inStatus(on("gpu", "node-2"), "Stopped")
	gpu.FixedBy, gpu.Autostart = []string{"gpu0"}, "true"

	boot := inStatus(on("boot", "node-2"), "Stopped")
	boot.Autostart = "true"

	c := withInstances(threeFormed(), inStatus(on("gone", "node-2", "data"), "Stopped"), gpu, boot)
	cluster.From(c).Drivers = map[string]cluster.Driver{"data": {Name: "zfs"}}

	requireNames(t, "notes", rebootPlan(c, "node-2").Notes(), []string{
		"default/gone, default/gpu are stopped already and stay so, the restore starts only what ran",
		"evacuating node-2 starts default/boot, stopped now, on the member they move to, as their boot.autostart says",
		"evacuating node-2 moves default/gone (pool data) to another member with a copy of their data on a local pool, and the restore copies them back",
		"evacuating node-2 moves default/boot, whose volumes are on remote pools",
	})
}

func TestEvacuationNotesSayTheVolumesWerentListed(t *testing.T) {
	c := withInstances(threeFormed(), on("web", "node-2"))
	cluster.From(c).VolumesUnread = "pool local: boom"

	requireNames(t, "notes", rebootPlan(c, "node-2").Notes(), []string{
		"evacuating node-2 moves default/web, whose volumes are on remote pools",
		"the pools' volumes weren't all listed, so which instances a device keeps on node-2 and which are copied isn't known: pool local: boom",
	})

	cluster.From(c).VolumesUnread, cluster.From(c).NetworksUnread = "", "boom"
	requireNames(t, "notes", rebootPlan(c, "node-2").Notes(), []string{
		"evacuating node-2 moves default/web, whose volumes are on remote pools",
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
		got := cluster.Instance{Evacuate: tc.evacuate, FixedBy: tc.fixedBy}.Stays()
		if got != tc.want {
			t.Fatalf("with cluster.evacuate %q and fixed_by %q Stays = %t, want %t", tc.evacuate, tc.fixedBy, got, tc.want)
		}
	}
}
