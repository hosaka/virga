package cluster_test

import (
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

// notAskedAgain is in the reason of a host that was silent before in the observation.
const notAskedAgain = "is not asked again in this observation"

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

// hang makes node take the requests to path and never answer them, until path is handled anew. Those it took are held until the test ends.
func hang(t *testing.T, node *fake.Node, path string) {
	t.Helper()

	ended := make(chan struct{})
	t.Cleanup(func() { close(ended) })

	node.HandleFunc(path, func(*http.Request) (int, any) {
		<-ended

		return http.StatusServiceUnavailable, "the test is over"
	})
}

// remoteTarget is a real cluster's target behind a remote whose only address is node's.
func remoteTarget(t *testing.T, node *fake.Node) *module.Target {
	t.Helper()

	cert, key := fake.ClientCertificate(t)

	return &module.Target{Name: "home", Entries: []string{node.URL()}, ClientCertificate: cert, ClientKey: key, ServerCertificate: node.Certificate()}
}

func TestAnObservationAsksASilentNodeOnce(t *testing.T) {
	usual := module.RequestTimeout
	shorten(t, module.DialTimeout, 3*time.Second)

	nodes := threeMembers(t)
	answers := map[string]any{
		"/1.0":                             server("node-1", true),
		"/os/1.0":                          map[string]any{},
		"/os/1.0/applications":             []string{},
		"/os/1.0/system/update":            map[string]any{},
		"/os/1.0/system/provider":          map[string]any{},
		"/os/1.0/system/storage":           map[string]any{},
		"/os/1.0/system/security":          map[string]any{},
		"/os/1.0/system/fallback-listener": map[string]any{},
	}

	for path, metadata := range answers {
		hang(t, nodes[0], path)

		if path != "/1.0" {
			nodes[1].Handle(path, metadata)
		}
	}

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

	c := observe(t, target)

	got := nodes[0].Requests()
	if !slices.Equal(got, []string{"GET /os/1.0/system/update"}) || logged.Load() != 1 {
		t.Errorf("node-1 saw %v and the run logged %d requests to it, want the first read of its IncusOS alone", got, logged.Load())
	}

	node, unread := cluster.From(c).Nodes["node-1"], incusos.From(c).Nodes["node-1"].Unread
	if !node.Answers || !strings.Contains(node.Unread, notAskedAgain) || !strings.Contains(unread, "the read took over 3s") {
		t.Errorf("node-1 is %+v to cluster and unread %q to incusos, want it unread by both, past its deadline to incusos", node, unread)
	}

	requireRead(t, c, "node-2")

	for path, metadata := range answers {
		nodes[0].Handle(path, metadata)
	}

	module.RequestTimeout = usual

	_, err := target.Incus(t.Context(), nodes[0].URL())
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
	hang(t, nodes[0], "/os/1.0/system/update")

	c := observe(t, remoteTarget(t, nodes[0]))

	if incusos.From(c).Nodes["node-1"].Unread == "" {
		t.Error("incusos read node-1, want it unread with a reason")
	}

	s := cluster.From(c)
	if s.Unread != "" || len(s.Instances) != 1 || s.PoolsUnread != "" || len(s.Pools["data"]) != 3 {
		t.Errorf("the instances are %+v, unread %q, and the pools %+v, unread %q, want the one instance and data on three members", s.Instances, s.Unread, s.Pools, s.PoolsUnread)
	}
}

func TestAnObservationAsksNoMoreOfANodeSilentToTheCore(t *testing.T) {
	shorten(t, module.DialTimeout, 2*time.Second)

	node := fake.NewNode(t)
	hang(t, node, "/1.0")

	c := observe(t, envTarget(t, []*fake.Node{node}))

	if !slices.Equal(node.Requests(), []string{"GET /1.0"}) {
		t.Errorf("node-1 saw %v, want the core's request alone", node.Requests())
	}

	for name, unread := range map[string]string{"cluster": cluster.From(c).Nodes["node-1"].Unread, "incusos": incusos.From(c).Nodes["node-1"].Unread} {
		if !strings.Contains(unread, notAskedAgain) {
			t.Errorf("node-1 is unread %q to %s, want that it %s", unread, name, notAskedAgain)
		}
	}
}
