package cli_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/internal/substrate"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
)

func TestEnvColumns(t *testing.T) {
	created := time.Date(2026, 12, 20, 10, 15, 30, 0, time.UTC)

	header, rows := cli.EnvTable([]env.Summary{
		{Name: "lab", Release: "202612240411", Subnet: "10.171.0.0/24", Nodes: 3, Machines: 3, Running: 3, Created: &created, From: "/srv/lab"},
		{Name: "lost", Nodes: 3, Machines: 3, Running: 2},
		{Name: "off", Nodes: 3, Machines: 3},
		{Name: "unmade", Nodes: 3},
	})

	columns := []string{"NAME", "STATE", "RELEASE", "NODES", "SUBNET", "CREATED", "FROM", "LOCK"}
	if !reflect.DeepEqual(header, columns) {
		t.Errorf("the header is %q, want %q", header, columns)
	}

	want := [][]string{
		{"lab", "running", "202612240411", "3", "10.171.0.0/24", "2026-12-20T10:15:30Z", "/srv/lab", "-"},
		{"lost", "2 of 3 running", "", "3", "", "-", "-", "-"},
		{"off", "stopped", "", "3", "", "-", "-", "-"},
		{"unmade", "no machines", "", "3", "", "-", "-", "-"},
	}

	if !reflect.DeepEqual(rows, want) {
		t.Errorf("the rows are %q, want %q", rows, want)
	}
}

// openedLab is the environment lab on a fake host, which keeps what is set on its project, locked by another host's process with locked.
func openedLab(t *testing.T, locked bool) *env.Env {
	t.Helper()

	var mu sync.Mutex

	config := api.ConfigMap{
		substrate.OwnedKey: "true", "user.virga.schema": env.Schema, "user.virga.topology": "name: lab\nnodes: [{name: node-1}]\n",
		"user.virga.subnet": "10.171.4.0/24", "user.virga.host": "{}",
	}

	node := fake.NewNode(t)
	node.HandleFunc("/1.0/projects/virga-lab", func(r *http.Request) (int, any) {
		mu.Lock()
		defer mu.Unlock()

		if r.Method == http.MethodPut {
			var put api.ProjectPut

			_ = json.NewDecoder(r.Body).Decode(&put)
			config = put.Config
		}

		return http.StatusOK, api.Project{Name: "virga-lab", ProjectPut: api.ProjectPut{Config: config}}
	})

	node.HandleFunc("/1.0/profiles", func(*http.Request) (int, any) { return http.StatusOK, nil })

	if locked {
		node.Handle("/1.0/profiles/virga-lock", api.Profile{Name: "virga-lock", ProfilePut: api.ProfilePut{Config: api.ConfigMap{"user.virga.holder": `{"host":"elsewhere","pid":1}`}}})
	}

	node.AsRemote(t, "projects")

	h, err := substrate.Connect()
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}

	e, err := env.Open(h, "lab")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	return e
}

// requireUse fails the test unless e's use is by command, a test's with test, and none for "".
func requireUse(t *testing.T, what string, e *env.Env, command string, test bool) {
	t.Helper()

	u, err := e.Use()
	if err != nil {
		t.Fatalf("Use: %v", err)
	}

	if command == "" && u != nil || command != "" && (u == nil || u.Command != command || u.Test != test || u.Time.IsZero()) {
		t.Errorf("%s, the use is %+v, want %q by a test %t", what, u, command, test)
	}
}

// changeOf is an operation whose gate is gate and whose two steps do first and second, both done already with done.
func changeOf(gate error, done bool, first, second func(context.Context, *plan.Action) error) op.Intent {
	return op.New(op.Spec[struct{}]{Name: "change", Plan: func(p *plan.Plan, _ *model.Cluster, _ struct{}) {
		p.Gate("g", func(*model.Cluster) error { return gate })

		for _, step := range []plan.Step{{Name: "first", Do: first}, {Name: "second", Do: second}} {
			if done {
				step.Done = func(*model.Cluster) error { return nil }
			}

			p.Step(step)
		}
	}}).With(struct{}{})
}

// runOn is a new run on the environment lab under state.
func runOn(t *testing.T, state string) *engine.Run {
	t.Helper()

	r, err := engine.Start(engine.Options{StateDir: state, Target: &module.Target{Name: "lab", Virtual: true}, Out: t.Output()})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	t.Cleanup(func() { _ = r.Close() })

	return r
}

func TestAnOperationMarksTheEnvironmentAsUsedByHand(t *testing.T) {
	ok := func(context.Context, *plan.Action) error { return nil }

	for name, tc := range map[string]struct {
		dryRun, done bool
		gate         error
		want         string
	}{
		"an operation":           {want: "virga some change"},
		"one with nothing to do": {done: true, want: "go test TestX"},
		"a dry run":              {dryRun: true, want: "go test TestX"},
		"a refusal":              {gate: errors.New("no"), want: "go test TestX"},
	} {
		e := openedLab(t, false)

		err := e.SetUse(&env.Use{Command: "go test TestX", Test: true, Time: time.Now()})
		if err != nil {
			t.Fatalf("SetUse: %v", err)
		}

		err = cli.OperateOn(t.Context(), runOn(t, t.TempDir()), e, engine.Request{Name: "some.change", Intent: changeOf(tc.gate, tc.done, ok, ok), DryRun: tc.dryRun})
		if (err != nil) != (tc.gate != nil) {
			t.Errorf("%s = %v, want a refusal %t", name, err, tc.gate != nil)
		}

		requireUse(t, "after "+name, e, tc.want, tc.want == "go test TestX")
	}
}

func TestAResumeOfATestsOperationLeavesTheClusterTheTests(t *testing.T) {
	ok := func(context.Context, *plan.Action) error { return nil }
	boom := func(context.Context, *plan.Action) error { return errors.New("boom") }

	for name, tc := range map[string]struct {
		use           *env.Use
		first, second func(context.Context, *plan.Action) error
		want          string
	}{
		"of a test's operation":       {&env.Use{Command: "go test TestX", Test: true, Time: time.Now()}, ok, boom, "go test TestX"},
		"of an operation by hand":     {&env.Use{Command: "virga some change", Time: time.Now()}, ok, boom, "virga some change"},
		"of one with no use recorded": {nil, ok, boom, "virga some change"},
	} {
		e := openedLab(t, false)
		state := t.TempDir()

		err := e.SetUse(tc.use)
		if err != nil {
			t.Fatalf("SetUse: %v", err)
		}

		r := runOn(t, state)

		// The harness runs an operation without the command line.
		err = r.Operate(t.Context(), engine.Request{Name: "some.change", Intent: changeOf(nil, false, tc.first, tc.second)})

		records, listErr := r.Records().List()
		if err == nil || listErr != nil || len(records) != 1 {
			t.Fatalf("the first run = %v with the records %v, %v, want an unfinished one", err, records, listErr)
		}

		err = cli.OperateOn(t.Context(), runOn(t, state), e, engine.Request{Name: "some.change", Intent: changeOf(nil, false, ok, ok), Resume: records[0].ID})
		if err != nil {
			t.Errorf("a resume %s = %v, want nil", name, err)
		}

		requireUse(t, "after a resume "+name, e, tc.want, tc.want == "go test TestX")
	}
}

func TestAShellMarksOnlyWhatNoTestUses(t *testing.T) {
	aTests := &env.Use{Command: "go test TestX", Test: true, Time: time.Now()}
	byHand := &env.Use{Command: "virga cluster bootstrap", Time: time.Now()}

	for name, tc := range map[string]struct {
		use    *env.Use
		locked bool
		want   string
	}{
		"on a fresh environment":          {want: "virga env shell"},
		"on what a test left":             {use: aTests, want: "go test TestX"},
		"after an operation":              {use: byHand, want: "virga cluster bootstrap"},
		"while another process holds lab": {locked: true, want: ""},
	} {
		e := openedLab(t, tc.locked)

		err := errors.Join(e.SetUse(tc.use), cli.UsedInShell(e))
		if err != nil {
			t.Fatalf("a shell %s: %v", name, err)
		}

		requireUse(t, "a shell "+name, e, tc.want, tc.use == aTests)
	}
}
