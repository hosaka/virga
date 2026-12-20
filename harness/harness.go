// Package harness is what a scenario drives a virtual cluster with.
package harness

import (
	"cmp"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"hosaka.cc/virga"
	"hosaka.cc/virga/env"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/model"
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
}

// Start takes the environment's lock, restores the layer by its key or builds it, and starts the cluster. It fails the test when any of that fails. The lock is released when the test ends, and the environment stays as the test left it.
func Start(t testing.TB, s virga.Setup, l layer.Layer, _ Bindings) *Cluster {
	t.Helper()

	err := layer.Check(s.Layers, s.Modules)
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

	r, err := runtime.Start(runtime.Options{Out: t.Output(), Modules: s.Modules})
	if err != nil {
		t.Fatal(err)
	}

	c := &Cluster{run: r}

	t.Cleanup(func() {
		err := r.Close()
		if err != nil {
			t.Errorf("closing the run's log: %v", err)
		}
	})

	err = h.SetTrace(substrate.Trace{Wrap: r.Transport, Note: r.Log})
	if err != nil {
		c.fatal(t, err)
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
				t.Errorf("unlocking environment %s: %v", c.env.Name, err)
			}
		})
	}

	if err != nil {
		c.fatal(t, err)
	}

	err = r.StartEnv(t.Context(), c.env)
	if err != nil {
		c.fatal(t, err)
	}

	return c
}

// Check asserts a check on one observation.
func (c *Cluster) Check(t testing.TB, check model.Check) {
	t.Helper()

	m, err := c.run.Observe(t.Context())
	if err != nil {
		c.fatal(t, fmt.Errorf("observing the cluster: %w", err))
	}

	err = check(m)
	if err != nil {
		c.fatal(t, fmt.Errorf("the check doesn't hold: %w", err))
	}
}

// Eventually waits for a check as a wait in a plan does, 5 minutes at most.
func (c *Cluster) Eventually(t testing.TB, check model.Check) {
	t.Helper()

	err := c.run.Wait(t.Context(), plan.Wait{Name: "eventually", Check: check, Deadline: eventuallyDeadline})
	if err != nil {
		c.fatal(t, err)
	}
}

// Env is the cluster's environment.
func (c *Cluster) Env() *env.Env {
	return c.env
}

// fatal fails the test with err and the path of the run's log.
func (c *Cluster) fatal(t testing.TB, err error) {
	t.Helper()
	t.Fatalf("%v\nlog: %s", err, filepath.Join(c.run.Dir, "log"))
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
