package cluster_test

import (
	"encoding/base64"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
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

	requireNames(t, "gates", namesOf(p.Gates()), []string{"topology", "the cluster is formed", "node node-3 can join", "release of node-3", "drive node-3:data"})
	requireNames(t, "entries", entryNames(p), joining("node-3"))
	requireNames(t, "postconditions", namesOf(p.Posts()), []string{"node-3 is an online member", "every pool is created on node-3"})
	requireHold(t, p.Gates(), c)

	err := p.Validate()
	if err != nil {
		t.Fatalf("Validate: %v", err)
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
	done := stepOf(t, joinPlan(formed(nodes(3), "node-1", "node-2"), cluster.JoinArgs{Node: "node-3"}), "clear node-3's certificate").Done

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
		c := at(formed(nodes(3), "node-1"), "node-1", node)
		a, got := action(envTarget(t, []*fake.Node{node}))

		err := stepOf(t, joinPlan(c, cluster.JoinArgs{Node: "node-3"}), "clear node-3's certificate").Do(t.Context(), a)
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

// joinFakes are the fakes of node-1, a member, and node-3, whose PUT /1.0/cluster answer sets, with the step that joins node-3 in a plan others take part in.
func joinFakes(t *testing.T, answer func(n *fake.Node), others ...module.Module) (*fake.Node, *fake.Node, *plan.Step, *plan.Action) {
	t.Helper()

	node1, node3 := fake.NewNode(t), fake.NewNode(t)

	s := server("node-1", true)
	s.Environment.Certificate = node1.Certificate()
	node1.Handle("/1.0", s)
	node1.Operation("/1.0/cluster/members", token("node-3"))

	node3.Handle("/1.0", server("node-3", false))
	answer(node3)

	c := at(at(formed(nodes(3), "node-1"), "node-1", node1), "node-3", node3)
	a, _ := action(envTarget(t, []*fake.Node{node1, node3}))

	return node1, node3, stepOf(t, joinPlan(c, cluster.JoinArgs{Node: "node-3"}, others...), "join node-3"), a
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
