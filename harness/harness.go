// Package harness is what a scenario drives a virtual cluster with.
package harness

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"hosaka.cc/virga"
	"hosaka.cc/virga/env"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/release"
	"hosaka.cc/virga/runtime"
	"hosaka.cc/virga/substrate"
	"hosaka.cc/virga/topology"
)

// eventuallyDeadline bounds the wait of Eventually.
const eventuallyDeadline = 5 * time.Minute

// Binding says who carries an operation out. The bindings come with phase 5.
type Binding interface{ binding() }

// Bindings are a scenario's bindings, by operation.
type Bindings map[op.Definition]Binding

// Cluster is a test's virtual cluster.
type Cluster struct {
	env *env.Env
	run *runtime.Run
	out *output
}

// Start takes the environment's lock, restores the layer by its key or builds it, and starts the cluster. It fails the test when any of that fails. The lock is released when the test ends, and the environment stays as the test left it.
func Start(t testing.TB, s virga.Setup, l layer.Layer, _ Bindings) *Cluster {
	t.Helper()

	if l == (layer.Layer{}) {
		t.Fatal("harness.Start needs a layer, cluster.Clustered for one")
	}

	err := s.Topology.CheckModules(names(s.Modules))
	if err != nil {
		t.Fatal(err)
	}

	err = layer.Check(s.Layers, s.Modules)
	if err != nil {
		t.Fatalf("the setup's layers: %v", err)
	}

	found, ok := layer.Find(s.Layers, l.Name())
	if !ok || found != l {
		t.Fatalf("layer %s isn't one of the setup's Layers", l.Name())
	}

	if l == layer.Empty {
		t.Fatal("the machines of layer empty have no system to start. Start from installed or a layer above it")
	}

	o, err := optionsFor(s.Topology)
	if err != nil {
		t.Fatal(err)
	}

	h, err := substrate.Connect()
	if err != nil {
		t.Fatal(err)
	}

	out := &output{w: t.Output()}

	r, err := runtime.Start(runtime.Options{Out: out, Modules: s.Modules})
	if err != nil {
		t.Fatal(err)
	}

	c := &Cluster{run: r, out: out}

	t.Cleanup(func() {
		err := r.Close()
		if err != nil {
			t.Errorf("closing the run's log: %v. log: %s", err, c.logPath())
		}
	})

	err = h.SetTrace(substrate.Trace{Wrap: r.Transport, Note: r.Log})
	if err != nil {
		c.fail(t, err)
	}

	releases := &release.Store{Dir: release.DefaultDir(), Upstream: release.Upstream, Client: &http.Client{Transport: r.Transport(http.DefaultTransport)}}

	w := runtime.Want{
		Name:       o.env,
		Settings:   o.settings,
		Layer:      l.Name(),
		ReuseStale: o.reuseStale,
		Command:    "go test " + t.Name(),
		Layers:     runtime.Layers{Known: s.Layers, Topology: s.Topology, Release: o.release, Store: releases, Code: layer.NewHasher("")},
	}

	c.env, err = r.Ensure(t.Context(), h, w)
	if c.env != nil {
		t.Cleanup(func() {
			err := c.env.Unlock()
			if err != nil {
				t.Errorf("unlocking environment %s: %v. log: %s", c.env.Name, err, c.logPath())
			}
		})
	}

	if errors.Is(err, layer.ErrUnknownCode) {
		err = fmt.Errorf("%w. VIRGA_REUSE_STALE=1 restores a stale snapshot whatever its key", err)
	}

	if err != nil {
		c.fail(t, err)
	}

	err = r.StartEnv(t.Context(), c.env)
	if err != nil {
		c.fail(t, err)
	}

	return c
}

// Check asserts a check on one observation.
func (c *Cluster) Check(t testing.TB, check model.Check) {
	t.Helper()

	restore := c.out.to(t)
	defer restore()

	m, err := c.run.Observe(t.Context())
	if err != nil {
		c.fail(t, fmt.Errorf("observing the cluster: %w", err))
	}

	err = check(m)
	if err != nil {
		c.fail(t, fmt.Errorf("the check doesn't hold: %w", err))
	}
}

// Eventually waits for a check as a wait in a plan does, 5 minutes at most.
func (c *Cluster) Eventually(t testing.TB, check model.Check) {
	t.Helper()

	restore := c.out.to(t)
	defer restore()

	err := c.run.Wait(t.Context(), plan.Wait{Name: "eventually", Check: check, Deadline: eventuallyDeadline})
	if err != nil {
		c.fail(t, err)
	}
}

// Env is the cluster's environment.
func (c *Cluster) Env() *env.Env {
	return c.env
}

// fail prints the diagnosis, unless a wait printed it already, and the shell command, then fails the test with err and the run's log.
func (c *Cluster) fail(t testing.TB, err error) {
	t.Helper()

	if !errors.Is(err, runtime.ErrTimeout) && !errors.Is(err, runtime.ErrStalled) {
		c.diagnose(t.Context())
	}

	if c.env != nil {
		c.run.Say("env", fmt.Sprintf("virga env shell %s opens a shell on its cluster", c.env.Name))
	}

	t.Fatalf("%v\nlog: %s", err, c.logPath())
}

// diagnose prints the diagnosis of the last whole observation, else of one made now, else of the nodes the target knows. A run with no target has nothing to diagnose.
func (c *Cluster) diagnose(ctx context.Context) {
	target := c.run.Target()
	if target == nil {
		return
	}

	last := target.Earlier
	if last == nil {
		last, _ = c.run.Observe(ctx)
	}

	if last == nil {
		last = target.Known()
	}

	c.run.Diagnose(ctx, last)
}

// logPath is the path of the run's log.
func (c *Cluster) logPath() string {
	return filepath.Join(c.run.Dir, "log")
}

// output is the run's writer, each call's lines going to the test that made it.
type output struct {
	mu sync.Mutex
	w  io.Writer
}

// Write writes p to the test the lines go to now.
func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()

	return o.w.Write(p)
}

// to sends the run's lines to t's output until the call returns, then back to the test that called Start.
func (o *output) to(t testing.TB) (restore func()) {
	o.mu.Lock()
	defer o.mu.Unlock()

	before := o.w
	o.w = t.Output()

	return func() {
		o.mu.Lock()
		defer o.mu.Unlock()

		o.w = before
	}
}

// names are the modules' names.
func names(modules []module.Module) []string {
	list := make([]string, 0, len(modules))
	for _, m := range modules {
		list = append(list, m.Name())
	}

	return list
}

// options are what a test run's environment variables ask for.
type options struct {
	env        string // VIRGA_ENV, else the topology's name
	release    string // VIRGA_RELEASE
	settings   env.Settings
	reuseStale bool // VIRGA_REUSE_STALE
}

// optionsFor reads the environment variables of a test run on the topology.
func optionsFor(top *topology.Topology) (options, error) {
	settings, err := env.SettingsFromEnv()
	if err != nil {
		return options{}, err
	}

	o := options{env: cmp.Or(os.Getenv("VIRGA_ENV"), top.Name), release: os.Getenv("VIRGA_RELEASE"), settings: settings}

	value := os.Getenv("VIRGA_REUSE_STALE")
	if value == "" {
		return o, nil
	}

	o.reuseStale, err = strconv.ParseBool(value)
	if err != nil {
		return options{}, fmt.Errorf("VIRGA_REUSE_STALE=%q: %w", value, err)
	}

	return o, nil
}
