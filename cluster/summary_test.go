package cluster_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/test/hooked"
)

// sectionsOf are p's sections, each with how many entries it has.
func sectionsOf(p *plan.Plan) []string {
	var found []string
	for _, s := range p.Sections() {
		found = append(found, fmt.Sprintf("%s %d", s.Title, len(s.Entries)))
	}

	return found
}

func TestABootstrapIsPlannedByNode(t *testing.T) {
	a := cluster.BootstrapArgs{Wipe: []string{"node-2:data"}}

	p := bootstrapPlan(realNodes(3), a)
	founding, joins, last := len(entryNames(p))-2*len(joining("node-2"))-1-2, len(joining("node-2")), 2

	requireNames(t, "sections", sectionsOf(p), []string{
		fmt.Sprintf("node-1 %d", founding), fmt.Sprintf("node-2 %d", joins+1), fmt.Sprintf("node-3 %d", joins), fmt.Sprintf("after the last join %d", last),
	})
	requireSummary(t, p, "forms a cluster of node-1, node-2, node-3, founded by node-1", "caution: wipes the drive data of node-2 with everything on it")

	resumed := plan.New([]module.Module{incusos.Module{}, cluster.Module{}})
	resumed.SetFinished(map[string]bool{"wipe node-2:data": true})
	cluster.Bootstrap.With(a).Plan(resumed, realNodes(3))
	requireSummary(t, resumed, "forms a cluster of node-1, node-2, node-3, founded by node-1")

	requireSummary(t, bootstrapPlan(nodes(1), cluster.BootstrapArgs{}), "forms a cluster of node-1 alone")
}

func TestTheHooksOfAFormedClusterHaveASection(t *testing.T) {
	p := plan.New([]module.Module{incusos.Module{}, cluster.Module{}, hooked.Module{Label: "a"}})
	cluster.Bootstrap.With(cluster.BootstrapArgs{}).Plan(p, nodes(2))

	titles := map[string]bool{}
	for _, s := range p.Sections() {
		titles[s.Title] = true
	}

	if !titles["on the formed cluster"] {
		t.Errorf("the sections are %q, want one for what a module does on the formed cluster", sectionsOf(p))
	}
}

func TestTheSummaryOfAJoin(t *testing.T) {
	c := formed(nodes(3), "node-1", "node-2")
	requireSummary(t, joinPlan(c, cluster.JoinArgs{Node: "node-3"}), "joins node-3 to the cluster of node-1, node-2")
	requireSummary(t, joinPlan(c, cluster.JoinArgs{Node: "node-3", Wipe: []string{"node-3:data"}}),
		"joins node-3 to the cluster of node-1, node-2", "caution: wipes the drive data of node-3 with everything on it")
}

func TestTheSummaryOfAJoinCautionsOfThePoolsThatItDeletes(t *testing.T) {
	const (
		joins   = "joins node-3 to the cluster of node-1"
		general = "caution: deletes each unused pool in node-3's own Incus that the cluster module answers the join for, which destroys the data there. Only a pool that has the driver zfs and a dataset as its source is deleted"
	)

	data, scratch := cluster.OwnPool{Name: "data", Driver: "zfs", Source: "data/incus"}, cluster.OwnPool{Name: "scratch", Driver: "zfs"}

	for name, tc := range map[string]struct {
		pools    []cluster.OwnPool // nil when they weren't read
		unlisted bool              // whether the model lacks the cluster's drivers
		member   bool
		resumed  bool
		finished string
		want     []string
	}{
		"data and scratch":                                {pools: []cluster.OwnPool{data, scratch}, want: []string{joins, "caution: deletes the pool data in node-3's own Incus, which destroys the data there"}},
		"data and local":                                  {pools: []cluster.OwnPool{data, {Name: "local", Driver: "zfs", Source: "local/incus"}}, want: []string{joins, "caution: deletes the pools data and local in node-3's own Incus, which destroys the data there"}},
		"data on linstor":                                 {pools: []cluster.OwnPool{{Name: "data", Driver: "linstor", Source: "data"}}, want: []string{joins}},
		"data on a driver that the model lacks":           {pools: []cluster.OwnPool{data}, unlisted: true, want: []string{joins, general}},
		"data in use on that driver":                      {pools: []cluster.OwnPool{{Name: "data", Driver: "zfs", Source: "data/incus", UsedBy: []string{"/1.0/instances/web"}}}, unlisted: true, want: []string{joins}},
		"data on dir, which the model lacks":              {pools: []cluster.OwnPool{{Name: "data", Driver: "dir", Source: "/srv/data"}}, want: []string{joins}},
		"data on a whole pool":                            {pools: []cluster.OwnPool{{Name: "data", Driver: "zfs", Source: "data"}}, want: []string{joins}},
		"data without a source":                           {pools: []cluster.OwnPool{{Name: "data", Driver: "zfs"}}, want: []string{joins}},
		"scratch alone":                                   {pools: []cluster.OwnPool{scratch}, want: []string{joins}},
		"pools that weren't read":                         {want: []string{joins, general}},
		"none before the failed join":                     {pools: []cluster.OwnPool{}, resumed: true, want: []string{joins, general}},
		"data before the failed join":                     {pools: []cluster.OwnPool{data}, resumed: true, want: []string{joins, general}},
		"data before a join that an earlier run finished": {pools: []cluster.OwnPool{data}, resumed: true, finished: "join node-3", want: []string{joins}},
		"none as the node was a member":                   {member: true, resumed: true, want: []string{joins}},
	} {
		c := twoPools(t)
		delete(cluster.From(c).OwnPools, "node-3")

		if tc.pools != nil {
			cluster.From(c).OwnPools["node-3"] = tc.pools
		}

		if tc.unlisted {
			cluster.From(c).Drivers = nil
		}

		if tc.member {
			memberAs(c, "node-3", cluster.Online, true)
		}

		p := plan.New([]module.Module{incusos.Module{}, cluster.Module{}})
		p.SetResumed(tc.resumed)
		p.SetFinished(map[string]bool{tc.finished: true})
		cluster.Join.With(cluster.JoinArgs{Node: "node-3"}).Plan(p, c)

		t.Run(name, func(t *testing.T) { requireSummary(t, p, tc.want...) })
	}

	// A bootstrap is planned before the cluster has a driver to tell.
	const forms = "forms a cluster of node-1, node-2, node-3, founded by node-1"

	c := nodes(3)
	cluster.From(c).OwnPools["node-3"] = []cluster.OwnPool{data}
	requireSummary(t, bootstrapPlan(c, cluster.BootstrapArgs{}), forms, general)
	requireSummary(t, resumedBootstrap(c), forms, strings.ReplaceAll(general, "node-3", "node-2"), general)
}

func TestTheSummaryOfARemoval(t *testing.T) {
	const removes = "removes node-1 from the cluster by force"

	c := lost(voters(), "node-1")
	requireSummary(t, removePlan(c, "node-1"), removes)

	withInstances(c, on("a", "node-1"), on("b", "node-1"), on("c", "node-2"))
	cluster.From(c).Volumes = []cluster.Volume{{Project: "default", Name: "v", Pool: "local", Member: "node-1"}}
	requireSummary(t, removePlan(c, "node-1"), removes, "caution: deletes 2 instances and 1 custom volume from the cluster, and what node-1's local pools have of them is lost")

	cluster.From(c).Volumes = nil
	requireSummary(t, removePlan(c, "node-1"), removes, "caution: deletes 2 instances from the cluster, and what node-1's local pools have of them is lost")

	const unlisted = "caution: which custom volumes on node-1 it deletes isn't known, since the pools' volumes weren't all listed"

	cluster.From(c).VolumesUnread = "boom"
	requireSummary(t, removePlan(c, "node-1"), removes, "caution: deletes 2 instances from the cluster, and what node-1's local pools have of them is lost", unlisted)

	empty := lost(voters(), "node-1")
	cluster.From(empty).VolumesUnread = "boom"
	requireSummary(t, removePlan(empty, "node-1"), removes, unlisted)

	cluster.From(c).Unread = "boom"
	requireSummary(t, removePlan(c, "node-1"), removes, "caution: what it deletes with node-1 isn't known")
}

func TestAPowerOffIsPlannedInTwoParts(t *testing.T) {
	c := poweredOn()

	p := powerOffPlan(c)
	requireNames(t, "sections", sectionsOf(p), []string{"stop the apps 3", "power off the members 4"})
	requireSummary(t, p, "stops 3 apps, then powers off node-1, node-3, node-2")

	began := powerOffPlan(c, "note the running apps", "stop the apps of priority 10", "stop the apps of priority 0", "power off node-1")
	requireSummary(t, began, "powers off node-1, node-3, node-2")

	idle := withInstances(formed(nodes(1), "node-1"), app("a", api.Stopped.String(), ""))
	requireSummary(t, powerOffPlan(idle), "no app runs, powers off node-1")

	cluster.From(idle).Unread = "boom"
	requireSummary(t, powerOffPlan(idle), "stops the apps, which weren't read, then powers off node-1")
	requireNames(t, "notes without the instances", powerOffPlan(idle).Notes(), []string{"which apps it stops isn't known, the cluster's instances weren't read: boom", "no module names any infrastructure"})

	silent := poweredOn()
	silent.Server = nil
	requireSummary(t, powerOffPlan(silent), "stops the apps, which weren't read, then powers off node-1, node-3, node-2")
}

func TestAPowerOnIsPlannedInTwoParts(t *testing.T) {
	p := powerOnPlan(poweredOff(), cluster.PowerOnArgs{})
	requireNames(t, "sections", sectionsOf(p), []string{" 0", "bring the members and the infrastructure back 3", "start the apps 3"})
	requireSummary(t, p, "waits for every member, then starts 2 apps")

	nothing := formed(nodes(1), "node-1")
	requireSummary(t, powerOnPlan(nothing, cluster.PowerOnArgs{}), "waits for every member and starts no app")

	cluster.From(nothing).Unread = "boom"
	requireSummary(t, powerOnPlan(nothing, cluster.PowerOnArgs{}), "waits for every member, then starts the apps, which weren't read")
}
