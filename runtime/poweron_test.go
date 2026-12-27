package runtime_test

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/runtime"
)

func TestAResumedPowerOnStartsWhatIsLeft(t *testing.T) {
	// x leaves Error once it was read alone, after the start step passed it over.
	var left, started atomic.Bool

	now := func() api.Instance {
		x := api.Instance{Name: "x", Project: "default", Type: "container", Location: "node-1", Status: api.Error.String()}
		used := time.Date(2026, 10, 24, 8, 0, 0, 0, time.UTC)

		switch {
		case started.Load():
			x.Status, x.LastUsedAt = api.Running.String(), used.Add(time.Minute)
		case left.Load():
			x.Status, x.LastUsedAt = api.Stopped.String(), used
		}

		return x
	}

	node := fake.NewNode(t)
	oneMember(node, now)
	node.HandleFunc("/1.0/instances/x", func(*http.Request) (int, any) {
		read := now()
		left.Store(true)

		return http.StatusOK, read
	})
	node.Operation("/1.0/instances/x/state", nil)
	node.HandleFunc("/1.0/operations/state/wait", func(*http.Request) (int, any) {
		started.Store(true)

		return http.StatusOK, api.Operation{ID: "state", Status: api.Success.String(), StatusCode: api.Success}
	})

	state := t.TempDir()
	target := nodesAt(t, node.Addr())
	target.Keeper = runtime.FileKeeper(state)
	modules := []module.Module{incusos.Module{}, cluster.Module{}}

	c, err := module.Observe(t.Context(), target, modules)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	err = target.Keeper.Save(t.Context(), target.Identity(c), "cluster", []byte(`{"stopped":[{"project":"default","name":"x","last_used":"2026-10-24T08:00:00Z"}]}`))
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	starts := func() int {
		var n int
		for _, r := range node.Requests() {
			if r == "PUT /1.0/instances/x/state?project=default" {
				n++
			}
		}

		return n
	}

	powerOn := func(resume string) (string, string, error) {
		r, out := start(t, runtime.Options{StateDir: state, Target: target, Modules: modules})
		err := r.Operate(t.Context(), runtime.Request{Name: "cluster.poweron", Resume: resume, Intent: cluster.PowerOn.With(cluster.PowerOnArgs{}), Yes: true})

		closed := r.Close()
		if closed != nil {
			t.Fatalf("Close: %v", closed)
		}

		return r.ID, out.String(), err
	}

	// Enough for a whole observation.
	runtime.SetPostDeadline(t, 3*time.Second)

	id, out, err := powerOn("")
	ways := ". Operation " + id + " is unfinished. " + runtime.GoOn(id)

	if err == nil || !strings.Contains(err.Error(), "default/x is still stopped") || !strings.HasSuffix(err.Error(), ways) {
		t.Fatalf("Operate() = %v, want x still stopped and then %s:\n%s", err, ways, out)
	}

	const line = "kept for the next power-on: default/x, it is Stopped. Resume this operation to start it"

	if starts() != 0 || !strings.Contains(out, line) || strings.Contains(err.Error()+out, "run poweron again") {
		t.Fatalf("Operate() = %v with %d starts of x, want none and the line %q:\n%s", err, starts(), line, out)
	}

	runtime.SetPostDeadline(t, time.Minute)

	_, out, err = powerOn(id)
	if err != nil || starts() != 1 {
		t.Fatalf("the resume = %v with %d starts of x, want nil and one:\n%s", err, starts(), out)
	}

	docs, err := target.Keeper.Load(t.Context(), target.Identity(c))
	if err != nil || len(docs["cluster"]) != 0 {
		t.Fatalf("after the resume Load() = %s, %v, want no list kept", docs["cluster"], err)
	}

	_, out, err = powerOn("")
	if err != nil || starts() != 1 {
		t.Fatalf("a further power-on = %v with %d starts of x in all, want nil and no further one:\n%s", err, starts(), out)
	}
}

// oneMember has node answer as node-1, the only member of its cluster, with the instance x as now reads it.
func oneMember(node *fake.Node, now func() api.Instance) {
	member := server(true)
	member.Auth = "trusted"
	member.APIExtensions = []string{"clustering", "instance_all_projects", "projects", "storage", "storage_volumes_all_projects"}
	member.Environment.Certificate = node.Certificate()
	member.Environment.ServerName = "node-1"
	member.Environment.CertificateFingerprint = "f1"

	node.Handle("/1.0", member)
	node.Handle("/1.0/cluster/members", []api.ClusterMember{{ServerName: "node-1", URL: node.URL(), Status: "Online"}})
	node.Handle("/1.0/certificates", []api.Certificate{})
	node.Handle("/1.0/storage-pools", []api.StoragePool{})
	node.HandleFunc("/1.0/instances", func(*http.Request) (int, any) { return http.StatusOK, []api.Instance{now()} })
}

func TestACarriedPowerOffKeepsTheAppsThatRan(t *testing.T) {
	var started atomic.Bool

	used := time.Date(2026, 10, 24, 8, 0, 0, 0, time.UTC)
	x := func(status api.StatusCode) api.Instance {
		return api.Instance{Name: "x", Project: "default", Type: "container", Location: "node-1", Status: status.String(), LastUsedAt: used}
	}

	// The member goes off for good, and another node at another address is it once it is back on.
	members := fake.NewCluster(t, 2)
	before, after := members[0], members[1]

	oneMember(before, func() api.Instance { return x(api.Running) })
	now := func() api.Instance {
		if started.Load() {
			return x(api.Running)
		}

		return x(api.Stopped)
	}

	oneMember(after, now)
	after.HandleFunc("/1.0/instances/x", func(*http.Request) (int, any) { return http.StatusOK, now() })
	after.Operation("/1.0/instances/x/state", nil)
	after.HandleFunc("/1.0/operations/state/wait", func(*http.Request) (int, any) {
		started.Store(true)

		return http.StatusOK, api.Operation{ID: "state", Status: api.Success.String(), StatusCode: api.Success}
	})

	script, _ := carryScript(t, "")
	state := t.TempDir()
	keeper := runtime.FileKeeper(state)
	modules := []module.Module{incusos.Module{}, cluster.Module{}}

	operate := func(node *fake.Node, out *strings.Builder, q runtime.Request) error {
		target := nodesAt(t, node.Addr())
		target.Keeper = keeper

		r, _ := start(t, runtime.Options{StateDir: state, Out: writer(func(p []byte) {
			out.Write(p)

			if strings.Contains(string(p), "command "+script+": done") {
				before.Stop()
			}
		}), Target: target, Modules: modules})
		q.Yes = true
		err := r.Operate(t.Context(), q)

		closed := r.Close()
		if closed != nil {
			t.Fatalf("Close: %v", closed)
		}

		return err
	}

	var off, on strings.Builder

	err := operate(before, &off, runtime.Request{Name: "cluster.poweroff", By: runtime.Command{Path: script}, Intent: cluster.PowerOff.With(cluster.PowerOffArgs{})})
	if err != nil {
		t.Fatalf("the power-off = %v:\n%s", err, &off)
	}

	err = operate(after, &on, runtime.Request{Name: "cluster.poweron", Intent: cluster.PowerOn.With(cluster.PowerOnArgs{})})
	if err != nil || !started.Load() {
		t.Fatalf("the power-on = %v with x started %t, want nil and started:\n%s", err, started.Load(), &on)
	}
}
