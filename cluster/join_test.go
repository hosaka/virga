package cluster_test

import (
	"bytes"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	osapi "github.com/lxc/incus-os/incus-osd/api"
	"github.com/lxc/incus/v7/shared/api"
	incustls "github.com/lxc/incus/v7/shared/tls"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/topology"
)

// secret is the secret of the join token the fakes give.
const secret = "2b2284d44db32675923fe0d2020477e0e9be11801ff70c435e032b97028c35cd"

// joinPlan is the plan of a join with a, built from c by Virga's modules and others.
func joinPlan(c *model.Cluster, a cluster.JoinArgs, others ...module.Module) *plan.Plan {
	p := plan.New(append([]module.Module{incusos.Module{}, cluster.Module{}}, others...))
	cluster.Join.With(a).Plan(p, c)

	return p
}

// token is the metadata of the operation POST /1.0/cluster/members answers with for node, a join token's.
func token(node string) map[string]any {
	return map[string]any{
		"serverName":  node,
		"secret":      secret,
		"fingerprint": "57bb0ff4340b5bb28517e062023101adf788c37846dc8b619eb2c3cb4ef29436",
		"addresses":   []any{"10.171.0.11:8443"},
		"expiresAt":   "2026-12-20T18:00:00Z",
	}
}

func TestJoinPlan(t *testing.T) {
	c := formed(nodes(3), "node-1", "node-2")
	p := joinPlan(c, cluster.JoinArgs{Node: "node-3"})

	requireNames(t, "gates", namesOf(p.Gates()), []string{"topology", "the cluster is formed", "node node-3 can join", "release of node-3", "sources of the pools", networksOfJoin, "drive node-3:data"})
	requireNames(t, "entries", entryNames(p), append(joining("node-3"), "every member reaches the others"))
	requireNames(t, "notes", p.Notes(), nil)
	requireNames(t, "postconditions", namesOf(p.Posts()), []string{"node-3 is an online member", "every pool is created on node-3"})
	requireHold(t, p.Gates(), c)

	err := p.Validate()
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}

	besides := []struct {
		name  string
		down  map[string]model.MemberStatus // the members beside node-3 that aren't Online, or node-3 as a member already
		alive bool                          // whether something answers at their addresses
		notes []string
	}{
		{name: "node-2 Offline", down: map[string]model.MemberStatus{"node-2": cluster.Offline}, notes: []string{"node-2 is Offline, so the join doesn't wait until it and the others reach each other"}},
		{name: "node-2 Evacuated and dead", down: map[string]model.MemberStatus{"node-2": cluster.Evacuated}, notes: []string{"node-2 is Evacuated and doesn't answer, so the join doesn't wait until it and the others reach each other"}},
		{name: "node-2 Evacuated and alive", down: map[string]model.MemberStatus{"node-2": cluster.Evacuated}, alive: true},
		{name: "node-2 and node-4 dead under maintenance", down: map[string]model.MemberStatus{"node-2": model.Evacuating, "node-4": model.Restoring}, notes: []string{
			"node-2 is Evacuating and doesn't answer, so the join doesn't wait until it and the others reach each other",
			"node-4 is Restoring and doesn't answer, so the join doesn't wait until it and the others reach each other",
		}},
		{name: "node-3 Offline, a member already", down: map[string]model.MemberStatus{"node-3": cluster.Offline}},
		{name: "node-3 Evacuated and dead, a member already", down: map[string]model.MemberStatus{"node-3": cluster.Evacuated}},
	}

	for _, tc := range besides {
		members := []string{"node-1", "node-2", "node-4"}

		_, again := tc.down["node-3"]
		if again {
			members = append(members, "node-3")
		}

		c := formed(nodes(4), members...)
		for node, status := range tc.down {
			memberAs(c, node, status, tc.alive)
		}

		p := joinPlan(c, cluster.JoinArgs{Node: "node-3"})
		requireNames(t, "entries with "+tc.name, entryNames(p), append(joining("node-3"), "every member reaches the others"))
		requireNames(t, "notes with "+tc.name, p.Notes(), tc.notes)
	}
}

func TestJoinGates(t *testing.T) {
	cases := []struct {
		c    *model.Cluster
		node string
		gate string
		want []string // nil when the gate holds
	}{
		{nodes(3), "node-3", "the cluster is formed", []string{"no cluster is formed"}},
		{offline(formed(nodes(3), "node-1", "node-2"), "node-3"), "node-3", "node node-3 can join", []string{"virga cluster remove node-3"}},
		{formed(nodes(3), "node-1", "node-2", "node-3"), "node-3", "node node-3 can join", nil},
		{clustered(formed(nodes(3), "node-1", "node-2"), "node-3"), "node-3", "node node-3 can join", []string{"another cluster"}},
		{released(formed(nodes(3), "node-1", "node-2"), "node-3", "202612182214"), "node-3", "release of node-3", []string{"202612182214", release}},
		{formed(nodes(3), "node-1", "node-2"), "node-9", "topology", []string{"node-9"}},
	}

	for _, tc := range cases {
		err := gateOf(t, joinPlan(tc.c, cluster.JoinArgs{Node: tc.node}), tc.gate)(tc.c)
		if tc.want == nil && err != nil {
			t.Fatalf("the gate %s: %v, want it to hold", tc.gate, err)
		}

		requireFails(t, err, tc.want...)
	}

	c := formed(nodes(3), "node-1", "node-2")
	requireHold(t, joinPlan(c, cluster.JoinArgs{Node: "node-3", Wipe: []string{"node-3:data"}}).Gates(), c)

	p := joinPlan(c, cluster.JoinArgs{Node: "node-3", Wipe: []string{"node-3:data", "node-2:data"}})
	requireFails(t, gateOf(t, p, "topology")(c), "--wipe node-2:data")
	requireOnlyTopology(t, p)
}

func TestJoinGateOnMembersWhoseReleaseWasNotRead(t *testing.T) {
	const (
		again = ". Run this again once every member that is Online answers on its IncusOS API. One that is down is passed over once Incus has it Offline"
		older = "202612182214"
	)

	members := func(names ...string) *model.Cluster { return formed(nodes(4), names...) }
	planned := gateOf(t, joinPlan(members("node-1", "node-2", "node-4"), cluster.JoinArgs{Node: "node-3"}), "release of node-3")

	for name, tc := range map[string]struct {
		c      *model.Cluster
		unread []string
		want   string // "" when the gate holds
	}{
		"one Online":                                     {members("node-1", "node-2", "node-4"), []string{"node-2"}, "node-2 is Online and its release wasn't read: no route" + again},
		"every one Online":                               {members("node-1", "node-2"), []string{"node-1", "node-2"}, "node-1 is Online and its release wasn't read: no route, node-2 is Online and its release wasn't read: no route" + again},
		"one Offline":                                    {memberAs(members("node-1", "node-2", "node-4"), "node-2", cluster.Offline, false), []string{"node-2"}, ""},
		"one Evacuated":                                  {memberAs(members("node-1", "node-2", "node-4"), "node-2", cluster.Evacuated, false), []string{"node-2"}, ""},
		"one that differs beside it":                     {released(members("node-1", "node-2", "node-4"), "node-4", older), []string{"node-2"}, "node-3 runs " + release + " and member node-4 runs " + older},
		"an Evacuated one that differs":                  {released(memberAs(members("node-1", "node-2", "node-4"), "node-2", cluster.Evacuated, true), "node-2", older), nil, "node-3 runs " + release + " and member node-2 runs " + older},
		"the node a member already":                      {members("node-1", "node-2", "node-3", "node-4"), []string{"node-2"}, ""},
		"the node a member already and one that differs": {released(members("node-1", "node-2", "node-3", "node-4"), "node-4", older), []string{"node-2"}, "node-3 runs " + release + " and member node-4 runs " + older},
	} {
		for _, node := range tc.unread {
			changeNode(tc.c, node, func(n *incusos.Node) { *n = incusos.Node{Unread: "no route"} })
		}

		err := planned(tc.c)
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || err.Error() != tc.want) {
			t.Errorf("with %s unread, %s: %v, want %q", tc.unread, name, err, tc.want)
		}
	}
}

func TestACarriedJoinOfAnUnknownNodeIsNotDone(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())

	script, err := exec.LookPath("true")
	if err != nil {
		t.Fatalf("LookPath: %v", err)
	}

	cert, key := fake.ClientCertificate(t)
	target := &module.Target{Name: "lab", Virtual: true, Entries: []string{"https://10.0.0.1:8443"}, ClientCertificate: cert, ClientKey: key}

	var out bytes.Buffer

	r, err := engine.Start(engine.Options{StateDir: t.TempDir(), Out: &out, Target: target, Modules: []module.Module{incusos.Module{}, cluster.Module{}}})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	t.Cleanup(func() {
		err := r.Close()
		if err != nil {
			t.Errorf("Close: %v", err)
		}
	})

	err = r.Operate(t.Context(), engine.Request{Name: "cluster.join", Observed: recorded(t, "clustered.json"), By: engine.Command{Path: script}, Intent: cluster.Join.With(cluster.JoinArgs{Node: "node-9"})})
	if err == nil || !strings.Contains(err.Error(), "Virga checked nothing") || strings.Contains(out.String(), "operation ") {
		t.Fatalf("Operate() = %v with the output %q, want nothing checked and no line of the operation", err, out.String())
	}
}

func TestWipeNamesADriveOfAnyModulesPool(t *testing.T) {
	const noPool = "names drive spare, which no pool of topology reference has on "

	for _, tc := range []struct {
		node   string
		others []module.Module
		want   string // "" when the gate holds
	}{
		{"node-3", []module.Module{owner{}}, ""},
		{"node-2", []module.Module{owner{}}, "the section of module owner is wrong"},
		{"node-3", nil, "--wipe node-3:spare " + noPool + "node-3"},
	} {
		c := formed(nodes(3), "node-1")
		p := joinPlan(c, cluster.JoinArgs{Node: tc.node, Wipe: []string{tc.node + ":spare"}}, tc.others...)

		err := gateOf(t, p, "topology")(c)
		if tc.want == "" && err == nil {
			continue
		}

		if err == nil || err.Error() != tc.want {
			t.Fatalf("the gate topology with --wipe %s:spare: %v, want %q", tc.node, err, tc.want)
		}

		requireOnlyTopology(t, p)
	}
}

func TestWipeRefusedByAModule(t *testing.T) {
	const noPool = ", which no pool of topology reference has on "

	join := func(wipe ...string) op.Intent {
		return cluster.Join.With(cluster.JoinArgs{Node: "node-1", Wipe: wipe})
	}

	bootstrap := func(wipe ...string) op.Intent {
		return cluster.Bootstrap.With(cluster.BootstrapArgs{Wipe: wipe})
	}

	for name, tc := range map[string]struct {
		c      *model.Cluster
		intent op.Intent
		want   string // "" when the gate holds
	}{
		"a join with the drive":                       {formed(nodes(3), "node-2"), join("node-1:linstor"), refusedWipe},
		"a join with the drive after another":         {formed(nodes(3), "node-2"), join("node-1:data", "node-1:linstor"), refusedWipe},
		"a join with another drive":                   {formed(nodes(3), "node-2"), join("node-1:data"), ""},
		"a join with a drive that no pool has":        {formed(nodes(3), "node-2"), join("node-1:nope"), "--wipe node-1:nope names drive nope" + noPool + "node-1"},
		"a bootstrap with the drive":                  {nodes(3), bootstrap("node-1:linstor"), refusedWipe},
		"a bootstrap with the drive after another":    {nodes(3), bootstrap("node-2:data", "node-1:linstor"), refusedWipe},
		"a bootstrap with another drive":              {nodes(3), bootstrap("node-1:data"), ""},
		"a bootstrap with the drive's name on node-2": {nodes(3), bootstrap("node-2:linstor"), "--wipe node-2:linstor names drive linstor" + noPool + "node-2"},
	} {
		p := plan.New([]module.Module{incusos.Module{}, cluster.Module{}, refuser{}})
		tc.intent.Plan(p, tc.c)

		gate := p.Gates()[0]
		err := gate.Check(tc.c)

		if tc.want == "" {
			if err != nil || !slices.Contains(entryNames(p), "wipe node-1:data") {
				t.Errorf("%s: the gate %s: %v, with the entries %q, want it to hold and node-1:data wiped", name, gate.Name, err, entryNames(p))
			}

			continue
		}

		if err == nil || err.Error() != tc.want {
			t.Errorf("%s: the gate %s: %v, want %q", name, gate.Name, err, tc.want)
		}

		requireOnlyTopology(t, p)
	}
}

// A plan that the topology gate refused has no step, so the gate must not hold on a resume, whose newer model may be fine.
func TestTopologyGateRefusesAPlanWithoutSteps(t *testing.T) {
	const wayOn = ". The operation can't go on with this plan. If you gave this resume a wrong flag, correct it or leave it out. Otherwise abandon the operation and run it again"

	withoutTopology := formed(nodes(3), "node-2")
	withoutTopology.Topology = nil

	for name, tc := range map[string]struct {
		recorded *model.Cluster
		intent   op.Intent
		want     string
	}{
		"a bootstrap without a topology":             {withoutTopology, cluster.Bootstrap.With(cluster.BootstrapArgs{}), "bootstrap needs the cluster's topology, which a real cluster gets from an adapter whose nodes have addresses"},
		"a join without a topology":                  {withoutTopology, cluster.Join.With(cluster.JoinArgs{Node: "node-1"}), "join needs the cluster's topology, which a real cluster gets from an adapter whose nodes have addresses"},
		"a bootstrap with a wrong --founder":         {nodes(3), cluster.Bootstrap.With(cluster.BootstrapArgs{Founder: "node-9"}), "topology reference has no node node-9"},
		"a join with a wrong --wipe":                 {formed(nodes(3), "node-2"), cluster.Join.With(cluster.JoinArgs{Node: "node-1", Wipe: []string{"node-1:nope"}}), "--wipe node-1:nope names drive nope, which no pool of topology reference has on node-1"},
		"a join with a --wipe that a module refuses": {formed(nodes(3), "node-2"), cluster.Join.With(cluster.JoinArgs{Node: "node-1", Wipe: []string{"node-1:linstor"}}), refusedWipe},
	} {
		for resumed, want := range map[bool]string{false: tc.want, true: tc.want + wayOn} {
			p := plan.New([]module.Module{incusos.Module{}, cluster.Module{}, refuser{}})
			p.SetResumed(resumed)
			tc.intent.Plan(p, tc.recorded)
			requireOnlyTopology(t, p)

			err := p.Gates()[0].Check(formed(nodes(3), "node-2"))
			if err == nil || err.Error() != want {
				t.Errorf("%s, resumed %t: the gate on a newer model: %v, want %q", name, resumed, err, want)
			}
		}
	}
}

// What the newer model alone refuses can change until the next resume, so the gate gives it as it is.
func TestTopologyGateOnANewerModelThatItRefuses(t *testing.T) {
	p := plan.New([]module.Module{incusos.Module{}, cluster.Module{}})
	p.SetResumed(true)
	cluster.Join.With(cluster.JoinArgs{Node: "node-1"}).Plan(p, formed(nodes(3), "node-2"))

	live := formed(nodes(3), "node-2")
	live.Topology = nil

	err := gateOf(t, p, "topology")(live)

	want := "join needs the cluster's topology, which a real cluster gets from an adapter whose nodes have addresses"
	if err == nil || err.Error() != want {
		t.Errorf("the gate topology: %v, want %q", err, want)
	}
}

// offline is c with node an Offline member that its own Incus doesn't know of.
func offline(c *model.Cluster, node string) *model.Cluster {
	c.Members[node] = model.Member{Address: c.Nodes[node].Address, Status: cluster.Offline, Message: "No heartbeat for 30s"}

	return c
}

// clustered is c with node's Incus clustered.
func clustered(c *model.Cluster, node string) *model.Cluster {
	cluster.From(c).Nodes[node] = cluster.Node{Answers: true, Clustered: true}

	return c
}

// released is c with node at release r.
func released(c *model.Cluster, node, r string) *model.Cluster {
	changeNode(c, node, func(n *incusos.Node) { n.Release = r })

	return c
}

func TestClearCertificate(t *testing.T) {
	leftover := []cluster.Certificate{{Name: "node-3", Type: "server", Fingerprint: "f3"}}
	done := stepOf(t, joinPlan(formed(nodes(3), "node-1", "node-2"), cluster.JoinArgs{Node: "node-3"}), clearsNode3).Done

	err := done(formed(nodes(3), "node-1", "node-2"))
	if err != nil {
		t.Fatalf("Done with no certificate named node-3: %v", err)
	}

	joined := formed(nodes(3), "node-1", "node-2", "node-3")
	cluster.From(joined).Certificates = leftover

	err = done(joined)
	if err != nil {
		t.Fatalf("Done with node-3 a member: %v", err)
	}

	left := formed(nodes(3), "node-1", "node-2")
	cluster.From(left).Certificates = leftover
	requireFails(t, done(left), "node-3", "f3")

	node := fake.NewNode(t)
	node.Handle("/1.0", server("node-1", true))
	node.Handle("/1.0/certificates", []api.Certificate{
		certificate("node-1", api.CertificateTypeServer, "f1", node),
		certificate("node-3", api.CertificateTypeServer, "f3", node),
		certificate("node-3", api.CertificateTypeClient, "c3", node),
	})
	listPools(node)

	joining := fake.NewNode(t)
	joining.Handle("/1.0", server("node-3", false))
	listPools(joining)

	for _, fingerprint := range []string{"f1", "f3", "c3"} {
		node.HandleFunc("/1.0/certificates/"+fingerprint, func(*http.Request) (int, any) { return http.StatusOK, nil })
	}

	for _, members := range [][]string{{"node-1"}, {"node-1", "node-3"}} {
		var listed []api.ClusterMember
		for _, name := range members {
			listed = append(listed, member(name, node, "Online", "Fully operational"))
		}

		node.Handle("/1.0/cluster/members", listed)

		before := len(node.Requests())
		c := at(at(formed(nodes(3), "node-1"), "node-1", node), "node-3", joining)
		a, got := action(envTarget(t, []*fake.Node{node, joining}))

		err := stepOf(t, joinPlan(c, cluster.JoinArgs{Node: "node-3"}), clearsNode3).Do(t.Context(), a)
		if err != nil {
			t.Fatalf("Do with the members %v: %v", members, err)
		}

		var deletes []string

		for _, r := range node.Requests()[before:] {
			if strings.HasPrefix(r, "DELETE ") {
				deletes = append(deletes, r)
			}
		}

		if len(members) == 1 {
			requireNames(t, "DELETE requests", deletes, []string{"DELETE /1.0/certificates/f3"})

			if len(got.said) != 1 || !strings.Contains(got.said[0], "f3") || !strings.Contains(got.said[0], "node-3") {
				t.Fatalf("Do said %q, want one line naming f3 and node-3", got.said)
			}

			continue
		}

		if len(deletes) != 0 || len(got.said) != 0 {
			t.Fatalf("with node-3 a member Do sent %v and said %q, want nothing", deletes, got.said)
		}
	}
}

// clearsNode3 is the name of the clear step of node-3's join.
const clearsNode3 = "clear what an earlier join left of node-3"

// zfs is the driver of a pool on a cluster whose Incus lists zfs as not remote.
var zfs = cluster.Driver{Name: "zfs", Listed: true}

// twoPools is a cluster of node-1 that node-3 is to join. It has the pool data of the section and the pool local outside it, and bulk of the section is Pending.
func twoPools(t *testing.T) *model.Cluster {
	t.Helper()

	c := formed(nodes(3), "node-1")
	c.Topology.Modules["cluster"] = withSection(t, `pools:
  - {name: data, driver: zfs, drives: [data]}
  - {name: bulk, driver: zfs, in_local: [node-1, node-2, node-3]}`).Modules["cluster"]

	s := cluster.From(c)
	givePool(s, "data", api.StoragePoolStatusCreated, s.Pools["data"])
	givePool(s, "local", api.StoragePoolStatusCreated, map[string]cluster.Pool{"node-1": createdFrom("local/incus")})
	s.Drivers = map[string]cluster.Driver{"data": zfs, "local": zfs, "bulk": zfs}
	givePool(s, "bulk", api.StoragePoolStatusPending, map[string]cluster.Pool{"node-1": {Status: api.StoragePoolStatusPending}})

	return c
}

// cleared is what a clear step did: the requests node-3 saw, the deletes among them, what the step said, and its error.
type cleared struct {
	asked, deleted, said []string
	err                  error
}

// listing is a member's answer on GET /1.0, with drivers as what it supports.
func listing(drivers ...api.ServerStorageDriverInfo) api.Server {
	s := server("node-1", true)
	s.Environment.StorageSupportedDrivers = drivers

	return s
}

// inCluster is a member's answer on the cluster's pools, with each of names there as status.
func inCluster(status string, names ...string) []api.StoragePool {
	var pools []api.StoragePool
	for _, name := range names {
		pools = append(pools, api.StoragePool{Name: name, Status: status})
	}

	return pools
}

// runClear runs the clear step of node-3 in the plan planOf builds from c. The fake of node-1 lists members, the drivers zfs and ceph, and four pools that are Created, after change. node-3's own Incus answers as s and has pools.
func runClear(t *testing.T, c *model.Cluster, members []string, s api.Server, pools []api.StoragePool, planOf func(c *model.Cluster) *plan.Plan, change ...func(first *fake.Node)) cleared {
	t.Helper()

	first, node := fake.NewNode(t), fake.NewNode(t)
	first.Handle("/1.0", listing(api.ServerStorageDriverInfo{Name: "zfs"}, api.ServerStorageDriverInfo{Name: "ceph", Remote: true}))
	first.Handle("/1.0/certificates", []api.Certificate{})
	first.Handle("/1.0/storage-pools", inCluster(api.StoragePoolStatusCreated, "bulk", "data", "local", "shared"))

	var listed []api.ClusterMember
	for _, name := range members {
		listed = append(listed, member(name, first, "Online", "Fully operational"))
	}

	first.Handle("/1.0/cluster/members", listed)

	for _, f := range change {
		f(first)
	}

	node.Handle("/1.0", s)
	node.Handle("/1.0/storage-pools", pools)

	for _, pool := range pools {
		node.HandleFunc("/1.0/storage-pools/"+pool.Name, func(*http.Request) (int, any) { return http.StatusOK, nil })
	}

	a, got := action(envTarget(t, []*fake.Node{first, node}))
	err := stepOf(t, planOf(at(at(c, "node-1", first), "node-3", node)), clearsNode3).Do(t.Context(), a)

	isDelete := func(r string) bool { return strings.HasPrefix(r, "DELETE ") }
	if slices.ContainsFunc(first.Requests(), isDelete) {
		t.Fatalf("node-1 saw %q, want no delete", first.Requests())
	}

	return cleared{node.Requests(), slices.DeleteFunc(node.Requests(), func(r string) bool { return !isDelete(r) }), got.said, err}
}

// clearJoin is runClear on the plan of node-3's join to node-1 from c, with others taking part, while node-3's own Incus isn't clustered.
func clearJoin(t *testing.T, c *model.Cluster, pools []api.StoragePool, others ...module.Module) cleared {
	t.Helper()

	return runClear(t, c, []string{"node-1"}, server("node-3", false), pools, func(c *model.Cluster) *plan.Plan {
		return joinPlan(c, cluster.JoinArgs{Node: "node-3"}, others...)
	})
}

// requireRefused fails the test unless a clear step deleted nothing and failed for good with want.
func requireRefused(t *testing.T, got cleared, want string) {
	t.Helper()

	if len(got.deleted) != 0 || len(got.said) != 0 || !plan.IsFinal(got.err) || got.err.Error() != want {
		t.Fatalf("the step sent %q, said %q and returned\n%v\nwant nothing sent or said and the final error\n%s", got.deleted, got.said, got.err, want)
	}
}

func TestClearDeletesAPoolOfTheClustersName(t *testing.T) {
	// The model has no pool of node-3, since the step goes by what it reads.
	got := clearJoin(t, twoPools(t), []api.StoragePool{{Name: "local", Driver: "zfs"}, {Name: "data", Driver: "zfs"}})
	if got.err != nil {
		t.Fatalf("Do: %v", got.err)
	}

	requireNames(t, "deletes", got.deleted, []string{"DELETE /1.0/storage-pools/data", "DELETE /1.0/storage-pools/local"})
	requireNames(t, "lines", got.said, []string{"deleted the pool data in node-3's own Incus", "deleted the pool local in node-3's own Incus"})
}

func TestClearLeavesAPoolTheClusterLacks(t *testing.T) {
	c := twoPools(t)
	pools := []api.StoragePool{{Name: "bulk", Driver: "zfs"}, {Name: "scratch", Driver: "zfs"}, {Name: "used", Driver: "zfs", UsedBy: []string{"/1.0/instances/web"}}}

	// What the model has of node-3 decides nothing.
	cluster.From(c).OwnPools["node-3"] = []cluster.OwnPool{{Name: "data", Driver: "zfs"}}

	got := clearJoin(t, c, pools)
	if got.err != nil || len(got.deleted) != 0 || len(got.said) != 0 {
		t.Fatalf("the step sent %q, said %q and returned %v, want nothing", got.deleted, got.said, got.err)
	}
}

// A model that an earlier Virga recorded has no status of a pool for the cluster, so the plan counts each as one that the cluster has.
func TestClearLeavesAPoolThatIsPendingOnTheMember(t *testing.T) {
	for name, tc := range map[string]struct {
		lists []api.StoragePool
		want  []string
	}{
		"data Pending": {inCluster(api.StoragePoolStatusPending, "data"), nil},
		"no data":      {inCluster(api.StoragePoolStatusCreated, "local"), nil},
		"data Errored": {inCluster(api.StoragePoolStatusErrored, "data"), []string{"DELETE /1.0/storage-pools/data"}},
	} {
		c := twoPools(t)
		cluster.From(c).PoolStatuses = nil

		got := runClear(t, c, []string{"node-1"}, server("node-3", false), []api.StoragePool{{Name: "data", Driver: "zfs"}}, func(c *model.Cluster) *plan.Plan {
			return joinPlan(c, cluster.JoinArgs{Node: "node-3"})
		}, func(first *fake.Node) { first.Handle("/1.0/storage-pools", tc.lists) })
		if got.err != nil {
			t.Errorf("with %s on the member, Do: %v", name, got.err)
		}

		requireNames(t, "deletes with "+name+" on the member", got.deleted, tc.want)
	}
}

// resumedBootstrap is the plan of a resumed bootstrap, built from c.
func resumedBootstrap(c *model.Cluster) *plan.Plan {
	p := plan.New([]module.Module{incusos.Module{}, cluster.Module{}})
	p.SetResumed(true)
	cluster.Bootstrap.With(cluster.BootstrapArgs{}).Plan(p, c)

	return p
}

func TestClearOfABootstrapGoesByThePoolsThatItCreates(t *testing.T) {
	run := func(change ...func(first *fake.Node)) cleared {
		// The model is from before the cluster was formed, so it has no driver.
		c := nodes(3)
		c.Topology.Modules["cluster"] = withSection(t, poolsThatDiffer).Modules["cluster"]
		pools := []api.StoragePool{{Name: "bulk", Driver: "zfs"}, {Name: "data", Driver: "zfs"}, {Name: "local", Driver: "zfs"}}

		return runClear(t, c, []string{"node-1"}, server("node-3", false), pools, resumedBootstrap, change...)
	}

	got := run()
	if got.err != nil {
		t.Fatalf("Do: %v", got.err)
	}

	requireNames(t, "deletes", got.deleted, []string{"DELETE /1.0/storage-pools/data"})

	got = run(func(first *fake.Node) { first.Handle("/1.0", listing()) })
	requireRefused(t, got, "node-3's own Incus has the pool data, which has the driver zfs, and Virga can't tell whether its deletion stays on node-3. Install node-3 again")
}

func TestClearDeletesNothingWhenTheDriversAreNotRead(t *testing.T) {
	var reads atomic.Int32

	got := runClear(t, twoPools(t), []string{"node-1"}, server("node-3", false), []api.StoragePool{{Name: "data", Driver: "zfs"}}, func(c *model.Cluster) *plan.Plan {
		return joinPlan(c, cluster.JoinArgs{Node: "node-3"})
	}, func(first *fake.Node) {
		first.Handle("/1.0/certificates", []api.Certificate{certificate("node-3", api.CertificateTypeServer, "f3", first)})

		// The first read is the connection's.
		first.HandleFunc("/1.0", func(*http.Request) (int, any) {
			if reads.Add(1) == 1 {
				return http.StatusOK, listing(api.ServerStorageDriverInfo{Name: "zfs"})
			}

			return http.StatusInternalServerError, "boom"
		})
	})
	requireRefused(t, got, "boom")
}

func TestClearDeletesNothingWhenTheClustersPoolsAreNotRead(t *testing.T) {
	got := runClear(t, twoPools(t), []string{"node-1"}, server("node-3", false), []api.StoragePool{{Name: "data", Driver: "zfs"}}, func(c *model.Cluster) *plan.Plan {
		return joinPlan(c, cluster.JoinArgs{Node: "node-3"})
	}, func(first *fake.Node) {
		first.Handle("/1.0/certificates", []api.Certificate{certificate("node-3", api.CertificateTypeServer, "f3", first)})
		first.HandleFunc("/1.0/storage-pools", func(*http.Request) (int, any) { return http.StatusInternalServerError, "boom" })
	})
	requireRefused(t, got, "boom")
}

func TestClearRefusesAPoolInUse(t *testing.T) {
	const begins = "node-3's own Incus has the pool data, which "

	for _, tc := range []struct {
		usedBy []string
		want   string
	}{
		{
			[]string{"/1.0/instances/web", "/1.0/storage-pools/data/volumes/custom/a", "/1.0/storage-pools/data/volumes/custom/b"},
			"the instance web and 2 volumes use. The join can't create the cluster's pool data over it. Delete them on node-3, or install the node again",
		},
		{
			[]string{"/1.0/instances/web", "/1.0/instances/web/snapshots/s1"},
			"the instance web uses. The join can't create the cluster's pool data over it. Delete it on node-3, or install the node again",
		},
		{
			[]string{"/1.0/images/f00?target=node-3", "/1.0/instances/web", "/1.0/instances/web?project=lab", "/1.0/profiles/default", "/1.0/storage-pools/data/buckets/logs?project=lab"},
			"the bucket lab/logs, the image f00, 2 instances and the profile default use. The join can't create the cluster's pool data over it. Delete them on node-3, or install the node again",
		},
	} {
		got := clearJoin(t, twoPools(t), []api.StoragePool{{Name: "data", Driver: "zfs", UsedBy: tc.usedBy}, {Name: "local", Driver: "zfs"}})
		requireRefused(t, got, begins+tc.want)
	}
}

func TestClearRefusesAPoolOfAnotherModule(t *testing.T) {
	const want = "node-3's own Incus has the pool linstor, which the linstor module answers the join for. Virga doesn't delete it, since that can delete what the cluster has outside node-3. Install node-3 again"

	listed := twoPools(t)
	listed.Topology.Modules["cluster"] = withSection(t, `pools:
  - {name: data, driver: zfs, drives: [data]}
  - {name: linstor, driver: zfs, in_local: [node-1, node-2, node-3]}`).Modules["cluster"]
	givePool(cluster.From(listed), "linstor", api.StoragePoolStatusCreated, map[string]cluster.Pool{"node-1": createdFrom("local/linstor")})

	for name, c := range map[string]*model.Cluster{"outside the section": twoPools(t), "in the section too": listed} {
		t.Run(name, func(t *testing.T) {
			requireRefused(t, clearJoin(t, c, []api.StoragePool{{Name: "data", Driver: "zfs"}, {Name: "linstor", Driver: "linstor"}}, answerer{name: "linstor"}), want)
		})
	}
}

// withShared is twoPools with the pool shared outside the section, whose driver the model has as one that isn't remote.
func withShared(t *testing.T, driver string) *model.Cluster {
	t.Helper()

	c := twoPools(t)
	givePool(cluster.From(c), "shared", api.StoragePoolStatusCreated, map[string]cluster.Pool{"node-1": createdFrom("shared")})
	cluster.From(c).Drivers["shared"] = cluster.Driver{Name: driver, Listed: true}

	return c
}

func TestClearRefusesAPoolOfARemoteDriver(t *testing.T) {
	const want = "node-3's own Incus has the pool shared, which has the driver ceph. Virga doesn't delete it, since that can delete what the cluster has outside node-3. Install node-3 again"

	shared := api.StoragePool{Name: "shared", Driver: "ceph"}
	requireRefused(t, clearJoin(t, withShared(t, "ceph"), []api.StoragePool{{Name: "data", Driver: "zfs"}, shared}), want)

	// The driver comes before what uses the pool, since freeing the pool wouldn't help.
	shared.UsedBy = []string{"/1.0/instances/web"}
	requireRefused(t, clearJoin(t, withShared(t, "ceph"), []api.StoragePool{shared}), want)

	// No member lists linstor from LINSTOR's setup until its Incus restarts.
	shared = api.StoragePool{Name: "shared", Driver: "linstor"}
	requireRefused(t, clearJoin(t, withShared(t, "linstor"), []api.StoragePool{shared}), strings.Replace(want, "ceph", "linstor", 1))
}

func TestClearRefusesAPoolOfAnUnknownDriver(t *testing.T) {
	requireRefused(t, clearJoin(t, withShared(t, "truenas"), []api.StoragePool{{Name: "data", Driver: "zfs"}, {Name: "shared", Driver: "truenas"}}),
		"node-3's own Incus has the pool shared, which has the driver truenas, and Virga can't tell whether its deletion stays on node-3. Install node-3 again")
}

func TestClearSkipsTheNodesPoolsOfAMember(t *testing.T) {
	got := runClear(t, twoPools(t), []string{"node-1", "node-3"}, server("node-3", true), []api.StoragePool{{Name: "data", Driver: "zfs"}}, func(c *model.Cluster) *plan.Plan {
		return joinPlan(c, cluster.JoinArgs{Node: "node-3"})
	})
	if got.err != nil || len(got.asked) != 0 {
		t.Fatalf("node-3, a member already, saw %q, and the step returned %v, want nothing asked", got.asked, got.err)
	}
}

// A delete on a clustered Incus takes the pool from that whole cluster.
func TestClearRefusesANodeOfAnotherCluster(t *testing.T) {
	got := runClear(t, twoPools(t), []string{"node-1"}, server("node-3", true), []api.StoragePool{{Name: "data", Driver: "zfs"}}, func(c *model.Cluster) *plan.Plan {
		return joinPlan(c, cluster.JoinArgs{Node: "node-3"})
	})
	requireRefused(t, got, "node-3 already belongs to another cluster")
}

func TestClearNamesThePoolsThatTheModelHas(t *testing.T) {
	const (
		certificates = "delete the server certificates named node-3 that an earlier join left in the cluster's trust store, with DELETE /1.0/certificates/<fingerprint>, "
		general      = certificates + "and each unused pool in node-3's own Incus that the cluster module answers the join for, with DELETE /1.0/storage-pools/<pool>. That destroys what is under the pool. No pool on shared storage is deleted"
	)

	data, local, shared := cluster.OwnPool{Name: "data", Driver: "zfs"}, cluster.OwnPool{Name: "local", Driver: "zfs"}, cluster.OwnPool{Name: "data", Driver: "ceph"}

	for name, tc := range map[string]struct {
		pools   []cluster.OwnPool
		resumed bool
		want    string
	}{
		"no pool":                   {nil, false, general},
		"a pool the cluster lacks":  {[]cluster.OwnPool{{Name: "scratch", Driver: "zfs"}}, false, general},
		"data":                      {[]cluster.OwnPool{data, {Name: "scratch", Driver: "zfs"}}, false, certificates + "and the pool data in node-3's own Incus, with DELETE /1.0/storage-pools/<pool>. That destroys what is under the pool"},
		"data and local":            {[]cluster.OwnPool{data, local}, false, certificates + "and the pools data and local in node-3's own Incus, with DELETE /1.0/storage-pools/<pool>. That destroys what is under the pools"},
		"data in use beside local":  {[]cluster.OwnPool{{Name: "data", Driver: "zfs", UsedBy: []string{"/1.0/instances/web"}}, local}, false, general},
		"data on ceph beside local": {[]cluster.OwnPool{shared, local}, false, general},
		"data before a failed join": {[]cluster.OwnPool{data}, true, general},
	} {
		c := twoPools(t)
		cluster.From(c).OwnPools["node-3"] = tc.pools

		p := plan.New([]module.Module{incusos.Module{}, cluster.Module{}})
		p.SetResumed(tc.resumed)
		cluster.Join.With(cluster.JoinArgs{Node: "node-3"}).Plan(p, c)

		got := stepOf(t, p, clearsNode3).Say
		if got != tc.want {
			t.Errorf("with %s in the model, the step says\n%s\nwant\n%s", name, got, tc.want)
		}
	}
}

func TestClearIsDoneWithoutAPoolInTheWay(t *testing.T) {
	done := stepOf(t, joinPlan(twoPools(t), cluster.JoinArgs{Node: "node-3"}, answerer{name: "linstor"}), clearsNode3).Done

	for _, tc := range []struct {
		pools []cluster.OwnPool // nil when they weren't read
		want  string            // "" when the step is done
	}{
		{[]cluster.OwnPool{}, ""},
		{[]cluster.OwnPool{{Name: "bulk", Driver: "zfs"}, {Name: "scratch", Driver: "zfs", UsedBy: []string{"/1.0/instances/web"}}}, ""},
		{[]cluster.OwnPool{{Name: "data", Driver: "zfs"}, {Name: "local", Driver: "zfs"}}, "node-3's own Incus has the pools data and local"},
		{[]cluster.OwnPool{{Name: "data", Driver: "zfs", UsedBy: []string{"/1.0/instances/web"}}}, "node-3's own Incus has the pool data"},
		{[]cluster.OwnPool{{Name: "data", Driver: "ceph"}, {Name: "linstor", Driver: "linstor"}}, "node-3's own Incus has the pools data and linstor"},
		{nil, "the pools in node-3's own Incus weren't read"},
	} {
		c := twoPools(t)

		delete(cluster.From(c).OwnPools, "node-3")

		if tc.pools != nil {
			cluster.From(c).OwnPools["node-3"] = tc.pools
		}

		requireCheck(t, done(c), tc.want)
	}

	// The model that Done judges can have another status of data than the plan's.
	c := twoPools(t)
	s := cluster.From(c)
	s.OwnPools["node-3"] = []cluster.OwnPool{{Name: "data", Driver: "zfs"}}
	s.PoolStatuses["data"] = api.StoragePoolStatusPending
	requireCheck(t, done(c), "")

	s.Pools, s.PoolStatuses, s.PoolsUnread = map[string]map[string]cluster.Pool{}, nil, "no route"
	requireCheck(t, done(c), "node-3's own Incus has the pool data")
}

// joinFakes are the fakes of node-1, a member, and node-3, whose PUT /1.0/cluster answer sets, with the step that joins node-3 in a plan others take part in.
func joinFakes(t *testing.T, answer func(n *fake.Node), others ...module.Module) (*fake.Node, *fake.Node, *plan.Step, *plan.Action) {
	t.Helper()

	return joinFakesOf(t, formed(nodes(3), "node-1"), "node-3", answer, func(c *model.Cluster) *plan.Plan {
		return joinPlan(c, cluster.JoinArgs{Node: "node-3"}, others...)
	})
}

// joinFakesOf are the fakes of node-1, a member, and joining, whose PUT /1.0/cluster answer sets, with the step that joins it in the plan planOf builds from c at the fakes.
func joinFakesOf(t *testing.T, c *model.Cluster, joining string, answer func(n *fake.Node), planOf func(c *model.Cluster) *plan.Plan) (*fake.Node, *fake.Node, *plan.Step, *plan.Action) {
	t.Helper()

	member, node := fake.NewNode(t), fake.NewNode(t)

	s := server("node-1", true)
	s.Environment.Certificate = member.Certificate()
	member.Handle("/1.0", s)
	member.Operation("/1.0/cluster/members", token(joining))

	node.Handle("/1.0", server(joining, false))
	answer(node)

	a, _ := action(envTarget(t, []*fake.Node{member, node}))

	return member, node, stepOf(t, planOf(at(at(c, "node-1", member), joining, node)), "join "+joining), a
}

// sentMemberConfig is the member config that joining sends when it joins node-1 by the plan planOf builds from c.
func sentMemberConfig(t *testing.T, c *model.Cluster, joining string, planOf func(c *model.Cluster) *plan.Plan) []api.ClusterMemberConfigKey {
	t.Helper()

	_, node, step, a := joinFakesOf(t, c, joining, func(n *fake.Node) { n.Operation("/1.0/cluster", nil) }, planOf)

	err := step.Do(t.Context(), a)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}

	var put api.ClusterPut

	decodeOne(t, node.Bodies("/1.0/cluster"), &put)

	return put.MemberConfig
}

func TestJoin(t *testing.T) {
	node1, node3, step, a := joinFakes(t, func(n *fake.Node) { n.Operation("/1.0/cluster", nil) })

	err := step.Do(t.Context(), a)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}

	var asked api.ClusterMembersPost

	decodeOne(t, node1.Bodies("/1.0/cluster/members"), &asked)

	if asked != (api.ClusterMembersPost{ServerName: "node-3"}) {
		t.Fatalf("the token was asked with %+v, want server_name node-3", asked)
	}

	var put api.ClusterPut

	decodeOne(t, node3.Bodies("/1.0/cluster"), &put)

	given := put.ClusterToken
	put.ClusterToken = ""

	want := api.ClusterPut{
		Cluster: api.Cluster{
			ServerName:   "node-3",
			Enabled:      true,
			MemberConfig: []api.ClusterMemberConfigKey{{Entity: "storage-pool", Name: "data", Key: "source", Value: "data/incus"}},
		},
		ClusterAddress:     node1.Addr(),
		ClusterCertificate: node1.Certificate(),
		ServerAddress:      node3.Addr(),
	}

	if !reflect.DeepEqual(put, want) {
		t.Fatalf("node-3's PUT /1.0/cluster carries\n%+v\nwant\n%+v", put, want)
	}

	decoded, err := base64.StdEncoding.DecodeString(given)
	if err != nil || !strings.Contains(string(decoded), secret) {
		t.Fatalf("the cluster_token is %q, want the token the cluster gave", given)
	}

	cases := []struct {
		answer func(n *fake.Node)
		want   string // in the error, "" for any
		final  bool
	}{
		{func(n *fake.Node) {
			n.HandleFunc("/1.0/cluster", func(*http.Request) (int, any) { return http.StatusInternalServerError, "boom" })
		}, "boom", true},
		{func(n *fake.Node) { n.FailedOperation("/1.0/cluster", "bad source") }, "bad source", true},
		{func(n *fake.Node) {
			n.Operation("/1.0/cluster", nil)
			n.HandleFunc("/1.0/operations/cluster/wait", func(*http.Request) (int, any) { panic(http.ErrAbortHandler) })
		}, "", false},
	}

	for _, tc := range cases {
		_, _, step, a := joinFakes(t, tc.answer)

		err := step.Do(t.Context(), a)
		requireFails(t, err, tc.want)

		if plan.IsFinal(err) != tc.final || strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), given) {
			t.Fatalf("Do = %v, final %t, want final %t and neither the secret nor the token in it", err, plan.IsFinal(err), tc.final)
		}
	}
}

func TestJoinSendsAModulesMemberConfig(t *testing.T) {
	_, node3, step, a := joinFakes(t, func(n *fake.Node) { n.Operation("/1.0/cluster", nil) }, configurer{})

	err := step.Do(t.Context(), a)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}

	var put api.ClusterPut

	decodeOne(t, node3.Bodies("/1.0/cluster"), &put)

	want := []api.ClusterMemberConfigKey{
		{Entity: "storage-pool", Name: "data", Key: "source", Value: "data/incus"},
		{Entity: "storage-pool", Name: "remote", Key: "source", Value: "remote/node-3"},
	}

	if !slices.Equal(put.MemberConfig, want) {
		t.Fatalf("node-3's PUT /1.0/cluster has the member config\n%+v\nwant\n%+v", put.MemberConfig, want)
	}
}

// toJoin is c, whose members had node among them, with node installed and still to join.
func toJoin(c *model.Cluster, node string) *model.Cluster {
	delete(c.Members, node)

	s := cluster.From(c)
	s.Nodes[node] = cluster.Node{Answers: true}

	for _, members := range s.Pools {
		delete(members, node)
	}

	return c
}

// sourceKey is the member config that gives pool the source value.
func sourceKey(pool, value string) api.ClusterMemberConfigKey {
	return api.ClusterMemberConfigKey{Entity: "storage-pool", Name: pool, Key: "source", Value: value}
}

// givePool gives s the pool with its status for the cluster, "" for none, and what each member has of it.
func givePool(s *cluster.State, pool, status string, on map[string]cluster.Pool) {
	s.Pools[pool] = on

	if status == "" {
		return
	}

	if s.PoolStatuses == nil {
		s.PoolStatuses = map[string]string{}
	}

	s.PoolStatuses[pool] = status
}

func TestJoinAnswersForThePoolsTheClusterHas(t *testing.T) {
	data, bulk := sourceKey("data", "local/data"), sourceKey("bulk", "local/bulk")
	created, pending := cluster.Pool{Status: api.StoragePoolStatusCreated}, cluster.Pool{Status: api.StoragePoolStatusPending}

	for name, tc := range map[string]struct {
		status string                  // of bulk for the cluster, "" for none
		bulk   map[string]cluster.Pool // nil when the model lacks it
		want   []api.ClusterMemberConfigKey
	}{
		"not in the model":                                 {"", nil, []api.ClusterMemberConfigKey{data}},
		"Pending for the cluster":                          {api.StoragePoolStatusPending, map[string]cluster.Pool{"node-1": pending, "node-2": pending}, []api.ClusterMemberConfigKey{data}},
		"Created for the cluster":                          {api.StoragePoolStatusCreated, map[string]cluster.Pool{"node-1": created, "node-2": created}, []api.ClusterMemberConfigKey{data, bulk}},
		"Errored for the cluster, Created on one member":   {api.StoragePoolStatusErrored, map[string]cluster.Pool{"node-1": created, "node-2": pending}, []api.ClusterMemberConfigKey{data, bulk}},
		"Errored for the cluster, Pending on every member": {api.StoragePoolStatusErrored, map[string]cluster.Pool{"node-1": pending, "node-2": pending}, []api.ClusterMemberConfigKey{data, bulk}},
		"without a status for the cluster":                 {"", map[string]cluster.Pool{"node-1": pending, "node-2": pending}, []api.ClusterMemberConfigKey{data, bulk}},
	} {
		c := toJoin(recordedWithPoolsThatDiffer(t, "clustered.json"), "node-3")
		if tc.bulk != nil {
			givePool(cluster.From(c), "bulk", tc.status, tc.bulk)
		}

		got := sentMemberConfig(t, c, "node-3", func(c *model.Cluster) *plan.Plan { return joinPlan(c, cluster.JoinArgs{Node: "node-3"}) })
		if !slices.Equal(got, tc.want) {
			t.Errorf("with bulk %s, node-3 joins with the member config\n%+v\nwant\n%+v", name, got, tc.want)
		}
	}
}

func TestJoinPassesOverAPoolThatIsPendingForTheCluster(t *testing.T) {
	created, pending, unread := cluster.Pool{Status: api.StoragePoolStatusCreated}, cluster.Pool{Status: api.StoragePoolStatusPending}, cluster.Pool{Unread: "no route"}
	unknown := cluster.Pool{Status: api.StoragePoolStatusUnknown}
	planOf := func(c *model.Cluster) *plan.Plan { return joinPlan(c, cluster.JoinArgs{Node: "node-3"}) }

	c := toJoin(recordedWithPoolsThatDiffer(t, "clustered.json"), "node-3")
	givePool(cluster.From(c), "bulk", api.StoragePoolStatusPending, map[string]cluster.Pool{"node-1": pending, "node-2": pending})

	p := planOf(c)
	requireHold(t, p.Gates(), c)

	bulkNote := "pool bulk is Pending for the cluster, so node-3 doesn't get it. Somebody must define bulk on node-3 before the pool is created"
	requireNames(t, "notes with bulk Pending", p.Notes(), []string{bulkNote})

	two := toJoin(recordedWithPoolsThatDiffer(t, "clustered.json"), "node-3")
	givePool(cluster.From(two), "bulk", api.StoragePoolStatusPending, map[string]cluster.Pool{"node-1": pending, "node-2": pending})
	givePool(cluster.From(two), "archive", api.StoragePoolStatusPending, map[string]cluster.Pool{"node-1": pending})
	requireNames(t, "notes with two pools Pending", planOf(two).Notes(), []string{
		"pool archive is Pending for the cluster, so node-3 doesn't get it. Somebody must define archive on node-3 before the pool is created",
		bulkNote,
	})

	got, want := sentMemberConfig(t, c, "node-3", planOf), []api.ClusterMemberConfigKey{sourceKey("data", "local/data")}
	if !slices.Equal(got, want) {
		t.Fatalf("node-3 joins with the member config\n%+v\nwant\n%+v", got, want)
	}

	// joined is c once node-3 is Online and has data, with bulk still Pending and defined by nobody on node-3.
	joined := func() *model.Cluster {
		c := recordedWithPoolsThatDiffer(t, "clustered.json")
		givePool(cluster.From(c), "bulk", api.StoragePoolStatusPending, map[string]cluster.Pool{"node-1": pending, "node-2": pending, "node-3": unknown})

		return c
	}

	requireCheck(t, cluster.PoolSources(joined()), "")
	requireError(t, cluster.PoolsCreatedOn("node-3")(joined()), "pool bulk is Unknown on node-3")
	requireError(t, cluster.Healthy(joined()), "pool bulk is Pending on node-1, pool bulk is Pending on node-2, pool bulk is Unknown on node-3")

	further := toJoin(joined(), "node-2")
	requireCheck(t, gateOf(t, joinPlan(further, cluster.JoinArgs{Node: "node-2"}), "sources of the pools")(further), "")

	checks := map[string]model.Check{
		"wait":          waitOf(t, p, "node-3 is online with its pools").Check,
		"postcondition": postOf(t, p, "every pool is created on node-3"),
	}

	for name, tc := range map[string]struct {
		change func(s *cluster.State) // nil for nothing more
		want   string                 // "" when the checks hold
	}{
		"bulk Pending for the cluster": {},
		"bulk Pending for the cluster and unread on the others": {
			change: func(s *cluster.State) { s.Pools["bulk"]["node-1"], s.Pools["bulk"]["node-2"] = unread, unread },
		},
		"bulk Created for the cluster and Pending on node-3": {
			change: func(s *cluster.State) {
				givePool(s, "bulk", api.StoragePoolStatusCreated, map[string]cluster.Pool{"node-1": created, "node-2": created, "node-3": pending})
			},
			want: "pool bulk is Pending on node-3",
		},
		"bulk Errored for the cluster and Created on node-3 alone": {
			change: func(s *cluster.State) {
				givePool(s, "bulk", api.StoragePoolStatusErrored, map[string]cluster.Pool{"node-1": pending, "node-2": pending, "node-3": created})
			},
		},
		"data Pending on node-3": {
			change: func(s *cluster.State) { s.Pools["data"]["node-3"] = pending },
			want:   "pool data is Pending on node-3",
		},
		"data unread on node-3": {
			change: func(s *cluster.State) { s.Pools["data"]["node-3"] = unread },
			want:   "pool data on node-3 wasn't read: no route",
		},
		"the pools unread": {
			change: func(s *cluster.State) {
				s.Pools, s.PoolStatuses, s.PoolsUnread = map[string]map[string]cluster.Pool{}, nil, "no route"
			},
			want: "the cluster's pools weren't read: no route",
		},
	} {
		c := joined()
		if tc.change != nil {
			tc.change(cluster.From(c))
		}

		for which, check := range checks {
			err := check(c)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || err.Error() != tc.want) {
				t.Errorf("with %s, the %s's check: %v, want %q", name, which, err, tc.want)
			}
		}
	}
}

// outsideGate is the gate of a join on the pools that the cluster section lacks.
const outsideGate = "sources of the pools outside the topology"

// createdFrom is a pool that is Created on a member with source.
func createdFrom(source string) cluster.Pool {
	return cluster.Pool{Status: api.StoragePoolStatusCreated, Source: source}
}

func TestJoinAnswersForAPoolOutsideTheSection(t *testing.T) {
	const (
		own      = "local/incus"
		byModule = "The section can't list a pool named local, so a module has to answer the join for it"
	)

	described := sourceKey("remote", "remote/node-3")
	described.Description = "the source of remote"

	unread := cluster.Pool{Unread: "no route"}
	local := func(node1, node2 cluster.Pool) map[string]map[string]cluster.Pool {
		return map[string]map[string]cluster.Pool{"local": {"node-1": node1, "node-2": node2}}
	}

	for name, tc := range map[string]struct {
		pools   map[string]map[string]cluster.Pool // the pools beside data
		status  string                             // of each of pools for the cluster, "" for none
		change  func(c *model.Cluster)             // nil for nothing more
		others  []module.Module
		modules []api.ClusterMemberConfigKey // what others answer
		outside []api.ClusterMemberConfigKey // what the join answers for the pools that nothing else does
		refused string                       // "" when the join goes on
	}{
		"one source": {
			pools:   local(createdFrom(own), createdFrom(own)),
			outside: []api.ClusterMemberConfigKey{sourceKey("local", own)},
		},
		"two pools and a module's": {
			pools: map[string]map[string]cluster.Pool{
				"local":  {"node-1": createdFrom(own), "node-2": createdFrom(own)},
				"images": {"node-1": createdFrom("local/images"), "node-2": createdFrom("local/images")},
				"remote": {"node-1": createdFrom("remote/node-1"), "node-2": createdFrom("remote/node-2")},
			},
			others:  []module.Module{configurer{}},
			modules: []api.ClusterMemberConfigKey{sourceKey("remote", "remote/node-3")},
			outside: []api.ClusterMemberConfigKey{sourceKey("images", "local/images"), sourceKey("local", own)},
		},
		"a module answers": {
			pools:   map[string]map[string]cluster.Pool{"remote": {"node-1": createdFrom("remote/node-1"), "node-2": createdFrom("remote/node-2")}},
			others:  []module.Module{configurer{}},
			modules: []api.ClusterMemberConfigKey{sourceKey("remote", "remote/node-3")},
		},
		"a module answers with a description, one source": {
			pools:   map[string]map[string]cluster.Pool{"remote": {"node-1": createdFrom("remote/x"), "node-2": createdFrom("remote/x")}},
			others:  []module.Module{configurer{description: described.Description}},
			modules: []api.ClusterMemberConfigKey{described},
		},
		"a module answers with a description, two sources": {
			pools:   map[string]map[string]cluster.Pool{"remote": {"node-1": createdFrom("remote/x"), "node-2": createdFrom("remote/y")}},
			others:  []module.Module{configurer{description: described.Description}},
			modules: []api.ClusterMemberConfigKey{described},
		},
		"Pending for the cluster": {
			pools:  local(cluster.Pool{Status: api.StoragePoolStatusPending, Source: own}, cluster.Pool{Status: api.StoragePoolStatusPending, Source: "local/other"}),
			status: api.StoragePoolStatusPending,
		},
		"Pending for the cluster, unread on an Offline member": {
			pools:  local(cluster.Pool{Status: api.StoragePoolStatusPending, Source: own}, unread),
			status: api.StoragePoolStatusPending,
			change: func(c *model.Cluster) { memberAs(c, "node-2", cluster.Offline, false) },
		},
		"Errored for the cluster, Pending on every member": {
			pools:   local(cluster.Pool{Status: api.StoragePoolStatusPending, Source: own}, cluster.Pool{Status: api.StoragePoolStatusPending, Source: own}),
			status:  api.StoragePoolStatusErrored,
			outside: []api.ClusterMemberConfigKey{sourceKey("local", own)},
		},
		"unread on an Offline member": {
			pools:   local(createdFrom(own), unread),
			change:  func(c *model.Cluster) { memberAs(c, "node-2", cluster.Offline, false) },
			outside: []api.ClusterMemberConfigKey{sourceKey("local", own)},
		},
		"another source on an Evacuated member": {
			pools:   local(createdFrom(own), createdFrom("local/other")),
			change:  func(c *model.Cluster) { memberAs(c, "node-2", cluster.Evacuated, true) },
			outside: []api.ClusterMemberConfigKey{sourceKey("local", own)},
		},
		"the node a member already": {
			pools: map[string]map[string]cluster.Pool{"local": {"node-1": createdFrom(own), "node-2": createdFrom(own), "node-3": unread}},
			change: func(c *model.Cluster) {
				clustered(c, "node-3").Members["node-3"] = model.Member{Status: cluster.Online}
			},
			outside: []api.ClusterMemberConfigKey{sourceKey("local", own)},
		},
		"two sources": {
			pools:   local(createdFrom(own), createdFrom("local/other")),
			refused: "pool local has the source local/incus on node-1 and local/other on node-2, and the cluster section of the topology doesn't list it. " + byModule,
		},
		"an empty source on the first member alone": {
			pools:   local(createdFrom(""), createdFrom(own)),
			refused: "pool local has no source on node-1 and local/incus on node-2, and the cluster section of the topology doesn't list it. " + byModule,
		},
		"an empty source on another member alone": {
			pools:   local(createdFrom(own), createdFrom("")),
			refused: "pool local has the source local/incus on node-1 and none on node-2, and the cluster section of the topology doesn't list it. " + byModule,
		},
		"another source on the last member": {
			pools: map[string]map[string]cluster.Pool{"local": {"node-1": createdFrom(own), "node-2": createdFrom(own), "node-4": createdFrom("local/other")}},
			change: func(c *model.Cluster) {
				c.Members["node-4"] = model.Member{Status: cluster.Online}
			},
			refused: "pool local has the source local/incus on node-1 and local/other on node-4, and the cluster section of the topology doesn't list it. " + byModule,
		},
		"unread on an Online member": {
			pools:   local(createdFrom(own), unread),
			refused: "pool local on node-2 wasn't read: no route",
		},
		"read on no Online member": {
			pools: local(unread, createdFrom(own)),
			change: func(c *model.Cluster) {
				memberAs(c, "node-1", cluster.Offline, false)
				memberAs(c, "node-2", cluster.Evacuated, true)
			},
			refused: "pool local isn't in the cluster section of the topology, and no member that is Online gave its source",
		},
		"an empty source on every member": {
			pools:   local(createdFrom(""), createdFrom("")),
			refused: "pool local isn't in the cluster section of the topology, and the members that are Online have no source for it. " + byModule,
		},
		"two sources of a pool that the section can list": {
			pools:   map[string]map[string]cluster.Pool{"fast": {"node-1": createdFrom("fast/incus"), "node-2": createdFrom("local/fast")}},
			refused: "pool fast has the source fast/incus on node-1 and local/fast on node-2, and the cluster section of the topology doesn't list it. Add the pool to the section, with the storage it has on each node",
		},
		"an empty source on every member of a pool that the section can list": {
			pools:   map[string]map[string]cluster.Pool{"fast": {"node-1": createdFrom(""), "node-2": createdFrom("")}},
			refused: "pool fast isn't in the cluster section of the topology, and the members that are Online have no source for it. Add the pool to the section, or let a module answer the join for it",
		},
		"the source of a pool of the section": {
			pools: local(createdFrom(own), createdFrom(own)),
			change: func(c *model.Cluster) {
				c.Topology.Modules["cluster"] = withSection(t, `pools:
  - {name: data, driver: zfs, drives: [data]}
  - {name: incus, driver: zfs, in_local: [node-1, node-2, node-3], created_by: code}`).Modules["cluster"]
			},
			refused: "pool local has the source local/incus, which is where the topology puts pool incus on node-3. Give one of them another name",
		},
		"two pools refused": {
			pools: map[string]map[string]cluster.Pool{
				"local":  {"node-1": createdFrom(own), "node-2": unread},
				"images": {"node-1": unread, "node-2": unread},
			},
			refused: "pool images on node-1 wasn't read: no route, pool local on node-2 wasn't read: no route",
		},
		"the pools unread": {
			change: func(c *model.Cluster) {
				cluster.From(c).Pools, cluster.From(c).PoolsUnread = map[string]map[string]cluster.Pool{}, "no route"
			},
			refused: "the cluster's pools weren't read: no route",
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := toJoin(recorded(t, "clustered.json"), "node-3")

			for pool, on := range tc.pools {
				givePool(cluster.From(c), pool, tc.status, on)
			}

			if tc.change != nil {
				tc.change(c)
			}

			planOf := func(c *model.Cluster) *plan.Plan { return joinPlan(c, cluster.JoinArgs{Node: "node-3"}, tc.others...) }
			p := planOf(c)

			if tc.refused != "" {
				err := gateOf(t, p, outsideGate)(c)
				if err == nil || err.Error() != tc.refused {
					t.Fatalf("the gate %s: %v, want %q", outsideGate, err, tc.refused)
				}

				return
			}

			asked := slices.Contains(namesOf(p.Gates()), outsideGate)
			if asked != (len(tc.outside) > 0) {
				t.Fatalf("the plan has the gate %s: %t, want it exactly when the join answers for such a pool", outsideGate, asked)
			}

			requireHold(t, p.Gates(), c)

			got, want := sentMemberConfig(t, c, "node-3", planOf), slices.Concat([]api.ClusterMemberConfigKey{sourceKey("data", "data/incus")}, tc.modules, tc.outside)
			if !slices.Equal(got, want) {
				t.Fatalf("node-3 joins with the member config\n%+v\nwant\n%+v", got, want)
			}
		})
	}
}

func TestJoinGateOnTheSources(t *testing.T) {
	const (
		sourcesGate = "sources of the pools"
		differs     = "pool data has the source local/dta on node-2, and the topology gives it data/incus there"
	)

	// withNode2 is a cluster of node-1 and node-2 that node-3 is to join, with data on node-2 as pool has it.
	withNode2 := func(status model.MemberStatus, pool cluster.Pool) *model.Cluster {
		c := memberAs(toJoin(recorded(t, "clustered.json"), "node-3"), "node-2", status, true)
		cluster.From(c).Pools["data"]["node-2"] = pool

		return c
	}

	beside := withNode2(cluster.Online, createdFrom("data/incus"))
	beside.Members["node-9"], incusos.From(beside).Nodes["node-9"] = beside.Members["node-2"], incusos.From(beside).Nodes["node-2"]
	cluster.From(beside).Pools["data"]["node-9"] = createdFrom("local/data")

	unread := withNode2(cluster.Online, createdFrom("data/incus"))
	cluster.From(unread).Pools, cluster.From(unread).PoolsUnread = map[string]map[string]cluster.Pool{}, "no route"

	asRecorded := withNode2(cluster.Online, createdFrom("data/incus"))
	planned := gateOf(t, joinPlan(asRecorded, cluster.JoinArgs{Node: "node-3"}), sourcesGate)

	for name, tc := range map[string]struct {
		c    *model.Cluster
		want string // "" when the join goes on
	}{
		"the topology's source":                 {asRecorded, ""},
		"another source":                        {withNode2(cluster.Online, createdFrom("local/dta")), differs},
		"no source":                             {withNode2(cluster.Online, createdFrom("")), "pool data on node-2 has no source in the model"},
		"unread":                                {withNode2(cluster.Online, cluster.Pool{Unread: "no route"}), "pool data on node-2 wasn't read: no route"},
		"another source on an Offline member":   {withNode2(cluster.Offline, createdFrom("local/dta")), ""},
		"unread on an Offline member":           {withNode2(cluster.Offline, cluster.Pool{Unread: "no route"}), ""},
		"another source on an Evacuated member": {withNode2(cluster.Evacuated, createdFrom("local/dta")), ""},
		"a member that the topology lacks":      {beside, ""},
		"the pools unread":                      {unread, "the cluster's pools weren't read: no route"},
	} {
		t.Run(name, func(t *testing.T) {
			gates := joinPlan(tc.c, cluster.JoinArgs{Node: "node-3"}).Gates()

			for _, gate := range gates {
				want := ""
				// The gate on the pools outside the section is in a plan here only when the pools are unread, and says the same.
				if gate.Name == sourcesGate || gate.Name == outsideGate {
					want = tc.want
				}

				requireCheck(t, gate.Check(tc.c), want)
			}

			// A resume judges a newer model than the one that the plan is made from.
			requireCheck(t, planned(tc.c), tc.want)
		})
	}

	cluster.From(asRecorded).Pools["local"] = map[string]cluster.Pool{"node-1": createdFrom("local/incus"), "node-2": createdFrom("local/incus")}
	requireNames(t, "gates with a pool outside the section", namesOf(joinPlan(asRecorded, cluster.JoinArgs{Node: "node-3"}).Gates()),
		[]string{"topology", "the cluster is formed", "node node-3 can join", "release of node-3", sourcesGate, outsideGate, networksOfJoin, "drive node-3:data"})

	bootstrap := namesOf(bootstrapPlan(asRecorded, cluster.BootstrapArgs{}).Gates())
	if slices.Contains(bootstrap, sourcesGate) {
		t.Fatalf("the gates of a bootstrap are %q, want no %s", bootstrap, sourcesGate)
	}
}

func TestAResumedJoinAnswersFromTheModelItWasPlannedOn(t *testing.T) {
	withLocal := func(source string) *model.Cluster {
		c := toJoin(recorded(t, "clustered.json"), "node-3")
		cluster.From(c).Pools["local"] = map[string]cluster.Pool{"node-1": createdFrom(source), "node-2": createdFrom(source)}

		return c
	}

	// An earlier Virga recorded no sources, so the join has none to send, whatever is read now.
	gate := gateOf(t, joinPlan(withLocal(""), cluster.JoinArgs{Node: "node-3"}), outsideGate)
	requireFails(t, gate(withLocal("local/incus")), "the members that are Online have no source for it")
}

func TestBootstrapLeavesAPoolOutsideTheSection(t *testing.T) {
	c := toJoin(toJoin(recorded(t, "clustered.json"), "node-3"), "node-2")
	cluster.From(c).Pools["local"] = map[string]cluster.Pool{"node-1": createdFrom("local/incus")}

	planOf := func(c *model.Cluster) *plan.Plan { return bootstrapPlan(c, cluster.BootstrapArgs{}) }

	gates := namesOf(planOf(c).Gates())
	if slices.Contains(gates, outsideGate) {
		t.Fatalf("the gates of a bootstrap are %q, want no %s", gates, outsideGate)
	}

	got, want := sentMemberConfig(t, c, "node-2", planOf), []api.ClusterMemberConfigKey{sourceKey("data", "data/incus")}
	if !slices.Equal(got, want) {
		t.Fatalf("node-2 joins in a bootstrap with the member config\n%+v\nwant\n%+v", got, want)
	}
}

// networksOfJoin is the gate of a join on the networks of the cluster.
const networksOfJoin = "networks of the cluster"

// withNetworks is a cluster that node is to join. It has the pool local outside the section, and the section lists the network uplink, which is Created with the parent br0 on each member.
func withNetworks(t *testing.T, node string) *model.Cluster {
	t.Helper()

	c := toJoin(recorded(t, "clustered.json"), node)
	c.Topology.Modules["cluster"] = withSection(t, `pools:
  - {name: data, driver: zfs, drives: [data]}
networks:
  - {name: uplink, parent: br0}`).Modules["cluster"]

	s := cluster.From(c)
	s.Pools["local"] = map[string]cluster.Pool{}
	s.PhysicalNetworks, s.NetworkStatuses = []string{"uplink"}, map[string]string{"uplink": api.NetworkStatusCreated}
	s.PhysicalParents = map[string]map[string]string{"uplink": {}}

	for member := range c.Members {
		s.Pools["local"][member] = createdFrom("local/incus")
		s.PhysicalParents["uplink"][member] = "br0"
	}

	return c
}

func TestJoinAnswersForTheNetworks(t *testing.T) {
	c := withNetworks(t, "node-3")
	planOf := func(c *model.Cluster) *plan.Plan { return joinPlan(c, cluster.JoinArgs{Node: "node-3"}, configurer{}) }
	requireHold(t, planOf(c).Gates(), c)

	got, want := sentMemberConfig(t, c, "node-3", planOf), []api.ClusterMemberConfigKey{
		sourceKey("data", "data/incus"),
		sourceKey("remote", "remote/node-3"),
		sourceKey("local", "local/incus"),
		{Entity: "network", Name: "uplink", Key: "parent", Value: "br0"},
	}

	if !slices.Equal(got, want) {
		t.Fatalf("node-3 joins with the member config\n%+v\nwant\n%+v", got, want)
	}
}

func TestJoinNotesANetworkThatIsNotCreated(t *testing.T) {
	for _, status := range []string{api.NetworkStatusPending, api.NetworkStatusErrored} {
		c := withNetworks(t, "node-3")
		s := cluster.From(c)
		s.PhysicalNetworks, s.NetworkStatuses["dmz"] = []string{"dmz", "uplink"}, status

		p := joinPlan(c, cluster.JoinArgs{Node: "node-3"})
		requireHold(t, p.Gates(), c)
		requireNames(t, "notes with dmz "+status, p.Notes(), []string{
			"network dmz is " + status + " for the cluster, so node-3 doesn't get it. Somebody must define dmz on node-3 before the network is created",
		})
	}
}

func TestJoinHasTheNetworksGate(t *testing.T) {
	c := withNetworks(t, "node-3")
	gates := namesOf(joinPlan(c, cluster.JoinArgs{Node: "node-3"}).Gates())
	requireNames(t, "gates", gates, []string{
		"topology", "the cluster is formed", "node node-3 can join", "release of node-3", "sources of the pools", outsideGate, networksOfJoin, "drive node-3:data",
	})

	cluster.From(c).PhysicalParents["uplink"]["node-2"] = "bond0"
	requireError(t, gateOf(t, joinPlan(c, cluster.JoinArgs{Node: "node-3"}), networksOfJoin)(c),
		"network uplink has the parent bond0 on node-2, and the topology gives it br0. A parent that differs by node can't be described")
}

func TestJoinJudgesTheNetworksOfThePlansModel(t *testing.T) {
	gateOn := func(c *model.Cluster) model.Check {
		return gateOf(t, joinPlan(c, cluster.JoinArgs{Node: "node-3"}), networksOfJoin)
	}

	newer := withNetworks(t, "node-3")
	s := cluster.From(newer)
	s.PhysicalNetworks, s.NetworkStatuses["dmz"] = []string{"dmz", "uplink"}, api.NetworkStatusCreated

	requireCheck(t, gateOn(withNetworks(t, "node-3"))(newer), "")
	requireFails(t, gateOn(newer)(newer), "the cluster has the physical network dmz")
}

// withOwn is c with node held to certificate as its own.
func withOwn(c *model.Cluster, node, certificate string) *model.Cluster {
	n := c.Nodes[node]
	n.OwnCertificate = certificate
	c.Nodes[node] = n

	return c
}

func TestJoinNotesTheFingerprint(t *testing.T) {
	certificate := fake.NewNode(t).Certificate()

	fingerprint, err := incustls.CertFingerprintStr(certificate)
	if err != nil {
		t.Fatalf("CertFingerprintStr: %v", err)
	}

	c := withOwn(formed(realNodes(3), "node-1", "node-2"), "node-3", certificate)
	want := []string{"node-3 at node-3:8443 presents the certificate " + fingerprint + ", which nothing has verified"}

	requireNames(t, "a join's notes", joinPlan(c, cluster.JoinArgs{Node: "node-3"}).Notes(), want)
	requireNames(t, "the notes of a bootstrap that joins it", bootstrapPlan(c, cluster.BootstrapArgs{}).Notes(), want)
	requireNames(t, "the notes of a virtual join", joinPlan(formed(nodes(3), "node-1", "node-2"), cluster.JoinArgs{Node: "node-3"}).Notes(), nil)
}

func TestJoinPinsWhatThePlanSaw(t *testing.T) {
	for _, swapped := range []bool{false, true} {
		member, joining := fake.NewNode(t), fake.NewNode(t)

		s := server("node-1", true)
		s.Environment.Certificate = member.Certificate()
		member.Handle("/1.0", s)
		member.Operation("/1.0/cluster/members", token("node-3"))

		joining.Handle("/1.0", server("ubuntu", false))
		joining.Operation("/1.0/cluster", nil)
		joining.Handle("/os/1.0", map[string]any{})
		joining.HandleFunc("/os/1.0/system/storage/:create-volume", func(*http.Request) (int, any) { return http.StatusOK, nil })

		c := withOwn(at(at(formed(realNodes(3), "node-1"), "node-1", member), "node-3", joining), "node-3", joining.Certificate())
		p := joinPlan(c, cluster.JoinArgs{Node: "node-3"})

		if swapped {
			joining.Present(fake.NewNode(t))
		}

		target := envTarget(t, nil)
		target.Virtual, target.Insecure, target.ServerCertificate = false, false, member.Certificate()

		for _, name := range []string{"create volume data/incus on node-3", "join node-3"} {
			a, _ := action(target)

			err := stepOf(t, p, name).Do(t.Context(), a)
			_, unverified := errors.AsType[*tls.CertificateVerificationError](err)

			if swapped != unverified || !swapped && err != nil {
				t.Fatalf("%s with node-3 presenting another certificate than the plan's model has %t = %v, want the certificate refused then and nil otherwise", name, swapped, err)
			}
		}

		if swapped && len(joining.Requests())+len(posts(member)) != 0 {
			t.Fatalf("node-3 with another certificate saw %q and node-1 %q, want nothing sent and no token asked for", joining.Requests(), posts(member))
		}
	}
}

// unavailable makes node answer GET /1.0 as s, but refuse to pass it on to any of peers, as a member that doesn't reach them does.
func unavailable(node *fake.Node, s api.Server, peers ...string) {
	node.HandleFunc("/1.0", func(r *http.Request) (int, any) {
		peer := r.URL.Query().Get("target")
		if peer != "" && slices.Contains(peers, peer) {
			return http.StatusInternalServerError, "Target cluster member is unavailable"
		}

		return http.StatusOK, s
	})
}

// answerOS makes node answer for its IncusOS as an installed one that is ready, but for its storage.
func answerOS(node *fake.Node) {
	node.Handle("/os/1.0", map[string]any{"environment": map[string]any{"os_version": release, "system_is_ready": true}})
	node.Handle("/os/1.0/system/update", osapi.SystemUpdate{})
	node.Handle("/os/1.0/system/provider", osapi.SystemProvider{})
	node.Handle("/os/1.0/applications", []string{})
	node.Handle("/os/1.0/system/security", osapi.SystemSecurity{})
	node.Handle("/os/1.0/system/fallback-listener", osapi.SystemFallbackListener{})
}

// answerJoining makes joining answer as an installed node that joins the cluster of members with the first PUT /1.0/cluster, under their certificate from then on. Its node-2 is listed as status, and none passes a request to it unless that is Online.
func answerJoining(t *testing.T, joining *fake.Node, status model.MemberStatus, members ...*fake.Node) {
	t.Helper()

	var (
		mu      sync.Mutex
		joined  bool
		volumes []osapi.SystemStoragePoolVolume
		config  osapi.SystemStorageConfig
	)

	drive := incusos.DriveID(false, topology.Drive{ID: "ata-data"})

	storage := func(r *http.Request) (int, any) {
		mu.Lock()
		defer mu.Unlock()

		if r.Method == http.MethodPut {
			var put osapi.SystemStorage

			err := json.NewDecoder(r.Body).Decode(&put)
			if err != nil {
				return http.StatusBadRequest, err
			}

			config = put.Config

			return http.StatusOK, nil
		}

		s := osapi.SystemStorage{Config: osapi.SystemStorageConfig{Pools: slices.Clone(config.Pools)}, State: osapi.SystemStorageState{Drives: []osapi.SystemStorageDrive{{ID: drive}}}}
		for i := range s.Config.Pools {
			s.Config.Pools[i].Volumes, s.State.Drives[0].MemberPool = volumes, s.Config.Pools[i].Name
		}

		return http.StatusOK, s
	}

	answerOS(joining)
	listPools(joining)
	joining.HandleFunc("/os/1.0/system/storage", storage)
	joining.HandleFunc("/os/1.0/system/storage/:create-volume", func(*http.Request) (int, any) {
		mu.Lock()
		defer mu.Unlock()

		volumes = append(volumes, osapi.SystemStoragePoolVolume{Name: incusos.IncusVolume})

		return http.StatusOK, nil
	})

	joining.HandleFunc("/1.0", func(*http.Request) (int, any) {
		mu.Lock()
		defer mu.Unlock()

		return http.StatusOK, server("node-3", joined)
	})
	joining.Operation("/1.0/cluster", nil)
	joining.HandleFunc("/1.0/operations/cluster/wait", func(*http.Request) (int, any) {
		mu.Lock()
		defer mu.Unlock()

		joined = true

		joining.Present(members[0])

		return http.StatusOK, api.Operation{ID: "cluster", Status: api.Success.String(), StatusCode: api.Success}
	})

	for i, n := range members {
		s := server(fmt.Sprintf("node-%d", i+1), true)
		s.Environment.Certificate, s.Environment.CertificateFingerprint = n.Certificate(), "f1"
		s.Environment.StorageSupportedDrivers = []api.ServerStorageDriverInfo{{Name: "zfs"}}

		if status == cluster.Online {
			n.Handle("/1.0", s)
		} else {
			unavailable(n, s, "node-2")
		}

		answerOS(n)
		n.Handle("/os/1.0/system/storage", osapi.SystemStorage{})
		n.Handle("/1.0/certificates", []api.Certificate{})
		n.Handle("/1.0/instances", []api.Instance{})
		n.Handle("/1.0/networks", []api.Network{})
		listPools(n, api.StoragePool{Name: "data", Driver: "zfs", Status: api.StoragePoolStatusCreated, StoragePoolPut: api.StoragePoolPut{Config: map[string]string{"source": "data/incus"}}})

		// A POST asks for a join token.
		n.HandleFunc("/1.0/cluster/members", func(r *http.Request) (int, any) {
			if r.Method == http.MethodPost {
				return http.StatusAccepted, api.Operation{ID: "token", Class: api.OperationClassToken, StatusCode: api.Running, Metadata: token("node-3")}
			}

			mu.Lock()
			defer mu.Unlock()

			listed := []api.ClusterMember{}
			for j, m := range members {
				name, listedAs := fmt.Sprintf("node-%d", j+1), cluster.Online
				if name == "node-2" {
					listedAs = status
				}

				listed = append(listed, member(name, m, string(listedAs), "as listed"))
			}

			if joined {
				listed = append(listed, member("node-3", joining, "Online", "Fully operational"))
			}

			return http.StatusOK, listed
		})
	}
}

// joinRun runs a join, or resumes the operation of the id resume unless it is "". It calls confirm on what the run printed so far, and returns all it printed, the run's id and the join's error.
type joinRun func(resume string, confirm func(printed string)) (printed, id string, err error)

// joinHome is the join of joining, as node-3, to the real cluster home of members, each run with a target of its own under one state.
func joinHome(t *testing.T, joining *fake.Node, members ...*fake.Node) joinRun {
	t.Helper()

	top := realNodes(3).Topology
	for i, n := range append(slices.Clone(members), joining) {
		top.Nodes[i].Address = n.Addr()
	}

	cert, key := fake.ClientCertificate(t)
	state := t.TempDir()

	return func(resume string, confirm func(printed string)) (string, string, error) {
		target := &module.Target{Name: "home", Topology: top, ClientCertificate: cert, ClientKey: key, ServerCertificate: members[0].Certificate(), Keeper: engine.FileKeeper(state)}
		for _, n := range members {
			target.Entries = append(target.Entries, n.URL())
		}

		var out bytes.Buffer

		r, err := engine.Start(engine.Options{StateDir: state, Out: &out, Target: target, Modules: []module.Module{incusos.Module{}, cluster.Module{}}})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}

		joined := r.Operate(t.Context(), engine.Request{Name: "cluster.join", Resume: resume, Intent: cluster.Join.With(cluster.JoinArgs{Node: "node-3"}), Confirm: func(string) (bool, error) {
			confirm(out.String())

			return true, nil
		}})

		err = r.Close()
		if err != nil {
			t.Fatalf("Close: %v", err)
		}

		return out.String(), r.ID, joined
	}
}

func TestJoinOfARealNode(t *testing.T) {
	members, node := fake.NewCluster(t, 2), fake.NewNode(t)
	answerJoining(t, node, cluster.Online, members...)

	fingerprint, err := incustls.CertFingerprintStr(node.Certificate())
	if err != nil {
		t.Fatalf("CertFingerprintStr: %v", err)
	}

	join := joinHome(t, node, members...)

	note := fmt.Sprintf("note node-3 at %s presents the certificate %s, which nothing has verified\n", node.Addr(), fingerprint)

	printed, _, err := join("", func(printed string) {
		if !strings.Contains(printed, note) || len(node.Bodies("/1.0/cluster")) != 0 {
			t.Errorf("before the confirmation the run printed\n%s\nwant %q and node-3 not changed", printed, note)
		}
	})
	if err != nil || !strings.Contains(printed, "step join node-3: done\n") || len(node.Bodies("/1.0/cluster")) != 1 {
		t.Fatalf("the join = %v, having printed\n%s\nwant node-3 joined", err, printed)
	}

	again, _, err := join("", func(string) {})
	if err != nil || strings.Contains(again, "nothing has verified") || !strings.Contains(again, "step join node-3: done already\n") {
		t.Fatalf("a second join = %v, having printed\n%s\nwant node-3 a member like the others, and nothing noted of it", err, again)
	}
}

// besideOff is a join of node-3 to a cluster whose node-2 is listed as status and refuses connections, and the fakes of node-1 and node-3.
func besideOff(t *testing.T, status model.MemberStatus) (join joinRun, member, joining *fake.Node) {
	t.Helper()

	members, node := fake.NewCluster(t, 2), fake.NewNode(t)
	answerJoining(t, node, status, members...)
	members[1].Stop()

	return joinHome(t, node, members...), members[0], node
}

// requireJoinedBesideOff fails the test unless a join of besideOff ended as done and left node-2 out of its last wait.
func requireJoinedBesideOff(t *testing.T, err error, printed string, asked []string) {
	t.Helper()

	if err != nil || !strings.Contains(printed, "wait every member reaches the others: done\n") || !strings.HasSuffix(printed, ": done\n") {
		t.Fatalf("the join beside node-2 that is off = %v, having printed\n%s\nwant it done", err, printed)
	}

	if !slices.Contains(asked, "GET /1.0?target=node-3") || slices.Contains(asked, "GET /1.0?target=node-2") {
		t.Fatalf("node-1 saw %q, want it asked for node-3 and not for node-2", asked)
	}
}

func TestJoinBesideAMemberThatIsOffline(t *testing.T) {
	for _, status := range []model.MemberStatus{cluster.Offline, cluster.Evacuated} {
		t.Run(string(status), func(t *testing.T) {
			join, member, _ := besideOff(t, status)
			printed, _, err := join("", func(string) {})
			requireJoinedBesideOff(t, err, printed, member.Requests())
		})
	}

	join, member, node := besideOff(t, cluster.Offline)

	var tries atomic.Int32

	node.HandleFunc("/1.0/cluster", func(*http.Request) (int, any) {
		if tries.Add(1) == 1 {
			return http.StatusInternalServerError, "boom"
		}

		return http.StatusAccepted, api.Operation{ID: "cluster", Class: api.OperationClassTask, Status: api.Running.String(), StatusCode: api.Running}
	})

	printed, id, err := join("", func(string) {})
	if err == nil || !strings.Contains(err.Error(), "step join node-3: boom") {
		t.Fatalf("the join whose PUT /1.0/cluster fails = %v, having printed\n%s\nwant it to fail with boom", err, printed)
	}

	printed, _, err = join(id, func(string) {})
	requireJoinedBesideOff(t, err, printed, member.Requests())
}

func TestAResumedJoinDeletesThePoolThatTheFailedJoinLeft(t *testing.T) {
	members, node := fake.NewCluster(t, 2), fake.NewNode(t)
	answerJoining(t, node, cluster.Online, members...)

	var (
		tries atomic.Int32
		left  atomic.Bool // whether node has the pool data
	)

	node.HandleFunc("/1.0/storage-pools", func(*http.Request) (int, any) {
		if left.Load() {
			return http.StatusOK, []api.StoragePool{{Name: "data", Driver: "zfs"}}
		}

		return http.StatusOK, []api.StoragePool{}
	})
	node.HandleFunc("/1.0/storage-pools/data", func(r *http.Request) (int, any) {
		left.Store(r.Method != http.MethodDelete)

		return http.StatusOK, nil
	})
	node.HandleFunc("/1.0/cluster", func(*http.Request) (int, any) {
		if tries.Add(1) == 1 {
			left.Store(true)

			return http.StatusInternalServerError, "boom"
		}

		return http.StatusAccepted, api.Operation{ID: "cluster", Class: api.OperationClassTask, Status: api.Running.String(), StatusCode: api.Running}
	})

	join := joinHome(t, node, members...)

	printed, id, err := join("", func(string) {})
	if err == nil || !strings.Contains(err.Error(), "step join node-3: boom") || !strings.Contains(printed, "step "+clearsNode3+": done already") {
		t.Fatalf("the join whose PUT /1.0/cluster fails = %v, having printed\n%s\nwant it to fail with boom and nothing to clear", err, printed)
	}

	printed, _, err = join(id, func(string) {})
	if err != nil || !strings.Contains(printed, "deleted the pool data in node-3's own Incus") || left.Load() {
		t.Fatalf("the resume = %v, having printed\n%s\nwant node-3 joined and the pool data deleted", err, printed)
	}
}

func TestJoinSaysHowToGoOnWhenAMemberIsNotReached(t *testing.T) {
	const again = "the operation, or abandon it, which loses nothing since the join's work is done"

	cases := []struct {
		name  string
		off   []int  // the nodes that refuse connections since the plan was made
		apart []int  // two nodes that refuse to pass a request to each other
		down  string // the member that was Offline already when the join was planned
		want  string
	}{
		{name: "node-2 is off", off: []int{2}, want: "node-3 is a member already, and node-2 doesn't reach the others. Bring node-2 back and resume " + again},
		{name: "node-2 and node-4 are off", off: []int{2, 4}, want: "node-3 is a member already, and node-2 and node-4 don't reach every other member. Bring them back and resume " + again},
		{name: "node-1 and node-3 refuse each other", apart: []int{1, 3}, want: "node-3 is a member already, and node-1 and node-3 don't reach every other member. Bring them back and resume " + again},
		{name: "node-2, node-4 and node-5 are off", off: []int{2, 4, 5}, want: "node-3 is a member already, and node-2, node-4 and node-5 don't reach every other member. Bring them back and resume " + again},
		{name: "node-3 that was a member is off", off: []int{3}, down: "node-3", want: "node-3 is a member already, and node-3 doesn't reach the others. Bring node-3 back and resume " + again},
		{name: "no node answers", off: []int{1, 2, 3, 4, 5}, want: "node-3 is a member already. Once every member reaches the others, resume " + again},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var (
				fakes  = fake.NewCluster(t, 5)
				names  = make([]string, len(fakes))
				listed = make([]api.ClusterMember, len(fakes))
				c      = nodes(len(fakes))
			)

			for i, n := range fakes {
				names[i] = fmt.Sprintf("node-%d", i+1)
				listed[i] = member(names[i], n, "Online", "Fully operational")
				at(c, names[i], n)
			}

			formed(c, names...)

			if tc.down != "" {
				memberAs(c, tc.down, cluster.Offline, false)
			}

			entries := joinPlan(c, cluster.JoinArgs{Node: "node-3"}).Entries()
			last := entries[len(entries)-1].Wait

			for i, n := range fakes {
				unreached := slices.Clone(tc.off)
				if slices.Contains(tc.apart, i+1) {
					unreached = append(unreached, tc.apart...)
				}

				var peers []string
				for _, peer := range unreached {
					peers = append(peers, fmt.Sprintf("node-%d", peer))
				}

				unavailable(n, server(names[i], true), peers...)
				n.Handle("/1.0/cluster/members", listed)

				if slices.Contains(tc.off, i+1) {
					n.Stop()
				}
			}

			a, _ := action(envTarget(t, fakes))

			report := last.Probe(t.Context(), a)
			if report == nil {
				t.Fatalf("the wait %s holds, want it to report", last.Name)
			}

			got := last.OnFailure(report)
			if got != tc.want {
				t.Fatalf("after the report\n%v\nthe wait's failure says\n%s\nwant\n%s", report, got, tc.want)
			}
		})
	}
}

func TestPoolsCreatedOn(t *testing.T) {
	c := formed(nodes(3), "node-1")

	err := cluster.PoolsCreatedOn("node-1")(c)
	if err != nil {
		t.Fatalf("PoolsCreatedOn(node-1) with pool data created on it: %v", err)
	}

	for _, p := range []cluster.Pool{{Status: api.StoragePoolStatusPending}, {Unread: "connection refused"}} {
		cluster.From(c).Pools["data"]["node-1"] = p
		requireFails(t, cluster.PoolsCreatedOn("node-1")(c), "data", "node-1")
	}

	requireFails(t, cluster.PoolsCreatedOn("node-2")(formed(nodes(3), "node-1")), "data", "node-2")
}

func TestEnumerated(t *testing.T) {
	for want, names := range map[string][]string{
		"node-1":                    {"node-1"},
		"node-1 and node-2":         {"node-1", "node-2"},
		"node-1, node-2 and node-3": {"node-1", "node-2", "node-3"},
	} {
		if cluster.Enumerated(names) != want {
			t.Errorf("Enumerated(%q) = %q, want %q", names, cluster.Enumerated(names), want)
		}
	}
}
