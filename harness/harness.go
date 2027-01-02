// Package harness gives a scenario its tools. A scenario is a Go test in the
// virga/ directory of a repository, and the command virga test runs the
// scenarios. A scenario runs on an environment, which is a virtual cluster that
// Virga builds from IncusOS in virtual machines.
//
// A module author writes a scenario to prove that the operations and the checks
// of a module work on a cluster, also after a node fails. The package works on
// an environment and never on a real cluster, so a scenario can't harm a
// cluster that is in use.
//
// Read [Start] first, and then the methods of [Cluster].
//
// # The shape of a scenario
//
// A scenario first calls [Start] with the setup of the virga/ directory and a
// layer:
//
//	c := harness.Start(t, setup, cluster.Clustered, nil)
//
// A layer is the saved state of a whole environment at one point of its build,
// such as the point where the cluster is formed. Start brings the environment
// to that layer, starts the cluster and returns a [Cluster]. Start creates the
// environment when there is none, so a scenario prepares nothing.
//
// The scenario then works on the cluster through the methods of the Cluster:
//
//   - [Cluster.Check] and [Cluster.Eventually] observe the cluster and judge
//     the result with a check, such as [hosaka.cc/virga/cluster.Healthy]. To
//     observe is to read the state of the cluster, which changes nothing.
//   - [Cluster.Status] observes the cluster and returns what the status of a
//     module says of it.
//   - [Cluster.Do] runs an operation, which is a command that changes the
//     cluster, such as virga cluster join. [Cluster.Refused] and
//     [Cluster.Fails] run an operation that must not succeed.
//   - [Cluster.Kill], [Cluster.Start] and [Cluster.Reinstall] do a fault to one
//     node. A fault is something that an operator never does on purpose.
//   - [Cluster.PowerCycle] powers the whole cluster off and on, and
//     [Cluster.Offer] offers the nodes another release of IncusOS.
//   - [Cluster.Probe] starts a probe, which is a small workload that proves
//     that data survived.
//   - [Cluster.Placement] changes which member of the cluster runs what in the
//     OpenTofu code of the repository.
//   - [Cluster.Snapshot] keeps the cluster as a layer of its own, which another
//     scenario starts from.
//   - [Cluster.Target], [Cluster.Exec] and [Cluster.Gateway] reach the cluster
//     for what the other methods don't cover: a request to the Incus API of a
//     node, a command on the machine of a node, and the address of the gateway
//     of the test network.
//   - [Cluster.Records] and [Cluster.RecordedModel] read what Virga saved of
//     the operations that ran on the cluster.
//
// Each of these methods takes the test that calls it as its first argument. In
// a subtest, give the t of the subtest, because the lines that the call prints
// go to the output of that test.
//
// When the scenario ends, the cluster keeps running, so you can look at what
// the scenario left. The next Start brings the environment back to a layer.
//
// # When a call fails
//
// [Start] and the methods of [Cluster] return no error for the scenario to
// handle. A call that can't do its work, or that finds another result than the
// scenario expects, fails the test as t.Fatal does. So make each call on the
// goroutine that runs the test.
//
// Before the test ends, the call prints what helps to find the cause:
//
//   - A diagnosis, which is what every [module.Diagnoser] of the setup found
//     about each node.
//   - The command virga env shell with the name of the environment, which opens
//     a shell on the cluster.
//   - The error, and the path of the log of the run.
//
// # Who carries out an operation
//
// A scenario asks for an operation by its intent, which is the operation with
// its arguments. Usually Virga carries the operation out as its module declares
// it. With [Bindings], a scenario leaves an operation to an external command of
// yours or to a person, and Virga then only makes sure that the operation
// worked. [Command] and [ByHand] make the two kinds of binding.
//
// # Environment variables
//
// [Start] reads these variables, which change what a scenario runs on:
//
//   - VIRGA_ENV is the name of the environment to use. Without it, Start uses
//     the environment that has the name of the topology.
//   - VIRGA_RELEASE is the release of IncusOS to build the cluster on. Without
//     it, an environment keeps the release that it has.
//   - VIRGA_CHANNEL is the channel whose newest release a new environment gets,
//     and stable without it. It counts only when neither VIRGA_RELEASE nor the
//     topology names a release.
//   - VIRGA_POOL is the storage pool for a new environment. Without it, Virga
//     uses a pool of its own.
//   - VIRGA_SECUREBOOT is true or false, and says whether the machines of a new
//     environment get the Secure Boot firmware of Incus. Without it, Virga
//     finds out which firmware works.
//   - VIRGA_REUSE_STALE=1 lets Start restore a layer whose key no longer
//     matches. The flag --reuse-stale of virga test sets it.
//   - VIRGA_REPLACE=1 lets Start replace a cluster that you changed by hand,
//     and delete layers that you took by hand. The flag --replace of virga test
//     sets it.
package harness

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"hosaka.cc/virga"
	"hosaka.cc/virga/harness/probe"
	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/fault"
	"hosaka.cc/virga/internal/harnessenv"
	"hosaka.cc/virga/internal/install"
	"hosaka.cc/virga/internal/layerkey"
	"hosaka.cc/virga/internal/layerset"
	"hosaka.cc/virga/internal/release"
	"hosaka.cc/virga/internal/stagedcopy"
	"hosaka.cc/virga/internal/substrate"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/seam"
	"hosaka.cc/virga/topology"
)

// The deadlines of Eventually's wait and of the two that end Start together, in which the node boots first.
const (
	eventuallyDeadline = 5 * time.Minute
	startDeadline      = 15 * time.Minute
)

// Binding says who carries out an operation in a scenario, in place of the
// operation as its module declares it. There are two kinds: [Command] makes the
// Binding for an external command, and [ByHand] is the Binding for a person.
// Put a Binding into the [Bindings] that [Start] takes.
//
// Only this package can make a Binding, because the method of the interface
// isn't exported.
type Binding interface{ binding() }

// Bindings has the [Binding] of each operation that a scenario binds. The key
// is the operation itself, such as cluster.Remove, and not an intent of it:
//
//	harness.Bindings{cluster.Remove: harness.Command("remove.sh")}
//
// Give the Bindings to [Start]. An operation without an entry runs as its
// module declares it, and nil binds no operation.
//
// A Binding from [Command] counts wherever the scenario runs the operation.
// That is in [Cluster.Do] and [Cluster.Refused], in the build of a layer by
// Start, and in the power-off and the power-on that Start, [Cluster.PowerCycle]
// and [Cluster.Snapshot] run. When the operation builds a layer, the file of
// the command is a part of the key of that layer. [ByHand] counts only in
// Cluster.Do and Cluster.Refused, because nobody waits for a person at the
// other places.
type Bindings map[op.Definition]Binding

func init() {
	harnessenv.Of = func(c any) *env.Env { return c.(*Cluster).env }
}

// Cluster is the cluster of a scenario: an environment that [Start] brought to
// a layer and started. The scenario runs its operations, checks, faults and
// probes through the methods of the Cluster.
//
// Get a Cluster from Start, because the zero value doesn't work. Every method
// but [Cluster.Target], [Cluster.Gateway] and [Cluster.Exec] takes the test
// that calls it. The lines that the call prints go to the output of that test,
// and a call that doesn't work ends that test as t.Fatal does.
type Cluster struct {
	env     *env.Env
	run     *engine.Run
	out     *output
	modules []module.Module
	bind    Bindings
	layers  engine.Layers    // the setup's, with the release store a reinstall installs from
	code    *layerkey.Hasher // which keys a named layer on the test's code

	seam *seam.Manifest

	mu      sync.Mutex
	mirrors []*release.Mirror // what Offer started, closed when the test that called Start ends
}

// Start brings the environment to the layer l, starts its cluster and returns
// the [Cluster] that the scenario works through. Call it first in a scenario.
//
// s is the setup of the virga/ directory, which is the value that its main.go
// gives to [virga.Run]. l is the layer to start from. It must be one of the
// Layers of s, or [layer.Installed], or a layer that [layer.Named] declares on
// one of those. bind says who carries out the operations of the scenario, and
// nil leaves each one to its module.
//
// Start does these things in order:
//
//   - It takes the lock of the environment. If another process holds the lock,
//     Start fails the test.
//   - If there is no environment, it creates one with a virtual machine for
//     each node of the topology of s.
//   - It brings the environment to l. If the environment has a snapshot of l
//     whose key matches, Start restores that snapshot. Otherwise it restores
//     the highest layer below l whose key matches, and builds the layers above
//     it with their operations.
//   - It starts the machines, powers the cluster on and waits until every node
//     is ready.
//
// The key of a layer is a hash of what the layer is built from: the release,
// the topology and the code. So Start builds a layer again after one of them
// changed.
//
// Start never builds a layer from layer.Named. It restores the snapshot that
// [Cluster.Snapshot] took, and fails the test when the environment has none
// whose key matches.
//
// Start also fails the test when you were the last to change the cluster of the
// environment, with an operation or in virga env shell, so that the scenario
// doesn't replace your work. The same is true when Start has to create the
// environment again and that deletes a layer that you took with virga env
// snapshot create. VIRGA_REPLACE=1 lets Start go on in both cases.
//
// When the test t ends, Start releases the lock. The cluster keeps running, and
// the environment stays as the scenario left it. Start fails the test when one
// of its steps fails, and when s or l can't be used.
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

	err = layerset.Check(s.Layers, s.Modules)
	if err != nil {
		t.Fatalf("the setup's layers: %v", err)
	}

	err = engine.CheckSeam(s.Seam, s.Modules)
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

	r, err := engine.Start(o)
	if err != nil {
		t.Fatal(err)
	}

	c := &Cluster{run: r, out: out, modules: s.Modules, bind: bind, code: layerkey.NewHasher(""), seam: s.Seam}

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

	c.layers = engine.Layers{Known: s.Layers, Topology: s.Topology, Release: v.release, Store: releases, Code: c.code, Staged: engine.Staged(s.Seam, o.Dir)}

	w := engine.Want{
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

	err = engine.Interruptible(t.Context(), func(ctx context.Context) (err error) {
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

	err = engine.Interruptible(t.Context(), func(ctx context.Context) error { return r.StartEnv(ctx, c.env) })
	if err != nil {
		c.fail(t, err)
	}

	t.Cleanup(c.closeMirrors)

	return c
}

// options are what Start gives engine.Start for the setup s, its lines going to out. A binding ByHand isn't in them, since nobody waits at a layer's build.
func options(s virga.Setup, bind Bindings, out io.Writer) (engine.Options, error) {
	dir, err := adapterDir(s.Modules)
	if err != nil {
		return engine.Options{}, err
	}

	o := engine.Options{Out: out, Modules: s.Modules, Dir: dir, Seam: s.Seam, Bound: map[op.Definition]engine.Command{}}

	for d, b := range bind {
		by, err := carrierOf(b, nil)
		if err != nil {
			return engine.Options{}, err
		}

		command, ok := by.(engine.Command)
		if ok {
			o.Bound[d] = command
		}
	}

	return o, nil
}

// adapterDir is the directory of the adapter the test is in, where the binary has the relative path of an operation's own command from. Outside an adapter it is "", and an error when an operation of modules has such a command.
func adapterDir(modules []module.Module) (string, error) {
	repo, adapter, err := stagedcopy.Locate("")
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
	if errors.Is(err, layerkey.ErrUnknownCode) || errors.Is(err, layerkey.ErrNoStagedCopy) {
		return fmt.Errorf("%w. VIRGA_REUSE_STALE=1 restores a stale snapshot whatever its key", err)
	}

	return err
}

// Check observes the cluster one time and fails the test if check doesn't hold.
// To observe is to read the state of the cluster into a model, which changes
// nothing on the cluster. check gets the model, and it holds when it returns
// nil.
//
// Give a check of a module, such as [hosaka.cc/virga/cluster.Healthy], or a
// function of your own. A function of your own can also copy values out of the
// model for the rest of the scenario.
//
// Check doesn't wait. Use [Cluster.Eventually] when the cluster needs time to
// get to the state that check asks for.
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

// Status observes the cluster one time and returns what the status of m says of
// it, as the command virga <module> status does. m is a module of the setup,
// such as linstor.Module{}. Status calls the status's Observe, which reads what
// the status needs beyond the observation, and it changes nothing on the
// cluster. It fails the test if the observation or that Observe fails.
//
// The report has the header and the rows of the table, and the lines under it.
// Those end with the differences of m, if m is a [module.Differ].
// [module.Report.Text] returns the texts of the lines with one label.
//
// A status can read what a release offers. To have a release there, offer it
// with [Cluster.Offer] first, as before an update:
//
//	c.Offer(t, to)
//	report := c.Status(t, linstor.Module{})
//	t.Log(report.Text("next update"))
func (c *Cluster) Status(t testing.TB, m module.StatusOwner) module.Report {
	t.Helper()

	restore := c.out.to(t)
	defer restore()

	loaded, err := module.Order(c.modules)
	if err != nil {
		c.fail(t, err)
	}

	observed, err := c.run.Observe(t.Context())
	if err != nil {
		c.fail(t, fmt.Errorf("observing the cluster: %w", err))
	}

	s := m.Status()
	if s.Observe != nil {
		err = s.Observe(t.Context(), c.run.Target(), observed)
		if err != nil {
			c.fail(t, fmt.Errorf("reading what the status needs: %w", err))
		}
	}

	return module.ReportOf(m, observed, loaded)
}

// Differences observes the cluster and returns the lines of every module that is
// a [module.Differ], as virga status shows them under its checks. It returns nil
// when no module has a line. It fails the test if the observation fails.
//
//	if lines := c.Differences(t); len(lines) > 0 {
//		t.Errorf("the cluster differs from the topology: %v", lines)
//	}
func (c *Cluster) Differences(t testing.TB) []module.Line {
	t.Helper()

	restore := c.out.to(t)
	defer restore()

	loaded, err := module.Order(c.modules)
	if err != nil {
		c.fail(t, err)
	}

	observed, err := c.run.Observe(t.Context())
	if err != nil {
		c.fail(t, fmt.Errorf("observing the cluster: %w", err))
	}

	return module.DifferencesOf(loaded, observed)
}

// Eventually waits until check holds, as a wait in the plan of an operation
// does. It observes the cluster again and again, and it returns when check
// holds on one of the models.
//
// Eventually fails the test when check doesn't hold within 5 minutes. It fails
// the test at once when check returns an error that wraps
// [model.ErrWontRecover], because that error says that waiting doesn't help.
func (c *Cluster) Eventually(t testing.TB, check model.Check) {
	t.Helper()

	restore := c.out.to(t)
	defer restore()

	err := c.run.Wait(t.Context(), plan.Wait{Name: "eventually", Check: check, Deadline: eventuallyDeadline})
	if err != nil {
		c.fail(t, err)
	}
}

// Kill stops the virtual machine of node by force, as a power cut does, and
// notes the node as lost. It returns when the machine stopped, and it doesn't
// wait until the other members see that the node is gone.
//
// While a node is lost, Virga doesn't start its machine and doesn't wait for
// it, [Cluster.Offer] leaves it out, and [Cluster.Snapshot] fails the test.
// [Cluster.Start] and [Cluster.Reinstall] bring the node back.
//
// Kill fails the test when the topology has no node of that name.
func (c *Cluster) Kill(t testing.TB, node string) {
	t.Helper()
	c.inflict(t, "kill", node, fault.Kill)
}

// Start powers a node on again that [Cluster.Kill] stopped, with its disks as
// they were. After that, the node is no longer lost. This method starts one
// node. The function [Start] of the package starts a scenario.
//
// Start then waits for the cluster. First it waits until the nodes that aren't
// lost say whether they are a cluster. If they are one, it waits until every
// member that isn't lost reaches every other one. The two waits have 15 minutes
// together. If half of the nodes or more are still lost, Start doesn't wait at
// all, because such a cluster has no quorum.
//
// Start fails the test when node isn't lost, when the topology has no node of
// that name, and when a wait runs out of time.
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

// Reinstall installs IncusOS on node again. It stops the machine of the node,
// puts its root disk, its TPM and its firmware state back to what they were
// before the first install, and installs the release that the other nodes run.
// The data drives of the node stay as they were. After that, the node is no
// longer lost.
//
// The new install isn't part of the cluster. A scenario usually goes on with an
// operation that brings the node in again, such as virga cluster join.
//
// Reinstall fails the test when the other nodes run more than one release, when
// the topology has no node of that name, when the modules give the node another
// interface's name than the environment's nodes have, and when the install
// fails.
func (c *Cluster) Reinstall(t testing.TB, node string) {
	t.Helper()

	o := install.Options{Store: c.layers.Store, Log: c.run.Lines("install"), Wrap: c.run.Transport, Modules: c.modules}

	c.inflict(t, "reinstall", node, func(ctx context.Context, e *env.Env, node string) error {
		return fault.Reinstall(ctx, e, node, o)
	})
}

// Offer offers the nodes the release version of IncusOS, so that an update
// finds it. A virtual cluster stays on the release that it was installed with
// until a scenario offers it another one.
//
// Offer installs nothing. It starts a mirror, which is a server of Virga that
// serves version as the newest release on a channel, and it points each node
// that isn't lost at that mirror and that channel. The operation that updates
// the nodes comes after it:
//
//	c.Offer(t, to)
//	c.Do(t, incusos.Update.With(incusos.UpdateArgs{}))
//
// version must be the newest release on its channel, or a release that Virga
// downloaded while it was the newest. The channel is stable when version can be
// the newest there, and otherwise another channel that lists version.
//
// The mirror serves until the test that called [Start] ends, also when a
// subtest called Offer. Offer fails the test when Virga can't offer version,
// and when a node doesn't take the new mirror.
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

// Probe starts a probe on node and returns it. A probe is a small workload that
// proves that data survived: a container on node with a storage volume, and a
// marker that the probe wrote to the volume and synced to the disk. node must
// be a member of the cluster.
//
// Later in the scenario, for example after a fault or an operation, call
// [probe.Probe.Check] with [probe.MarkerIntact] or [probe.Gone]. A check of the
// probe that doesn't hold fails the test as the methods of the Cluster do.
//
// Probe observes the cluster first. It fails the test when the observation
// fails and when the probe can't start. The package [probe] says what a probe
// needs from the test binary and from the cluster.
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

// Snapshot keeps the cluster as a layer with the name name, so that another
// scenario can start from the state that this scenario made. Such a layer is a
// named layer. Virga never builds it, and a scenario starts from it with a
// layer that [layer.Named] declares:
//
//	c.Snapshot(t, "rejoined")
//
// The other scenario then starts in this way:
//
//	rejoined := layer.Named("rejoined", cluster.Clustered)
//	c := harness.Start(t, setup, rejoined, nil)
//
// The second argument of layer.Named is the layer that the scenario started
// from when it called Snapshot.
//
// Snapshot powers the cluster off, takes a snapshot of every machine, and
// starts the cluster again. Then it deletes the older snapshots of the same
// name on the same layer that have another key. The key of a named layer has
// the code of the test binary in it. So when the tests change, the layer is
// stale, and the scenario that calls Snapshot must run again.
//
// name can have lower-case letters, digits and hyphens, and it starts with a
// letter. It can't be the name of a layer that Virga builds, which are empty,
// installed and the Layers of the setup.
//
// Snapshot fails the test before it stops anything when a node is lost, when
// the test binary can't tell which code it was built from, and when the cluster
// runs from a layer that the setup doesn't build, such as another named layer.
func (c *Cluster) Snapshot(t testing.TB, name string) {
	t.Helper()

	restore := c.out.to(t)
	defer restore()

	code, err := c.code.Tests()
	if err != nil {
		c.fail(t, fmt.Errorf("layer %s: %w, so it can't key a layer", name, err))
	}

	err = engine.Interruptible(t.Context(), func(ctx context.Context) error {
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

// PowerCycle powers the whole cluster off and on again, as the commands virga
// env stop and virga env start do.
//
// If a cluster is formed, PowerCycle runs the power-off of the module that
// implements [op.Power], such as virga cluster poweroff. Then it stops every
// machine that still runs. After that it starts the machines, runs the power-on
// of the same module, and returns when every node is ready. It leaves the
// machine of a lost node off.
//
// PowerCycle fails the test when the power-off or the power-on is refused or
// fails.
func (c *Cluster) PowerCycle(t testing.TB) {
	t.Helper()

	restore := c.out.to(t)
	defer restore()

	err := engine.Interruptible(t.Context(), func(ctx context.Context) error {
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

// Target returns the target of the cluster, which is the cluster as a module
// reaches it. A scenario sends requests of its own through it, for example to
// the Incus API of a node:
//
//	target := c.Target()
//	srv, err := target.Incus(ctx, "https://"+target.Addresses["node-1"])
//
// The target reaches each node at the node's own address, and it presents the
// client certificate of the environment. Target sends no request, and each call
// returns a new target.
func (c *Cluster) Target() *module.Target {
	return engine.ForEnv(c.env)
}

// Gateway returns the address of the gateway of the cluster's test network,
// such as 10.171.0.1. It is the first address of the subnet that the nodes are
// in, and the host of the environment answers on it.
func (c *Cluster) Gateway() netip.Addr {
	return c.env.Gateway()
}

// Exec runs the command argv on the machine of node and returns what the
// command wrote to its standard output. argv has the program and its arguments,
// and no shell reads it. The command runs in IncusOS itself, and not in an
// instance of the cluster.
//
// If the command exits with another code than 0, Exec returns the output with
// an error that has the exit code and what the command wrote to its standard
// error. Exec also returns an error when the machine doesn't run. ctx ends the
// wait for the command.
func (c *Cluster) Exec(ctx context.Context, node string, argv ...string) (string, error) {
	return c.env.Machine(node).Exec(ctx, argv...)
}

// Record says which operation Virga carried out on the cluster of a scenario.
// Virga saves a record of each operation, and Records of the Cluster returns
// them.
type Record struct {
	// ID is the id of the operation, such as "20261219-101530-1a2b3c4d".
	// The command virga operation show takes it.
	ID string

	// Operation is the name of the operation after the name of its module,
	// such as "cluster.poweron".
	Operation string
}

// Records returns the records of the operations that Virga carried out on this
// cluster, the newest first. An operation that a scenario ran with [Cluster.Do]
// is among them, and so are the operations that the harness ran itself, such as
// the power-on of [Cluster.PowerCycle]. It returns nil when the cluster has no
// record.
func (c *Cluster) Records(t testing.TB) []Record {
	t.Helper()

	list, err := c.run.Records().List()
	if err != nil {
		c.failCall(t, err)
	}

	var records []Record

	for _, rec := range list {
		if rec.Cluster == c.run.Target().ID {
			records = append(records, Record{ID: rec.ID, Operation: rec.Operation})
		}
	}

	return records
}

// RecordedModel returns the model that Virga saved with the record id, which is
// the model that the operation planned from. A scenario reads from it what the
// cluster was like when the operation started.
func (c *Cluster) RecordedModel(t testing.TB, id string) *model.Cluster {
	t.Helper()

	m, err := c.run.Records().Model(id, module.Codec(c.modules))
	if err != nil {
		c.failCall(t, err)
	}

	return m
}

// named is the named layer l as Ensure wants it: the layer it is taken on and the test's code, none when the test can't tell it, which only VIRGA_REUSE_STALE gets past.
func (c *Cluster) named(l layer.Layer) (*engine.Named, error) {
	below, _ := l.Below()

	code, err := c.code.Tests()
	if err != nil && !errors.Is(err, layerkey.ErrUnknownCode) {
		return nil, fmt.Errorf("layer %s: %w", l.Name(), err)
	}

	return &engine.Named{Below: below.Name(), Code: code}, nil
}

// fail prints the diagnosis, unless a wait printed it already, and the shell command, then fails the test with err and the run's log.
func (c *Cluster) fail(t testing.TB, err error) {
	t.Helper()

	if !errors.Is(err, engine.ErrTimeout) && !errors.Is(err, engine.ErrStalled) {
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
	found, ok := layerset.Find(known, l.Name())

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
