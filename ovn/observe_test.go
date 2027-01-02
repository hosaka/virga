package ovn_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	osapi "github.com/lxc/incus-os/incus-osd/api"
	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/ovn"
)

const (
	connectionKey = "network.ovn.northbound_connection"

	// connection is the key's value with the three centrals of testdata.
	connection = "tcp:10.171.3.101:6641,tcp:10.171.3.102:6641,tcp:10.171.3.103:6641"

	// database is the southbound database the members' services have.
	database = "tcp:10.171.3.101:6642,tcp:10.171.3.102:6642,tcp:10.171.3.103:6642"

	// elsewhere is an address of no central.
	elsewhere = "10.171.3.50"

	encaps = `{"data":[["ce4353ca-646e-4367-971c-5bd0de2cfcdc","10.171.3.11"],["ff8a627f-008e-49e9-ae59-5eb16851d32c","10.171.3.12"],["3fb7e1d5-7b09-4920-b7c6-8d1cd12c7289","10.171.3.13"]],"headings":["chassis_name","ip"]}`

	// The commands of a central.
	northboundStatus = "ovs-appctl --timeout=5 -t /run/ovn/ovnnb_db.ctl cluster/status OVN_Northbound"
	southboundStatus = "ovs-appctl --timeout=5 -t /run/ovn/ovnsb_db.ctl cluster/status OVN_Southbound"
	listChassis      = "ovn-sbctl --db=unix:/run/ovn/ovnsb_db.sock --no-leader-only --timeout=10 --format=json --columns=name,hostname list Chassis"
	listEncaps       = "ovn-sbctl --db=unix:/run/ovn/ovnsb_db.sock --no-leader-only --timeout=10 --format=json --columns=chassis_name,ip list Encap"
)

// The rafts as testdata has them, from the central at .101.
var (
	northbound = ovn.Raft{Status: "cluster member", Leader: "self", Servers: []string{"tcp:10.171.3.101:6643", "tcp:10.171.3.102:6643", "tcp:10.171.3.103:6643"}}
	southbound = ovn.Raft{Status: "cluster member", Leader: "e305", Servers: []string{"tcp:10.171.3.101:6644", "tcp:10.171.3.102:6644", "tcp:10.171.3.103:6644"}}

	chassis = []ovn.Chassis{
		{Name: "ce4353ca-646e-4367-971c-5bd0de2cfcdc", Hostname: "node-1.virga.test", Addresses: []string{"10.171.3.11"}},
		{Name: "ff8a627f-008e-49e9-ae59-5eb16851d32c", Hostname: "node-2.virga.test", Addresses: []string{"10.171.3.12"}},
		{Name: "3fb7e1d5-7b09-4920-b7c6-8d1cd12c7289", Hostname: "node-3.virga.test", Addresses: []string{"10.171.3.13"}},
	}
)

// threeNodes are three members that answer as IncusOS nodes with their OVN service switched on.
func threeNodes(t *testing.T) []*fake.Node {
	t.Helper()

	nodes := fake.NewCluster(t, 3)
	for i, n := range nodes {
		name := fmt.Sprintf("node-%d", i+1)

		s := api.Server{}
		s.APIExtensions = []string{"clustering", "container_full", "instance_all_projects", "instances", "network", "network_state", "networks_all_projects", "projects"}
		s.Auth = "trusted"
		s.Environment.ServerClustered = true
		s.Environment.ServerName = name

		n.Handle("/1.0", s)
		n.Handle("/os/1.0", map[string]any{"environment": map[string]any{"hostname": name + ".virga.test"}})
		n.Handle("/os/1.0/services/ovn", osapi.ServiceOVN{Config: osapi.ServiceOVNConfig{Enabled: true, Database: database}})
	}

	nodes[0].Handle("/1.0/networks", []api.Network{})

	return nodes
}

// formed is the model of a formed cluster of nodes, node-1 first, whose centrals connection names, "" for none.
func formed(nodes []*fake.Node, connection string) *model.Cluster {
	c := model.New()
	c.Server = &model.Server{Config: map[string]string{}}

	if connection != "" {
		c.Server.Config[connectionKey] = connection
	}

	read := map[string]incusos.Node{}

	for i, n := range nodes {
		name := fmt.Sprintf("node-%d", i+1)
		c.Nodes[name] = model.Node{Address: n.Addr()}
		c.Members[name] = model.Member{Status: model.Online}
		read[name] = incusos.Node{}
	}

	c.SetPart("incusos", &incusos.State{Nodes: read})
	c.SetPart("cluster", &cluster.State{Instances: []cluster.Instance{}})

	return c
}

// newTarget is an environment's target.
func newTarget(t *testing.T) *module.Target {
	t.Helper()

	cert, key := fake.ClientCertificate(t)

	return &module.Target{Name: "test", Virtual: true, ClientCertificate: cert, ClientKey: key, Insecure: true}
}

// observe sets the part the module observes on c through target, and returns it.
func observe(t *testing.T, target *module.Target, c *model.Cluster) *ovn.State {
	t.Helper()

	part, err := ovn.Module{}.Observe(t.Context(), target, c, nil)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	c.SetPart("ovn", part)

	return ovn.From(c)
}

// nic are the devices of an instance with a NIC alone.
var nic = map[string]map[string]string{"eth0": {"type": "nic", "network": "apps"}}

// running is an instance that runs on member with address, none when "", as GET /1.0/instances?recursion=2 has it.
func running(project, name, member, address string) api.InstanceFull {
	i := api.InstanceFull{
		Instance: api.Instance{Project: project, Name: name, Location: member, Status: "Running", ExpandedDevices: nic},
		State:    &api.InstanceState{Network: map[string]api.InstanceStateNetwork{}},
	}

	if address != "" {
		i.State.Network["eth0"] = api.InstanceStateNetwork{Addresses: []api.InstanceStateNetworkAddress{{Address: address, Scope: "global"}}}
	}

	return i
}

// stopped is i once it was stopped.
func stopped(i api.InstanceFull) api.InstanceFull {
	i.Status, i.State = "Stopped", nil

	return i
}

// with has node list instances, and c have them as the cluster module read them.
func with(node *fake.Node, c *model.Cluster, instances ...api.InstanceFull) *model.Cluster {
	node.Handle("/1.0/instances", instances)

	read := []cluster.Instance{}
	for _, i := range instances {
		read = append(read, cluster.Instance{Project: i.Project, Name: i.Name, Member: i.Location, Status: i.Status})
	}

	cluster.From(c).Instances = read

	return c
}

// theCentrals are the instances of the three centrals, one on each member.
func theCentrals() []api.InstanceFull {
	return []api.InstanceFull{
		running("default", "ovn-1", "node-1", "10.171.3.101"),
		running("default", "ovn-2", "node-2", "10.171.3.102"),
		running("infra", "ovn-3", "node-3", "10.171.3.103"),
	}
}

// commands are what the centrals of a test ran, by instance.
type commands struct {
	mu  sync.Mutex
	ran map[string][]string
}

// in are the commands instance ran, in order.
func (c *commands) in(instance string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()

	return slices.Clone(c.ran[instance])
}

// serveCentrals has node answer the commands of the three centrals as testdata has them, and those of answers, by instance and command, in their place.
func serveCentrals(t *testing.T, node *fake.Node, answers map[string]map[string]string) *commands {
	t.Helper()

	c := &commands{ran: map[string][]string{}}
	recordings := map[string]string{
		northboundStatus: recorded(t, "leader-nb.txt"),
		southboundStatus: recorded(t, "follower-sb.txt"),
		listChassis:      recorded(t, "chassis.json"),
		listEncaps:       encaps,
	}

	for _, i := range theCentrals() {
		node.Exec(i.Project, i.Name, func(command []string) (int, string, string) {
			line := strings.Join(command, " ")

			c.mu.Lock()
			c.ran[i.Name] = append(c.ran[i.Name], line)
			c.mu.Unlock()

			answer, own := answers[i.Name][line]
			if !own {
				answer = recordings[line]
			}

			if answer == "" {
				return 1, "", "no such command: " + line
			}

			return 0, answer, ""
		})
	}

	return c
}

// asked are the requests that node saw with path in them.
func asked(node *fake.Node, path string) []string {
	return slices.DeleteFunc(node.Requests(), func(r string) bool { return !strings.Contains(r, path) })
}

// requireRecorded fails the test unless a record gives the module's part of c back as it is.
func requireRecorded(t *testing.T, c *model.Cluster) {
	t.Helper()

	data, err := json.Marshal(ovn.From(c))
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}

	decoded, err := ovn.Module{}.DecodePart(data)
	if err != nil || !reflect.DeepEqual(decoded, ovn.From(c)) {
		t.Errorf("DecodePart(%s) = %+v, %v, want the part", data, decoded, err)
	}
}

// nodesRead are the nodes as threeNodes have them.
func nodesRead() map[string]ovn.Node {
	on := ovn.Service{Enabled: true, Database: database}

	return map[string]ovn.Node{
		"node-1": {Hostname: "node-1.virga.test", Service: on},
		"node-2": {Hostname: "node-2.virga.test", Service: on},
		"node-3": {Hostname: "node-3.virga.test", Service: on},
	}
}

func TestObserve(t *testing.T) {
	nodes := threeNodes(t)
	nodes[1].Handle("/os/1.0/services/ovn", osapi.ServiceOVN{Config: osapi.ServiceOVNConfig{Database: database, TunnelAddress: "10.171.3.12", TunnelProtocol: "geneve"}})
	ran := serveCentrals(t, nodes[0], nil)

	serveNetworks(nodes[0], incus{
		networks: []api.Network{
			network("team", "web", "ovn", api.ConfigMap{"network": "lan"}),
			network("default", "apps", "ovn", api.ConfigMap{"network": "lan"}),
			network("default", "lan", "physical", api.ConfigMap{"parent": "uplink"}),
			network("default", "unused", "physical", api.ConfigMap{"parent": "spare"}),
		},
		statuses: map[string]string{"team/web on node-3": "Unknown"},
		ports:    map[string][]string{"uplink on node-1": {"eth0", "incusovn4a"}, "uplink on node-2": {"eth0"}, "uplink on node-3": {"eth0", "incusovn4a"}},
	})

	c := with(nodes[0], formed(nodes, connection), append(theCentrals(), running("default", "app", "node-1", elsewhere))...)
	got := observe(t, newTarget(t), c)

	read := nodesRead()
	read["node-2"] = ovn.Node{Hostname: "node-2.virga.test", Service: ovn.Service{Database: database, TunnelAddress: "10.171.3.12", TunnelProtocol: "geneve"}}

	want := &ovn.State{
		Connection: connection,
		Centrals: []ovn.Central{
			{Address: "10.171.3.101", Project: "default", Instance: "ovn-1", Member: "node-1", Northbound: northbound, Southbound: southbound},
			{Address: "10.171.3.102", Project: "default", Instance: "ovn-2", Member: "node-2", Northbound: northbound, Southbound: southbound},
			{Address: "10.171.3.103", Project: "infra", Instance: "ovn-3", Member: "node-3", Northbound: northbound, Southbound: southbound},
		},
		Chassis: chassis,
		Nodes:   read,
		Networks: []ovn.Network{
			{Project: "default", Name: "apps", Status: "Created", Uplink: "lan", Members: map[string]ovn.NetworkOn{"node-1": {Status: "Created"}, "node-2": {Status: "Created", PortMissing: true}, "node-3": {Status: "Created"}}},
			{Project: "team", Name: "web", Status: "Created", Uplink: "lan", Members: map[string]ovn.NetworkOn{"node-1": {Status: "Created"}, "node-2": {Status: "Created", PortMissing: true}, "node-3": {Status: "Unknown"}}},
		},
	}

	if !reflect.DeepEqual(got, want) {
		t.Errorf("the part is\n%+v\nwant\n%+v", got, want)
	}

	requireRecorded(t, c)

	searches := slices.DeleteFunc(asked(nodes[0], "/1.0/instances"), func(r string) bool { return strings.HasPrefix(r, "POST ") })
	if len(searches) != 1 || !strings.Contains(searches[0], "recursion=2") {
		t.Errorf("the requests for instances are %v, want one list with every state", searches)
	}

	for instance, want := range map[string][]string{
		"ovn-1": {northboundStatus, southboundStatus, listChassis, listEncaps},
		"ovn-2": {northboundStatus, southboundStatus},
		"ovn-3": {northboundStatus, southboundStatus},
	} {
		if !slices.Equal(ran.in(instance), want) {
			t.Errorf("%s ran %q, want %q", instance, ran.in(instance), want)
		}
	}

	requests := []string{"GET /1.0/networks?all-projects=true&recursion=1"}
	for _, member := range []string{"node-1", "node-2", "node-3"} {
		requests = append(requests,
			"GET /1.0/networks/apps?project=default&target="+member,
			"GET /1.0/networks/web?project=team&target="+member,
			"GET /1.0/networks/lan?target="+member,
			"GET /1.0/networks/uplink/state?target="+member,
		)
	}

	requireRequests(t, nodes[0], requests)
}

func TestObserveWithoutTheKey(t *testing.T) {
	nodes := threeNodes(t)
	c := with(nodes[0], formed(nodes, ""), theCentrals()...)
	got := observe(t, newTarget(t), c)

	want := &ovn.State{Centrals: []ovn.Central{}, Chassis: []ovn.Chassis{}, Nodes: nodesRead(), Networks: []ovn.Network{}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the part is %+v, want the nodes alone, %+v", got, want)
	}

	requireRecorded(t, c)

	if len(asked(nodes[0], " /1.0")) != 0 {
		t.Errorf("Incus was asked %v, want nothing", asked(nodes[0], " /1.0"))
	}
}

func TestUnclustered(t *testing.T) {
	nodes := threeNodes(t)
	c := with(nodes[0], formed(nodes, connection), theCentrals()...)
	c.Server, c.Members = nil, map[string]model.Member{}

	got := observe(t, newTarget(t), c)

	want := &ovn.State{Centrals: []ovn.Central{}, Chassis: []ovn.Chassis{}, Nodes: nodesRead(), Networks: []ovn.Network{}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the part is %+v, want the nodes alone, %+v", got, want)
	}

	if len(asked(nodes[0], " /1.0")) != 0 {
		t.Errorf("Incus was asked %v, want nothing", asked(nodes[0], " /1.0"))
	}
}

func TestObserveAKeyThatDoesNotParse(t *testing.T) {
	nodes := threeNodes(t)
	serveNetworks(nodes[0], incus{networks: []api.Network{network("default", "apps", "ovn", api.ConfigMap{"network": "none"})}})

	c := with(nodes[0], formed(nodes, "tcp:10.171.3.101:6641,10.171.3.102"), theCentrals()...)
	got := observe(t, newTarget(t), c)

	if !strings.Contains(got.Unread, connectionKey) || !strings.Contains(got.Unread, `"10.171.3.102"`) || got.ChassisUnread != got.Unread {
		t.Errorf("unread is %q, the chassis' %q, want both to quote the entry", got.Unread, got.ChassisUnread)
	}

	if len(got.Centrals) != 0 || got.Outside || len(got.Networks) != 1 || !reflect.DeepEqual(got.Nodes, nodesRead()) {
		t.Errorf("the part is %+v, want no central, and the nodes and the network read", got)
	}

	requireRecorded(t, c)

	if len(asked(nodes[0], "/1.0/instances")) != 0 {
		t.Errorf("the requests for instances are %v, want none", asked(nodes[0], "/1.0/instances"))
	}
}

// requireNotRunning fails the test unless central has unread as the reason for itself and both rafts.
func requireNotRunning(t *testing.T, central ovn.Central, unread string) {
	t.Helper()

	want := ovn.Raft{Unread: unread}
	if central.Unread != unread || !reflect.DeepEqual(central.Northbound, want) || !reflect.DeepEqual(central.Southbound, want) {
		t.Errorf("the central is %+v, want it and both rafts unread with %q", central, unread)
	}
}

func TestObserveACentralThatIsDown(t *testing.T) {
	const down = "no running instance has the address 10.171.3.103"

	nodes := threeNodes(t)
	ran := serveCentrals(t, nodes[0], nil)
	target := newTarget(t)
	three := theCentrals()

	got := observe(t, target, with(nodes[0], formed(nodes, connection), three[0], three[1], stopped(three[2])))
	requireNotRunning(t, got.Centrals[2], down)

	if got.Centrals[2].Instance != "" || got.Outside || !reflect.DeepEqual(got.Centrals[1].Northbound, northbound) || !reflect.DeepEqual(got.Chassis, chassis) {
		t.Errorf("the part is %+v, want the third central in no instance and the rest read", got)
	}

	// The run saw it while it ran.
	target.Earlier = with(nodes[0], formed(nodes, connection), three...)
	observe(t, target, target.Earlier)

	three[0].Location = "node-2"

	// The second time the earlier observation is one that found it stopped.
	for range 2 {
		searches, commands := len(asked(nodes[0], "GET /1.0/instances")), len(ran.in("ovn-3"))
		c := with(nodes[0], formed(nodes, connection), three[0], three[1], stopped(three[2]))
		got = observe(t, target, c)
		target.Earlier = c

		requireNotRunning(t, got.Centrals[2], down)

		if got.Centrals[2].Project != "infra" || got.Centrals[2].Instance != "ovn-3" || got.Centrals[2].Member != "node-3" || got.Centrals[0].Member != "node-2" || got.Outside {
			t.Errorf("the centrals are %+v, want each in its instance, where that is now", got.Centrals)
		}

		if len(asked(nodes[0], "GET /1.0/instances")) != searches || len(ran.in("ovn-3")) != commands {
			t.Error("the instances were asked for again, or a command ran in the stopped central")
		}
	}

	// Another key may name other centrals.
	reordered := "tcp:10.171.3.103:6641,tcp:10.171.3.102:6641,tcp:10.171.3.101:6641"

	got = observe(t, target, with(nodes[0], formed(nodes, reordered), three[0], three[1], stopped(three[2])))
	if got.Centrals[0].Address != "10.171.3.103" || got.Centrals[0].Instance != "" || got.Centrals[2].Instance != "ovn-1" {
		t.Errorf("with another key the centrals are %+v, want them looked for again", got.Centrals)
	}

	// One that was deleted is looked for again too.
	got = observe(t, target, with(nodes[0], formed(nodes, connection), three[0], three[1]))
	if got.Centrals[2].Instance != "" || got.Centrals[2].Unread != down {
		t.Errorf("without its instance the third central is %+v, want it in none", got.Centrals[2])
	}
}

func TestObserveCentralsOutside(t *testing.T) {
	const (
		nowhere = "no running instance has the address 10.171.3.101"
		all     = "10.171.3.101 or 10.171.3.102 or 10.171.3.103"
		one     = "default/vm runs and shows no address, so it may have " + all + ". Stop it, or have Incus see its address, as with the incus-agent in a virtual machine"
		several = "default/vm and team/starting run and show no address, so one of them may have " + all + ". Stop them, or have Incus see their addresses, as with the incus-agent in a virtual machine"
	)

	app := running("default", "app", "node-1", elsewhere)
	vm, starting := running("default", "vm", "node-1", ""), running("team", "starting", "node-2", "")
	three := theCentrals()

	offline := running("default", "offline", "node-1", "")
	offline.ExpandedDevices = nil

	for _, tc := range []struct {
		name      string
		instances []api.InstanceFull
		reason    string // why the first central is unread
		outside   bool
	}{
		{"in no instance", []api.InstanceFull{app, stopped(vm)}, nowhere, true},
		{"one instance has no NIC", []api.InstanceFull{app, offline}, nowhere, true},
		{"one instance shows no address", []api.InstanceFull{app, offline, vm}, one, false},
		{"two show none", []api.InstanceFull{starting, app, vm}, several, false},
		{"one is in an instance", []api.InstanceFull{app, three[1]}, nowhere, false},
		{"one is, and another instance shows no address", []api.InstanceFull{vm, three[1]}, nowhere, false},
		{"no instance runs", []api.InstanceFull{stopped(three[0]), stopped(three[1])}, nowhere, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nodes := threeNodes(t)
			serveCentrals(t, nodes[0], nil)

			got := observe(t, newTarget(t), with(nodes[0], formed(nodes, connection), tc.instances...))
			requireNotRunning(t, got.Centrals[0], tc.reason)

			if got.Outside != tc.outside || len(got.Centrals) != 3 {
				t.Errorf("outside is %t with %d centrals, want %t with 3", got.Outside, len(got.Centrals), tc.outside)
			}
		})
	}
}

// The run saw the centrals before they stopped, so an instance that shows no address is none of them.
func TestObserveStoppedCentralsBesideASilentInstance(t *testing.T) {
	nodes := threeNodes(t)
	serveCentrals(t, nodes[0], nil)
	target := newTarget(t)
	three := theCentrals()

	target.Earlier = with(nodes[0], formed(nodes, connection), three...)
	observe(t, target, target.Earlier)

	got := observe(t, target, with(nodes[0], formed(nodes, connection), stopped(three[0]), stopped(three[1]), stopped(three[2]), running("default", "vm", "node-1", "")))
	requireNotRunning(t, got.Centrals[0], "no running instance has the address 10.171.3.101")

	if got.Centrals[0].Instance != "ovn-1" || got.Outside {
		t.Errorf("the part is %+v, want each central in its instance", got)
	}
}

func TestObserveCentralsThatArentKnown(t *testing.T) {
	nodes := threeNodes(t)
	three := theCentrals()

	c := formed(nodes, connection)
	cluster.From(c).Unread = "boom"

	got := observe(t, newTarget(t), c)
	requireNotRunning(t, got.Centrals[1], "the instances weren't read: boom")

	if got.Outside || got.Unread != "" || got.ChassisUnread == "" || len(asked(nodes[0], "/1.0/instances")) != 0 {
		t.Errorf("the part is %+v after %v, want the reason on each central and nothing asked", got, asked(nodes[0], "/1.0/instances"))
	}

	c = with(nodes[0], formed(nodes, connection), three...)
	nodes[0].HandleFunc("/1.0/instances", func(*http.Request) (int, any) { return http.StatusInternalServerError, "boom" })

	got = observe(t, newTarget(t), c)
	requireNotRunning(t, got.Centrals[2], "boom")

	serveCentrals(t, nodes[0], nil)

	twin := running("a", "twin", "node-1", "10.171.3.103")

	got = observe(t, newTarget(t), with(nodes[0], formed(nodes, connection), append(three, twin)...))
	requireNotRunning(t, got.Centrals[2], "several instances have the address 10.171.3.103: a/twin and infra/ovn-3")
}

func TestObserveRaftsThatArentRead(t *testing.T) {
	const starting = "ovs-appctl: cannot connect to \"/run/ovn/ovnnb_db.ctl\" (No such file or directory)"

	nodes := threeNodes(t)
	serveCentrals(t, nodes[0], map[string]map[string]string{"ovn-3": {southboundStatus: "nonsense\n"}})
	nodes[0].HandleFunc("/1.0/instances/ovn-1/exec", func(*http.Request) (int, any) { return http.StatusBadRequest, "Command not found" })
	nodes[0].Exec("default", "ovn-2", func(command []string) (int, string, string) {
		if strings.Join(command, " ") == northboundStatus {
			return 1, "", "a warning\n" + starting + "\n"
		}

		return 2, "", ""
	})

	got := observe(t, newTarget(t), with(nodes[0], formed(nodes, connection), theCentrals()...))

	for i, want := range [][2]ovn.Raft{
		{{Unread: "ovs-appctl: Command not found"}, {Unread: "ovs-appctl: Command not found"}},
		{{Unread: "a warning, " + starting}, {Unread: "ovs-appctl ended with exit code 2"}},
		{northbound, {Unread: "no status in the answer: nonsense"}},
	} {
		central := got.Centrals[i]
		if central.Unread != "" || !reflect.DeepEqual(central.Northbound, want[0]) || !reflect.DeepEqual(central.Southbound, want[1]) {
			t.Errorf("central %d is %+v, want its instance known and the rafts %+v", i+1, central, want)
		}
	}

	if len(got.Chassis) != 0 || got.ChassisUnread != "no central that was read has a leader of its southbound database" {
		t.Errorf("the chassis are %+v, unread %q, want none for want of a leader", got.Chassis, got.ChassisUnread)
	}
}

func TestACentralThatHangs(t *testing.T) {
	saved := module.RequestTimeout

	t.Cleanup(func() { module.RequestTimeout = saved })

	module.RequestTimeout = time.Second

	nodes := threeNodes(t)
	serveCentrals(t, nodes[0], nil)
	nodes[0].HandleFunc("/1.0/instances/ovn-2/exec", func(r *http.Request) (int, any) {
		<-r.Context().Done()

		return http.StatusInternalServerError, "gone"
	})

	got := observe(t, newTarget(t), with(nodes[0], formed(nodes, connection), theCentrals()...))

	for _, raft := range []ovn.Raft{got.Centrals[1].Northbound, got.Centrals[1].Southbound} {
		if !strings.Contains(raft.Unread, "took over 1s") {
			t.Errorf("the central that hangs has the raft %+v, want why it wasn't read", raft)
		}
	}

	if !reflect.DeepEqual(got.Centrals[2].Southbound, southbound) || !reflect.DeepEqual(got.Chassis, chassis) {
		t.Errorf("the part is %+v, want the other centrals and the chassis read", got)
	}
}

func TestTheChassisComeFromACentralWithALeader(t *testing.T) {
	nodes := threeNodes(t)
	ran := serveCentrals(t, nodes[0], map[string]map[string]string{"ovn-1": {southboundStatus: recorded(t, "without-majority-sb.txt")}})

	got := observe(t, newTarget(t), with(nodes[0], formed(nodes, connection), theCentrals()...))
	if !reflect.DeepEqual(got.Chassis, chassis) || got.ChassisUnread != "" {
		t.Errorf("the chassis are %+v, unread %q, want %+v", got.Chassis, got.ChassisUnread, chassis)
	}

	for instance, want := range map[string][]string{
		"ovn-1": {northboundStatus, southboundStatus},
		"ovn-2": {northboundStatus, southboundStatus, listChassis, listEncaps},
		"ovn-3": {northboundStatus, southboundStatus},
	} {
		if !slices.Equal(ran.in(instance), want) {
			t.Errorf("%s ran %q, want %q", instance, ran.in(instance), want)
		}
	}
}

func TestObserveChassis(t *testing.T) {
	for _, tc := range []struct {
		name            string
		chassis, encaps string
		want            []ovn.Chassis
		unread          string
	}{
		{
			"by host name, then name",
			`{"data":[["b","node-1"],["c","node-0"],["a","node-1"]],"headings":["name","hostname"]}`,
			`{"data":[["a","10.0.0.2"],["a","10.0.0.1"],["a","10.0.0.2"],["b",["set",["10.0.0.4","10.0.0.3"]]],["gone","10.0.0.9"]],"headings":["chassis_name","ip"]}`,
			[]ovn.Chassis{
				{Name: "c", Hostname: "node-0", Addresses: []string{}},
				{Name: "a", Hostname: "node-1", Addresses: []string{"10.0.0.1", "10.0.0.2"}},
				{Name: "b", Hostname: "node-1", Addresses: []string{"10.0.0.3", "10.0.0.4"}},
			},
			"",
		},
		{"none", `{"data":[],"headings":["name","hostname"]}`, `{"data":[],"headings":["chassis_name","ip"]}`, []ovn.Chassis{}, ""},
		{"no JSON", "nonsense", encaps, []ovn.Chassis{}, "the table Chassis: "},
		{"another shape", `{"data":[["a"]],"headings":["name"]}`, encaps, []ovn.Chassis{}, "the table Chassis: a row has 1 columns and not 2"},
		{"no encaps", recorded(t, "chassis.json"), `{"data":[["a",7]],"headings":["chassis_name","ip"]}`, []ovn.Chassis{}, "the table Encap: "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nodes := threeNodes(t)
			serveCentrals(t, nodes[0], map[string]map[string]string{"ovn-1": {listChassis: tc.chassis, listEncaps: tc.encaps}})

			c := with(nodes[0], formed(nodes, connection), theCentrals()...)

			got := observe(t, newTarget(t), c)
			if !reflect.DeepEqual(got.Chassis, tc.want) || (got.ChassisUnread == "") != (tc.unread == "") || !strings.HasPrefix(got.ChassisUnread, tc.unread) {
				t.Errorf("the chassis are %+v, unread %q, want %+v, unread %q", got.Chassis, got.ChassisUnread, tc.want, tc.unread)
			}

			requireRecorded(t, c)
		})
	}
}

func TestObserveChassisOnceTheLeaderIsGone(t *testing.T) {
	nodes := threeNodes(t)
	serveCentrals(t, nodes[0], nil)
	nodes[0].Exec("default", "ovn-1", func(command []string) (int, string, string) {
		if command[0] == "ovs-appctl" {
			return 0, recorded(t, "leader-sb.txt"), ""
		}

		return 1, "", recorded(t, "sbctl-without-a-leader.stderr")
	})

	got := observe(t, newTarget(t), with(nodes[0], formed(nodes, connection), theCentrals()...))
	if len(got.Chassis) != 0 || got.ChassisUnread != "ovn-sbctl: unix:/run/ovn/ovnsb_db.sock: database connection failed ()" {
		t.Errorf("the chassis are %+v, unread %q, want what ovn-sbctl said", got.Chassis, got.ChassisUnread)
	}
}

func TestObserveNodes(t *testing.T) {
	nodes := threeNodes(t)
	nodes[1].HandleFunc("/os/1.0/services/ovn", func(*http.Request) (int, any) { return http.StatusInternalServerError, "boom" })

	c := formed(nodes, "")
	incusos.From(c).Nodes["node-3"] = incusos.Node{Unread: "no route to node-3"}
	got := observe(t, newTarget(t), c).Nodes

	if !reflect.DeepEqual(got["node-1"], nodesRead()["node-1"]) {
		t.Errorf("node-1 is %+v, want it read", got["node-1"])
	}

	if got["node-2"].Hostname != "node-2.virga.test" || !strings.Contains(got["node-2"].Unread, "boom") || got["node-2"].Service != (ovn.Service{}) {
		t.Errorf("node-2 is %+v, want its host name and why its service wasn't read", got["node-2"])
	}

	if got["node-3"] != (ovn.Node{Unread: "no route to node-3"}) || len(nodes[2].Requests()) != 0 {
		t.Errorf("node-3 is %+v after %v, want incusos's reason and nothing asked", got["node-3"], nodes[2].Requests())
	}
}

func TestAServicesKeyStaysOut(t *testing.T) {
	const marker = "PRIVATE-OVN"

	nodes := threeNodes(t)
	nodes[0].Handle("/os/1.0/services/ovn", osapi.ServiceOVN{Config: osapi.ServiceOVNConfig{Enabled: true, Database: database, TLSClientKey: marker}})
	// One whose service doesn't decode, with the key beside what is wrong.
	nodes[1].Handle("/os/1.0/services/ovn", map[string]any{"config": map[string]any{"tls_client_key": marker, "enabled": marker}})

	target := newTarget(t)

	run, err := engine.Start(engine.Options{StateDir: t.TempDir(), Target: target})
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = run.Close() })

	c := formed(nodes, "")
	got := observe(t, target, c).Nodes

	if !got["node-1"].Service.TLS || got["node-3"].Service.TLS || got["node-2"].Unread == "" {
		t.Errorf("the nodes are %+v, want TLS on node-1 alone and node-2 unread", got)
	}

	encoded, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}

	written, err := os.ReadFile(filepath.Join(run.Dir, "log"))
	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(written), "/os/1.0/services/ovn 200") {
		t.Errorf("the run's log is\n%s\nwant the request for the service in it", written)
	}

	if strings.Contains(string(encoded)+string(written), marker) {
		t.Errorf("the service's key is in the model or the run's log:\n%s\n%s", encoded, written)
	}
}
