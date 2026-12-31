package linstor_test

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	osapi "github.com/lxc/incus-os/incus-osd/api"
	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

const (
	connectionKey = "storage.linstor.controller_connection"

	appResource   = "incus-volume-12f0cc1e084842178c0d78c4c6713782"
	imageResource = "incus-volume-876f3ed9e6a749c9b07e36d507d357fd"
	fingerprint   = "6f136659e6498a62c5dac0c21d1075aef4129ce45d78faa2c9a8c0ccd59e527b"
)

// recorded is what a controller answered, by request URI, each from the first directory under testdata that has it.
func recorded(t *testing.T, dirs ...string) map[string][]byte {
	t.Helper()

	answers := map[string][]byte{}

	for uri, file := range map[string]string{
		"/v1/controller/version": "controller-version.json",
		"/v1/nodes":              "nodes.json",
		"/v1/view/storage-pools": "view-storage-pools.json",
		"/v1/view/resources":     "view-resources.json",
		"/v1/resource-groups":    "resource-groups.json",
		"/v1/resource-definitions?with_volume_definitions=true": "resource-definitions-with-volumes.json",
	} {
		for _, dir := range dirs {
			content, err := os.ReadFile(filepath.Join("testdata", dir, file))
			if err == nil {
				answers[uri] = content

				break
			}
		}

		if answers[uri] == nil {
			t.Fatalf("no directory of %v has %s", dirs, file)
		}
	}

	return answers
}

// controller is a LINSTOR controller for a test, and the requests to change it that it saw.
type controller struct {
	*httptest.Server

	refusal string // what it answers a change with, "" takes them all
	refused string // what the path of a change it refuses ends in, "" for each

	mu      sync.Mutex
	changes []string // "POST /v1/nodes {...}"
}

// asked are the changes c was asked for, in order.
func (c *controller) asked() []string {
	c.mu.Lock()
	defer c.mu.Unlock()

	return slices.Clone(c.changes)
}

// serveController is a controller that gives each request URI its answer, and takes the nodes and storage pools posted to it into its lists and the properties to delete out of them.
func serveController(t *testing.T, answers map[string][]byte) *controller {
	t.Helper()

	c := &controller{}
	gets := answering(answers)

	c.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		defer c.mu.Unlock()

		if r.Method == http.MethodGet {
			gets.ServeHTTP(w, r)

			return
		}

		body, _ := io.ReadAll(r.Body)
		c.changes = append(c.changes, r.Method+" "+r.RequestURI+" "+string(bytes.TrimSpace(body)))

		status, said := http.StatusInternalServerError, c.refusal

		switch {
		case said != "" && strings.HasSuffix(r.URL.Path, c.refused):
		case strings.HasSuffix(r.URL.Path, "activate"):
			status, said = activate(answers, r)
		case r.Method == http.MethodPut:
			status, said = modify(answers, r, body)
		default:
			status, said = create(answers, r, body)
		}

		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode([]map[string]string{{"message": said}})
	}))

	t.Cleanup(c.Close)

	return c
}

// create adds the node or the storage pool r posts to its list in answers as a controller does, a node ONLINE at once. One that is there already is refused with 500.
func create(answers map[string][]byte, r *http.Request, body []byte) (status int, said string) {
	// Raw values, since a float has no room for a capacity LINSTOR gives.
	var posted map[string]json.RawMessage

	err := json.Unmarshal(body, &posted)
	if err != nil {
		return http.StatusBadRequest, err.Error()
	}

	list, key := "/v1/nodes", "name"

	node, ofNode := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/v1/nodes/"), "/storage-pools")
	if ofNode {
		list, key = "/v1/view/storage-pools", "storage_pool_name"
		posted["node_name"] = json.RawMessage(strconv.Quote(node))
	} else {
		posted["connection_status"] = json.RawMessage(`"ONLINE"`)
	}

	var listed []map[string]json.RawMessage

	err = json.Unmarshal(answers[list], &listed)
	if r.Method != http.MethodPost || err != nil || !ofNode && r.URL.Path != list {
		return http.StatusNotFound, "no such call"
	}

	if slices.ContainsFunc(listed, func(l map[string]json.RawMessage) bool {
		return bytes.Equal(l[key], posted[key]) && bytes.Equal(l["node_name"], posted["node_name"])
	}) {
		return http.StatusInternalServerError, string(posted[key]) + " already exists."
	}

	answers[list], _ = json.Marshal(append(listed, posted))

	return http.StatusCreated, "created"
}

// activate takes a replica of a definition in answers up or down as a controller does, which changes none of the answers.
func activate(answers map[string][]byte, r *http.Request) (status int, said string) {
	name, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/v1/resource-definitions/"), "/")
	if !bytes.Contains(answers["/v1/resource-definitions?with_volume_definitions=true"], []byte(strconv.Quote(name))) {
		return http.StatusNotFound, "no such definition"
	}

	return http.StatusOK, "changed"
}

// modify deletes the properties that r lists from its resource definition in answers as a controller does.
func modify(answers map[string][]byte, r *http.Request, body []byte) (status int, said string) {
	const list = "/v1/resource-definitions?with_volume_definitions=true"

	var (
		put    map[string][]string
		listed []map[string]json.RawMessage
		props  map[string]string
	)

	err := errors.Join(json.Unmarshal(body, &put), json.Unmarshal(answers[list], &listed))
	if err != nil {
		return http.StatusBadRequest, err.Error()
	}

	name, ofDefinition := strings.CutPrefix(r.URL.Path, "/v1/resource-definitions/")

	i := slices.IndexFunc(listed, func(l map[string]json.RawMessage) bool { return string(l["name"]) == strconv.Quote(name) })
	if !ofDefinition || i < 0 {
		return http.StatusNotFound, "no such definition"
	}

	_ = json.Unmarshal(listed[i]["props"], &props)

	for _, key := range put["delete_props"] {
		delete(props, key)
	}

	listed[i]["props"], _ = json.Marshal(props)
	answers[list], _ = json.Marshal(listed)

	return http.StatusOK, "modified"
}

func answering(answers map[string][]byte) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer, ok := answers[r.RequestURI]
		if !ok || r.Method != http.MethodGet {
			http.Error(w, "[]", http.StatusNotFound)

			return
		}

		_, _ = w.Write(answer)
	})
}

// threeNodes are three members that answer as IncusOS nodes with their LINSTOR service switched on.
func threeNodes(t *testing.T) []*fake.Node {
	t.Helper()

	nodes := fake.NewCluster(t, 3)
	for i, n := range nodes {
		n.Handle("/1.0", server(fmt.Sprintf("node-%d", i+1), nil))
		n.Handle("/os/1.0/services/linstor", osapi.ServiceLinstor{Config: osapi.ServiceLinstorConfig{Enabled: true}})
	}

	return nodes
}

// server is what the member name answers on GET /1.0 in a cluster with config.
func server(name string, config map[string]string) api.Server {
	s := api.Server{}
	s.APIExtensions = []string{"clustering", "clustering_evacuation", "container_full", "instance_all_projects", "instances", "projects", "storage", "storage_api_volume_snapshots", "storage_volumes_all_projects"}
	s.Auth = "trusted"
	s.Config = config
	s.Environment.ServerClustered = true
	s.Environment.ServerName = name

	return s
}

// formed is the model of a formed cluster of nodes, node-1 first and node-3 diskless, each with satellite 1.35.3 staged and pinned, whose controller is at connection, "" for none.
func formed(t *testing.T, nodes []*fake.Node, connection string) *model.Cluster {
	t.Helper()

	c := model.New()
	c.Topology = withSection(t, "data", "{pool: remote, drives: [linstor], diskless: [node-3]}")
	c.Server = &model.Server{Config: map[string]string{}}

	if connection != "" {
		c.Server.Config[connectionKey] = connection
	}

	read := map[string]incusos.Node{}

	for i, n := range nodes {
		name := fmt.Sprintf("node-%d", i+1)
		c.Nodes[name] = model.Node{Address: n.Addr()}
		c.Members[name] = model.Member{Status: model.Online}
		read[name] = incusos.Node{Applications: map[string]incusos.Application{
			"incus-linstor": {FriendlyVersion: "1.35.3 [202612151427]", Version: "202612151427", Pinned: true},
		}}
	}

	c.SetPart("incusos", &incusos.State{Nodes: read})
	c.SetPart("cluster", &cluster.State{})

	return c
}

// newTarget is an environment's target.
func newTarget(t *testing.T) *module.Target {
	t.Helper()

	cert, key := fake.ClientCertificate(t)

	return &module.Target{Name: "test", Virtual: true, ClientCertificate: cert, ClientKey: key, Insecure: true}
}

// observe sets the part the module observes on c through target, and returns it.
func observe(t *testing.T, target *module.Target, c *model.Cluster) *linstor.State {
	t.Helper()

	part, err := linstor.Module{}.Observe(t.Context(), target, c, nil)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	c.SetPart("linstor", part)

	return linstor.From(c)
}

// requireMembersRead fails the test unless each of the three members is read as formed and threeNodes have them.
func requireMembersRead(t *testing.T, s *linstor.State) {
	t.Helper()

	want := map[string]linstor.Node{
		"node-1": {Staged: "1.35.3", Pinned: true, Enabled: true, Addresses: []string{"127.0.0.1"}},
		"node-2": {Staged: "1.35.3", Pinned: true, Enabled: true, Addresses: []string{"127.0.0.1"}},
		"node-3": {Staged: "1.35.3", Pinned: true, Enabled: true, Addresses: []string{"127.0.0.1"}, Diskless: true},
	}

	if !reflect.DeepEqual(s.Nodes, want) {
		t.Fatalf("the members are %+v, want %+v", s.Nodes, want)
	}
}

func TestObserveBeforeAnyController(t *testing.T) {
	nodes := threeNodes(t)
	nodes[1].Handle("/os/1.0/services/linstor", osapi.ServiceLinstor{})

	s := observe(t, newTarget(t), formed(t, nodes, ""))

	want := &linstor.State{
		Settings: &linstor.Settings{Pool: "remote", Drives: []string{"linstor"}, Diskless: []string{"node-3"}, PlaceCount: 2, OSPool: "linstor", StoragePool: "linstor"},
		Nodes: map[string]linstor.Node{
			"node-1": {Staged: "1.35.3", Pinned: true, Enabled: true, Addresses: []string{"127.0.0.1"}},
			"node-2": {Staged: "1.35.3", Pinned: true, Addresses: []string{"127.0.0.1"}},
			"node-3": {Staged: "1.35.3", Pinned: true, Enabled: true, Addresses: []string{"127.0.0.1"}, Diskless: true},
		},
		Satellites: map[string]linstor.Satellite{},
		Resources:  []linstor.Resource{},
		Volumes:    []linstor.VolumeDefinition{},
		Incus:      []string{},

		ResourceGroups: map[string]string{},
		PlacesOn:       map[string][]string{},
	}

	if !reflect.DeepEqual(s, want) {
		t.Fatalf("the state is %+v, want %+v", s, want)
	}

	refused := formed(t, nodes, "")
	refused.Topology = withSection(t, "data", "{drives: [linstor]}")

	s = observe(t, newTarget(t), refused)
	if s.Settings != nil || s.Nodes["node-1"].Staged != "1.35.3" {
		t.Fatalf("with a section SettingsOf refuses the state is %+v, want no settings and the members read", s)
	}
}

func TestObserveUnreadMembers(t *testing.T) {
	nodes := threeNodes(t)
	nodes[0].HandleFunc("/os/1.0/services/linstor", func(*http.Request) (int, any) { return http.StatusBadRequest, "boom" })

	c := formed(t, nodes, "")
	incusos.From(c).Nodes["node-2"] = incusos.Node{Unread: "no route"}
	incusos.From(c).Nodes["node-3"] = incusos.Node{Applications: map[string]incusos.Application{"incus-linstor": {Unread: "no file"}}}
	c.Nodes["node-4"] = model.Node{Address: nodes[0].Addr()}
	incusos.From(c).Nodes["node-4"] = incusos.Node{}

	members := observe(t, newTarget(t), c).Nodes

	got := members["node-1"]
	if got.Staged != "1.35.3" || got.Enabled || !strings.Contains(got.Unread, "boom") {
		t.Errorf("a node whose service can't be read is %+v, want its staged version and why", got)
	}

	got = members["node-2"]
	if !reflect.DeepEqual(got, linstor.Node{Unread: "no route", Addresses: []string{"127.0.0.1"}}) {
		t.Errorf("a node that wasn't read is %+v, want it unread with no route", got)
	}

	got = members["node-3"]
	if !reflect.DeepEqual(got, linstor.Node{Diskless: true, Unread: "no file", Addresses: []string{"127.0.0.1"}}) {
		t.Errorf("a node whose application wasn't read is %+v, want it unread with no file", got)
	}

	got = members["node-4"]
	if !reflect.DeepEqual(got, linstor.Node{Addresses: []string{"127.0.0.1"}}) {
		t.Errorf("a node without the application is %+v, want nothing staged and nothing unread", got)
	}
}

func TestObserveTheAddressesOfAHostName(t *testing.T) {
	forget := fake.Names(t, "127.0.0.2", "127.0.0.1")
	nodes := threeNodes(t)

	c := formed(t, nodes, "")
	c.Nodes["node-1"] = model.Node{Address: strings.Replace(nodes[0].Addr(), "127.0.0.1", "node-1.virga.test", 1)}

	got := observe(t, newTarget(t), c).Nodes["node-1"]
	if !slices.Equal(got.Addresses, []string{"127.0.0.1", "127.0.0.2"}) || got.AddressesUnread != "" || !got.Enabled {
		t.Errorf("a node at a name of two addresses is %+v, want both in order and its service read", got)
	}

	forget()

	s := observe(t, newTarget(t), c)

	got = s.Nodes["node-1"]
	if len(got.Addresses) != 0 || !strings.Contains(got.AddressesUnread, "node-1.virga.test") || !slices.Equal(s.Nodes["node-2"].Addresses, []string{"127.0.0.1"}) {
		t.Errorf("the members are %+v, want why node-1's name didn't resolve and node-2's address all the same", s.Nodes)
	}
}

func TestObserveReadsEachNodeByItsRoutes(t *testing.T) {
	nodes := threeNodes(t)
	outsider := fake.NewNode(t)
	outsider.Handle("/os/1.0/services/linstor", osapi.ServiceLinstor{Config: osapi.ServiceLinstorConfig{Enabled: true}})

	gone := fake.NewNode(t)
	gone.Stop()

	c := formed(t, nodes, "")
	target := newTarget(t)
	target.Virtual, target.Insecure, target.ServerCertificate = false, false, nodes[0].Certificate()

	// node-1 answers through another member alone, node-2 by its fallback listener alone, and node-3 is no member yet.
	c.Nodes["node-1"] = model.Node{Address: gone.Addr()}
	c.Nodes["node-2"] = model.Node{Address: gone.Addr()}
	c.Nodes["node-3"] = model.Node{Address: outsider.Addr(), OwnCertificate: outsider.Certificate()}
	c.Members = map[string]model.Member{"node-1": {Status: model.Online}, "node-4": {Status: model.Blocked}}
	c.Nodes["node-4"] = model.Node{Address: nodes[0].Addr()}

	_, port, err := net.SplitHostPort(nodes[1].Addr())
	if err != nil {
		t.Fatal(err)
	}

	node := incusos.From(c).Nodes["node-2"]
	node.Fallback.Address = ":" + port
	incusos.From(c).Nodes["node-2"] = node

	s := observe(t, target, c)
	delete(s.Nodes, "node-4")
	requireMembersRead(t, s)

	asked := nodes[0].Requests()
	if !slices.Contains(asked, "GET /os/1.0/services/linstor?target=node-1") {
		t.Errorf("node-4 saw %v, want node-1's service asked for", asked)
	}
}

// replica is a replica in sync on node, its peers the other two of the three nodes.
func replica(node, disk string, inUse bool) linstor.Replica {
	r := linstor.Replica{
		Node:        node,
		Diskless:    disk == "Diskless",
		InUse:       &inUse,
		Disks:       []string{disk},
		Connections: map[string]string{},
		Replication: map[string]string{},
	}

	for _, peer := range []string{"node-1", "node-2", "node-3"} {
		if peer != node {
			r.Connections[peer] = "Connected"
			r.Replication[peer] = "Established"
		}
	}

	return r
}

func TestObserveReadsTheController(t *testing.T) {
	ctl := serveController(t, recorded(t, "app"))
	s := observe(t, newTarget(t), formed(t, threeNodes(t), ctl.URL))

	requireMembersRead(t, s)

	if s.Controller != (linstor.Controller{Connection: ctl.URL, Version: "1.35.3"}) || s.Unread != "" {
		t.Fatalf("the controller is %+v, the lists unread %q, want version 1.35.3 and both read", s.Controller, s.Unread)
	}

	satellites := map[string]linstor.Satellite{
		"node-1": {Address: "10.171.0.11", Connection: "ONLINE", StoragePools: []string{"linstor"}, OSPools: map[string]string{"linstor": "linstor"}},
		"node-2": {Address: "10.171.0.12", Connection: "ONLINE", StoragePools: []string{"linstor"}, OSPools: map[string]string{"linstor": "linstor"}},
		"node-3": {Address: "10.171.0.13", Connection: "ONLINE", StoragePools: []string{"linstor"}, OSPools: map[string]string{"linstor": "linstor"}},
	}

	if !reflect.DeepEqual(s.Satellites, satellites) {
		t.Errorf("the satellites are %+v, want %+v", s.Satellites, satellites)
	}

	resources := []linstor.Resource{
		{
			Name: appResource, IncusType: "containers", IncusName: "incus-volume-app", Snapshots: []string{"s1"},
			Replicas: []linstor.Replica{replica("node-1", "UpToDate", false), replica("node-2", "UpToDate", true), replica("node-3", "Diskless", false)},
		},
		{
			Name: imageResource, IncusType: "images", IncusName: "incus-volume-" + fingerprint, Snapshots: []string{},
			Replicas: []linstor.Replica{replica("node-1", "UpToDate", false), replica("node-2", "UpToDate", false), replica("node-3", "Diskless", false)},
		},
	}

	if !reflect.DeepEqual(s.Resources, resources) {
		t.Errorf("the resources are\n%+v, want\n%+v", s.Resources, resources)
	}

	unread := map[string]string{"node-1": noContainer, "node-2": noContainer, "node-3": noContainer}
	volumes := []linstor.VolumeDefinition{
		{Resource: appResource, SizeKiB: 10485760, Exact: true, Minor: 1001, DevicesUnread: unread},
		{Resource: imageResource, SizeKiB: 10485760, Exact: true, Minor: 1000, DevicesUnread: unread},
	}

	if !reflect.DeepEqual(s.Volumes, volumes) {
		t.Errorf("the volumes are %+v, want %+v", s.Volumes, volumes)
	}
}

// replicaOf is the replica of the resource name on node.
func replicaOf(t *testing.T, s *linstor.State, name, node string) linstor.Replica {
	t.Helper()

	for _, r := range s.Resources {
		for _, replica := range r.Replicas {
			if r.Name == name && replica.Node == node {
				return replica
			}
		}
	}

	t.Fatalf("no replica of %s on %s in %+v, the lists unread %q", name, node, s.Resources, s.Unread)

	return linstor.Replica{}
}

// The other answers are those of app, which differ from what this controller had in free space and the snapshot alone.
func TestObserveASatelliteOfAnotherVersion(t *testing.T) {
	ctl := serveController(t, recorded(t, "node-3-version-mismatch", "app"))
	s := observe(t, newTarget(t), formed(t, threeNodes(t), ctl.URL))

	if s.Satellites["node-3"].Connection != "VERSION_MISMATCH" {
		t.Fatalf("node-3 is %+v, want it at VERSION_MISMATCH", s.Satellites["node-3"])
	}

	for _, name := range []string{appResource, imageResource} {
		want := linstor.Replica{Node: "node-3", Diskless: true, Disks: []string{""}, Connections: map[string]string{}, Replication: map[string]string{}}

		got := replicaOf(t, s, name, "node-3")
		if !reflect.DeepEqual(got, want) {
			t.Errorf("the replica of %s on node-3 is %+v, want %+v", name, got, want)
		}

		for node, peer := range map[string]string{"node-1": "node-2", "node-2": "node-1"} {
			got = replicaOf(t, s, name, node)
			if !maps.Equal(got.Connections, map[string]string{peer: "Connected", "node-3": "Connecting"}) || !maps.Equal(got.Replication, map[string]string{peer: "Established"}) {
				t.Errorf("the replica of %s on %s has the connections %v and replication %v, want node-3 at Connecting and not replicating", name, node, got.Connections, got.Replication)
			}
		}
	}
}

// A virtual machine's resource has two volumes, whose replication states share a peer.
func TestObserveAResourceOfTwoVolumes(t *testing.T) {
	answers := recorded(t, "app")
	answers["/v1/view/resources"] = []byte(`[{"name": "` + appResource + `", "node_name": "node-1", "flags": ["DRBD_DELETE"], "volumes": [
		{"state": {"disk_state": "UpToDate", "replication_states": {"node-2": {"replication_state": "SyncSource"}, "node-3": {"replication_state": "Established"}}}},
		{"state": {"disk_state": "Inconsistent", "replication_states": {"node-2": {"replication_state": "Established"}, "node-3": {"replication_state": "SyncTarget"}}}}
	]}]`)

	s := observe(t, newTarget(t), formed(t, threeNodes(t), serveController(t, answers).URL))

	want := linstor.Replica{
		Node:        "node-1",
		Deleting:    true,
		Disks:       []string{"UpToDate", "Inconsistent"},
		Connections: map[string]string{},
		Replication: map[string]string{"node-2": "SyncSource", "node-3": "SyncTarget"},
	}

	got := replicaOf(t, s, appResource, "node-1")
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("the replica is %+v, want %+v", got, want)
	}
}

func TestObserveASatelliteWithoutAnAddress(t *testing.T) {
	answers := recorded(t, "app")
	answers["/v1/nodes"] = []byte(`[{"name": "node-1", "net_interfaces": [{"name": "default", "is_active": true}]}]`)

	s := observe(t, newTarget(t), formed(t, threeNodes(t), serveController(t, answers).URL))
	if s.Unread != "" || s.Satellites["node-1"].Address != "" {
		t.Fatalf("the satellites are %+v, the lists unread %q, want node-1 without an address", s.Satellites, s.Unread)
	}
}

func TestObserveAControllerThatDoesNotAnswer(t *testing.T) {
	savedDial, savedRequest := module.DialTimeout, module.RequestTimeout

	t.Cleanup(func() { module.DialTimeout, module.RequestTimeout = savedDial, savedRequest })

	module.DialTimeout, module.RequestTimeout = time.Second, time.Second

	for _, tc := range []struct{ name, connection, want string }{
		{"refused", "http://" + fake.Refused(t), "connection refused"},
		{"stalled", "http://" + fake.Stalled(t), "took over 1s"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			began := time.Now()
			s := observe(t, newTarget(t), formed(t, threeNodes(t), tc.connection))

			took := time.Since(began)
			if took > 3*time.Second {
				t.Errorf("the observation took %s, want about a second at most", took)
			}

			if !strings.Contains(s.Controller.Unread, tc.want) || !strings.Contains(s.Unread, tc.want) || s.Controller.Connection != tc.connection {
				t.Errorf("the controller is %+v, the lists unread %q, want both unread with %q", s.Controller, s.Unread, tc.want)
			}

			requireMembersRead(t, s)
		})
	}

	for _, list := range []string{"/v1/view/resources", "/v1/resource-groups"} {
		answers := recorded(t, "app")
		delete(answers, list)

		s := observe(t, newTarget(t), formed(t, threeNodes(t), serveController(t, answers).URL))
		if s.Controller.Version != "1.35.3" || s.Controller.Unread != "" || !strings.Contains(s.Unread, "404") || len(s.Satellites) != 0 {
			t.Errorf("with %s failing the state is %+v, want the controller read, no list and why", list, s)
		}
	}
}

func TestObserveLeavesOutSecrets(t *testing.T) {
	answers := recorded(t, "app")

	for uri, secret := range map[string]string{
		"/v1/view/resources": "SECRET-RESOURCE",
		"/v1/resource-definitions?with_volume_definitions=true": "SECRET-DEFINITION",
	} {
		if !bytes.Contains(answers[uri], []byte(`"secret": "<redacted>"`)) {
			t.Fatalf("%s has no secret to replace", uri)
		}

		answers[uri] = bytes.ReplaceAll(answers[uri], []byte("<redacted>"), []byte(secret))
		answers[uri] = bytes.ReplaceAll(answers[uri], []byte(`"props": {`), []byte(`"props": {
			"DrbdOptions/Net/shared-secret": "SECRET-NET",
			"Aux/Incus/token": "SECRET-TOKEN",
			"Aux/Incus/snapshot-name/token": "incus-volume-0",`))
	}

	s := observe(t, newTarget(t), formed(t, threeNodes(t), serveController(t, answers).URL))
	if len(s.Resources) != 2 || !slices.Equal(s.Resources[0].Snapshots, []string{"s1", "token"}) {
		t.Fatalf("the resources are %+v, the lists unread %q, want the snapshots s1 and token of the first of two", s.Resources, s.Unread)
	}

	part, err := json.Marshal(s)
	if err != nil || bytes.Contains(part, []byte("SECRET")) || bytes.Contains(part, []byte("shared-secret")) {
		t.Fatalf("the part is %s, %v, want none of the secrets in it", part, err)
	}
}

func TestObserveNamesIncusVolumesAsLINSTORDoes(t *testing.T) {
	nodes := threeNodes(t)

	const volumes = "/1.0/storage-pools/remote/volumes"

	nodes[0].Handle("/1.0/storage-pools/remote", api.StoragePool{Name: "remote", Driver: "linstor"})
	nodes[0].Handle(volumes, []api.StorageVolume{
		{Type: "virtual-machine", Name: "db", Project: "team"},
		{Type: "container", Name: "app", Project: "default"},
		{Type: "image", Name: fingerprint, Project: "default"},
		{Type: "custom", Name: "files", Project: "default"},
	})
	nodes[0].Handle(volumes+"/container/app/snapshots", []string{volumes + "/container/app/snapshots/s1"})
	nodes[0].Handle(volumes+"/virtual-machine/db/snapshots", []string{})
	nodes[0].Handle(volumes+"/custom/files/snapshots", []string{})

	c := formed(t, nodes, "")
	cluster.From(c).Drivers = map[string]cluster.Driver{"local": {Name: "zfs"}, "remote": {Name: "linstor"}}

	s := observe(t, newTarget(t), c)

	want := []string{
		"containers/incus-volume-app",
		"containers/incus-volume-app/s1",
		"custom/incus-volume-default_files",
		"images/incus-volume-" + fingerprint,
		"virtual-machines/incus-volume-team_db",
	}

	if !slices.Equal(s.Incus, want) || s.IncusUnread != "" {
		t.Fatalf("Incus has %q, unread %q, want %q", s.Incus, s.IncusUnread, want)
	}

	asked := nodes[0].Requests()
	if !slices.Contains(asked, "GET "+volumes+"/virtual-machine/db/snapshots?project=team") {
		t.Errorf("the requests are %v, want the snapshots of db asked for in its project", asked)
	}

	nodes[0].Handle("/1.0/storage-pools/remote", api.StoragePool{StoragePoolPut: api.StoragePoolPut{Config: api.ConfigMap{"linstor.volume.prefix": "lab-"}}})

	s = observe(t, newTarget(t), c)
	if !slices.Contains(s.Incus, "containers/lab-app/s1") {
		t.Errorf("with the pool's prefix lab- Incus has %q, unread %q, want containers/lab-app/s1", s.Incus, s.IncusUnread)
	}

	nodes[0].HandleFunc(volumes+"/container/app/snapshots", func(*http.Request) (int, any) { return http.StatusInternalServerError, "boom" })

	s = observe(t, newTarget(t), c)
	if len(s.Incus) != 0 || !strings.Contains(s.IncusUnread, "boom") {
		t.Errorf("with a list failing Incus has %q, unread %q, want nothing and why", s.Incus, s.IncusUnread)
	}

	cluster.From(c).PoolsUnread = "no answer"

	s = observe(t, newTarget(t), c)
	if !strings.Contains(s.IncusUnread, "no answer") {
		t.Errorf("with the pools unread Incus is unread %q, want why", s.IncusUnread)
	}
}

func TestObserveWhatEachPoolPlacesOn(t *testing.T) {
	nodes := threeNodes(t)
	c := formed(t, nodes, serveController(t, recorded(t, "app")).URL)
	cluster.From(c).Drivers = map[string]cluster.Driver{"local": {Name: "zfs"}}

	for pool, group := range map[string]string{"remote": "", "any": "DfltRscGrp", "unlisted": "gone", "volumes-unread": "remote"} {
		cluster.From(c).Drivers[pool] = cluster.Driver{Name: "linstor"}

		config := api.ConfigMap{}
		if group != "" {
			config["linstor.resource_group.name"] = group
		}

		nodes[0].Handle("/1.0/storage-pools/"+pool, api.StoragePool{Name: pool, Driver: "linstor", StoragePoolPut: api.StoragePoolPut{Config: config}})

		if pool != "volumes-unread" {
			nodes[0].Handle("/1.0/storage-pools/"+pool+"/volumes", []api.StorageVolume{})
		}
	}

	s := observe(t, newTarget(t), c)
	groups := map[string]string{"remote": "remote", "any": "DfltRscGrp", "unlisted": "gone", "volumes-unread": "remote"}
	places := map[string][]string{"remote": {"linstor"}, "any": {}, "volumes-unread": {"linstor"}}

	if !maps.Equal(s.ResourceGroups, groups) || !reflect.DeepEqual(s.PlacesOn, places) || !strings.Contains(s.IncusUnread, "pool volumes-unread") {
		t.Fatalf("the pools have the groups %v and place on %v, Incus unread %q, want %v and %v, and why the volumes of one weren't read", s.ResourceGroups, s.PlacesOn, s.IncusUnread, groups, places)
	}
}

func TestReadVolumesOfALargePool(t *testing.T) {
	const (
		volumes = "/1.0/storage-pools/remote/volumes"
		count   = 200
	)

	var (
		listed []api.StorageVolume
		want   []string

		mu         sync.Mutex
		busy, most int // the requests for snapshots at once, now and at most
	)

	nodes := threeNodes(t)

	for i := range count {
		name := fmt.Sprintf("app-%03d", i)
		listed = append(listed, api.StorageVolume{Type: "container", Name: name, Project: "default"})
		want = append(want, "containers/incus-volume-"+name, "containers/incus-volume-"+name+"/s1")

		nodes[0].HandleFunc(volumes+"/container/"+name+"/snapshots", func(r *http.Request) (int, any) {
			mu.Lock()
			busy++
			most = max(most, busy)
			mu.Unlock()

			time.Sleep(50 * time.Millisecond)

			mu.Lock()
			busy--
			mu.Unlock()

			return http.StatusOK, []string{r.URL.Path + "/s1"}
		})
	}

	nodes[0].Handle("/1.0/storage-pools/remote", api.StoragePool{Name: "remote", Driver: "linstor"})
	nodes[0].Handle(volumes, listed)

	c := formed(t, nodes, "")
	cluster.From(c).Drivers = map[string]cluster.Driver{"remote": {Name: "linstor"}}

	s := observe(t, newTarget(t), c)

	if !slices.Equal(s.Incus, want) || s.IncusUnread != "" {
		t.Errorf("Incus has %d names, unread %q, want the %d of %d volumes and their snapshots", len(s.Incus), s.IncusUnread, len(want), count)
	}

	if most < 2 || most > 10 {
		t.Errorf("the observation had %d requests at once, want several and 10 at most", most)
	}
}

func TestReadVolumesStopsAtTheFirstFailure(t *testing.T) {
	saved := module.RequestTimeout

	t.Cleanup(func() { module.RequestTimeout = saved })

	module.RequestTimeout = 2 * time.Second

	const volumes = "/1.0/storage-pools/remote/volumes"

	nodes := threeNodes(t)

	var listed []api.StorageVolume

	for i := range 200 {
		name := fmt.Sprintf("app-%03d", i)
		listed = append(listed, api.StorageVolume{Type: "container", Name: name, Project: "default"})

		// All but one hang, until Virga gives them up.
		nodes[0].HandleFunc(volumes+"/container/"+name+"/snapshots", func(r *http.Request) (int, any) {
			if name != "app-005" {
				<-r.Context().Done()
			}

			return http.StatusInternalServerError, "boom"
		})
	}

	nodes[0].Handle("/1.0/storage-pools/remote", api.StoragePool{Name: "remote", Driver: "linstor"})
	nodes[0].Handle(volumes, listed)

	c := formed(t, nodes, "")
	cluster.From(c).Drivers = map[string]cluster.Driver{"remote": {Name: "linstor"}}

	s := observe(t, newTarget(t), c)
	if len(s.Incus) != 0 || s.IncusUnread != "pool remote: the snapshots of container app-005: boom" {
		t.Errorf("Incus has %d names, unread %q, want none and the first failure", len(s.Incus), s.IncusUnread)
	}

	asked := slices.DeleteFunc(nodes[0].Requests(), func(r string) bool { return !strings.Contains(r, "/snapshots") })
	if len(asked) > 10 {
		t.Errorf("%d volumes were asked for their snapshots, want none after the failure among the first 10", len(asked))
	}
}

// stderrOf is what run writes to os.Stderr.
func stderrOf(t *testing.T, run func()) string {
	t.Helper()

	f, err := os.Create(filepath.Join(t.TempDir(), "stderr"))
	if err != nil {
		t.Fatal(err)
	}

	defer f.Close()

	saved := os.Stderr
	os.Stderr = f

	defer func() { os.Stderr = saved }()

	run()

	content, err := os.ReadFile(f.Name())
	if err != nil {
		t.Fatal(err)
	}

	return string(content)
}

func TestClientTakesNothingFromTheShell(t *testing.T) {
	var asked []*http.Request

	answers := answering(recorded(t, "app"))
	ctl := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r)
		answers.ServeHTTP(w, r)
	}))
	ctl.TLS = &tls.Config{ClientAuth: tls.RequestClientCert}
	ctl.Config.ErrorLog = log.New(io.Discard, "", 0)
	ctl.StartTLS()
	t.Cleanup(ctl.Close)

	write := func(name, content string) string {
		path := filepath.Join(t.TempDir(), name)

		err := os.WriteFile(path, []byte(content), 0o600)
		if err != nil {
			t.Fatal(err)
		}

		return path
	}

	// What the shell has would reach this controller and be accepted by it.
	cert, key := fake.ClientCertificate(t)
	t.Setenv("LS_USERNAME", "operator")
	t.Setenv("LS_PASSWORD", "hunter2")
	t.Setenv("LS_CONTROLLERS", "http://127.0.0.1:1")
	t.Setenv("LS_BEARER_TOKEN_FILE", write("token", "bearer"))
	t.Setenv("LS_USER_CERTIFICATE_FILE", write("cert.pem", cert))
	t.Setenv("LS_USER_KEY_FILE", write("key.pem", key))
	t.Setenv("LS_ROOT_CA_FILE", write("ca.pem", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ctl.Certificate().Raw}))))

	c := formed(t, threeNodes(t), ctl.URL)

	var s *linstor.State

	written := stderrOf(t, func() { s = observe(t, newTarget(t), c) })

	if s.Controller.Version != "1.35.3" || s.Unread != "" || len(asked) != 6 {
		t.Fatalf("the controller is %+v, the lists unread %q after %d requests, want it read in 6", s.Controller, s.Unread, len(asked))
	}

	for _, r := range asked {
		if r.Header.Get("Authorization") != "" || len(r.TLS.PeerCertificates) != 0 {
			t.Errorf("%s has the Authorization %q and %d client certificates, want neither", r.URL, r.Header.Get("Authorization"), len(r.TLS.PeerCertificates))
		}
	}

	if written != "" {
		t.Errorf("the observation wrote to stderr:\n%s", written)
	}

	missing := filepath.Join(t.TempDir(), "missing.pem")
	t.Setenv("LS_ROOT_CA_FILE", missing)

	s = observe(t, newTarget(t), c)
	if !strings.Contains(s.Controller.Unread, missing) || !strings.Contains(s.Controller.InstanceUnread, missing) || !strings.Contains(s.Unread, missing) {
		t.Errorf("with LS_ROOT_CA_FILE at a file that isn't there the controller is %+v, the lists unread %q, want all unread with its name", s.Controller, s.Unread)
	}
}

func TestObserveReadsPlaceCounts(t *testing.T) {
	answers := recorded(t, "app")
	answers["/v1/resource-groups"] = []byte(`[{"name": "remote", "select_filter": {"place_count": 2}}, {"name": "three", "select_filter": {"place_count": 3}}, {"name": "bare"}]`)

	s := observe(t, newTarget(t), formed(t, threeNodes(t), serveController(t, answers).URL))

	want := map[string]int{"remote": 2, "three": 3}
	if !maps.Equal(s.PlaceCounts, want) {
		t.Fatalf("the place counts are %v, the lists unread %q, want %v", s.PlaceCounts, s.Unread, want)
	}
}

func TestObserveReadsOSPools(t *testing.T) {
	answers := recorded(t, "app")
	answers["/v1/view/storage-pools"] = []byte(`[
		{"node_name": "node-1", "storage_pool_name": "linstor", "provider_kind": "ZFS_THIN", "props": {"StorDriver/StorPoolName": "linstor/linstor"}},
		{"node_name": "node-1", "storage_pool_name": "whole", "provider_kind": "ZFS", "props": {"StorDriver/StorPoolName": "data"}},
		{"node_name": "node-1", "storage_pool_name": "lvm", "provider_kind": "LVM_THIN", "props": {"StorDriver/StorPoolName": "vg/thin"}},
		{"node_name": "node-1", "storage_pool_name": "unnamed", "provider_kind": "ZFS_THIN"},
		{"node_name": "node-1", "storage_pool_name": "DfltDisklessStorPool", "provider_kind": "DISKLESS"},
		{"node_name": "node-2", "storage_pool_name": "DfltDisklessStorPool", "provider_kind": "DISKLESS"}
	]`)

	s := observe(t, newTarget(t), formed(t, threeNodes(t), serveController(t, answers).URL))

	want := map[string]string{"linstor": "linstor", "whole": "data"}
	if !maps.Equal(s.Satellites["node-1"].OSPools, want) || s.Satellites["node-2"].OSPools != nil {
		t.Fatalf("the satellites are %+v, the lists unread %q, want node-1 over %v and node-2 over none", s.Satellites, s.Unread, want)
	}
}

func TestStateRoundTrips(t *testing.T) {
	ctl := serveController(t, recorded(t, "node-3-version-mismatch", "app"))
	observed := observe(t, newTarget(t), formed(t, threeNodes(t), ctl.URL))

	if observed.Unread != "" || len(observed.Resources) == 0 {
		t.Fatalf("the state is %+v, want the controller's lists in it", observed)
	}

	data, err := json.Marshal(observed)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}

	decoded, err := linstor.Module{}.DecodePart(data)
	if err != nil || !reflect.DeepEqual(decoded, observed) {
		t.Fatalf("DecodePart() = %+v, %v, want %+v", decoded, err, observed)
	}

	_, err = linstor.Module{}.DecodePart([]byte(`{"colour": "red"}`))
	if err == nil || !strings.Contains(err.Error(), "colour") {
		t.Fatalf("DecodePart() of a field the binary doesn't know = %v, want an error naming it", err)
	}
}
