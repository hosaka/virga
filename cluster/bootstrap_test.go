package cluster_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/lxc/incus/v7/shared/api"
	"github.com/lxc/incus/v7/shared/cliconfig"
	incustls "github.com/lxc/incus/v7/shared/tls"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/topology"
)

// release is the IncusOS release the nodes of nodes run.
const release = "202612151427"

// dataID is the id IncusOS reports for a virtual node's drive data.
var dataID = incusos.DriveID(true, topology.Drive{Name: "data"})

// nodes is the model of the reference topology with n virtual nodes, each installed with its drive data free, not clustered and without an Incus pool.
func nodes(n int) *model.Cluster {
	t := topology.Reference()

	for i := len(t.Nodes); i < n; i++ {
		node := t.Nodes[0]
		node.Name = fmt.Sprintf("node-%d", i+1)
		t.Nodes = append(t.Nodes, node)
	}

	t.Nodes = t.Nodes[:n]

	c := model.New()
	c.Topology = t

	system := &incusos.State{Virtual: true, Nodes: map[string]incusos.Node{}}
	s := &cluster.State{Nodes: map[string]cluster.Node{}, OwnPools: map[string][]cluster.OwnPool{}, Instances: []cluster.Instance{}, Pools: map[string]map[string]cluster.Pool{}, Certificates: []cluster.Certificate{}}

	for _, node := range t.Nodes {
		c.Nodes[node.Name] = model.Node{Address: node.Name + ":8443"}
		system.Nodes[node.Name] = incusos.Node{Route: incusos.RouteDirect, Release: release, Ready: true, Drives: []incusos.Drive{{ID: dataID}}}
		s.Nodes[node.Name] = cluster.Node{Answers: true}
		s.OwnPools[node.Name] = []cluster.OwnPool{}
	}

	c.SetPart("incusos", system)
	c.SetPart("cluster", s)

	return c
}

// realNodes is nodes(n) as real machines, each drive data with a hardware id.
func realNodes(n int) *model.Cluster {
	c := nodes(n)
	incusos.From(c).Virtual = false

	for i, node := range c.Topology.Nodes {
		drives := slices.Clone(node.Drives)
		for j := range drives {
			drives[j].ID = "ata-" + drives[j].Name
		}

		c.Topology.Nodes[i].Drives = drives

		changeNode(c, node.Name, func(n *incusos.Node) {
			n.Drives = []incusos.Drive{{ID: incusos.DriveID(false, topology.Drive{Name: "data", ID: "ata-data"})}}
		})
	}

	return c
}

// formed is c with members Online, each with its drive data in pool data, the volume incus in it and the Incus pool data created on that.
func formed(c *model.Cluster, members ...string) *model.Cluster {
	c.Server = &model.Server{Version: "7.8", Config: map[string]string{}}

	s := cluster.From(c)
	s.Pools["data"] = map[string]cluster.Pool{}

	for _, name := range members {
		c.Members[name] = model.Member{Address: c.Nodes[name].Address, Status: cluster.Online, Message: "Fully operational"}
		s.Nodes[name] = cluster.Node{Answers: true, Clustered: true}
		delete(s.OwnPools, name)

		s.Pools["data"][name] = createdFrom("data/incus")

		changeNode(c, name, func(n *incusos.Node) {
			n.Drives = []incusos.Drive{{ID: dataID, MemberPool: "data"}}
			n.Pools = []incusos.Pool{{Name: "data", Type: "zfs-raid0", Drives: []string{dataID}, Volumes: []string{incusos.IncusVolume}}}
		})
	}

	return c
}

// changeNode applies change to what c's incusos part has of node.
func changeNode(c *model.Cluster, node string, change func(n *incusos.Node)) {
	n := incusos.From(c).Nodes[node]
	change(&n)
	incusos.From(c).Nodes[node] = n
}

// poolsThatDiffer is a cluster section with the pool data, in local on node-2 and node-3, and the pool bulk, in local on every node and left to the code.
const poolsThatDiffer = `pools:
  - {name: data, driver: zfs, drives: [data], in_local: [node-2, node-3], local_quota: 2GiB}
  - {name: bulk, driver: zfs, in_local: [node-1, node-2, node-3], created_by: code}`

// recordedWithPoolsThatDiffer is the recorded model of file with poolsThatDiffer as its cluster section and data where that puts it.
func recordedWithPoolsThatDiffer(t *testing.T, file string) *model.Cluster {
	t.Helper()

	c := recorded(t, file)
	c.Topology.Modules["cluster"] = withSection(t, poolsThatDiffer).Modules["cluster"]

	data := cluster.From(c).Pools["data"]
	for _, node := range []string{"node-2", "node-3"} {
		_, ok := data[node]
		if ok {
			data[node] = createdFrom("local/data")
		}
	}

	return c
}

// at is c with node at the fake's address.
func at(c *model.Cluster, node string, f *fake.Node) *model.Cluster {
	c.Nodes[node] = model.Node{Address: f.Addr()}

	return c
}

// bootstrapPlan is the plan of a bootstrap with a, built from c.
func bootstrapPlan(c *model.Cluster, a cluster.BootstrapArgs) *plan.Plan {
	p := plan.New([]module.Module{incusos.Module{}, cluster.Module{}})
	cluster.Bootstrap.With(a).Plan(p, c)

	return p
}

// joining are the entries of node's join.
func joining(node string) []string {
	return []string{
		"clear what an earlier join left of " + node,
		"create pool data on " + node,
		"create volume data/incus on " + node,
		"join " + node,
		node + " is online with its pools",
	}
}

func namesOf(checks []model.NamedCheck) []string {
	var names []string
	for _, c := range checks {
		names = append(names, c.Name)
	}

	return names
}

func entryNames(p *plan.Plan) []string {
	var names []string
	for _, e := range p.Entries() {
		names = append(names, e.Name())
	}

	return names
}

// gateOf is the check of p's gate name.
func gateOf(t *testing.T, p *plan.Plan, name string) model.Check {
	t.Helper()

	for _, g := range p.Gates() {
		if g.Name == name {
			return g.Check
		}
	}

	t.Fatalf("the plan has no gate %s, it has %v", name, namesOf(p.Gates()))

	return nil
}

// stepOf is p's step name.
func stepOf(t *testing.T, p *plan.Plan, name string) *plan.Step {
	t.Helper()

	for _, e := range p.Entries() {
		if e.Step != nil && e.Step.Name == name {
			return e.Step
		}
	}

	t.Fatalf("the plan has no step %s, it has %v", name, entryNames(p))

	return nil
}

// requireNames fails the test unless the names of what is are want.
func requireNames(t *testing.T, what string, got, want []string) {
	t.Helper()

	if !slices.Equal(got, want) {
		t.Fatalf("the %s are\n%q\nwant\n%q", what, got, want)
	}
}

// requireHold fails the test unless every check holds on c.
func requireHold(t *testing.T, checks []model.NamedCheck, c *model.Cluster) {
	t.Helper()

	for _, check := range checks {
		err := check.Check(c)
		if err != nil {
			t.Fatalf("%s: %v, want it to hold", check.Name, err)
		}
	}
}

// requireFails fails the test unless err contains every one of parts.
func requireFails(t *testing.T, err error, parts ...string) {
	t.Helper()

	for _, part := range parts {
		if err == nil || !strings.Contains(err.Error(), part) {
			t.Fatalf("the error is %v, want one containing %q", err, part)
		}
	}
}

// requireOnlyTopology fails the test unless p holds the gate topology and nothing else.
func requireOnlyTopology(t *testing.T, p *plan.Plan) {
	t.Helper()

	if len(p.Gates()) != 1 || len(p.Entries()) != 0 || len(p.Posts()) != 0 || len(p.Notes()) != 0 {
		t.Fatalf("the plan has the gates %v, the entries %v and the postconditions %v, want the gate topology alone", namesOf(p.Gates()), entryNames(p), namesOf(p.Posts()))
	}
}

// acted is what a step's Do said and the last document it kept, by module.
type acted struct {
	said   []string
	kept   map[string]any
	before *cluster.Kept // what the module cluster keeps until the step keeps something else
}

// action is an action on target that records what the step says and keeps.
func action(target *module.Target) (*plan.Action, *acted) {
	got := &acted{kept: map[string]any{}}

	return &plan.Action{
		Target: target,
		Say:    func(text string) { got.said = append(got.said, text) },
		Keep: func(owner string, doc any) error {
			got.kept[owner] = doc

			return nil
		},
		Kept: func(_ context.Context, owner string) (json.RawMessage, error) {
			doc, kept := got.kept[owner]

			switch {
			case kept && doc != nil:
				return json.Marshal(doc)
			case !kept && got.before != nil:
				return json.Marshal(got.before)
			default:
				return nil, nil
			}
		},
	}, got
}

// decodeOne decodes the one body of bodies into out.
func decodeOne(t *testing.T, bodies []string, out any) {
	t.Helper()

	if len(bodies) != 1 {
		t.Fatalf("the bodies are %q, want one", bodies)
	}

	err := json.Unmarshal([]byte(bodies[0]), out)
	if err != nil {
		t.Fatalf("the body %q: %v", bodies[0], err)
	}
}

// posts are the POSTs node saw.
func posts(node *fake.Node) []string {
	return slices.DeleteFunc(node.Requests(), func(r string) bool { return !strings.HasPrefix(r, "POST ") })
}

func TestBootstrapPlan(t *testing.T) {
	c := nodes(3)
	p := bootstrapPlan(c, cluster.BootstrapArgs{})

	requireNames(t, "gates", namesOf(p.Gates()), []string{
		"topology",
		"node-1 founds the cluster",
		"node node-1 can cluster", "node node-2 can cluster", "node node-3 can cluster",
		"one release",
		"drive node-1:data", "drive node-2:data", "drive node-3:data",
	})

	founder := []string{"create pool data on node-1", "create volume data/incus on node-1", "form the cluster on node-1", "create pool data"}
	requireNames(t, "entries", entryNames(p), slices.Concat(founder, joining("node-2"), joining("node-3"), []string{"every member reaches the others"}))
	requireNames(t, "postconditions", namesOf(p.Posts()), []string{"every node is an online member", "every pool is created on every member"})
	requireHold(t, p.Gates(), c)

	err := p.Validate()
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}

	requireNames(t, "entries of a topology of one node", entryNames(bootstrapPlan(nodes(1), cluster.BootstrapArgs{})), founder)
}

func TestBootstrapARealCluster(t *testing.T) {
	const last = "add the client's remote"

	virtual := entryNames(bootstrapPlan(nodes(3), cluster.BootstrapArgs{}))
	c := realNodes(3)
	p := bootstrapPlan(c, cluster.BootstrapArgs{})

	requireHold(t, p.Gates(), c)
	requireNames(t, "entries", entryNames(p), slices.Concat(virtual, []string{last}))
}

func TestBootstrapFounder(t *testing.T) {
	p := bootstrapPlan(nodes(3), cluster.BootstrapArgs{Founder: "node-2"})

	founder := []string{"create pool data on node-2", "create volume data/incus on node-2", "form the cluster on node-2", "create pool data"}
	requireNames(t, "entries", entryNames(p), slices.Concat(founder, joining("node-1"), joining("node-3"), []string{"every member reaches the others"}))

	c := nodes(3)
	p = bootstrapPlan(c, cluster.BootstrapArgs{Founder: "node-9"})
	requireFails(t, gateOf(t, p, "topology")(c), "node-9")
	requireOnlyTopology(t, p)

	for _, named := range []string{"", "node-2"} {
		var told string

		p := plan.New([]module.Module{founderHook{told: &told}})
		cluster.Bootstrap.With(cluster.BootstrapArgs{Founder: named}).Plan(p, nodes(3))

		want := cmp.Or(named, "node-1")
		if told != want {
			t.Fatalf("with --founder %q the hooks get the founder %q, want %s", named, told, want)
		}
	}
}

// founderHook takes the founder a bootstrap hands its hooks.
type founderHook struct {
	incusos.Module
	told *string
}

func (h founderHook) ClusterFormed(_ *plan.Plan, _ *model.Cluster, a cluster.BootstrapArgs) {
	*h.told = a.Founder
}

func TestBootstrapPlanOfPoolsThatDiffer(t *testing.T) {
	c := recordedWithPoolsThatDiffer(t, "three-installed.json")
	p := bootstrapPlan(c, cluster.BootstrapArgs{})

	requireNames(t, "gates", namesOf(p.Gates()), []string{
		"topology",
		"node-1 founds the cluster",
		"node node-1 can cluster", "node node-2 can cluster", "node node-3 can cluster",
		"one release",
		"drive node-1:data", "pool node-1:local", "pool node-2:local", "pool node-3:local",
	})
	requireHold(t, p.Gates(), c)

	inLocal := func(node string) []string {
		return []string{
			"clear what an earlier join left of " + node,
			"create volume local/data on " + node,
			"create volume local/bulk on " + node,
			"join " + node,
			node + " is online with its pools",
		}
	}

	founder := []string{"create pool data on node-1", "create volume data/incus on node-1", "create volume local/bulk on node-1", "form the cluster on node-1", "create pool data"}
	requireNames(t, "entries", entryNames(p), slices.Concat(founder, inLocal("node-2"), inLocal("node-3"), []string{"every member reaches the others"}))

	err := p.Validate()
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}

	say := stepOf(t, p, "create pool data").Say

	want := "create the Incus pool data, zfs on node-1's data/incus, with POST /1.0/storage-pools"
	if say != want {
		t.Fatalf("the step create pool data says %q, want %q", say, want)
	}

	sent := sentMemberConfig(t, c, "node-2", func(c *model.Cluster) *plan.Plan { return bootstrapPlan(c, cluster.BootstrapArgs{}) })

	source := []api.ClusterMemberConfigKey{{Entity: "storage-pool", Name: "data", Key: "source", Value: "local/data"}}
	if !slices.Equal(sent, source) {
		t.Fatalf("node-2 joins with the member config\n%+v\nwant\n%+v", sent, source)
	}
}

// requireCreatedInLocal fails the test unless a bootstrap of c on founder creates the Incus pool data with the source local/data.
func requireCreatedInLocal(t *testing.T, c *model.Cluster, founder string) {
	t.Helper()

	node := fake.NewNode(t)
	node.Handle("/1.0", server(founder, true))
	node.HandleFunc("/1.0/storage-pools", func(*http.Request) (int, any) { return http.StatusOK, nil })

	step := stepOf(t, bootstrapPlan(at(c, founder, node), cluster.BootstrapArgs{Founder: founder}), "create pool data")

	want := "create the Incus pool data, zfs on " + founder + "'s local/data, with POST /1.0/storage-pools"
	if step.Say != want {
		t.Fatalf("the step create pool data says %q, want %q", step.Say, want)
	}

	a, _ := action(envTarget(t, []*fake.Node{node}))

	err := step.Do(t.Context(), a)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}

	requireNames(t, "POSTs", posts(node), []string{"POST /1.0/storage-pools?target=" + founder, "POST /1.0/storage-pools"})

	var defined api.StoragePoolsPost

	decodeOne(t, node.Bodies("/1.0/storage-pools")[:1], &defined)

	if defined.Name != "data" || !reflect.DeepEqual(defined.Config, api.ConfigMap{"source": "local/data"}) {
		t.Fatalf("the pool is defined on %s with %+v, want data with the source local/data alone", founder, defined)
	}
}

func TestBootstrapOnAFounderInLocal(t *testing.T) {
	requireCreatedInLocal(t, recordedWithPoolsThatDiffer(t, "three-installed.json"), "node-2")
}

func TestBootstrapOfAPoolInLocalOnEveryNode(t *testing.T) {
	installed := func() *model.Cluster {
		c := recorded(t, "three-installed.json")
		c.Topology.Modules["cluster"] = withSection(t, "pools: [{name: data, driver: zfs, in_local: [node-1, node-2, node-3]}]").Modules["cluster"]

		return c
	}

	planOf := func(c *model.Cluster) *plan.Plan { return bootstrapPlan(c, cluster.BootstrapArgs{}) }

	c := installed()
	requireHold(t, planOf(c).Gates(), c)
	requireCreatedInLocal(t, c, "node-1")

	for _, node := range []string{"node-2", "node-3"} {
		got, want := sentMemberConfig(t, installed(), node, planOf), []api.ClusterMemberConfigKey{sourceKey("data", "local/data")}
		if !slices.Equal(got, want) {
			t.Fatalf("%s joins with the member config\n%+v\nwant\n%+v", node, got, want)
		}
	}
}

func TestBootstrapGates(t *testing.T) {
	cases := []struct {
		change func(c *model.Cluster)
		gate   string
		want   []string
	}{
		{func(c *model.Cluster) { incusos.From(c).Nodes["node-2"] = incusos.Node{Unread: "connection refused"} }, "node node-2 can cluster", []string{"doesn't answer"}},
		{func(c *model.Cluster) { changeNode(c, "node-2", func(n *incusos.Node) { n.Ready = false }) }, "node node-2 can cluster", []string{"isn't ready"}},
		{func(c *model.Cluster) { changeNode(c, "node-3", func(n *incusos.Node) { n.Release = "202612182214" }) }, "one release", []string{release, "202612182214"}},
		{func(c *model.Cluster) { cluster.From(c).Nodes["node-2"] = cluster.Node{Answers: true, Clustered: true} }, "node node-2 can cluster", []string{"already"}},
		{func(c *model.Cluster) {
			changeNode(c, "node-1", func(n *incusos.Node) { n.Drives = []incusos.Drive{{ID: dataID, Boot: true, MemberPool: "local"}} })
		}, "drive node-1:data", []string{"boots"}},
		{func(c *model.Cluster) { c.Topology = nil }, "topology", []string{"bootstrap needs the cluster's topology, which a real cluster gets from an adapter whose nodes have addresses"}},
	}

	for _, tc := range cases {
		c := nodes(3)
		tc.change(c)

		requireFails(t, gateOf(t, bootstrapPlan(c, cluster.BootstrapArgs{}), tc.gate)(c), tc.want...)
	}
}

func TestBootstrapWipe(t *testing.T) {
	p := bootstrapPlan(nodes(3), cluster.BootstrapArgs{Wipe: []string{"node-2:data"}})
	names := entryNames(p)

	wipes := slices.DeleteFunc(slices.Clone(names), func(name string) bool { return !strings.HasPrefix(name, "wipe ") })
	i := slices.Index(names, "wipe node-2:data")

	if !slices.Equal(wipes, []string{"wipe node-2:data"}) || names[i+1] != "create pool data on node-2" {
		t.Fatalf("the entries with --wipe node-2:data are %q, want one wipe, of node-2:data, right before its pool", names)
	}

	for _, value := range []string{"node-9:data", "node-2:nope", "node-2"} {
		c := nodes(3)
		p := bootstrapPlan(c, cluster.BootstrapArgs{Wipe: []string{value}})

		requireFails(t, gateOf(t, p, "topology")(c), value)
		requireOnlyTopology(t, p)
	}
}

func TestWipeOfADriveOnANodeInLocal(t *testing.T) {
	c := recordedWithPoolsThatDiffer(t, "three-installed.json")
	p := bootstrapPlan(c, cluster.BootstrapArgs{Wipe: []string{"node-2:data"}})

	err := gateOf(t, p, "topology")(c)

	want := "--wipe node-2:data names drive data, which no pool of topology " + c.Topology.Name + " has on node-2"
	if err == nil || err.Error() != want {
		t.Fatalf("the gate topology with --wipe node-2:data: %v, want %q", err, want)
	}

	requireOnlyTopology(t, p)

	p = bootstrapPlan(c, cluster.BootstrapArgs{Wipe: []string{"node-1:data"}})
	requireHold(t, p.Gates(), c)

	wipes := slices.DeleteFunc(entryNames(p), func(name string) bool { return !strings.HasPrefix(name, "wipe ") })
	requireNames(t, "wipes", wipes, []string{"wipe node-1:data"})
}

func TestBootstrapPassesItsGatesHalfway(t *testing.T) {
	c := formed(nodes(3), "node-1")
	p := bootstrapPlan(c, cluster.BootstrapArgs{})
	requireHold(t, p.Gates(), c)

	for _, name := range []string{"form the cluster on node-1", "create pool data"} {
		err := stepOf(t, p, name).Done(c)
		if err != nil {
			t.Fatalf("the step %s with node-1 formed: %v, want it done", name, err)
		}
	}

	err := stepOf(t, p, "join node-2").Done(c)
	if err == nil {
		t.Fatalf("the step join node-2 is done with node-1 formed alone")
	}

	c = formed(nodes(3), "node-1", "node-2", "node-3")
	p = bootstrapPlan(c, cluster.BootstrapArgs{})
	requireHold(t, p.Gates(), c)
	requireHold(t, p.Posts(), c)

	for _, e := range p.Entries() {
		if e.Step == nil || e.Step.Done == nil {
			continue
		}

		err := e.Step.Done(c)
		if err != nil {
			t.Fatalf("the step %s with every node formed: %v, want it done", e.Step.Name, err)
		}
	}
}

func TestBootstrapJoinsAnswerForNoNetwork(t *testing.T) {
	planOf := func(c *model.Cluster) *plan.Plan { return bootstrapPlan(c, cluster.BootstrapArgs{}) }

	for _, node := range []string{"node-2", "node-3"} {
		c := toJoin(toJoin(withNetworks(t, node), "node-2"), "node-3")

		gates := namesOf(planOf(c).Gates())
		if slices.Contains(gates, networksOfJoin) {
			t.Errorf("the gates of a bootstrap are %q, want no %s", gates, networksOfJoin)
		}

		got := sentMemberConfig(t, c, node, planOf)
		if slices.ContainsFunc(got, func(k api.ClusterMemberConfigKey) bool { return k.Entity == "network" }) {
			t.Errorf("%s joins in a bootstrap with the member config\n%+v\nwant no key of a network", node, got)
		}
	}
}

func TestFormTheCluster(t *testing.T) {
	node := fake.NewNode(t)
	node.HandleFunc("/1.0", func(r *http.Request) (int, any) {
		if r.Method == http.MethodPut {
			return http.StatusOK, nil
		}

		s := server("node-1", false)
		s.Config = map[string]string{"core.https_address": ":8443"}

		return http.StatusOK, s
	})
	node.Operation("/1.0/cluster", nil)

	c := at(nodes(3), "node-1", node)
	a, _ := action(envTarget(t, []*fake.Node{node}))

	err := stepOf(t, bootstrapPlan(c, cluster.BootstrapArgs{}), "form the cluster on node-1").Do(t.Context(), a)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}

	var config api.ServerPut

	decodeOne(t, node.Bodies("/1.0"), &config)

	want := api.ConfigMap{"core.https_address": ":8443", "cluster.https_address": node.Addr()}
	if !reflect.DeepEqual(config.Config, want) {
		t.Fatalf("PUT /1.0 carries the config %v, want %v", config.Config, want)
	}

	var put api.ClusterPut

	decodeOne(t, node.Bodies("/1.0/cluster"), &put)

	if !reflect.DeepEqual(put, api.ClusterPut{Cluster: api.Cluster{ServerName: "node-1", Enabled: true}}) {
		t.Fatalf("PUT /1.0/cluster carries %+v, want server_name node-1 and enabled alone", put)
	}

	if !slices.ContainsFunc(node.Requests(), func(r string) bool { return strings.HasPrefix(r, "GET /1.0/operations/cluster/wait") }) {
		t.Fatalf("the node saw %v, want the operation waited for", node.Requests())
	}
}

func TestCreatePool(t *testing.T) {
	define := api.StoragePoolsPost{Name: "data", Driver: "zfs", StoragePoolPut: api.StoragePoolPut{Config: map[string]string{"source": "data/incus"}}}
	create := api.StoragePoolsPost{Name: "data", Driver: "zfs"}

	cases := []struct {
		pool   any // what GET /1.0/storage-pools/data answers, nil for a 404
		posts  []string
		bodies []api.StoragePoolsPost
	}{
		{nil, []string{"POST /1.0/storage-pools?target=node-1", "POST /1.0/storage-pools"}, []api.StoragePoolsPost{define, create}},
		{api.StoragePool{Name: "data", Driver: "zfs", Status: api.StoragePoolStatusPending}, []string{"POST /1.0/storage-pools"}, []api.StoragePoolsPost{create}},
	}

	for _, tc := range cases {
		node := fake.NewNode(t)
		node.Handle("/1.0", server("node-1", true))
		node.HandleFunc("/1.0/storage-pools", func(*http.Request) (int, any) { return http.StatusOK, nil })

		if tc.pool != nil {
			node.Handle("/1.0/storage-pools/data", tc.pool)
		}

		c := at(nodes(3), "node-1", node)
		a, _ := action(envTarget(t, []*fake.Node{node}))

		err := stepOf(t, bootstrapPlan(c, cluster.BootstrapArgs{}), "create pool data").Do(t.Context(), a)
		if err != nil {
			t.Fatalf("Do with the pool %+v: %v", tc.pool, err)
		}

		requireNames(t, "POSTs", posts(node), tc.posts)

		var bodies []api.StoragePoolsPost

		for _, body := range node.Bodies("/1.0/storage-pools") {
			var b api.StoragePoolsPost

			err := json.Unmarshal([]byte(body), &b)
			if err != nil {
				t.Fatalf("the body %q: %v", body, err)
			}

			bodies = append(bodies, b)
		}

		if !reflect.DeepEqual(bodies, tc.bodies) {
			t.Fatalf("with the pool %+v the POSTs carry %+v, want %+v", tc.pool, bodies, tc.bodies)
		}
	}
}

func TestCreatePoolAgainAfterAFailure(t *testing.T) {
	node := fake.NewNode(t)
	node.Handle("/1.0", server("node-1", true))
	node.HandleFunc("/1.0/storage-pools", func(*http.Request) (int, any) { return http.StatusOK, nil })
	node.Handle("/1.0/storage-pools/remote", api.StoragePool{Name: "remote", Driver: "linstor", Status: api.StoragePoolStatusErrored})

	post := api.StoragePoolsPost{Name: "remote", Driver: "linstor", StoragePoolPut: api.StoragePoolPut{Config: api.ConfigMap{"linstor.resource_group.place_count": "2"}}}

	err := cluster.CreatePool(t.Context(), envTarget(t, []*fake.Node{node}), at(nodes(3), "node-1", node), "node-1", post, nil)
	if err != nil {
		t.Fatalf("CreatePool: %v", err)
	}

	requireNames(t, "POSTs", posts(node), []string{"POST /1.0/storage-pools"})

	var body api.StoragePoolsPost

	decodeOne(t, node.Bodies("/1.0/storage-pools"), &body)

	if body.Name != "remote" || body.Driver != "linstor" || len(body.Config) != 0 {
		t.Fatalf("the POST carries %+v, want the pool remote without the config Incus has already", body)
	}
}

func TestDefinePool(t *testing.T) {
	post := api.StoragePoolsPost{Name: "remote", Driver: "linstor", StoragePoolPut: api.StoragePoolPut{Config: api.ConfigMap{"source": "remote"}}}

	on := func(members ...string) api.StoragePool {
		return api.StoragePool{Name: "remote", Driver: "linstor", Status: api.StoragePoolStatusPending, Locations: members}
	}

	for name, tc := range map[string]struct {
		pool   any // what GET /1.0/storage-pools/remote answers, nil for a 404, an error for a 500 with its text
		status int
		answer any
		want   string // what the error contains, "" for none
		posted bool
	}{
		"no pool":                    {nil, http.StatusOK, nil, "", true},
		"the pool on node-1 alone":   {on("node-1"), http.StatusOK, nil, "", true},
		"the pool on node-2 as well": {on("node-1", "node-2"), http.StatusBadRequest, "The storage pool already defined on member", "", false},
		"a read that fails":          {errors.New("database is locked"), http.StatusOK, nil, "database is locked", false},
		"an answer with an error":    {nil, http.StatusBadRequest, "Storage pool already exists with a different driver", "different driver", true},
	} {
		first, second := fake.NewNode(t), fake.NewNode(t)
		second.Handle("/1.0", server("node-2", true))
		second.HandleFunc("/1.0/storage-pools", func(*http.Request) (int, any) { return tc.status, tc.answer })

		switch pool := tc.pool.(type) {
		case nil:
		case error:
			second.HandleFunc("/1.0/storage-pools/remote", func(*http.Request) (int, any) { return http.StatusInternalServerError, pool.Error() })
		default:
			second.Handle("/1.0/storage-pools/remote", pool)
		}

		c := at(at(nodes(3), "node-1", first), "node-2", second)

		err := cluster.DefinePool(t.Context(), envTarget(t, []*fake.Node{first, second}), c, "node-2", post)
		if tc.want == "" && err != nil {
			t.Fatalf("DefinePool with %s: %v", name, err)
		}

		if tc.want != "" && (!plan.IsFinal(err) || !strings.Contains(err.Error(), tc.want)) {
			t.Fatalf("DefinePool with %s: %v, final %t, want a final error containing %q", name, err, plan.IsFinal(err), tc.want)
		}

		requireNames(t, "requests to node-1", first.Requests(), nil)

		if !tc.posted {
			requireNames(t, "POSTs with "+name, posts(second), nil)

			continue
		}

		requireNames(t, "POSTs with "+name, posts(second), []string{"POST /1.0/storage-pools?target=node-2"})

		var body api.StoragePoolsPost

		decodeOne(t, second.Bodies("/1.0/storage-pools"), &body)

		if !reflect.DeepEqual(body, post) {
			t.Fatalf("the POST with %s carries %+v, want %+v", name, body, post)
		}
	}
}

// ownClientConfig keeps the machine's global remotes and default remote out of the test's client configurations.
func ownClientConfig(t *testing.T) {
	t.Helper()
	t.Setenv("INCUS_GLOBAL_CONF", t.TempDir())
	t.Setenv("INCUS_REMOTE", "")
}

// addingRemote is the step add the client's remote of a real cluster whose founder node-2 is a fake, an action on its target home with the client configuration at path, and the founder.
func addingRemote(t *testing.T, path string) (*plan.Step, *plan.Action, *fake.Node) {
	t.Helper()

	founder := fake.NewNode(t)
	answer := server("node-2", true)
	answer.Environment.Certificate = founder.Certificate()
	founder.Handle("/1.0", answer)

	c := at(nodes(3), "node-2", founder)
	incusos.From(c).Virtual = false

	for node, address := range map[string]string{"node-1": "10.0.0.11:8443", "node-3": "10.0.0.13:8443"} {
		c.Nodes[node] = model.Node{Address: address}
	}

	cert, key := fake.ClientCertificate(t)
	a, _ := action(&module.Target{Name: "home", ID: module.RemoteID("home"), Config: path, ClientCertificate: cert, ClientKey: key, Insecure: true, Keeper: engine.FileKeeper(t.TempDir())})

	return stepOf(t, bootstrapPlan(c, cluster.BootstrapArgs{Founder: "node-2"}), "add the client's remote"), a, founder
}

// requireMode fails the test unless the file at path has mode.
func requireMode(t *testing.T, path string, mode os.FileMode) {
	t.Helper()

	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != mode {
		t.Fatalf("%s is %v, %v, want mode %o", path, info, err, mode)
	}
}

// contentOf is the content of the file at path.
func contentOf(t *testing.T, path string) string {
	t.Helper()

	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	return string(content)
}

func TestAddTheRemote(t *testing.T) {
	ownClientConfig(t)

	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	writeConfig(t, path, "default-remote: other\nremotes:\n  other:\n    addr: https://192.0.2.1:8443\n")
	other := remoteOf(t, path, "other")

	step, a, founder := addingRemote(t, path)
	doc := json.RawMessage(`{"a":1}`)

	err := a.Target.Keeper.Save(t.Context(), a.Target.ID, "incusos", doc)
	if err != nil {
		t.Fatal(err)
	}

	err = step.Do(t.Context(), a)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}

	home := remoteOf(t, path, "home")
	requireNames(t, "addresses", home.Addrs, []string{"https://10.0.0.11:8443", founder.URL(), "https://10.0.0.13:8443"})

	if home.Protocol != "incus" || home.AuthType != api.AuthenticationMethodTLS {
		t.Fatalf("the remote home is %+v, want protocol incus and auth type tls", home)
	}

	conf, err := cliconfig.LoadConfig(path)
	if err != nil || conf.DefaultRemote != "other" || !reflect.DeepEqual(conf.Remotes["other"], other) {
		t.Fatalf("the saved configuration is %+v, %v, want the default remote and other as they were", conf, err)
	}

	certificate := filepath.Join(dir, "servercerts", "home.crt")
	requireMode(t, certificate, 0o600)
	requireMode(t, filepath.Dir(certificate), 0o700)

	if contentOf(t, certificate) != founder.Certificate() {
		t.Fatalf("%s isn't the founder's certificate", certificate)
	}

	fingerprint, err := incustls.CertFingerprintStr(founder.Certificate())
	if err != nil {
		t.Fatal(err)
	}

	kept, err := a.Target.Keeper.Load(t.Context(), fingerprint)
	if err != nil || string(kept["incusos"]) != string(doc) {
		t.Fatalf("under the certificate's fingerprint the keeper has %s, %v, want %s", kept, err, doc)
	}
}

func TestAddTheRemoteWithoutAConfiguration(t *testing.T) {
	ownClientConfig(t)

	path := filepath.Join(t.TempDir(), "incus", "config.yml")
	step, a, _ := addingRemote(t, path)

	err := step.Do(t.Context(), a)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}

	requireMode(t, path, 0o600)

	conf, err := cliconfig.LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}

	home := conf.Remotes["home"]
	home.Project, home.KeepAlive, home.LastWorkingAddr = "apps", 30, home.Addrs[1]
	conf.Remotes["home"] = home

	err = conf.SaveConfig(path)
	if err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	first := contentOf(t, path)

	err = step.Do(t.Context(), a)
	if err != nil {
		t.Fatalf("Do again: %v", err)
	}

	second := contentOf(t, path)
	if second != first {
		t.Fatalf("done again the configuration is\n%s\nwant\n%s", second, first)
	}
}

func TestAddTheRemoteLeavesAnotherClustersRemote(t *testing.T) {
	ownClientConfig(t)

	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	writeConfig(t, path, "remotes:\n  home:\n    addr: https://192.0.2.1:8443\n")
	home := remoteOf(t, path, "home")
	step, a, _ := addingRemote(t, path)

	err := step.Do(t.Context(), a)
	if !plan.IsFinal(err) {
		t.Fatalf("Do = %v, want a final error", err)
	}

	requireFails(t, err, "incus remote remove home")

	if !reflect.DeepEqual(remoteOf(t, path, "home"), home) {
		t.Fatalf("the remote home is %+v, want %+v", remoteOf(t, path, "home"), home)
	}

	_, err = os.Stat(filepath.Join(dir, "servercerts"))
	if !os.IsNotExist(err) {
		t.Fatalf("Stat(servercerts) = %v, want no certificate written", err)
	}
}

func TestAddTheRemoteKeepsAStoredCertificate(t *testing.T) {
	ownClientConfig(t)

	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	step, a, founder := addingRemote(t, path)

	err := step.Do(t.Context(), a)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}

	// Someone else's certificate is stored for the remote, at the addresses the bootstrap has.
	other := fake.NewNode(t).Certificate()
	stored := filepath.Join(dir, "servercerts", "home.crt")

	err = os.WriteFile(stored, []byte(other), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	pinned, errPinned := incustls.CertFingerprintStr(other)
	presented, errPresented := incustls.CertFingerprintStr(founder.Certificate())

	err = errors.Join(errPinned, errPresented)
	if err != nil {
		t.Fatal(err)
	}

	before := contentOf(t, path)

	err = step.Do(t.Context(), a)
	requireFails(t, err, pinned, presented, "read at "+founder.Addr(), "incus remote remove home")

	if !plan.IsFinal(err) {
		t.Fatalf("Do with another certificate stored = %v, want a final error", err)
	}

	if contentOf(t, stored) != other || contentOf(t, path) != before {
		t.Fatalf("the stored certificate and the configuration are\n%s\n%s\nwant them as they were", contentOf(t, stored), contentOf(t, path))
	}
}

func TestAddTheRemoteThroughTheRemote(t *testing.T) {
	ownClientConfig(t)

	dir := t.TempDir()
	path := filepath.Join(dir, "config.yml")
	step, a, founder := addingRemote(t, path)
	a.Target.ID, a.Target.Entries = "", []string{founder.URL()}
	writeConfig(t, path, "remotes:\n  home:\n    addr: "+founder.URL()+"\n")
	before := contentOf(t, path)

	err := step.Do(t.Context(), a)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}

	after := contentOf(t, path)
	if after != before {
		t.Fatalf("the configuration is\n%s\nwant it as it was\n%s", after, before)
	}

	_, err = os.Stat(filepath.Join(dir, "servercerts"))
	if !os.IsNotExist(err) {
		t.Fatalf("Stat(servercerts) = %v, want no certificate written", err)
	}
}
