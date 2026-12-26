package incusos_test

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/test/hooked"
)

// hookedRolled are the entries of one member's reboot with the moments of hooked a.
func hookedRolled(member string) []string {
	return []string{
		"step a before reboot " + member,
		"wait every member but " + member + " is online",
		"step evacuate " + member,
		"wait every member but " + member + " is still up",
		"step reboot " + member,
		"wait " + member + " is ready and back in the cluster",
		"wait " + member + " and the others reach each other",
		"step a after reboot " + member,
		"step restore " + member,
		"step a after the restore of " + member,
	}
}

// hookedUpdated are hookedRolled in an update to B.
func hookedUpdated(member string) []string {
	return append(hookedRolled(member), "wait "+member+" runs B")
}

func TestUpdateHooks(t *testing.T) {
	a := hooked.Module{Label: "a", Log: &hooked.Log{}}
	p := updatePlan(updatable(t), incusos.UpdateArgs{}, nil, a)

	requireNames(t, "entries", entryKinds(p), slices.Concat([]string{
		"step a before staging",
		"step a before check node-1", "step check node-1", "wait node-1 staged B",
		"step a before check node-2", "step check node-2", "wait node-2 staged B",
		"step a before check node-3", "step check node-3", "wait node-3 staged B",
		"wait every member is online",
		"step a before first reboot",
	}, hookedUpdated("node-2"), hookedUpdated("node-3"), hookedUpdated("node-1"), []string{"wait every member reaches the others"}))
	requireHolds(t, "Validate", p.Validate())

	p = updatePlan(updatable(t), incusos.UpdateArgs{StageOnly: true}, nil, a)
	requireNames(t, "moments with --stage-only", stepsNamed(p, "a "), []string{"a before staging", "a before check node-1", "a before check node-2", "a before check node-3"})

	p = updatePlan(stagedOnAll(updatable(t), "B"), incusos.UpdateArgs{StageOnly: true}, nil, a)
	requireNames(t, "moments with every member staged", stepsNamed(p, "a "), []string{"a before staging"})
}

func TestUpdateRebootsWhomAModuleNeedsRebooted(t *testing.T) {
	a := hooked.Module{Label: "a", Needs: []string{"node-1"}}

	// node-1 runs B already, and is the last in the order all the same.
	staged := running(stagedOnAll(updatable(t), "B"), "B", "node-1")
	requireNames(t, "reboots", stepsNamed(updatePlan(staged, incusos.UpdateArgs{}, nil, a), "reboot "), []string{"reboot node-2", "reboot node-3", "reboot node-1"})
	requireNames(t, "reboots without the module", stepsNamed(updatePlan(staged, incusos.UpdateArgs{}, nil), "reboot "), []string{"reboot node-2", "reboot node-3"})

	c := running(updatable(t), "B")

	for _, began := range [][]string{nil, {"evacuate node-1"}} {
		p := updatePlan(c, incusos.UpdateArgs{}, began, a)
		requireNames(t, "entries with every member on B", entryKinds(p), slices.Concat([]string{"step a before staging", "step a before first reboot"}, hookedUpdated("node-1"), []string{"wait every member reaches the others"}))

		if slices.ContainsFunc(p.Notes(), func(note string) bool { return strings.Contains(note, "nothing to update") }) {
			t.Errorf("the notes are %q, want none that says there is nothing to update", p.Notes())
		}
	}

	p := updatePlan(c, incusos.UpdateArgs{StageOnly: true}, nil, a)
	requireNames(t, "entries with --stage-only", entryKinds(p), []string{"step a before staging"})
}

func TestRebootHooks(t *testing.T) {
	p := plan.New([]module.Module{incusos.Module{}, cluster.Module{}, hooked.Module{Label: "a", Log: &hooked.Log{}}})
	incusos.Reboot.With(incusos.RebootArgs{Member: "node-2"}).Plan(p, recorded(t, "clustered.json"))

	requireNames(t, "entries", entryKinds(p), append(hookedRolled("node-2"), "wait every member reaches the others"))
}

// leaderFirst puts the member with the role database-leader before each other.
func leaderFirst(c *model.Cluster) []plan.Before {
	var leader string

	for name, m := range c.Members {
		if slices.Contains(m.Roles, "database-leader") {
			leader = name
		}
	}

	var before []plan.Before

	for _, name := range slices.Sorted(maps.Keys(c.Members)) {
		if name != leader {
			before = append(before, plan.Before{First: leader, Then: name, Why: "a reboots the leader first"})
		}
	}

	return before
}

func TestOrderConstraintIsHonoured(t *testing.T) {
	c := updatable(t)
	p := updatePlan(c, incusos.UpdateArgs{}, nil, hooked.Module{Label: "a", Log: &hooked.Log{}, Order: leaderFirst})

	requireNames(t, "reboots", stepsNamed(p, "reboot "), []string{"reboot node-1", "reboot node-2", "reboot node-3"})
	requireGatesHold(t, p, c)
}

// says is an Order of one constraint.
func says(first, then, why string) func(*model.Cluster) []plan.Before {
	return func(*model.Cluster) []plan.Before { return []plan.Before{{First: first, Then: then, Why: why}} }
}

func TestContradictingOrdersFailAGate(t *testing.T) {
	c := updatable(t)
	p := updatePlan(c, incusos.UpdateArgs{}, nil,
		hooked.Module{Label: "a", Log: &hooked.Log{}, Order: says("node-1", "node-2", "a")},
		hooked.Module{Label: "b", Log: &hooked.Log{}, Order: says("node-2", "node-1", "b")},
	)

	requireFails(t, gateOf(t, p, "the order among members holds")(c), "the order among members can't hold: node-1 before node-2 (a), node-2 before node-1 (b)")
	requireHolds(t, "Validate", p.Validate())
}

// evacuator only says how a member evacuates.
type evacuator struct {
	incusos.Module
	incusos.Evacuator
}

// requirer only says which members need a reboot.
type requirer struct {
	incusos.Module
	incusos.RebootRequirer
}

func TestTakesPart(t *testing.T) {
	for _, d := range []op.Definition{incusos.Update, incusos.Reboot} {
		if !d.TakesPart(hooked.Module{}) || !d.TakesPart(cluster.Module{}) || d.TakesPart(incusos.Module{}) {
			t.Fatalf("%s takes part: hooked %t, cluster %t, incusos %t, want hooked and cluster", d.Name(), d.TakesPart(hooked.Module{}), d.TakesPart(cluster.Module{}), d.TakesPart(incusos.Module{}))
		}

		if !d.TakesPart(evacuator{}) {
			t.Fatalf("%s takes no part with a module that only says how a member evacuates, want it to", d.Name())
		}
	}

	if !incusos.Update.TakesPart(requirer{}) || incusos.Reboot.TakesPart(requirer{}) {
		t.Fatalf("a module that only says which members need a reboot takes part in an update %t and in a reboot %t, want the update alone", incusos.Update.TakesPart(requirer{}), incusos.Reboot.TakesPart(requirer{}))
	}
}
