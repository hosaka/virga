package module_test

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

// hanging is a listener that accepts connections and never answers, as a paused machine does.
type hanging struct {
	addr        string
	connections atomic.Int32
	reached     chan struct{} // closed at the first connection
}

// hang starts a hanging listener, closed with the test.
func hang(t *testing.T) *hanging {
	t.Helper()

	l := fake.Listen(t)
	h := &hanging{addr: l.Addr().String(), reached: make(chan struct{})}

	go func() {
		var held []net.Conn

		for {
			conn, err := l.Accept()
			if err != nil {
				break
			}

			held = append(held, conn)

			if h.connections.Add(1) == 1 {
				close(h.reached)
			}
		}

		for _, conn := range held {
			_ = conn.Close()
		}
	}()

	t.Cleanup(func() { _ = l.Close() })

	return h
}

// firstHangs is a cluster of three online members, of which node-1 hangs and the other two answer.
func firstHangs(t *testing.T) (*hanging, []*fake.Node) {
	t.Helper()

	first, nodes := hang(t), fake.NewCluster(t, 2)
	members := []api.ClusterMember{
		{ServerName: "node-1", URL: "https://" + first.addr, Status: "Online"},
		member("node-2", nodes[0], "Online", "Fully operational", "database-leader"),
		member("node-3", nodes[1], "Online", "Fully operational", "database"),
	}

	for i, node := range nodes {
		s := server(fmt.Sprintf("node-%d", i+2), true, node.Addr())
		s.Environment.CertificateFingerprint = fingerprint(t, node.Certificate())

		// The core asks every member at once, so its connection to the first is counted before it returns.
		node.HandleFunc("/1.0", func(r *http.Request) (int, any) {
			select {
			case <-first.reached:
			case <-r.Context().Done():
			}

			return http.StatusOK, s
		})
		node.Handle("/1.0/cluster/members", members)
	}

	return first, nodes
}

// behindRemote is a real cluster's target whose remote has the address that hangs first.
func behindRemote(t *testing.T, first *hanging, nodes []*fake.Node) *module.Target {
	t.Helper()

	target := realTarget(t, nodes...)
	target.Entries = append([]string{"https://" + first.addr}, target.Entries...)

	return target
}

// listed is a model that has a list of the members, which is all that Target.Cluster takes from it for a target with Entries.
func listed() *model.Cluster {
	c := model.New()
	c.Server = &model.Server{}
	c.Members["node-1"] = model.Member{Status: model.Online}

	return c
}

// urlOf is the URL that srv is a client for.
func urlOf(t *testing.T, srv incus.InstanceServer) string {
	t.Helper()

	info, err := srv.GetConnectionInfo()
	if err != nil {
		t.Fatalf("GetConnectionInfo: %v", err)
	}

	return info.URL
}

func TestClusterTriesTheAddressThatAnsweredFirst(t *testing.T) {
	first, nodes := firstHangs(t)
	remote := behindRemote(t, first, nodes)

	envFirst, envNodes := firstHangs(t)
	env := envTarget(t, envNodes)
	env.Addresses = map[string]string{"node-1": envFirst.addr, "node-2": envNodes[0].Addr(), "node-3": envNodes[1].Addr()}

	cases := []struct {
		name   string
		target *module.Target
		first  *hanging
	}{
		{"a real cluster", remote, first},
		{"an environment", env, envFirst},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, err := module.Observe(t.Context(), tc.target, nil)
			if err != nil {
				t.Fatalf("Observe: %v", err)
			}

			before, begin := tc.first.connections.Load(), time.Now()

			srv, err := tc.target.Cluster(t.Context(), c)
			took := time.Since(begin)

			if err != nil {
				t.Fatalf("Cluster: %v", err)
			}

			reached, seen := urlOf(t, srv), tc.first.connections.Load()-before
			if reached != "https://"+c.Server.Address || took >= time.Second || seen != 0 {
				t.Fatalf("Cluster() reached %s in %s with %d connections to the address that hangs, want the core's %s within 1 s and none", reached, took, seen, c.Server.Address)
			}
		})
	}
}

func TestClusterWithoutAnObservationTriesInOrder(t *testing.T) {
	first, nodes := firstHangs(t)

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()

	_, err := behindRemote(t, first, nodes).Cluster(ctx, listed())
	asked := slices.Concat(nodes[0].Requests(), nodes[1].Requests())

	if err == nil || first.connections.Load() != 1 || len(asked) != 0 {
		t.Fatalf("Cluster() = %v with %d connections to the first address, which hangs, and the requests %q to the others, want it to spend its time at the first", err, first.connections.Load(), asked)
	}
}

func TestClusterForgetsAnAddressThatIsNoCandidate(t *testing.T) {
	first, nodes := firstHangs(t)
	target := behindRemote(t, first, nodes)

	c, err := module.Observe(t.Context(), target, nil)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	gone, next := nodes[0], nodes[1]
	if c.Server.Address == next.Addr() {
		gone, next = next, gone
	}

	target.Entries = []string{"https://" + first.addr, next.URL()}
	seen := len(gone.Requests())

	shorten(t, time.Second)

	srv, err := target.Cluster(t.Context(), c)
	if err != nil {
		t.Fatalf("Cluster: %v", err)
	}

	reached := urlOf(t, srv)
	if reached != next.URL() || len(gone.Requests()) != seen {
		t.Fatalf("Cluster() reached %s and the address that was taken out saw %q, want %s and no new request", reached, gone.Requests()[seen:], next.URL())
	}
}

func TestClusterRemembersWhatItReached(t *testing.T) {
	shorten(t, time.Second)

	first, nodes := firstHangs(t)
	target := behindRemote(t, first, nodes)
	module.NoteAnswered(target, "https://"+fake.Refused(t))

	for _, call := range []string{"first", "second"} {
		srv, err := target.Cluster(t.Context(), listed())
		if err != nil {
			t.Fatalf("the %s Cluster: %v", call, err)
		}

		reached := urlOf(t, srv)
		if reached != nodes[0].URL() || first.connections.Load() != 1 {
			t.Fatalf("after the %s Cluster() to %s the address that hangs saw %d connections, want %s and 1", call, reached, first.connections.Load(), nodes[0].URL())
		}
	}
}

func TestCopiesOfATargetShareTheAddress(t *testing.T) {
	first, nodes := firstHangs(t)
	target := behindRemote(t, first, nodes)

	// The observation reads through a copy of its own.
	m := reading{testModule: testModule{name: "a"}, read: func(ctx context.Context, observed *module.Target) {
		_, err := observed.Cluster(ctx, listed())
		if err != nil || first.connections.Load() != 1 {
			t.Errorf("a module's Cluster() = %v, and the address that hangs saw %d connections, want nil and the core's 1", err, first.connections.Load())
		}
	}}

	c, err := module.Observe(t.Context(), target, []module.Module{m})
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	// The cluster's own certificate, so that the copy reaches the members too.
	c.Nodes["node-4"] = model.Node{OwnCertificate: nodes[0].Certificate()}

	var wg sync.WaitGroup

	for i := range 20 {
		wg.Go(func() {
			to := target
			if i%2 == 0 {
				to = target.To(c, "node-4")
			}

			_, err := to.Cluster(t.Context(), c)
			if err != nil {
				t.Errorf("Cluster: %v", err)
			}
		})
	}

	wg.Wait()

	if first.connections.Load() != 1 {
		t.Fatalf("the address that hangs saw %d connections, want the core's 1", first.connections.Load())
	}
}
