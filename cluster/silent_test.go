package cluster_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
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
)

// notAskedAgain follows the host in the reason of one that was silent before in the observation.
const notAskedAgain = "took a request and didn't answer in time, and is not asked again in this observation"

// roundTripFunc is a function as an http.RoundTripper.
type roundTripFunc func(r *http.Request) (*http.Response, error)

// RoundTrip is f(r).
func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

// requireRead fails the test unless both modules read name in c.
func requireRead(t *testing.T, c *model.Cluster, name string) {
	t.Helper()

	node, unread := cluster.From(c).Nodes[name], incusos.From(c).Nodes[name].Unread
	if node != (cluster.Node{Answers: true, Clustered: true}) || unread != "" {
		t.Errorf("%s is %+v to cluster and unread %q to incusos, want it read by both", name, node, unread)
	}
}

// requireLists fails the test unless c has threeMembers' instance and their pool on each of them.
func requireLists(t *testing.T, c *model.Cluster) {
	t.Helper()

	s := cluster.From(c)
	if s.Unread != "" || len(s.Instances) != 1 || s.PoolsUnread != "" || len(s.Pools["data"]) != 3 {
		t.Errorf("the instances are %+v, unread %q, and the pools %+v, unread %q, want the one instance and data on three members", s.Instances, s.Unread, s.Pools, s.PoolsUnread)
	}

	for name, pool := range s.Pools["data"] {
		if pool != (cluster.Pool{Status: "Created"}) {
			t.Errorf("data is %+v on %s, want it Created", pool, name)
		}
	}
}

// osAPI is what a node's IncusOS answers, as far as incusos needs it to read the node.
func osAPI() map[string]any {
	return map[string]any{
		"/os/1.0":                          map[string]any{},
		"/os/1.0/applications":             []string{},
		"/os/1.0/system/update":            map[string]any{},
		"/os/1.0/system/provider":          map[string]any{},
		"/os/1.0/system/storage":           map[string]any{},
		"/os/1.0/system/security":          map[string]any{},
		"/os/1.0/system/fallback-listener": map[string]any{},
	}
}

// serveOS makes node answer as an IncusOS node, and for every node it passes a request on to.
func serveOS(node *fake.Node) {
	for path, metadata := range osAPI() {
		node.Handle(path, metadata)
	}
}

// hang makes node take the requests to path for target, "" for node itself, and never answer them. Those for another it answers with nothing, and those it took are held until the test ends.
func hang(t *testing.T, node *fake.Node, path, target string) {
	t.Helper()

	ended := make(chan struct{})
	t.Cleanup(func() { close(ended) })

	node.HandleFunc(path, func(r *http.Request) (int, any) {
		if r.URL.Query().Get("target") == target {
			<-ended
		}

		return http.StatusOK, map[string]any{}
	})
}

// delay makes node answer the requests to path for target after d, and the others at once.
func delay(node *fake.Node, path, target string, d time.Duration) {
	node.HandleFunc(path, func(r *http.Request) (int, any) {
		if r.URL.Query().Get("target") == target {
			time.Sleep(d)
		}

		return http.StatusOK, map[string]any{}
	})
}

// remoteTarget is a real cluster's target behind a remote whose only address is node's.
func remoteTarget(t *testing.T, node *fake.Node) *module.Target {
	t.Helper()

	cert, key := fake.ClientCertificate(t)

	return &module.Target{Name: "home", Entries: []string{node.URL()}, ClientCertificate: cert, ClientKey: key, ServerCertificate: node.Certificate()}
}

// readAgain is a module that reads node's IncusOS and its Incus at its own address once more, after cluster.
type readAgain struct {
	node string
}

func (readAgain) Name() string                   { return "again" }
func (readAgain) Reads() []string                { return []string{"incusos", "cluster"} }
func (readAgain) DecodePart([]byte) (any, error) { return nil, nil }
func (readAgain) Checks() []model.NamedCheck     { return nil }

// Observe is the text of the two reads' errors.
func (m readAgain) Observe(ctx context.Context, t *module.Target, c *model.Cluster, _ json.RawMessage) (any, error) {
	address := c.Nodes[m.node].Address

	client, err := incusos.NewClient(t.To(c, m.node), incusos.Endpoint{Name: m.node, Address: address})
	if err != nil {
		return nil, err
	}

	_, err = t.Incus(ctx, "https://"+address)

	return fmt.Sprint(client.Get(ctx, "/1.0", nil), err), nil
}

func TestAnObservationAsksEachAPIOfASilentNodeOnce(t *testing.T) {
	dial, request := module.DialTimeout, module.RequestTimeout
	shorten(t, time.Second, 3*time.Second)

	nodes := threeMembers(t)
	serveOS(nodes[1])
	nodes[1].Handle("/1.0/cluster/members", []api.ClusterMember{
		member("node-1", nodes[0], "Offline", "no heartbeat"),
		member("node-2", nodes[1], "Online", "Fully operational"),
	})
	hang(t, nodes[0], "/1.0", "")
	hang(t, nodes[0], "/os/1.0/system/update", "")

	var logged atomic.Int32

	// The core asks node-2 alone, so what node-1 sees is the modules'.
	target := remoteTarget(t, nodes[1])
	target.Wrap = func(next http.RoundTripper) http.RoundTripper {
		return roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host == nodes[0].Addr() && !r.URL.Query().Has("target") {
				logged.Add(1)
			}

			return next.RoundTrip(r)
		})
	}

	modules := []module.Module{incusos.Module{}, cluster.Module{}, readAgain{node: "node-1"}}
	began := time.Now()

	c, err := module.Observe(t.Context(), target, modules)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	// The first read of its IncusOS has 3 seconds, and the one of its Incus one.
	took := time.Since(began)
	if took >= 6*time.Second {
		t.Errorf("the observation took %s, want the 3 seconds of node-1's IncusOS and the second of its Incus", took)
	}

	got := nodes[0].Requests()
	if !slices.Equal(got, []string{"GET /os/1.0/system/update", "GET /1.0"}) || logged.Load() != 2 {
		t.Errorf("node-1 saw %v and the run logged %d requests to it, want one to its IncusOS and then one to its Incus", got, logged.Load())
	}

	node, unread := cluster.From(c).Nodes["node-1"], incusos.From(c).Nodes["node-1"].Unread
	if !node.Answers || node.Unread == "" || !strings.Contains(unread, "the read took over 3s") {
		t.Errorf("node-1 is %+v to cluster and unread %q to incusos, want it unread by both, past its deadline to incusos", node, unread)
	}

	again := fmt.Sprint(c.Part("again"))
	if strings.Count(again, nodes[0].Addr()+" "+notAskedAgain) != 2 {
		t.Errorf("a third module reads node-1 with %q, want both its APIs refused", again)
	}

	requireRead(t, c, "node-2")

	serveOS(nodes[0])
	nodes[0].Handle("/1.0", server("node-1", true))

	module.DialTimeout, module.RequestTimeout = dial, request

	_, err = target.Incus(t.Context(), nodes[0].URL())
	if err != nil {
		t.Errorf("outside an observation Incus() of node-1 = %v, want it asked", err)
	}

	c = observe(t, target)

	requireRead(t, c, "node-1")
	requireRead(t, c, "node-2")
}

func TestAnObservationReadsAClusterWhoseOSHangs(t *testing.T) {
	shorten(t, module.DialTimeout, 3*time.Second)

	nodes := threeMembers(t)
	hang(t, nodes[0], "/os/1.0/system/update", "")

	c := observe(t, remoteTarget(t, nodes[0]))

	if incusos.From(c).Nodes["node-1"].Unread == "" {
		t.Error("incusos read node-1, want it unread with a reason")
	}

	requireLists(t, c)

	node := cluster.From(c).Nodes["node-1"]
	if node != (cluster.Node{Answers: true, Clustered: true}) {
		t.Errorf("node-1 is %+v to cluster, want it read", node)
	}
}

func TestAnObservationReadsThroughTheOneMemberOnline(t *testing.T) {
	shorten(t, time.Second, 2*time.Second)

	nodes := threeMembers(t)
	for _, n := range nodes {
		n.Handle("/1.0/cluster/members", []api.ClusterMember{
			member("node-1", nodes[0], "Evacuated", "Unavailable due to maintenance"),
			member("node-2", nodes[1], "Online", "Fully operational"),
			member("node-3", nodes[2], "Offline", "no heartbeat"),
		})
	}

	nodes[2].Stop()

	// node-1 answers the core first, which cancels its request to node-2.
	nodes[1].HandleFunc("/1.0", func(*http.Request) (int, any) {
		time.Sleep(300 * time.Millisecond)

		return http.StatusOK, server("node-2", true)
	})
	hang(t, nodes[1], "/os/1.0/system/update", "")

	requireLists(t, observe(t, envTarget(t, nodes)))
}

func TestAnObservationReadsThePoolsOfANodeWhoseOSHangsThroughAMember(t *testing.T) {
	shorten(t, module.DialTimeout, 2*time.Second)

	nodes := threeMembers(t)
	hang(t, nodes[0], "/os/1.0/system/update", "node-2")
	nodes[1].Stop()

	c := observe(t, remoteTarget(t, nodes[0]))

	if incusos.From(c).Nodes["node-2"].Unread == "" {
		t.Error("incusos read node-2, want it unread with a reason")
	}

	requireLists(t, c)
}

func TestAnObservationReadsTheOSOfANodeWhoseIncusHangs(t *testing.T) {
	shorten(t, module.DialTimeout, 2*time.Second)

	node := fake.NewNode(t)
	serveOS(node)
	hang(t, node, "/1.0", "")

	c := observe(t, envTarget(t, []*fake.Node{node}))

	unread := incusos.From(c).Nodes["node-1"].Unread
	if unread != "" {
		t.Errorf("node-1 is unread %q to incusos, want it read", unread)
	}

	// The core took the time its Incus has.
	unread = cluster.From(c).Nodes["node-1"].Unread
	asked := slices.DeleteFunc(node.Requests(), func(r string) bool { return r != "GET /1.0" })

	if len(asked) != 1 || !strings.Contains(unread, notAskedAgain) {
		t.Errorf("node-1 was asked for its Incus %d times and is unread %q to cluster, want the core's request alone", len(asked), unread)
	}
}

func TestASlowNodeThroughAMemberIsNotLost(t *testing.T) {
	shorten(t, module.DialTimeout, 4*time.Second)

	nodes := threeMembers(t)
	serveOS(nodes[0])
	delay(nodes[0], "/os/1.0/system/update", "node-2", 2500*time.Millisecond)
	nodes[0].Handle("/1.0/cluster/members", []api.ClusterMember{
		member("node-1", nodes[0], "Online", "Fully operational", "database-leader"),
		member("node-2", nodes[1], "Offline", "no heartbeat", "database"),
		member("node-3", nodes[2], "Online", "Fully operational", "database"),
	})
	nodes[1].Stop()
	nodes[2].Stop()

	c := observe(t, remoteTarget(t, nodes[0]))

	node := incusos.From(c).Nodes["node-2"]
	if node.Unread != "" || node.Route != incusos.RouteMember {
		t.Errorf("node-2 is unread %q by the route %q, want it read through node-1", node.Unread, node.Route)
	}

	requireFails(t, gateOf(t, removePlan(c, "node-2"), "node-2 is lost")(c), "IncusOS on node-2 answers by route member")
}
