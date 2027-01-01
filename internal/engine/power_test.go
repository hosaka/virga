package engine_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/topology"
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

	r, out := start(t, engine.Options{Target: nodesAt(t, addresses...)})
	engine.SetInterval(t, 10*time.Millisecond)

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
	if formed || !errors.Is(err, engine.ErrTimeout) || !slices.Contains(alone.Requests(), "GET /1.0") {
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
	down, late := fake.NewNode(t), fake.NewNode(t)
	down.Stop()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var answered atomic.Int32

	late.HandleFunc("/1.0", func(*http.Request) (int, any) {
		n := answered.Add(1)
		if n <= 2 {
			return http.StatusServiceUnavailable, "starting up"
		}

		if n == 5 {
			cancel()
		}

		return http.StatusOK, server(false)
	})

	r, out := start(t, engine.Options{Target: nodesAt(t, down.Addr(), late.Addr())})
	engine.SetInterval(t, 10*time.Millisecond)

	formed, err := r.Formed(ctx, []string{"node-1", "node-2"}, time.Minute)
	if formed || !errors.Is(err, context.Canceled) {
		t.Errorf("Formed(node-1 down, node-2 unclustered at last) = %v, %v, want context.Canceled", formed, err)
	}

	var waiting []string

	for line := range strings.Lines(out.String()) {
		if strings.HasPrefix(line, "wait the nodes say whether they are a cluster: waiting") {
			waiting = append(waiting, line)
		}
	}

	if len(waiting) != 2 || !strings.Contains(waiting[0], "starting up") || !strings.Contains(waiting[1], "node-2 isn't clustered") {
		t.Fatalf("the wait's waiting lines are %q, want one with node-2's 503, then one with node-2 not clustered", waiting)
	}

	for _, line := range waiting {
		if strings.Count(line, "node-1") != 1 {
			t.Errorf("the waiting line %q names node-1 %d times, want once", line, strings.Count(line, "node-1"))
		}
	}
}

func TestFormedTimesOut(t *testing.T) {
	down, alone := fake.NewNode(t), fake.NewNode(t)
	down.Stop()
	alone.Handle("/1.0", server(false))

	_, formed, err := askFormed(t, 100*time.Millisecond, down.Addr(), alone.Addr())
	if formed || !errors.Is(err, engine.ErrTimeout) || !strings.Contains(err.Error(), "node-1") {
		t.Errorf("Formed(node-1 down, node-2 unclustered) = %v, %v, want ErrTimeout naming node-1", formed, err)
	}
}

func TestGatesHold(t *testing.T) {
	gated := intent(func(p *plan.Plan, _ *model.Cluster) {
		p.Gate("a", holds)
		p.Gate("b", fails("no list"))
	})

	err := engine.GatesHold(nil, gated)(model.New())
	if err == nil || err.Error() != "gate b: no list" {
		t.Errorf("GatesHold(a holds, b fails with no list) = %v, want gate b: no list", err)
	}

	waiting := intent(func(p *plan.Plan, _ *model.Cluster) {
		p.Gate("a", unjudged("b"))
		p.Gate("b", fails(noRoute))
	})

	err = engine.GatesHold(nil, waiting)(model.New())
	if err == nil || err.Error() != "gate a: not judged, it waits on the gate b\ngate b: "+noRoute {
		t.Errorf("GatesHold(a waits on b, b fails) = %v, want a not judged and b with its reason", err)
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

	r, _ := start(t, engine.Options{Target: lab(), Modules: []module.Module{flickerModule{worldModule{w: newWorld()}}}})
	engine.SetInterval(t, 10*time.Millisecond)

	err := r.OperateOnceGatesHold(t.Context(), engine.Request{Name: "test.op", Intent: gated}, time.Second)
	if err != nil || ran.Load() != 1 {
		t.Errorf("OperateOnceGatesHold(a list read on every other observation) = %v after %d runs of the step, want nil after 1", err, ran.Load())
	}
}

func TestOperateUsesTheModelItIsGiven(t *testing.T) {
	build := func(p *plan.Plan, _ *model.Cluster) {
		p.Step(plan.Step{Name: "a", Do: func(context.Context, *plan.Action) error { return nil }})
	}

	w := newWorld()

	_, _, err := operate(t, lab(), w, engine.Request{}, build)
	if err != nil {
		t.Fatalf("Operate() = %v, want nil", err)
	}

	given := newWorld()
	r, _ := start(t, engine.Options{Target: lab(), Modules: []module.Module{worldModule{w: given}}})

	c, err := r.Observe(t.Context())
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	before := given.observed()

	err = r.Operate(t.Context(), engine.Request{Name: "test.op", Intent: intent(build), Observed: c})

	during := given.observed() - before
	if err != nil || during != w.observed()-1 {
		t.Errorf("Operate(Observed) = %v after %d observations, want nil after %d, one fewer than without it", err, during, w.observed()-1)
	}
}

// powerModule is the world's module, which powers a cluster off with off and on with on.
type powerModule struct {
	worldModule

	off, on op.Intent
}

func (m powerModule) Operations() []op.Definition {
	var ops []op.Definition

	for _, i := range []op.Intent{m.off, m.on} {
		if i != nil {
			ops = append(ops, i.Definition())
		}
	}

	return ops
}

func (m powerModule) PowerOff() op.Intent {
	return m.off
}

func (m powerModule) PowerOn() op.Intent {
	return m.on
}

func TestStuckNamesTheGentlerWayFirst(t *testing.T) {
	const byForce = "virga env stop --force lab stops its machines, as a power cut does"

	before := engine.FormedDeadline
	engine.FormedDeadline = time.Second

	t.Cleanup(func() { engine.FormedDeadline = before })

	top := topology.Reference()
	top.Nodes = top.Nodes[:1]

	h, connected := hostOf(t, top, "202612151427", nil)

	e, err := env.Open(connected, "lab")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	up, unlisted, down := fake.NewNode(t), fake.NewNode(t), fake.NewNode(t)
	member := server(true)
	member.APIExtensions = []string{"clustering"}
	member.Environment.CertificateFingerprint = "f1"

	up.Handle("/1.0", member)
	up.Handle("/1.0/cluster/members", []api.ClusterMember{{ServerName: "node-1", URL: up.URL(), Status: "Online"}})
	unlisted.Handle("/1.0", server(true))
	down.Stop()

	waits := func(gate model.Check) op.Intent {
		return intent(func(p *plan.Plan, _ *model.Cluster) {
			p.Gate("g", gate)
			p.Wait(plan.Wait{Name: "w", Check: never, Deadline: 50 * time.Millisecond})
		})
	}

	stalls := func(gate model.Check) op.Intent {
		return intent(func(p *plan.Plan, _ *model.Cluster) {
			p.Gate("g", gate)
			p.Wait(plan.Wait{Name: "w", Check: never, Deadline: 10 * time.Second, Stall: 10 * time.Millisecond, Remedy: &plan.Remedy{
				Name: "r",
				Do:   func(context.Context, *plan.Action, *model.Cluster) (bool, error) { return true, nil },
			}})
		})
	}

	again := "virga env start lab run again waits on and stops nothing. " + byForce

	unfinished := func(id string) string {
		return "Operation " + id + " is unfinished. " + engine.GoOn(id) + ". " + byForce
	}

	cases := []struct {
		name string
		node *fake.Node
		on   op.Intent
		wait string
		is   error
		ways func(id string) string // what the error ends with after the wait's own
	}{
		{"no node says whether it is clustered", down, waits(holds), "the nodes say whether they are a cluster", engine.ErrTimeout, func(string) string { return again }},
		{"a gate of the power-on never holds", up, waits(fails("no list")), "the gates of world.op hold", engine.ErrTimeout, func(string) string { return again }},
		{"the cluster never lists its members", unlisted, waits(holds), "the gates of world.op hold", engine.ErrTimeout, func(string) string { return again }},
		{"a wait of the power-on never holds", up, waits(holds), "w", engine.ErrTimeout, unfinished},
		{"a wait of the power-on stalls", up, stalls(holds), "w", engine.ErrStalled, unfinished},
	}

	for _, tc := range cases {
		for _, machine := range []api.StatusCode{api.Running, api.Stopped} {
			t.Run(tc.name+", its machine "+machine.String(), func(t *testing.T) {
				h.HandleFunc("/1.0/instances/node-1/state", func(r *http.Request) (int, any) {
					if r.Method == http.MethodPut {
						return ended("start")
					}

					return http.StatusOK, api.InstanceState{Status: machine.String(), StatusCode: machine}
				})

				r, _ := start(t, engine.Options{Target: nodesAt(t, tc.node.Addr()), Modules: []module.Module{powerModule{worldModule: worldModule{w: newWorld()}, on: tc.on}}})

				err := r.StartEnv(t.Context(), e)
				if !errors.Is(err, tc.is) {
					t.Fatalf("StartEnv() = %v, want %v", err, tc.is)
				}

				begins := "env lab: wait " + tc.wait + ": " + tc.is.Error() + ", the last report: "
				own, ways, _ := strings.Cut(strings.TrimPrefix(err.Error(), begins), ". ")

				if !strings.HasPrefix(err.Error(), begins) || own == "" || ways != tc.ways(r.ID) {
					t.Fatalf("StartEnv() = %v, want %s<report>. %s", err, begins, tc.ways(r.ID))
				}
			})
		}
	}
}

// powered has h answer for the state of the machine node, which runs from the start when running is true.
func powered(h *host, node string, running bool) {
	var up atomic.Bool

	up.Store(running)

	h.HandleFunc("/1.0/instances/"+node+"/state", func(r *http.Request) (int, any) {
		if r.Method == http.MethodPut {
			var put api.InstanceStatePut

			_ = json.NewDecoder(r.Body).Decode(&put)
			up.Store(put.Action == "start")

			return ended(put.Action)
		}

		if up.Load() {
			return http.StatusOK, api.InstanceState{Status: api.Running.String(), StatusCode: api.Running}
		}

		return http.StatusOK, api.InstanceState{Status: api.Stopped.String(), StatusCode: api.Stopped}
	})
}

// labOfTwo is the environment lab with the machines node-1 and node-2, of which running run.
func labOfTwo(t *testing.T, running ...string) *env.Env {
	t.Helper()

	return labOf(t, 2, running...)
}

// labOf is the environment lab with the machines node-1 to node-<nodes>, 3 at most, of which running run.
func labOf(t *testing.T, nodes int, running ...string) *env.Env {
	t.Helper()

	top := topology.Reference()
	top.Nodes = top.Nodes[:nodes]

	h, connected := hostOf(t, top, "202612151427", nil)

	for _, n := range top.Nodes {
		powered(h, n.Name, slices.Contains(running, n.Name))
	}

	e, err := env.Open(connected, "lab")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	return e
}

func TestStopSaysThatItSkipsThePowerOff(t *testing.T) {
	const ending = ", so Virga stops no app itself and keeps no list of them for the next power-on"

	unlisted, alone, other, down := fake.NewNode(t), fake.NewNode(t), fake.NewNode(t), fake.NewNode(t)
	unlisted.Handle("/1.0", server(true))
	unlisted.HandleFunc("/1.0/cluster/members", func(*http.Request) (int, any) { return http.StatusServiceUnavailable, "no quorum" })
	alone.Handle("/1.0", server(false))
	other.Handle("/1.0", server(false))
	down.Stop()

	both := []string{"node-1", "node-2"}
	world := worldModule{w: newWorld()}
	powered := powerModule{worldModule: world}

	cases := []struct {
		name    string
		first   *fake.Node
		second  *fake.Node
		running []string
		module  module.Module
		force   bool
		want    []string // what the line on the skipped power-off holds, none when there is no such line
	}{
		{"a cluster without a member list", unlisted, down, both, powered, false, []string{"the nodes are in a cluster that didn't list its members" + ending}},
		{"a node that doesn't answer beside one that isn't clustered", alone, down, both, powered, false, []string{"Virga can't tell whether the nodes are a cluster: ", "node-2: ", "connection refused", ending}},
		{"nodes that aren't clustered", alone, other, both, powered, false, nil},
		{"a node that isn't clustered beside a stopped machine", alone, down, both[:1], powered, false, nil},
		{"a cluster without a member list, by force", unlisted, down, both, powered, true, nil},
		{"no module with a power-off", unlisted, down, both, world, false, nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := labOfTwo(t, tc.running...)
			r, out := start(t, engine.Options{Target: nodesAt(t, tc.first.Addr(), tc.second.Addr()), Modules: []module.Module{tc.module}})
			asked := len(tc.first.Requests())

			err := r.StopEnv(t.Context(), e, tc.force)

			left, runningErr := e.Running()
			if err != nil || runningErr != nil || len(left) != 0 {
				t.Fatalf("StopEnv() = %v and %v still run, %v, want nil and none", err, left, runningErr)
			}

			if tc.force && len(tc.first.Requests()) != asked {
				t.Errorf("StopEnv by force asked node-1 %v, want nothing", tc.first.Requests()[asked:])
			}

			got := lines(out)
			stopped := slices.Index(got, "env lab: stopped")
			skipped := slices.IndexFunc(got, func(line string) bool { return strings.HasPrefix(line, "env lab: no poweroff, ") })

			if (skipped >= 0) != (tc.want != nil) || skipped > stopped {
				t.Fatalf("StopEnv() printed %q, want a line on the skipped power-off before the stop: %t", got, tc.want != nil)
			}

			for _, part := range tc.want {
				if !strings.Contains(got[skipped], part) {
					t.Errorf("StopEnv() printed %q, want it to hold %q", got[skipped], part)
				}
			}
		})
	}
}

func TestAnInterruptedStopGivesNoReasonForASkippedPowerOff(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var asked atomic.Int32

	node := fake.NewNode(t)
	node.HandleFunc("/1.0", func(*http.Request) (int, any) {
		if asked.Add(1) == 2 { // after the observation
			cancel()
		}

		return http.StatusServiceUnavailable, "starting up"
	})

	r, out := start(t, engine.Options{Target: nodesAt(t, node.Addr()), Modules: []module.Module{powerModule{worldModule: worldModule{w: newWorld()}}}})

	err := r.StopEnv(ctx, labOfTwo(t, "node-1"), false)
	if !errors.Is(err, context.Canceled) || strings.Contains(out.String(), "no poweroff") {
		t.Errorf("StopEnv(interrupted while it asks) = %v and printed %q, want context.Canceled and no reason", err, out)
	}
}

// memberServer is what n answers on GET /1.0 as the member name of its cluster.
func memberServer(n *fake.Node, name string) api.Server {
	member := server(true)
	member.Auth = "trusted"
	member.APIExtensions = []string{"clustering"}
	member.Environment.Certificate = n.Certificate()
	member.Environment.CertificateFingerprint = "f1"
	member.Environment.ServerName = name

	return member
}

// members is lab's target whose nodes, two of them, are the members of one cluster. node-1 passes a request on to node-2 once it was asked more than fails times.
func members(t *testing.T, fails int) (*module.Target, []*fake.Node) {
	t.Helper()

	nodes := fake.NewCluster(t, 2)

	var listed []api.ClusterMember
	for i, n := range nodes {
		listed = append(listed, api.ClusterMember{ServerName: fmt.Sprintf("node-%d", i+1), URL: n.URL(), Status: "Online"})
	}

	for i, n := range nodes {
		member := memberServer(n, listed[i].ServerName)

		n.Handle("/1.0/cluster/members", listed)
		n.HandleFunc("/1.0", func(r *http.Request) (int, any) {
			if i == 0 && r.URL.Query().Has("target") && asked(n) <= fails {
				return http.StatusInternalServerError, "Target cluster member is unavailable"
			}

			return http.StatusOK, member
		})
	}

	return nodesAt(t, nodes[0].Addr(), nodes[1].Addr()), nodes
}

// asked is how many requests n was asked to pass on to node-2.
func asked(n *fake.Node) int {
	return len(slices.DeleteFunc(n.Requests(), func(r string) bool { return r != "GET /1.0?target=node-2" }))
}

// notReady ends a StartEnv that got to its last wait, for the nodes' readiness, on an environment without a client certificate.
const notReady = "node-1: the environment's client certificate: "

func TestABuildRunsTheBoundCommands(t *testing.T) {
	target, _ := members(t, 0)

	var kept []string

	// operation is a power operation of that name whose plan has a step that keeps a fact beside one that doesn't.
	operation := func(name string) op.Intent {
		return op.New(op.Spec[struct{}]{Name: name, Plan: func(p *plan.Plan, _ *model.Cluster, _ struct{}) {
			p.Step(plan.Step{Name: "note", Keeps: true, Do: func(context.Context, *plan.Action) error {
				kept = append(kept, name)

				return nil
			}})
			p.Step(plan.Step{Name: "act", Do: func(context.Context, *plan.Action) error {
				t.Errorf("the plan of %s ran a step beside its command", name)

				return nil
			}})
			p.Post("p", holds)
		}}).With(struct{}{})
	}

	m := powerModule{worldModule: worldModule{w: newWorld()}, off: operation("poweroff"), on: operation("poweron")}
	offScript, offDir := carryScript(t, "")
	onScript, onDir := carryScript(t, "")

	e := labOfTwo(t, "node-1", "node-2")
	r, out := start(t, engine.Options{Target: target, Modules: []module.Module{m}, Dir: t.TempDir(), Bound: map[op.Definition]engine.Command{
		m.off.Definition(): {Path: offScript},
		m.on.Definition():  {Path: filepath.Base(onScript), Dir: onDir},
	}})

	err := r.StopEnv(t.Context(), e, false)
	if err != nil || exists(filepath.Join(offDir, "conf"))(nil) != nil || exists(filepath.Join(onDir, "conf"))(nil) == nil {
		t.Fatalf("StopEnv() = %v with the output %q, want the script of poweroff run alone", err, lines(out))
	}

	err = r.StartEnv(t.Context(), e)
	if err == nil || !strings.HasPrefix(err.Error(), notReady) || exists(filepath.Join(onDir, "conf"))(nil) != nil {
		t.Fatalf("StartEnv() = %v with the output %q, want the script of poweron run", err, lines(out))
	}

	if !slices.Equal(kept, []string{"poweroff", "poweron"}) {
		t.Errorf("the steps that keep a fact ran in %q, want in both", kept)
	}
}

func TestAPowerOnByACommandWaitsForThePeers(t *testing.T) {
	const reached = "wait every member reaches the others: done"

	script, _ := carryScript(t, "")
	planned := op.New(op.Spec[struct{}]{Name: "poweron", Plan: func(p *plan.Plan, _ *model.Cluster, _ struct{}) {
		p.Wait(plan.PeersWait())
		p.Post("p", holds)
	}})
	scripted := op.New(op.Spec[struct{}]{Name: "poweron", Command: script, Posts: func(struct{}) []model.NamedCheck {
		return []model.NamedCheck{{Name: "p", Check: holds}}
	}})
	bound := map[op.Definition]engine.Command{planned: {Path: script}}

	for _, tc := range []struct {
		name  string
		on    *op.Operation[struct{}]
		bound map[op.Definition]engine.Command
		fails int    // how often node-1 doesn't reach node-2
		after string // the line that the wait comes after, "" for the plan's own
		asked int    // how often node-1 is asked for node-2
	}{
		{"a bound command", planned, bound, 2, "operation world.poweron: done", 3},
		{"its spec's command", scripted, nil, 2, "operation world.poweron: done", 3},
		{"its plan", planned, nil, 2, "", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := labOfTwo(t, "node-1", "node-2")
			target, nodes := members(t, tc.fails)
			m := powerModule{worldModule: worldModule{w: newWorld()}, on: tc.on.With(struct{}{})}
			r, out := start(t, engine.Options{Target: target, Modules: []module.Module{m}, Bound: tc.bound})

			err := r.StartEnv(t.Context(), e)
			if err == nil || !strings.HasPrefix(err.Error(), notReady) {
				t.Fatalf("StartEnv() = %v with the output %q, want it to get to the nodes' readiness", err, lines(out))
			}

			got := lines(out)
			waits := slices.DeleteFunc(slices.Clone(got), func(line string) bool { return line != reached })

			if len(waits) != 1 || slices.Index(got, reached) < slices.Index(got, tc.after) || tc.after != "" && !slices.Contains(got, tc.after) {
				t.Errorf("StartEnv() printed %q, want %q once, after %q", got, reached, tc.after)
			}

			if asked(nodes[0]) != tc.asked {
				t.Errorf("node-1 was asked for node-2 %d times, want %d", asked(nodes[0]), tc.asked)
			}
		})
	}
}

// losing is lab's target with the nodes node-1 to node-3 of one cluster. Those of lost don't answer, and the cluster lists them as Offline when stillMembers is true.
func losing(t *testing.T, lost []string, stillMembers bool) *module.Target {
	t.Helper()

	nodes := fake.NewCluster(t, 3)

	var (
		addresses []string
		listed    []api.ClusterMember
	)

	for i, n := range nodes {
		name := fmt.Sprintf("node-%d", i+1)
		addresses = append(addresses, n.Addr())

		switch {
		case !slices.Contains(lost, name):
			listed = append(listed, api.ClusterMember{ServerName: name, URL: n.URL(), Status: "Online"})
		case stillMembers:
			listed = append(listed, api.ClusterMember{ServerName: name, URL: n.URL(), Status: "Offline"})
		}
	}

	for i, n := range nodes {
		name := fmt.Sprintf("node-%d", i+1)
		if slices.Contains(lost, name) {
			n.Stop()

			continue
		}

		n.Handle("/1.0", memberServer(n, name))
		n.Handle("/1.0/cluster/members", listed)
	}

	return nodesAt(t, addresses...)
}

func TestStartEnvRefusesALostMember(t *testing.T) {
	const (
		one = "node-1 is lost and is still a member of the cluster, and the power-on needs every member online. Run virga cluster remove node-1 --env lab, then virga env start lab again"
		two = "node-1 and node-3 are lost and are still members of the cluster, and the power-on needs every member online. Run virga cluster remove node-1 --env lab, then virga cluster remove node-3 --env lab, then virga env start lab again"
	)

	online := func(c *model.Cluster) error {
		for name, m := range c.Members {
			if m.Status != model.Online {
				return fmt.Errorf("%s is %s", name, m.Status)
			}
		}

		return nil
	}

	for _, tc := range []struct {
		name         string
		lost         []string
		stillMembers bool     // the cluster lists the lost nodes
		running      []string // the machines that run before the start
		bound        bool     // a script is bound to the power-on
		want         string   // the refusal, "" when the power-on runs
		unchanged    bool     // the refusal says that nothing changed
	}{
		{"a lost member while the others run", []string{"node-1"}, true, []string{"node-2", "node-3"}, false, one, true},
		{"a lost member while a machine is off", []string{"node-1"}, true, []string{"node-2"}, false, one, false},
		{"two lost members", []string{"node-1", "node-3"}, true, nil, false, two, false},
		{"a lost node that is no member", []string{"node-1"}, false, nil, false, "", false},
		{"a lost member with a bound command", []string{"node-1"}, true, []string{"node-2", "node-3"}, true, one, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var planned, ran atomic.Int32

			on := intent(func(p *plan.Plan, _ *model.Cluster) {
				planned.Add(1)

				p.Gate("g", holds)
				p.Wait(plan.Wait{Name: "every member is online", Check: online, Deadline: time.Minute})
				p.Step(plan.Step{Name: "a", Do: func(context.Context, *plan.Action) error {
					ran.Add(1)

					return nil
				}})
			})

			e := labOf(t, 3, tc.running...)

			err := e.SetLost(tc.lost)
			if err != nil {
				t.Fatalf("SetLost: %v", err)
			}

			script, dir := carryScript(t, "")
			opts := engine.Options{Target: losing(t, tc.lost, tc.stillMembers), Modules: []module.Module{powerModule{worldModule: worldModule{w: newWorld()}, on: on}}}

			if tc.bound {
				opts.Dir = t.TempDir()
				opts.Bound = map[op.Definition]engine.Command{on.Definition(): {Path: script}}
			}

			r, out := start(t, opts)

			// One round is all that fits in the 5 seconds.
			engine.SetInterval(t, time.Minute)

			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()

			err = r.StartEnv(ctx, e)

			recorded, listErr := r.Records().List()
			if listErr != nil {
				t.Fatalf("List: %v", listErr)
			}

			if tc.want == "" {
				if err == nil || !strings.HasPrefix(err.Error(), "node-2: the environment's client certificate: ") || ran.Load() != 1 || len(recorded) != 1 {
					t.Fatalf("StartEnv() = %v after %d runs of the power-on's step and with %d records, want it to get to the nodes' readiness after one:\n%s", err, ran.Load(), len(recorded), out)
				}

				return
			}

			if err == nil || err.Error() != tc.want {
				t.Fatalf("StartEnv() = %v, want %s:\n%s", err, tc.want, out)
			}

			if exists(filepath.Join(dir, "conf"))(nil) == nil {
				t.Errorf("StartEnv() ran the bound script:\n%s", out)
			}

			if errors.Is(err, engine.ErrTimeout) || errors.Is(err, engine.ErrRefused) != tc.unchanged {
				t.Errorf("StartEnv() is ErrTimeout %t and ErrRefused %t, want false and %t", errors.Is(err, engine.ErrTimeout), errors.Is(err, engine.ErrRefused), tc.unchanged)
			}

			if planned.Load() != 0 || ran.Load() != 0 || len(recorded) != 0 {
				t.Errorf("StartEnv() planned the power-on %d times, ran its step %d times and left %d records, want none", planned.Load(), ran.Load(), len(recorded))
			}
		})
	}
}
