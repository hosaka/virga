package ovn_test

import (
	"cmp"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/ovn"
)

// network is a managed network that is Created in the cluster.
func network(project, name, kind string, config api.ConfigMap) api.Network {
	return api.Network{NetworkPut: api.NetworkPut{Config: config}, Project: project, Name: name, Type: kind, Managed: true, Status: "Created"}
}

// in is n with status in the cluster.
func in(n api.Network, status string) api.Network {
	n.Status = status

	return n
}

// incus is what a clustered Incus has of its networks.
type incus struct {
	networks  []api.Network
	statuses  map[string]string   // of a network on a member that isn't Created there, by "default/apps on node-1"
	ports     map[string][]string // the devices in a native bridge on a member, by "uplink on node-1"
	filtering bool                // the bridges filter VLANs
}

// serveNetworks has node answer for i's networks as Incus does in a cluster: only a network's own GET with a target has its status and its parent on that member.
func serveNetworks(node *fake.Node, i incus) {
	listed := make([]api.Network, len(i.networks))

	for n, network := range i.networks {
		listed[n] = network
		listed[n].Config = maps.Clone(network.Config)
		delete(listed[n].Config, "parent")

		node.HandleFunc("/1.0/networks/"+network.Name, func(r *http.Request) (int, any) {
			project, target := cmp.Or(r.URL.Query().Get("project"), "default"), r.URL.Query().Get("target")

			at := slices.IndexFunc(i.networks, func(n api.Network) bool { return n.Project == project && n.Name == network.Name })
			if at < 0 || target == "" {
				return http.StatusNotFound, "Network not found"
			}

			own := i.networks[at]

			status, set := i.statuses[project+"/"+own.Name+" on "+target]
			if set {
				own.Status = status
			}

			return http.StatusOK, own
		})

		bridge := network.Name
		if network.Type == "physical" {
			bridge = network.Config["parent"]
		}

		node.HandleFunc("/1.0/networks/"+bridge+"/state", func(r *http.Request) (int, any) {
			devices, native := i.ports[bridge+" on "+r.URL.Query().Get("target")]
			if !native {
				return http.StatusOK, api.NetworkState{}
			}

			return http.StatusOK, api.NetworkState{Bridge: &api.NetworkStateBridge{UpperDevices: devices, VLANFiltering: i.filtering}}
		})
	}

	node.Handle("/1.0/networks", listed)
}

// requireRequests fails the test unless the requests for networks that node saw are want, in any order and with their parameters in any.
func requireRequests(t *testing.T, node *fake.Node, want []string) {
	t.Helper()

	var got []string

	for _, r := range asked(node, "/1.0/networks") {
		path, query, _ := strings.Cut(r, "?")

		values, err := url.ParseQuery(query)
		if err != nil {
			t.Fatal(err)
		}

		got = append(got, path+"?"+values.Encode())
	}

	slices.Sort(got)
	slices.Sort(want)

	if !slices.Equal(got, want) {
		t.Errorf("the requests for networks are\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// alone is c with node-1 as its only member online.
func alone(c *model.Cluster) *model.Cluster {
	c.Members["node-2"] = model.Member{Status: model.Offline}
	c.Members["node-3"] = model.Member{Status: model.Evacuated}

	return c
}

func TestNetworkPorts(t *testing.T) {
	const (
		created = "Created"
		br0     = "GET /1.0/networks/br0/state?target=node-1"
	)

	there, missing := ovn.NetworkOn{Status: created}, ovn.NetworkOn{Status: created, PortMissing: true}
	apps := network("default", "apps", "ovn", api.ConfigMap{"network": "lan"})
	web := network("default", "web", "ovn", api.ConfigMap{"network": "dmz"})

	lan := func(config api.ConfigMap) api.Network { return network("default", "lan", "physical", config) }
	dmz := func(config api.ConfigMap) api.Network { return network("default", "dmz", "physical", config) }
	on := func(devices ...string) map[string][]string { return map[string][]string{"br0 on node-1": devices} }

	for _, tc := range []struct {
		name  string
		incus incus
		want  map[string]ovn.NetworkOn // by the OVN network's name
		reads []string                 // the states that are read
	}{
		{
			"the port is there",
			incus{networks: []api.Network{apps, lan(api.ConfigMap{"parent": "br0"})}, ports: on("eth0", "incusovn1a")},
			map[string]ovn.NetworkOn{"apps": there},
			[]string{br0},
		},
		{
			"no port",
			incus{networks: []api.Network{apps, lan(api.ConfigMap{"parent": "br0"})}, ports: on("eth0", "incusovn1", "incusovn1b", "vethincusovn1a")},
			map[string]ovn.NetworkOn{"apps": missing},
			[]string{br0},
		},
		{
			"a parent that is no bridge",
			incus{networks: []api.Network{apps, lan(api.ConfigMap{"parent": "br0"})}},
			map[string]ovn.NetworkOn{"apps": there},
			[]string{br0},
		},
		{
			"two uplinks on one bridge with one port",
			incus{networks: []api.Network{apps, web, lan(api.ConfigMap{"parent": "br0"}), dmz(api.ConfigMap{"parent": "br0"})}, ports: on("eth0", "incusovn1a")},
			map[string]ovn.NetworkOn{"apps": missing, "web": missing},
			[]string{br0},
		},
		{
			"two uplinks on one bridge with two ports",
			incus{networks: []api.Network{apps, web, lan(api.ConfigMap{"parent": "br0"}), dmz(api.ConfigMap{"parent": "br0"})}, ports: on("incusovn1a", "incusovn12a")},
			map[string]ovn.NetworkOn{"apps": there, "web": there},
			[]string{br0},
		},
		{
			"an uplink of the type bridge",
			incus{networks: []api.Network{network("default", "apps", "ovn", api.ConfigMap{"network": "br0"}), network("default", "br0", "bridge", nil)}, ports: on("eth0")},
			map[string]ovn.NetworkOn{"apps": missing},
			[]string{br0},
		},
		{
			"a VLAN of a bridge that filters them",
			incus{networks: []api.Network{apps, lan(api.ConfigMap{"parent": "br0", "vlan": "100"})}, ports: on("eth0"), filtering: true},
			map[string]ovn.NetworkOn{"apps": missing},
			[]string{br0},
		},
		{
			"a VLAN of a bridge that doesn't, beside an uplink without one",
			incus{networks: []api.Network{apps, web, lan(api.ConfigMap{"parent": "br0", "vlan": "100"}), dmz(api.ConfigMap{"parent": "br0"})}, ports: on("eth0")},
			map[string]ovn.NetworkOn{"apps": there, "web": missing},
			[]string{br0},
		},
		{
			"another VLAN's network whose creation failed",
			incus{networks: []api.Network{apps, in(web, "Errored"), lan(api.ConfigMap{"parent": "br0", "vlan": "10"}), dmz(api.ConfigMap{"parent": "br0", "vlan": "20"})}, statuses: map[string]string{"default/web on node-1": "Pending"}, ports: on("eth0", "incusovn1a"), filtering: true},
			map[string]ovn.NetworkOn{"apps": there, "web": {Status: "Pending"}},
			[]string{br0},
		},
		{
			"a network whose creation failed, alone on its uplink",
			incus{networks: []api.Network{in(web, "Errored"), dmz(api.ConfigMap{"parent": "br0"})}, ports: on("eth0")},
			map[string]ovn.NetworkOn{"web": {Status: "Errored"}},
			nil,
		},
		{
			"a network that is still being created, beside one without its port",
			incus{networks: []api.Network{apps, in(network("default", "web", "ovn", api.ConfigMap{"network": "lan"}), "Pending"), lan(api.ConfigMap{"parent": "br0"})}, ports: on("eth0")},
			map[string]ovn.NetworkOn{"apps": missing, "web": {Status: "Pending"}},
			[]string{br0},
		},
		{
			"a network the list has as unavailable",
			incus{networks: []api.Network{in(apps, "Unavailable"), lan(api.ConfigMap{"parent": "br0"})}, ports: on("eth0")},
			map[string]ovn.NetworkOn{"apps": {Status: "Unavailable", PortMissing: true}},
			[]string{br0},
		},
		{
			"a parent that is none, and one that is unset",
			incus{networks: []api.Network{apps, web, lan(api.ConfigMap{"parent": "none"}), dmz(api.ConfigMap{})}},
			map[string]ovn.NetworkOn{"apps": there, "web": there},
			nil,
		},
		{
			"no uplink",
			incus{networks: []api.Network{network("default", "apps", "ovn", api.ConfigMap{"network": "none"}), network("default", "web", "ovn", api.ConfigMap{"parent": "apps"}), lan(api.ConfigMap{"parent": "br0"})}},
			map[string]ovn.NetworkOn{"apps": there, "web": there},
			nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nodes := threeNodes(t)
			serveNetworks(nodes[0], tc.incus)

			got := map[string]ovn.NetworkOn{}

			for _, n := range observe(t, newTarget(t), alone(formed(nodes, connection))).Networks {
				if len(n.Members) != 1 {
					t.Errorf("%s has the members %v, want the one online", n.Name, n.Members)
				}

				got[n.Name] = n.Members["node-1"]
			}

			if !maps.Equal(got, tc.want) {
				t.Errorf("the networks on node-1 are %+v, want %+v", got, tc.want)
			}

			reads := slices.DeleteFunc(asked(nodes[0], "/state"), func(r string) bool { return !strings.Contains(r, "/1.0/networks/") })
			if !slices.Equal(reads, tc.reads) {
				t.Errorf("the states read are %v, want %v", reads, tc.reads)
			}
		})
	}
}

func TestNetworksThatArentRead(t *testing.T) {
	refused := func(*http.Request) (int, any) { return http.StatusInternalServerError, "boom" }
	i := incus{
		networks: []api.Network{
			network("default", "apps", "ovn", api.ConfigMap{"network": "lan"}),
			in(network("default", "failed", "ovn", api.ConfigMap{"network": "lan"}), "Errored"),
			network("default", "inner", "ovn", api.ConfigMap{"network": "none"}),
			network("default", "lan", "physical", api.ConfigMap{"parent": "br0"}),
		},
		statuses: map[string]string{"default/apps on node-1": "Unavailable"},
		ports:    map[string][]string{"br0 on node-1": {"eth0"}},
	}

	for _, tc := range []struct {
		name, path string
		apps       ovn.NetworkOn
	}{
		{"nothing fails", "/none", ovn.NetworkOn{Status: "Unavailable", PortMissing: true}},
		{"its own GET", "/1.0/networks/apps", ovn.NetworkOn{PortMissing: true, Unread: "boom"}},
		{"its uplink's", "/1.0/networks/lan", ovn.NetworkOn{Status: "Unavailable", Unread: "its uplink lan: boom"}},
		{"the bridge's state", "/1.0/networks/br0/state", ovn.NetworkOn{Status: "Unavailable", Unread: "its uplink's bridge br0: boom"}},
	} {
		nodes := threeNodes(t)
		serveNetworks(nodes[0], i)
		nodes[0].HandleFunc(tc.path, refused)

		s := observe(t, newTarget(t), alone(formed(nodes, connection)))
		want := []ovn.Network{
			{Project: "default", Name: "apps", Status: "Created", Uplink: "lan", Members: map[string]ovn.NetworkOn{"node-1": tc.apps}},
			{Project: "default", Name: "failed", Status: "Errored", Uplink: "lan", Members: map[string]ovn.NetworkOn{"node-1": {Status: "Errored"}}},
			{Project: "default", Name: "inner", Status: "Created", Uplink: "none", Members: map[string]ovn.NetworkOn{"node-1": {Status: "Created"}}},
		}

		if !reflect.DeepEqual(s.Networks, want) || s.NetworksUnread != "" {
			t.Errorf("%s: the networks are %+v, unread %q, want %+v", tc.name, s.Networks, s.NetworksUnread, want)
		}
	}

	nodes := threeNodes(t)
	nodes[0].HandleFunc("/1.0/networks", refused)

	s := observe(t, newTarget(t), formed(nodes, connection))
	if len(s.Networks) != 0 || s.Networks == nil || s.NetworksUnread != "boom" {
		t.Errorf("without the list the networks are %+v, unread %q, want none and why", s.Networks, s.NetworksUnread)
	}
}

func TestManyNetworks(t *testing.T) {
	saved := module.RequestTimeout

	t.Cleanup(func() { module.RequestTimeout = saved })

	var (
		many      incus
		mu        sync.Mutex
		now, most int // the reads under way, and how many were at most
	)

	for i := range 3 * ovn.NetworkReads {
		many.networks = append(many.networks, network("default", fmt.Sprintf("net-%02d", i), "ovn", api.ConfigMap{"network": "none"}))
	}

	nodes := threeNodes(t)
	serveNetworks(nodes[0], many)

	// count changes how many reads are under way, and is how many were at most.
	count := func(by int) int {
		mu.Lock()
		defer mu.Unlock()

		now += by
		most = max(most, now)

		return most
	}

	// hold has each network's own GET answer once until returns.
	hold := func(until func(r *http.Request)) {
		for _, n := range many.networks {
			nodes[0].HandleFunc("/1.0/networks/"+n.Name, func(r *http.Request) (int, any) {
				count(1)
				defer count(-1)

				until(r)

				return http.StatusOK, n
			})
		}
	}

	hold(func(*http.Request) { time.Sleep(20 * time.Millisecond) })

	s := observe(t, newTarget(t), alone(formed(nodes, connection)))
	if len(s.Networks) != len(many.networks) || s.Networks[0].Members["node-1"] != (ovn.NetworkOn{Status: "Created"}) {
		t.Fatalf("the networks are %+v, want all of them read", s.Networks)
	}

	atOnce := count(0)
	if atOnce < 2 || atOnce > ovn.NetworkReads {
		t.Errorf("%d networks were read at once, want several and %d at most", atOnce, ovn.NetworkReads)
	}

	module.RequestTimeout = time.Second

	hold(func(r *http.Request) { <-r.Context().Done() })

	began := time.Now()
	s = observe(t, newTarget(t), alone(formed(nodes, connection)))
	took := time.Since(began)

	if took > 3*time.Second {
		t.Errorf("the observation of a member that hangs took %s, want the one second of the whole read", took)
	}

	for _, n := range s.Networks {
		if !strings.Contains(n.Members["node-1"].Unread, "took over 1s") {
			t.Errorf("%s is %+v, want why it wasn't read", n.Name, n.Members["node-1"])
		}
	}
}
