package linstor_test

import (
	"slices"
	"strings"
	"testing"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
)

// carrying is c whose offer has the satellite version, or unread why that isn't known.
func carrying(c *model.Cluster, version, unread string) *model.Cluster {
	offers := incusos.From(c).Offers
	offers[0].Satellite, offers[0].SatelliteUnread = version, unread

	return c
}

// ofLINSTOR are the lines of p's summary that name LINSTOR.
func ofLINSTOR(p *plan.Plan) []string {
	var lines []string

	for _, l := range p.Summaries() {
		if !strings.Contains(l.Text, "LINSTOR") && !strings.HasPrefix(l.Text, "if it changes") {
			continue
		}

		text := l.Text
		if l.Caution {
			text = "caution: " + text
		}

		lines = append(lines, text)
	}

	return lines
}

// evacuations are p's notes on what evacuating each member does, in order.
func evacuations(p *plan.Plan) []string {
	return slices.DeleteFunc(p.Notes(), func(note string) bool { return !strings.HasPrefix(note, "evacuating ") })
}

// allStaged is c once every member has staged target, as after --stage-only, with offers in place of its own.
func allStaged(c *model.Cluster, offers ...incusos.Offer) *model.Cluster {
	for name := range c.Members {
		changeNode(c, name, func(n *incusos.Node) { n.NextRelease = target })
	}

	incusos.From(c).Offers = offers

	return c
}

const (
	unknownBut = "whether LINSTOR's version changes isn't known, "
	ifItDoes   = "caution: if it changes, every member but the last to reboot stops its instances where they are until it is restored, whatever is said of them here"
	mayStop    = "caution: if it changes, this run stops before the first reboot, since no module here upgrades LINSTOR's controller"

	goesUp  = "LINSTOR goes from 1.35.3 to 1.36.0"
	willEnd = "caution: this run stops before the first reboot, since no module here upgrades LINSTOR's controller. Once version 1.36.0 is installed where it runs, virga operation resume goes on"
)

func TestAnUpdateSaysWhatItDoesToLINSTOR(t *testing.T) {
	stageOnly := incusos.UpdateArgs{StageOnly: true}
	behind, behindToStage := outdated(t), outdated(t)
	linstor.From(behind).Controller.Version = "1.37.0"
	linstor.From(behindToStage).Controller.Version = "1.37.0"

	// newer is what the provider offers once a release came out after the members staged target.
	newer := carrying(offering(outdated(t), later), "1.36.0", "")
	unread := offering(outdated(t), "")
	incusos.From(unread).Offers[0].Unread = "no route"

	for name, tc := range map[string]struct {
		c       *model.Cluster
		a       incusos.UpdateArgs
		began   []string
		upgrade bool
		want    []string
	}{
		"a newer version":                       {carrying(outdated(t), "1.36.0", ""), incusos.UpdateArgs{}, nil, false, []string{goesUp, willEnd}},
		"a newer version that a module follows": {carrying(outdated(t), "1.36.0", ""), incusos.UpdateArgs{}, nil, true, []string{goesUp}},
		"the same version":                      {carrying(outdated(t), "1.35.3", ""), incusos.UpdateArgs{}, nil, false, []string{"LINSTOR stays at 1.35.3"}},
		"a newer version, staged already":       {offering(readyToUpgrade(t), target), incusos.UpdateArgs{}, nil, false, []string{goesUp, willEnd}},
		"a manifest that wasn't read": {carrying(outdated(t), "", "404 Not Found"), incusos.UpdateArgs{}, nil, false, []string{
			unknownBut + "the version 202612240411 carries wasn't read: 404 Not Found", ifItDoes, mayStop,
		}},
		"an offer that a record of v0.2.0 has": {outdated(t), incusos.UpdateArgs{}, nil, true, []string{
			unknownBut + "the version 202612240411 carries wasn't read", ifItDoes,
		}},
		"a release that came out after the stage": {allStaged(outdated(t), incusos.From(newer).Offers...), incusos.UpdateArgs{}, nil, false, []string{goesUp, willEnd}},
		"a stage and no offer":                    {allStaged(outdated(t)), incusos.UpdateArgs{}, nil, true, []string{unknownBut + "nor what the members' provider offers", ifItDoes}},
		"a stage and an offer that wasn't read": {allStaged(outdated(t), incusos.From(unread).Offers...), incusos.UpdateArgs{}, nil, true, []string{
			unknownBut + "what the members' provider offers wasn't read: no route", ifItDoes,
		}},
		"a manifest that wasn't read with --stage-only": {carrying(outdated(t), "", "404 Not Found"), stageOnly, nil, false, []string{
			unknownBut + "the version 202612240411 carries wasn't read: 404 Not Found",
		}},
		"an older version with --stage-only": {carrying(behindToStage, "1.36.0", ""), stageOnly, nil, true, []string{
			"caution: LINSTOR's controller is 1.37.0, newer than the satellite 1.36.0 of this release, and it can't go back. The update that reboots the members stops before the first reboot",
		}},
		"an older version than the controller's": {carrying(behind, "1.36.0", ""), incusos.UpdateArgs{}, nil, true, []string{
			"caution: LINSTOR's controller is 1.37.0, newer than the satellite 1.36.0 of this release, and it can't go back. This run stops before the first reboot",
		}},
		"a newer version with --stage-only": {carrying(outdated(t), "1.36.0", ""), stageOnly, nil, false, []string{
			"LINSTOR stays at 1.35.3 until the update that reboots the members brings it to 1.36.0",
		}},
		"a resume before any reboot": {carrying(outdated(t), "1.36.0", ""), incusos.UpdateArgs{}, []string{"stage node-1's satellite"}, false, []string{
			goesUp, "caution: this run stops before the first reboot unless LINSTOR's controller runs 1.36.0 by now, since no module here upgrades it",
		}},
		"a resume that evacuated a member": {carrying(outdated(t), "1.36.0", ""), incusos.UpdateArgs{}, []string{"evacuate node-2"}, false, []string{goesUp}},
	} {
		modules := []module.Module{linstor.Module{}}
		if tc.upgrade {
			modules = append(modules, upgrader{})
		}

		p := updating(t, tc.c, tc.a, tc.began, modules...)

		if !slices.Equal(ofLINSTOR(p), tc.want) {
			t.Errorf("with %s the summary says of LINSTOR\n%q\nwant\n%q", name, ofLINSTOR(p), tc.want)
		}
	}
}

func TestEachEvacuationOfAnUpdateIsNotedForItsTurn(t *testing.T) {
	c := carrying(outdated(t), "1.36.0", "")
	p := updating(t, c, incusos.UpdateArgs{}, nil, linstor.Module{})

	requireNames(t, "evacuations", evacuations(p)[:2], []string{
		"evacuating node-2 stops every instance on it: node-3 and node-1 still run LINSTOR's satellite 1.35.3 then, and no app on LINSTOR can start there",
		"evacuating node-3 stops every instance on it: node-1 still runs LINSTOR's satellite 1.35.3 then, and no app on LINSTOR can start there",
	})

	for _, note := range evacuations(p)[2:] {
		if strings.Contains(note, "every instance") {
			t.Errorf("the last member's evacuation is noted as %q, want it by each instance's cluster.evacuate", note)
		}
	}

	same := updating(t, carrying(outdated(t), "1.35.3", ""), incusos.UpdateArgs{}, nil, linstor.Module{})
	for _, note := range append(evacuations(same), same.Notes()...) {
		if strings.Contains(note, "every instance") {
			t.Errorf("with the version as it is there is the note %q, want each evacuation by cluster.evacuate", note)
		}
	}

	// The controller is ahead when an update was abandoned after its upgrade. Each member runs its satellite once it has rebooted.
	c = ahead(readyToUpgrade(t))
	p = updating(t, c, incusos.UpdateArgs{}, nil, linstor.Module{})

	requireNames(t, "evacuations with the controller upgraded", evacuations(p)[:2], []string{
		"evacuating node-2 stops every instance on it: node-3's satellite is VERSION_MISMATCH and node-1's satellite is VERSION_MISMATCH, and no app on LINSTOR can start there",
		"evacuating node-3 stops every instance on it: node-1's satellite is VERSION_MISMATCH, and no app on LINSTOR can start there",
	})

	for _, note := range evacuations(p)[2:] {
		if strings.Contains(note, "every instance") {
			t.Errorf("with the controller upgraded the last member's evacuation is noted as %q, want it by each instance's cluster.evacuate", note)
		}
	}

	alone := rebooting(t, c, "node-1")
	requireNames(t, "evacuations of a reboot alone", evacuations(alone), []string{
		"evacuating node-1 stops every instance on it: node-2's satellite is VERSION_MISMATCH and node-3's satellite is VERSION_MISMATCH, and no app on LINSTOR can start there",
	})
}

func TestACarriedUpdateSaysWhoUpgradesTheController(t *testing.T) {
	const yours = "caution: LINSTOR's controller has to run 1.36.0 before the first reboot. Virga doesn't see to that here"

	for name, tc := range map[string]struct {
		satellite, unread, controller string
		want                          []string
	}{
		"a newer version":  {"1.36.0", "", "1.35.3", []string{goesUp, yours}},
		"the same version": {"1.35.3", "", "1.35.3", []string{"LINSTOR stays at 1.35.3"}},
		"an unknown version": {"", "404 Not Found", "1.35.3", []string{
			unknownBut + "the version 202612240411 carries wasn't read: 404 Not Found", ifItDoes,
			"caution: if it changes, LINSTOR's controller has to run the new version before the first reboot. Virga doesn't see to that here",
		}},
		"an older version": {"1.36.0", "", "1.37.0", []string{
			"caution: LINSTOR's controller is 1.37.0, newer than the satellite 1.36.0 of this release, and it can't go back",
		}},
	} {
		c := carrying(outdated(t), tc.satellite, tc.unread)
		linstor.From(c).Controller.Version = tc.controller

		// The step of a module that upgrades the controller doesn't run either.
		p := plan.New([]module.Module{incusos.Module{}, cluster.Module{}, linstor.Module{}, upgrader{}})
		p.SetCarried(true)
		incusos.Update.With(incusos.UpdateArgs{}).Plan(p, c)

		if !slices.Equal(ofLINSTOR(p), tc.want) {
			t.Errorf("with %s the summary says of LINSTOR\n%q\nwant\n%q", name, ofLINSTOR(p), tc.want)
		}
	}
}

func TestWhatMovesInPlaceOfTheController(t *testing.T) {
	// movable is a cluster whose controller on node-1 would move, beside the instances of others there.
	movable := func(others ...cluster.Instance) *model.Cluster {
		c := inSync(t)
		setInstance(t, c, "linstor-controller", func(i *cluster.Instance) { i.Evacuate, i.FixedBy = "", nil })

		s := cluster.From(c)
		s.Instances = slices.DeleteFunc(s.Instances, func(i cluster.Instance) bool { return i.Member == "node-1" && i.Name != "linstor-controller" })
		s.Instances = append(s.Instances, others...)
		s.Drivers = map[string]cluster.Driver{"local": {Name: "zfs"}, "linstor": {Name: "linstor", Remote: true}}

		return c
	}

	on := func(name string, pools ...string) cluster.Instance {
		return cluster.Instance{Project: "default", Name: name, Type: "container", Member: "node-1", Status: "Running", Pools: pools}
	}

	const (
		stops = "evacuating node-1 stops every instance on it: LINSTOR's controller default/linstor-controller would move with the others"
		only  = "with cluster.evacuate=stop on LINSTOR's controller it would stop after the others left, and "
	)

	// kept stops all the same.
	kept := on("kept", "local")
	kept.Evacuate = "stop"

	unlisted := movable(on("a", "linstor"))
	cluster.From(unlisted).VolumesUnread = "boom"

	for name, tc := range map[string]struct {
		c    *model.Cluster
		want []string
	}{
		"nothing beside it":                 {movable(), []string{stops}},
		"nothing that would move beside it": {movable(kept), []string{stops}},
		"another that stops all the same":   {movable(kept, on("a", "linstor")), []string{stops, only + "1 instance would move to another member and back, with nothing to copy"}},
		"nothing to copy":                   {movable(on("a", "linstor"), on("b", "linstor")), []string{stops, only + "2 instances would move to other members and back, with nothing to copy"}},
		"some to copy": {movable(on("a", "linstor"), on("b", "local"), on("c", "local")), []string{
			stops, only + "3 instances would move to other members and back, 2 of them with a copy of the data each way. cluster.evacuate=stop on those keeps them here too: default/b (pool local), default/c (pool local)",
		}},
		"volumes unread": {unlisted, []string{stops, only + "1 instance would move to another member and back. Whether its data would be copied isn't known, the pools' volumes weren't all listed: boom"}},
	} {
		p := rebooting(t, tc.c, "node-1")
		if !slices.Equal(p.Notes(), tc.want) {
			t.Errorf("with %s the notes are\n%q\nwant\n%q", name, p.Notes(), tc.want)
		}
	}
}
