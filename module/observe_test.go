package module_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"
	incustls "github.com/lxc/incus/v7/shared/tls"

	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/topology"
)

const membersRequest = "GET /1.0/cluster/members?recursion=1"

// server is what a node answers on GET /1.0.
func server(name string, clustered bool, address string) api.Server {
	s := api.Server{}
	s.APIExtensions = []string{"clustering"}
	s.Auth = "trusted"
	s.Config = api.ConfigMap{
		"cluster.https_address":                 address,
		"network.ovn.client_key":                "PRIVATE",
		"storage.linstor.controller_connection": "10.0.0.9",
	}

	s.Environment.ServerClustered = clustered
	s.Environment.ServerName = name
	s.Environment.ServerVersion = "7.8"

	return s
}

// member is a cluster member as GET /1.0/cluster/members lists it.
func member(name string, node *fake.Node, status string, message string, roles ...string) api.ClusterMember {
	m := api.ClusterMember{ServerName: name, URL: node.URL(), Status: status, Message: message, Architecture: "x86_64"}
	m.Roles = roles
	m.FailureDomain = "default"
	m.Groups = []string{"default"}

	return m
}

// newCluster is three fakes that answer as the members of one cluster, node-3 offline.
func newCluster(t *testing.T) []*fake.Node {
	t.Helper()

	nodes := fake.NewCluster(t, 3)
	members := []api.ClusterMember{
		member("node-1", nodes[0], "Online", "Fully operational", "database-leader"),
		member("node-2", nodes[1], "Online", "Fully operational", "database"),
		member("node-3", nodes[2], "Offline", "no heartbeat"),
	}

	for i, n := range nodes {
		s := server(fmt.Sprintf("node-%d", i+1), true, n.Addr())
		s.Environment.CertificateFingerprint = fingerprint(t, n.Certificate())

		n.Handle("/1.0", s)
		n.Handle("/1.0/cluster/members", members)
	}

	return nodes
}

// fingerprint is the hex SHA-256 of a PEM certificate.
func fingerprint(t *testing.T, certificate string) string {
	t.Helper()

	f, err := incustls.CertFingerprintStr(certificate)
	if err != nil {
		t.Fatalf("CertFingerprintStr: %v", err)
	}

	return f
}

// envTarget is an environment target whose nodes are the fakes, node-1 first.
func envTarget(t *testing.T, nodes []*fake.Node) *module.Target {
	t.Helper()

	cert, key := fake.ClientCertificate(t)
	addresses := map[string]string{}

	for i, n := range nodes {
		addresses[fmt.Sprintf("node-%d", i+1)] = n.Addr()
	}

	return &module.Target{
		Name:              "test",
		Virtual:           true,
		Topology:          topology.Reference(),
		Addresses:         addresses,
		ClientCertificate: cert,
		ClientKey:         key,
		Insecure:          true,
	}
}

// realTarget is a real cluster's target behind the remote home, pinned to the fakes' shared certificate.
func realTarget(t *testing.T, nodes ...*fake.Node) *module.Target {
	t.Helper()

	cert, key := fake.ClientCertificate(t)
	target := &module.Target{Name: "home", ClientCertificate: cert, ClientKey: key, ServerCertificate: nodes[0].Certificate()}

	for _, n := range nodes {
		target.Entries = append(target.Entries, n.URL())
	}

	return target
}

func nodeNames(c *model.Cluster) []string {
	return slices.Sorted(maps.Keys(c.Nodes))
}

func TestObserveRunsInOrder(t *testing.T) {
	nodes := fake.NewCluster(t, 3)
	for _, n := range nodes {
		n.Stop()
	}

	var ran []string

	a := testModule{name: "a", observe: func(*model.Cluster, json.RawMessage) (any, error) {
		ran = append(ran, "a")

		return "A", nil
	}}

	b := testModule{name: "b", reads: []string{"a"}, observe: func(c *model.Cluster, _ json.RawMessage) (any, error) {
		ran = append(ran, "b")

		return "b saw " + fmt.Sprint(c.Part("a")), nil
	}}

	target := envTarget(t, nodes)

	c, err := module.Observe(t.Context(), target, []module.Module{b, a})
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	if !slices.Equal(ran, []string{"a", "b"}) || c.Part("a") != "A" || c.Part("b") != "b saw A" {
		t.Fatalf("the observers ran %v and left a %v, b %v, want a then b, A and b saw A", ran, c.Part("a"), c.Part("b"))
	}

	if !slices.Equal(nodeNames(c), []string{"node-1", "node-2", "node-3"}) || c.Server != nil || len(c.Members) != 0 || c.Topology != target.Topology {
		t.Fatalf("the core is nodes %v, server %v, members %v, want the topology's three nodes and nothing else", nodeNames(c), c.Server, c.Members)
	}

	failing := testModule{name: "broken", observe: func(*model.Cluster, json.RawMessage) (any, error) {
		return nil, errors.New("no answer")
	}}

	_, err = module.Observe(t.Context(), target, []module.Module{failing})
	if err == nil || !strings.Contains(err.Error(), "broken") || !strings.Contains(err.Error(), "no answer") {
		t.Fatalf("Observe() = %v, want an error naming the module broken and its reason", err)
	}
}

func TestObserveLeavesOutAModuleWithoutAPart(t *testing.T) {
	a := testModule{name: "a", observe: func(*model.Cluster, json.RawMessage) (any, error) { return "A", nil }}

	c, err := module.Observe(t.Context(), envTarget(t, newCluster(t)), []module.Module{plain("plain"), a})
	if err != nil || c.HasPart("plain") || !c.HasPart("a") {
		t.Fatalf("Observe() = %+v, %v, want a's part and none of plain", c, err)
	}

	data, err := json.Marshal(c)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}

	doc := map[string]json.RawMessage{}

	err = json.Unmarshal(data, &doc)
	if err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}

	keys := slices.Sorted(maps.Keys(doc))
	if !slices.Equal(keys, []string{"a", "core"}) {
		t.Fatalf("the model's keys are %v, want [a core] without plain", keys)
	}
}

// keeper is a module.Keeper that holds docs, or fails with err, and notes the clusters it was asked for.
type keeper struct {
	docs  map[string]json.RawMessage
	err   error
	asked []string
}

func (k *keeper) Load(_ context.Context, cluster string) (map[string]json.RawMessage, error) {
	k.asked = append(k.asked, cluster)

	return k.docs, k.err
}

func (k *keeper) Save(context.Context, string, string, json.RawMessage) error {
	return errors.New("the test keeper saves nothing")
}

func TestObserveHandsWhatWasKept(t *testing.T) {
	nodes := newCluster(t)

	got := map[string]json.RawMessage{}
	keeps := func(name string) module.Module {
		return testModule{name: name, observe: func(_ *model.Cluster, kept json.RawMessage) (any, error) {
			got[name] = kept

			return nil, nil
		}}
	}

	modules := []module.Module{keeps("m"), keeps("other")}
	target := realTarget(t, nodes[0])
	k := &keeper{docs: map[string]json.RawMessage{"m": json.RawMessage(`{"n":1}`)}}
	target.Keeper = k

	c, err := module.Observe(t.Context(), target, modules)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	cluster := fingerprint(t, nodes[0].Certificate())
	if string(got["m"]) != `{"n":1}` || got["other"] != nil || !slices.Equal(k.asked, []string{cluster}) || target.Identity(c) != cluster {
		t.Fatalf("m got %s, other %s, the keeper was asked for %v, want {\"n\":1}, nothing and the cluster %s once", got["m"], got["other"], k.asked, cluster)
	}

	target.Keeper = &keeper{err: errors.New("unreadable")}

	_, err = module.Observe(t.Context(), target, modules)
	if err == nil || !strings.Contains(err.Error(), "what the modules kept") || !strings.Contains(err.Error(), "unreadable") {
		t.Fatalf("Observe() with a failing keeper = %v, want an error about what the modules kept", err)
	}

	target.Keeper = nil
	got = map[string]json.RawMessage{"m": json.RawMessage(`{}`), "other": json.RawMessage(`{}`)}

	_, err = module.Observe(t.Context(), target, modules)
	if err != nil || got["m"] != nil || got["other"] != nil {
		t.Fatalf("Observe() without a keeper = %v and handed m %s, other %s, want nothing to either", err, got["m"], got["other"])
	}
}

func TestIdentity(t *testing.T) {
	formed := model.New()
	formed.Server = &model.Server{Fingerprint: "f00d"}

	cases := []struct {
		target module.Target
		c      *model.Cluster
		want   string
	}{
		{module.Target{Name: "lab", ID: "env:lab:1a2b"}, formed, "env:lab:1a2b"},
		{module.Target{Name: "lab", ID: "env:lab:1a2b"}, model.New(), "env:lab:1a2b"},
		{module.Target{Name: "home"}, formed, "f00d"},
		{module.Target{Name: "home"}, model.New(), "remote:home"},
		{module.Target{Name: "home", Earlier: formed}, model.New(), "remote:home"},
	}

	for _, tc := range cases {
		got := tc.target.Identity(tc.c)
		if got != tc.want {
			t.Errorf("Identity() of %s with server %v = %q, want %q", tc.target.Name, tc.c.Server, got, tc.want)
		}
	}
}

func TestCoreObserverReadsACluster(t *testing.T) {
	nodes := newCluster(t)
	nodes[2].Stop()

	target := envTarget(t, nodes)

	c, err := module.Observe(t.Context(), target, nil)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	if c.Server == nil || c.Server.Version != "7.8" || c.Server.Config["storage.linstor.controller_connection"] != "10.0.0.9" {
		t.Fatalf("Server = %+v, want version 7.8 and the controller connection", c.Server)
	}

	answered := slices.ContainsFunc(nodes, func(n *fake.Node) bool { return c.Server.Address == n.Addr() })
	if !answered || c.Server.Fingerprint != fingerprint(t, nodes[0].Certificate()) {
		t.Fatalf("Server answered at %s with fingerprint %s, want a member's address with the cluster's certificate's", c.Server.Address, c.Server.Fingerprint)
	}

	_, ok := c.Server.Config["network.ovn.client_key"]
	if ok {
		t.Fatalf("Server.Config = %v, want no client key", c.Server.Config)
	}

	offline := c.Members["node-3"]
	if offline.Status != model.Offline || offline.Message != "no heartbeat" {
		t.Fatalf("Members[node-3] = %+v, want Offline with the message no heartbeat", offline)
	}

	leader := c.Members["node-1"]
	if leader.Address != nodes[0].Addr() || !slices.Equal(leader.Roles, []string{"database-leader"}) || leader.Architecture != "x86_64" ||
		leader.FailureDomain != "default" || !slices.Equal(leader.Groups, []string{"default"}) || leader.Status != model.Online {
		t.Fatalf("Members[node-1] = %+v, want the member at %s", leader, nodes[0].Addr())
	}

	data, err := json.Marshal(c)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}

	if strings.Contains(string(data), "PRIVATE") {
		t.Fatalf("the model holds the client key:\n%s", data)
	}

	srv, err := target.Cluster(t.Context(), c)
	if err != nil {
		t.Fatalf("Cluster: %v", err)
	}

	info, err := srv.GetConnectionInfo()
	if err != nil || info.URL != "https://"+c.Server.Address {
		t.Fatalf("Cluster() reached %+v, %v, want the member that answered the core at %s", info, err, c.Server.Address)
	}
}

func TestCoreObserverSkipsADeadNode(t *testing.T) {
	nodes := newCluster(t)
	nodes[0].Stop()

	start := time.Now()

	c, err := module.Observe(t.Context(), envTarget(t, nodes), nil)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	if time.Since(start) > 10*time.Second || len(c.Members) != 3 || !askedForMembers(nodes[1:]...) {
		t.Fatalf("Observe took %s and read members %v, want the three members from node-2 or node-3 within 10 s", time.Since(start), c.Members)
	}

	shorten(t, 200*time.Millisecond)

	target := envTarget(t, nodes)
	target.Addresses["node-1"] = fake.Stalled(t)
	start = time.Now()

	c, err = module.Observe(t.Context(), target, nil)
	if err != nil || time.Since(start) > 2*time.Second || len(c.Members) != 3 {
		t.Fatalf("with node-1 stalled Observe took %s and read members %v, %v, want the three members within 2 s", time.Since(start), c.Members, err)
	}
}

// askedForMembers reports whether any of nodes was asked for the members.
func askedForMembers(nodes ...*fake.Node) bool {
	return slices.ContainsFunc(nodes, func(n *fake.Node) bool { return slices.Contains(n.Requests(), membersRequest) })
}

// shorten sets the timeouts to d for the rest of the test.
func shorten(t *testing.T, d time.Duration) {
	t.Helper()

	dial, request := module.DialTimeout, module.RequestTimeout
	module.DialTimeout, module.RequestTimeout = d, d

	t.Cleanup(func() {
		module.DialTimeout, module.RequestTimeout = dial, request
	})
}

func TestCoreObserverUnclustered(t *testing.T) {
	nodes := fake.NewCluster(t, 3)
	for i, n := range nodes {
		n.Handle("/1.0", server(fmt.Sprintf("node-%d", i+1), false, ""))
	}

	target := envTarget(t, nodes)

	c, err := module.Observe(t.Context(), target, nil)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	if c.Server != nil || len(c.Members) != 0 || !slices.Equal(nodeNames(c), []string{"node-1", "node-2", "node-3"}) {
		t.Fatalf("the core is nodes %v, server %v, members %v, want three nodes and nothing else", nodeNames(c), c.Server, c.Members)
	}

	_, err = target.Cluster(t.Context(), c)
	if !errors.Is(err, model.ErrNoCluster) {
		t.Fatalf("Cluster() = %v, want model.ErrNoCluster", err)
	}
}

func TestCoreObserverRealCluster(t *testing.T) {
	nodes := newCluster(t)
	solo := fake.NewNode(t)

	c, err := module.Observe(t.Context(), realTarget(t, nodes[0]), nil)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	want := map[string]model.Node{}
	for i, n := range nodes {
		want[fmt.Sprintf("node-%d", i+1)] = model.Node{Address: n.Addr()}
	}

	if !reflect.DeepEqual(c.Nodes, want) || c.Topology != nil || len(c.Members) != 3 {
		t.Fatalf("the core is nodes %v, topology %v, members %v, want the three members at %v", c.Nodes, c.Topology, c.Members, want)
	}

	nodes[0].Stop()

	again, err := module.Observe(t.Context(), realTarget(t, nodes...), nil)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	if !reflect.DeepEqual(again.Nodes, c.Nodes) || !reflect.DeepEqual(again.Members, c.Members) || !askedForMembers(nodes[1:]...) {
		t.Fatalf("with node-1 stopped the nodes are %v and the members %v, want the same model read from node-2 or node-3", again.Nodes, again.Members)
	}

	nodes[1].Stop()
	nodes[2].Stop()

	_, err = module.Observe(t.Context(), realTarget(t, nodes...), nil)
	if err == nil || !strings.Contains(err.Error(), "home") {
		t.Fatalf("Observe() = %v, want an error naming the remote home", err)
	}

	untrusted := api.Server{}
	untrusted.Auth = "untrusted"
	solo.Handle("/1.0", untrusted)

	_, err = module.Observe(t.Context(), realTarget(t, solo), nil)
	if err == nil || !strings.Contains(err.Error(), "home") || !strings.Contains(err.Error(), "trust") {
		t.Fatalf("Observe() = %v, want an error naming the remote home and its trust", err)
	}

	solo.Handle("/1.0", server("solo", false, ""))

	c, err = module.Observe(t.Context(), realTarget(t, solo), nil)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	if !reflect.DeepEqual(c.Nodes, map[string]model.Node{"solo": {Address: solo.Addr()}}) || c.Server != nil || len(c.Members) != 0 {
		t.Fatalf("the core is nodes %v, server %v, members %v, want the one node solo at %s", c.Nodes, c.Server, c.Members, solo.Addr())
	}
}

// formed is n fakes that answer as the online members of one cluster, node-1 its leader.
func formed(t *testing.T, n int) []*fake.Node {
	t.Helper()

	nodes := fake.NewCluster(t, n)
	members := make([]api.ClusterMember, n)

	for i, node := range nodes {
		members[i] = member(fmt.Sprintf("node-%d", i+1), node, "Online", "Fully operational", "database")
	}

	members[0].Roles = []string{"database-leader"}

	for i, node := range nodes {
		s := server(fmt.Sprintf("node-%d", i+1), true, node.Addr())
		s.Environment.CertificateFingerprint = fingerprint(t, node.Certificate())

		node.Handle("/1.0", s)
		node.Handle("/1.0/cluster/members", members)
	}

	return nodes
}

func TestObserveARealClusterWithATopology(t *testing.T) {
	nodes := formed(t, 3)

	down := fake.NewNode(t)
	down.Stop()

	target := realTarget(t, nodes...)
	target.Topology = &topology.Topology{Name: "home", Nodes: []topology.Node{
		{Name: "node-1", Address: "10.0.0.11"}, // another cluster's machine of the same name
		{Name: "node-2", Address: nodes[1].Addr()},
		{Name: "node-3", Address: nodes[2].Addr()},
		{Name: "node-4", Address: down.Addr()},
	}}

	c, err := module.Observe(t.Context(), target, nil)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	want := map[string]model.Node{"node-4": {Address: down.Addr()}}
	for i, n := range nodes {
		want[fmt.Sprintf("node-%d", i+1)] = model.Node{Address: n.Addr()}
	}

	if c.Topology != target.Topology || !reflect.DeepEqual(c.Nodes, want) || len(c.Members) != 3 {
		t.Fatalf("the core is topology %v, nodes %v, members %v, want the target's topology, the four nodes %v, the members at their own addresses, and three members", c.Topology, c.Nodes, c.Members, want)
	}
}

// reached is whether GET /1.0 of each node of c is answered, held to what c has the node held to.
func reached(t *testing.T, target *module.Target, c *model.Cluster) map[string]bool {
	t.Helper()

	answered := map[string]bool{}

	for name, node := range c.Nodes {
		to, url := target.To(c, name), "https://"+node.Address

		byIncus, byHTTP := getServer(t.Context(), to, url), get(to, url+"/1.0")
		if (byIncus == nil) != (byHTTP == nil) {
			t.Fatalf("%s: Incus() = %v and HTTPClient() = %v, want both held to one certificate", name, byIncus, byHTTP)
		}

		answered[name] = byIncus == nil
	}

	return answered
}

func TestObserveARealNodeThatIsNoMember(t *testing.T) {
	members, joining, impostor := fake.NewCluster(t, 1), fake.NewNode(t), fake.NewNode(t)

	s := server("node-1", true, members[0].Addr())
	s.Environment.CertificateFingerprint = fingerprint(t, members[0].Certificate())
	members[0].Handle("/1.0", s)
	members[0].Handle("/1.0/cluster/members", []api.ClusterMember{
		member("node-1", members[0], "Online", "Fully operational"),
		member("node-2", impostor, "Online", "Fully operational"),
	})
	impostor.Handle("/1.0", server("node-2", true, ""))
	joining.Handle("/1.0", server("ubuntu", false, ""))

	// The remote keeps the address of a node that was removed and comes back.
	target := realTarget(t, members[0], joining)
	target.Topology = &topology.Topology{Name: "home", Nodes: []topology.Node{
		{Name: "node-1", Address: members[0].Addr()},
		{Name: "node-2", Address: impostor.Addr()},
		{Name: "node-3", Address: joining.Addr()},
		{Name: "node-4", Address: impostor.Addr()}, // a member's address under another name
	}}

	observe := func(t *testing.T) *model.Cluster {
		t.Helper()

		c, err := module.Observe(t.Context(), target, nil)
		if err != nil {
			t.Fatalf("Observe: %v", err)
		}

		return c
	}

	c := observe(t)

	presented := map[string]string{}
	for name, node := range c.Nodes {
		presented[name] = node.OwnCertificate
	}

	if presented["node-3"] != joining.Certificate() || presented["node-1"]+presented["node-2"]+presented["node-4"] != "" {
		t.Fatalf("the nodes presented %v, want node-3's own certificate and none of a node at a member's address", presented)
	}

	want := map[string]bool{"node-1": true, "node-2": false, "node-3": true, "node-4": false}
	got := reached(t, target, c)

	if !maps.Equal(got, want) || len(impostor.Requests()) != 0 {
		t.Fatalf("the nodes that answer are %v and the impostor saw %q, want %v and nothing sent to a member that presents another certificate than the cluster's", got, impostor.Requests(), want)
	}

	target.Pin(c)
	seen := len(joining.Requests())
	joining.Present(impostor)

	c = observe(t)
	if c.Nodes["node-3"].OwnCertificate != presented["node-3"] || reached(t, target, c)["node-3"] || len(joining.Requests()) != seen {
		t.Fatalf("once pinned, node-3 with another certificate is held to\n%s\nand saw %q, want the pinned one and no request", c.Nodes["node-3"].OwnCertificate, joining.Requests()[seen:])
	}

	target.Pins = map[string]string{}

	c = observe(t)
	if c.Nodes["node-3"].OwnCertificate != "" || len(joining.Requests()) != seen {
		t.Fatalf("a plan that pinned nothing has node-3 presenting\n%s\nand it saw %q, want it not read", c.Nodes["node-3"].OwnCertificate, joining.Requests()[seen:])
	}

	env := envTarget(t, []*fake.Node{members[0], impostor, joining})

	c, err := module.Observe(t.Context(), env, nil)
	if err != nil || c.Nodes["node-3"] != (model.Node{Address: joining.Addr()}) {
		t.Fatalf("Observe() of an environment = %v with node-3 %+v, want its address alone", err, c.Nodes["node-3"])
	}
}

func TestObserveDoesntWaitOnACandidateThatHangs(t *testing.T) {
	shorten(t, 10*time.Second)

	nodes := formed(t, 2)

	remote := realTarget(t, nodes[0])
	remote.Entries = append([]string{"https://" + fake.Stalled(t)}, remote.Entries...)

	env := envTarget(t, nodes)
	env.Addresses["node-1"] = fake.Stalled(t)

	cases := []struct {
		name   string
		target *module.Target
		member string
		node   *fake.Node
	}{
		{"a real cluster", remote, "node-1", nodes[0]},
		{"an environment", env, "node-2", nodes[1]},
	}

	for _, tc := range cases {
		start := time.Now()

		c, err := module.Observe(t.Context(), tc.target, nil)
		took := time.Since(start)

		if err != nil {
			t.Fatalf("%s: Observe: %v", tc.name, err)
		}

		_, ok := c.Members[tc.member]
		if took > 2*time.Second || c.Server == nil || c.Server.Address != tc.node.Addr() || !ok {
			t.Fatalf("%s: with the first candidate stalled Observe took %s, the server is %+v and the members %v, want %s at %s within 2 s", tc.name, took, c.Server, c.Members, tc.member, tc.node.Addr())
		}
	}
}

func TestObserveFromAnyMember(t *testing.T) {
	nodes := formed(t, 3)

	c, err := module.Observe(t.Context(), realTarget(t, nodes...), nil)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	answered := slices.ContainsFunc(nodes, func(n *fake.Node) bool { return c.Server != nil && c.Server.Address == n.Addr() })
	if !answered || !slices.Equal(slices.Sorted(maps.Keys(c.Members)), []string{"node-1", "node-2", "node-3"}) {
		t.Fatalf("the server is %+v and the members %v, want one of the three members and all three", c.Server, c.Members)
	}
}

func TestObserveStandaloneByOrder(t *testing.T) {
	nodes := fake.NewCluster(t, 2)

	// The first entry answers last.
	nodes[0].HandleFunc("/1.0", func(*http.Request) (int, any) {
		time.Sleep(100 * time.Millisecond)

		return http.StatusOK, server("first", false, "")
	})
	nodes[1].Handle("/1.0", server("second", false, ""))

	c, err := module.Observe(t.Context(), realTarget(t, nodes...), nil)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	want := map[string]model.Node{"first": {Address: nodes[0].Addr()}}
	if !reflect.DeepEqual(c.Nodes, want) || c.Server != nil {
		t.Fatalf("the core is nodes %v and server %v, want the one node first at %s", c.Nodes, c.Server, nodes[0].Addr())
	}
}

func TestObserveARealClusterThatWentDown(t *testing.T) {
	nodes := formed(t, 2)
	target := realTarget(t, nodes...)

	c, err := module.Observe(t.Context(), target, nil)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	if c.Server == nil || len(c.Members) != 2 || len(c.Nodes) != 2 {
		t.Fatalf("the core is server %v, members %v and nodes %v, want the two members", c.Server, c.Members, c.Nodes)
	}

	target.Earlier = c

	for _, n := range nodes {
		n.Stop()
	}

	// One refuses the connection and one accepts it and never answers.
	shorten(t, 200*time.Millisecond)
	target.Entries = append(target.Entries[:1], "https://"+fake.Stalled(t))

	down, err := module.Observe(t.Context(), target, nil)
	if err != nil {
		t.Fatalf("with no answer from either Observe() = %v, want the earlier model's nodes", err)
	}

	if down.Server != nil || down.MembersUnread != "" || len(down.Members) != 0 || !reflect.DeepEqual(down.Nodes, c.Nodes) {
		t.Fatalf("with no answer from either the core is server %v, members %v unread for %q and nodes %v, want no server, no members, no reason and the nodes %v", down.Server, down.Members, down.MembersUnread, down.Nodes, c.Nodes)
	}

	if !target.FromEarlier(down) || target.FromEarlier(c) || target.Identity(down) != c.Server.Fingerprint {
		t.Fatalf("FromEarlier() of the core is %t and of the earlier %t, and Identity() is %q, want true, false and the earlier fingerprint %s", target.FromEarlier(down), target.FromEarlier(c), target.Identity(down), c.Server.Fingerprint)
	}

	// A deadline of the caller's that cuts the observation short isn't the cluster's silence.
	shorten(t, time.Minute)

	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()

	_, err = module.Observe(ctx, target, nil)
	if err == nil {
		t.Fatalf("Observe() cut short by its context = nil, want an error")
	}
}

func TestObserveARealClusterWhoseNamesStopResolving(t *testing.T) {
	target := realTarget(t, formed(t, 3)...)

	earlier, err := module.Observe(t.Context(), target, nil)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	target.Wrap = func(http.RoundTripper) http.RoundTripper {
		return roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, &net.DNSError{Err: "no such host", Name: "node-1.home", IsNotFound: true}
		})
	}

	t.Run("after an observation", func(t *testing.T) {
		target.Earlier = earlier

		c, err := module.Observe(t.Context(), target, nil)
		if err != nil {
			t.Fatalf("Observe() = %v, want the earlier model's nodes", err)
		}

		if !target.FromEarlier(c) || c.Server != nil || len(c.Nodes) != 3 || target.Identity(c) != earlier.Server.Fingerprint {
			t.Fatalf("FromEarlier() is %t, the server %+v, the nodes %v and Identity() %q, want true, none, three and %s", target.FromEarlier(c), c.Server, c.Nodes, target.Identity(c), earlier.Server.Fingerprint)
		}
	})

	t.Run("before any", func(t *testing.T) {
		target.Earlier = nil

		_, err := module.Observe(t.Context(), target, nil)
		if err == nil {
			t.Fatalf("Observe() = nil, want an error")
		}
	})
}

func TestObserveARealClusterThatAnswersWithAnError(t *testing.T) {
	nodes := formed(t, 2)
	target := realTarget(t, nodes...)

	earlier, err := module.Observe(t.Context(), target, nil)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	nodes[1].Stop()
	other := fake.NewNode(t)

	cases := []struct {
		name   string
		answer func(target *module.Target)
	}{
		{"a first read that fails", func(target *module.Target) {
			broken := fake.NewNode(t)
			broken.HandleFunc("/1.0", func(*http.Request) (int, any) { return http.StatusInternalServerError, "boom" })
			target.Entries, target.ServerCertificate = []string{broken.URL()}, broken.Certificate()
		}},
		{"another certificate than the pinned one", func(target *module.Target) {
			target.ServerCertificate = other.Certificate()
		}},
	}

	for _, tc := range cases {
		target := realTarget(t, nodes...)
		target.Earlier = earlier
		tc.answer(target)

		_, err := module.Observe(t.Context(), target, nil)
		if err == nil || !strings.Contains(err.Error(), "home") {
			t.Fatalf("%s: Observe() = %v, want an error naming the remote home", tc.name, err)
		}
	}
}

// listless makes each of nodes answer the list of its members with a 503, as one without a quorum does.
func listless(nodes ...*fake.Node) {
	for _, n := range nodes {
		n.HandleFunc("/1.0/cluster/members", func(*http.Request) (int, any) { return http.StatusServiceUnavailable, "no quorum" })
	}
}

func TestObserveAClusterThatGivesNoList(t *testing.T) {
	nodes := formed(t, 3)
	joining, taken := fake.NewNode(t), fake.NewNode(t)

	// remote is the target of the remote at the nodes entries, with node-4 of the topology no member.
	remote := func(entries ...*fake.Node) *module.Target {
		target := realTarget(t, entries...)
		target.Topology = &topology.Topology{Name: "home", Nodes: []topology.Node{{Name: "node-4", Address: joining.Addr()}}}

		return target
	}

	earlier, err := module.Observe(t.Context(), remote(nodes...), nil)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	listless(nodes...)
	nodes[0].Stop()

	joining.Present(taken) // a machine that took node-4's address since

	reason := nodes[1].URL() + ": no quorum"

	t.Run("after an observation", func(t *testing.T) {
		for name, target := range map[string]*module.Target{"every member's address": remote(nodes...), "the last member's address": remote(nodes[1])} {
			target.Earlier = earlier

			c, err := module.Observe(t.Context(), target, nil)
			if err != nil {
				t.Fatalf("with %s Observe() = %v, want the earlier model's nodes", name, err)
			}

			if c.Server != nil || c.MembersUnread != reason || len(c.Members) != 0 || !reflect.DeepEqual(c.Nodes, earlier.Nodes) {
				t.Errorf("with %s the core is server %v, members %v unread for %q and nodes %v, want none, none for %q and the nodes %v, node-4 held to the certificate it had", name, c.Server, c.Members, c.MembersUnread, c.Nodes, reason, earlier.Nodes)
			}

			if !target.FromEarlier(c) || target.Identity(c) != earlier.Server.Fingerprint {
				t.Errorf("with %s FromEarlier() is %t and Identity() %q, want true and the earlier fingerprint %s", name, target.FromEarlier(c), target.Identity(c), earlier.Server.Fingerprint)
			}

			_, err = target.Cluster(t.Context(), c)
			if err == nil || errors.Is(err, model.ErrNoCluster) || !strings.Contains(err.Error(), reason) {
				t.Errorf("with %s Cluster() = %v, want the reason %q", name, err, reason)
			}
		}
	})

	t.Run("before any", func(t *testing.T) {
		_, err := module.Observe(t.Context(), remote(nodes...), nil)
		if err == nil || !strings.Contains(err.Error(), "the remote home didn't list its members: ") || !strings.Contains(err.Error(), reason) || strings.Contains(err.Error(), "none of its addresses") {
			t.Errorf("Observe() = %v, want an error that the remote home didn't list its members, with %q", err, reason)
		}
	})

	t.Run("of an environment", func(t *testing.T) {
		target := envTarget(t, nodes)
		target.ID = "env:test:1"

		c, err := module.Observe(t.Context(), target, nil)
		if err != nil {
			t.Fatalf("Observe: %v", err)
		}

		if c.Server != nil || c.MembersUnread != reason || !slices.Equal(nodeNames(c), []string{"node-1", "node-2", "node-3"}) || target.FromEarlier(c) || target.Identity(c) != target.ID {
			t.Errorf("the core is server %v, members unread for %q and nodes %v from an earlier model %t, want none, %q and the environment's three nodes", c.Server, c.MembersUnread, nodeNames(c), target.FromEarlier(c), reason)
		}
	})

	t.Run("beside a node that is no cluster", func(t *testing.T) {
		nodes[2].Handle("/1.0", server("node-3", false, ""))

		target := remote(nodes[2], nodes[1])
		target.Earlier = earlier

		c, err := module.Observe(t.Context(), target, nil)
		if err != nil || c.MembersUnread != reason {
			t.Errorf("Observe() = %v with the members unread for %q, want %q", err, c.MembersUnread, reason)
		}
	})

	t.Run("cut short", func(t *testing.T) {
		nodes[1].HandleFunc("/1.0/cluster/members", func(r *http.Request) (int, any) {
			<-r.Context().Done()

			return http.StatusOK, nil
		})

		target := remote(nodes[1])
		target.Earlier = earlier

		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		defer cancel()

		_, err := module.Observe(ctx, target, nil)
		if err == nil {
			t.Errorf("Observe() cut short by its context = nil, want an error")
		}
	})
}

func TestObserveAnotherClusterThatGivesNoList(t *testing.T) {
	nodes := formed(t, 3)

	earlier, err := module.Observe(t.Context(), realTarget(t, nodes...), nil)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	listless(nodes...)

	unformed := model.New()
	unformed.Nodes["node-1"] = model.Node{Address: nodes[0].Addr()}

	other := func(i int) {
		s := server(fmt.Sprintf("node-%d", i+1), true, nodes[i].Addr())
		s.Environment.CertificateFingerprint = "f2"
		nodes[i].Handle("/1.0", s)
	}

	for _, tc := range []struct {
		name    string
		others  []int // the nodes that answer as members of the cluster f2 from here on
		earlier *model.Cluster
		want    string
	}{
		{"without a cluster before it", nil, unformed, "the remote home didn't list its members: "},
		{"at one of its addresses", []int{2}, earlier, nodes[2].URL() + " answers as the cluster f2 and not as " + earlier.Server.Fingerprint},
		{"at every address", []int{0, 1}, earlier, nodes[0].URL() + " answers as the cluster f2 and not as " + earlier.Server.Fingerprint},
	} {
		for _, i := range tc.others {
			other(i)
		}

		target := realTarget(t, nodes...)
		target.Earlier = tc.earlier

		_, err := module.Observe(t.Context(), target, nil)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Observe() = %v, want %q", tc.name, err, tc.want)
		}
	}
}

func TestObserveAnEmptyMemberList(t *testing.T) {
	nodes := formed(t, 1)
	nodes[0].Handle("/1.0/cluster/members", []api.ClusterMember{})

	c, err := module.Observe(t.Context(), envTarget(t, nodes), nil)
	if err != nil || c.Server != nil || !strings.HasSuffix(c.MembersUnread, ": its list of members is empty") {
		t.Fatalf("Observe() = %v with the server %v and the members unread for %q, want no server, since a formed cluster has a member", err, c.Server, c.MembersUnread)
	}
}

func TestObserveARealClusterThatNeverAnswered(t *testing.T) {
	nodes := fake.NewCluster(t, 2)
	for _, n := range nodes {
		n.Stop()
	}

	_, err := module.Observe(t.Context(), realTarget(t, nodes...), nil)
	if err == nil || !strings.Contains(err.Error(), "home") || !strings.Contains(err.Error(), "answers at none of its addresses") {
		t.Fatalf("Observe() = %v, want an error that the remote home answers at none of its addresses", err)
	}
}

func TestCoreObserverMixed(t *testing.T) {
	nodes := fake.NewCluster(t, 3)
	members := []api.ClusterMember{
		member("node-2", nodes[1], "Online", "Fully operational", "database-leader"),
		member("node-3", nodes[2], "Online", "Fully operational", "database"),
	}

	nodes[0].Handle("/1.0", server("node-1", false, ""))

	for i, n := range nodes[1:] {
		n.Handle("/1.0", server(fmt.Sprintf("node-%d", i+2), true, n.Addr()))
		n.Handle("/1.0/cluster/members", members)
	}

	c, err := module.Observe(t.Context(), envTarget(t, nodes), nil)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	if c.Server == nil || !slices.Contains([]string{nodes[1].Addr(), nodes[2].Addr()}, c.Server.Config["cluster.https_address"]) || !askedForMembers(nodes[1:]...) {
		t.Fatalf("Server = %+v, want node-2's or node-3's", c.Server)
	}

	_, ok := c.Members["node-1"]
	if ok || len(c.Members) != 2 || !slices.Equal(nodeNames(c), []string{"node-1", "node-2", "node-3"}) {
		t.Fatalf("the core is nodes %v, members %v, want three nodes and the members node-2 and node-3", nodeNames(c), c.Members)
	}
}

// shortenDial sets DialTimeout to d for the rest of the test.
func shortenDial(t *testing.T, d time.Duration) {
	t.Helper()

	saved := module.DialTimeout
	module.DialTimeout = d

	t.Cleanup(func() { module.DialTimeout = saved })
}

// strangers is a formed cluster of one member, and a target whose topology has a node at each of addresses that is no member of it.
func strangers(t *testing.T, addresses ...string) *module.Target {
	t.Helper()

	members := formed(t, 1)
	target := realTarget(t, members[0])
	target.Topology = &topology.Topology{Name: "home", Nodes: []topology.Node{{Name: "node-1", Address: members[0].Addr()}}}

	for i, address := range addresses {
		target.Topology.Nodes = append(target.Topology.Nodes, topology.Node{Name: fmt.Sprintf("node-%d", i+2), Address: address})
	}

	return target
}

// observedWithin observes target, and fails the test when that takes longer than limit.
func observedWithin(t *testing.T, target *module.Target, limit time.Duration) *model.Cluster {
	t.Helper()

	begin := time.Now()

	c, err := module.Observe(t.Context(), target, nil)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	took := time.Since(begin)
	if took > limit {
		t.Fatalf("Observe took %s, want under %s", took, limit)
	}

	return c
}

func TestObserveTakesTheCertificateOfANodeThatNeverAnswers(t *testing.T) {
	mute := fake.NewNode(t)
	mute.HandleFunc("/1.0", func(r *http.Request) (int, any) {
		<-r.Context().Done()

		return http.StatusServiceUnavailable, "gone"
	})

	saved := module.RequestTimeout
	module.RequestTimeout = 5 * time.Second
	t.Cleanup(func() { module.RequestTimeout = saved })

	c := observedWithin(t, strangers(t, mute.Addr()), 2*time.Second)

	if c.Nodes["node-2"].OwnCertificate != mute.Certificate() || len(mute.Requests()) != 0 {
		t.Fatalf("node-2 presented\n%s\nand was asked %q, want its certificate and no request", c.Nodes["node-2"].OwnCertificate, mute.Requests())
	}

	shortenDial(t, 200*time.Millisecond)

	c = observedWithin(t, strangers(t, fake.Stalled(t)), time.Second)

	if c.Nodes["node-2"].OwnCertificate != "" {
		t.Fatalf("a node that never finishes the handshake presented\n%s", c.Nodes["node-2"].OwnCertificate)
	}
}

// connectProxy is the URL of a proxy that start starts, which answers a CONNECT with the status answer, or with "" never. closed gets a value as a client's connection ends.
func connectProxy(t *testing.T, start func(http.Handler) *httptest.Server, answer string) (address string, closed <-chan struct{}) {
	t.Helper()

	ended := make(chan struct{}, 8)

	proxy := start(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		client, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}

		defer func() { _ = client.Close() }()

		if answer != "" {
			_, _ = io.WriteString(client, "HTTP/1.1 "+answer+"\r\nContent-Length: 0\r\n\r\n")
		}

		if strings.HasPrefix(answer, "200") {
			tunnel(client, r.Host)
		} else {
			_, _ = io.Copy(io.Discard, client)
		}

		ended <- struct{}{}
	}))
	t.Cleanup(proxy.Close)

	return proxy.URL, ended
}

// tunnel passes client's bytes to address and back until client ends.
func tunnel(client net.Conn, address string) {
	server, err := (&net.Dialer{}).DialContext(context.Background(), "tcp", address)
	if err != nil {
		return
	}

	defer func() { _ = server.Close() }()

	go func() { _, _ = io.Copy(client, server) }()

	_, _ = io.Copy(server, client)
}

func TestObserveTakesTheCertificateOfTheNodeBehindAProxy(t *testing.T) {
	node := fake.NewNode(t)
	cases := []struct {
		name   string
		start  func(http.Handler) *httptest.Server
		answer string
		want   string
	}{
		{"a tunnel through a proxy over TLS", httptest.NewTLSServer, "200 OK", node.Certificate()},
		{"a tunnel through a plain proxy", httptest.NewServer, "200 OK", node.Certificate()},
		{"a CONNECT that is never answered", httptest.NewTLSServer, "", ""},
		{"a CONNECT that is refused", httptest.NewServer, "502 Bad Gateway", ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			proxy, closed := connectProxy(t, tc.start, tc.answer)
			module.SetNodeProxy(t, proxy)
			shortenDial(t, 500*time.Millisecond)

			target := strangers(t, node.Addr())
			target.Wrap = func(next http.RoundTripper) http.RoundTripper { return roundTripFunc(next.RoundTrip) }

			c := observedWithin(t, target, 3*time.Second)

			if c.Nodes["node-2"].OwnCertificate != tc.want {
				t.Fatalf("node-2 is held to\n%s\nwant\n%s", c.Nodes["node-2"].OwnCertificate, tc.want)
			}

			select {
			case <-closed:
			case <-time.After(3 * time.Second):
				t.Fatalf("the connection through the proxy stayed open after the observation")
			}
		})
	}
}

// roundTripFunc is a function as an http.RoundTripper.
type roundTripFunc func(r *http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestObserveOnlyReads(t *testing.T) {
	nodes := newCluster(t)
	target := envTarget(t, nodes)

	var (
		mu  sync.Mutex
		log []string
	)

	target.Wrap = func(next http.RoundTripper) http.RoundTripper {
		return roundTripFunc(func(r *http.Request) (*http.Response, error) {
			mu.Lock()
			log = append(log, r.Method+" "+r.URL.RequestURI())
			mu.Unlock()

			return next.RoundTrip(r)
		})
	}

	_, err := module.Observe(t.Context(), target, nil)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	var seen []string
	for _, n := range nodes {
		seen = append(seen, n.Requests()...)
	}

	mu.Lock()
	logged := slices.Clone(log)
	mu.Unlock()

	if len(seen) == 0 || slices.ContainsFunc(logged, func(r string) bool { return !strings.HasPrefix(r, "GET ") }) {
		t.Fatalf("the request log holds %v and the fakes saw %v, want only GET requests", logged, seen)
	}

	// A request is logged before a fake sees it, and one the first member's answer cancelled may never reach it.
	unseen := slices.Clone(logged)

	for _, r := range seen {
		i := slices.Index(unseen, r)
		if i < 0 {
			t.Fatalf("the request log holds %v and the fakes saw %v, want every request in the log", logged, seen)
		}

		unseen = slices.Delete(unseen, i, i+1)
	}
}

func TestTargetPresentsItsCertificate(t *testing.T) {
	nodes := []*fake.Node{fake.NewNode(t), fake.NewNode(t)}
	for _, n := range nodes {
		n.Handle("/1.0", server("node-1", false, ""))
	}

	target := envTarget(t, nodes)

	fingerprint, err := target.Fingerprint()
	if err != nil {
		t.Fatalf("Fingerprint: %v", err)
	}

	_, err = target.Incus(t.Context(), nodes[0].URL())
	if err != nil || nodes[0].Peer() != fingerprint {
		t.Fatalf("Incus() = %v and the node saw %q, want the client certificate %q", err, nodes[0].Peer(), fingerprint)
	}

	client, err := target.HTTPClient()
	if err != nil {
		t.Fatalf("HTTPClient: %v", err)
	}

	resp, err := client.Get(nodes[1].URL() + "/1.0")
	if err != nil {
		t.Fatalf("GET /1.0: %v", err)
	}

	_ = resp.Body.Close()

	if nodes[1].Peer() != fingerprint {
		t.Fatalf("the node saw %q, want the client certificate %q", nodes[1].Peer(), fingerprint)
	}
}

func TestTargetPinsTheServerCertificate(t *testing.T) {
	node := fake.NewNode(t)
	other := fake.NewNode(t)
	node.Handle("/1.0", server("node-1", false, ""))

	cert, key := fake.ClientCertificate(t)
	target := &module.Target{Name: "home", ClientCertificate: cert, ClientKey: key, ServerCertificate: node.Certificate()}
	url := node.URL()

	if !strings.HasPrefix(url, "https://127.0.0.1:") {
		t.Fatalf("the fake is at %s, want 127.0.0.1", url)
	}

	for _, pinned := range []bool{true, false} {
		if !pinned {
			target.ServerCertificate = other.Certificate()
		}

		err := getServer(t.Context(), target, url)
		if pinned != (err == nil) {
			t.Fatalf("Incus(%s).GetServer() pinned to the node's certificate %v = %v", url, pinned, err)
		}

		err = get(target, url+"/1.0")
		if pinned != (err == nil) {
			t.Fatalf("HTTPClient().Get(%s/1.0) pinned to the node's certificate %v = %v", url, pinned, err)
		}
	}
}

func getServer(ctx context.Context, target *module.Target, url string) error {
	srv, err := target.Incus(ctx, url)
	if err != nil {
		return err
	}

	_, _, err = srv.GetServer()

	return err
}

func get(target *module.Target, url string) error {
	client, err := target.HTTPClient()
	if err != nil {
		return err
	}

	resp, err := client.Get(url)
	if err != nil {
		return err
	}

	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %s", resp.Status)
	}

	return nil
}
