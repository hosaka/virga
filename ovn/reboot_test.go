package ovn_test

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/ovn"
	"hosaka.cc/virga/plan"
)

// The releases of a roll: the one the members run and the one each of them has staged.
const (
	runs   = "202612192303"
	stages = "202612240411"
)

// notRestored is how a wait before node-1's restore goes on.
const notRestored = "See to what the report names and resume the operation, which restores node-1. incus cluster restore <remote>:node-1 brings back what can't wait"

// twoOfThree is the report on member when it runs two of the three centrals.
func twoOfThree(member string) string {
	return member + " runs 2 of OVN's 3 centrals, and the databases take no change while it reboots. Move one to another member"
}

// oneUp is the report on member when one of the three centrals is up on the others, for the reasons of those that aren't.
func oneUp(member string, reasons ...string) string {
	return "OVN has 1 of its 3 centrals up on other members than " + member + ", and needs 2 while " + member + " reboots: " + strings.Join(reasons, ", ")
}

// What the reports say of node-1's central once it is down, with its instance known and without.
const (
	down1     = "default/ovn-central-1 wasn't read: no running instance has the address 10.0.0.101"
	unknown1  = "OVN's central at 10.0.0.101 wasn't read: no running instance has the address 10.0.0.101"
	noAddress = "no running instance has the address 10.0.0.101"
)

// moveTo has the central at index i run on member.
func moveTo(c *model.Cluster, i int, member string) {
	ovn.From(c).Centrals[i].Member = member
	cluster.From(c).Instances[i+1].Member = member
}

// theMembers are the members of powered, in the order an update rolls them.
var theMembers = []string{"node-1", "node-2", "node-3"}

// majorityGate is the name of the gate on what is left of the centrals without member.
func majorityGate(member string) string {
	return "OVN keeps its majority without " + member
}

// readyWait, leaderWait and backWait are the names of the module's waits around member's reboot.
func readyWait(member string) string  { return "OVN is ready for " + member + "'s reboot" }
func leaderWait(member string) string { return "OVN has a leader before " + member + "'s restore" }
func backWait(member string) string   { return "OVN is ready with " + member + " back" }

// waitsOf are the module's waits around the reboot of each of members.
func waitsOf(members ...string) []string {
	var waits []string
	for _, member := range members {
		waits = append(waits, readyWait(member), leaderWait(member), backWait(member))
	}

	return waits
}

// rebootable is changedTo with what a reboot and an update read beside it: every member is ready, runs one release and has staged the other.
func rebootable(change func(c *model.Cluster, s *ovn.State)) *model.Cluster {
	c := changedTo(change)

	for name := range incusos.From(c).Nodes {
		incusos.From(c).Nodes[name] = incusos.Node{Release: runs, NextRelease: stages, Ready: true, BootID: "first of " + name}
	}

	return c
}

// bootAgain gives member another boot than rebootable's.
func bootAgain(c *model.Cluster, member string) {
	n := incusos.From(c).Nodes[member]
	n.BootID = "second of " + member
	incusos.From(c).Nodes[member] = n
}

// rolled has member run the release that rebootable has staged, after another boot.
func rolled(c *model.Cluster, member string) {
	bootAgain(c, member)

	n := incusos.From(c).Nodes[member]
	n.Release, n.NextRelease = stages, stages
	incusos.From(c).Nodes[member] = n
}

// asIs changes nothing.
func asIs(*model.Cluster, *ovn.State) {}

// reboot is the intent to reboot member.
func reboot(member string) op.Intent {
	return incusos.Reboot.With(incusos.RebootArgs{Member: member})
}

// update is the intent to update the cluster.
func update() op.Intent {
	return incusos.Update.With(incusos.UpdateArgs{})
}

// withoutOVN is the plan of intent built from c by incusos and cluster alone.
func withoutOVN(t *testing.T, c *model.Cluster, intent op.Intent, began []string) *plan.Plan {
	t.Helper()

	return planBy(t, []module.Module{incusos.Module{}, cluster.Module{}}, c, intent, began)
}

// ofOVN are those of names that aren't in others, the names of a plan without the module.
func ofOVN(names, others []string) []string {
	return slices.DeleteFunc(slices.Clone(names), func(name string) bool { return slices.Contains(others, name) })
}

// requirePart fails the test unless gates and waits are what the module adds to the plan of intent built from c.
func requirePart(t *testing.T, c *model.Cluster, intent op.Intent, began, gates, waits []string) *plan.Plan {
	t.Helper()

	p, bare := planOf(t, c, intent, began), withoutOVN(t, c, intent, began)
	requireNames(t, "gates of OVN", ofOVN(gateNames(p), gateNames(bare)), gates)
	requireNames(t, "waits of OVN", ofOVN(entryNames(p), entryNames(bare)), waits)

	return p
}

// requireReport fails the test unless want is what the wait name of p fails with on c, "" when it holds.
func requireReport(t *testing.T, p *plan.Plan, name string, c *model.Cluster, want string) {
	t.Helper()

	got := ""

	err := waitOf(t, p, name).Check(c)
	if err != nil {
		got = err.Error()
	}

	if got != want {
		t.Errorf("the wait %s says\n%q\nwant\n%q", name, got, want)
	}
}

func TestRebootPlan(t *testing.T) {
	c := rebootable(asIs)
	p := planOf(t, c, reboot("node-1"), nil)

	requireNames(t, "gates", gateNames(p), []string{
		"node-1 is a member and answers", "node-1 is online or evacuated", "every member but node-1 is online", "no node runs incus-linstor",
		"the instances on node-1 were read",
		knownGate, networkGate, completeName, majorityGate("node-1"),
	})
	requireRefusals(t, p, c, map[string]string{})
	requireNames(t, "entries", entryNames(p), []string{
		readyWait("node-1"),
		"every member but node-1 is online",
		"evacuate node-1",
		"every member but node-1 is still up",
		"reboot node-1",
		"node-1 is ready and back in the cluster",
		"node-1 and the others reach each other",
		leaderWait("node-1"),
		"restore node-1",
		backWait("node-1"),
		"every member reaches the others",
	})

	bare := withoutOVN(t, c, reboot("node-1"), nil)
	requireNames(t, "notes", p.Notes(), bare.Notes())

	if len(p.Posts()) != len(bare.Posts()) {
		t.Errorf("the plan has %d postconditions, want the %d it has without OVN", len(p.Posts()), len(bare.Posts()))
	}

	for gate, want := range map[string]time.Duration{knownGate: 10 * time.Second, networkGate: 0, completeName: 10 * time.Second, majorityGate("node-1"): 0} {
		if p.Within(gate) != want {
			t.Errorf("the gate %s has %s to hold, want %s", gate, p.Within(gate), want)
		}
	}

	for _, name := range waitsOf("node-1") {
		if waitOf(t, p, name).Deadline != 5*time.Minute {
			t.Errorf("the wait %s has %s, want 5 minutes", name, waitOf(t, p, name).Deadline)
		}

		requireReport(t, p, name, c, "")
	}
}

// withCentrals is rebootable with total centrals, the first on of them on node-1 and the others on the members after it in turn, each instance after change.
func withCentrals(on, total int, change func(i *cluster.Instance)) *model.Cluster {
	return rebootable(func(c *model.Cluster, s *ovn.State) {
		local := cluster.From(c)
		s.Centrals, local.Instances = nil, local.Instances[:1]

		var raft ovn.Raft
		for n := range total {
			raft.Servers = append(raft.Servers, fmt.Sprintf("tcp:10.0.0.10%d:6643", n+1))
		}

		raft.Status, raft.Leader = "cluster member", "self"

		for n := range total {
			member := "node-1"
			if n >= on {
				member = theMembers[1+(n-on)%2]
			}

			i := cluster.Instance{Project: "default", Name: fmt.Sprintf("ovn-central-%d", n+1), Type: "container", Member: member, Status: "Running", Networks: []string{"infra"}}
			change(&i)
			local.Instances = append(local.Instances, i)
			s.Centrals = append(s.Centrals, ovn.Central{Address: fmt.Sprintf("10.0.0.10%d", n+1), Project: i.Project, Instance: i.Name, Member: member, Northbound: raft, Southbound: raft})
		}
	})
}

// Every central on the member is down for as long as the member is, wherever the evacuation takes it.
func TestRebootKeepsTheMajority(t *testing.T) {
	const (
		noChange = ", and the databases take no change while it reboots. "
		move     = "Move one to another member"
		moveTwo  = "Move two to other members"
		three    = "Run three centrals on three members"
	)

	for _, tc := range []struct {
		on, total int
		want      string // "" when the gate holds
	}{
		{0, 3, ""},
		{1, 3, ""},
		{2, 3, "node-1 runs 2 of OVN's 3 centrals" + noChange + move},
		{3, 3, "node-1 runs 3 of OVN's 3 centrals" + noChange + moveTwo},
		{1, 4, ""},
		{2, 4, "node-1 runs 2 of OVN's 4 centrals" + noChange + three},
		{2, 5, ""},
		{3, 5, "node-1 runs 3 of OVN's 5 centrals" + noChange + move},
		{4, 5, "node-1 runs 4 of OVN's 5 centrals" + noChange + moveTwo},
		{5, 5, "node-1 runs 5 of OVN's 5 centrals" + noChange + "Move three to other members"},
		{1, 1, "node-1 runs OVN's only central" + noChange + three},
		{1, 2, "node-1 runs 1 of OVN's 2 centrals" + noChange + three},
		{2, 2, "node-1 runs 2 of OVN's 2 centrals" + noChange + three},
	} {
		for how, change := range map[string]func(i *cluster.Instance){
			"cluster.evacuate=stop":    func(i *cluster.Instance) { i.Evacuate = "stop" },
			"a device that can't move": func(i *cluster.Instance) { i.FixedBy = []string{"data"} },
			"cluster.evacuate=migrate": func(i *cluster.Instance) { i.Evacuate = "migrate" },
		} {
			t.Run(fmt.Sprintf("%d of %d by %s", tc.on, tc.total, how), func(t *testing.T) {
				c, want := withCentrals(tc.on, tc.total, change), map[string]string{}
				if tc.want != "" {
					want[majorityGate("node-1")] = tc.want
				}

				requireRefusals(t, planOf(t, c, reboot("node-1"), nil), c, want)
			})
		}
	}

	// Four members can carry four centrals.
	four := withCentrals(2, 4, func(*cluster.Instance) {})
	four.Members["node-4"] = model.Member{Status: model.Online}

	got := refusals(planOf(t, rebootable(asIs), reboot("node-1"), nil), four)[majorityGate("node-1")]
	if got != "node-1 runs 2 of OVN's 4 centrals"+noChange+move {
		t.Errorf("with a fourth member the gate %s refuses with %q, want it to have one moved", majorityGate("node-1"), got)
	}

	// It is judged where the centrals run by then.
	requireRefusals(t, planOf(t, rebootable(asIs), reboot("node-1"), nil), withCentrals(2, 3, func(*cluster.Instance) {}),
		map[string]string{majorityGate("node-1"): "node-1 runs 2 of OVN's 3 centrals" + noChange + move})
}

func TestRebootRefuses(t *testing.T) {
	const (
		notKnown = "Virga can't tell which instances OVN's centrals run in: "
		twins    = "several instances have the address 10.0.0.103: default/ovn-central-3 and team/twin"
		onApps   = "default/ovn-central-1 is on the OVN network apps, which only starts once the centrals answer. Move it to a network that isn't OVN's"
		two      = "node-1 runs 2 of OVN's 3 centrals, and the databases take no change while it reboots. Move one to another member"
	)

	majority := majorityGate("node-1")
	p := planOf(t, rebootable(asIs), reboot("node-1"), nil)

	for _, tc := range []struct {
		name   string
		change func(c *model.Cluster, s *ovn.State)
		want   map[string]string
	}{
		{"a central that isn't known", func(_ *model.Cluster, s *ovn.State) { hide(s, 2, twins) }, map[string]string{
			knownGate: notKnown + twins, networkGate: waitsOn(knownGate), completeName: waitsOn(knownGate), majority: waitsOn(knownGate),
		}},
		{"one that isn't known beside two on the member", func(_ *model.Cluster, s *ovn.State) {
			s.Centrals[1].Member = "node-1"
			hide(s, 2, twins)
		}, map[string]string{knownGate: notKnown + twins, networkGate: waitsOn(knownGate), completeName: waitsOn(knownGate), majority: two}},
		{"a central that stopped beside one on the member", func(_ *model.Cluster, s *ovn.State) {
			s.Centrals[2].Member = "node-1"
			down(s, 2)
		}, map[string]string{completeName: down3, majority: two}},
		{
			"a stopped one that no run saw", func(_ *model.Cluster, s *ovn.State) { hide(s, 2, "no running instance has the address 10.0.0.103") },
			map[string]string{completeName: "OVN's central at 10.0.0.103 wasn't read: no running instance has the address 10.0.0.103"},
		},
		{"a central on an OVN network", func(c *model.Cluster, _ *ovn.State) { putOn(c, 1, "apps") }, map[string]string{networkGate: onApps}},
		{"a key that doesn't parse any more", func(_ *model.Cluster, s *ovn.State) {
			*s = ovn.State{Connection: "x", Unread: badKey, ChassisUnread: badKey}
		}, map[string]string{knownGate: notKnown + badKey, networkGate: waitsOn(knownGate), completeName: waitsOn(knownGate), majority: waitsOn(knownGate)}},
		{
			"a key that was unset since", func(_ *model.Cluster, s *ovn.State) { *s = ovn.State{} },
			map[string]string{knownGate: unset, networkGate: waitsOn(knownGate), completeName: waitsOn(knownGate), majority: waitsOn(knownGate)},
		},
		{"all of them outside now", moveOut, map[string]string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requireRefusals(t, p, rebootable(tc.change), tc.want)
		})
	}
}

func TestUpdateGatesOnce(t *testing.T) {
	c := rebootable(asIs)
	p := requirePart(t, c, update(), nil,
		[]string{knownGate, networkGate, completeName, majorityGate("node-1"), majorityGate("node-2"), majorityGate("node-3")},
		waitsOf(theMembers...))
	requireRefusals(t, p, c, map[string]string{})

	// Each member's gate judges that member alone.
	requireRefusals(t, p, withCentrals(2, 3, func(*cluster.Instance) {}), map[string]string{
		majorityGate("node-1"): "node-1 runs 2 of OVN's 3 centrals, and the databases take no change while it reboots. Move one to another member",
	})
}

// An update that reboots no member takes no central down.
func TestAnUpdateThatOnlyStagesAddsNothing(t *testing.T) {
	requirePart(t, rebootable(asIs), incusos.Update.With(incusos.UpdateArgs{StageOnly: true}), nil, nil, nil)
}

func TestRebootWaits(t *testing.T) {
	const (
		noChassis  = "node-2 has no chassis of its host name, node-2.virga.test"
		noPort     = "default/apps hasn't started on node-3: its port to the uplink isn't there. Incus tries again every minute"
		noLeader   = " northbound database has no leader, " + disconnected
		leaderless = "default/ovn-central-1's" + noLeader + ", default/ovn-central-2's" + noLeader + ", default/ovn-central-3's" + noLeader
	)

	p := planOf(t, rebootable(asIs), reboot("node-1"), nil)

	for _, tc := range []struct {
		name                string
		change              func(c *model.Cluster, s *ovn.State)
		ready, leader, back string
	}{
		{"a central down", func(_ *model.Cluster, s *ovn.State) { down(s, 2) }, down3, "", down3},
		{"a member without its chassis", func(_ *model.Cluster, s *ovn.State) { s.Chassis = slices.Delete(s.Chassis, 1, 2) }, noChassis, "", noChassis},
		{"a network without its port", func(_ *model.Cluster, s *ovn.State) {
			setOn(s, "node-3", ovn.NetworkOn{Status: "Created", PortMissing: true})
		}, noPort, "", noPort},
		{"all three at once", func(_ *model.Cluster, s *ovn.State) {
			down(s, 2)

			s.Chassis = slices.Delete(s.Chassis, 1, 2)

			setOn(s, "node-3", ovn.NetworkOn{Status: "Created", PortMissing: true})
		}, down3 + ", " + noChassis + ", " + noPort, "", down3 + ", " + noChassis + ", " + noPort},
		{"two centrals on the member", func(c *model.Cluster, _ *ovn.State) { moveTo(c, 1, "node-1") }, twoOfThree("node-1"), "", ""},
		{"no leader", func(_ *model.Cluster, s *ovn.State) {
			for i := range s.Centrals {
				s.Centrals[i].Northbound = ovn.Raft{Status: disconnected, Leader: "unknown", Servers: s.Centrals[i].Northbound.Servers}
			}
		}, leaderless, "OVN's northbound database has no leader: " + leaderless, leaderless},
		{"the key unset since", func(_ *model.Cluster, s *ovn.State) { *s = ovn.State{} }, unset, unset, unset},
	} {
		t.Run(tc.name, func(t *testing.T) {
			live := rebootable(tc.change)
			requireReport(t, p, readyWait("node-1"), live, tc.ready)
			requireReport(t, p, leaderWait("node-1"), live, tc.leader)
			requireReport(t, p, backWait("node-1"), live, tc.back)
		})
	}

	listless := rebootable(func(c *model.Cluster, _ *ovn.State) { c.Server, c.Members, c.MembersUnread = nil, nil, "no quorum" })
	for _, name := range waitsOf("node-1") {
		err := waitOf(t, p, name).Check(listless)
		if !errors.Is(err, model.ErrMembersUnread) {
			t.Errorf("without the members the wait %s returned %v, want ErrMembersUnread", name, err)
		}
	}
}

func TestRebootWaitsSayHowToGoOn(t *testing.T) {
	const left = "node-1 is restored, and OVN has to be complete before a member goes down again. See to what the report names and resume the operation"

	for _, change := range []func(*model.Cluster, *ovn.State){asIs, moveOut} {
		p := planOf(t, rebootable(change), reboot("node-1"), nil)

		if waitOf(t, p, readyWait("node-1")).OnFailure != nil {
			t.Errorf("the wait %s says how to go on, want nothing more than its report", readyWait("node-1"))
		}

		got := waitOf(t, p, backWait("node-1")).OnFailure(errors.New("boom"))
		if got != left {
			t.Errorf("the failure of the wait %s says\n%q\nwant\n%q", backWait("node-1"), got, left)
		}
	}

	for _, tc := range []struct {
		began    []string
		finished map[string]bool
		want     string
	}{
		{nil, nil, notRestored},
		{[]string{"evacuate node-1", "reboot node-1"}, nil, notRestored},
		{[]string{"evacuate node-1", "reboot node-1", "restore node-1"}, nil, strings.Replace(notRestored, ", which restores node-1", "", 1)},
		{[]string{"evacuate node-1", "reboot node-1", "restore node-1"}, map[string]bool{"restore node-1": true}, ""},
	} {
		p := planOf(t, rebootable(asIs), reboot("node-1"), tc.began)
		p.SetFinished(tc.finished)

		got := waitOf(t, p, leaderWait("node-1")).OnFailure(errors.New("boom"))
		if got != tc.want {
			t.Errorf("once %q began and %v finished the failure of the wait %s says\n%q\nwant\n%q", tc.began, tc.finished, leaderWait("node-1"), got, tc.want)
		}
	}
}

func TestTheReadyWaitPassesOverADownMember(t *testing.T) {
	p := planOf(t, rebootable(asIs), reboot("node-1"), nil)

	// node-3's central runs on node-2 by then, and nothing of node-3 is read.
	without := func(status model.MemberStatus) *model.Cluster {
		return rebootable(func(c *model.Cluster, s *ovn.State) {
			c.Members["node-3"] = model.Member{Status: status}
			s.Centrals[2].Member = "node-2"
			s.Nodes["node-3"] = ovn.Node{Unread: "no route"}
			s.Chassis = s.Chassis[:2]
			delete(s.Networks[0].Members, "node-3")
		})
	}

	for _, name := range []string{readyWait("node-1"), backWait("node-1")} {
		requireReport(t, p, name, without(model.Offline), "")
		requireReport(t, p, name, without(model.Online), "node-3 wasn't read: no route, default/apps on node-3 wasn't read")
	}
}

// evacuatedNow is rebootable with member evacuated and its central, at index i, stopped with it.
func evacuatedNow(member string, i int) *model.Cluster {
	return rebootable(func(c *model.Cluster, s *ovn.State) {
		c.Members[member] = model.Member{Status: model.Evacuated}
		down(s, i)
	})
}

func TestAResumeOfAnEvacuatedMember(t *testing.T) {
	for _, tc := range []struct {
		intent op.Intent
		waits  []string
	}{
		{reboot("node-1"), waitsOf("node-1")},
		{update(), waitsOf(theMembers...)},
	} {
		p := requirePart(t, rebootable(asIs), tc.intent, []string{"evacuate node-1"}, nil, tc.waits)

		live := evacuatedNow("node-1", 0)
		requireRefusals(t, p, live, map[string]string{})
		requireReport(t, p, readyWait("node-1"), live, "")
		requireReport(t, p, leaderWait("node-1"), live, "")
		requireReport(t, p, backWait("node-1"), live, down1)
	}
}

func TestAResumedRollPassesTheMemberBehindIt(t *testing.T) {
	p := requirePart(t, rebootable(asIs), update(), []string{"evacuate node-1", "reboot node-1", "restore node-1", "evacuate node-2"}, nil, waitsOf("node-2", "node-3"))

	// Until node-2 is restored its central is down, for which no wait before that restore holds the roll up.
	live := evacuatedNow("node-2", 1)
	requireRefusals(t, p, live, map[string]string{})
	requireReport(t, p, readyWait("node-2"), live, "")
	requireReport(t, p, leaderWait("node-2"), live, "")

	names := entryNames(p)
	if slices.Index(names, leaderWait("node-2")) > slices.Index(names, "restore node-2") {
		t.Errorf("the entries are %q, want the wait for a leader before node-2's restore", names)
	}
}

// The gates judge a central where it ran when they were asked, and a resumed roll has none.
func TestNoEvacuationTakesACentralThatMoved(t *testing.T) {
	for _, began := range [][]string{nil, {"check node-1"}, {"evacuate node-1", "reboot node-1", "restore node-1"}} {
		p := planOf(t, rebootable(asIs), update(), began)
		live := rebootable(func(c *model.Cluster, _ *ovn.State) { moveTo(c, 0, "node-2") })

		requireReport(t, p, readyWait("node-2"), live, twoOfThree("node-2"))
		requireReport(t, p, readyWait("node-3"), live, "")
		requireReport(t, p, backWait("node-1"), live, "")
	}
}

// An evacuation that failed can leave the member Online, and another central can go down before the resume asks for it again.
func TestAResumeOfAnEvacuationThatFailed(t *testing.T) {
	p := planOf(t, rebootable(asIs), update(), []string{"evacuate node-1", "reboot node-1", "restore node-1", "evacuate node-2"})

	names := entryNames(p)
	if slices.Index(names, readyWait("node-2")) > slices.Index(names, "evacuate node-2") {
		t.Errorf("the entries are %q, want the wait %s before node-2's evacuation", names, readyWait("node-2"))
	}

	// As a member that is status, with its own central down and those at each of others.
	as := func(status model.MemberStatus, others ...int) func(c *model.Cluster, s *ovn.State) {
		return func(c *model.Cluster, s *ovn.State) {
			c.Members["node-2"] = model.Member{Status: status}
			down(s, 1)

			for _, i := range others {
				down(s, i)
			}
		}
	}

	for _, tc := range []struct {
		name   string
		change func(c *model.Cluster, s *ovn.State)
		want   string
	}{
		{"everything is up", asIs, ""},
		{"the member's own central is down", func(_ *model.Cluster, s *ovn.State) { down(s, 1) }, ""},
		{"another central is down", func(_ *model.Cluster, s *ovn.State) { down(s, 0) }, oneUp("node-2", down1)},
		{"another central's instance isn't known", func(_ *model.Cluster, s *ovn.State) { hide(s, 0, noAddress) }, oneUp("node-2", unknown1)},
		{"another central is up on the member itself", func(c *model.Cluster, _ *ovn.State) { moveTo(c, 0, "node-2") }, twoOfThree("node-2")},
		{"another central is in one raft alone", func(_ *model.Cluster, s *ovn.State) {
			s.Centrals[0].Southbound = ovn.Raft{Status: disconnected, Leader: "unknown", Servers: s.Centrals[0].Southbound.Servers}
		}, oneUp("node-2", "default/ovn-central-1's southbound database has no leader, "+disconnected)},
		{"another central knows no leader", func(_ *model.Cluster, s *ovn.State) { s.Centrals[0].Northbound.Leader = "unknown" }, oneUp("node-2", "default/ovn-central-1's northbound database has no leader")},
		{"a chassis and a port are missing", func(_ *model.Cluster, s *ovn.State) {
			s.Chassis = s.Chassis[:2]
			setOn(s, "node-3", ovn.NetworkOn{Status: "Created", PortMissing: true})
		}, ""},
		{"the member has booted again", func(c *model.Cluster, s *ovn.State) {
			down(s, 0)
			bootAgain(c, "node-2")
		}, ""},
		{"the member is Evacuated", as(model.Evacuated, 0), ""},
		{"it is still Evacuating", as(model.Evacuating, 0), ""},
		// Each of these can come back Online and is evacuated then.
		{"it is Offline", as(model.Offline, 0), oneUp("node-2", down1)},
		{"it is Offline and the others are up", as(model.Offline), ""},
		{"it is Blocked", as(model.Blocked, 0), oneUp("node-2", down1)},
		{"it is Blocked and the others are up", as(model.Blocked), ""},
		{"it is Restoring", as(model.Restoring, 0), oneUp("node-2", down1)},
		{"it is Restoring and the others are up", as(model.Restoring), ""},
		{"the centrals are outside", moveOut, ""},
		{"the key was unset since", func(_ *model.Cluster, s *ovn.State) { *s = ovn.State{} }, unset},
	} {
		t.Run(tc.name, func(t *testing.T) {
			live := rebootable(asIs)
			tc.change(live, ovn.From(live))
			requireReport(t, p, readyWait("node-2"), live, tc.want)
		})
	}

	listless := rebootable(func(c *model.Cluster, _ *ovn.State) { c.Server, c.Members, c.MembersUnread = nil, nil, "no quorum" })

	err := waitOf(t, p, readyWait("node-2")).Check(listless)
	if !errors.Is(err, model.ErrMembersUnread) {
		t.Errorf("without the members the wait %s returned %v, want ErrMembersUnread", readyWait("node-2"), err)
	}
}

// abandoned is what a reboot of node-1 that was abandoned after the evacuation leaves to a new operation, which knows no instance of the central that stopped.
func abandoned(c *model.Cluster, s *ovn.State) {
	c.Members["node-1"] = model.Member{Status: model.Evacuated}
	hide(s, 0, noAddress)
}

func TestARebootOfAMemberLeftEvacuated(t *testing.T) {
	const twins = "several instances have the address 10.0.0.103: default/ovn-central-3 and team/twin"

	for _, began := range [][]string{nil, {"another step"}} {
		c := rebootable(abandoned)
		p := requirePart(t, c, reboot("node-1"), began, []string{knownGate, networkGate, completeName, majorityGate("node-1")}, waitsOf("node-1"))

		requireRefusals(t, p, c, map[string]string{})
		requireReport(t, p, readyWait("node-1"), c, "")
		requireReport(t, p, leaderWait("node-1"), c, "")
		requireReport(t, p, backWait("node-1"), c, unknown1)

		for _, tc := range []struct {
			name    string
			change  func(c *model.Cluster, s *ovn.State)
			refused map[string]string
			ready   string
		}{
			{"one other central is up", func(c *model.Cluster, s *ovn.State) {
				abandoned(c, s)
				down(s, 2)
			}, map[string]string{completeName: oneUp("node-1", unknown1, down3)}, oneUp("node-1", unknown1, down3)},
			{"one other central is up, and its own is known", func(c *model.Cluster, s *ovn.State) {
				c.Members["node-1"] = model.Member{Status: model.Evacuated}
				down(s, 0)
				down(s, 2)
			}, map[string]string{completeName: oneUp("node-1", down3) + ". incus cluster restore <remote>:node-1 starts the central that stopped with node-1"}, oneUp("node-1", down3)},
			{"its central is up on another member", func(c *model.Cluster, _ *ovn.State) {
				c.Members["node-1"] = model.Member{Status: model.Evacuated}
				moveTo(c, 0, "node-2")
			}, map[string]string{}, ""},
			{"a chassis and a port are missing", func(c *model.Cluster, s *ovn.State) {
				abandoned(c, s)

				s.Chassis = s.Chassis[:2]

				setOn(s, "node-3", ovn.NetworkOn{Status: "Created", PortMissing: true})
			}, map[string]string{}, ""},
			{"another central's instance isn't known", func(c *model.Cluster, s *ovn.State) {
				abandoned(c, s)
				hide(s, 2, twins)
			}, map[string]string{
				knownGate:    "Virga can't tell which instances OVN's centrals run in: " + twins,
				networkGate:  waitsOn(knownGate),
				completeName: waitsOn(knownGate), majorityGate("node-1"): waitsOn(knownGate),
			}, oneUp("node-1", unknown1, "OVN's central at 10.0.0.103 wasn't read: "+twins)},
			{"the centrals are outside", func(c *model.Cluster, s *ovn.State) {
				moveOut(c, s)
				c.Members["node-1"] = model.Member{Status: model.Evacuated}
			}, map[string]string{}, ""},
			{"it is Online by now", func(_ *model.Cluster, s *ovn.State) { hide(s, 0, noAddress) }, map[string]string{completeName: unknown1}, unknown1},
		} {
			t.Run(fmt.Sprintf("%s, begun %q", tc.name, began), func(t *testing.T) {
				live := rebootable(tc.change)
				requireRefusals(t, p, live, tc.refused)
				requireReport(t, p, readyWait("node-1"), live, tc.ready)
			})
		}
	}

	// The update sends to the reboot that finishes it, and has no reason of OVN's beside that.
	c := rebootable(abandoned)
	requireRefusals(t, planOf(t, c, update(), nil), c, map[string]string{
		"no member is evacuated": "node-1 is Evacuated, as after a reboot that didn't finish. Finish it with virga incusos reboot node-1",
	})
}

// The evacuation was done before the operation began, so its reboot is the first step that tells how far an earlier run got.
func TestAResumedRebootOfAMemberLeftEvacuated(t *testing.T) {
	p := requirePart(t, rebootable(abandoned), reboot("node-1"), []string{"reboot node-1"}, nil, waitsOf("node-1"))

	// As a member that is status, with the third central down beside its own.
	as := func(status model.MemberStatus) func(c *model.Cluster, s *ovn.State) {
		return func(c *model.Cluster, s *ovn.State) {
			abandoned(c, s)

			c.Members["node-1"] = model.Member{Status: status}

			down(s, 2)
		}
	}

	for _, tc := range []struct {
		name                string
		change              func(c *model.Cluster, s *ovn.State)
		ready, leader, back string
	}{
		{"it is off", func(c *model.Cluster, s *ovn.State) {
			abandoned(c, s)
			hide(s, 0, cluster.NoState+"default/ovn-central-1, which may have a central's address")
		}, "", "", "OVN's central at 10.0.0.101 wasn't read: " + cluster.NoState + "default/ovn-central-1, which may have a central's address"},
		{"it is Restoring", func(c *model.Cluster, s *ovn.State) {
			abandoned(c, s)

			c.Members["node-1"] = model.Member{Status: model.Restoring}
		}, "", "", unknown1},
		{"it is back with its central still stopped", abandoned, "", "", unknown1},
		{"it is restored with its central still stopped", func(_ *model.Cluster, s *ovn.State) { down(s, 0) }, "", "", down1},
		{"all is back", asIs, "", "", ""},
		{"it is Evacuated beside a central that is down", as(model.Evacuated), "", "", unknown1 + ", " + down3},
		{"it is Evacuating beside one", as(model.Evacuating), "", "", unknown1 + ", " + down3},
		{"it was restored by hand beside one", as(model.Online), oneUp("node-1", unknown1, down3), "", unknown1 + ", " + down3},
		{"it is Offline beside one", as(model.Offline), oneUp("node-1", unknown1, down3), "", unknown1 + ", " + down3},
		{"it is Blocked beside one", as(model.Blocked), oneUp("node-1", unknown1, down3), "", unknown1 + ", " + down3},
		{"it is Restoring beside one", as(model.Restoring), oneUp("node-1", unknown1, down3), "", unknown1 + ", " + down3},
		{"it has booted again beside one", func(c *model.Cluster, s *ovn.State) {
			as(model.Online)(c, s)
			bootAgain(c, "node-1")
		}, "", "", unknown1 + ", " + down3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			live := rebootable(asIs)
			tc.change(live, ovn.From(live))
			requireRefusals(t, p, live, map[string]string{})
			requireReport(t, p, readyWait("node-1"), live, tc.ready)
			requireReport(t, p, leaderWait("node-1"), live, tc.leader)
			requireReport(t, p, backWait("node-1"), live, tc.back)
		})
	}
}

func TestAResumeWithoutTheMembersWhileOneReboots(t *testing.T) {
	live := rebootable(func(c *model.Cluster, _ *ovn.State) {
		c.Members, c.MembersUnread = map[string]model.Member{}, "no route"
	})

	for _, tc := range []struct {
		planned *model.Cluster
		intent  op.Intent
		began   []string
		waits   []string
	}{
		{rebootable(abandoned), reboot("node-1"), []string{"reboot node-1"}, waitsOf("node-1")},
		{rebootable(asIs), reboot("node-1"), []string{"evacuate node-1", "reboot node-1"}, waitsOf("node-1")},
		{rebootable(asIs), update(), []string{"evacuate node-1", "reboot node-1"}, waitsOf(theMembers...)},
	} {
		p := requirePart(t, tc.planned, tc.intent, tc.began, nil, tc.waits)
		requireRefusals(t, p, live, map[string]string{})

		wait := waitOf(t, p, readyWait("node-1"))

		err := wait.Check(live)
		if !errors.Is(err, model.ErrMembersUnread) {
			t.Errorf("once %q began the wait %s returned %v, want ErrMembersUnread", tc.began, wait.Name, err)
		}

		if wait.Deadline != 15*time.Minute {
			t.Errorf("once %q began the wait %s has %s, want the 15 minutes a member may take to boot", tc.began, wait.Name, wait.Deadline)
		}

		got, want := "", strings.Replace(notRestored, "incus cluster", "Once its Incus answers, incus cluster", 1)
		if wait.OnFailure != nil {
			got = wait.OnFailure(model.ErrMembersUnread)
		}

		if got != want {
			t.Errorf("once %q began the failure of the wait %s says\n%q\nwant\n%q", tc.began, wait.Name, got, want)
		}
	}

	// Before its reboot began no member boots, so the wait is as long as any other.
	for _, name := range []string{readyWait("node-1"), readyWait("node-2")} {
		wait := waitOf(t, planOf(t, rebootable(asIs), update(), []string{"evacuate node-1"}), name)
		if wait.Deadline != 5*time.Minute || wait.OnFailure != nil {
			t.Errorf("the wait %s has %s and says how to go on %t, want 5 minutes and nothing more than its report", name, wait.Deadline, wait.OnFailure != nil)
		}
	}
}

// After an evacuation or a reboot that failed node-2 can be on its way back Online, and another evacuation would then take a second central down.
func TestNoResumeEvacuatesBesideACentralThatIsDown(t *testing.T) {
	leftEvacuated := func(c *model.Cluster, s *ovn.State) {
		c.Members["node-2"] = model.Member{Status: model.Evacuated}
		hide(s, 1, "no running instance has the address 10.0.0.102")
	}

	afterNode1 := []string{"evacuate node-1", "reboot node-1", "restore node-1"}

	for _, tc := range []struct {
		name    string
		planned *model.Cluster
		intent  op.Intent
		began   []string
	}{
		{"an evacuation", rebootable(asIs), reboot("node-2"), []string{"evacuate node-2"}},
		{"an evacuation in a roll", rebootable(asIs), update(), append(slices.Clone(afterNode1), "evacuate node-2")},
		{"a reboot", rebootable(asIs), reboot("node-2"), []string{"evacuate node-2", "reboot node-2"}},
		{"a reboot in a roll", rebootable(asIs), update(), append(slices.Clone(afterNode1), "evacuate node-2", "reboot node-2")},
		{"a reboot of a member left Evacuated", rebootable(leftEvacuated), reboot("node-2"), []string{"reboot node-2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := planOf(t, tc.planned, tc.intent, tc.began)

			// node-1 is rolled, and its central is what change takes down.
			live := func(status model.MemberStatus, change func(c *model.Cluster, s *ovn.State)) *model.Cluster {
				c := rebootable(change)
				c.Members["node-2"] = model.Member{Status: status}
				rolled(c, "node-1")

				return c
			}

			without1 := func(_ *model.Cluster, s *ovn.State) { down(s, 0) }

			requireRefusals(t, p, live(model.Online, without1), map[string]string{})

			for _, status := range []model.MemberStatus{model.Offline, model.Blocked, model.Restoring, model.Online} {
				requireNext(t, p, live(status, without1), readyWait("node-2"))
				requireNext(t, p, live(status, asIs), "evacuate node-2")
			}

			// Its own central is down already.
			requireNext(t, p, live(model.Evacuated, without1), "reboot node-2")
		})
	}
}

// requireNext fails the test unless a run of p that finds c does the step want next, or stops at the wait want. A probe counts as met.
func requireNext(t *testing.T, p *plan.Plan, c *model.Cluster, want string) {
	t.Helper()

	i := slices.IndexFunc(p.Entries(), func(e plan.Entry) bool {
		if e.Step != nil {
			return e.Step.Done == nil || e.Step.Done(c) != nil
		}

		return e.Wait.Check != nil && e.Wait.Check(c) != nil
	})

	got := ""
	if i >= 0 {
		got = p.Entries()[i].Name()
	}

	if got != want {
		t.Errorf("with node-2 %s the run comes to %q, want %q", c.Members["node-2"].Status, got, want)
	}
}

// A roll over three members is resumed from where an earlier run left it.
func TestResumesOfARoll(t *testing.T) {
	var (
		all      = []string{knownGate, networkGate, completeName, majorityGate("node-1"), majorityGate("node-2"), majorityGate("node-3")}
		first    = []string{"evacuate node-1", "reboot node-1", "restore node-1"}
		second   = append(slices.Clone(first), "evacuate node-2", "reboot node-2", "restore node-2")
		nextToGo = waitsOf("node-2", "node-3")
	)

	for _, tc := range []struct {
		name         string
		began        []string
		gates, waits []string
	}{
		{"before the first check", []string{"another step"}, all, waitsOf(theMembers...)},
		{"in the stage, or between it and the first evacuation", []string{"check node-1"}, nil, waitsOf(theMembers...)},
		{"node-1 evacuated", first[:1], nil, waitsOf(theMembers...)},
		{"node-1 down, or back and not restored", first[:2], nil, waitsOf(theMembers...)},
		{"node-1 restored, or between it and node-2", first, nil, waitsOf(theMembers...)},
		{"node-2 evacuated", second[:4], nil, nextToGo},
		{"node-2 down, or back and not restored", second[:5], nil, nextToGo},
		{"node-2's restore begun, whether or not it ended", second, nil, nextToGo},
		{"node-3 evacuated", append(slices.Clone(second), "evacuate node-3"), nil, waitsOf("node-3")},
		{"node-3 down, or back and not restored", append(slices.Clone(second), "evacuate node-3", "reboot node-3"), nil, waitsOf("node-3")},
		{"node-2 evacuated after node-1 was restored by hand", []string{"evacuate node-1", "reboot node-1", "evacuate node-2"}, nil, nextToGo},
		{"node-2 evacuated after node-1 was rebooted by hand", []string{"evacuate node-2"}, nil, nextToGo},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requirePart(t, rebootable(asIs), update(), tc.began, tc.gates, tc.waits)
		})
	}
}

// A stage that was cut short has the Incus of the member it got to wait for the members behind, which are Blocked, and what runs on that one isn't read.
func TestAnUpdateAfterAStageThatWasCutShort(t *testing.T) {
	const noState = cluster.NoState + "default/app, which may have a central's address"

	inside := func(_ *model.Cluster, s *ovn.State) { down(s, 0) }
	outside := func(c *model.Cluster, s *ovn.State) {
		moveOut(c, s)
		s.Outside = false
		hideAll(noState)(c, s)
	}

	blocked := func(change func(c *model.Cluster, s *ovn.State)) *model.Cluster {
		return rebootable(func(c *model.Cluster, s *ovn.State) {
			change(c, s)

			for _, member := range theMembers[1:] {
				c.Members[member] = model.Member{Status: model.Blocked, Message: "Needs updating to newer version"}
			}
		})
	}

	for _, tc := range []struct {
		name    string
		change  func(c *model.Cluster, s *ovn.State)
		refused map[string]string // by the gates once no member is Blocked
		ready   string            // the report of the wait before the first evacuation then
	}{
		{"a central on it", inside, map[string]string{completeName: down1}, down1},
		{
			"the centrals outside", outside,
			map[string]string{knownGate: "Virga can't tell which instances OVN's centrals run in: " + noState + brokenForGood, networkGate: waitsOn(knownGate), completeName: waitsOn(knownGate), majorityGate("node-1"): waitsOn(knownGate), majorityGate("node-2"): waitsOn(knownGate), majorityGate("node-3"): waitsOn(knownGate)},
			"OVN's central at 10.0.0.101 wasn't read: " + noState + ", OVN's central at 10.0.0.102 wasn't read: " + noState + ", OVN's central at 10.0.0.103 wasn't read: " + noState + ", OVN's chassis weren't read: no central that was read has a leader of its southbound database",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := blocked(tc.change)

			// Started anew and resumed.
			p := planOf(t, c, update(), nil)
			requireRefusals(t, p, c, map[string]string{})
			requireRefusals(t, planOf(t, c, update(), []string{"check node-1"}), c, map[string]string{})

			requireRefusals(t, p, rebootable(tc.change), tc.refused)
			requireReport(t, p, readyWait("node-1"), rebootable(tc.change), tc.ready)
			requireReport(t, p, readyWait("node-1"), rebootable(asIs), "")

			// No reboot begins beside a Blocked member, which incusos's gates refuse.
			requireRefusals(t, planOf(t, c, reboot("node-1"), nil), c, map[string]string{
				"every member but node-1 is online": "node-2 is Blocked: Needs updating to newer version, node-3 is Blocked: Needs updating to newer version",
			})
		})
	}
}

// Of a reboot that evacuated nothing yet the gates judge the cluster anew.
func TestAResumeBeforeTheEvacuation(t *testing.T) {
	p := requirePart(t, rebootable(asIs), reboot("node-1"), []string{"another step"}, []string{knownGate, networkGate, completeName, majorityGate("node-1")}, waitsOf("node-1"))
	live := withCentrals(2, 3, func(*cluster.Instance) {})

	// The refusal says nothing of apps, since the reboot stopped none.
	putOn(live, 1, "apps")
	requireRefusals(t, p, live, map[string]string{
		networkGate:            "default/ovn-central-1 is on the OVN network apps, which only starts once the centrals answer. Move it to a network that isn't OVN's",
		majorityGate("node-1"): "node-1 runs 2 of OVN's 3 centrals, and the databases take no change while it reboots. Move one to another member",
	})
}

func TestRebootWithTheCentralsOutside(t *testing.T) {
	const (
		note   = "OVN's centrals run in no instance of this cluster, 10.0.0.101, 10.0.0.102 and 10.0.0.103, so Virga doesn't judge their databases"
		noPort = "default/apps hasn't started on node-3: its port to the uplink isn't there. Incus tries again every minute"
	)

	c := rebootable(moveOut)

	portless := func(change func(c *model.Cluster, s *ovn.State)) *model.Cluster {
		return rebootable(func(c *model.Cluster, s *ovn.State) {
			change(c, s)
			setOn(s, "node-3", ovn.NetworkOn{Status: "Created", PortMissing: true})
		})
	}

	p := requirePart(t, c, reboot("node-1"), nil, []string{knownGate, networkGate}, []string{readyWait("node-1"), backWait("node-1")})
	requireRefusals(t, p, c, map[string]string{})
	requireNames(t, "notes of OVN", ofOVN(p.Notes(), withoutOVN(t, c, reboot("node-1"), nil).Notes()), []string{note})

	// While a member is down no search settles that they are outside.
	unsettled := rebootable(func(c *model.Cluster, s *ovn.State) {
		moveOut(c, s)
		s.Outside = false
	})

	for _, name := range []string{readyWait("node-1"), backWait("node-1")} {
		requireReport(t, p, name, c, "")
		requireReport(t, p, name, unsettled, "")
		requireReport(t, p, name, portless(moveOut), noPort)
	}

	p = requirePart(t, c, update(), nil, []string{knownGate, networkGate}, []string{
		readyWait("node-1"), backWait("node-1"), readyWait("node-2"), backWait("node-2"), readyWait("node-3"), backWait("node-3"),
	})
	requireNames(t, "notes of OVN in an update", ofOVN(p.Notes(), withoutOVN(t, c, update(), nil).Notes()), []string{note})

	// Once the evacuation or the reboot began nothing is left to ask before it.
	for _, began := range []string{"evacuate node-1", "reboot node-1"} {
		requirePart(t, c, reboot("node-1"), []string{began}, nil, []string{backWait("node-1")})
	}

	// A plan can be made before a search settles where they run.
	p = planOf(t, rebootable(asIs), reboot("node-1"), nil)
	for _, name := range waitsOf("node-1") {
		requireReport(t, p, name, c, "")
	}

	requireReport(t, p, readyWait("node-1"), portless(moveOut), noPort)
	requireReport(t, p, leaderWait("node-1"), portless(moveOut), "")
	requireReport(t, p, backWait("node-1"), portless(moveOut), noPort)
}

// A power-off's list tells of centrals outside only while nothing runs.
func TestRebootPassesOverTheListOfAPowerOff(t *testing.T) {
	const (
		notRead = "OVN's central at 10.0.0.101 wasn't read: no running instance has the address 10.0.0.101, OVN's central at 10.0.0.102 wasn't read: no running instance has the address 10.0.0.102, OVN's central at 10.0.0.103 wasn't read: no running instance has the address 10.0.0.103"
		chassis = "OVN's chassis weren't read: no central that was read has a leader of its southbound database"
	)

	p := planOf(t, rebootable(asIs), reboot("node-1"), nil)
	live := asleep(&cluster.Kept{ByPowerOff: true}, asIs)

	requireReport(t, p, readyWait("node-1"), live, notRead+", "+chassis)
	requireReport(t, p, leaderWait("node-1"), live, "OVN's northbound database has no leader: "+notRead+", OVN's southbound database has no leader: "+notRead)
	requireReport(t, p, backWait("node-1"), live, notRead+", "+chassis)
}

func TestRebootAddsNothing(t *testing.T) {
	c := rebootable(func(c *model.Cluster, s *ovn.State) {
		*s = ovn.State{Nodes: s.Nodes}
		putOn(c, 1, "apps")
	})

	for _, intent := range []op.Intent{reboot("node-1"), update()} {
		for _, began := range [][]string{nil, {"evacuate node-1"}} {
			p := requirePart(t, c, intent, began, nil, nil)
			requireNames(t, "notes with the key unset", p.Notes(), withoutOVN(t, c, intent, began).Notes())
		}
	}
}
