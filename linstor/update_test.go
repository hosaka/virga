package linstor_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/tofu"
)

// The releases of the update's tests: the one the nodes run with satellite 1.35.3, the one they are brought to with 1.36.0, and one that ships meanwhile with 1.37.0.
const (
	before = "202612192303"
	target = "202612240411"
	later  = "202612270411"
)

// The names of what the module adds to an update, but for the steps that stage.
const (
	pinGate      = "incus-linstor is pinned on every member"
	oneSatellite = "the members staged one satellite version"
	upgradeSync  = "LINSTOR is in sync before its controller is upgraded"
	upgrade      = "upgrade LINSTOR's controller"
	upgraded     = "LINSTOR's controller runs the staged version"
	online       = "every member's satellite is online"
)

// upgrader is a repository's module that upgrades the controller.
type upgrader struct{ incusos.Module }

func (upgrader) Name() string { return "controller" }

func (upgrader) UpgradeController(p *plan.Plan, _ *model.Cluster, _ incusos.UpdateArgs) {
	p.Step(plan.Step{Name: upgrade, Do: func(context.Context, *plan.Action) error { return nil }, Done: linstor.ControllerUpgraded})
}

func TestTakesPartThrough(t *testing.T) {
	for _, tc := range []struct {
		d    op.Definition
		want []string
	}{
		{incusos.Update, []string{"cluster", "linstor", "controller"}},
		{incusos.Reboot, []string{"cluster", "linstor"}},
		{cluster.Bootstrap, []string{"linstor"}},
		{cluster.Join, []string{"linstor"}},
	} {
		var names []string
		for _, m := range op.TakingPart([]module.Module{incusos.Module{}, cluster.Module{}, linstor.Module{}, upgrader{}}, tc.d) {
			names = append(names, m.Name())
		}

		requireNames(t, "modules in "+tc.d.Name(), names, tc.want)
	}

	if (linstor.Module{}).TakesPartThrough(incusos.Update, tofu.Module{}) {
		t.Fatal("a module that upgrades no controller takes part in an update through linstor")
	}
}

// setSatellite makes the satellite of release the one that node has staged and pins, of version.
func setSatellite(c *model.Cluster, node, version, release string) {
	m := linstor.From(c).Nodes[node]
	m.Staged, m.Pinned = version, true
	linstor.From(c).Nodes[node] = m

	changeNode(c, node, func(n *incusos.Node) {
		n.Applications = maps.Clone(n.Applications)
		n.Applications["incus-linstor"] = incusos.Application{Version: release, Pinned: true}
	})
}

// offering is c with release offered to every node.
func offering(c *model.Cluster, release string) *model.Cluster {
	n := incusos.From(c).Nodes["node-1"]
	incusos.From(c).Offers = []incusos.Offer{{ServerURL: n.Provider.Config["server_url"], Channel: n.Update.Channel, Release: release}}

	return c
}

// outdated is inSync on the release before, its satellites pinned, with target offered.
func outdated(t *testing.T) *model.Cluster {
	t.Helper()

	c := inSync(t)
	linstor.From(c).Controller.Version = "1.35.3"

	for name := range c.Members {
		setSatellite(c, name, "1.35.3", before)
		changeNode(c, name, func(n *incusos.Node) { n.Release = before })
	}

	return offering(c, target)
}

// readyToUpgrade is outdated once each member has staged target with satellite 1.36.0, as the run observes it, without an offer.
func readyToUpgrade(t *testing.T) *model.Cluster {
	t.Helper()

	c := outdated(t)
	incusos.From(c).Offers = nil

	for name := range c.Members {
		setSatellite(c, name, "1.36.0", target)
		changeNode(c, name, func(n *incusos.Node) { n.NextRelease = target })
	}

	return c
}

// ahead is c with LINSTOR's controller on 1.36.0 before the members reboot into its satellite, so it takes no satellite's word on disks and links.
func ahead(c *model.Cluster) *model.Cluster {
	s := linstor.From(c)
	s.Controller.Version = "1.36.0"

	for name, satellite := range s.Satellites {
		satellite.Connection = "VERSION_MISMATCH"
		s.Satellites[name] = satellite
	}

	for _, resource := range s.Resources {
		for i, r := range resource.Replicas {
			resource.Replicas[i] = linstor.Replica{Node: r.Node, Diskless: r.Diskless, Disks: []string{""}, Connections: map[string]string{}}
		}
	}

	return c
}

// silent is c with a controller that gives no answer, as while it restarts.
func silent(c *model.Cluster) *model.Cluster {
	s := linstor.From(c)
	s.Controller = linstor.Controller{Connection: s.Controller.Connection, Unread: "no route"}
	s.Unread = "no route"

	return c
}

// updating is the plan of an update with a, built from c by incusos, cluster and others, a resume's when an earlier run began the steps began.
func updating(t *testing.T, c *model.Cluster, a incusos.UpdateArgs, began []string, others ...module.Module) *plan.Plan {
	t.Helper()

	p := plan.New(append([]module.Module{incusos.Module{}, cluster.Module{}}, others...))
	p.SetResumed(len(began) > 0)
	p.SetBegan(began)
	incusos.Update.With(a).Plan(p, c)

	err := p.Validate()
	if err != nil {
		t.Fatalf("the plan: %v", err)
	}

	return p
}

// between are the names of p's entries after the entry first and before the entry last.
func between(p *plan.Plan, first, last string) []string {
	names := entryNames(p)

	return names[slices.Index(names, first)+1 : slices.Index(names, last)]
}

// ending is how the wait name of p ends on c when waiting won't help, its report and what it says after it.
func ending(t *testing.T, p *plan.Plan, name string, c *model.Cluster) string {
	t.Helper()

	w := entryOf(t, p, name).Wait

	report := w.Check(c)
	requireWontRecover(t, report, true)

	return report.Error() + ". " + w.OnFailure(report)
}

func TestUpdatePart(t *testing.T) {
	c := outdated(t)
	bare, p := updating(t, c, incusos.UpdateArgs{}, nil), updating(t, c, incusos.UpdateArgs{}, nil, linstor.Module{}, upgrader{})

	requireNames(t, "entries before the first reboot", between(p, "every member is online", "LINSTOR is in sync before node-2 reboots"), []string{
		"stage node-1's satellite", "stage node-2's satellite", "stage node-3's satellite",
		oneSatellite, upgradeSync, upgrade, upgraded,
	})
	requireNames(t, "gates", added(checkNames(p.Gates()), checkNames(bare.Gates()))[:2], []string{pinGate, "LINSTOR is in sync"})
	requireNames(t, "postconditions", added(checkNames(p.Posts()), checkNames(bare.Posts())), []string{online, noneLeft})

	const staged = "the LINSTOR satellites are staged by the update that reboots the members"

	if slices.Contains(p.Notes(), staged) {
		t.Errorf("the notes are %q, want none of %q", p.Notes(), staged)
	}

	for name, want := range map[string]time.Duration{oneSatellite: 5 * time.Minute, upgradeSync: 15 * time.Minute, upgraded: 5 * time.Minute} {
		got := entryOf(t, p, name).Wait.Deadline
		if got != want {
			t.Errorf("the wait %s has %s, want %s", name, got, want)
		}
	}

	if p.Within(pinGate) != 0 || p.Within("LINSTOR is in sync") != 10*time.Second {
		t.Errorf("the gates have %s and %s to hold, want none and 10 seconds", p.Within(pinGate), p.Within("LINSTOR is in sync"))
	}

	requireNames(t, "gates", checkNames(p.Gates()), without(checkNames(p.Gates()), noModule))
	requireHold(t, p.Gates(), c)

	linstor.From(c).Nodes["node-2"] = linstor.Node{Staged: "1.35.3"}
	requireError(t, checkOf(t, p.Gates(), pinGate)(c), `node-2 doesn't pin incus-linstor, so the check would move its satellite off the controller's version. PUT {"config":{"pin_current_versions":true}} to /1.0/applications/incus-linstor on its IncusOS API`)

	linstor.From(c).Nodes["node-2"] = linstor.Node{}
	requireError(t, checkOf(t, p.Gates(), pinGate)(c), "node-2 has no satellite staged"+getsApplication)

	stageOnly := incusos.UpdateArgs{StageOnly: true}
	bare, p = updating(t, outdated(t), stageOnly, nil), updating(t, outdated(t), stageOnly, nil, linstor.Module{}, upgrader{})
	requireNames(t, "gates with --stage-only", added(checkNames(p.Gates()), checkNames(bare.Gates())), []string{pinGate, "LINSTOR is in sync"})
	requireNames(t, "entries with --stage-only", entryNames(p), entryNames(bare))
	requireNames(t, "notes with --stage-only", added(p.Notes(), bare.Notes()), []string{staged})
	requireNames(t, "postconditions with --stage-only", checkNames(p.Posts()), checkNames(bare.Posts()))
}

// listsUnread is what an update says of a controller that gives no lists.
const listsUnread = "the controller's lists weren't read: no route. If LINSTOR's controller runs in an instance that is stopped, start it with incus start, or on a member that is Evacuated with incus cluster restore <remote>:<member>, and start this again"

func TestUpdateNamesTheControllerOnce(t *testing.T) {
	c := silent(outdated(t))

	waiting := []string{"the order among members holds"}
	for _, member := range []string{"node-2", "node-3", "node-1"} {
		waiting = append(waiting, "the sizes of "+member+"'s volumes were read", "LINSTOR is in sync for "+member+"'s reboot")
	}

	requireUnjudged(t, updating(t, c, incusos.UpdateArgs{}, nil, linstor.Module{}, upgrader{}), c, syncName, listsUnread, waiting...)
	requireUnjudged(t, updating(t, c, incusos.UpdateArgs{StageOnly: true}, nil, linstor.Module{}, upgrader{}), c, syncName, listsUnread, waiting[0])
}

// The gate of an update that can't tell whether each member has to reboot, and the postcondition.
const (
	rebootsKnown = "whether each member has to reboot is known"
	noneLeft     = "no member is left to reboot"

	runAgain = ". Run the update again" // the way on of the gate
	nextOne  = ". The next update does that"
)

// saysNothing reports whether p has the note that there is nothing to update.
func saysNothing(p *plan.Plan) bool {
	return slices.ContainsFunc(p.Notes(), func(note string) bool { return strings.Contains(note, "nothing to update") })
}

// untold are the ways an update can't tell whether node-2 has to reboot, each a change of a cluster on which nothing else is unknown.
var untold = map[string]struct {
	change   func(c *model.Cluster)
	want     string // the reason
	reporter string // the gate that gives it too where the update has work, "" for none
}{
	"node-2 OFFLINE": {
		func(c *model.Cluster) { setConnection(linstor.From(c), "node-2", "OFFLINE") },
		"whether node-2 has to reboot for its satellite isn't known, it is OFFLINE. Bring the satellite back",
		syncName,
	},
	"the lists unread": {
		func(c *model.Cluster) { silent(c) },
		"the controller's lists weren't read: no route. If LINSTOR's controller runs in an instance that is stopped, start it with incus start, or on a member that is Evacuated with incus cluster restore <remote>:<member>",
		syncName,
	},
	"node-2 not listed": {
		func(c *model.Cluster) { delete(linstor.From(c).Satellites, "node-2") },
		"whether node-2 has to reboot for its satellite isn't known, LINSTOR doesn't list node-2. Run virga linstor setup",
		syncName,
	},
	"node-2 not listed, without the section": {
		func(c *model.Cluster) {
			delete(linstor.From(c).Satellites, "node-2")
			delete(c.Topology.Modules, "linstor")
		},
		"whether node-2 has to reboot for its satellite isn't known, LINSTOR has no node node-2. Register it with linstor node create node-2 10.171.3.12",
		"",
	},
	"node-2's staged satellite unread": {
		func(c *model.Cluster) {
			linstor.From(c).Nodes["node-2"] = linstor.Node{Unread: "no route"}
			changeNode(c, "node-2", func(n *incusos.Node) {
				n.Applications = map[string]incusos.Application{"incus-linstor": {Unread: "no route"}}
			})
		},
		"whether node-2 has to reboot for its satellite isn't known, the one it has staged wasn't read: no route",
		pinGate,
	},
}

func TestAnUpdateThatCannotTellIsRefused(t *testing.T) {
	for name, tc := range untold {
		t.Run(name, func(t *testing.T) {
			c := updated(t)
			tc.change(c)

			var (
				waiting []string
				within  = 10 * time.Second
			)

			if linstor.From(c).Unread != "" {
				waiting, within = []string{"the order among members holds"}, 0
			}

			for _, a := range []incusos.UpdateArgs{{}, {StageOnly: true}} {
				p := updating(t, c, a, nil, linstor.Module{}, upgrader{})
				requireUnjudged(t, p, c, rebootsKnown, tc.want+runAgain, waiting...)
				requireNames(t, "entries", entryNames(p), []string{})

				if saysNothing(p) {
					t.Errorf("with %+v the notes are %q, want none that says there is nothing to update", a, p.Notes())
				}

				if p.Within(rebootsKnown) != within {
					t.Errorf("with %+v the gate has %s to hold, want %s", a, p.Within(rebootsKnown), within)
				}
			}
		})
	}

	for _, a := range []incusos.UpdateArgs{{}, {StageOnly: true}} {
		p := updating(t, updated(t), a, nil, linstor.Module{}, upgrader{})
		if slices.Contains(checkNames(p.Gates()), rebootsKnown) || !saysNothing(p) {
			t.Errorf("with all known the gates are %q and the notes %q, want none named %s and that there is nothing to update", checkNames(p.Gates()), p.Notes(), rebootsKnown)
		}
	}
}

func TestAnUpdateWithWorkHasOneRefusal(t *testing.T) {
	for name, tc := range untold {
		t.Run(name, func(t *testing.T) {
			c := toRoll(updated(t))
			tc.change(c)

			p := updating(t, c, incusos.UpdateArgs{}, nil, linstor.Module{}, upgrader{})
			requireNames(t, "reboots", rebootsIn(p), []string{"node-1"})

			err := checkOf(t, p.Gates(), rebootsKnown)(c)
			requireError(t, err, tc.want+runAgain)

			on, _ := model.WaitsOn(err)
			if on != tc.reporter {
				t.Fatalf("the gate waits on %q, want %q", on, tc.reporter)
			}

			if tc.reporter != "" {
				requireHolds(t, "the gate "+tc.reporter, checkOf(t, p.Gates(), tc.reporter), c, false)
			}
		})
	}
}

// The gate on Synced has only the satellite that is away, so the other gate can't leave its reasons to it.
func TestAnUpdateGivesReasonsThatNoOneGateHas(t *testing.T) {
	c := toRoll(updated(t))
	setConnection(linstor.From(c), "node-2", "OFFLINE")
	delete(linstor.From(c).Satellites, "node-3")
	delete(c.Topology.Modules, "linstor")

	p := updating(t, c, incusos.UpdateArgs{}, nil, linstor.Module{}, upgrader{})
	requireJudged(t, p, c, rebootsKnown, untold["node-2 OFFLINE"].want+", "+strings.NewReplacer("node-2", "node-3", "10.171.3.12", "10.171.3.13").Replace(untold["node-2 not listed, without the section"].want)+runAgain)
	requireContains(t, checkOf(t, p.Gates(), syncName)(c), "node-2 is OFFLINE")
}

// With the section the gate on Synced has the member that isn't listed too, so it gives both reasons.
func TestAnUpdateLeavesBothReasonsToTheGateOnSynced(t *testing.T) {
	c := toRoll(updated(t))
	setConnection(linstor.From(c), "node-2", "OFFLINE")
	delete(linstor.From(c).Satellites, "node-3")

	p := updating(t, c, incusos.UpdateArgs{}, nil, linstor.Module{}, upgrader{})
	requireUnjudged(t, p, c, syncName, "LINSTOR doesn't list node-3. Run virga linstor setup, "+offline, rebootsKnown, "LINSTOR is in sync for node-1's reboot")
	requireWontRecover(t, checkOf(t, p.Gates(), syncName)(c), true)

	err := checkOf(t, p.Gates(), rebootsKnown)(c)
	requireError(t, err, untold["node-2 OFFLINE"].want+", "+strings.ReplaceAll(untold["node-2 not listed"].want, "node-2", "node-3")+runAgain)
}

// Why node-2 has to reboot by what it staged, with an older release's satellite and with one of another version than the controller's.
const (
	olderStaged = "node-2 has staged the incus-linstor of " + before + ", not that of " + target
	otherStaged = "node-2 has satellite 1.35.3 staged while the controller is 1.36.0"

	// What follows otherStaged and the way on after it, since LINSTOR's database goes back only from a copy.
	noWayBack    = ", and it can't go back"
	withNewerOne = " once a release has the satellite 1.36.0 or a newer one"
)

// asRun is c as a run observes it, without what the provider offers.
func asRun(c *model.Cluster) *model.Cluster {
	incusos.From(c).Offers = nil

	return c
}

func TestAWholeUpdateLeavesNoMemberToReboot(t *testing.T) {
	const (
		older = "%s has to reboot: %s has staged the incus-linstor of " + before + ", not that of " + target
		newer = "%s has to reboot: %s has satellite 1.36.0 staged while the controller is 1.37.0" + noWayBack
	)

	p := updating(t, outdated(t), incusos.UpdateArgs{}, nil, linstor.Module{}, upgrader{})
	none := checkOf(t, p.Posts(), noneLeft)

	for name, tc := range map[string]struct {
		change func(c *model.Cluster, node string)
		want   string
	}{
		"every member updated": {func(*model.Cluster, string) {}, ""},
		"a newer release staged by each member itself": {
			func(c *model.Cluster, node string) {
				changeNode(c, node, func(n *incusos.Node) { n.NextRelease = later })
			}, "",
		},
		"a newer release out while the satellites were staged": {
			func(c *model.Cluster, node string) {
				if node != "node-1" {
					setSatellite(c, node, "1.36.0", later)
				}
			}, "",
		},
		"the satellites and the controller left as they were": {
			func(c *model.Cluster, node string) {
				setSatellite(c, node, "1.35.3", before)
				linstor.From(c).Controller.Version = "1.35.3"
			},
			fmt.Sprintf(older+", "+older+", "+older+nextOne, "node-1", "node-1", "node-2", "node-2", "node-3", "node-3"),
		},
		"a controller that is newer than every satellite": {
			func(c *model.Cluster, _ string) { linstor.From(c).Controller.Version = "1.37.0" },
			fmt.Sprintf(newer+", "+newer+", "+newer+nextOne, "node-1", "node-1", "node-2", "node-2", "node-3", "node-3") + " once a release has the satellite 1.37.0 or a newer one",
		},
	} {
		c := asRun(updated(t))
		for node := range c.Members {
			tc.change(c, node)
		}

		err := none(c)
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || err.Error() != tc.want) {
			t.Errorf("with %s the postcondition returned %v, want %q", name, err, tc.want)
		}
	}
}

func TestAMemberNotListedWaitsForTheSetup(t *testing.T) {
	c := updated(t)
	delete(linstor.From(c).Satellites, "node-2")

	needed, why := linstor.Module{}.NeedsReboot(c, "node-2", target)
	requireError(t, why, untold["node-2 not listed"].want)
	requireWontRecover(t, why, true)

	if needed {
		t.Error("node-2 needs a reboot, want that it isn't known")
	}

	_, why = linstor.Module{}.NeedsReboot(silent(c), "node-2", target)
	requireError(t, why, untold["the lists unread"].want)
	requireWontRecover(t, why, false)
}

func TestAMemberNotListedWithoutTheSectionIsRegisteredAtItsAddress(t *testing.T) {
	const unlisted = "whether node-2 has to reboot for its satellite isn't known, LINSTOR has no node node-2. Register it with linstor node create node-2"

	c := updated(t)
	c.Nodes["node-2"] = model.Node{Address: "node-2.example.org:8443"}
	delete(linstor.From(c).Satellites, "node-2")
	delete(c.Topology.Modules, "linstor")

	for want, addresses := range map[string][]string{unlisted + " 192.0.2.12": {"192.0.2.12", "192.0.2.13"}, unlisted: nil} {
		m := linstor.From(c).Nodes["node-2"]
		m.Addresses = addresses
		linstor.From(c).Nodes["node-2"] = m

		needed, why := linstor.Module{}.NeedsReboot(c, "node-2", target)
		requireError(t, why, want)

		if needed {
			t.Errorf("with the addresses %v node-2 needs a reboot, want that it isn't known", addresses)
		}
	}
}

func TestUpdateNamesASatelliteOnce(t *testing.T) {
	const reason = "node-2 is OFFLINE (one of another version than the controller's reads so for up to 10 seconds at a time)"

	reboot := func(member string) string { return "LINSTOR is in sync for " + member + "'s reboot" }

	c := outdated(t)
	setConnection(linstor.From(c), "node-2", "OFFLINE")
	requireUnjudged(t, updating(t, c, incusos.UpdateArgs{}, nil, linstor.Module{}, upgrader{}), c, syncName, reason, reboot("node-3"), reboot("node-1"), reboot("node-2"))

	c = toRoll(updated(t))
	setConnection(linstor.From(c), "node-2", "OFFLINE")
	requireUnjudged(t, updating(t, c, incusos.UpdateArgs{}, nil, linstor.Module{}, upgrader{}), c, syncName, reason, rebootsKnown, reboot("node-1"))

	// A reboot alone has no other gate that gives it.
	requireUnjudged(t, rebooting(t, c, "node-1"), c, reboot("node-1"), reason)
}

// A satellite that reads OFFLINE hides that its member has to reboot, and at VERSION_MISMATCH it is in sync.
func TestAnUpdateLeavesNoSatelliteBehind(t *testing.T) {
	for name, tc := range map[string]struct {
		now  func(c *model.Cluster) // what became of node-2
		why  string                 // "" when it needs no reboot
		once string                 // what the way on ends with
	}{
		"ONLINE":           {func(*model.Cluster) {}, "", ""},
		"VERSION_MISMATCH": {func(c *model.Cluster) { setConnection(linstor.From(c), "node-2", "VERSION_MISMATCH") }, "node-2 runs another satellite than the controller until it reboots", ""},
		"an older release's satellite staged": {
			func(c *model.Cluster) { setSatellite(c, "node-2", "1.36.0", before) },
			olderStaged, "",
		},
		"another version's satellite staged": {
			func(c *model.Cluster) { setSatellite(c, "node-2", "1.35.3", target) },
			otherStaged + noWayBack, withNewerOne,
		},
		"a newer version's satellite staged": {
			func(c *model.Cluster) { setSatellite(c, "node-2", "1.37.0", target) },
			"node-2 has satellite 1.37.0 staged while the controller is 1.36.0", "",
		},
	} {
		for work, change := range map[string]func(c *model.Cluster) *model.Cluster{
			"nothing to do":         func(c *model.Cluster) *model.Cluster { return c },
			"node-1 to reboot":      toRoll,
			"node-1 to stage alone": toStage,
		} {
			t.Run(name+" with "+work, func(t *testing.T) {
				planned, now := change(updated(t)), change(updated(t))
				setConnection(linstor.From(planned), "node-2", "OFFLINE")
				tc.now(now)

				p := updating(t, planned, incusos.UpdateArgs{}, nil, linstor.Module{}, upgrader{})
				gate, post := checkOf(t, p.Gates(), rebootsKnown)(now), checkOf(t, p.Posts(), noneLeft)(now)

				if tc.why == "" {
					requireHolds(t, "the gate", func(*model.Cluster) error { return gate }, now, true)
					requireHolds(t, "the postcondition", func(*model.Cluster) error { return post }, now, true)

					return
				}

				requireError(t, gate, "node-2 has to reboot, which this update was planned without: "+tc.why+runAgain+tc.once)
				requireWontRecover(t, gate, true)
				requireError(t, post, "node-2 has to reboot: "+tc.why+nextOne+tc.once)
				requireWontRecover(t, post, false)
			})
		}
	}

	// With work, --stage-only leaves who reboots to the update after it.
	planned, now := toRoll(updated(t)), toRoll(updated(t))
	setConnection(linstor.From(planned), "node-2", "OFFLINE")
	setConnection(linstor.From(now), "node-2", "VERSION_MISMATCH")
	requireHold(t, updating(t, planned, incusos.UpdateArgs{StageOnly: true}, nil, linstor.Module{}, upgrader{}).Gates(), now)
}

// The first run's model settled who reboots, whatever a resume can't read.
func TestAResumeKnowsWhoReboots(t *testing.T) {
	left := updated(t)
	setConnection(linstor.From(left), "node-1", "VERSION_MISMATCH")

	p := updating(t, left, incusos.UpdateArgs{}, []string{"evacuate node-1"}, linstor.Module{}, upgrader{})
	requireHold(t, p.Gates(), silent(updated(t)))
	requireNames(t, "reboots", rebootsIn(p), []string{"node-1"})

	// The gate of the first run held on a newer model than the one it recorded.
	setConnection(linstor.From(left), "node-2", "OFFLINE")

	p = updating(t, left, incusos.UpdateArgs{}, []string{"evacuate node-1"}, linstor.Module{}, upgrader{})
	requireHold(t, p.Gates(), silent(updated(t)))
	requireNames(t, "reboots with node-2 OFFLINE at first", rebootsIn(p), []string{"node-1"})
	requireHolds(t, "the postcondition with node-2 OFFLINE", checkOf(t, p.Posts(), noneLeft), left, false)
	requireHolds(t, "the postcondition with node-2 ONLINE", checkOf(t, p.Posts(), noneLeft), updated(t), true)
}

func TestARollHasNoGateOnTheStagedSatellite(t *testing.T) {
	newController := outdated(t)
	linstor.From(newController).Controller.Version = "1.36.0"

	for name, c := range map[string]*model.Cluster{
		"the old satellites and the old controller": outdated(t),
		"the old satellites and the new controller": newController,
		"the new satellites and the old controller": offering(readyToUpgrade(t), target),
	} {
		p := updating(t, c, incusos.UpdateArgs{}, nil, linstor.Module{}, upgrader{})
		requireHold(t, p.Gates(), c)
		requireNames(t, "reboots with "+name, rebootsIn(p), []string{"node-2", "node-3", "node-1"})

		if slices.ContainsFunc(checkNames(p.Gates()), func(gate string) bool { return strings.HasSuffix(gate, "starts the controller's satellite") }) {
			t.Errorf("with %s the gates are %q, want none on what a member starts", name, checkNames(p.Gates()))
		}
	}
}

func TestUpdateWithoutLINSTOR(t *testing.T) {
	for _, section := range []bool{true, false} {
		c := outdated(t)
		*linstor.From(c) = linstor.State{}

		if !section {
			delete(c.Topology.Modules, "linstor")
		}

		bare, p := updating(t, c, incusos.UpdateArgs{}, nil), updating(t, c, incusos.UpdateArgs{}, nil, linstor.Module{}, upgrader{})
		requireNames(t, "gates", checkNames(p.Gates()), without(checkNames(bare.Gates()), noModule))
		requireNames(t, "entries", entryNames(p), entryNames(bare))
		requireNames(t, "notes", p.Notes(), bare.Notes())
		requireNames(t, "postconditions", checkNames(p.Posts()), append(checkNames(bare.Posts()), noneLeft))
		requireHolds(t, "the postcondition "+noneLeft, checkOf(t, p.Posts(), noneLeft), c, true)
	}
}

func TestMemberOrderOfLINSTOR(t *testing.T) {
	c := outdated(t)
	c.Members["node-4"] = model.Member{Status: model.Online}
	setConnection(linstor.From(c), "node-4", "ONLINE")

	preferred := []string{"node-4", "node-1", "node-2", "node-3"}

	constraints, err := linstor.Module{}.MemberOrder(c)
	requireHolds(t, "with the lists read, the order", func(*model.Cluster) error { return err }, c, true)

	got, err := plan.Order(preferred, constraints)
	if err != nil {
		t.Fatalf("Order: %v", err)
	}

	requireNames(t, "members", got, []string{"node-2", "node-3", "node-1", "node-4"})

	linstor.From(c).Unread = "no route"

	constraints, err = linstor.Module{}.MemberOrder(c)
	requireError(t, err, "the controller's lists weren't read: no route. If LINSTOR's controller runs in an instance that is stopped, start it with incus start, or on a member that is Evacuated with incus cluster restore <remote>:<member>")

	on, _ := model.WaitsOn(err)
	if len(constraints) > 0 || on != syncName {
		t.Fatalf("with the lists unread the constraints are %v and wait on %q, want none and the gate on Synced", constraints, on)
	}
}

func TestResumeOfAnUpdateOnLINSTOR(t *testing.T) {
	rebooting := updating(t, outdated(t), incusos.UpdateArgs{}, []string{"check node-1", "evacuate node-2"}, linstor.Module{}, upgrader{})
	requireNames(t, "entries before the first reboot", between(rebooting, "every member is online", "LINSTOR is in sync before node-2 reboots"), []string{})

	staging := updating(t, outdated(t), incusos.UpdateArgs{}, []string{"check node-1"}, linstor.Module{}, upgrader{})
	entryOf(t, staging, "stage node-1's satellite")
	entryOf(t, staging, upgrade)

	for _, p := range []*plan.Plan{rebooting, staging} {
		checkOf(t, p.Posts(), online)

		// A run that was killed while it staged a satellite left it unpinned.
		if slices.Contains(checkNames(p.Gates()), pinGate) || slices.Contains(checkNames(p.Gates()), "LINSTOR is in sync") {
			t.Errorf("a resume has the gates %q, want none on the pins or on every member's sync", checkNames(p.Gates()))
		}
	}
}

// firstLeft is the first of p's entries that a run on c doesn't pass over, a step that isn't done or a wait that doesn't hold.
func firstLeft(t *testing.T, p *plan.Plan, c *model.Cluster) string {
	t.Helper()

	for _, e := range p.Entries() {
		check := model.Check(nil)

		switch {
		case e.Wait != nil:
			check = e.Wait.Check
		case e.Step.Done != nil:
			check = e.Step.Done
		}

		if check == nil || check(c) != nil {
			return e.Name()
		}
	}

	return ""
}

func TestResumeOfAnUpgradeThatWasCutShort(t *testing.T) {
	plans := func(began ...string) *plan.Plan {
		return updating(t, outdated(t), incusos.UpdateArgs{}, began, linstor.Module{}, upgrader{})
	}

	// The install died once the old controller had stopped.
	live := silent(readyToUpgrade(t))

	resume := plans("stage node-3's satellite", upgrade)
	requireHold(t, resume.Gates(), live)

	for name, tc := range map[string]struct {
		p    *plan.Plan
		live *model.Cluster
		want string
	}{
		"once the upgrade began":                     {resume, live, upgrade},
		"on a first run":                             {plans(), live, oneSatellite},
		"on a resume before the upgrade":             {plans("stage node-3's satellite"), live, oneSatellite},
		"with a controller that is read and in sync": {resume, readyToUpgrade(t), upgrade},
		"with a controller that is read and isn't":   {resume, syncing(readyToUpgrade(t), "node-2"), upgradeSync},
	} {
		got := firstLeft(t, tc.p, tc.live)
		if got != tc.want {
			t.Errorf("%s the run goes on at %q, want %q", name, got, tc.want)
		}
	}

	requireHolds(t, "the wait on LINSTOR of a first run", entryOf(t, plans(), upgradeSync).Wait.Check, live, false)

	const began = "An earlier run began to upgrade LINSTOR's controller. "

	setSatellite(live, "node-2", "1.37.0", later)

	got := ending(t, resume, oneSatellite, live)
	if got != "the nodes have different satellites staged: node-1 1.36.0, node-2 1.37.0, node-3 1.36.0. "+began+"If that was cut short, finish the install where the controller runs first, since no update starts without a controller that answers. A newer release shipped while this update ran. No member was rebooted. Run virga operation abandon and the update again" {
		t.Errorf("the wait on the versions ends with %q", got)
	}

	for _, name := range []string{oneSatellite, upgradeSync} {
		for p, want := range map[*plan.Plan]string{
			resume:  began + "If that was cut short, the resume runs it again. See to what the report names, or finish the install where the controller runs, and resume the operation",
			plans(): "",
		} {
			got := entryOf(t, p, name).Wait.OnFailure(errors.New("node-2 is OFFLINE"))
			if got != want {
				t.Errorf("the wait %s goes on with %q, want %q", name, got, want)
			}
		}
	}
}

// rebootsIn are the members p reboots, in turn.
func rebootsIn(p *plan.Plan) []string {
	var members []string

	for _, name := range entryNames(p) {
		member, ok := strings.CutPrefix(name, "reboot ")
		if ok {
			members = append(members, member)
		}
	}

	return members
}

// updated is outdated once an update brought every member to target with its satellite, and LINSTOR's controller to 1.36.0.
func updated(t *testing.T) *model.Cluster {
	t.Helper()

	c := outdated(t)
	linstor.From(c).Controller.Version = "1.36.0"

	for name := range c.Members {
		setSatellite(c, name, "1.36.0", target)
		changeNode(c, name, func(n *incusos.Node) { n.Release = target })
	}

	return c
}

// toRoll is c with node-1 to reboot into target.
func toRoll(c *model.Cluster) *model.Cluster {
	changeNode(c, "node-1", func(n *incusos.Node) { n.Release, n.NextRelease = before, target })

	return c
}

// toStage is c with a newer release staged on node-1 that no other member has, and none to reboot.
func toStage(c *model.Cluster) *model.Cluster {
	changeNode(c, "node-1", func(n *incusos.Node) { n.NextRelease = later })

	return c
}

func TestUpdateRebootsForTheSatelliteAlone(t *testing.T) {
	plans := func(c *model.Cluster) *plan.Plan {
		return updating(t, c, incusos.UpdateArgs{}, nil, linstor.Module{}, upgrader{})
	}

	// runs is c with node rebooted onto the target.
	runs := func(c *model.Cluster, node string) *model.Cluster {
		changeNode(c, node, func(n *incusos.Node) { n.Release, n.NextRelease = target, "" })

		return c
	}

	// The states an update that was abandoned before the controller's upgrade leaves, or --stage-only and a reboot by hand. No satellite is at VERSION_MISMATCH in them.
	unstaged := outdated(t)
	for name := range unstaged.Members {
		changeNode(unstaged, name, func(n *incusos.Node) { n.NextRelease = target })
	}

	differing := runs(offering(readyToUpgrade(t), target), "node-3")
	setSatellite(differing, "node-3", "1.37.0", later)

	old := updated(t)
	linstor.From(old).Controller.Version = "1.35.3"

	for name, c := range map[string]*model.Cluster{
		"node-1 ahead with the satellite of the release before":   runs(unstaged, "node-1"),
		"node-1 ahead and every satellite staged":                 runs(offering(readyToUpgrade(t), target), "node-1"),
		"node-3 ahead with the satellite of a later release":      differing,
		"every member on the target and the controller on 1.35.3": old,
	} {
		t.Run(name, func(t *testing.T) {
			requireNames(t, "reboots", rebootsIn(plans(c)), []string{"node-2", "node-3", "node-1"})
		})
	}

	// What an update that rolled only node-2 and node-3 leaves.
	left := updated(t)
	setConnection(linstor.From(left), "node-1", "VERSION_MISMATCH")

	p := plans(left)
	requireNames(t, "reboots with node-1 left behind", rebootsIn(p), []string{"node-1"})
	requireHold(t, p.Gates(), left)

	// A run's models have no offer, and no member is behind the target.
	incusos.From(left).Offers = nil

	for _, name := range []string{"stage node-1's satellite", "stage node-2's satellite", "stage node-3's satellite", upgrade} {
		requireHolds(t, "the step "+name, entryOf(t, p, name).Step.Done, left, true)
	}

	current := updated(t)

	p = plans(current)
	if len(p.Entries()) > 0 || !saysNothing(p) {
		t.Errorf("with every satellite current the entries are %q and the notes %q, want none and one that says there is nothing to update", entryNames(p), p.Notes())
	}

	// The satellite of a later release that one member has already tells whether that one is another version.
	for version, want := range map[string][]string{"1.36.0": {}, "1.37.0": {"node-2", "node-3", "node-1"}} {
		ahead := updated(t)
		setSatellite(ahead, "node-2", version, later)
		requireNames(t, "reboots with node-2's satellite of a later release at "+version, rebootsIn(plans(ahead)), want)
	}

	linstor.From(left).Controller.Connection = ""

	for name, c := range map[string]*model.Cluster{"no controller": left, "an unread controller": silent(old), "no application": current} {
		if name == "no application" {
			changeNode(c, "node-1", func(n *incusos.Node) { n.Applications = nil })
		}

		needed, _ := linstor.Module{}.NeedsReboot(c, "node-1", target)
		if needed {
			t.Errorf("with %s node-1 needs a reboot, want none", name)
		}
	}

	// The release of a member's satellite tells without the controller.
	setSatellite(old, "node-1", "1.35.3", before)

	needed, why := linstor.Module{}.NeedsReboot(old, "node-1", target)
	requireError(t, why, "node-1 has staged the incus-linstor of "+before+", not that of "+target)

	if !needed {
		t.Error("with the satellite of the release before and an unread controller node-1 needs no reboot, want one")
	}
}

func TestStageSatellitePinsAgain(t *testing.T) {
	const (
		path     = "/os/1.0/applications/incus-linstor"
		check    = path + "/:check-update"
		unpinned = `{"config":{"of_a_newer_release":1,"pin_current_versions":false}}`
		pinned   = `{"config":{"of_a_newer_release":1,"pin_current_versions":true}}`
	)

	for name, tc := range map[string]struct {
		answer   int    // to the check
		cancels  bool   // the run is interrupted during the check
		keepsOff bool   // the node refuses to pin again
		want     string // in the error, "" for none
	}{
		"checked":            {answer: http.StatusOK},
		"a check that fails": {answer: http.StatusInternalServerError, want: "no space left"},
		"an interrupt":       {answer: http.StatusOK, cancels: true, want: "context canceled"},
		"no pin after it":    {answer: http.StatusOK, keepsOff: true, want: "node-1's incus-linstor may have stayed unpinned: PUT /1.0/applications/incus-linstor: 500 Internal Server Error read-only. Resume the operation, which pins it"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			node := threeNodes(t)[0]

			node.HandleFunc(path, func(r *http.Request) (int, any) {
				var put struct {
					Config struct {
						Pin bool `json:"pin_current_versions"`
					}
				}

				if r.Method == http.MethodPut && json.NewDecoder(r.Body).Decode(&put) == nil && tc.keepsOff && put.Config.Pin {
					return http.StatusInternalServerError, "read-only"
				}

				return http.StatusOK, map[string]any{"config": map[string]any{"pin_current_versions": true, "of_a_newer_release": 1}}
			})
			node.HandleFunc(check, func(r *http.Request) (int, any) {
				if tc.cancels {
					cancel()
					<-r.Context().Done()
				}

				return tc.answer, "no space left"
			})

			c := outdated(t)
			c.Nodes["node-1"] = model.Node{Address: node.Addr()}
			step := entryOf(t, updating(t, c, incusos.UpdateArgs{}, nil, linstor.Module{}), "stage node-1's satellite").Step

			err := step.Do(ctx, &plan.Action{Target: newTarget(t), Say: func(string) {}})
			if tc.want == "" && err != nil {
				t.Fatalf("Do: %v", err)
			}

			if tc.want != "" {
				requireContains(t, err, tc.want)
			}

			requests := slices.DeleteFunc(node.Requests(), func(r string) bool { return strings.HasPrefix(r, http.MethodGet) })
			requireNames(t, "changes", requests, []string{"PUT " + path, "POST " + check, "PUT " + path})
			requireNames(t, "configs", node.Bodies(path), []string{unpinned, pinned})
		})
	}
}

func TestTheSatelliteIsStaged(t *testing.T) {
	done := entryOf(t, updating(t, outdated(t), incusos.UpdateArgs{}, nil, linstor.Module{}), "stage node-1's satellite").Step.Done

	requireError(t, done(outdated(t)), "node-1 has staged the incus-linstor of "+before+", not that of "+target)
	requireHolds(t, "Done with the target's satellite", done, readyToUpgrade(t), true)

	newer := readyToUpgrade(t)
	setSatellite(newer, "node-1", "1.37.0", later)
	requireHolds(t, "Done with a newer one", done, newer, true)

	linstor.From(newer).Nodes["node-1"] = linstor.Node{Staged: "1.37.0"}
	requireError(t, done(newer), "node-1's incus-linstor isn't pinned")
}

func TestStagedSatellitesDiffer(t *testing.T) {
	p := updating(t, outdated(t), incusos.UpdateArgs{}, nil, linstor.Module{}, upgrader{})

	c := readyToUpgrade(t)
	requireHolds(t, "the wait with one version", entryOf(t, p, oneSatellite).Wait.Check, c, true)

	setSatellite(c, "node-2", "1.37.0", later)

	got := ending(t, p, oneSatellite, c)
	if got != "the nodes have different satellites staged: node-1 1.36.0, node-2 1.37.0, node-3 1.36.0. A newer release shipped while this update ran. No member was rebooted. Run virga operation abandon and the update again" {
		t.Fatalf("the wait ends with %q", got)
	}

	// The update that comes after it still rolls the release every member has staged.
	again := updating(t, c, incusos.UpdateArgs{}, nil, linstor.Module{}, upgrader{})
	requireHolds(t, "node-1's step", entryOf(t, again, "stage node-1's satellite").Step.Done, c, false)
	requireHolds(t, "node-2's step", entryOf(t, again, "stage node-2's satellite").Step.Done, c, true)
}

// newerController is how a wait ends on a controller 1.37.0 with satellite 1.36.0 staged.
const newerController = "LINSTOR's controller is 1.37.0, newer than the satellite 1.36.0 the members staged, and it can't go back. No member was rebooted. Once every member has staged a release with that satellite or a newer one, with POST /1.0/system/update/:check on its IncusOS API, run virga operation abandon and the update again"

func TestControllerNewerThanStaged(t *testing.T) {
	p := updating(t, outdated(t), incusos.UpdateArgs{}, nil, linstor.Module{}, upgrader{})

	names := entryNames(p)
	if slices.Index(names, oneSatellite) > slices.Index(names, upgrade) {
		t.Fatalf("the entries are %q, want the wait on the versions before the upgrade", names)
	}

	c := readyToUpgrade(t)
	linstor.From(c).Controller.Version = "1.37.0"

	got := ending(t, p, oneSatellite, c)
	if got != newerController {
		t.Fatalf("the wait ends with %q", got)
	}

	// The step after the wait would install over a controller nobody could read.
	report := entryOf(t, p, oneSatellite).Wait.Check(silent(readyToUpgrade(t)))
	requireError(t, report, "the controller wasn't read: no route")
	requireWontRecover(t, report, false)
}

func TestNoOneUpgradesTheController(t *testing.T) {
	p := updating(t, outdated(t), incusos.UpdateArgs{}, nil, linstor.Module{})
	w := entryOf(t, p, upgraded).Wait

	c := readyToUpgrade(t)
	report := w.Check(c)
	requireError(t, report, "LINSTOR's controller is 1.35.3 and the members staged satellite 1.36.0. Install version 1.36.0 where LINSTOR's controller runs, then run virga operation resume. No member was rebooted")
	requireWontRecover(t, report, true)

	linstor.From(c).Controller.Version = "1.36.0"
	requireHolds(t, "the wait with the controller upgraded", w.Check, c, true)

	linstor.From(c).Controller.Version = "1.37.0"

	got := ending(t, p, upgraded, c)
	if got != newerController {
		t.Fatalf("the wait ends with %q on a newer controller", got)
	}

	restarting := w.Check(silent(c))
	requireError(t, restarting, "the controller wasn't read: no route")
	requireWontRecover(t, restarting, false)
	requireContains(t, errors.New(w.OnFailure(restarting)), "If LINSTOR's controller runs in an instance that is stopped, start it with incus start", "resume the operation")
}

func TestControllerUpgraded(t *testing.T) {
	// The controller runs the version that is staged, the old one, before any satellite is.
	requireContains(t, linstor.ControllerUpgraded(outdated(t)), "node-1 has staged the incus-linstor of "+before+", not that of "+target)

	c := readyToUpgrade(t)
	linstor.From(c).Controller.Version = "1.36.0"
	requireHolds(t, "ControllerUpgraded in a run", linstor.ControllerUpgraded, c, true)
	requireHolds(t, "ControllerUpgraded on a resume after another release shipped", linstor.ControllerUpgraded, offering(c, later), true)

	// node-2 took the satellite of a release that shipped meanwhile, which is the same version.
	setSatellite(c, "node-2", "1.36.0", later)
	requireHolds(t, "ControllerUpgraded with the satellites of two releases", linstor.ControllerUpgraded, c, true)

	// Every member runs the target, and in a run no offer names it.
	current := updated(t)
	incusos.From(current).Offers = nil
	setSatellite(current, "node-1", "1.36.0", before)
	requireContains(t, linstor.ControllerUpgraded(current), "node-1 has staged the incus-linstor of "+before+", not that of "+target)
}

func TestAnUpgradeThatIsNotDoneGoesOn(t *testing.T) {
	// The members have staged target and its satellite, and LINSTOR's controller is of version.
	at := func(version string) *model.Cluster {
		c := readyToUpgrade(t)
		linstor.From(c).Controller.Version = version

		return c
	}

	unread := ahead(at("1.35.3"))
	linstor.From(unread).Nodes["node-2"] = linstor.Node{Unread: "refused"}

	// The run goes on with the resume of its plan.
	resume := updating(t, outdated(t), incusos.UpdateArgs{}, []string{"stage node-3's satellite", upgrade}, linstor.Module{}, upgrader{})

	for name, tc := range map[string]struct {
		c, mended *model.Cluster
		want      string
	}{
		"an older controller": {at("1.35.3"), ahead(at("1.35.3")), "LINSTOR's controller is 1.35.3 and the members staged satellite 1.36.0. Install version 1.36.0 where LINSTOR's controller runs, then run virga operation resume. No member was rebooted"},
		"a silent controller": {silent(at("1.35.3")), ahead(at("1.35.3")), "the controller wasn't read: no route. If LINSTOR's controller runs in an instance that is stopped, start it with incus start, or on a member that is Evacuated with incus cluster restore <remote>:<member>, and resume the operation"},
		"a newer controller":  {at("1.37.0"), nil, newerController},
		"an unread satellite": {unread, ahead(at("1.35.3")), "node-2's satellite wasn't read: refused"},
	} {
		t.Run(name, func(t *testing.T) {
			requireError(t, linstor.ControllerUpgraded(tc.c), tc.want)

			if tc.mended != nil {
				requireHold(t, resume.Gates(), tc.mended)

				left := firstLeft(t, resume, tc.mended)
				if left != "evacuate node-2" {
					t.Errorf("the resume goes on at %q, want the first reboot", left)
				}
			}
		})
	}
}

func TestAMemberThatStagedALaterReleaseByItself(t *testing.T) {
	// node-1's own check staged later once the update had staged target, so the pin left it the satellite of target.
	c := ahead(toStage(readyToUpgrade(t)))
	requireError(t, linstor.ControllerUpgraded(c), "node-1 has staged the incus-linstor of "+target+", not that of "+later+". No member was rebooted. Run virga operation abandon and the update again, which stages it")

	const stage = "stage node-1's satellite"

	resume := updating(t, outdated(t), incusos.UpdateArgs{}, []string{stage, upgrade}, linstor.Module{}, upgrader{})
	requireHolds(t, "node-1's step on a resume, which has nothing to stage", entryOf(t, resume, stage).Step.Done, c, true)

	const exact = 10485760

	linstor.From(c).Volumes = []linstor.VolumeDefinition{{Resource: "app", SizeKiB: exact, Exact: true, Devices: map[string]int64{"node-1": exact, "node-2": exact}, DevicesUnread: map[string]string{"node-3": noContainer}}}
	again := func() *plan.Plan {
		return updating(t, offering(c, later), incusos.UpdateArgs{}, nil, linstor.Module{}, upgrader{})
	}

	requireError(t, checkOf(t, again().Gates(), "the sizes of node-1's volumes were read")(c), "the size of containers/incus-volume-app wasn't read, no satellite gives its links and no container runs on node-3. Start a container on it whose disks aren't on LINSTOR")

	linstor.From(c).Volumes[0].Devices["node-3"] = exact

	next := again()
	requireHold(t, next.Gates(), c)
	requireHolds(t, "node-1's step of the next update", entryOf(t, next, stage).Step.Done, c, false)
}
