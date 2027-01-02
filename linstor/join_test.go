package linstor_test

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
)

// atVersion is a controller of version that the cluster's Incus uses.
func atVersion(version string) linstor.Controller {
	return linstor.Controller{Connection: "http://10.171.0.5:3370", Version: version}
}

// joinPlan is the plan of virga cluster join node-3, built from c.
func joinPlan(t *testing.T, c *model.Cluster) *plan.Plan {
	t.Helper()

	return planOf(t, c, cluster.Join.With(cluster.JoinArgs{Node: "node-3"}))
}

// joinGates are the gates of the module's part in the join of node.
func joinGates(node string) []string {
	return []string{"the linstor section, for " + node, node + "'s satellite is the controller's version", "LINSTOR lists no old storage pool on " + node, "the pool remote can place on " + node, "drive " + node + ":linstor"}
}

// joinEntries are the entries of the module's part in the join of node.
func joinEntries(node string) []string {
	return []string{
		"create pool linstor on " + node,
		"create volume linstor/linstor on " + node,
		"enable " + node + "'s satellite",
		"pin " + node + "'s incus-linstor",
		"register " + node + " in LINSTOR",
		node + "'s satellite is online",
		"create LINSTOR's storage pool on " + node,
	}
}

// insertAfter is names with more after the entry after.
func insertAfter(names []string, after string, more ...string) []string {
	return slices.Insert(slices.Clone(names), slices.Index(names, after)+1, more...)
}

// requirePart fails the test unless what the module adds to node-3's join on c is gates, and entries between the clear step and the node's local storage.
func requirePart(t *testing.T, c *model.Cluster, gates, entries []string) *plan.Plan {
	t.Helper()

	bare := joinPlan(t, founded(installed(t, nil), atVersion("1.35.3")))
	p := joinPlan(t, c)

	// Without the section the module refuses this join.
	bareGates := without(checkNames(bare.Gates()), "LINSTOR has a section, for node-3")
	requireNames(t, "gates", checkNames(p.Gates()), append(bareGates, gates...))
	requireNames(t, "entries", entryNames(p), insertAfter(entryNames(bare), "clear what an earlier join left of node-3", entries...))
	requireNames(t, "postconditions", checkNames(p.Posts()), checkNames(bare.Posts()))

	return p
}

// requireHold fails the test unless every one of gates holds on c.
func requireHold(t *testing.T, gates []model.NamedCheck, c *model.Cluster) {
	t.Helper()

	for _, gate := range gates {
		err := gate.Check(c)
		if err != nil {
			t.Errorf("the gate %s: %v, want it to hold", gate.Name, err)
		}
	}
}

func TestJoinPlan(t *testing.T) {
	c := founded(installed(t, remote), atVersion("1.35.3"))

	requireHold(t, requirePart(t, c, joinGates("node-3"), joinEntries("node-3")).Gates(), c)
}

func TestJoinOfADisklessNode(t *testing.T) {
	c := founded(installed(t, withoutStorage("node-3")), atVersion("1.35.3"))

	requirePart(t, c, append(joinGates("node-3")[:3], "the pool remote has a source for node-3"), []string{"enable node-3's satellite", "pin node-3's incus-linstor", "register node-3 in LINSTOR", "node-3's satellite is online"})
}

func TestJoinGateRefusesAWrongSection(t *testing.T) {
	c := founded(installed(t, withoutStorage("node-9")), atVersion("1.35.3"))
	p := requirePart(t, c, []string{"the linstor section, for node-3"}, nil)

	requireContains(t, checkOf(t, p.Gates(), "the linstor section, for node-3")(c), "module linstor", "node-9")
}

func TestJoinGateRefusesAnotherVersion(t *testing.T) {
	for _, tc := range []struct {
		ctl  linstor.Controller
		node linstor.Node
		want string
	}{
		{atVersion("1.36.0"), linstor.Node{Staged: "1.35.3"}, "node-3 has satellite 1.35.3 staged while the controller is 1.36.0. The join needs node-3 to have 1.36.0 staged"},
		{atVersion("1.35.3"), linstor.Node{Staged: "1.36.0"}, "node-3 has satellite 1.36.0 staged while the controller is 1.35.3. The join needs node-3 to have 1.35.3 staged, or the controller upgraded to 1.36.0"},
		{linstor.Controller{Connection: "x", Unread: "no route"}, linstor.Node{Staged: "1.35.3"}, "the controller wasn't read: no route"},
		{atVersion("1.35.3"), linstor.Node{Unread: "no route"}, "node-3's satellite wasn't read: no route"},
		{atVersion("1.35.3"), linstor.Node{}, "node-3 has no satellite staged" + getsApplication},
	} {
		c := founded(installed(t, remote), tc.ctl)
		linstor.From(c).Nodes["node-3"] = tc.node

		requireError(t, checkOf(t, joinPlan(t, c).Gates(), "node-3's satellite is the controller's version")(c), tc.want)
	}
}

func TestJoinWithoutASection(t *testing.T) {
	const (
		name = "LINSTOR has a section, for node-4"
		want = "node-4 can't join: storage.linstor.controller_connection is set and the topology has no linstor section, so the join can't register node-4 with LINSTOR. Write the section, and run this again"
	)

	// The topology of the recorded model has no fourth node.
	fourth := func(ctl linstor.Controller, section any) *model.Cluster {
		c := founded(installed(t, section), ctl)
		added := c.Topology.Nodes[2]
		added.Name = "node-4"
		c.Topology.Nodes = append(c.Topology.Nodes, added)

		return c
	}

	set := func() *model.Cluster { return fourth(atVersion("1.35.3"), nil) }
	unset := func() *model.Cluster { return fourth(linstor.Controller{}, nil) }

	gate := checkOf(t, planOf(t, set(), cluster.Join.With(cluster.JoinArgs{Node: "node-4"})).Gates(), name)

	requireError(t, gate(set()), want)
	// A controller that doesn't answer is set all the same.
	requireError(t, gate(fourth(linstor.Controller{Connection: "x", Unread: "no route"}, nil)), want)
	requireNoError(t, "with the key unset since the plan was made", gate(unset()))
	requireNoError(t, "with node-4 a member", gate(joined(set(), "node-4")))

	for _, tc := range []struct {
		what, node string
		c          *model.Cluster
		want       []string
	}{
		{"the key set, a member", "node-1", set(), nil},
		{"the key unset", "node-4", unset(), nil},
		{"the key set, with the section", "node-3", founded(installed(t, remote), atVersion("1.35.3")), joinGates("node-3")},
	} {
		intent := cluster.Join.With(cluster.JoinArgs{Node: tc.node})
		bare := plan.New([]module.Module{incusos.Module{}, cluster.Module{}})
		intent.Plan(bare, tc.c)

		requireNames(t, "gates with "+tc.what, added(checkNames(planOf(t, tc.c, intent).Gates()), checkNames(bare.Gates())), tc.want)
	}
}

func TestJoinWithoutAController(t *testing.T) {
	for _, section := range []linstor.Settings{remote, withoutStorage("node-3")} {
		c := founded(installed(t, section), linstor.Controller{})
		p := requirePart(t, c, waitingGates("node-3"), nil)

		requireHold(t, p.Gates(), c)
		requireNames(t, "notes", p.Notes(), []string{joinWaits})
	}

	requireNames(t, "notes with a controller", joinPlan(t, founded(installed(t, remote), atVersion("1.35.3"))).Notes(), nil)
}

func TestAJoinOfAMemberIsLeftToTheSetup(t *testing.T) {
	c := toSetUp(t, remote)
	bare := toSetUp(t, remote)
	delete(bare.Topology.Modules, "linstor")

	for _, node := range []string{"node-1", "node-2", "node-3"} {
		intent := cluster.Join.With(cluster.JoinArgs{Node: node})
		without, p := planOf(t, bare, intent), planOf(t, c, intent)

		requireNames(t, "gates", added(checkNames(p.Gates()), checkNames(without.Gates())), []string{"the linstor section, for " + node})
		requireNames(t, "entries", entryNames(p), entryNames(without))
		requireHold(t, p.Gates(), c)
	}
}

// The recorded model is from before the node joined, so the resume has LINSTOR's steps and finds them done.
func TestAJoinResumedAfterItsNodeJoined(t *testing.T) {
	p := resumedPlan(t, founded(installed(t, remote), atVersion("1.35.3")), cluster.Join.With(cluster.JoinArgs{Node: "node-3", Wipe: []string{"node-3:linstor"}}))
	live := pinned(bootstrapped(t))

	requireHold(t, p.Gates(), live)

	for _, name := range joinEntries("node-3") {
		e := entryOf(t, p, name)

		if e.Step != nil {
			requireNoError(t, name, e.Step.Done(live))
		} else {
			requireNoError(t, name, e.Wait.Check(live))
		}
	}
}

func TestAPlanFromBeforeTheKeyWasSet(t *testing.T) {
	const want = "the plan joins node-3 without LINSTOR's steps, since storage.linstor.controller_connection was unset when it was made, and the key is set now. Abandon the operation and run it again. The new plan makes node-3 a satellite first"

	planned := founded(installed(t, remote), linstor.Controller{})

	for _, p := range []*plan.Plan{joinPlan(t, planned), bootstrapPlan(t, planned, cluster.BootstrapArgs{})} {
		gate := checkOf(t, p.Gates(), "LINSTOR has no controller yet, for node-3")

		requireNoError(t, "with the key unset", gate(founded(installed(t, remote), linstor.Controller{})))
		requireError(t, gate(founded(installed(t, remote), atVersion("1.35.3"))), want)

		// A controller that doesn't answer is set all the same.
		requireError(t, gate(founded(installed(t, remote), linstor.Controller{Connection: "x", Unread: "no route"})), want)

		// Its join is done, and the setup brings its LINSTOR.
		requireNoError(t, "with node-3 a member", gate(joined(founded(installed(t, remote), atVersion("1.35.3")), "node-3")))
	}
}

func TestAFirstBootstrapResumedAfterTheKeyWasSet(t *testing.T) {
	// The record of a first bootstrap has no member, whatever the first run did since.
	p := resumedPlan(t, installed(t, remote), cluster.Bootstrap.With(cluster.BootstrapArgs{}))

	refusal := func(node string) string {
		return "LINSTOR has no controller yet, for " + node + ": the plan joins " + node + " without LINSTOR's steps, since storage.linstor.controller_connection was unset when it was made, and the key is set now. Abandon the operation and run it again. The new plan makes " + node + " a satellite first"
	}

	for _, tc := range []struct {
		members []string // those that joined in the first run
		want    []string
	}{
		{[]string{"node-1"}, []string{refusal("node-2"), refusal("node-3")}},
		{[]string{"node-1", "node-2"}, []string{refusal("node-3")}},
		{[]string{"node-1", "node-2", "node-3"}, nil},
	} {
		live := func(ctl linstor.Controller) *model.Cluster {
			c := founded(installed(t, remote), ctl)
			for _, node := range tc.members {
				joined(c, node)
			}

			return c
		}

		requireHold(t, p.Gates(), live(linstor.Controller{}))

		var refusals []string

		for _, gate := range p.Gates() {
			err := gate.Check(live(atVersion("1.35.3")))
			if err != nil {
				refusals = append(refusals, gate.Name+": "+err.Error())
			}
		}

		requireNames(t, "refusals", refusals, tc.want)
	}
}

func TestJoinPlannedBeforeTheKeyWasUnset(t *testing.T) {
	p := joinPlan(t, founded(installed(t, remote), atVersion("1.35.3")))
	live := founded(installed(t, remote), linstor.Controller{})
	requireHold(t, p.Gates(), live)

	target := newTarget(t)
	target.Earlier = live

	requireNotDone(t, entryOf(t, p, "register node-3 in LINSTOR").Step, &plan.Action{Target: target}, true, "storage.linstor.controller_connection is unset", "1.35.3", "and resume the operation")
}

func TestWipeOfADriveOfAMember(t *testing.T) {
	// The controller is there and the setup didn't run, so no member has a pool for LINSTOR, and no bootstrap and no join creates one on a member.
	c := toSetUp(t, remote)

	for _, node := range []string{"node-1", "node-2", "node-3"} {
		for _, intent := range wiping(node) {
			p := planOf(t, c, intent)

			requireNames(t, "entries", entryNames(p), nil)
			requireError(t, p.Gates()[0].Check(c), leftToSetup(node))
		}
	}

	// A join that is resumed after the node joined finds the pool that it created.
	c = founded(installed(t, remote), atVersion("1.35.3"))

	for _, intent := range wiping("node-3") {
		gate := planOf(t, c, intent).Gates()[0].Check

		live := bootstrapped(t)
		requireNoError(t, "with node-3 a member with the pool", gate(live))

		// Other gates say that the node wasn't read.
		changeNode(live, "node-3", func(n *incusos.Node) { *n = incusos.Node{Unread: "no route"} })
		requireNoError(t, "with node-3 unread", gate(live))
	}
}

func TestJoinWhileTheCodeHasNotCreatedThePool(t *testing.T) {
	c := founded(installed(t, byCode()), atVersion("1.35.3"))
	linstor.From(c).ResourceGroups, linstor.From(c).PlacesOn = map[string]string{}, map[string][]string{}

	requireHold(t, requirePart(t, c, joinGates("node-3"), joinEntries("node-3")).Gates(), c)

	got := linstor.Module{}.MemberConfig(c, cluster.JoinArgs{Node: "node-3"})
	if !slices.Equal(got, sourceOfRemote("remote")) {
		t.Errorf("node-3 joins with %+v, want %+v", got, sourceOfRemote("remote"))
	}
}

// sourceOfRemote is the key that gives a joining node the source value for the pool remote.
func sourceOfRemote(value string) []api.ClusterMemberConfigKey {
	return []api.ClusterMemberConfigKey{{Entity: "storage-pool", Name: "remote", Key: "source", Value: value}}
}

// rebuilt is bootstrapped with node-3 removed from the cluster and installed again, its data drives in no pool.
func rebuilt(t *testing.T) *model.Cluster {
	t.Helper()

	return withoutPools(outside(bootstrapped(t), "node-3"), "node-3", "data", "linstor")
}

// outside is c with nodes as no members of its cluster, the Incus of each answering alone.
func outside(c *model.Cluster, nodes ...string) *model.Cluster {
	for _, node := range nodes {
		delete(c.Members, node)
		cluster.From(c).Nodes[node] = cluster.Node{Answers: true}
	}

	return c
}

// joined is c with node as an online member of its cluster.
func joined(c *model.Cluster, node string) *model.Cluster {
	c.Members[node] = model.Member{Status: model.Online}
	cluster.From(c).Nodes[node] = cluster.Node{Answers: true, Clustered: true}

	return c
}

// withoutPools is c with node's IncusOS lacking pools, their drives looking free.
func withoutPools(c *model.Cluster, node string, pools ...string) *model.Cluster {
	changeNode(c, node, func(n *incusos.Node) {
		n.Pools = slices.DeleteFunc(n.Pools, func(p incusos.Pool) bool { return slices.Contains(pools, p.Name) })

		for i, d := range n.Drives {
			if slices.Contains(pools, d.MemberPool) {
				n.Drives[i].MemberPool = ""
			}
		}
	})

	return c
}

// changeNode changes node as its IncusOS is in c.
func changeNode(c *model.Cluster, node string, change func(n *incusos.Node)) {
	n := incusos.From(c).Nodes[node]
	change(&n)
	incusos.From(c).Nodes[node] = n
}

// stillLists is the refusal of a storage pool that LINSTOR lists on node, which lacks the IncusOS pool.
func stillLists(node string) string {
	return "LINSTOR lists the storage pool linstor on " + node + ", and " + node + " has no IncusOS pool linstor. For data that exists nowhere else, import the old pool with its key, POST /1.0/system/storage/:import-pool, and run this again. Otherwise remove LINSTOR's entry and its replicas there with linstor node lost " + node + " on the controller, and run this again"
}

// offersWipe is what follows stillLists for a node with LINSTOR storage in the topology.
func offersWipe(node string) string {
	return ", with --wipe " + node + ":<drive> for a drive that still holds the old pool"
}

func TestJoinGateOnAStoragePoolLINSTORStillLists(t *testing.T) {
	const gate = "LINSTOR lists no old storage pool on node-3"

	for name, tc := range map[string]struct {
		change func(c *model.Cluster)
		want   string // "" when every gate of the join holds
	}{
		"a rebuilt node": {func(*model.Cluster) {}, stillLists("node-3") + offersWipe("node-3")},
		"a rebuilt node that is diskless now": {func(c *model.Cluster) {
			c.Topology.Modules["linstor"] = withoutStorage("node-3")
		}, stillLists("node-3")},
		"a fresh node": {func(c *model.Cluster) { delete(linstor.From(c).Satellites, "node-3") }, ""},
		"a diskless node": {func(c *model.Cluster) {
			linstor.From(c).Satellites["node-3"] = linstor.Satellite{Address: "10.171.0.13", Connection: "OFFLINE", StoragePools: []string{}}
		}, ""},
		"a join resumed after its own pool step": {func(c *model.Cluster) {
			changeNode(c, "node-3", func(n *incusos.Node) { n.Pools = append(n.Pools, incusos.Pool{Name: "linstor"}) })
		}, ""},
		"unread lists": {func(c *model.Cluster) { linstor.From(c).Unread = "no route" }, "Virga can't tell whether LINSTOR still lists an old storage pool on node-3: the controller's lists weren't read: no route"},
		"an unread node": {func(c *model.Cluster) {
			changeNode(c, "node-3", func(n *incusos.Node) { n.Unread = "no route" })
		}, "Virga can't tell whether node-3 has the IncusOS pool linstor: node-3 doesn't answer: no route"},
		"a node that boots": {func(c *model.Cluster) {
			changeNode(c, "node-3", func(n *incusos.Node) { n.Ready = false })
		}, "Virga can't tell whether node-3 has the IncusOS pool linstor: node-3 isn't ready yet"},
	} {
		t.Run(name, func(t *testing.T) {
			c := rebuilt(t)
			tc.change(c)

			gates := joinPlan(t, c).Gates()
			check := checkOf(t, gates, gate)

			if tc.want == "" {
				requireHold(t, gates, c)

				return
			}

			requireError(t, check(c), tc.want)
		})
	}

	// The gate needs no lists of a join resumed after its own pool step, and the one on the resource group does.
	c := rebuilt(t)
	linstor.From(c).Unread = "no route"
	changeNode(c, "node-3", func(n *incusos.Node) { n.Pools = append(n.Pools, incusos.Pool{Name: "linstor"}) })

	p := joinPlan(t, c)
	requireNoError(t, "a join resumed after its own pool step, with unread lists", checkOf(t, p.Gates(), gate)(c))
	requireUnjudged(t, p, c, "the pool remote can place on node-3", "Virga can't tell whether the pool remote can place on node-3: the controller's lists weren't read: no route")
}

func TestJoinNamesTheControllerOnce(t *testing.T) {
	const (
		version = "'s satellite is the controller's version"
		pool    = "LINSTOR lists no old storage pool on "
		places  = "the pool remote can place on "
		unread  = "the controller wasn't read: no route"
	)

	c := silent(rebuilt(t))
	requireUnjudged(t, joinPlan(t, c), c, "node-3"+version, unread, pool+"node-3", places+"node-3")

	// A reason of the node's own comes with the controller's, which the others wait on.
	linstor.From(c).Nodes["node-3"] = linstor.Node{}
	requireUnjudged(t, joinPlan(t, c), c, "node-3"+version, "the controller's lists weren't read: no route, node-3 has no satellite staged"+getsApplication, pool+"node-3", places+"node-3")

	changeNode(c, "node-3", func(n *incusos.Node) { n.Ready = false })
	requireJudged(t, joinPlan(t, c), c, pool+"node-3", "Virga can't tell whether node-3 has the IncusOS pool linstor: node-3 isn't ready yet")

	// Every join of a bootstrap needs the controller, and those after the first have a reason of their own alone.
	c = silent(outside(bootstrapped(t), "node-2", "node-3"))
	p := bootstrapPlan(t, c, cluster.BootstrapArgs{})
	requireUnjudged(t, p, c, "node-2"+version, unread, places+"node-2", "node-3"+version, places+"node-3")

	linstor.From(c).Nodes["node-3"] = linstor.Node{}
	requireJudged(t, p, c, "node-3"+version, "node-3 has no satellite staged"+getsApplication)

	// The first join's gate reports it, whichever node founded the cluster.
	c = silent(outside(bootstrapped(t), "node-1", "node-3"))
	requireUnjudged(t, bootstrapPlan(t, c, cluster.BootstrapArgs{Founder: "node-2"}), c, "node-1"+version, unread, places+"node-1", "node-3"+version, places+"node-3")

	// A controller that gives its version and no lists leaves the gate on the version nothing to wait for.
	c = rebuilt(t)
	linstor.From(c).Unread = "no route"
	linstor.From(c).Nodes["node-3"] = linstor.Node{Staged: "1.0.0"}
	requireUnjudged(t, joinPlan(t, c), c, "node-3"+version, "the controller's lists weren't read: no route, node-3 has satellite 1.0.0 staged while the controller is "+linstor.From(c).Controller.Version+". The join needs node-3 to have "+linstor.From(c).Controller.Version+" staged", pool+"node-3", places+"node-3")
}

func TestJoinGateOnTheResourceGroup(t *testing.T) {
	const (
		would = "which remote would never place on. "
		on    = "storage_pool: fast, with os_pool for the IncusOS pool it is on"
	)

	for _, tc := range []struct {
		group  string
		places []string
		want   string // "" when the gate holds
	}{
		{"remote", []string{"fast"}, "the pool remote places on LINSTOR's storage pool fast, and a join gives node-3 one named linstor, " + would + "Name it in the linstor section, " + on},
		{"incus", []string{"fast", "slow"}, "the pool remote places on LINSTOR's storage pools fast and slow, and a join gives node-3 one named linstor, " + would + "Name one of them in the linstor section, " + on},
		{"remote", []string{"fast", "linstor"}, ""},
		{"remote", []string{}, ""},
		{"remote", []string{"LinStor"}, ""},
	} {
		c := founded(installed(t, remote), atVersion("1.35.3"))
		check := checkOf(t, joinPlan(t, c).Gates(), "the pool remote can place on node-3")

		// As in a model recorded before the module read the groups.
		requireNoError(t, "without a word on the group", check(c))

		linstor.From(c).ResourceGroups = map[string]string{"remote": tc.group}
		linstor.From(c).PlacesOn = map[string][]string{"remote": tc.places}

		if tc.want == "" {
			requireNoError(t, fmt.Sprintf("with a group that places on %q", tc.places), check(c))

			continue
		}

		requireError(t, check(c), tc.want)
	}
}

func TestJoinGateOnAResourceGroupThatWasNotRead(t *testing.T) {
	const (
		places = "the pool remote can place on "
		source = "the pool remote has a source for "
		unread = "the resource group of the pool remote isn't known, what Incus has in the LINSTOR pool wasn't read: no route"
	)

	diskless := func(nodes ...string) *model.Cluster {
		c := rebuilt(t)
		c.Topology.Modules["linstor"] = withoutStorage(nodes...)
		linstor.From(c).Satellites["node-3"] = linstor.Satellite{Address: "10.171.0.13", Connection: "OFFLINE"}

		return c
	}

	withDisks := func() *model.Cluster {
		c := diskless()
		delete(linstor.From(c).Satellites, "node-3")

		return c
	}

	unreadPools := func(c *model.Cluster) *model.Cluster {
		linstor.From(c).ResourceGroups, linstor.From(c).PlacesOn, linstor.From(c).IncusUnread = nil, nil, "no route"

		return c
	}

	for name, c := range map[string]*model.Cluster{places: withDisks(), source: diskless("node-3")} {
		p := joinPlan(t, c)
		requireHold(t, p.Gates(), c)

		// A list of volumes that fails hides no pool's group.
		linstor.From(c).IncusUnread = "pool remote: the volumes: boom"
		requireHold(t, p.Gates(), c)

		requireUnjudged(t, joinPlan(t, unreadPools(c)), c, name+"node-3", unread)
		requireHold(t, p.Gates(), joined(c, "node-3"))
	}

	// Without a pool on LINSTOR in Incus, as before the setup creates it.
	c := withDisks()
	linstor.From(c).ResourceGroups, linstor.From(c).PlacesOn = map[string]string{}, map[string][]string{}
	requireHold(t, joinPlan(t, c).Gates(), c)

	// A bootstrap's joins have the one reason, which the first of them gives.
	for name, c := range map[string]*model.Cluster{places: withDisks(), source: diskless("node-2")} {
		outside(c, "node-2")
		requireUnjudged(t, bootstrapPlan(t, unreadPools(c), cluster.BootstrapArgs{}), c, name+"node-2", unread, places+"node-3")
	}
}

func TestResumedJoinWithAnotherSourceThanTheResourceGroup(t *testing.T) {
	const want = "the plan joins node-3 with the source remote for the pool remote, but the pool's resource group is lab now, so Incus would refuse the join. Abandon the operation and run it again. The new plan has the right group"

	for name, section := range map[string]linstor.Settings{"the pool remote can place on node-3": remote, "the pool remote has a source for node-3": withoutStorage("node-3")} {
		// As in a record from before the module read the groups.
		planned := founded(installed(t, section), atVersion("1.35.3"))
		gate := checkOf(t, joinPlan(t, planned).Gates(), name)

		live := founded(installed(t, section), atVersion("1.35.3"))
		linstor.From(live).ResourceGroups = map[string]string{"remote": "lab"}
		requireError(t, gate(live), want)

		live.Members["node-3"] = model.Member{Status: model.Online}
		requireNoError(t, "with node-3 a member", gate(live))
	}
}

// otherNames is remote with names of its own for both pools.
func otherNames() linstor.Settings {
	s := remote
	s.OSPool, s.StoragePool = "data", "fast"

	return s
}

func TestStoragePoolNamesInAnotherCase(t *testing.T) {
	section := otherNames()
	section.StoragePool = "Fast"

	c := underOtherNames(t, section)
	p := joinPlan(t, c)
	requireNoError(t, "with a group that places on fast", checkOf(t, p.Gates(), "the pool remote can place on node-3")(c))

	linstor.From(c).Satellites["node-3"] = linstor.Satellite{Address: "10.171.0.13", Connection: "ONLINE", StoragePools: []string{"fast"}}
	requireNoError(t, "with the storage pool fast listed", entryOf(t, p, "create LINSTOR's storage pool on node-3").Step.Done(c))

	old := rebuilt(t)
	old.Topology.Modules["linstor"] = section
	old.Topology.Modules["cluster"] = c.Topology.Modules["cluster"]
	satellite := linstor.From(old).Satellites["node-3"]
	satellite.StoragePools = []string{"fast"}
	linstor.From(old).Satellites["node-3"] = satellite

	requireContains(t, checkOf(t, joinPlan(t, old).Gates(), "LINSTOR lists no old storage pool on node-3")(old), "LINSTOR lists the storage pool Fast on node-3")
}

// underOtherNames is a model whose linstor section is section and whose LINSTOR places the pool remote on fast, with the cluster module's pool on drive data named bulk.
func underOtherNames(t *testing.T, section linstor.Settings) *model.Cluster {
	t.Helper()

	c := founded(installed(t, section), atVersion("1.35.3"))
	c.Topology.Modules["cluster"] = cluster.Settings{Pools: []cluster.PoolSettings{{Name: "bulk", Driver: "zfs", Drives: []string{"data"}}}}
	linstor.From(c).PlacesOn = map[string][]string{"remote": {"fast"}}

	return c
}

func TestJoinUnderOtherNames(t *testing.T) {
	const gate = "the pool remote can place on node-3"

	c := underOtherNames(t, otherNames())
	p := joinPlan(t, c)
	requireHold(t, p.Gates(), c)

	for name, say := range map[string]string{
		"create pool data on node-3":              "create node-3's IncusOS pool data,",
		"create volume data/linstor on node-3":    "create the volume linstor for the use linstor in node-3's pool data,",
		"create LINSTOR's storage pool on node-3": "create the storage pool fast, zfsthin on node-3's data/linstor,",
	} {
		step := entryOf(t, p, name).Step
		if !strings.HasPrefix(step.Say, say) {
			t.Errorf("the step %s says %q, want it to begin with %q", name, step.Say, say)
		}
	}

	step := entryOf(t, p, "create LINSTOR's storage pool on node-3").Step
	linstor.From(c).Satellites["node-3"] = linstor.Satellite{Address: "10.171.0.13", Connection: "ONLINE", StoragePools: []string{"linstor"}}
	requireError(t, step.Done(c), "LINSTOR has no storage pool fast on node-3")

	linstor.From(c).Satellites["node-3"] = linstor.Satellite{Address: "10.171.0.13", Connection: "ONLINE", StoragePools: []string{"fast"}}
	requireNoError(t, "with the storage pool fast listed", step.Done(c))

	c = underOtherNames(t, remote)
	requireError(t, checkOf(t, joinPlan(t, c).Gates(), gate)(c), "the pool remote places on LINSTOR's storage pool fast, and a join gives node-3 one named linstor, which remote would never place on. Name it in the linstor section, storage_pool: fast, with os_pool for the IncusOS pool it is on")

	// The entry of a node that was lost is under the section's names.
	old := rebuilt(t)
	old.Topology.Modules["linstor"] = otherNames()
	old.Topology.Modules["cluster"] = c.Topology.Modules["cluster"]
	check := func() error {
		return checkOf(t, joinPlan(t, old).Gates(), "LINSTOR lists no old storage pool on node-3")(old)
	}

	requireNoError(t, "with a storage pool linstor alone listed", check())

	satellite := linstor.From(old).Satellites["node-3"]
	satellite.StoragePools = []string{"fast"}
	linstor.From(old).Satellites["node-3"] = satellite
	requireError(t, check(), "LINSTOR lists the storage pool fast on node-3, and node-3 has no IncusOS pool data. For data that exists nowhere else, import the old pool with its key, POST /1.0/system/storage/:import-pool, and run this again. Otherwise remove LINSTOR's entry and its replicas there with linstor node lost node-3 on the controller, and run this again"+offersWipe("node-3"))

	changeNode(old, "node-3", func(n *incusos.Node) { n.Pools = append(n.Pools, incusos.Pool{Name: "data"}) })
	requireNoError(t, "with the pool data on the node", check())
}

func TestJoinResumesAfterTheSatelliteCameOnline(t *testing.T) {
	p := joinPlan(t, founded(installed(t, remote), atVersion("1.35.3")))

	live := pinned(bootstrapped(t))
	delete(live.Members, "node-3")

	satellite := linstor.From(live).Satellites["node-3"]
	satellite.StoragePools = nil
	linstor.From(live).Satellites["node-3"] = satellite

	var left []string

	for _, name := range joinEntries("node-3") {
		e := entryOf(t, p, name)

		if e.Step != nil && e.Step.Done(live) != nil || e.Wait != nil && e.Wait.Check(live) != nil {
			left = append(left, name)
		}
	}

	requireNames(t, "entries left", left, []string{"create LINSTOR's storage pool on node-3"})
}

func TestSatelliteThatDidNotStart(t *testing.T) {
	wait := entryOf(t, joinPlan(t, founded(installed(t, remote), atVersion("1.35.3"))), "node-3's satellite is online").Wait

	for connection, want := range map[string]string{
		"OFFLINE":          "The satellite may not run. GET /1.0/debug/log?unit=linstor-satellite on node-3's IncusOS API has its journal",
		"VERSION_MISMATCH": "",
		"UNKNOWN":          "",
	} {
		got := wait.OnFailure(wait.Check(changed(t, func(s *linstor.State) { setConnection(s, "node-3", connection) })))
		if got != want {
			t.Errorf("after a wait on %s the way on is %q, want %q", connection, got, want)
		}
	}
}

func TestMemberConfig(t *testing.T) {
	for _, tc := range []struct {
		section any
		groups  map[string]string // the model's resource groups, nil when Incus's pools weren't read
		want    []api.ClusterMemberConfigKey
	}{
		{remote, map[string]string{"remote": "remote"}, sourceOfRemote("remote")},
		{remote, map[string]string{"remote": "incus"}, sourceOfRemote("incus")},
		{remote, nil, sourceOfRemote("remote")},
		{withoutStorage("node-3"), map[string]string{"remote": "incus"}, sourceOfRemote("incus")},
		{withoutStorage("node-9"), nil, nil},
		{nil, nil, nil},
	} {
		for _, ctl := range []linstor.Controller{{}, atVersion("1.35.3")} {
			c := founded(installed(t, tc.section), ctl)
			linstor.From(c).ResourceGroups = tc.groups

			got := linstor.Module{}.MemberConfig(c, cluster.JoinArgs{Node: "node-3"})
			if !slices.Equal(got, tc.want) {
				t.Errorf("with the section %+v, the groups %v and the controller %q node-3 joins with %+v, want %+v", tc.section, tc.groups, ctl.Connection, got, tc.want)
			}
		}
	}
}

func TestEnableAsksTheJoiningNodeByItsOwnCertificate(t *testing.T) {
	for _, swapped := range []bool{false, true} {
		member, joining := fake.NewNode(t), fake.NewNode(t)
		joining.HandleFunc("/os/1.0/services/linstor", func(*http.Request) (int, any) {
			return http.StatusOK, map[string]any{"config": map[string]any{"enabled": false}}
		})

		c := founded(installed(t, remote), atVersion("1.35.3"))
		c.Nodes["node-3"] = model.Node{Address: joining.Addr(), OwnCertificate: joining.Certificate()}
		step := entryOf(t, joinPlan(t, c), "enable node-3's satellite").Step

		if swapped {
			joining.Present(fake.NewNode(t))
		}

		target := newTarget(t)
		target.Virtual, target.Insecure, target.ServerCertificate = false, false, member.Certificate()

		err := step.Do(t.Context(), &plan.Action{Target: target})
		_, unverified := errors.AsType[*tls.CertificateVerificationError](err)

		if swapped != unverified || !swapped && err != nil {
			t.Fatalf("with node-3 presenting another certificate than the plan's model has %t, Do = %v, want the certificate refused then and nil otherwise", swapped, err)
		}

		switched := len(joining.Bodies("/os/1.0/services/linstor")) > 0
		if switched == swapped {
			t.Fatalf("with node-3 presenting another certificate than the plan's model has %t, its service was switched on: %t", swapped, switched)
		}
	}
}
