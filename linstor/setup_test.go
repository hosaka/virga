package linstor_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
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

// The names that the setup's plan and its tests share.
const (
	answersName    = "the controller answers"
	sectionName    = "the linstor section"
	onlineName     = "every member is online"
	runsName       = "every member runs incus-linstor"
	versionName    = "one satellite version"
	satellitesName = "every member's satellite is online"
	poolName       = "the pool remote is created on every member"
	createName     = "create the Incus pool remote"
)

// withoutLINSTOR is c, a recorded model of a cluster with LINSTOR, as a bootstrap that brings no LINSTOR leaves that cluster: the key unset, no controller and nothing in its lists, each satellite staged and neither pinned nor switched on, no IncusOS pool linstor on a node, and no Incus pool on LINSTOR with what was on it.
func withoutLINSTOR(c *model.Cluster) *model.Cluster {
	delete(c.Server.Config, connectionKey)

	s, local, onOS := linstor.From(c), cluster.From(c), incusos.From(c)

	for name, n := range s.Nodes {
		n.Pinned, n.Enabled = false, false
		s.Nodes[name] = n

		withoutPools(c, name, "linstor")
	}

	onOS.Kept.Pools = slices.DeleteFunc(onOS.Kept.Pools, func(p incusos.KeptPool) bool { return p.Pool == "linstor" })

	for pool, d := range local.Drivers {
		if d.Name != "linstor" {
			continue
		}

		delete(local.Drivers, pool)
		delete(local.Pools, pool)
		delete(local.PoolStatuses, pool)

		local.Instances = slices.DeleteFunc(local.Instances, func(i cluster.Instance) bool { return slices.Contains(i.Pools, pool) })
	}

	local.Instances = slices.DeleteFunc(local.Instances, func(i cluster.Instance) bool { return i.Name == s.Controller.Instance })

	c.SetPart("linstor", &linstor.State{
		Settings: s.Settings, Nodes: s.Nodes, Satellites: map[string]linstor.Satellite{}, ResourceGroups: map[string]string{}, PlacesOn: map[string][]string{},
	})

	return c
}

// staging is c with version as the satellite that each node has staged.
func staging(c *model.Cluster, version string) *model.Cluster {
	for name, n := range linstor.From(c).Nodes {
		n.Staged = version
		linstor.From(c).Nodes[name] = n
	}

	return c
}

// using is c whose Incus uses the controller ctl.
func using(c *model.Cluster, ctl linstor.Controller) *model.Cluster {
	c.Server.Config[connectionKey] = ctl.Connection
	linstor.From(c).Controller = ctl

	return c
}

// toSetUp is a cluster of three members without LINSTOR, satellite 1.35.3 staged on each, whose Incus uses a controller of that version, and section as its linstor section.
func toSetUp(t *testing.T, section linstor.Settings) *model.Cluster {
	t.Helper()

	c := using(staging(withoutLINSTOR(bootstrapped(t)), "1.35.3"), atVersion("1.35.3"))
	c.Topology.Modules["linstor"] = section

	return c
}

// byCode is remote whose Incus pool the repository's code creates.
func byCode() linstor.Settings {
	s := remote
	s.CreatedBy = linstor.CreatedByCode

	return s
}

// setupPlan is the plan of virga linstor setup on c, wiping the drives wipe names.
func setupPlan(t *testing.T, c *model.Cluster, wipe ...string) *plan.Plan {
	t.Helper()

	return planOf(t, c, linstor.Setup.With(linstor.SetupArgs{Wipe: wipe}))
}

// entriesPlan is a plan with linstor.Entries alone, built from c.
func entriesPlan(t *testing.T, c *model.Cluster) *plan.Plan {
	t.Helper()

	p := plan.New([]module.Module{incusos.Module{}, cluster.Module{}, linstor.Module{}})
	linstor.Entries(p, c, linstor.SetupArgs{})

	err := p.Validate()
	if err != nil {
		t.Fatalf("the plan: %v", err)
	}

	return p
}

// onEach is before with the name of each of nodes after it.
func onEach(before string, nodes ...string) []string {
	var names []string
	for _, node := range nodes {
		names = append(names, before+node)
	}

	return names
}

// setupGates are the gates of linstor.Entries on node-1, node-2 and node-3, of which disks have LINSTOR storage.
func setupGates(disks ...string) []string {
	gates := []string{sectionName, onlineName, runsName, versionName}
	for _, node := range disks {
		gates = append(gates, "drive "+node+":linstor")
	}

	gates = append(gates, onEach("LINSTOR lists no old storage pool on ", "node-1", "node-2", "node-3")...)

	return append(gates, onEach("the pool remote can place on ", disks...)...)
}

// notDone are the names of p's steps that aren't done on c and of its waits and postconditions that don't hold on it.
func notDone(p *plan.Plan, c *model.Cluster) []string {
	var names []string

	for _, e := range p.Entries() {
		if e.Step != nil && e.Step.Done(c) != nil || e.Wait != nil && e.Wait.Check(c) != nil {
			names = append(names, e.Name())
		}
	}

	for _, post := range p.Posts() {
		if post.Check(c) != nil {
			names = append(names, post.Name)
		}
	}

	return names
}

func TestSetupPlan(t *testing.T) {
	c := toSetUp(t, remote)
	p := setupPlan(t, c)

	requireNames(t, "gates", checkNames(p.Gates()), append([]string{answersName}, setupGates("node-1", "node-2", "node-3")...))
	requireHold(t, p.Gates(), c)

	ofMembers := slices.Concat(joinEntries("node-1"), joinEntries("node-2"), joinEntries("node-3"))
	onCluster := append(onEach("define the Incus pool remote on ", "node-1", "node-2", "node-3"), createName)
	posts := []string{satellitesName, poolName}

	requireNames(t, "entries", entryNames(p), slices.Concat([]string{answersName}, ofMembers, onCluster))
	requireNames(t, "postconditions", checkNames(p.Posts()), posts)
	requireNames(t, "steps, waits and postconditions to come", notDone(p, c), slices.Concat(ofMembers, onCluster, posts))

	var titles []string
	for _, s := range p.Sections() {
		titles = append(titles, s.Title)
	}

	requireNames(t, "sections", titles, []string{"", "node-1", "node-2", "node-3", "on the cluster"})
	if len(p.Summaries()) != 1 || p.Summaries()[0].Text != "brings LINSTOR to node-1, node-2, node-3" {
		t.Errorf("the summary is %v, want the members that get LINSTOR", p.Summaries())
	}

	requireNames(t, "operations of the module", []string{linstor.Module{}.Operations()[0].Name()}, []string{"setup"})
}

// setUp is the recorded cluster with LINSTOR, whose pools are Created for the cluster.
func setUp(t *testing.T) *model.Cluster {
	t.Helper()

	c := bootstrapped(t)
	cluster.From(c).PoolStatuses = map[string]string{"data": api.StoragePoolStatusCreated, "remote": api.StoragePoolStatusCreated}

	return c
}

func TestSetupOnAClusterWithLINSTOR(t *testing.T) {
	c := setUp(t)
	p := setupPlan(t, c)

	requireHold(t, p.Gates(), c)
	requireNames(t, "steps, waits and postconditions to come", notDone(p, c), nil)

	// A drive that is in the pool already isn't erased.
	requireNames(t, "entries with --wipe", entryNames(setupPlan(t, c, "node-1:linstor")), entryNames(p))
}

func TestSetupLeavesThePoolToTheCode(t *testing.T) {
	c := toSetUp(t, byCode())
	p := setupPlan(t, c)

	for _, name := range entryNames(p) {
		if strings.Contains(name, "the Incus pool") {
			t.Errorf("the plan has the entry %s, want the pool left to the code", name)
		}
	}

	requireHold(t, p.Gates(), c)
	requireNames(t, "gates", checkNames(p.Gates()), append([]string{answersName}, setupGates("node-1", "node-2", "node-3")...))
	requireNames(t, "postconditions", checkNames(p.Posts()), []string{satellitesName})

	// What a repository's plan adds next isn't node-3's.
	p.Step(plan.Step{Name: "tofu apply"})

	last := p.Sections()[len(p.Sections())-1]
	if last.Title != "on the cluster" || len(last.Entries) != 1 {
		t.Errorf("the last section is %q with %d entries, want one on the cluster with the step added after the setup", last.Title, len(last.Entries))
	}
}

func TestSetupOfADisklessMember(t *testing.T) {
	c := toSetUp(t, withoutStorage("node-2"))
	p := setupPlan(t, c)

	requireHold(t, p.Gates(), c)
	requireNames(t, "gates", checkNames(p.Gates()), append([]string{answersName}, setupGates("node-1", "node-3")...))

	entries := slices.DeleteFunc(entryNames(p), func(name string) bool { return !strings.Contains(name, "node-2") })
	requireNames(t, "entries of node-2", entries, []string{
		"enable node-2's satellite",
		"pin node-2's incus-linstor",
		"register node-2 in LINSTOR",
		"node-2's satellite is online",
		"define the Incus pool remote on node-2",
	})
}

func TestSetupWaitsForASatelliteThatItRegistered(t *testing.T) {
	c := toSetUp(t, remote)
	p := setupPlan(t, c)

	for _, member := range []string{"node-1", "node-2", "node-3"} {
		wait := member + "'s satellite is online"

		// Before the registration the wait ends at once, since nothing else registers a member.
		requireWontRecover(t, entryOf(t, p, wait).Wait.Check(c), true)

		names := entryNames(p)
		if slices.Index(names, wait) != slices.Index(names, "register "+member+" in LINSTOR")+1 {
			t.Errorf("the entries are %q, want the wait %s right after the registration", names, wait)
		}

		setConnection(linstor.From(c), member, "OFFLINE")
		requireWontRecover(t, entryOf(t, p, wait).Wait.Check(c), false)
	}
}

func TestSetupGates(t *testing.T) {
	inPool := func(node, pool string) func(c *model.Cluster) {
		return func(c *model.Cluster) {
			changeNode(c, node, func(n *incusos.Node) {
				for i, d := range n.Drives {
					if d.ID == linstorID {
						n.Drives[i].MemberPool = pool
					}
				}
			})
		}
	}

	setNode := func(node string, n linstor.Node) func(c *model.Cluster) {
		return func(c *model.Cluster) { linstor.From(c).Nodes[node] = n }
	}

	addMember := func(node string) func(c *model.Cluster) {
		return func(c *model.Cluster) {
			c.Nodes[node] = model.Node{Address: "10.171.2.19:8443"}
			c.Members[node] = model.Member{Status: model.Online}
		}
	}

	for _, tc := range []struct {
		gate   string
		change func(c *model.Cluster)
		want   string
	}{
		{sectionName, func(c *model.Cluster) { delete(c.Topology.Modules, "linstor") }, "topology cluster-linstor has no section for linstor. Add one with the pool and the drives of LINSTOR, and run this again"},
		{sectionName, func(c *model.Cluster) { c.Topology = nil }, "the setup needs the cluster's topology, which a real cluster gets from an adapter whose nodes have addresses"},
		{sectionName, func(c *model.Cluster) { c.Topology.Modules["linstor"] = withoutStorage("node-9") }, "topology cluster-linstor: the section of module linstor: diskless names node-9, which is no node"},
		{sectionName, addMember("node-9"), "node-9 is a member of the cluster and no node of the topology, so the linstor section doesn't say what storage it has. Add node-9 to the topology, or remove the member"},
		{onlineName, func(c *model.Cluster) { c.Members["node-2"] = model.Member{Status: model.Offline} }, "node-2 is Offline, not Online"},
		{onlineName, func(c *model.Cluster) { c.Members["node-2"] = model.Member{Status: model.Evacuated} }, "node-2 is Evacuated, not Online"},
		{onlineName, func(c *model.Cluster) { c.MembersUnread = "no route" }, "the cluster didn't list its members: no route"},
		{runsName, setNode("node-2", linstor.Node{}), "node-2 has no satellite staged" + getsApplication},
		{runsName, setNode("node-3", linstor.Node{Unread: "no route"}), "node-3's satellite wasn't read: no route"},
		{runsName, func(c *model.Cluster) { delete(linstor.From(c).Nodes, "node-3") }, "node-3 isn't in the model"},
		{runsName, func(c *model.Cluster) {
			linstor.From(c).Nodes["node-2"], linstor.From(c).Nodes["node-3"] = linstor.Node{}, linstor.Node{Unread: "no route"}
		}, "node-2 has no satellite staged, node-3's satellite wasn't read: no route" + getsApplication},
		{versionName, setNode("node-2", linstor.Node{Unread: "no route"}), "node-2's satellite wasn't read: no route"},
		{versionName, setNode("node-2", linstor.Node{Staged: "1.36.0"}), "the nodes have different satellites staged: node-1 1.35.3, node-2 1.36.0, node-3 1.35.3"},
		{"drive node-2:linstor", inPool("node-2", "old"), "node-2's drive linstor belongs to pool old. Delete that pool on the node, or take the drive out of pool linstor"},
		{"LINSTOR lists no old storage pool on node-2", func(c *model.Cluster) {
			linstor.From(c).Satellites["node-2"] = linstor.Satellite{Connection: "ONLINE", StoragePools: []string{"linstor"}}
		}, stillLists("node-2") + offersWipe("node-2")},
		{"the pool remote can place on node-2", func(c *model.Cluster) {
			linstor.From(c).ResourceGroups["remote"], linstor.From(c).PlacesOn["remote"] = "remote", []string{"fast"}
		}, "the pool remote places on LINSTOR's storage pool fast, and the setup gives node-2 one named linstor, which remote would never place on. Name it in the linstor section, storage_pool: fast, with os_pool for the IncusOS pool it is on"},
	} {
		c := toSetUp(t, remote)
		tc.change(c)

		requireError(t, checkOf(t, setupPlan(t, c).Gates(), tc.gate)(c), tc.want)
	}
}

func TestSetupWithAWrongSectionHasNoStep(t *testing.T) {
	c := toSetUp(t, withoutStorage("node-9"))
	p := setupPlan(t, c)

	requireNames(t, "gates", checkNames(p.Gates()), []string{answersName, sectionName})
	requireNames(t, "entries", entryNames(p), nil)
	requireNames(t, "postconditions", checkNames(p.Posts()), nil)
}

func TestSetupOfNoCluster(t *testing.T) {
	c := installed(t, remote)
	p := setupPlan(t, c)

	requireNames(t, "gates", checkNames(p.Gates()), []string{answersName, sectionName, onlineName})
	requireNames(t, "entries", entryNames(p), nil)
	requireContains(t, checkOf(t, p.Gates(), onlineName)(c), model.ErrNoCluster.Error())
}

func TestSetupRefusesWithoutAController(t *testing.T) {
	c := staging(withoutLINSTOR(bootstrapped(t)), "1.35.3")
	check := checkOf(t, setupPlan(t, c).Gates(), answersName)

	requireError(t, check(c), "storage.linstor.controller_connection is unset. Set it to the address of a controller of version 1.35.3, incus config set <remote>: storage.linstor.controller_connection=http://<address>:3370, and run virga linstor setup again")

	requireError(t, check(using(c, atVersion("1.36.0"))), "node-1 has satellite 1.35.3 staged while the controller is 1.36.0, node-2 has satellite 1.35.3 staged while the controller is 1.36.0, node-3 has satellite 1.35.3 staged while the controller is 1.36.0")
	requireNoError(t, "with a controller of the satellites' version", check(using(c, atVersion("1.35.3"))))

	// The gates on the application and on the versions say why there is no one version.
	linstor.From(using(c, linstor.Controller{})).Nodes["node-2"] = linstor.Node{}
	requireContains(t, check(c), "Set it to the address of a controller of the satellites' version, incus config set <remote>:")
}

func TestSetupNamesTheControllerOnce(t *testing.T) {
	const (
		old    = "LINSTOR lists no old storage pool on "
		places = "the pool remote can place on "
	)

	c := silent(toSetUp(t, remote))
	requireUnjudged(t, setupPlan(t, c), c, answersName, "the controller wasn't read: no route",
		slices.Concat(onEach(old, "node-1", "node-2", "node-3"), onEach(places, "node-1", "node-2", "node-3"))...)

	// A plan without the command's gate has the reason once too.
	requireUnjudged(t, entriesPlan(t, c), c, old+"node-1", "Virga can't tell whether LINSTOR still lists an old storage pool on node-1: the controller's lists weren't read: no route",
		slices.Concat(onEach(old, "node-2", "node-3"), onEach(places, "node-1", "node-2", "node-3"))...)

	// The controller answers, and its lists weren't read.
	c = toSetUp(t, remote)
	linstor.From(c).Unread = "no route"
	requireUnjudged(t, setupPlan(t, c), c, old+"node-1", "Virga can't tell whether LINSTOR still lists an old storage pool on node-1: the controller's lists weren't read: no route",
		slices.Concat(onEach(old, "node-2", "node-3"), onEach(places, "node-1", "node-2", "node-3"))...)

	// The gate of a member with the IncusOS pool holds without the lists, so it isn't the one that reports.
	changeNode(c, "node-1", func(n *incusos.Node) { n.Pools = append(n.Pools, incusos.Pool{Name: "linstor"}) })
	requireUnjudged(t, setupPlan(t, c), c, old+"node-2", "Virga can't tell whether LINSTOR still lists an old storage pool on node-2: the controller's lists weren't read: no route",
		slices.Concat(onEach(old, "node-3"), onEach(places, "node-1", "node-2", "node-3"))...)

	c = toSetUp(t, remote)
	linstor.From(c).IncusUnread = "no route"
	requireUnjudged(t, setupPlan(t, c), c, places+"node-1", "the resource group of the pool remote isn't known, what Incus has in the LINSTOR pool wasn't read: no route", onEach(places, "node-2", "node-3")...)
}

func TestEntriesWaitForAControllerThatComes(t *testing.T) {
	c := staging(withoutLINSTOR(bootstrapped(t)), "1.35.3")
	c.Topology.Modules["linstor"] = remote

	p := entriesPlan(t, c)

	requireNames(t, "gates", checkNames(p.Gates()), setupGates("node-1", "node-2", "node-3"))
	requireHold(t, p.Gates(), c)

	// Without the key no gate judges what Incus has on LINSTOR, so what wasn't read of it refuses nothing.
	linstor.From(c).IncusUnread = "no route"
	requireHold(t, p.Gates(), c)

	first := p.Entries()[0]
	if first.Wait == nil || first.Name() != answersName {
		t.Fatalf("the first entry is the %s %s, want the wait %s", first.Kind(), first.Name(), answersName)
	}

	err := first.Wait.Check(c)
	requireContains(t, err, "storage.linstor.controller_connection is unset", "1.35.3", "incus config set", "and resume the operation")
	requireWontRecover(t, err, false)

	err = first.Wait.Check(using(c, atVersion("1.36.0")))
	requireContains(t, err, "node-1 has satellite 1.35.3 staged while the controller is 1.36.0")
	requireWontRecover(t, err, true)

	requireNoError(t, "with a controller of the satellites' version", first.Wait.Check(using(c, atVersion("1.35.3"))))
}

func TestSetupWipe(t *testing.T) {
	c := toSetUp(t, remote)
	names := entryNames(setupPlan(t, c, "node-1:linstor"))

	requireNames(t, "entries", names, insertAfter(entryNames(setupPlan(t, c)), answersName, "wipe node-1:linstor"))

	if names[2] != "create pool linstor on node-1" {
		t.Errorf("the entry after the wipe is %s, want the pool's creation", names[2])
	}

	for _, tc := range []struct {
		section linstor.Settings
		wipe    string
		want    string
	}{
		{remote, "node-1", "--wipe node-1 isn't <node>:<drive>"},
		{remote, "node-9:linstor", "--wipe node-9:linstor names node node-9, which is no member of the cluster"},
		{remote, "node-1:data", "--wipe node-1:data names drive data, which the linstor section of topology cluster-linstor doesn't have on node-1"},
		{withoutStorage("node-2"), "node-2:linstor", "--wipe node-2:linstor names drive linstor, which the linstor section of topology cluster-linstor doesn't have on node-2"},
	} {
		c := toSetUp(t, tc.section)
		p := setupPlan(t, c, "node-3:linstor", tc.wipe)

		requireNames(t, "gates", checkNames(p.Gates()), []string{answersName, sectionName})
		requireNames(t, "entries", entryNames(p), nil)
		requireError(t, checkOf(t, p.Gates(), sectionName)(c), tc.want)
	}
}

func TestSetupOfTheMembersAlone(t *testing.T) {
	c := toSetUp(t, remote)
	delete(c.Members, "node-3")

	p := setupPlan(t, c)
	names := slices.Concat(checkNames(p.Gates()), entryNames(p), checkNames(p.Posts()))

	requireHold(t, p.Gates(), c)

	for _, name := range []string{"LINSTOR lists no old storage pool on node-2", "the pool remote can place on node-2", "create pool linstor on node-2", createName} {
		if !slices.Contains(names, name) {
			t.Errorf("the setup lacks %s", name)
		}
	}

	for _, name := range names {
		if strings.Contains(name, "node-3") {
			t.Errorf("the setup has %s, and node-3 is no member", name)
		}
	}

	p = setupPlan(t, c, "node-3:linstor")
	requireError(t, checkOf(t, p.Gates(), sectionName)(c), "--wipe node-3:linstor names node node-3, which is no member of the cluster")
}

// requirePosted fails the test unless the POST requests that node got are requests, and carry pools.
func requirePosted(t *testing.T, node *fake.Node, requests []string, pools ...api.StoragePoolsPost) {
	t.Helper()

	requireNames(t, "POSTs", slices.DeleteFunc(node.Requests(), func(r string) bool { return !strings.HasPrefix(r, "POST ") }), requests)

	var posted []api.StoragePoolsPost

	for _, body := range node.Bodies("/1.0/storage-pools") {
		var pool api.StoragePoolsPost

		err := json.Unmarshal([]byte(body), &pool)
		if err != nil {
			t.Fatalf("the body %q: %v", body, err)
		}

		posted = append(posted, pool)
	}

	if !reflect.DeepEqual(posted, pools) {
		t.Fatalf("the POSTs carry %+v, want %+v", posted, pools)
	}
}

func TestDefineTheIncusPool(t *testing.T) {
	const name = "define the Incus pool remote on node-2"

	node := threeNodes(t)[1]
	node.HandleFunc("/1.0/storage-pools", func(*http.Request) (int, any) { return http.StatusOK, nil })

	c := toSetUp(t, remote)
	c.Nodes["node-2"] = model.Node{Address: node.Addr()}
	step := entryOf(t, setupPlan(t, c), name).Step

	requireNoError(t, "Do", step.Do(t.Context(), &plan.Action{Target: newTarget(t)}))

	requirePosted(t, node, []string{"POST /1.0/storage-pools?target=node-2"},
		api.StoragePoolsPost{Name: "remote", Driver: "linstor", StoragePoolPut: api.StoragePoolPut{Config: api.ConfigMap{"source": "remote"}}})
	requireError(t, step.Done(c), "the Incus pool remote isn't defined on node-2")

	for status, done := range map[string]bool{
		api.StoragePoolStatusPending: true, api.StoragePoolStatusCreated: true, "Unavailable": true, api.StoragePoolStatusUnknown: false,
	} {
		cluster.From(c).Pools["remote"] = map[string]cluster.Pool{"node-2": {Status: status}}

		requireHolds(t, fmt.Sprintf("%s with the pool %s on node-2", name, status), step.Done, c, done)
	}

	cluster.From(c).Pools["remote"] = map[string]cluster.Pool{"node-2": {Unread: "no route"}}
	requireError(t, step.Done(c), "the Incus pool remote wasn't read on node-2: no route")

	cluster.From(c).Pools, cluster.From(c).PoolsUnread = nil, "no route"
	requireError(t, step.Done(c), "the cluster's pools weren't read: no route")
}

func TestCreateTheIncusPoolForTheCluster(t *testing.T) {
	config := api.ConfigMap{"linstor.resource_group.storage_pool": "linstor", "linstor.resource_group.place_count": "2"}

	for _, tc := range []struct {
		status   string // the pool's for the cluster
		requests []string
		pools    []api.StoragePoolsPost
	}{
		{api.StoragePoolStatusPending, []string{"POST /1.0/storage-pools"}, []api.StoragePoolsPost{{Name: "remote", Driver: "linstor", StoragePoolPut: api.StoragePoolPut{Config: config}}}},
		{api.StoragePoolStatusErrored, []string{"POST /1.0/storage-pools"}, []api.StoragePoolsPost{{Name: "remote", Driver: "linstor"}}},
		{api.StoragePoolStatusCreated, nil, nil},
	} {
		node := threeNodes(t)[0]
		node.HandleFunc("/1.0/storage-pools", func(*http.Request) (int, any) { return http.StatusOK, nil })
		node.Handle("/1.0/storage-pools/remote", api.StoragePool{Name: "remote", Driver: "linstor", Status: tc.status})

		c := toSetUp(t, remote)
		c.Nodes["node-1"] = model.Node{Address: node.Addr()}
		step := entryOf(t, setupPlan(t, c), createName).Step

		requireNoError(t, "Do with the pool "+tc.status, step.Do(t.Context(), &plan.Action{Target: newTarget(t)}))
		requirePosted(t, node, tc.requests, tc.pools...)
	}

	c := toSetUp(t, remote)
	step := entryOf(t, setupPlan(t, c), createName).Step
	requireError(t, step.Done(c), "Incus lists no pool remote")

	// Each member can have the pool before the cluster has it.
	cluster.From(c).Pools["remote"] = map[string]cluster.Pool{}
	for name := range c.Members {
		cluster.From(c).Pools["remote"][name] = cluster.Pool{Status: api.StoragePoolStatusCreated}
	}

	for _, status := range []string{api.StoragePoolStatusPending, api.StoragePoolStatusErrored} {
		cluster.From(c).PoolStatuses = map[string]string{"remote": status}
		requireError(t, step.Done(c), "the Incus pool remote is "+status+" for the cluster, not Created")
	}

	cluster.From(c).PoolStatuses = map[string]string{"remote": api.StoragePoolStatusCreated}
	requireNoError(t, "with the pool Created for the cluster", step.Done(c))

	cluster.From(c).PoolsUnread = "no route"
	requireError(t, step.Done(c), "the cluster's pools weren't read: no route")
}

func TestSetupEndsWithThePoolOnEveryMember(t *testing.T) {
	c := setUp(t)
	check := checkOf(t, setupPlan(t, c).Posts(), poolName)
	requireNoError(t, "with the pool Created on every member", check(c))

	cluster.From(c).Pools["remote"]["node-2"] = cluster.Pool{Status: api.StoragePoolStatusPending}
	delete(cluster.From(c).Pools["remote"], "node-3")
	requireContains(t, check(c), "node-2", "Pending", "pool remote wasn't read on node-3")
}
