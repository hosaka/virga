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
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"hosaka.cc/virga"
	"hosaka.cc/virga/env"
	"hosaka.cc/virga/fault"
	"hosaka.cc/virga/harness/probe"
	"hosaka.cc/virga/install"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/release"
	"hosaka.cc/virga/runtime"
	"hosaka.cc/virga/seam"
	"hosaka.cc/virga/substrate"
	"hosaka.cc/virga/topology"
)

// The deadlines of Eventually's wait and of the two that end Start together, in which the node boots first.
const (
	eventuallyDeadline = 5 * time.Minute
	startDeadline      = 15 * time.Minute
)

// Binding says who carries an operation out: Command, ByHand, or none for the operation as its spec declares it.
type Binding interface{ binding() }

// Bindings are a scenario's bindings, by operation. Those that are a Command hold in a layer's build, PowerCycle and Snapshot too, where a ByHand is none.
type Bindings map[op.Definition]Binding

// Cluster is a test's virtual cluster.
type Cluster struct {
	env     *env.Env
	run     *runtime.Run
	out     *output
	modules []module.Module
	bind    Bindings
	layers  runtime.Layers // the setup's, with the release store a reinstall installs from
	code    *layer.Hasher  // which keys a named layer on the test's code

	seam *seam.Manifest

	mu      sync.Mutex
	mirrors []*release.Mirror // what Offer started, closed when the test that called Start ends
}

// Start takes the environment's lock, restores the layer by its key or builds it, and starts the cluster. A named layer is restored by its whole key and never built. It fails the test when any of that fails. The lock is released when the test ends, and the environment stays as the test left it.
func Start(t testing.TB, s virga.Setup, l layer.Layer, bind Bindings) *Cluster {
	t.Helper()

	if l == (layer.Layer{}) {
		t.Fatal("harness.Start needs a layer, cluster.Clustered for one")
	}

	s.Topology = s.Topology.WithoutHardware()

	err := s.Topology.CheckModules(names(s.Modules))
	if err != nil {
		t.Fatal(err)
	}

	err = layer.Check(s.Layers, s.Modules)
	if err != nil {
		t.Fatalf("the setup's layers: %v", err)
	}

	err = runtime.CheckSeam(s.Seam, s.Modules)
	if err != nil {
		t.Fatal(err)
	}

	below, _ := l.Below()

	switch {
	case l.IsNamed() && !listed(s.Layers, below):
		t.Fatalf("layer %s is taken on layer %s, which isn't one of the setup's Layers", l.Name(), below.Name())
	case !l.IsNamed() && !listed(s.Layers, l):
		t.Fatalf("layer %s isn't one of the setup's Layers", l.Name())
	}

	if l == layer.Empty {
		t.Fatal("the machines of layer empty have no system to start. Start from installed or a layer above it")
	}

	v, err := variablesFor(s.Topology)
	if err != nil {
		t.Fatal(err)
	}

	out := &output{w: t.Output()}

	o, err := options(s, bind, out)
	if err != nil {
		t.Fatal(err)
	}

	h, err := substrate.Connect()
	if err != nil {
		t.Fatal(err)
	}

	r, err := runtime.Start(o)
	if err != nil {
		t.Fatal(err)
	}

	c := &Cluster{run: r, out: out, modules: s.Modules, bind: bind, code: layer.NewHasher(""), seam: s.Seam}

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

	releases := &release.Store{
		Dir:      release.DefaultDir(),
		Upstream: release.Upstream,
		Client:   &http.Client{Transport: r.Transport(http.DefaultTransport)},
		Channel:  v.channel,
	}

	c.layers = runtime.Layers{Known: s.Layers, Topology: s.Topology, Release: v.release, Store: releases, Code: c.code, Staged: runtime.Staged(s.Seam, o.Dir)}

	w := runtime.Want{
		Name:       v.env,
		Settings:   v.settings,
		Layer:      l.Name(),
		ReuseStale: v.reuseStale,
		Test:       true,
		Replace:    v.replace,
		Command:    "go test " + t.Name(),
		Layers:     c.layers,

		FindSecureBoot: v.findSecureBoot,
	}

	if l.IsNamed() {
		w.Named, err = c.named(l)
		if err != nil {
			c.fail(t, err)
		}
	}

	err = runtime.Interruptible(t.Context(), func(ctx context.Context) (err error) {
		c.env, err = r.Ensure(ctx, h, w)

		return err
	})
	if c.env != nil {
		t.Cleanup(func() {
			err := c.env.Unlock()
			if err != nil {
				t.Errorf("unlocking environment %s: %v. log: %s", c.env.Name, err, c.logPath())
			}
		})
	}

	if err != nil {
		c.fail(t, reuseHint(err))
	}

	err = runtime.Interruptible(t.Context(), func(ctx context.Context) error { return r.StartEnv(ctx, c.env) })
	if err != nil {
		c.fail(t, err)
	}

	t.Cleanup(c.closeMirrors)

	return c
}

// options are what Start gives runtime.Start for the setup s, its lines going to out. A binding ByHand isn't in them, since nobody waits at a layer's build.
func options(s virga.Setup, bind Bindings, out io.Writer) (runtime.Options, error) {
	dir, err := adapterDir(s.Modules)
	if err != nil {
		return runtime.Options{}, err
	}

	o := runtime.Options{Out: out, Modules: s.Modules, Dir: dir, Seam: s.Seam, Bound: map[op.Definition]runtime.Command{}}

	for d, b := range bind {
		by, err := carrierOf(b, nil)
		if err != nil {
			return runtime.Options{}, err
		}

		command, ok := by.(runtime.Command)
		if ok {
			o.Bound[d] = command
		}
	}

	return o, nil
}

// adapterDir is the directory of the adapter the test is in, where the binary has the relative path of an operation's own command from. Outside an adapter it is "", and an error when an operation of modules has such a command.
func adapterDir(modules []module.Module) (string, error) {
	repo, adapter, err := seam.Locate("")
	if err == nil {
		return filepath.Join(repo, adapter), nil
	}

	for _, m := range modules {
		owner, ok := m.(op.Owner)
		if !ok {
			continue
		}

		for _, d := range owner.Operations() {
			if d.Command() != "" && !filepath.IsAbs(d.Command()) {
				return "", fmt.Errorf("the command %s of %s.%s is from the adapter's directory: %w", d.Command(), m.Name(), d.Name(), err)
			}
		}
	}

	return "", nil
}

// reuseHint is err of Ensure, with what gets past it when the layer has no key.
func reuseHint(err error) error {
	if errors.Is(err, layer.ErrUnknownCode) || errors.Is(err, layer.ErrNoStagedCopy) {
		return fmt.Errorf("%w. VIRGA_REUSE_STALE=1 restores a stale snapshot whatever its key", err)
	}

	return err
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

// Kill stops the node's machine by force, as a power cut does, and records it as lost, SPEC 5.9.
func (c *Cluster) Kill(t testing.TB, node string) {
	t.Helper()
	c.inflict(t, "kill", node, fault.Kill)
}

// Start powers a killed node on again with its disks as they were, and it is no longer lost, then waits until every member reaches the others, or until each node says it isn't clustered, SPEC 5.9.
func (c *Cluster) Start(t testing.TB, node string) {
	t.Helper()
	c.inflict(t, "start", node, fault.Start)
	c.waitForPeers(t)
}

// waitForPeers waits until every member but the nodes that are lost reaches the others, once the nodes say that they are a cluster. When they are none it returns, and with half of the nodes or more lost at once, since a cluster has no quorum then.
func (c *Cluster) waitForPeers(t testing.TB) {
	t.Helper()

	restore := c.out.to(t)
	defer restore()

	lost, err := c.env.Lost()
	if err != nil {
		c.fail(t, err)
	}

	if 2*len(lost) >= len(c.env.Topology.Nodes) {
		return
	}

	var nodes []string

	for _, n := range c.env.Topology.Nodes {
		if !slices.Contains(lost, n.Name) {
			nodes = append(nodes, n.Name)
		}
	}

	end := time.Now().Add(startDeadline)

	clustered, err := c.run.Formed(t.Context(), nodes, startDeadline)
	if err != nil {
		c.fail(t, err)
	}

	if !clustered {
		return
	}

	w := plan.PeersWait(lost...)
	w.Deadline = time.Until(end).Round(time.Millisecond)

	err = c.run.Wait(t.Context(), w)
	if err != nil {
		c.fail(t, err)
	}
}

// Reinstall installs the node again from its empty snapshot, its data drives as they were, and it is no longer lost, SPEC 5.9.
func (c *Cluster) Reinstall(t testing.TB, node string) {
	t.Helper()

	o := install.Options{Store: c.layers.Store, Log: c.run.Lines("install"), Wrap: c.run.Transport, Modules: c.modules}

	c.inflict(t, "reinstall", node, func(ctx context.Context, e *env.Env, node string) error {
		return fault.Reinstall(ctx, e, node, o)
	})
}

// Offer has a mirror serve the release as the newest on its channel, stable before any other, and moves each node that isn't lost to it, SPEC 5.3. The mirror serves until the test that called Start ends.
func (c *Cluster) Offer(t testing.TB, version string) {
	t.Helper()

	restore := c.out.to(t)
	defer restore()

	o := install.Options{Store: c.layers.Store, Log: c.run.Lines("install"), Wrap: c.run.Transport}

	// A mirror offered in a subtest serves on after it, until closeMirrors.
	m, err := install.Offer(context.WithoutCancel(t.Context()), c.env, o, version)
	if err != nil {
		c.fail(t, fmt.Errorf("offering release %s: %w", version, err))
	}

	c.mu.Lock()
	c.mirrors = append(c.mirrors, m)
	c.mu.Unlock()

	c.run.Say("release", fmt.Sprintf("release %s: offered to every node on channel %s", version, m.Channel()))
}

// closeMirrors stops every mirror Offer started.
func (c *Cluster) closeMirrors() {
	c.mu.Lock()
	defer c.mu.Unlock()

	for _, m := range c.mirrors {
		_ = m.Close()
	}

	c.mirrors = nil
}

// inflict does the fault f to node and says it did, or fails the test.
func (c *Cluster) inflict(t testing.TB, name, node string, f func(ctx context.Context, e *env.Env, node string) error) {
	t.Helper()

	restore := c.out.to(t)
	defer restore()

	err := f(t.Context(), c.env, node)
	if err != nil {
		c.fail(t, fmt.Errorf("fault %s %s: %w", name, node, err))
	}

	c.run.Say("fault", fmt.Sprintf("fault %s %s: done", name, node))
}

// Probe starts a probe on node, with its marker written and synced. A check of it that doesn't hold fails the test as the cluster's own calls do.
func (c *Cluster) Probe(t testing.TB, node string) *probe.Probe {
	t.Helper()

	restore := c.out.to(t)
	defer restore()

	m, err := c.run.Observe(t.Context())
	if err != nil {
		c.fail(t, fmt.Errorf("observing the cluster: %w", err))
	}

	p, err := probe.StartWithFail(t.Context(), c.run.Target(), m, node, c.failCall)
	if err != nil {
		c.fail(t, fmt.Errorf("starting a probe on %s: %w", node, err))
	}

	c.run.Say("probe", fmt.Sprintf("probe %s on %s: started, its marker written and synced", p.Instance, node))

	return p
}

// Snapshot stops the cluster, keeps it as the named layer, keyed by this test binary's code, deletes the snapshots of the name on the same layer that have another key, and starts the cluster again. It fails the test before anything stops when the cluster runs from a layer the setup doesn't build, such as a named one.
func (c *Cluster) Snapshot(t testing.TB, name string) {
	t.Helper()

	restore := c.out.to(t)
	defer restore()

	code, err := c.code.Tests()
	if err != nil {
		c.fail(t, fmt.Errorf("layer %s: %w, so it can't key a layer", name, err))
	}

	err = runtime.Interruptible(t.Context(), func(ctx context.Context) error {
		err := c.run.SnapshotLayer(ctx, c.env, c.layers, name, code)
		if err != nil {
			return err
		}

		return c.run.StartEnv(ctx, c.env)
	})
	if err != nil {
		c.fail(t, err)
	}
}

// PowerCycle powers the cluster off and on again, as virga env stop and virga env start do.
func (c *Cluster) PowerCycle(t testing.TB) {
	t.Helper()

	restore := c.out.to(t)
	defer restore()

	err := runtime.Interruptible(t.Context(), func(ctx context.Context) error {
		err := c.run.StopEnv(ctx, c.env, false)
		if err != nil {
			return err
		}

		return c.run.StartEnv(ctx, c.env)
	})
	if err != nil {
		c.fail(t, err)
	}
}

// Env is the cluster's environment.
func (c *Cluster) Env() *env.Env {
	return c.env
}

// named is the named layer l as Ensure wants it: the layer it is taken on and the test's code, none when the test can't tell it, which only VIRGA_REUSE_STALE gets past.
func (c *Cluster) named(l layer.Layer) (*runtime.Named, error) {
	below, _ := l.Below()

	code, err := c.code.Tests()
	if err != nil && !errors.Is(err, layer.ErrUnknownCode) {
		return nil, fmt.Errorf("layer %s: %w", l.Name(), err)
	}

	return &runtime.Named{Below: below.Name(), Code: code}, nil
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

// failCall is fail for a call the harness doesn't make itself, such as a probe's check, its lines going to t.
func (c *Cluster) failCall(t testing.TB, err error) {
	t.Helper()

	restore := c.out.to(t)
	defer restore()

	c.fail(t, err)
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

// listed reports whether l is one of known or the engine's.
func listed(known []layer.Layer, l layer.Layer) bool {
	found, ok := layer.Find(known, l.Name())

	return ok && found == l
}

// names are the modules' names.
func names(modules []module.Module) []string {
	list := make([]string, 0, len(modules))
	for _, m := range modules {
		list = append(list, m.Name())
	}

	return list
}

// variables are what a test run's environment variables ask for.
type variables struct {
	env        string // VIRGA_ENV, else the topology's name
	release    string // VIRGA_RELEASE
	channel    string // VIRGA_CHANNEL
	settings   env.Settings
	reuseStale bool // VIRGA_REUSE_STALE
	replace    bool // VIRGA_REPLACE

	findSecureBoot bool // VIRGA_SECUREBOOT is unset
}

// variablesFor reads the environment variables of a test run on the topology.
func variablesFor(top *topology.Topology) (variables, error) {
	settings, err := env.SettingsFromEnv()
	if err != nil {
		return variables{}, err
	}

	v := variables{
		env:      cmp.Or(os.Getenv("VIRGA_ENV"), top.Name),
		release:  os.Getenv("VIRGA_RELEASE"),
		channel:  os.Getenv("VIRGA_CHANNEL"),
		settings: settings,

		findSecureBoot: !env.SecureBootGiven(),
	}

	err = env.CheckName(v.env)
	if err != nil {
		return variables{}, err
	}

	v.reuseStale, err = boolVariable("VIRGA_REUSE_STALE")
	if err != nil {
		return variables{}, err
	}

	v.replace, err = boolVariable("VIRGA_REPLACE")
	if err != nil {
		return variables{}, err
	}

	return v, nil
}

// boolVariable is the yes or no of the environment variable name, false when it's unset or empty.
func boolVariable(name string) (bool, error) {
	value := os.Getenv(name)
	if value == "" {
		return false, nil
	}

	yes, err := strconv.ParseBool(value)
	if err != nil {
		return false, fmt.Errorf("%s=%q: %w", name, value, err)
	}

	return yes, nil
}
