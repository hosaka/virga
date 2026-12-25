package incusos_test

import (
	"slices"
	"strings"
	"testing"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/topology"
)

// recorded is a model a system test recorded of its virtual nodes, TestEnvCLI of one and TestClusterBootstrap of three.
func recorded(t *testing.T, file string) *model.Cluster {
	t.Helper()

	c, err := model.Load("../test/models/"+file, module.Codec([]module.Module{incusos.Module{}, cluster.Module{}}))
	if err != nil {
		t.Fatal(err)
	}

	return c
}

// requireHold fails the test unless every check holds on c.
func requireHold(t *testing.T, c *model.Cluster, checks map[string]model.Check) {
	t.Helper()

	for name, check := range checks {
		err := check(c)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func TestChecksOnRecordedModels(t *testing.T) {
	installed := recorded(t, "installed.json")
	requireHold(t, installed, map[string]model.Check{
		"Ready":             incusos.Ready,
		"NodeReady(node-1)": incusos.NodeReady("node-1"),
		"Diagnosable":       incusos.Diagnosable,
		"Trusted":           incusos.Trusted,
	})

	paused := recorded(t, "paused.json")
	requireFails(t, incusos.Ready(paused), "node-1 doesn't answer")
	requireFails(t, incusos.Diagnosable(paused), "node-1 doesn't answer")
	requireFails(t, incusos.Trusted(paused), "node-1 doesn't answer")

	fallback := recorded(t, "fallback.json")
	requireHold(t, fallback, map[string]model.Check{"Ready": incusos.Ready, "Trusted": incusos.Trusted})

	n := incusos.From(fallback).Nodes["node-1"]
	if n.Route != incusos.RouteFallback || !n.Fallback.Active || !n.Fallback.Persistent {
		t.Fatalf("node-1 answered by the %q route with its fallback listener %+v, want the fallback route, active and persistent", n.Route, n.Fallback)
	}

	// incus-osd asks Incus how it is, and Incus is stopped.
	if n.Applications["incus"].Unread == "" {
		t.Fatalf("incus on fallback.json is %+v, want it unread", n.Applications["incus"])
	}
}

// threeNodes are the nodes TestClusterBootstrap recorded.
var threeNodes = []string{"node-1", "node-2", "node-3"}

// plannedOn is the plan of pool on node, built from c.
func plannedOn(c *model.Cluster, node string, pool incusos.PoolSpec) *plan.Plan {
	p := plan.New(nil)
	incusos.StorageGates(p, c, node, []incusos.PoolSpec{pool})
	incusos.StorageSteps(p, c, node, []incusos.PoolSpec{pool}, nil)

	return p
}

// requireGatesHold fails the test unless every gate of p holds on c.
func requireGatesHold(t *testing.T, p *plan.Plan, c *model.Cluster) {
	t.Helper()

	for _, g := range p.Gates() {
		err := g.Check(c)
		if err != nil {
			t.Fatalf("the gate %s: %v, want it to hold", g.Name, err)
		}
	}
}

// onlyGate is the check of p's one gate.
func onlyGate(t *testing.T, p *plan.Plan) model.Check {
	t.Helper()

	if len(p.Gates()) != 1 {
		t.Fatalf("the plan has %d gates, want one", len(p.Gates()))
	}

	return p.Gates()[0].Check
}

// poolOn is a pool of one drive, by name and id.
func poolOn(pool, drive, id string) incusos.PoolSpec {
	return incusos.PoolSpec{Name: pool, Type: "zfs-raid0", Drives: []incusos.DriveSpec{{Name: drive, ID: id}}}
}

func TestDriveRuleOnRecordedModels(t *testing.T) {
	installed := recorded(t, "three-installed.json")

	for _, node := range threeNodes {
		requireGatesHold(t, plannedOn(installed, node, dataPool), installed)
	}

	// Pool local is on the boot drive, so a drive in another pool is found in clustered.json.
	root := incusos.DriveID(true, topology.Drive{Name: "root"})
	requireFails(t, onlyGate(t, plannedOn(installed, "node-1", poolOn("data", "root", root)))(installed), "boots the node")

	clustered := recorded(t, "clustered.json")
	requireFails(t, onlyGate(t, plannedOn(clustered, "node-1", poolOn("other", "data", dataID)))(clustered), "belongs to pool data")

	for _, node := range threeNodes {
		p := plannedOn(clustered, node, dataPool)
		requireGatesHold(t, p, clustered)

		if len(p.Entries()) != 2 {
			t.Fatalf("the storage steps of %s are %q, want the pool and its volume", node, stepNames(p))
		}

		for _, e := range p.Entries() {
			err := e.Step.Done(clustered)
			if err != nil {
				t.Fatalf("step %s on clustered.json: %v, want it done", e.Step.Name, err)
			}
		}
	}

	s := incusos.From(clustered)
	if len(s.Kept.Pools) != 3 {
		t.Fatalf("incusos kept %+v on clustered.json, want a pool on each of three nodes", s.Kept.Pools)
	}

	drives := s.Nodes["node-2"].Drives
	drives[slices.IndexFunc(drives, func(d incusos.Drive) bool { return d.ID == dataID })].MemberPool = ""

	notes := plannedOn(clustered, "node-2", dataPool).Notes()
	if !slices.ContainsFunc(notes, func(note string) bool { return strings.Contains(note, "node-2") }) {
		t.Fatalf("the notes are %q with node-2's drive free, want one naming node-2", notes)
	}
}

func TestUpdateRollsWhatIsStaged(t *testing.T) {
	c := recorded(t, "three-staged.json")
	s := incusos.From(c)

	// The mirror that offered the release is gone once the stage's test ends.
	for i, o := range s.Offers {
		s.Offers[i] = incusos.Offer{ServerURL: o.ServerURL, Channel: o.Channel, Unread: "connection refused"}
	}

	staged := s.Nodes["node-1"].NextRelease

	release, unknown, err := incusos.Target(c)
	if staged == "" || release != staged || unknown || err != nil {
		t.Fatalf("the target on three-staged.json is %q, unknown %v, %v, want %q, which node-1 has staged", release, unknown, err, staged)
	}

	for _, node := range threeNodes {
		if s.Nodes[node].NextRelease != staged || s.Nodes[node].Release == staged {
			t.Fatalf("%s runs %s and has staged %s, want it to have staged %s", node, s.Nodes[node].Release, s.Nodes[node].NextRelease, staged)
		}
	}

	p := updatePlan(c, incusos.UpdateArgs{}, nil)
	requireGatesHold(t, p, c)

	if len(stepsNamed(p, "check ")) > 0 {
		t.Fatalf("the update's plan on three-staged.json checks %q, want no member checked", stepsNamed(p, "check "))
	}

	reboots := stepsNamed(p, "reboot ")
	slices.Sort(reboots)
	requireNames(t, "reboot steps", reboots, []string{"reboot node-1", "reboot node-2", "reboot node-3"})
}
