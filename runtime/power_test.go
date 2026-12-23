package runtime_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/runtime"
)

// server is what a node's own Incus answers on GET /1.0, clustered or not.
func server(clustered bool) api.Server {
	s := api.Server{}
	s.Environment.ServerClustered = clustered

	return s
}

// nodesAt is an environment's target with node-1, node-2 and on at the addresses.
func nodesAt(t *testing.T, addresses ...string) *module.Target {
	t.Helper()

	cert, key := fake.ClientCertificate(t)
	target := &module.Target{Name: "lab", Virtual: true, Addresses: map[string]string{}, ClientCertificate: cert, ClientKey: key, Insecure: true}

	for i, address := range addresses {
		target.Addresses[fmt.Sprintf("node-%d", i+1)] = address
	}

	return target
}

// askFormed asks node-1, node-2 and on at the addresses whether they are a cluster within deadline, with a 10 ms interval, and is what the run printed.
func askFormed(t *testing.T, deadline time.Duration, addresses ...string) (string, bool, error) {
	t.Helper()

	r, out := start(t, runtime.Options{Target: nodesAt(t, addresses...)})
	runtime.SetInterval(t, 10*time.Millisecond)

	formed, err := r.Formed(t.Context(), slices.Sorted(maps.Keys(r.Target().Addresses)), deadline)

	return out.String(), formed, err
}

func TestFormed(t *testing.T) {
	unclustered := fake.NewCluster(t, 2)
	for _, n := range unclustered {
		n.Handle("/1.0", server(false))
	}

	_, formed, err := askFormed(t, time.Minute, unclustered[0].Addr(), unclustered[1].Addr())
	if formed || err != nil {
		t.Errorf("Formed(two nodes unclustered) = %v, %v, want false", formed, err)
	}

	alone := fake.NewNode(t)
	alone.Handle("/1.0", server(false))

	_, formed, err = askFormed(t, time.Second, alone.Addr(), fake.Stalled(t))
	if formed || !errors.Is(err, runtime.ErrTimeout) || !slices.Contains(alone.Requests(), "GET /1.0") {
		t.Errorf("Formed(one node unclustered, one stalled) = %v, %v after the requests %v, want ErrTimeout after one or more", formed, err, alone.Requests())
	}

	up, down := fake.NewNode(t), fake.NewNode(t)
	up.Handle("/1.0", server(true))
	down.Stop()

	_, formed, err = askFormed(t, time.Minute, up.Addr(), down.Addr())
	if !formed || err != nil {
		t.Errorf("Formed(one node clustered, one stopped) = %v, %v, want true", formed, err)
	}

	var tries atomic.Int32

	late, stopped := fake.NewNode(t), fake.NewNode(t)
	late.HandleFunc("/1.0", func(*http.Request) (int, any) {
		if tries.Add(1) == 1 {
			return http.StatusServiceUnavailable, "starting up"
		}

		return http.StatusOK, server(true)
	})
	stopped.Stop()

	_, formed, err = askFormed(t, time.Minute, late.Addr(), stopped.Addr())
	if !formed || err != nil || tries.Load() != 2 {
		t.Errorf("Formed(a node that answers clustered at its second try) = %v, %v after %d tries, want true after 2", formed, err, tries.Load())
	}
}

func TestFormedEndsARoundAtTheFirstClustered(t *testing.T) {
	before := module.RequestTimeout
	module.RequestTimeout = 10 * time.Second

	t.Cleanup(func() {
		module.RequestTimeout = before
	})

	up := fake.NewNode(t)
	up.Handle("/1.0", server(true))

	begun := time.Now()

	_, formed, err := askFormed(t, time.Minute, fake.Stalled(t), up.Addr())

	took := time.Since(begun)
	if !formed || err != nil || took >= 2*time.Second {
		t.Errorf("Formed(node-1 stalled, node-2 clustered) = %v, %v after %s, want true within 2s", formed, err, took)
	}
}

func TestFormedPrintsItsReportWhenItChanges(t *testing.T) {
	down, alone := fake.NewNode(t), fake.NewNode(t)
	down.Stop()
	alone.Handle("/1.0", server(false))

	out, formed, err := askFormed(t, 100*time.Millisecond, down.Addr(), alone.Addr())

	var waiting []string

	for line := range strings.Lines(out) {
		if strings.HasPrefix(line, "wait the nodes say whether they are a cluster: waiting") {
			waiting = append(waiting, line)
		}
	}

	if len(waiting) != 1 || strings.Count(waiting[0], "node-1") != 1 {
		t.Errorf("the wait's waiting lines are %q, want one that names node-1 once", waiting)
	}

	if formed || !errors.Is(err, runtime.ErrTimeout) || !strings.Contains(err.Error(), "node-1") {
		t.Errorf("Formed(node-1 down, node-2 unclustered) = %v, %v, want ErrTimeout naming node-1", formed, err)
	}
}

// member makes n answer that it is clustered, and pass a request to each peer refuses doesn't hold for.
func member(n *fake.Node, refuses func(peer string) bool) {
	n.HandleFunc("/1.0", func(r *http.Request) (int, any) {
		peer := r.URL.Query().Get("target")
		if peer != "" && refuses(peer) {
			return http.StatusInternalServerError, "Target cluster member is unavailable"
		}

		return http.StatusOK, server(true)
	})
}

// askReached waits within deadline until the members at the addresses reach each other, with a 10 ms interval, and is what the run printed.
func askReached(t *testing.T, deadline time.Duration, addresses ...string) (string, error) {
	t.Helper()

	r, out := start(t, runtime.Options{Target: nodesAt(t, addresses...)})
	runtime.SetInterval(t, 10*time.Millisecond)

	err := r.Reached(t.Context(), slices.Sorted(maps.Keys(r.Target().Addresses)), deadline)

	return out.String(), err
}

func TestReachedWaitsUntilEveryMemberReachesTheOthers(t *testing.T) {
	var refused atomic.Int32

	nodes := fake.NewCluster(t, 3)
	member(nodes[0], func(string) bool { return false })
	member(nodes[1], func(peer string) bool { return peer == "node-1" && refused.Add(1) == 1 })
	nodes[2].Handle("/1.0", server(false))

	out, err := askReached(t, time.Minute, nodes[0].Addr(), nodes[1].Addr(), nodes[2].Addr())
	if err != nil || refused.Load() != 2 || !strings.Contains(out, "node-2 to node-1: Target cluster member is unavailable") {
		t.Errorf("Reached(node-2 refuses node-1 once, node-3 unclustered) = %v after %d requests for node-1, printing %q, want nil after 2", err, refused.Load(), out)
	}

	member(nodes[1], func(string) bool { return true })

	_, err = askReached(t, 100*time.Millisecond, nodes[0].Addr(), nodes[1].Addr())
	if !errors.Is(err, runtime.ErrTimeout) || !strings.Contains(err.Error(), "node-2 to node-1") {
		t.Errorf("Reached(node-2 always refuses node-1) = %v, want ErrTimeout naming both", err)
	}
}

func TestGatesHold(t *testing.T) {
	gated := intent(func(p *plan.Plan, _ *model.Cluster) {
		p.Gate("a", holds)
		p.Gate("b", fails("no list"))
	})

	err := runtime.GatesHold(nil, gated)(model.New())
	if err == nil || err.Error() != "gate b: no list" {
		t.Errorf("GatesHold(a holds, b fails with no list) = %v, want gate b: no list", err)
	}
}

// flickerModule is the world's part, which has listed on its odd observations only.
type flickerModule struct {
	worldModule
}

func (m flickerModule) Observe(context.Context, *module.Target, *model.Cluster, json.RawMessage) (any, error) {
	m.w.mu.Lock()
	defer m.w.mu.Unlock()

	m.w.observations++

	return map[string]bool{"listed": m.w.observations%2 == 1}, nil
}

func TestPowerOnPlansFromTheModelItsGatesHeldOn(t *testing.T) {
	var ran atomic.Int32

	gated := intent(func(p *plan.Plan, _ *model.Cluster) {
		p.Gate("the list was read", is("listed"))
		p.Step(plan.Step{Name: "a", Do: func(context.Context, *plan.Action) error {
			ran.Add(1)

			return nil
		}})
	})

	r, _ := start(t, runtime.Options{Target: lab(), Modules: []module.Module{flickerModule{worldModule{w: newWorld()}}}})
	runtime.SetInterval(t, 10*time.Millisecond)

	err := r.OperateOnceGatesHold(t.Context(), runtime.Request{Name: "test.op", Intent: gated}, time.Second)
	if err != nil || ran.Load() != 1 {
		t.Errorf("OperateOnceGatesHold(a list read on every other observation) = %v after %d runs of the step, want nil after 1", err, ran.Load())
	}
}

func TestOperateUsesTheModelItIsGiven(t *testing.T) {
	build := func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "a", Do: func(context.Context, *plan.Action) error { return nil }})
	}

	w := newWorld()

	_, _, err := operate(t, lab(), w, runtime.Request{}, build)
	if err != nil {
		t.Fatalf("Operate() = %v, want nil", err)
	}

	given := newWorld()
	r, _ := start(t, runtime.Options{Target: lab(), Modules: []module.Module{worldModule{w: given}}})

	c, err := r.Observe(t.Context())
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	before := given.observed()

	err = r.Operate(t.Context(), runtime.Request{Name: "test.op", Intent: intent(build), Observed: c})

	during := given.observed() - before
	if err != nil || during != w.observed()-1 {
		t.Errorf("Operate(Observed) = %v after %d observations, want nil after %d, one fewer than without it", err, during, w.observed()-1)
	}
}
