package cluster_test

import (
	"testing"
	"time"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/test/hooked"
)

// t0 is when Incus last started an instance of the tests.
var t0 = time.Date(2026, 10, 24, 8, 0, 0, 0, time.UTC)

// withInstances is c with instances added to the cluster's part.
func withInstances(c *model.Cluster, instances ...cluster.Instance) *model.Cluster {
	s := cluster.From(c)
	s.Instances = append(s.Instances, instances...)

	return c
}

// refs are the instances as <project>/<name>.
func refs(instances []cluster.Instance) []string {
	var names []string
	for _, i := range instances {
		names = append(names, i.Project+"/"+i.Name)
	}

	return names
}

func TestApps(t *testing.T) {
	c := withInstances(formed(nodes(3), "node-1", "node-2", "node-3"),
		cluster.Instance{Project: "infra", Name: "a", Status: "Running"},
		cluster.Instance{Project: "default", Name: "ctl", Status: "Running"},
		cluster.Instance{Project: "default", Name: "a", Status: "Stopped"},
	)

	named := hooked.Module{Label: "i", Infra: []cluster.Instance{{Project: "default", Name: "ctl"}}}

	p := plan.New([]module.Module{incusos.Module{}, cluster.Module{}, named})
	requireNames(t, "apps", refs(cluster.Apps(p, c)), []string{"default/a", "infra/a"})

	p = plan.New([]module.Module{incusos.Module{}, cluster.Module{}})
	requireNames(t, "apps", refs(cluster.Apps(p, c)), []string{"default/a", "default/ctl", "infra/a"})
}

func TestInfrastructureOf(t *testing.T) {
	c := withInstances(formed(nodes(3), "node-1", "node-2", "node-3"),
		cluster.Instance{Project: "infra", Name: "central", Status: "Stopped"},
		cluster.Instance{Project: "default", Name: "app", Status: "Running"},
		cluster.Instance{Project: "default", Name: "ctl", Status: "Running", Networks: []string{"lan"}},
	)

	p := plan.New([]module.Module{
		incusos.Module{},
		cluster.Module{},
		hooked.Module{Label: "i", Infra: []cluster.Instance{{Project: "infra", Name: "central"}, {Project: "default", Name: "gone"}}},
		hooked.Module{Label: "j", Infra: []cluster.Instance{{Project: "default", Name: "ctl"}, {Project: "infra", Name: "central"}}},
	})

	got := cluster.InfrastructureOf(p, c)
	requireNames(t, "infrastructure", refs(got), []string{"default/ctl", "infra/central"})
	requireNames(t, "controller's networks, as the cluster has them", got[0].Networks, []string{"lan"})

	p = plan.New([]module.Module{incusos.Module{}, cluster.Module{}})
	requireNames(t, "infrastructure no module names", refs(cluster.InfrastructureOf(p, c)), nil)
}

func TestIsRunning(t *testing.T) {
	for status, want := range map[string]bool{"Running": true, "Ready": true, "Frozen": false, "Starting": false, "Stopping": false, "Stopped": false, "Error": false, "": false} {
		if cluster.IsRunning(status) != want {
			t.Errorf("an instance that is %q runs: %t, want %t", status, !want, want)
		}
	}
}

func TestCounts(t *testing.T) {
	e := cluster.StoppedApp{Project: "default", Name: "a", LastUsed: t0}

	app := func(status string, lastUsed time.Time) *cluster.Instance {
		return &cluster.Instance{Project: "default", Name: "a", Status: status, LastUsed: lastUsed}
	}

	cases := []struct {
		app  *cluster.Instance
		want bool
	}{
		{nil, false},
		{app("Running", t0), false},
		{app("Stopped", t0.Add(time.Hour)), false},
		{app("Stopped", t0), true},
		{app("Stopped", t0.In(time.FixedZone("CET", 3600))), true},
	}

	for _, tc := range cases {
		if e.Counts(tc.app) != tc.want {
			t.Fatalf("the entry %+v counts for %+v: %t, want %t", e, tc.app, !tc.want, tc.want)
		}
	}
}

func TestCountsAnEntryWithNoLastUse(t *testing.T) {
	e := cluster.StoppedApp{Project: "default", Name: "a"}
	t1 := t0.Add(time.Hour)

	cases := []struct {
		app  *cluster.Instance
		want bool
	}{
		{nil, false},
		{&cluster.Instance{Project: "default", Name: "a", Status: "Running", LastUsed: t1}, false},
		{&cluster.Instance{Project: "default", Name: "a", Status: "Stopped", LastUsed: t1}, true},
	}

	for _, tc := range cases {
		if e.Counts(tc.app) != tc.want {
			t.Fatalf("the entry %+v with no last use counts for %+v: %t, want %t", e, tc.app, !tc.want, tc.want)
		}
	}
}
