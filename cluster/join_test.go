package cluster_test

import (
	"bytes"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	osapi "github.com/lxc/incus-os/incus-osd/api"
	"github.com/lxc/incus/v7/shared/api"
	incustls "github.com/lxc/incus/v7/shared/tls"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/runtime"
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

// answerJoining makes joining answer as an installed node that joins the cluster of members with the first PUT /1.0/cluster, under their certificate from then on.
func answerJoining(t *testing.T, joining *fake.Node, members ...*fake.Node) {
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

	joining.Handle("/os/1.0", map[string]any{"environment": map[string]any{"os_version": release, "system_is_ready": true}})
	joining.Handle("/os/1.0/system/update", osapi.SystemUpdate{})
	joining.Handle("/os/1.0/system/provider", osapi.SystemProvider{})
	joining.Handle("/os/1.0/applications", []string{})
	joining.Handle("/os/1.0/system/security", osapi.SystemSecurity{})
	joining.Handle("/os/1.0/system/fallback-listener", osapi.SystemFallbackListener{})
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

		n.Handle("/1.0", s)
		n.Handle("/1.0/certificates", []api.Certificate{})
		n.Handle("/1.0/instances", []api.Instance{})
		listPools(n, api.StoragePool{Name: "data", Driver: "zfs", Status: api.StoragePoolStatusCreated})

		// A POST asks for a join token.
		n.HandleFunc("/1.0/cluster/members", func(r *http.Request) (int, any) {
			if r.Method == http.MethodPost {
				return http.StatusAccepted, api.Operation{ID: "token", Class: api.OperationClassToken, StatusCode: api.Running, Metadata: token("node-3")}
			}

			mu.Lock()
			defer mu.Unlock()

			listed := []api.ClusterMember{}
			for j, m := range members {
				listed = append(listed, member(fmt.Sprintf("node-%d", j+1), m, "Online", "Fully operational"))
			}

			if joined {
				listed = append(listed, member("node-3", joining, "Online", "Fully operational"))
			}

			return http.StatusOK, listed
		})
	}
}

func TestJoinOfARealNode(t *testing.T) {
	members, joining := fake.NewCluster(t, 2), fake.NewNode(t)
	answerJoining(t, joining, members...)

	fingerprint, err := incustls.CertFingerprintStr(joining.Certificate())
	if err != nil {
		t.Fatalf("CertFingerprintStr: %v", err)
	}

	top := realNodes(3).Topology
	for i, n := range append(slices.Clone(members), joining) {
		top.Nodes[i].Address = n.Addr()
	}

	cert, key := fake.ClientCertificate(t)
	state := t.TempDir()

	join := func(confirm func(printed string)) string {
		target := &module.Target{Name: "home", Topology: top, ClientCertificate: cert, ClientKey: key, ServerCertificate: members[0].Certificate(), Keeper: runtime.FileKeeper(state)}
		for _, n := range members {
			target.Entries = append(target.Entries, n.URL())
		}

		var out bytes.Buffer

		r, err := runtime.Start(runtime.Options{StateDir: state, Out: &out, Target: target, Modules: []module.Module{incusos.Module{}, cluster.Module{}}})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}

		err = r.Operate(t.Context(), runtime.Request{Name: "cluster.join", Intent: cluster.Join.With(cluster.JoinArgs{Node: "node-3"}), Confirm: func(string) (bool, error) {
			confirm(out.String())

			return true, nil
		}})
		if err != nil {
			t.Fatalf("Operate: %v, having printed\n%s", err, out.String())
		}

		err = r.Close()
		if err != nil {
			t.Fatalf("Close: %v", err)
		}

		return out.String()
	}

	note := fmt.Sprintf("note node-3 at %s presents the certificate %s, which nothing has verified\n", joining.Addr(), fingerprint)

	printed := join(func(printed string) {
		if !strings.Contains(printed, note) || len(joining.Bodies("/1.0/cluster")) != 0 {
			t.Errorf("before the confirmation the run printed\n%s\nwant %q and node-3 not changed", printed, note)
		}
	})
	if !strings.Contains(printed, "step join node-3: done\n") || len(joining.Bodies("/1.0/cluster")) != 1 {
		t.Fatalf("the join printed\n%s\nwant node-3 joined", printed)
	}

	again := join(func(string) {})
	if strings.Contains(again, "nothing has verified") || !strings.Contains(again, "step join node-3: done already\n") {
		t.Fatalf("a second join printed\n%s\nwant node-3 a member like the others, and nothing noted of it", again)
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
