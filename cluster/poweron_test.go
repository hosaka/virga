package cluster_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/test/hooked"
)

// powerOnPlan is the plan of a power-on with a, built from c with the modules incusos, cluster and others.
func powerOnPlan(c *model.Cluster, a cluster.PowerOnArgs, others ...module.Module) *plan.Plan {
	p := plan.New(append([]module.Module{incusos.Module{}, cluster.Module{}}, others...))
	cluster.PowerOn.With(a).Plan(p, c)

	return p
}

// stoppedApp is the app default/<name>, Stopped on node-1 with the boot.autostart.priority priority and last used at t0.
func stoppedApp(name, priority string) cluster.Instance {
	i := app(name, "Stopped", "")
	i.AutostartPriority = priority

	return i
}

// poweredOff is three formed nodes with a (autostart priority 5), b (0), c and y stopped and e running, and the list of a power-off that stopped a, b, gone, e and y, y's entry last used before its instance.
func poweredOff() *model.Cluster {
	c := withInstances(formed(nodes(3), "node-1", "node-2", "node-3"),
		stoppedApp("a", "5"), stoppedApp("b", "0"), stoppedApp("c", ""), app("e", "Running", ""), stoppedApp("y", ""))

	cluster.From(c).Kept = &cluster.Kept{Stopped: []cluster.StoppedApp{
		entry("a", t0), entry("b", t0), entry("gone", t0), entry("e", t0), entry("y", t0.Add(-time.Hour)),
	}}

	return c
}

// actionOn is an action on node, where the module keeps what c has kept.
func actionOn(t *testing.T, node *fake.Node, c *model.Cluster) (*plan.Action, *acted) {
	t.Helper()

	act, got := action(envTarget(t, []*fake.Node{node}))
	got.before = cluster.From(c).Kept

	return act, got
}

// waitOf is p's wait name.
func waitOf(t *testing.T, p *plan.Plan, name string) *plan.Wait {
	t.Helper()

	for _, e := range p.Entries() {
		if e.Wait != nil && e.Wait.Name == name {
			return e.Wait
		}
	}

	t.Fatalf("the plan has no wait %s, it has %v", name, entryNames(p))

	return nil
}

// planText is every name, Say and note of p, one per line.
func planText(p *plan.Plan) string {
	lines := slices.Concat(namesOf(p.Gates()), entryNames(p), namesOf(p.Posts()), p.Notes())

	for _, e := range p.Entries() {
		if e.Step != nil {
			lines = append(lines, e.Step.Say)
		}
	}

	return strings.Join(lines, "\n")
}

func TestPowerOnPlan(t *testing.T) {
	c := poweredOff()
	p := powerOnPlan(c, cluster.PowerOnArgs{})

	requireNames(t, "gates", namesOf(p.Gates()), []string{"the cluster is formed and its instances were read"})
	requireHold(t, p.Gates(), c)
	requireNames(t, "entries", entryNames(p), []string{
		"every member is online and answers for its pools",
		"every member reaches the others",
		"every infrastructure instance is running",
		"start the apps of priority 5", "start the apps of priority 0",
		"clear the list of stopped apps",
	})
	requireNames(t, "notes", p.Notes(), []string{"stopped and left alone: default/c, default/y (started since the power-off)"})
	requireNames(t, "postconditions", namesOf(p.Posts()), []string{"no app of its list is left to start"})

	for step, want := range map[string]string{"start the apps of priority 5": "default/a", "start the apps of priority 0": "default/b"} {
		say := stepOf(t, p, step).Say
		if !strings.Contains(say, want) || strings.Count(say, "default/") != 1 {
			t.Fatalf("the step %s says %q, want it to start %s alone", step, say, want)
		}
	}

	text := planText(p)
	for _, name := range []string{"default/gone", "default/e"} {
		if strings.Contains(text, name) {
			t.Fatalf("the plan names %s:\n%s", name, text)
		}
	}

	requireFails(t, p.Posts()[0].Check(c), "default/a", "default/b")

	started := poweredOff()
	cluster.From(started).Instances[0].Status = "Running"
	cluster.From(started).Instances[1].LastUsed = t0.Add(time.Minute)
	requireHold(t, p.Posts(), started)

	// A failed start of b moved its last_used_at and its entry's.
	cluster.From(started).Kept.Stopped[1].LastUsed = t0.Add(time.Minute)
	requireError(t, p.Posts()[0].Check(started), "default/b is still stopped")

	err := p.Validate()
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestAppStartsBegan(t *testing.T) {
	c := withInstances(formed(nodes(3), "node-1", "node-2", "node-3"), stoppedApp("a", "10"), stoppedApp("b", ""))

	for _, tc := range []struct {
		began []string // by an earlier run
		want  bool
	}{
		{nil, false},
		{[]string{"i infrastructure running"}, false},
		{[]string{"start the apps of priority 10"}, true},
		{[]string{"i infrastructure running", "start the apps of priority 10", "start the apps of priority 0"}, true},
	} {
		p := plan.New([]module.Module{incusos.Module{}, cluster.Module{}, hooked.Module{Label: "i"}})
		p.SetBegan(tc.began)
		cluster.PowerOn.With(cluster.PowerOnArgs{AllStopped: true}).Plan(p, c)

		requireNames(t, "steps", entryNames(p)[3:6], []string{"i infrastructure running", "start the apps of priority 10", "start the apps of priority 0"})

		if cluster.AppStartsBegan(p) != tc.want {
			t.Errorf("AppStartsBegan() after a run that began %q = %t, want %t", tc.began, !tc.want, tc.want)
		}
	}
}

func TestPowerOnWithoutAList(t *testing.T) {
	c := poweredOff()
	cluster.From(c).Kept = nil

	p := powerOnPlan(c, cluster.PowerOnArgs{})
	requireNames(t, "entries", entryNames(p), []string{"every member is online and answers for its pools", "every member reaches the others", "every infrastructure instance is running"})
	requireHold(t, p.Posts(), c)

	if !slices.ContainsFunc(p.Notes(), func(n string) bool { return strings.Contains(n, "--all-stopped") }) {
		t.Fatalf("the notes are %q, want one that names --all-stopped", p.Notes())
	}

	cluster.From(c).Kept = &cluster.Kept{Stopped: []cluster.StoppedApp{}}

	p = powerOnPlan(c, cluster.PowerOnArgs{})
	requireNames(t, "entries", entryNames(p), []string{"every member is online and answers for its pools", "every member reaches the others", "every infrastructure instance is running", "clear the list of stopped apps"})

	if slices.ContainsFunc(p.Notes(), func(n string) bool { return strings.Contains(n, "--all-stopped") }) {
		t.Fatalf("with an empty list the notes are %q, want none that names --all-stopped", p.Notes())
	}
}

func TestPowerOnAllStopped(t *testing.T) {
	c := poweredOff()
	cluster.From(c).Kept = nil

	p := powerOnPlan(c, cluster.PowerOnArgs{AllStopped: true})
	requireNames(t, "entries", entryNames(p), []string{
		"every member is online and answers for its pools",
		"every member reaches the others",
		"every infrastructure instance is running",
		"start the apps of priority 5", "start the apps of priority 0",
		"clear the list of stopped apps",
	})
	requireNames(t, "notes", p.Notes(), nil)

	say := stepOf(t, p, "start the apps of priority 0").Say
	for _, name := range []string{"default/b", "default/c", "default/y"} {
		if !strings.Contains(say, name) {
			t.Fatalf("the step start the apps of priority 0 says %q, want it to start %s", say, name)
		}
	}
}

func TestClearTheList(t *testing.T) {
	node := fake.NewNode(t)
	node.Handle("/1.0", server("node-1", true))

	for _, name := range []string{"a", "b", "e", "y"} {
		served(node, name, "Running", t0.Add(time.Minute))
	}

	c := at(poweredOff(), "node-1", node)
	a, got := actionOn(t, node, c)

	err := stepOf(t, powerOnPlan(c, cluster.PowerOnArgs{}), "clear the list of stopped apps").Do(t.Context(), a)

	doc, kept := got.kept["cluster"]
	if err != nil || !kept || doc != nil || len(got.said) != 0 {
		t.Fatalf("Do = %v, said %q and kept %#v for cluster, want nil, nothing and a nil document", err, got.said, got.kept)
	}
}

func TestClearKeepsAnAppInError(t *testing.T) {
	node := fake.NewNode(t)
	node.Handle("/1.0", server("node-1", true))
	served(node, "a", "Running", t0.Add(time.Minute))
	served(node, "x", "Error", time.Time{})
	served(node, "z", "Stopped", t0)

	c := listed(node, "a", "x", "y", "z")
	x := withPriority(entry("x", t0), "3")
	cluster.From(c).Kept.Stopped[1], cluster.From(c).Kept.ByPowerOff = x, true

	step := stepOf(t, powerOnPlan(c, cluster.PowerOnArgs{}), "clear the list of stopped apps")
	act, got := actionOn(t, node, c)

	err := step.Do(t.Context(), act)
	if err != nil || !reflect.DeepEqual(got.kept["cluster"], cluster.Kept{Stopped: []cluster.StoppedApp{x, entry("z", t0)}}) {
		t.Fatalf("Do = %v and kept %#v for cluster, want nil and the entries of x and z", err, got.kept)
	}

	requireNames(t, "lines the step said", got.said, []string{"kept for the next power-on: default/x, it is Error", "kept for the next power-on: default/z, it is Stopped. Resume this operation to start it"})

	// A read that fails for another reason than a gone app leaves the whole list.
	node.HandleFunc("/1.0/instances/a", func(*http.Request) (int, any) { return http.StatusInternalServerError, "boom" })

	act, got = actionOn(t, node, c)
	requireFails(t, step.Do(t.Context(), act), "default/a", "boom")

	if len(got.kept) != 0 {
		t.Fatalf("with a's read failing the step kept %#v, want it to keep nothing", got.kept)
	}
}

func TestClearingTheListAgainBringsNoEntryBack(t *testing.T) {
	node := fake.NewNode(t)
	node.Handle("/1.0", server("node-1", true))

	c := listed(node, "x")
	step := stepOf(t, powerOnPlan(c, cluster.PowerOnArgs{}), "clear the list of stopped apps")
	act, got := actionOn(t, node, c)

	for _, status := range []string{"Running", "Error"} {
		served(node, "x", status, t0.Add(time.Minute))

		err := step.Do(t.Context(), act)

		doc, kept := got.kept["cluster"]
		if err != nil || !kept || doc != nil || len(got.said) != 0 {
			t.Fatalf("with x %s Do = %v, said %q and kept %#v for cluster, want nil, nothing and a nil document", status, err, got.said, got.kept)
		}
	}
}

func TestAClearOfAReadThatGetsNoAnswerEnds(t *testing.T) {
	shorten(t, time.Second, 200*time.Millisecond)

	node := fake.NewNode(t)
	node.Handle("/1.0", server("node-1", true))
	node.HandleFunc("/1.0/instances/a", func(r *http.Request) (int, any) {
		<-r.Context().Done()

		return http.StatusInternalServerError, "gone"
	})

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	c := listed(node, "a")
	act, got := actionOn(t, node, c)
	err := stepOf(t, powerOnPlan(c, cluster.PowerOnArgs{}), "clear the list of stopped apps").Do(ctx, act)

	requireFails(t, err, "default/a")

	if ctx.Err() != nil || len(got.kept) != 0 {
		t.Fatalf("Do = %v, the test's own deadline is %v and the step kept %#v, want it to end by its own bound and keep nothing", err, ctx.Err(), got.kept)
	}
}

func TestAnAppBrokenForGoodBlocksNothing(t *testing.T) {
	h := newNamed(t, 3)
	x := api.Instance{Name: "x", Project: "default", Type: "container", Location: "node-1", Status: api.Error.String()}

	for _, node := range h.nodes {
		node.Handle("/1.0/instances", []api.Instance{x})
		node.Handle("/1.0/instances/x", x)
	}

	keeper := engine.FileKeeper(h.state)
	name := h.target().Identity(observe(t, h.target()))
	list := `{"stopped":[{"project":"default","name":"x","last_used":"2026-10-24T08:00:00Z"}]}`

	err := keeper.Save(t.Context(), name, "cluster", []byte(list))
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	for run := range 2 {
		var out bytes.Buffer

		r, err := engine.Start(engine.Options{StateDir: h.state, Out: &out, Target: h.target(), Modules: []module.Module{incusos.Module{}, cluster.Module{}}})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}

		err = r.Operate(t.Context(), engine.Request{Name: "cluster.poweron", Intent: cluster.PowerOn.With(cluster.PowerOnArgs{}), Yes: true})

		closed := r.Close()
		if err != nil || closed != nil || !strings.Contains(out.String(), "operation "+r.ID+": done") {
			t.Fatalf("run %d: Operate() = %v and Close() = %v, want done:\n%s", run+1, err, closed, out.String())
		}

		for _, line := range []string{"step start the apps of priority 0: to do", "step start the apps of priority 0: left alone: default/x, it is Error"} {
			if !strings.Contains(out.String(), line+"\n") {
				t.Fatalf("run %d: the output lacks the line %q:\n%s", run+1, line, out.String())
			}
		}

		docs, err := keeper.Load(t.Context(), name)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}

		var kept cluster.Kept

		err = json.Unmarshal(docs["cluster"], &kept)
		if err != nil || !reflect.DeepEqual(kept.Stopped, []cluster.StoppedApp{entry("x", t0)}) {
			t.Fatalf("run %d: the list kept is %s (%v), want x's entry", run+1, docs["cluster"], err)
		}
	}

	for i, node := range h.nodes {
		if len(startsOf(node, "x")) != 0 {
			t.Fatalf("node-%d saw a start of x", i+1)
		}
	}
}

// restarting is a cluster of one member with apps that a power-off stopped, as Incus has them. starting does to an app what a start of it does, and is why that start fails, "" when it doesn't.
type restarting struct {
	*named

	mu       sync.Mutex
	apps     []*api.Instance
	starting func(x *api.Instance) string
}

// newRestarting has the apps default/<name>, each Stopped and last used at t0, whose starts all fail once they have moved last_used_at. The module keeps kept, nil for nothing.
func newRestarting(t *testing.T, kept *cluster.Kept, names ...string) *restarting {
	t.Helper()

	h := &restarting{named: newNamed(t, 1), starting: failing}
	node := h.nodes[0]

	for _, name := range names {
		x := &api.Instance{Name: name, Project: "default", Type: "container", Location: "node-1", Status: api.Stopped.String(), LastUsedAt: t0}
		h.apps = append(h.apps, x)

		node.HandleFunc("/1.0/instances/"+name, func(*http.Request) (int, any) { return http.StatusOK, h.app(name) })
		h.serveStarts(x)
	}

	node.HandleFunc("/1.0/instances", func(*http.Request) (int, any) {
		var list []api.Instance
		for _, name := range names {
			list = append(list, h.app(name))
		}

		return http.StatusOK, list
	})

	if kept != nil {
		doc, err := json.Marshal(kept)
		if err != nil {
			t.Fatalf("Marshal: %v", err)
		}

		err = h.target().Keeper.Save(t.Context(), h.target().Identity(observe(t, h.target())), "cluster", doc)
		if err != nil {
			t.Fatalf("Save: %v", err)
		}
	}

	return h
}

// serveStarts answers a start of x with an operation that has ended as starting has it.
func (h *restarting) serveStarts(x *api.Instance) {
	node := h.nodes[0]
	id := "start-" + x.Name

	node.HandleFunc("/1.0/instances/"+x.Name+"/state", func(*http.Request) (int, any) {
		var failure string

		h.change(func() { failure = h.starting(x) })

		ended := api.Operation{ID: id, Class: api.OperationClassTask, Status: api.Success.String(), StatusCode: api.Success}
		if failure != "" {
			ended.Status, ended.StatusCode, ended.Err = api.Failure.String(), api.Failure, failure
		}

		node.Handle("/1.0/operations/"+id+"/wait", ended)

		return http.StatusAccepted, api.Operation{ID: id, Class: ended.Class, Status: api.Running.String(), StatusCode: api.Running}
	})
}

// failing is a start that fails once Incus has moved the app's last_used_at.
func failing(x *api.Instance) string {
	x.LastUsedAt = x.LastUsedAt.Add(time.Minute)

	return "storage not ready"
}

// failingRunning is a start that fails with the app Running, as Incus has one while it cleans up after it or when only the start's end went wrong.
func failingRunning(x *api.Instance) string {
	x.Status = api.Running.String()

	return failing(x)
}

// working is a start that works.
func working(x *api.Instance) string {
	x.LastUsedAt, x.Status = x.LastUsedAt.Add(time.Minute), api.Running.String()

	return ""
}

// app is the app name as Incus has it.
func (h *restarting) app(name string) api.Instance {
	h.mu.Lock()
	defer h.mu.Unlock()

	return *h.apps[slices.IndexFunc(h.apps, func(x *api.Instance) bool { return x.Name == name })]
}

// change does do, which changes the apps or what a start does, between two requests.
func (h *restarting) change(do func()) {
	h.mu.Lock()
	defer h.mu.Unlock()

	do()
}

// powerOn runs a power-on with a, or goes on with the operation resume, and is what it printed, its run's id and its error.
func (h *restarting) powerOn(t *testing.T, resume string, a cluster.PowerOnArgs) (string, string, error) {
	t.Helper()

	var out bytes.Buffer

	id, err := h.run(t.Context(), t, &out, engine.Request{Name: "cluster.poweron", Intent: cluster.PowerOn.With(a), Resume: resume})

	return out.String(), id, err
}

// requireKept fails the test unless the module keeps want about the cluster, nil for nothing.
func (h *restarting) requireKept(t *testing.T, want *cluster.Kept) {
	t.Helper()

	kept := cluster.From(observe(t, h.target())).Kept
	if !reflect.DeepEqual(kept, want) {
		t.Fatalf("the module keeps %+v, want %+v", kept, want)
	}
}

// failedStart runs a power-on with a, or goes on with the operation resume, whose start of x fails, and is its run's id. It fails the test unless the module keeps x with its new last_used_at then, and infra.
func (h *restarting) failedStart(t *testing.T, resume string, a cluster.PowerOnArgs, infra []cluster.KeptInstance) string {
	t.Helper()

	out, id, err := h.powerOn(t, resume, a)
	if err == nil || !strings.Contains(err.Error(), "default/x: storage not ready") {
		t.Fatalf("the power-on = %v, want x's start to fail:\n%s", err, out)
	}

	h.requireKept(t, &cluster.Kept{Stopped: []cluster.StoppedApp{entry("x", h.app("x").LastUsedAt)}, Infrastructure: infra})

	return id
}

// requireStarted runs a power-on with a, or goes on with the operation resume, and fails the test unless it is done with x Running and nothing kept.
func (h *restarting) requireStarted(t *testing.T, resume string, a cluster.PowerOnArgs) {
	t.Helper()

	h.change(func() { h.starting = working })

	out, _, err := h.powerOn(t, resume, a)
	if err != nil || h.app("x").Status != api.Running.String() {
		t.Fatalf("the power-on = %v with x %s, want nil and Running:\n%s", err, h.app("x").Status, out)
	}

	h.requireKept(t, nil)
}

func TestAResumeStartsAnAppWhoseStartFailed(t *testing.T) {
	tryOnce(t)

	infra := []cluster.KeptInstance{{Project: "default", Name: "gone"}}

	cases := map[string]struct {
		args  cluster.PowerOnArgs
		kept  *cluster.Kept          // before the first
		infra []cluster.KeptInstance // after it
	}{
		"the list of a power-off": {kept: &cluster.Kept{Stopped: []cluster.StoppedApp{entry("x", t0)}, Infrastructure: infra}, infra: infra},
		"--all-stopped":           {args: cluster.PowerOnArgs{AllStopped: true}},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h := newRestarting(t, tc.kept, "x")
			h.requireStarted(t, h.failedStart(t, "", tc.args, tc.infra), tc.args)
		})
	}
}

func TestAResumeStartsAnAppWhoseStartFailedLate(t *testing.T) {
	cluster.ShortenStart(t, 50*time.Millisecond, time.Minute)

	h := newRestarting(t, &cluster.Kept{Stopped: []cluster.StoppedApp{entry("x", t0)}}, "x")
	node := h.nodes[0]

	// The start goes on when the step's time is up, and fails while the step waits for its end or at the latest before the resume.
	fail := sync.OnceFunc(func() { h.change(func() { failing(h.apps[0]) }) })

	node.HandleFunc("/1.0/instances/x/state", func(*http.Request) (int, any) {
		return http.StatusAccepted, api.Operation{ID: "late", Class: api.OperationClassTask, Status: api.Running.String(), StatusCode: api.Running}
	})
	node.HandleFunc("/1.0/operations/late/wait", func(r *http.Request) (int, any) {
		// A wait of 50 ms says 1 second, the longer one after it more.
		if r.URL.Query().Get("timeout") == "1" {
			<-r.Context().Done()

			return http.StatusGatewayTimeout, "timed out"
		}

		fail()

		return http.StatusOK, api.Operation{ID: "late", Class: api.OperationClassTask, Status: api.Failure.String(), StatusCode: api.Failure, Err: "storage not ready"}
	})

	out, id, err := h.powerOn(t, "", cluster.PowerOnArgs{})
	if err == nil || !strings.Contains(err.Error(), "default/x: ") {
		t.Fatalf("the power-on = %v, want x's start to fail:\n%s", err, out)
	}

	fail()
	h.serveStarts(h.apps[0])
	tryOnce(t)
	h.requireStarted(t, id, cluster.PowerOnArgs{})
}

func TestAnAppAFailedStartLeavesInErrorIsStartedLater(t *testing.T) {
	tryOnce(t)

	h := newRestarting(t, &cluster.Kept{Stopped: []cluster.StoppedApp{entry("x", t0)}}, "x")
	h.change(func() {
		h.starting = func(x *api.Instance) string {
			x.Status = api.Error.String()

			return failing(x)
		}
	})

	id := h.failedStart(t, "", cluster.PowerOnArgs{}, nil)

	out, _, err := h.powerOn(t, id, cluster.PowerOnArgs{})
	if err != nil || !strings.Contains(out, "kept for the next power-on: default/x, it is Error\n") {
		t.Fatalf("the resume = %v, want nil and a line that x is kept:\n%s", err, out)
	}

	h.change(func() { h.apps[0].Status = api.Stopped.String() })
	h.requireStarted(t, "", cluster.PowerOnArgs{})
}

func TestAResumeStartsAnAppThatOnlyRanWhileIncusCleanedUp(t *testing.T) {
	tryOnce(t)

	cases := map[string]struct {
		args cluster.PowerOnArgs
		kept *cluster.Kept
	}{
		"the list of a power-off": {kept: &cluster.Kept{Stopped: []cluster.StoppedApp{entry("x", t0)}}},
		"--all-stopped":           {args: cluster.PowerOnArgs{AllStopped: true}},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h := newRestarting(t, tc.kept, "x")
			h.starting = failingRunning

			// x is Stopped once it was read Running.
			cleanedUp := sync.OnceFunc(func() { h.change(func() { h.apps[0].Status = api.Stopped.String() }) })

			h.nodes[0].HandleFunc("/1.0/instances/x", func(*http.Request) (int, any) {
				x := h.app("x")
				if x.Status == api.Running.String() {
					cleanedUp()
				}

				return http.StatusOK, x
			})

			// The postconditions have 5 minutes, and what they wait for shows at once.
			ctx, stop := context.WithCancel(t.Context())
			defer stop()

			out := &onLine{text: "wait postconditions: waiting", do: stop}

			id, err := h.run(ctx, t, out, engine.Request{Name: "cluster.poweron", Intent: cluster.PowerOn.With(tc.args)})
			if err == nil || !strings.Contains(out.String(), "step start the apps of priority 0: done\n") || !strings.Contains(out.String(), "default/x is still stopped") {
				t.Fatalf("the power-on = %v, want the start step done and the postcondition to name x:\n%s", err, out)
			}

			h.requireKept(t, &cluster.Kept{Stopped: []cluster.StoppedApp{entry("x", t0.Add(time.Minute))}})
			h.requireStarted(t, id, tc.args)
		})
	}
}

func TestAnAppThatRunsOnAfterItsStartFailedIsNotStartedAgain(t *testing.T) {
	tryOnce(t)

	h := newRestarting(t, &cluster.Kept{Stopped: []cluster.StoppedApp{entry("x", t0)}}, "x")
	h.starting = failingRunning

	out, _, err := h.powerOn(t, "", cluster.PowerOnArgs{})
	if err != nil || h.app("x").Status != api.Running.String() {
		t.Fatalf("the power-on = %v with x %s, want nil and Running:\n%s", err, h.app("x").Status, out)
	}

	h.requireKept(t, nil)

	// Someone stops x, then starts and stops it.
	for _, later := range []time.Duration{0, time.Hour} {
		h.change(func() { h.apps[0].Status, h.apps[0].LastUsedAt = api.Stopped.String(), h.apps[0].LastUsedAt.Add(later) })

		out, _, err = h.powerOn(t, "", cluster.PowerOnArgs{})
		if err != nil || len(startsOf(h.nodes[0], "x")) != 1 {
			t.Fatalf("the next power-on = %v and node-1 saw %d starts of x, want nil and only the first power-on's:\n%s", err, len(startsOf(h.nodes[0], "x")), out)
		}
	}
}

func TestAnAppInErrorAfterAStartThatWorkedIsStartedLater(t *testing.T) {
	inError := func(t *testing.T) *restarting {
		t.Helper()

		h := newRestarting(t, &cluster.Kept{Stopped: []cluster.StoppedApp{entry("x", t0)}}, "x")
		h.starting = func(x *api.Instance) string {
			x.LastUsedAt, x.Status = x.LastUsedAt.Add(time.Minute), api.Error.String()

			return ""
		}

		out, _, err := h.powerOn(t, "", cluster.PowerOnArgs{})
		if err != nil || !strings.Contains(out, "kept for the next power-on: default/x, it is Error\n") {
			t.Fatalf("the power-on = %v, want nil and a line that x is kept:\n%s", err, out)
		}

		h.requireKept(t, &cluster.Kept{Stopped: []cluster.StoppedApp{entry("x", t0.Add(time.Minute))}})

		return h
	}

	t.Run("once it is Stopped", func(t *testing.T) {
		h := inError(t)
		h.change(func() { h.apps[0].Status = api.Stopped.String() })
		h.requireStarted(t, "", cluster.PowerOnArgs{})
	})

	t.Run("not when someone started and stopped it", func(t *testing.T) {
		h := inError(t)
		h.change(func() {
			h.apps[0].Status, h.apps[0].LastUsedAt = api.Stopped.String(), h.apps[0].LastUsedAt.Add(time.Hour)
		})

		out, _, err := h.powerOn(t, "", cluster.PowerOnArgs{})
		if err != nil || len(startsOf(h.nodes[0], "x")) != 1 {
			t.Fatalf("the next power-on = %v and node-1 saw %d starts of x, want nil and only the first power-on's:\n%s", err, len(startsOf(h.nodes[0], "x")), out)
		}

		h.requireKept(t, nil)
	})
}

func TestAResumeThatCannotStartAnAppIsNotDone(t *testing.T) {
	tryOnce(t)

	h := newRestarting(t, &cluster.Kept{Stopped: []cluster.StoppedApp{entry("x", t0)}}, "x")
	id := h.failedStart(t, "", cluster.PowerOnArgs{}, nil)
	h.failedStart(t, id, cluster.PowerOnArgs{}, nil)
}

func TestAnAppSomeoneStartedMeanwhileIsLeftAlone(t *testing.T) {
	tryOnce(t)

	h := newRestarting(t, &cluster.Kept{Stopped: []cluster.StoppedApp{entry("x", t0)}}, "x")
	id := h.failedStart(t, "", cluster.PowerOnArgs{}, nil)

	h.change(func() { h.starting, h.apps[0].LastUsedAt = working, h.apps[0].LastUsedAt.Add(time.Hour) })

	out, _, err := h.powerOn(t, id, cluster.PowerOnArgs{})
	if err != nil || h.app("x").Status != api.Stopped.String() || !strings.Contains(out, "left alone: default/x, it was started since the power-off\n") {
		t.Fatalf("the resume = %v with x %s, want nil, x still Stopped and a line that says why:\n%s", err, h.app("x").Status, out)
	}

	h.requireKept(t, nil)
}

func TestAFailedStartLeavesTheOtherEntriesAlone(t *testing.T) {
	tryOnce(t)

	infra := []cluster.KeptInstance{{Project: "default", Name: "gone"}}
	h := newRestarting(t, &cluster.Kept{Stopped: []cluster.StoppedApp{entry("a", t0), entry("b", t0), entry("c", t0)}, Infrastructure: infra, ByPowerOff: true}, "a", "b", "c")

	// a and b start before c, whose turn never comes.
	h.change(func() {
		for _, x := range h.apps[:2] {
			x.ExpandedConfig = map[string]string{"boot.autostart.priority": "5"}
		}
	})

	_, id, err := h.powerOn(t, "", cluster.PowerOnArgs{})
	requireFails(t, err, "default/a: storage not ready", "default/b: storage not ready")
	h.requireKept(t, &cluster.Kept{Stopped: []cluster.StoppedApp{entry("a", t0.Add(time.Minute)), entry("b", t0.Add(time.Minute)), entry("c", t0)}, Infrastructure: infra, ByPowerOff: true})

	// The second start of b fails before it changes anything.
	h.change(func() {
		h.starting = func(x *api.Instance) string {
			if x.Name == "b" {
				return "storage not ready"
			}

			return failing(x)
		}
	})

	_, _, err = h.powerOn(t, id, cluster.PowerOnArgs{})
	requireFails(t, err, "default/a: storage not ready", "default/b: storage not ready")
	h.requireKept(t, &cluster.Kept{Stopped: []cluster.StoppedApp{entry("a", t0.Add(2*time.Minute)), entry("b", t0.Add(time.Minute)), entry("c", t0)}, Infrastructure: infra, ByPowerOff: true})
}

func TestPowerOnGate(t *testing.T) {
	const gate = "the cluster is formed and its instances were read"

	requireFails(t, gateOf(t, powerOnPlan(nodes(3), cluster.PowerOnArgs{}), gate)(nodes(3)), "no cluster is formed")

	unread := poweredOff()
	cluster.From(unread).Unread = "boom"
	requireFails(t, gateOf(t, powerOnPlan(unread, cluster.PowerOnArgs{}), gate)(unread), "boom")
}

func TestPowerOnLeavesInfrastructure(t *testing.T) {
	c := withInstances(poweredOff(), stoppedApp("ctl", ""))
	s := cluster.From(c)
	s.Kept.Stopped = append(s.Kept.Stopped, entry("ctl", t0))

	named := hooked.Module{Label: "i", Infra: []cluster.Instance{{Project: "default", Name: "ctl"}}}
	p := powerOnPlan(c, cluster.PowerOnArgs{}, named)

	if strings.Contains(planText(p), "default/ctl") {
		t.Fatalf("the plan names default/ctl:\n%s", planText(p))
	}

	check := waitOf(t, p, "every infrastructure instance is running").Check
	requireFails(t, check(c), "default/ctl")

	s.Instances[len(s.Instances)-1].Status = "Running"

	err := check(c)
	if err != nil {
		t.Fatalf("with ctl running the wait reports %v, want it to hold", err)
	}
}

func TestPowerOnKnowsTheInfrastructure(t *testing.T) {
	const wait = "every infrastructure instance is running"

	node := fake.NewNode(t)
	node.Handle("/1.0", server("node-1", true))
	served(node, "a", "Stopped", t0)

	c := listed(node, "a")
	s := cluster.From(c)
	s.Instances = append(s.Instances, stoppedApp("linstor-controller", ""))
	s.Kept.Infrastructure = []cluster.KeptInstance{{Project: "default", Name: "linstor-controller"}, {Project: "default", Name: "gone"}}

	for _, a := range []cluster.PowerOnArgs{{}, {AllStopped: true}} {
		p := powerOnPlan(c, a)
		if strings.Contains(planText(p), "linstor-controller") {
			t.Fatalf("with --all-stopped %t the plan names linstor-controller:\n%s", a.AllStopped, planText(p))
		}
	}

	p := powerOnPlan(c, cluster.PowerOnArgs{})
	requireError(t, waitOf(t, p, wait).Check(c), "default/linstor-controller is Stopped")

	// A module that names it too has it reported once.
	named := hooked.Module{Label: "i", Infra: []cluster.Instance{{Project: "default", Name: "linstor-controller"}}}
	requireError(t, waitOf(t, powerOnPlan(c, cluster.PowerOnArgs{}, named), wait).Check(c), "default/linstor-controller is Stopped")

	act, got := actionOn(t, node, c)

	err := stepOf(t, p, "clear the list of stopped apps").Do(t.Context(), act)
	if err != nil || !reflect.DeepEqual(got.kept["cluster"], cluster.Kept{Stopped: []cluster.StoppedApp{entry("a", t0)}}) {
		t.Fatalf("Do = %v and kept %+v for cluster, want nil and the entry of a alone", err, got.kept)
	}

	// The clear of an earlier run took it out of the live document, and a resume still waits for it.
	live := withInstances(formed(nodes(3), "node-1", "node-2", "node-3"), stoppedApp("linstor-controller", ""))
	requireError(t, waitOf(t, p, wait).Check(live), "default/linstor-controller is Stopped")

	for _, status := range []string{"Running", "Ready"} {
		cluster.From(live).Instances[0].Status = status

		// Kept by the power-off, and named by a module.
		for _, p := range []*plan.Plan{p, powerOnPlan(live, cluster.PowerOnArgs{}, named)} {
			err = waitOf(t, p, wait).Check(live)
			if err != nil {
				t.Errorf("with linstor-controller %s the wait reports %v, want it to hold", status, err)
			}
		}
	}
}

func TestTheWaitForTheInfrastructureSaysHowToGoOn(t *testing.T) {
	const start = "Incus starts an instance with its member unless its boot.autostart is false. Start it with incus start and resume the operation"

	infra := []cluster.Instance{{Project: "default", Name: "ctl"}, {Project: "default", Name: "db"}}
	w := waitOf(t, powerOnPlan(poweredOff(), cluster.PowerOnArgs{}, hooked.Module{Label: "i", Infra: infra}), "every infrastructure instance is running")

	unread := poweredOff()
	cluster.From(unread).Unread = "boom"

	for _, tc := range []struct {
		c            *model.Cluster
		report, want string
	}{
		{withInstances(poweredOff(), stoppedApp("ctl", ""), stoppedApp("db", "")), "default/ctl is Stopped, default/db is Stopped", start},
		{withInstances(poweredOff(), stoppedApp("ctl", "")), "default/ctl is Stopped, default/db isn't in the cluster", start},
		// Neither is there to start.
		{poweredOff(), "default/ctl isn't in the cluster, default/db isn't in the cluster", ""},
		{unread, "the cluster's instances weren't read: boom", ""},
	} {
		report := w.Check(tc.c)
		requireError(t, report, tc.report)

		if w.OnFailure(report) != tc.want {
			t.Errorf("after %v the wait says %q, want %q", report, w.OnFailure(report), tc.want)
		}
	}
}

// journal makes node's IncusOS API answer the journal with messages, and its routes to other nodes answer as unreachable.
func journal(node *fake.Node, messages ...string) {
	entries := make([]map[string]string, len(messages))
	for i, m := range messages {
		entries[i] = map[string]string{"MESSAGE": m}
	}

	node.HandleFunc("/os/1.0/debug/log", func(r *http.Request) (int, any) {
		if r.URL.Query().Get("target") != "" {
			return http.StatusServiceUnavailable, "unreachable"
		}

		return http.StatusOK, entries
	})
}

func TestMemberWaitSaysWhatItWaitsFor(t *testing.T) {
	waitOf(t, powerOnPlan(poweredOff(), cluster.PowerOnArgs{}), "every member is online and answers for its pools")
}

func TestPowerOnWaitStallsWhileTheHeartbeatAges(t *testing.T) {
	check := waitOf(t, powerOnPlan(poweredOff(), cluster.PowerOnArgs{}), "every member is online and answers for its pools").Check

	var reports []string

	// Incus words an Offline member's message with its last heartbeat's age at each request.
	for _, age := range []string{"7m56s", "8m40s"} {
		c := memberAs(poweredOff(), "node-2", cluster.Offline, false)
		m := c.Members["node-2"]
		m.Message = "No heartbeat for " + age + " (2026-12-20 18:02:11.123456789 +0000 UTC)"
		c.Members["node-2"] = m

		reports = append(reports, check(c).Error())
	}

	if reports[0] != reports[1] || !strings.Contains(reports[0], "node-2 is Offline") {
		t.Fatalf("as node-2's heartbeat ages the wait reports %q, want one report that names node-2 Offline, so the remedy's stall comes", reports)
	}
}

func TestPowerOnWaitsForEveryMemberToAnswer(t *testing.T) {
	check := waitOf(t, powerOnPlan(poweredOff(), cluster.PowerOnArgs{}), "every member is online and answers for its pools").Check

	var reports []string

	// node-2 is Online, and node-1 doesn't forward to it yet.
	for _, why := range []string{"Target cluster member is unavailable", "the read took over 30s: context deadline exceeded"} {
		c := poweredOff()
		cluster.From(c).Pools["data"]["node-2"] = cluster.Pool{Unread: why}

		err := check(c)
		if err == nil {
			t.Fatalf("with pool data unread on node-2 because %s the wait holds", why)
		}

		reports = append(reports, err.Error())
	}

	if reports[0] != reports[1] || !strings.Contains(reports[0], "pool data on node-2 wasn't read") {
		t.Fatalf("the wait reports %q, want one report that names pool data on node-2", reports)
	}
}

func TestRestartWhereTheLeaderIsLost(t *testing.T) {
	lost := "Failed to get leader cluster member address: context deadline exceeded"

	cases := []struct {
		node1  string // in its journal
		node2  model.MemberStatus
		unread func(*cluster.State)
	}{
		{lost, cluster.Offline, func(*cluster.State) {}},
		{lost, cluster.Online, func(s *cluster.State) {
			s.Pools["data"]["node-2"] = cluster.Pool{Unread: "Target cluster member is unavailable"}
		}},
		{"Starting Incus", cluster.Online, func(s *cluster.State) { s.Pools, s.PoolsUnread = nil, "boom" }},
	}

	for n, tc := range cases {
		fakes := fake.NewCluster(t, 3)
		c := formed(nodesAt(t, fakes), "node-1", "node-2", "node-3")

		for _, n := range fakes {
			n.Handle("/os/1.0", map[string]any{})
			n.HandleFunc("/os/1.0/applications/incus/:restart", func(*http.Request) (int, any) { return http.StatusOK, nil })
		}

		// A node-1 that lost the leader too is Online with its pools read since.
		journal(fakes[0], tc.node1, "Started Incus")
		journal(fakes[1], "Starting Incus", lost)
		fakes[2].Stop()

		memberAs(c, "node-3", cluster.Offline, false)

		w := waitOf(t, powerOnPlan(c, cluster.PowerOnArgs{}), "every member is online and answers for its pools")
		last := memberAs(memberAs(formed(nodesAt(t, fakes), "node-1", "node-2", "node-3"), "node-2", tc.node2, true), "node-3", cluster.Offline, false)
		tc.unread(cluster.From(last))
		requireFails(t, w.Check(last), "node-2", "node-3")

		if w.Remedy.Settle != 10*time.Minute || w.Remedy.Settle >= w.Deadline {
			t.Fatalf("case %d: the remedy's Settle is %s with the deadline %s, want 10m and less than the deadline", n, w.Remedy.Settle, w.Deadline)
		}

		a, got := action(envTarget(t, fakes))
		fixed, err := w.Remedy.Do(t.Context(), a, last)

		restart := []string{"POST /os/1.0/applications/incus/:restart"}
		if !fixed || err != nil || len(posts(fakes[0])) != 0 || !slices.Equal(posts(fakes[1]), restart) {
			t.Fatalf("case %d: Do = %v, %v, node-1 saw the POSTs %v and node-2 %v, want true, nil and %v on node-2 alone", n, fixed, err, posts(fakes[0]), posts(fakes[1]), restart)
		}

		if len(got.said) != 1 || !strings.Contains(got.said[0], "node-2") {
			t.Fatalf("case %d: the remedy said %q, want one line that names node-2", n, got.said)
		}
	}
}

func TestRestartWithoutTheMemberList(t *testing.T) {
	const wait = "every member is online and answers for its pools"

	for name, of := range map[string]func(*module.Target) *module.Target{
		"a real cluster": func(target *module.Target) *module.Target { return target },
		"an environment": asEnv,
	} {
		t.Run(name, func(t *testing.T) {
			h := newNamed(t, 3)

			r, err := engine.Start(engine.Options{StateDir: h.state, Out: t.Output(), Target: of(h.target()), Modules: []module.Module{incusos.Module{}, cluster.Module{}}})
			if err != nil {
				t.Fatalf("Start: %v", err)
			}

			t.Cleanup(func() { _ = r.Close() })

			c, err := r.Observe(t.Context())
			if err != nil {
				t.Fatalf("Observe: %v", err)
			}

			// Every member was online at the wait's last check, and then node-2 lost the leader and the cluster its quorum.
			w := waitOf(t, powerOnPlan(c, cluster.PowerOnArgs{}), wait)
			requireHold(t, []model.NamedCheck{{Name: wait, Check: w.Check}}, c)
			h.loseList()

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			for _, node := range h.nodes {
				journal(node, "Started Incus")
				node.HandleFunc("/os/1.0/applications/incus/:restart", func(*http.Request) (int, any) {
					cancel()

					return http.StatusOK, nil
				})
			}

			journal(h.nodes[1], "Failed to get leader cluster member address: context deadline exceeded")

			w.Stall, w.Deadline = time.Nanosecond, 5*time.Second
			err = r.Wait(ctx, *w)

			restart := []string{"POST /os/1.0/applications/incus/:restart"}
			if !errors.Is(err, context.Canceled) || len(posts(h.nodes[0])) != 0 || !slices.Equal(posts(h.nodes[1]), restart) || len(posts(h.nodes[2])) != 0 {
				t.Fatalf("Wait() without the list = %v after the POSTs %v, %v and %v, want node-2's Incus alone restarted", err, posts(h.nodes[0]), posts(h.nodes[1]), posts(h.nodes[2]))
			}
		})
	}
}

func TestRestartFindsNoLeaderLost(t *testing.T) {
	fakes := fake.NewCluster(t, 3)
	c := formed(nodesAt(t, fakes), "node-1", "node-2", "node-3")

	for _, n := range fakes {
		n.Handle("/os/1.0", map[string]any{})
	}

	journal(fakes[0], "Started Incus")
	journal(fakes[1], "Starting Incus")
	fakes[2].Stop()

	w := waitOf(t, powerOnPlan(c, cluster.PowerOnArgs{}), "every member is online and answers for its pools")

	a, _ := action(envTarget(t, fakes))
	fixed, err := w.Remedy.Do(t.Context(), a, nil)

	if fixed || err != nil {
		t.Fatalf("Do = %v, %v, want false and nil", fixed, err)
	}

	for i, n := range fakes {
		if len(posts(n)) != 0 {
			t.Fatalf("node-%d saw the POSTs %v, want none", i+1, posts(n))
		}
	}
}

// nodesAt is the model of three virtual nodes, each at its fake's address.
func nodesAt(t *testing.T, fakes []*fake.Node) *model.Cluster {
	t.Helper()

	c := nodes(len(fakes))
	for i, f := range fakes {
		at(c, c.Topology.Nodes[i].Name, f)
	}

	return c
}

// listed is a power-off's list of default/<name> for each of names, last used at t0, and the plan's model with each Stopped on node-1, the fake.
func listed(node *fake.Node, names ...string) *model.Cluster {
	c := at(formed(nodes(3), "node-1", "node-2", "node-3"), "node-1", node)
	s := cluster.From(c)
	s.Kept = &cluster.Kept{Stopped: []cluster.StoppedApp{}}

	for _, name := range names {
		withInstances(c, stoppedApp(name, ""))
		s.Kept.Stopped = append(s.Kept.Stopped, entry(name, t0))
	}

	return c
}

// served makes node answer GET /1.0/instances/<name> with the instance in status, last used at lastUsed.
func served(node *fake.Node, name, status string, lastUsed time.Time) {
	node.Handle("/1.0/instances/"+name, api.Instance{Name: name, Project: "default", Status: status, LastUsedAt: lastUsed})
}

// startsOf are the PUTs of name's state node saw.
func startsOf(node *fake.Node, name string) []string {
	return slices.DeleteFunc(node.Requests(), func(r string) bool { return r != "PUT /1.0/instances/"+name+"/state?project=default" })
}

// tryOnce has a start step try each start once, with time enough for it on a slow machine.
func tryOnce(t *testing.T) {
	t.Helper()

	cluster.ShortenStart(t, time.Minute, time.Minute)
}

// failingStarts makes node answer a's state PUTs with an operation that ends in failure with storage not ready, the first failures of them, and with one that ends in success after. From the first failure on, a is served last used later.
func failingStarts(node *fake.Node, failures int) {
	var tries, moved atomic.Int32

	node.HandleFunc("/1.0/instances/a", func(*http.Request) (int, any) {
		lastUsed := t0
		if moved.Load() > 0 {
			lastUsed = t0.Add(time.Minute)
		}

		return http.StatusOK, api.Instance{Name: "a", Project: "default", Status: "Stopped", LastUsedAt: lastUsed}
	})

	node.Handle("/1.0/operations/failed/wait", api.Operation{ID: "failed", Class: api.OperationClassTask, Status: api.Failure.String(), StatusCode: api.Failure, Err: "storage not ready"})
	node.Handle("/1.0/operations/started/wait", api.Operation{ID: "started", Class: api.OperationClassTask, Status: api.Success.String(), StatusCode: api.Success})

	node.HandleFunc("/1.0/instances/a/state", func(*http.Request) (int, any) {
		id := "started"
		if int(tries.Add(1)) <= failures {
			id = "failed"
			moved.Store(1)
		}

		return http.StatusAccepted, api.Operation{ID: id, Class: api.OperationClassTask, Status: api.Running.String(), StatusCode: api.Running}
	})
}

func TestStartTheApps(t *testing.T) {
	cases := []struct {
		failures  int // of a's starts
		deadline  time.Duration
		startsOfA int
		fails     bool
	}{
		{0, time.Second, 1, false},
		{1, time.Second, 2, false},
		{1 << 20, 50 * time.Millisecond, 0, true},
	}

	for _, tc := range cases {
		cluster.ShortenStart(t, tc.deadline, 10*time.Millisecond)

		node := fake.NewNode(t)
		node.Handle("/1.0", server("node-1", true))
		served(node, "b", "Stopped", t0)
		node.Operation("/1.0/instances/b/state", nil)
		failingStarts(node, tc.failures)

		p := powerOnPlan(listed(node, "a", "b"), cluster.PowerOnArgs{})

		step := stepOf(t, p, "start the apps of priority 0")
		if step.Done != nil {
			t.Fatalf("the step %s has a Done", step.Name)
		}

		if !step.Again || !stepOf(t, p, "clear the list of stopped apps").Again {
			t.Fatalf("the start step or the one that clears the list doesn't run again on a resume")
		}

		act, _ := action(envTarget(t, []*fake.Node{node}))
		err := step.Do(t.Context(), act)

		gets := slices.DeleteFunc(node.Requests(), func(r string) bool { return r != "GET /1.0/instances/a?project=default" })

		switch {
		case tc.fails:
			requireFails(t, err, "storage not ready", "default/a")
		case err != nil:
			t.Fatalf("with %d of a's starts failing Do = %v", tc.failures, err)
		case len(startsOf(node, "a")) != tc.startsOfA || len(startsOf(node, "b")) != 1 || len(gets) != 1+2*tc.failures:
			t.Fatalf("with %d of a's starts failing the node saw %v, want %d PUTs of a's state, one of b's, a GET of a before the first and two after each that failed", tc.failures, node.Requests(), tc.startsOfA)
		}
	}
}

func TestAFailedStartThatKeepsNothing(t *testing.T) {
	tryOnce(t)

	cases := map[string]struct {
		unread bool              // a isn't read yet when --all-stopped lists it
		answer func() (int, any) // to a read of a after its start
		keep   error
		err    string
	}{
		"the read fails too": {
			answer: func() (int, any) { return http.StatusInternalServerError, "boom" },
			err:    "default/a: storage not ready\ndefault/a couldn't be read after the start: boom. A resume may take that start for someone else's and leave the app stopped. incus start starts it then",
		},
		"it is gone": {
			answer: func() (int, any) { return http.StatusNotFound, "Instance not found" },
		},
		"it has no last_used_at": {
			answer: func() (int, any) {
				return http.StatusOK, api.Instance{Name: "a", Project: "default", Status: "Error"}
			},
			err: "default/a: storage not ready",
		},
		"the start changed nothing": {
			answer: func() (int, any) {
				return http.StatusOK, api.Instance{Name: "a", Project: "default", Status: "Stopped", LastUsedAt: t0}
			},
			err: "default/a: storage not ready",
		},
		"the start of an app not read before changed nothing": {
			unread: true,
			answer: func() (int, any) {
				return http.StatusOK, api.Instance{Name: "a", Project: "default", Status: "Stopped", LastUsedAt: t0}
			},
			err: "default/a: storage not ready",
		},
		"the list can't be kept": {
			answer: func() (int, any) {
				return http.StatusOK, api.Instance{Name: "a", Project: "default", Status: "Stopped", LastUsedAt: t0.Add(time.Minute)}
			},
			keep: errors.New("disk full"),
			err:  "default/a: storage not ready\ndefault/a couldn't be kept with a new last_used_at: disk full. A resume may take that start for someone else's and leave the app stopped. incus start starts it then",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			node := fake.NewNode(t)
			node.Handle("/1.0", server("node-1", true))
			node.FailedOperation("/1.0/instances/a/state", "storage not ready")
			node.HandleFunc("/1.0/instances/a", func(*http.Request) (int, any) {
				if len(startsOf(node, "a")) > 0 {
					return tc.answer()
				}

				return http.StatusOK, api.Instance{Name: "a", Project: "default", Status: "Stopped", LastUsedAt: t0}
			})

			c := listed(node, "a")

			if tc.unread {
				s := cluster.From(c)
				s.Instances[0].Status, s.Instances[0].LastUsed, s.Kept = "Error", time.Time{}, nil
			}

			act, got := actionOn(t, node, c)

			if tc.keep != nil {
				act.Keep = func(string, any) error { return tc.keep }
			}

			err := stepOf(t, powerOnPlan(c, cluster.PowerOnArgs{AllStopped: tc.unread}), "start the apps of priority 0").Do(t.Context(), act)
			if err == nil && tc.err != "" || err != nil && err.Error() != tc.err {
				t.Errorf("Do = %v, want %q", err, tc.err)
			}

			if len(got.kept) != 0 {
				t.Fatalf("the step kept %+v, want nothing", got.kept)
			}
		})
	}
}

func TestStartKeepsTheTimeOfARunningAppWhoseStartFailed(t *testing.T) {
	tryOnce(t)

	moved := t0.Add(time.Minute)

	cases := map[string]struct {
		lastUsed time.Time // of a after its start
		keep     error     // why nothing can be kept
		kept     map[string]any
		said     []string
	}{
		"it moved":         {lastUsed: moved, kept: map[string]any{"cluster": cluster.Kept{Stopped: []cluster.StoppedApp{entry("a", moved)}}}},
		"it is as before":  {lastUsed: t0, kept: map[string]any{}},
		"it is empty":      {kept: map[string]any{}},
		"it can't be kept": {lastUsed: moved, keep: errors.New("disk full"), kept: map[string]any{}, said: []string{"default/a couldn't be kept with a new last_used_at: disk full. A resume may take that start for someone else's and leave the app stopped. incus start starts it then"}},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			node := fake.NewNode(t)
			node.Handle("/1.0", server("node-1", true))
			node.FailedOperation("/1.0/instances/a/state", "storage not ready")
			node.HandleFunc("/1.0/instances/a", func(*http.Request) (int, any) {
				if len(startsOf(node, "a")) > 0 {
					return http.StatusOK, api.Instance{Name: "a", Project: "default", Status: "Running", LastUsedAt: tc.lastUsed}
				}

				return http.StatusOK, api.Instance{Name: "a", Project: "default", Status: "Stopped", LastUsedAt: t0}
			})

			c := listed(node, "a")
			act, got := actionOn(t, node, c)

			if tc.keep != nil {
				act.Keep = func(string, any) error { return tc.keep }
			}

			err := stepOf(t, powerOnPlan(c, cluster.PowerOnArgs{}), "start the apps of priority 0").Do(t.Context(), act)
			if err != nil || !reflect.DeepEqual(got.kept, tc.kept) || !slices.Equal(got.said, tc.said) {
				t.Fatalf("Do = %v, kept %+v and said %q, want nil, %+v and %q", err, got.kept, got.said, tc.kept, tc.said)
			}

			// One read before the start and one after it.
			reads := slices.DeleteFunc(node.Requests(), func(r string) bool { return r != "GET /1.0/instances/a?project=default" })
			if len(reads) != 2 {
				t.Fatalf("the step read a %d times, want 2", len(reads))
			}
		})
	}
}

func TestStartKeepsTheTimeOfARunningAppBesideOneItCannotRead(t *testing.T) {
	tryOnce(t)

	node := fake.NewNode(t)
	node.Handle("/1.0", server("node-1", true))

	for name, status := range map[string]string{"a": "Running", "b": "Stopped"} {
		node.FailedOperation("/1.0/instances/"+name+"/state", "storage not ready")
		node.HandleFunc("/1.0/instances/"+name, func(*http.Request) (int, any) {
			if len(startsOf(node, name)) > 0 {
				return http.StatusOK, api.Instance{Name: name, Project: "default", Status: status, LastUsedAt: t0.Add(time.Minute)}
			}

			return http.StatusOK, api.Instance{Name: name, Project: "default", Status: "Stopped", LastUsedAt: t0}
		})
	}

	// node-1 is the only member, and answers no more once a start was sent.
	node.HandleFunc("/1.0/operations/state/wait", func(*http.Request) (int, any) {
		node.HandleFunc("/1.0", func(*http.Request) (int, any) { return http.StatusInternalServerError, "boom" })

		return http.StatusOK, api.Operation{ID: "state", Class: api.OperationClassTask, Status: api.Failure.String(), StatusCode: api.Failure, Err: "storage not ready"}
	})

	c := listed(node, "a", "b")
	delete(c.Members, "node-2")
	delete(c.Members, "node-3")

	act, got := actionOn(t, node, c)
	err := stepOf(t, powerOnPlan(c, cluster.PowerOnArgs{}), "start the apps of priority 0").Do(t.Context(), act)
	requireFails(t, err, "default/b: storage not ready\ndefault/b couldn't be read after the start: ")

	want := map[string]any{"cluster": cluster.Kept{Stopped: []cluster.StoppedApp{entry("a", t0.Add(time.Minute)), entry("b", t0)}}}
	if !reflect.DeepEqual(got.kept, want) {
		t.Fatalf("the step kept %+v, want %+v", got.kept, want)
	}
}

func TestAStartStepThatReadsNoAppAgainNamesEach(t *testing.T) {
	tryOnce(t)

	cases := map[string]struct {
		started func(node *fake.Node, interrupt func()) // once a start was sent
		err     string
	}{
		"no member answers": {
			started: func(node *fake.Node, _ func()) {
				node.HandleFunc("/1.0", func(*http.Request) (int, any) { return http.StatusInternalServerError, "boom" })
			},
			err: "default/a: storage not ready\ndefault/b: storage not ready",
		},
		"an interrupt": {
			started: func(_ *fake.Node, interrupt func()) { interrupt() },
			err:     "context canceled",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			node := fake.NewNode(t)
			node.Handle("/1.0", server("node-1", true))

			for _, name := range []string{"a", "b"} {
				served(node, name, "Stopped", t0)
				node.FailedOperation("/1.0/instances/"+name+"/state", "storage not ready")
			}

			node.HandleFunc("/1.0/operations/state/wait", func(r *http.Request) (int, any) {
				tc.started(node, cancel)

				if ctx.Err() != nil {
					<-r.Context().Done()
				}

				return http.StatusOK, api.Operation{ID: "state", Class: api.OperationClassTask, Status: api.Failure.String(), StatusCode: api.Failure, Err: "storage not ready"}
			})

			// node-1 is the only member, so the step dials no address where nothing is.
			c := listed(node, "a", "b")
			delete(c.Members, "node-2")
			delete(c.Members, "node-3")

			act, got := actionOn(t, node, c)
			err := stepOf(t, powerOnPlan(c, cluster.PowerOnArgs{}), "start the apps of priority 0").Do(ctx, act)

			requireFails(t, err, tc.err, "\ndefault/a, default/b couldn't be read after the start: ", ". A resume may take that start for someone else's and leave the app stopped. incus start starts it then")

			if len(got.kept) != 0 {
				t.Fatalf("the step kept %+v, want nothing", got.kept)
			}
		})
	}
}

func TestStartInstance(t *testing.T) {
	const state = "/1.0/instances/db/state"

	for name, tc := range map[string]struct {
		before, after string // the instance's status, around the first start
		refused       string // why Incus ends the start in failure, "" for a start that works
		starts        int
		err           string // "" for none
	}{
		"stopped":                         {before: "Stopped", after: "Running", starts: 1},
		"running":                         {before: "Running", after: "Running"},
		"ready":                           {before: "Ready", after: "Ready"},
		"a failed start of one that runs": {before: "Stopped", after: "Running", refused: "The instance is already running", starts: 1},
		"a failed start":                  {before: "Stopped", after: "Stopped", refused: "storage not ready", starts: 1, err: "apps/db: storage not ready"},
	} {
		t.Run(name, func(t *testing.T) {
			node := fake.NewNode(t)
			node.Handle("/1.0", server("node-1", true))
			node.HandleFunc("/1.0/instances/db", func(*http.Request) (int, any) {
				status := tc.before
				if len(node.Bodies(state)) > 0 {
					status = tc.after
				}

				return http.StatusOK, api.Instance{Name: "db", Project: "apps", Status: status}
			})

			if tc.refused == "" {
				node.Operation(state, nil)
			} else {
				node.FailedOperation(state, tc.refused)
			}

			act, _ := action(envTarget(t, []*fake.Node{node}))
			c := at(formed(nodes(3), "node-1", "node-2", "node-3"), "node-1", node)

			asked, err := cluster.StartInstance(t.Context(), act, c, cluster.Instance{Project: "apps", Name: "db"})
			if err == nil && tc.err != "" || err != nil && err.Error() != tc.err || asked != (tc.starts > 0) {
				t.Errorf("StartInstance = %t, %v, want %t, %q", asked, err, tc.starts > 0, tc.err)
			}

			puts := slices.DeleteFunc(node.Requests(), func(r string) bool { return strings.HasPrefix(r, http.MethodGet) })
			requireNames(t, "changes", puts, slices.Repeat([]string{"PUT " + state + "?project=apps"}, tc.starts))

			for _, body := range node.Bodies(state) {
				if !strings.Contains(body, `"action":"start"`) {
					t.Errorf("the state got %s, want a start", body)
				}
			}
		})
	}
}

func TestStartCountsARunningApp(t *testing.T) {
	cluster.ShortenStart(t, time.Second, 10*time.Millisecond)

	for _, running := range []string{"Running", "Ready"} {
		// a was started between the pick and its start, so Incus answers its start as already running.
		node := fake.NewNode(t)
		node.Handle("/1.0", server("node-1", true))
		node.FailedOperation("/1.0/instances/a/state", "The instance is already running")
		node.HandleFunc("/1.0/instances/a", func(*http.Request) (int, any) {
			status := "Stopped"
			if len(startsOf(node, "a")) > 0 {
				status = running
			}

			return http.StatusOK, api.Instance{Name: "a", Project: "default", Status: status, LastUsedAt: t0}
		})

		act, _ := action(envTarget(t, []*fake.Node{node}))

		err := stepOf(t, powerOnPlan(listed(node, "a"), cluster.PowerOnArgs{}), "start the apps of priority 0").Do(t.Context(), act)
		if err != nil || len(startsOf(node, "a")) != 1 {
			t.Errorf("with a %s after its start Do = %v and the node saw %v, want nil and one PUT of a's state", running, err, node.Requests())
		}
	}
}

func TestStartLeavesAnAppDeletedUnderIt(t *testing.T) {
	cluster.ShortenStart(t, 2*time.Second, 50*time.Millisecond)

	for n, deleted := range deletedUnder {
		node := fake.NewNode(t)
		node.Handle("/1.0", server("node-1", true))
		servedOnce(node, "Stopped")
		deleted(node)

		act, got := action(envTarget(t, []*fake.Node{node}))
		began := time.Now()

		err := stepOf(t, powerOnPlan(listed(node, "a"), cluster.PowerOnArgs{}), "start the apps of priority 0").Do(t.Context(), act)
		if err != nil || len(startsOf(node, "a")) != 1 || time.Since(began) > time.Second {
			t.Fatalf("case %d: Do = %v after %s and the node saw %v, want nil within a second and one PUT of a's state", n, err, time.Since(began), node.Requests())
		}

		requireNames(t, "lines the step said", got.said, []string{"left alone: default/a, it is gone"})
	}
}

// errUndialed is of a request that found no connection.
var errUndialed = &net.OpError{Op: "dial", Err: errors.New("connection refused")}

// slowStarts is an Incus with one app, whose starts go as tries has them, those after the last as that one. The app reads Running with the last_used_at running once it was started, and stays Stopped when that is empty.
type slowStarts struct {
	incus.InstanceServer

	tries   []try
	running time.Time
	seen    int
}

// try is how a start goes: its request fails with unsent, or it ends after takes, never when that is 0, as err says. The first wait for it breaks after cut, unless that is 0.
type try struct {
	unsent error
	cut    time.Duration
	takes  time.Duration
	err    error
}

func (s *slowStarts) GetInstance(name string) (*api.Instance, string, error) {
	if s.seen > 0 && !s.running.IsZero() {
		return &api.Instance{Name: name, Status: api.Running.String(), LastUsedAt: s.running}, "", nil
	}

	return &api.Instance{Name: name, Status: api.Stopped.String()}, "", nil
}

func (s *slowStarts) UpdateInstanceState(string, api.InstanceStatePut, string) (incus.Operation, error) {
	next := s.tries[min(s.seen, len(s.tries)-1)]
	s.seen++

	if next.unsent != nil {
		return nil, next.unsent
	}

	return &slowStart{try: next, began: time.Now()}, nil
}

// slowStart is the operation of a try.
type slowStart struct {
	incus.Operation
	try

	began time.Time
	ended bool
}

func (s *slowStart) WaitContext(ctx context.Context) error {
	if s.cut > 0 {
		time.Sleep(s.cut)
		s.cut = 0

		return errUndialed
	}

	var over <-chan time.Time
	if s.takes > 0 {
		over = time.After(time.Until(s.began.Add(s.takes)))
	}

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-over:
		// An operation Incus no longer has gives no state.
		s.ended = !api.StatusErrorCheck(s.err)

		return s.err
	}
}

func (s *slowStart) Get() api.Operation {
	if s.ended {
		return api.Operation{StatusCode: api.Failure}
	}

	return api.Operation{StatusCode: api.Running}
}

func TestStartTriesWithinItsDeadline(t *testing.T) {
	const (
		deadline, retry = 10 * time.Minute, 10 * time.Second
		grace           = 30 * time.Second
		open            = ". Incus didn't say that its last start ended, so a resume may take that start for someone else's and leave the app stopped. incus start starts it then"
	)

	cluster.ShortenStart(t, deadline, retry)

	var never time.Time

	moved := t0.Add(time.Minute)
	notReady := errors.New("storage not ready")
	fails := func(after time.Duration) try { return try{takes: after, err: notReady} }

	cases := map[string]struct {
		tries     []try
		running   time.Time     // the app's last_used_at once a start has it Running, empty for never
		interrupt time.Duration // 0 for none
		starts    int
		took      time.Duration
		err       string // "" for none
	}{
		"a start that never ends":                     {[]try{{}}, never, 0, 1, deadline + grace, "default/a: context deadline exceeded" + open},
		"a second start that never ends":              {[]try{fails(deadline - time.Minute), {}}, never, 0, 2, deadline + grace, "default/a: storage not ready" + open},
		"a failure with no time for another":          {[]try{fails(deadline - retry/2)}, never, 0, 1, deadline - retry/2, "default/a: storage not ready"},
		"a start that fails late":                     {[]try{fails(deadline + retry)}, never, 0, 1, deadline + retry, "default/a: storage not ready"},
		"a start that works late":                     {[]try{{takes: deadline + retry}}, never, 0, 1, deadline + retry, ""},
		"a start Incus no longer has":                 {[]try{{takes: deadline + retry, err: api.StatusErrorf(http.StatusNotFound, "Operation not found")}}, never, 0, 1, deadline + retry, "default/a: Operation not found"},
		"an interrupt while it waits":                 {[]try{{}}, never, deadline + retry, 1, deadline + retry, "context canceled"},
		"requests without an answer":                  {[]try{{unsent: io.ErrUnexpectedEOF}}, never, 0, 61, deadline + grace, "default/a: unexpected EOF" + open},
		"requests a member lost":                      {[]try{{unsent: api.StatusErrorf(http.StatusInternalServerError, "EOF")}}, never, 0, 61, deadline + grace, "default/a: EOF" + open},
		"requests Incus refused":                      {[]try{{unsent: api.StatusErrorf(http.StatusForbidden, "evacuated")}}, never, 0, 61, deadline, "default/a: evacuated"},
		"requests that never left":                    {[]try{{unsent: errUndialed}}, never, 0, 61, deadline, "default/a: dial: connection refused"},
		"a lost start and one that ends":              {[]try{{cut: deadline - time.Minute}, fails(time.Minute - retry - retry/2)}, never, 0, 2, deadline - retry/2, "default/a: storage not ready"},
		"a lost start and then none":                  {[]try{{cut: deadline - time.Minute, takes: deadline + retry, err: notReady}, {unsent: errUndialed}}, never, 0, 7, deadline + retry, "default/a: storage not ready"},
		"a start that never ends of an app that runs": {[]try{{}}, moved, 0, 1, deadline + grace, ""},
		"a request without an answer to one":          {[]try{{unsent: io.ErrUnexpectedEOF}}, moved, 0, 1, 0, ""},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			// The clock moves only while everything waits, so the times are exact.
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()

				if tc.interrupt > 0 {
					time.AfterFunc(tc.interrupt, cancel)
				}

				srv := &slowStarts{tries: tc.tries, running: tc.running}
				act, _ := action(nil)
				began := time.Now()

				after, err := cluster.StartApp(ctx, act, srv, entry("a", t0))
				if err == nil && tc.err != "" || err != nil && err.Error() != tc.err {
					t.Errorf("the start = %v, want %q", err, tc.err)
				}

				took := time.Since(began)
				if srv.seen != tc.starts || took != tc.took {
					t.Errorf("a was started %d times in %s, want %d times in %s", srv.seen, took, tc.starts, tc.took)
				}

				want := entry("a", t0)
				if tc.running != never {
					want.LastUsed = tc.running
				}

				if after != want {
					t.Errorf("the entry after the start is %+v, want %+v", after, want)
				}
			})
		})
	}
}

func TestStartPicksWhenItBegins(t *testing.T) {
	cluster.ShortenStart(t, 50*time.Millisecond, 10*time.Millisecond)

	node := fake.NewNode(t)
	node.Handle("/1.0", server("node-1", true))
	served(node, "a", "Stopped", t0)
	served(node, "b", "Stopped", t0.Add(time.Minute))
	served(node, "r", "Running", t0)
	served(node, "s", "Ready", t0)
	served(node, "x", "Error", t0)
	node.Operation("/1.0/instances/a/state", nil)

	act, got := action(envTarget(t, []*fake.Node{node}))
	err := stepOf(t, powerOnPlan(listed(node, "a", "b", "g", "r", "s", "x"), cluster.PowerOnArgs{}), "start the apps of priority 0").Do(t.Context(), act)

	puts := slices.DeleteFunc(node.Requests(), func(r string) bool { return !strings.HasPrefix(r, "PUT ") })
	if err != nil || !slices.Equal(puts, startsOf(node, "a")) || len(puts) != 1 {
		t.Fatalf("Do = %v and the node saw the PUTs %v, want nil and one of a's state", err, puts)
	}

	requireNames(t, "lines the step said", got.said, []string{
		"left alone: default/b, it was started since the power-off",
		"left alone: default/g, it is gone",
		"left alone: default/x, it is Error",
	})
}

func TestPowerOnStartsTheAppsOfAnOfflineMember(t *testing.T) {
	cluster.ShortenStart(t, 50*time.Millisecond, 10*time.Millisecond)

	for _, status := range []model.MemberStatus{cluster.Offline, cluster.Online} {
		node := fake.NewNode(t)
		node.Handle("/1.0", server("node-1", true))
		served(node, "p", "Stopped", t0)
		node.Operation("/1.0/instances/p/state", nil)

		// node-2 doesn't answer, whatever its status says, and Incus lists its app p in Error, without its config or last_used_at.
		c := memberAs(listed(node), "node-2", status, false)
		withInstances(c, cluster.Instance{Project: "default", Name: "p", Type: "container", Member: "node-2", Status: "Error"})
		cluster.From(c).Kept.Stopped = []cluster.StoppedApp{withPriority(entry("p", t0), "3")}

		p := powerOnPlan(c, cluster.PowerOnArgs{})
		requireNames(t, fmt.Sprintf("entries with node-2 %s", status), entryNames(p), []string{
			"every member is online and answers for its pools", "every member reaches the others", "every infrastructure instance is running", "start the apps of priority 3", "clear the list of stopped apps",
		})

		if strings.Contains(strings.Join(p.Notes(), "\n"), "default/p") {
			t.Fatalf("with node-2 %s the notes %q name default/p", status, p.Notes())
		}

		act, _ := action(envTarget(t, []*fake.Node{node}))

		err := stepOf(t, p, "start the apps of priority 3").Do(t.Context(), act)
		if err != nil || len(startsOf(node, "p")) != 1 {
			t.Fatalf("with node-2 %s Do = %v and the node saw %v, want nil and one PUT of p's state", status, err, node.Requests())
		}

		back := withInstances(formed(nodes(3), "node-1", "node-2", "node-3"), app("p", "Stopped", ""))
		requireFails(t, p.Posts()[0].Check(back), "default/p")
	}
}

// starts are the names of p's start steps.
func starts(p *plan.Plan) []string {
	return slices.DeleteFunc(entryNames(p), func(name string) bool { return !strings.HasPrefix(name, "start the apps") })
}

func TestAllStoppedStartsAnAppStartedSinceThePowerOff(t *testing.T) {
	tryOnce(t)

	for _, status := range []string{"Stopped", "Error"} {
		node := fake.NewNode(t)
		node.Handle("/1.0", server("node-1", true))
		served(node, "y", "Stopped", t0)
		node.Operation("/1.0/instances/y/state", nil)

		// Incus lists y in Error without its last_used_at while it can't reach its member.
		c := listed(node, "y")
		s := cluster.From(c)
		s.Kept.Stopped = []cluster.StoppedApp{entry("y", t0.Add(-time.Hour))}

		if status == "Error" {
			s.Instances[0].Status, s.Instances[0].LastUsed = status, time.Time{}
		}

		p := powerOnPlan(c, cluster.PowerOnArgs{AllStopped: true})
		act, _ := actionOn(t, node, c)

		err := stepOf(t, p, "start the apps of priority 0").Do(t.Context(), act)
		if err != nil || len(startsOf(node, "y")) != 1 {
			t.Fatalf("with y listed as %s Do = %v and the node saw %v, want nil and one PUT of y's state", status, err, node.Requests())
		}

		s.Instances[0].Status, s.Instances[0].LastUsed = "Stopped", t0
		requireFails(t, p.Posts()[0].Check(c), "default/y")
	}
}

func TestPowerOnAnAppOfNoMember(t *testing.T) {
	cases := []struct {
		lastUsed time.Time // n's, where its entry has t0
		starts   []string
		notes    []string
	}{
		{t0, []string{"start the apps of priority 0"}, nil},
		{t0.Add(time.Minute), nil, []string{"stopped and left alone: default/n (started since the power-off)"}},
	}

	for _, tc := range cases {
		// Incus locates n on no member.
		n := stoppedApp("n", "")
		n.Member, n.LastUsed = "none", tc.lastUsed

		c := withInstances(formed(nodes(3), "node-1", "node-2", "node-3"), n)
		cluster.From(c).Kept = &cluster.Kept{Stopped: []cluster.StoppedApp{entry("n", t0)}}

		p := powerOnPlan(c, cluster.PowerOnArgs{})
		requireNames(t, "start steps", starts(p), tc.starts)
		requireNames(t, "notes", p.Notes(), tc.notes)
	}
}

func TestPowerOnAllStoppedTakesAnOfflineMembersApps(t *testing.T) {
	cluster.ShortenStart(t, 50*time.Millisecond, 10*time.Millisecond)

	cases := []struct {
		status string // c's, as the node serves it when the step begins
		puts   int
	}{
		{"Stopped", 1},
		{"Running", 0},
	}

	for _, tc := range cases {
		node := fake.NewNode(t)
		node.Handle("/1.0", server("node-1", true))
		served(node, "c", tc.status, t0.Add(time.Minute))
		node.Operation("/1.0/instances/c/state", nil)

		// node-3 is Offline, and Incus lists its app c in Error, without its config or last_used_at.
		off := memberAs(at(formed(nodes(3), "node-1", "node-2", "node-3"), "node-1", node), "node-3", cluster.Offline, false)
		withInstances(off, cluster.Instance{Project: "default", Name: "c", Type: "container", Member: "node-3", Status: "Error"})

		step := stepOf(t, powerOnPlan(off, cluster.PowerOnArgs{AllStopped: true}), "start the apps of priority 0")
		if !strings.Contains(step.Say, "default/c") {
			t.Fatalf("the step %s says %q, want it to start default/c", step.Name, step.Say)
		}

		act, got := action(envTarget(t, []*fake.Node{node}))
		err := step.Do(t.Context(), act)

		said := slices.ContainsFunc(got.said, func(line string) bool { return strings.Contains(line, "default/c") })
		if err != nil || len(startsOf(node, "c")) != tc.puts || said {
			t.Fatalf("with c %s Do = %v, the node saw %v and the step said %q, want nil, %d PUTs of c's state and no line for c", tc.status, err, node.Requests(), got.said, tc.puts)
		}

		online := powerOnPlan(memberAs(off, "node-3", cluster.Online, false), cluster.PowerOnArgs{AllStopped: true})
		requireNames(t, "start steps with node-3 Online", starts(online), []string{"start the apps of priority 0"})
	}
}
