package cluster_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/topology"
)

// server is what a node answers on GET /1.0.
func server(name string, clustered bool) api.Server {
	s := api.Server{}
	s.APIExtensions = []string{"clustering", "clustering_join", "clustering_join_token", "container_full", "instance_all_projects", "network", "projects", "storage", "storage_volumes_all_projects"}
	s.Auth = "trusted"
	s.Environment.ServerClustered = clustered
	s.Environment.ServerName = name
	s.Environment.ServerVersion = "7.8"

	return s
}

// member is a cluster member as GET /1.0/cluster/members lists it.
func member(name string, node *fake.Node, status, message string, roles ...string) api.ClusterMember {
	m := api.ClusterMember{ServerName: name, URL: node.URL(), Status: status, Message: message}
	m.Roles = roles

	return m
}

// threeMembers is three fakes that answer as the members of one cluster, node-3 offline, with the instance default/web and its host path, the pool data and the certificates of the client virga and of each member.
func threeMembers(t *testing.T) []*fake.Node {
	t.Helper()

	nodes := fake.NewCluster(t, 3)
	members := []api.ClusterMember{
		member("node-1", nodes[0], "Online", "Fully operational", "database-leader"),
		member("node-2", nodes[1], "Online", "Fully operational", "database"),
		member("node-3", nodes[2], "Offline", "no heartbeat"),
	}

	instances := []api.Instance{{
		Name:           "web",
		Project:        "default",
		Type:           "container",
		Location:       "node-1",
		Status:         "Running",
		ExpandedConfig: map[string]string{"cluster.evacuate": "migrate", "boot.stop.priority": "10", "boot.autostart": "true"},
		ExpandedDevices: map[string]map[string]string{
			"share": {"type": "disk", "path": "/srv", "source": "/srv/share"},
		},
	}}

	certificates := []api.Certificate{
		certificate("virga", api.CertificateTypeClient, "c1", nodes[0]),
		certificate("node-3", api.CertificateTypeServer, "53", nodes[2]),
		certificate("node-1", api.CertificateTypeServer, "51", nodes[0]),
		certificate("node-2", api.CertificateTypeServer, "52", nodes[1]),
	}

	for i, n := range nodes {
		n.Handle("/1.0", server(fmt.Sprintf("node-%d", i+1), true))
		n.Handle("/1.0/cluster/members", members)
		n.Handle("/1.0/certificates", certificates)
		n.Handle("/1.0/instances", instances)
		listPools(n, api.StoragePool{Name: "data", Driver: "zfs", Status: "Created"})
	}

	return nodes
}

// listPools makes node answer for each of pools, its list by URL or whole with recursion, and the pool itself.
func listPools(node *fake.Node, pools ...api.StoragePool) {
	var urls []string
	for _, p := range pools {
		urls = append(urls, "/1.0/storage-pools/"+p.Name)
		node.Handle("/1.0/storage-pools/"+p.Name, p)
	}

	node.HandleFunc("/1.0/storage-pools", func(r *http.Request) (int, any) {
		if r.URL.Query().Get("recursion") == "1" {
			return http.StatusOK, pools
		}

		return http.StatusOK, urls
	})
}

// certificate is an entry of the trust store, with node's certificate as its PEM.
func certificate(name, kind, fingerprint string, node *fake.Node) api.Certificate {
	c := api.Certificate{Fingerprint: fingerprint}
	c.Name, c.Type, c.Certificate = name, kind, node.Certificate()

	return c
}

// envTarget is an environment target whose nodes are the fakes, node-1 first.
func envTarget(t *testing.T, nodes []*fake.Node) *module.Target {
	t.Helper()

	cert, key := fake.ClientCertificate(t)
	addresses := map[string]string{}

	for i, n := range nodes {
		addresses[fmt.Sprintf("node-%d", i+1)] = n.Addr()
	}

	return &module.Target{Name: "test", Virtual: true, Addresses: addresses, ClientCertificate: cert, ClientKey: key, Insecure: true}
}

// observe is the model the core and the cluster module observe through target.
func observe(t *testing.T, target *module.Target) *model.Cluster {
	t.Helper()

	c, err := module.Observe(t.Context(), target, []module.Module{incusos.Module{}, cluster.Module{}})
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	return c
}

// requests are the requests every fake saw.
func requests(nodes []*fake.Node) []string {
	var seen []string
	for _, n := range nodes {
		seen = append(seen, n.Requests()...)
	}

	return seen
}

// shorten bounds reaching a server by dial and request for the test.
func shorten(t *testing.T, dial, request time.Duration) {
	t.Helper()

	savedDial, savedRequest := module.DialTimeout, module.RequestTimeout
	module.DialTimeout, module.RequestTimeout = dial, request

	t.Cleanup(func() {
		module.DialTimeout, module.RequestTimeout = savedDial, savedRequest
	})
}

func TestObserveCluster(t *testing.T) {
	nodes := threeMembers(t)
	for _, n := range nodes {
		listPools(n, api.StoragePool{Name: "data", Driver: "zfs", Status: "Created"}, api.StoragePool{Name: "bulk", Driver: "zfs", Status: "Pending"})
		// As Incus answers for a member on which nobody defined the pool.
		n.Handle("/1.0/storage-pools/bulk", api.StoragePool{Name: "bulk", Driver: "zfs", Status: "Unknown"})
		n.HandleFunc("/1.0/storage-pools/data", func(r *http.Request) (int, any) {
			pool := api.StoragePool{Name: "data", Driver: "zfs", Status: "Created"}

			switch r.URL.Query().Get("target") {
			case "node-2":
				pool.Config = map[string]string{"source": "local/data"}
			case "node-3":
				return http.StatusInternalServerError, "boom"
			}

			return http.StatusOK, pool
		})
	}

	s := cluster.From(observe(t, envTarget(t, nodes)))

	for _, name := range []string{"node-1", "node-2", "node-3"} {
		if s.Nodes[name] != (cluster.Node{Answers: true, Clustered: true}) {
			t.Fatalf("%s is %+v, want it answering and clustered", name, s.Nodes[name])
		}
	}

	want := []cluster.Instance{{Project: "default", Name: "web", Type: "container", Member: "node-1", Status: "Running", Evacuate: "migrate", StopPriority: "10", Autostart: "true", FixedBy: []string{"share"}}}
	if !reflect.DeepEqual(s.Instances, want) || s.Unread != "" {
		t.Fatalf("the instances are %+v, unread %q, want %+v", s.Instances, s.Unread, want)
	}

	if len(s.Pools["data"]) != 3 || s.Pools["data"]["node-2"] != (cluster.Pool{Status: "Created", Source: "local/data"}) {
		t.Fatalf("the pools are %+v, want data Created on node-2 with the source local/data", s.Pools)
	}

	lost := s.Pools["data"]["node-3"]
	if lost.Unread == "" || lost.Source != "" {
		t.Fatalf("the pool on node-3 is %+v, want it unread with no source", lost)
	}

	statuses := map[string]string{"data": "Created", "bulk": "Pending"}
	if !reflect.DeepEqual(s.PoolStatuses, statuses) || s.Pools["bulk"]["node-1"] != (cluster.Pool{Status: "Unknown"}) {
		t.Fatalf("the pools' statuses for the cluster are %v and the pools %+v, want %v, and bulk Unknown on node-1", s.PoolStatuses, s.Pools, statuses)
	}

	if !slices.Contains(requests(nodes), "GET /1.0/storage-pools/data?target=node-2") {
		t.Fatalf("the fakes saw %v, want the pool data asked of node-2", requests(nodes))
	}

	certificates := []cluster.Certificate{
		{Name: "node-1", Type: "server", Fingerprint: "51"},
		{Name: "node-2", Type: "server", Fingerprint: "52"},
		{Name: "node-3", Type: "server", Fingerprint: "53"},
		{Name: "virga", Type: "client", Fingerprint: "c1"},
	}

	if !reflect.DeepEqual(s.Certificates, certificates) {
		t.Fatalf("the certificates are %+v, want %+v", s.Certificates, certificates)
	}

	part, err := json.Marshal(s)
	if err != nil || strings.Contains(string(part), "CERTIFICATE") {
		t.Fatalf("the part is %s, %v, want no certificate's PEM in it", part, err)
	}

	for _, n := range nodes {
		n.HandleFunc("/1.0/instances", func(*http.Request) (int, any) { return http.StatusInternalServerError, "boom" })
	}

	s = cluster.From(observe(t, envTarget(t, nodes)))
	if !strings.Contains(s.Unread, "boom") || len(s.Instances) != 0 || len(s.Pools["data"]) != 3 || !s.Nodes["node-1"].Clustered {
		t.Fatalf("with the instances failing the state is %+v, want it unread with boom, no lists, and the pools and nodes read", s)
	}
}

func TestObserveUnclustered(t *testing.T) {
	node := fake.NewNode(t)
	node.Handle("/1.0", server("node-1", false))

	s := cluster.From(observe(t, envTarget(t, []*fake.Node{node})))

	if s.Nodes["node-1"] != (cluster.Node{Answers: true}) || len(s.Instances) != 0 || len(s.Pools) != 0 || s.Unread != "" {
		t.Fatalf("the state is %+v, want node-1 answering unclustered and nothing else", s)
	}
}

func TestObserveReadsTheOwnPoolsOfANodeThatIsNoMember(t *testing.T) {
	nodes := append(fake.NewCluster(t, 1), fake.NewNode(t), fake.NewNode(t), fake.NewNode(t), fake.NewNode(t))

	nodes[0].Handle("/1.0", server("node-1", true))
	nodes[0].Handle("/1.0/cluster/members", []api.ClusterMember{member("node-1", nodes[0], "Online", "Fully operational")})
	listPools(nodes[0], api.StoragePool{Name: "data", Driver: "zfs", Status: "Created"})

	// node-2 doesn't answer, node-4's list of pools fails, and node-5 has no pool.
	nodes[1].Stop()

	for i, n := range nodes[2:] {
		n.Handle("/1.0", server(fmt.Sprintf("node-%d", i+3), false))
	}

	listPools(nodes[2], api.StoragePool{Name: "scratch", Driver: "dir"}, api.StoragePool{Name: "data", Driver: "zfs", UsedBy: []string{"/1.0/instances/web"}})
	nodes[3].HandleFunc("/1.0/storage-pools", func(*http.Request) (int, any) { return http.StatusInternalServerError, "boom" })
	nodes[4].Handle("/1.0/storage-pools", []api.StoragePool{})

	c := observe(t, envTarget(t, nodes))
	s := cluster.From(c)

	want := map[string][]cluster.OwnPool{"node-3": {{Name: "data", Driver: "zfs", UsedBy: []string{"/1.0/instances/web"}}, {Name: "scratch", Driver: "dir"}}, "node-5": {}}
	if !reflect.DeepEqual(s.OwnPools, want) {
		t.Fatalf("the own pools are %+v, want %+v", s.OwnPools, want)
	}

	if s.Nodes["node-4"] != (cluster.Node{Answers: true}) {
		t.Fatalf("node-4, whose pools weren't read, is %+v, want it answering and read", s.Nodes["node-4"])
	}

	part, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}

	decoded, err := cluster.Module{}.DecodePart(part)
	if err != nil || !reflect.DeepEqual(decoded.(*cluster.State).OwnPools, want) {
		t.Fatalf("the part decodes to %+v, %v, want the own pools %+v", decoded, err, want)
	}
}

func TestObserveDeadNode(t *testing.T) {
	nodes := threeMembers(t)
	stalled := fake.Stalled(t)
	nodes[2].Stop()

	target := envTarget(t, nodes)
	c := observe(t, target)
	s := cluster.From(c)

	dead := s.Nodes["node-3"]
	if dead.Answers || dead.Unread == "" || dead.Unresolved != "" {
		t.Fatalf("node-3 is %+v, want it not answering, with the reason and no name unresolved", dead)
	}

	for _, name := range []string{"node-1", "node-2"} {
		if s.Nodes[name] != (cluster.Node{Answers: true, Clustered: true}) {
			t.Fatalf("%s is %+v, want it answering and clustered", name, s.Nodes[name])
		}
	}

	for node, want := range map[string][]string{"node-1": {"yes", "yes"}, "node-3": {"no", "-"}} {
		var values []string
		for _, column := range (cluster.Module{}).StatusColumns() {
			values = append(values, column.Value(c, node))
		}

		if !slices.Equal(values, want) {
			t.Fatalf("%s's row is %v, want %v", node, values, want)
		}
	}

	target.Addresses["node-3"] = "node-3.home:8443"
	fake.Names(t)()

	lost := cluster.From(observe(t, target)).Nodes["node-3"]
	if lost.Answers || lost.Unresolved != "node-3.home" || !strings.Contains(lost.Unread, "lookup node-3.home") {
		t.Fatalf("with a name that doesn't resolve node-3 is %+v, want it not answering and the name node-3.home unresolved", lost)
	}

	shorten(t, 200*time.Millisecond, time.Second)

	target.Addresses["node-3"] = stalled
	start := time.Now()
	s = cluster.From(observe(t, target))
	took := time.Since(start)

	stuck := s.Nodes["node-3"]
	if took > 5*time.Second || !stuck.Answers || !strings.Contains(stuck.Unread, "the read took over 1s") || strings.Contains(stuck.Unread, "\n") {
		t.Fatalf("with node-3 stalled Observe took %s and node-3 is %+v, want it answering and unread past its deadline on one line, within 5 s", took, stuck)
	}

	if s.Nodes["node-1"] != (cluster.Node{Answers: true, Clustered: true}) || len(s.Instances) != 1 {
		t.Fatalf("with node-3 stalled node-1 is %+v and the instances %+v, want node-1 read and the one instance", s.Nodes["node-1"], s.Instances)
	}

	nodes[0].Stop()
	nodes[1].Stop()

	// The model still has node-1 and node-2 online, so the lists are asked of both.
	part, err := cluster.Module{}.Observe(t.Context(), target, c, nil)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	c.SetPart("cluster", part)

	unread := cluster.From(c).Unread
	if !strings.Contains(unread, "no member of test answers") || strings.Contains(unread, "\n") {
		t.Fatalf("with every member stopped the lists are unread %q, want why on one line", unread)
	}
}

func TestPartRoundTrips(t *testing.T) {
	first, err := json.Marshal(cluster.From(observe(t, envTarget(t, threeMembers(t)))))
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}

	part, err := cluster.Module{}.DecodePart(first)
	if err != nil {
		t.Fatalf("DecodePart: %v", err)
	}

	second, err := json.Marshal(part)
	if err != nil || !bytes.Equal(first, second) {
		t.Fatalf("the decoded part marshals to\n%s, %v\nwant\n%s", second, err, first)
	}

	doc := `{"core":{"nodes":{},"members":{}},"cluster":{"nodes":{},"colour":"red"}}`

	_, err = model.Decode([]byte(doc), module.Codec([]module.Module{cluster.Module{}}))
	if err == nil || !strings.Contains(err.Error(), "module cluster") || !strings.Contains(err.Error(), "colour") {
		t.Fatalf("Decode() of a part with a field the binary doesn't know = %v, want an error naming the part and the field", err)
	}
}

func TestDiagnose(t *testing.T) {
	nodes := threeMembers(t)
	stopped := fake.NewNode(t)
	stopped.Stop()

	target := envTarget(t, nodes)
	c := observe(t, target)

	before := len(nodes[0].Requests())
	d := cluster.Module{}.Diagnose(t.Context(), target, c, "node-1")

	for _, line := range []string{"sees node-1 Online, node-2 Online, node-3 Offline", "its roles: database-leader", "pool data: Created"} {
		if !slices.Contains(d.Lines, line) {
			t.Fatalf("the diagnosis is %q, want the line %q", d.Lines, line)
		}
	}

	if strings.HasPrefix(d.Lines[0], "is member") {
		t.Fatalf("the diagnosis is %q, want no member named where the model has the node's own name", d.Lines)
	}

	asked := nodes[0].Requests()[before:]
	if !d.Answered || !slices.Contains(asked, "GET /1.0/storage-pools/data?target=node-1") {
		t.Fatalf("the diagnosis answered %t and node-1 was asked %v, want an answer and the pool asked of node-1 itself", d.Answered, asked)
	}

	c.Nodes["node-1"] = model.Node{Address: stopped.Addr()}

	d = cluster.Module{}.Diagnose(t.Context(), target, c, "node-1")
	if d.Answered || len(d.Lines) != 1 || !strings.HasPrefix(d.Lines[0], "its Incus doesn't answer: ") {
		t.Fatalf("a stopped node's diagnosis is %q, answered %t, want only that its Incus doesn't answer", d.Lines, d.Answered)
	}
}

func TestDiagnoseNamesTheMember(t *testing.T) {
	nodes := threeMembers(t)
	nodes[1].HandleFunc("/1.0/storage-pools/data", func(r *http.Request) (int, any) {
		if r.URL.Query().Get("target") != "node-2" {
			return http.StatusNotFound, "not asked of node-2"
		}

		return http.StatusOK, api.StoragePool{Name: "data", Driver: "zfs", Status: "Created"}
	})

	// A model that knows the node only by its address, as it knows a real cluster's.
	address := nodes[1].Addr()
	c := model.New()
	c.Nodes[address] = model.Node{Address: address}

	cert, key := fake.ClientCertificate(t)
	target := &module.Target{Name: "lab", ClientCertificate: cert, ClientKey: key, Insecure: true}

	d := cluster.Module{}.Diagnose(t.Context(), target, c, address)

	if !d.Answered || len(d.Lines) == 0 || d.Lines[0] != "is member node-2" {
		t.Fatalf("the diagnosis is %q, answered %t, want it answered and first that it is member node-2", d.Lines, d.Answered)
	}

	for _, line := range []string{"its roles: database", "pool data: Created"} {
		if !slices.Contains(d.Lines, line) {
			t.Fatalf("the diagnosis is %q, want the line %q", d.Lines, line)
		}
	}
}

func TestDiagnoseGivesWhyAPoolReadFailed(t *testing.T) {
	nodes := threeMembers(t)
	target := envTarget(t, nodes)
	c := observe(t, target)
	cluster.From(c).Pools["data"]["node-2"] = cluster.Pool{Unread: "context deadline exceeded"}

	d := cluster.Module{}.Diagnose(t.Context(), target, c, "node-2")

	want := []string{"pool data: Created", "pool data through the cluster: context deadline exceeded"}
	if len(d.Lines) < 2 || !slices.Equal(d.Lines[len(d.Lines)-2:], want) {
		t.Fatalf("node-2's diagnosis is %q, want it to end with %q", d.Lines, want)
	}

	d = cluster.Module{}.Diagnose(t.Context(), target, c, "node-1")
	if slices.ContainsFunc(d.Lines, func(line string) bool { return strings.Contains(line, "through the cluster") }) {
		t.Fatalf("node-1's diagnosis is %q, want no pool read through the cluster", d.Lines)
	}
}

func TestObserveReadsWhatItKept(t *testing.T) {
	kept := json.RawMessage(`{"stopped":[{"project":"default","name":"a","last_used":"2026-10-24T08:00:00Z","autostart_priority":"5"}]}`)

	part, err := cluster.Module{}.Observe(t.Context(), &module.Target{}, model.New(), kept)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	k := part.(*cluster.State).Kept
	if k == nil || len(k.Stopped) != 1 || k.Stopped[0].Name != "a" || !k.Stopped[0].LastUsed.Equal(time.Date(2026, 10, 24, 8, 0, 0, 0, time.UTC)) || k.Stopped[0].AutostartPriority != "5" {
		t.Fatalf("the part keeps %+v, want default/a last used at 2026-10-24T08:00:00Z with the autostart priority 5", k)
	}

	part, err = cluster.Module{}.Observe(t.Context(), &module.Target{}, model.New(), nil)
	if err != nil || part.(*cluster.State).Kept != nil {
		t.Fatalf("with nothing kept the part is %+v, %v, want no list", part, err)
	}

	k = cluster.From(recorded(t, "clustered.json")).Kept
	if k != nil {
		t.Fatalf("clustered.json, which has no kept, keeps %+v", k)
	}
}

func TestObserveReadsLastUsed(t *testing.T) {
	nodes := threeMembers(t)
	lastUsed := time.Date(2026, 10, 24, 8, 0, 0, 0, time.UTC)

	for _, n := range nodes {
		n.Handle("/1.0/instances", []api.Instance{{Name: "web", Project: "default", Status: "Running", LastUsedAt: lastUsed}})
	}

	s := cluster.From(observe(t, envTarget(t, nodes)))
	if len(s.Instances) != 1 || !s.Instances[0].LastUsed.Equal(lastUsed) {
		t.Fatalf("the instances are %+v, want web last used at %s", s.Instances, lastUsed)
	}
}

func TestObserveMarksAnInstanceWithoutItsConfig(t *testing.T) {
	nodes := threeMembers(t)

	for _, n := range nodes {
		n.Handle("/1.0/instances", []api.Instance{
			{Name: "gone", Project: "default", Status: "Error", Location: "node-1"},
			{Name: "broken", Project: "default", Status: "Error", Location: "node-2", ExpandedConfig: map[string]string{"volatile.uuid": "x"}},
		})
	}

	unread := map[string]bool{}
	for _, i := range cluster.From(observe(t, envTarget(t, nodes))).Instances {
		unread[i.Name] = i.ConfigUnread
	}

	want := map[string]bool{"gone": true, "broken": false}
	if !reflect.DeepEqual(unread, want) {
		t.Fatalf("the config is unread on %v, want %v", unread, want)
	}
}

func TestReadPoolsAndDrivers(t *testing.T) {
	node := fake.NewNode(t)
	s := server("node-1", true)
	s.Environment.StorageSupportedDrivers = []api.ServerStorageDriverInfo{{Name: "zfs"}, {Name: "linstor", Remote: true}}

	root := map[string]string{"type": "disk", "path": "/", "pool": "local"}
	backup := map[string]string{"type": "disk", "path": "/backup", "pool": "local", "source": "backup"}
	own := map[string]string{"type": "disk", "path": "/own", "pool": "local", "source": "own"}
	follows := api.StorageVolumePut{Config: map[string]string{"migration.follow_instance": "true"}}

	node.Handle("/1.0", s)
	node.Handle("/1.0/cluster/members", []api.ClusterMember{member("node-1", node, "Online", "Fully operational", "database-leader")})
	node.Handle("/1.0/certificates", []api.Certificate{})
	node.Handle("/1.0/projects", []api.Project{
		{Name: "default", ProjectPut: api.ProjectPut{Config: map[string]string{"features.storage.volumes": "true"}}},
		{Name: "apps", ProjectPut: api.ProjectPut{Config: map[string]string{"features.storage.volumes": "true"}}},
		{Name: "web"},
	})
	node.Handle("/1.0/instances", []api.Instance{
		{Name: "a", Project: "web", Location: "node-1", ExpandedDevices: map[string]map[string]string{
			"root":      root,
			"backup":    backup,
			"elsewhere": {"type": "disk", "path": "/elsewhere", "pool": "local", "source": "data"},
			"data":      {"type": "disk", "path": "/data", "pool": "linstor", "source": "data"},
			"eth0":      {"type": "nic", "network": "incusbr0"},
		}},
		{Name: "b", Project: "apps", Location: "node-1", ExpandedDevices: map[string]map[string]string{"root": root, "backup": backup, "own": own, "eth0": {"type": "nic", "nictype": "bridged", "parent": "incusbr0"}}},
		{Name: "c", Project: "default", Location: "node-1"},
		// As Incus lists an instance on a member it can't reach: no devices.
		{Name: "d", Project: "default", Location: "node-2", Type: "container", Status: "Error", StatusCode: api.Error},
		{Name: "e", Project: "default", Location: "node-2", Type: "virtual-machine", Status: "Error", StatusCode: api.Error},
	})
	node.Handle("/1.0/networks", []api.Network{{Name: "incusbr0", Type: "bridge", Managed: true}})
	listPools(node, api.StoragePool{Name: "local", Driver: "zfs", Status: "Created"}, api.StoragePool{Name: "linstor", Driver: "linstor", Status: "Created"})
	node.Handle("/1.0/storage-pools/local/volumes", []api.StorageVolume{
		{Name: "backup", Type: "custom", Project: "default", Location: "node-1", StorageVolumePut: follows},
		{Name: "own", Type: "custom", Project: "apps", Location: "node-1", StorageVolumePut: follows},
		{Name: "data", Type: "custom", Project: "default", Location: "node-2", StorageVolumePut: follows},
		{Name: "a", Type: "container", Project: "web", Location: "node-1"},
		{Name: "d", Type: "container", Project: "default", Location: "node-2"},
	})
	node.Handle("/1.0/storage-pools/linstor/volumes", []api.StorageVolume{
		{Name: "e", Type: "virtual-machine", Project: "default"},
		{Name: "shared", Type: "custom", Project: "default"},
	})

	target := envTarget(t, []*fake.Node{node})
	got := cluster.From(observe(t, target))

	pools, fixed := map[string][]string{}, map[string][]string{}
	for _, i := range got.Instances {
		pools[i.Name] = i.Pools

		if len(i.FixedBy) > 0 {
			fixed[i.Name] = i.FixedBy
		}
	}

	want := map[string][]string{"a": {"linstor", "local"}, "b": {"local"}, "c": nil, "d": {"local"}, "e": {"linstor"}}
	if !reflect.DeepEqual(pools, want) || got.Unread != "" {
		t.Fatalf("the instances' pools are %v, unread %q, want %v: d and e by their own volumes", pools, got.Unread, want)
	}

	kept := map[string][]string{"a": {"elsewhere"}, "b": {"backup"}}
	if !reflect.DeepEqual(fixed, kept) {
		t.Fatalf("the instances are fixed by %v, want %v: by the volume's member and the instance's project", fixed, kept)
	}

	drivers := map[string]cluster.Driver{"local": {Name: "zfs", Listed: true}, "linstor": {Name: "linstor", Remote: true, Listed: true}}
	if !reflect.DeepEqual(got.Drivers, drivers) {
		t.Fatalf("the drivers are %+v, want %+v", got.Drivers, drivers)
	}

	volumes := []cluster.Volume{{Pool: "local", Project: "apps", Name: "own", Member: "node-1"}, {Pool: "local", Project: "default", Name: "backup", Member: "node-1"}, {Pool: "local", Project: "default", Name: "data", Member: "node-2"}}
	if !reflect.DeepEqual(got.Volumes, volumes) || got.VolumesUnread != "" {
		t.Fatalf("the volumes are %+v, unread %q, want %+v", got.Volumes, got.VolumesUnread, volumes)
	}

	node.HandleFunc("/1.0/projects", func(*http.Request) (int, any) { return http.StatusInternalServerError, "boom" })

	got = cluster.From(observe(t, target))
	if !strings.Contains(got.VolumesUnread, "the projects") || !strings.Contains(got.VolumesUnread, "boom") || got.Unread != "" || len(got.Instances) != 5 || len(got.Volumes) != 3 {
		t.Fatalf("with the projects failing the part is %+v, want the volumes unread naming the projects and the lists read", got)
	}

	node.HandleFunc("/1.0/storage-pools/local/volumes", func(*http.Request) (int, any) { return http.StatusInternalServerError, "boom" })

	got = cluster.From(observe(t, target))
	if !strings.Contains(got.VolumesUnread, "local") || !strings.Contains(got.VolumesUnread, "boom") || got.Unread != "" || len(got.Instances) != 5 || len(got.Pools) != 2 {
		t.Fatalf("with local's volumes failing the part is %+v, want the volumes unread naming local and the rest read", got)
	}
}

// The server that was bootstrapped a moment ago leaves linstor out of its supported drivers until its Incus restarts.
func TestDriversRightAfterABootstrap(t *testing.T) {
	node := fake.NewNode(t)
	s := server("node-1", true)
	s.Environment.StorageSupportedDrivers = []api.ServerStorageDriverInfo{{Name: "zfs"}}

	node.Handle("/1.0", s)
	node.Handle("/1.0/cluster/members", []api.ClusterMember{member("node-1", node, "Online", "Fully operational", "database-leader")})
	node.Handle("/1.0/certificates", []api.Certificate{})
	node.Handle("/1.0/projects", []api.Project{{Name: "default"}})
	node.Handle("/1.0/instances", []api.Instance{{Name: "web", Project: "default", Location: "node-1", ExpandedDevices: map[string]map[string]string{
		"data": {"type": "disk", "path": "/data", "pool": "remote", "source": "data"},
	}}})
	listPools(node, api.StoragePool{Name: "remote", Driver: "linstor", Status: "Created"})
	node.Handle("/1.0/storage-pools/remote/volumes", []api.StorageVolume{{Name: "data", Type: "custom", Project: "default"}})

	got := cluster.From(observe(t, envTarget(t, []*fake.Node{node})))

	drivers := map[string]cluster.Driver{"remote": {Name: "linstor", Remote: true}}
	if !reflect.DeepEqual(got.Drivers, drivers) {
		t.Fatalf("the drivers are %+v, want %+v", got.Drivers, drivers)
	}

	if len(got.Instances) != 1 || len(got.Instances[0].FixedBy) != 0 {
		t.Fatalf("the instances are %+v, unread %q, want web fixed by nothing", got.Instances, got.Unread)
	}
}

func TestPoolsAreReadWhenTheInstanceListIsSlow(t *testing.T) {
	shorten(t, 100*time.Millisecond, 200*time.Millisecond)

	nodes := threeMembers(t)
	for _, n := range nodes {
		n.HandleFunc("/1.0/instances", func(*http.Request) (int, any) {
			time.Sleep(500 * time.Millisecond)

			return http.StatusOK, []api.Instance{}
		})
	}

	c := observe(t, envTarget(t, nodes))
	s := cluster.From(c)

	if !strings.Contains(s.Unread, "the lists' read took over 200ms") || !strings.Contains(s.Unread, "the instances") || s.PoolsUnread != "" {
		t.Fatalf("the lists are unread %q and the pools %q, want only the instances unread past the lists' deadline", s.Unread, s.PoolsUnread)
	}

	for _, member := range []string{"node-1", "node-2", "node-3"} {
		if s.Pools["data"][member] != (cluster.Pool{Status: "Created"}) {
			t.Fatalf("the pools are %+v, want data Created on %s", s.Pools, member)
		}
	}

	err := waitOf(t, powerOnPlan(c, cluster.PowerOnArgs{}), "every member is online and answers for its pools").Check(c)
	if err == nil || strings.Contains(err.Error(), "pool") {
		t.Fatalf("the wait reports %v, want only that node-3 is offline", err)
	}
}

func TestInstancesAreReadWhenThePoolsAreNot(t *testing.T) {
	nodes := threeMembers(t)
	for _, n := range nodes {
		n.HandleFunc("/1.0/storage-pools", func(*http.Request) (int, any) { return http.StatusInternalServerError, "boom" })
	}

	s := cluster.From(observe(t, envTarget(t, nodes)))

	if s.Unread != "" || len(s.Instances) != 1 || len(s.Certificates) != 4 {
		t.Fatalf("the part is %+v, want the instances and certificates read", s)
	}

	if !strings.Contains(s.PoolsUnread, "boom") || len(s.Pools) != 0 || len(s.Drivers) != 0 {
		t.Fatalf("the pools are %+v, unread %q, want none, unread with boom", s.Pools, s.PoolsUnread)
	}

	if !strings.Contains(s.VolumesUnread, "the pools weren't read") || !strings.Contains(s.VolumesUnread, "boom") {
		t.Fatalf("the volumes are unread %q, want that the pools weren't read, with boom", s.VolumesUnread)
	}
}

func TestInstancesAreReadWhenTheDriversAreNot(t *testing.T) {
	nodes := threeMembers(t)

	// node-1 is the remote's entry and no member, so the requests it sees come one after the other.
	entry := nodes[0]
	entry.Handle("/1.0/cluster/members", []api.ClusterMember{member("node-2", nodes[1], "Online", ""), member("node-3", nodes[2], "Online", "")})

	target := envTarget(t, nodes)
	target.Virtual, target.Addresses, target.Entries = false, nil, []string{entry.URL()}

	var asked atomic.Int32

	// The core and then the pools' read connect with one GET /1.0 each, and the third asks for the drivers.
	entry.HandleFunc("/1.0", func(*http.Request) (int, any) {
		if asked.Add(1) == 3 {
			return http.StatusInternalServerError, "boom"
		}

		return http.StatusOK, server("node-1", true)
	})

	s := cluster.From(observe(t, target))

	if s.Unread != "" || len(s.Instances) != 1 || len(s.Certificates) != 4 {
		t.Fatalf("the part is %+v, want the instances and certificates read", s)
	}

	if !strings.Contains(s.PoolsUnread, "the storage drivers: ") || !strings.Contains(s.PoolsUnread, "boom") || len(s.Pools) != 0 || len(s.Drivers) != 0 {
		t.Fatalf("the pools are %+v, unread %q, want none, unread with the storage drivers' boom", s.Pools, s.PoolsUnread)
	}

	if !strings.Contains(s.VolumesUnread, "the pools weren't read") || !strings.Contains(s.VolumesUnread, "boom") {
		t.Fatalf("the volumes are unread %q, want that the pools weren't read, with boom", s.VolumesUnread)
	}
}

func TestReads(t *testing.T) {
	reads := cluster.Module{}.Reads()
	if !slices.Equal(reads, []string{"incusos"}) {
		t.Fatalf("Reads() = %v, want [incusos]", reads)
	}
}

func TestObserveReadsAnInstancesNetworks(t *testing.T) {
	nodes := threeMembers(t)
	// Incus gives the devices of an instance's profiles among its expanded ones.
	instances := []api.Instance{{
		Name:     "web",
		Project:  "default",
		Location: "node-1",
		Status:   "Running",
		InstancePut: api.InstancePut{
			Profiles: []string{"default"},
			Devices:  map[string]map[string]string{"eth1": {"type": "nic", "network": "lan"}, "eth2": {"type": "nic", "nictype": "bridged", "parent": "br0"}},
		},
		ExpandedDevices: map[string]map[string]string{
			"eth0": {"type": "nic", "network": "apps"},
			"eth1": {"type": "nic", "network": "lan"},
			"eth2": {"type": "nic", "nictype": "bridged", "parent": "br0"},
		},
	}}

	for _, n := range nodes {
		n.Handle("/1.0/instances", instances)
	}

	got := cluster.From(observe(t, envTarget(t, nodes))).Instances
	if len(got) != 1 || !slices.Equal(got[0].Networks, []string{"apps", "lan"}) {
		t.Errorf("the instances are %+v, want web with the networks apps and lan", got)
	}
}

func TestObserveReadsThePhysicalNetworks(t *testing.T) {
	nodes := threeMembers(t)
	networks := []api.Network{
		{Name: "uplink", Type: "physical", Managed: true},
		{Name: "incusbr0", Type: "bridge", Managed: true},
		{Name: "dmz", Type: "physical", Managed: true},
		// As Incus lists a network card of the member.
		{Name: "enp5s0", Type: "physical"},
	}

	for _, n := range nodes {
		n.Handle("/1.0/networks", networks)
	}

	got := cluster.From(observe(t, envTarget(t, nodes)))
	if got.NetworksUnread != "" || !slices.Equal(got.PhysicalNetworks, []string{"dmz", "uplink"}) {
		t.Errorf("the physical networks are %q, unread %q, want dmz and uplink", got.PhysicalNetworks, got.NetworksUnread)
	}
}

// uplinkAndDMZ are two physical networks as Incus lists them, without their parents.
var uplinkAndDMZ = []api.Network{
	{Name: "uplink", Type: "physical", Managed: true, Status: api.NetworkStatusCreated},
	{Name: "dmz", Type: "physical", Managed: true, Status: api.NetworkStatusErrored},
}

func TestObserveReadsTheParents(t *testing.T) {
	nodes := threeMembers(t)[:2]
	withParent := func(parent string) api.Network {
		return api.Network{Type: "physical", Managed: true, NetworkPut: api.NetworkPut{Config: map[string]string{"parent": parent}}}
	}

	for _, n := range nodes {
		n.Handle("/1.0/cluster/members", []api.ClusterMember{member("node-1", nodes[0], "Online", ""), member("node-2", nodes[1], "Online", "")})
		n.Handle("/1.0/networks", uplinkAndDMZ)
		n.Handle("/1.0/networks/uplink", withParent("br0"))
		n.HandleFunc("/1.0/networks/dmz", func(r *http.Request) (int, any) {
			if r.URL.Query().Get("target") == "node-2" {
				return http.StatusInternalServerError, "boom"
			}

			return http.StatusOK, withParent("br1")
		})
	}

	got := cluster.From(observe(t, envTarget(t, nodes)))

	statuses := map[string]string{"uplink": "Created", "dmz": "Errored"}
	if got.NetworksUnread != "" || !reflect.DeepEqual(got.NetworkStatuses, statuses) {
		t.Errorf("the statuses of the networks are %v, unread %q, want %v", got.NetworkStatuses, got.NetworksUnread, statuses)
	}

	parents := map[string]map[string]string{"uplink": {"node-1": "br0", "node-2": "br0"}, "dmz": {"node-1": "br1"}}
	if !reflect.DeepEqual(got.PhysicalParents, parents) {
		t.Errorf("the parents are %v, want %v", got.PhysicalParents, parents)
	}

	unread := map[string]map[string]string{"dmz": {"node-2": "boom"}}
	if !reflect.DeepEqual(got.ParentsUnread, unread) {
		t.Errorf("the unread parents are %v, want %v", got.ParentsUnread, unread)
	}

	for _, target := range []string{"node-1", "node-2"} {
		want := "GET /1.0/networks/uplink?target=" + target
		if !slices.Contains(requests(nodes), want) {
			t.Errorf("the requests lack %s", want)
		}
	}
}

func TestPoolsAreReadWhenAParentIsSlow(t *testing.T) {
	shorten(t, 100*time.Millisecond, 200*time.Millisecond)

	nodes := threeMembers(t)
	for _, n := range nodes {
		n.Handle("/1.0/networks", uplinkAndDMZ[:1])
		n.HandleFunc("/1.0/networks/uplink", func(*http.Request) (int, any) {
			time.Sleep(500 * time.Millisecond)

			return http.StatusOK, api.Network{}
		})
	}

	s := cluster.From(observe(t, envTarget(t, nodes)))

	for _, member := range []string{"node-1", "node-2", "node-3"} {
		why := s.ParentsUnread["uplink"][member]
		if !strings.Contains(why, "the parent's read took over 200ms") || s.Pools["data"][member].Status != "Created" {
			t.Errorf("on %s the parent is unread %q and the pool %+v, want the parent alone unread", member, why, s.Pools["data"][member])
		}
	}

	if !slices.Equal(s.PhysicalNetworks, []string{"uplink"}) || s.NetworksUnread != "" || s.Unread != "" {
		t.Errorf("the physical networks are %q, unread %q, and the lists unread %q, want uplink and both read", s.PhysicalNetworks, s.NetworksUnread, s.Unread)
	}
}

func TestClusterSeedsGiveEachParentOnce(t *testing.T) {
	for _, tc := range []struct {
		name     string
		topology *topology.Topology
		want     module.Seeds
	}{
		{"two parents", withSection(t, "networks: [{name: a, parent: br0}, {name: b, parent: br1}]"), module.Seeds{Interfaces: []string{"br0", "br1"}}},
		{"one parent twice", withSection(t, "networks: [{name: a, parent: br0}, {name: b, parent: br0}]"), module.Seeds{Interfaces: []string{"br0"}}},
		{"no section", &topology.Topology{}, module.Seeds{}},
		{"a refused section", withSection(t, "networks: [{name: a, parent: br0}, {name: b}]"), module.Seeds{}},
	} {
		got := cluster.Module{}.Seeds(tc.topology, "node-1")
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: Seeds = %+v, want %+v", tc.name, got, tc.want)
		}
	}
}
