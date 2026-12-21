//go:build system

package system

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	goruntime "runtime"
	"slices"
	"strings"
	"testing"
	"time"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga"
	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/env"
	"hosaka.cc/virga/fault"
	"hosaka.cc/virga/harness"
	"hosaka.cc/virga/harness/probe"
	"hosaka.cc/virga/install"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/runtime"
	"hosaka.cc/virga/topology"
)

// personDeadline is how long the person by hand waits for the test to wait on them.
const personDeadline = 10 * time.Minute

// removeNode1 is the removal of node-1 the scenario asks for.
var removeNode1 = cluster.Remove.With(cluster.RemoveArgs{Member: "node-1"})

// loseTest is the environment TestLoseANode's parts share, each working on what the ones before it left.
type loseTest struct {
	name  string
	setup virga.Setup
	c     *harness.Cluster // the plan's, which its steps share
	probe *probe.Probe     // on node-2, which survives
	own   *probe.Probe     // on node-1, which is lost
}

// step is a part of a scenario, a subtest.
type step struct {
	name string
	run  func(t *testing.T)
}

func TestLoseANode(t *testing.T) {
	n := name(t)
	top := topology.Reference()
	top.Name = n

	t.Setenv("VIRGA_ENV", n)

	l := &loseTest{name: n, setup: virga.Setup{Modules: modules(), Layers: []layer.Layer{cluster.Clustered}, Topology: top}}

	runSteps(t, []step{
		{"plan", l.plan},
		{"command", l.command},
		{"by hand", l.byHand},
		{"env start", l.envStart},
	})
}

// plan loses node-1, removes it, rebuilds it and joins it again, with the cluster harness.Start gives, then keeps the cluster as a named layer.
func (l *loseTest) plan(t *testing.T) {
	l.c = harness.Start(t, l.setup, cluster.Clustered, nil)

	runSteps(t, []step{
		{"probe", l.startProbes},
		{"kill", l.kill},
		{"answers", l.answers},
		{"fails", l.fails},
		{"remove", l.remove},
		{"reinstall", l.reinstall},
		{"rejoin", l.rejoin},
		{"marker", l.marker},
		{"named", l.named},
	})
}

func (l *loseTest) startProbes(t *testing.T) {
	l.probe = l.c.Probe(t, "node-2")
	l.own = l.c.Probe(t, "node-1")

	l.probe.Check(t, probe.MarkerIntact)
	l.own.Check(t, probe.MarkerIntact)
}

func (l *loseTest) kill(t *testing.T) {
	l.c.Kill(t, "node-1")
	killed := time.Now()

	l.c.Eventually(t, cluster.MemberIs("node-1", cluster.Offline))

	t.Logf("SETTLED: node-1 was Offline %s after its kill", time.Since(killed).Round(time.Second))

	l.requireLost(t, "node-1")
}

func (l *loseTest) answers(t *testing.T) {
	l.c.Start(t, "node-1")
	l.c.Eventually(t, cluster.MemberIs("node-1", cluster.Online))

	err := l.c.Refused(t, removeNode1)
	if !strings.Contains(err.Error(), "Online") {
		t.Fatalf("the removal of node-1 that answers is refused with %v, want a refusal that says it is Online", err)
	}

	err = fault.Start(t.Context(), l.c.Env(), "node-1")
	if err == nil || !strings.Contains(err.Error(), "node-1") || !strings.Contains(err.Error(), "isn't lost") {
		t.Fatalf("fault.Start of node-1 that runs = %v, want an error that says node-1 isn't lost", err)
	}
}

func (l *loseTest) fails(t *testing.T) {
	l.requireDiagnosed(t, recording(t, func(tb testing.TB) { l.c.Check(tb, cluster.MemberIs("node-1", cluster.Offline)) }), "node-1")
}

// requireDiagnosed checks that the call r recorded failed naming what and the run's log, after a diagnosis and the command that opens a shell.
func (l *loseTest) requireDiagnosed(t *testing.T, r *recorder, what string) {
	t.Helper()

	_, log, named := strings.Cut(r.failed, "\nlog: ")
	if !named || !strings.Contains(r.failed, what) {
		t.Fatalf("the call failed with %q, want it to name %s and the run's log", r.failed, what)
	}

	_, err := os.Stat(log)
	if err != nil {
		t.Fatalf("the run's log the failure names: %v", err)
	}

	out := r.out.String()
	diagnosed := slices.ContainsFunc(strings.Split(out, "\n"), func(line string) bool { return strings.HasPrefix(line, "diagnosis of ") })

	if !diagnosed || !hasLine(out, "virga env shell "+l.name+" opens a shell on its cluster") {
		t.Fatalf("the failed call printed %q, want a diagnosis and the command that opens a shell", out)
	}
}

func (l *loseTest) remove(t *testing.T) {
	lose(t, l.c)
	recordModel(t, l.config(), "lost.json")

	t.Logf("SETTLED: the trust store, read through node-2, has a certificate named node-1 before its removal: %t", l.trusted(t, "node-1"))

	out := printed(t, func(tb testing.TB) { l.c.Do(tb, removeNode1) })

	lines := strings.Split(out, "\n")
	first := slices.IndexFunc(lines, func(line string) bool { return strings.HasPrefix(line, "step ") })
	ref := "default/" + l.own.Instance

	for _, note := range []string{
		"note " + ref + " loses its data on pool " + l.own.Pool,
		"note custom volume " + ref + " loses its data on pool " + l.own.Pool,
	} {
		i := slices.Index(lines, note)
		if i < 0 || first < 0 || i > first {
			t.Fatalf("the removal printed %q, want the line %q before its first step", out, note)
		}
	}

	l.c.Eventually(t, cluster.Healthy)
	recordModel(t, l.config(), "removed.json")
}

func (l *loseTest) reinstall(t *testing.T) {
	begun := time.Now()
	l.c.Reinstall(t, "node-1")
	took := time.Since(begun)

	err := install.Ready(t.Context(), l.c.Env(), "node-1", nil)
	if err != nil {
		t.Fatalf("node-1 after its reinstall: %v", err)
	}

	l.requireLost(t)
	l.c.Check(t, notMember("node-1"))

	t.Logf("SETTLED: the reinstall of node-1 took %s", took.Round(time.Second))
}

func (l *loseTest) rejoin(t *testing.T) {
	u := l.c.Fails(t, cluster.Join.With(cluster.JoinArgs{Node: "node-1"}))

	for _, want := range []string{"--wipe node-1:data", ":import-pool"} {
		if !strings.Contains(u.Err.Error(), want) {
			t.Fatalf("the join over the old pool failed with %v, want an error that offers %q", u.Err, want)
		}
	}

	u.Resume(t, cluster.Join.With(cluster.JoinArgs{Node: "node-1", Wipe: []string{"node-1:data"}}))
	l.c.Eventually(t, cluster.Healthy)
}

func (l *loseTest) marker(t *testing.T) {
	if l.probe.Node != "node-2" {
		t.Fatalf("the probe that survives is on %s, want node-2", l.probe.Node)
	}

	l.probe.Check(t, probe.MarkerIntact)

	// On plain ZFS node-1's own data went with the wipe.
	l.own.Check(t, probe.Gone)

	l.requireDiagnosed(t, recording(t, func(tb testing.TB) { l.own.Check(tb, probe.MarkerIntact) }), l.own.Instance)
}

// named takes the rejoined cluster as a named layer and starts from it, keyed by this binary's code both times.
func (l *loseTest) named(t *testing.T) {
	l.c.Snapshot(t, "rejoined")

	c := harness.Start(t, l.setup, layer.Named("rejoined", cluster.Clustered), nil)

	log := newestLog(t)
	if !strings.Contains(log, "layer rejoined: restored") || strings.Contains(log, ": building") {
		t.Fatal("the log of harness.Start has no line that rejoined is restored, or one that a layer is building")
	}

	c.Check(t, cluster.Healthy)
}

// command removes node-1 again with the removal bound to the test script.
func (l *loseTest) command(t *testing.T) {
	c := harness.Start(t, l.setup, cluster.Clustered, harness.Bindings{cluster.Remove: harness.Command("testdata/remove.sh")})

	if !strings.Contains(newestLog(t), "layer clustered: restored") {
		t.Fatal("the log of harness.Start has no line that clustered is restored")
	}

	lose(t, c)
	out := printed(t, func(tb testing.TB) { c.Do(tb, removeNode1) })

	for _, want := range []string{
		"command testdata/remove.sh: removing node-1 from " + l.name + " for cluster.remove on a virtual cluster",
		"post node-1 isn't a member: ok",
	} {
		if !hasLine(out, want) {
			t.Fatalf("the removal by the script printed %q, want the line %q", out, want)
		}
	}

	c.Eventually(t, cluster.Healthy)
	l.requireLost(t, "node-1")
}

// byHand removes node-1 again with the removal bound to a person, whom a goroutine plays.
func (l *loseTest) byHand(t *testing.T) {
	c := harness.Start(t, l.setup, cluster.Clustered, harness.Bindings{cluster.Remove: harness.ByHand})

	value, ok := projectConfig(t, l.name)["user.virga.lost"]
	if ok {
		t.Fatalf("after the restore user.virga.lost is %q, want it gone", value)
	}

	code, stdout, stderr := l.virga(t, "env", "continue", l.name)
	if code != 2 || !strings.Contains(stderr, "no test waits") {
		t.Fatalf("env continue with no test waiting = %d, %q, %q, want 2 and no test waits", code, stdout, stderr)
	}

	code, stdout, stderr = l.virga(t, "env", "shell", l.name, "--", "sh", "-c", `echo "$INCUS_CONF"; incus remote get-default; exit 3`)

	lines := strings.Split(stdout, "\n")
	if code != 3 || len(lines) < 2 || lines[0] == "" || lines[1] != l.name {
		t.Fatalf("env shell -- sh = %d, %q, %q, want 3, INCUS_CONF and remote %s", code, stdout, stderr, l.name)
	}

	_, err := os.Stat(lines[0])
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the shell's INCUS_CONF %s after it exited 3: %v, want it gone", lines[0], err)
	}

	lose(t, c)

	server := raw(t)
	ended := make(chan struct{})
	person := make(chan error, 1)

	go func() { person <- l.person(t, server, ended) }()

	r := recording(t, func(tb testing.TB) { c.Do(tb, removeNode1) })
	close(ended)

	err = <-person
	if err != nil {
		t.Fatalf("the person: %v. The removal: %s", err, cmp.Or(r.failed, "done"))
	}

	if r.failed != "" {
		t.Fatal(r.failed)
	}

	out := r.out.String()

	for _, want := range []string{"check first: node-1 is lost", "1. remove node-1", "then Virga checks:", "by hand: done"} {
		if !strings.Contains(out, want) {
			t.Fatalf("the removal by hand printed %q, want %q", out, want)
		}
	}

	value, ok = projectConfig(t, l.name)["user.virga.continue"]
	if ok {
		t.Fatalf("after the removal by hand user.virga.continue is %q, want it gone", value)
	}

	c.Eventually(t, cluster.Healthy)
	l.requireLost(t, "node-1")
}

// person waits until the test waits on them, removes node-1 with incus in virga env shell and runs virga env continue, after a removal that failed too. It gives up once ended is closed or after personDeadline.
func (l *loseTest) person(t *testing.T, server incus.InstanceServer, ended <-chan struct{}) (err error) {
	// Logged at once, since the removal may still wait.
	defer func() {
		if err != nil {
			t.Logf("the person: %v", err)
		}
	}()

	err = l.awaitPause(server, ended)
	if err != nil {
		return err
	}

	code, stdout, stderr := l.virga(t, "env", "shell", l.name, "--", "incus", "cluster", "remove", "--force", "--yes", l.name+":node-1")
	if code != 0 {
		err = fmt.Errorf("env shell -- incus cluster remove = %d, %q, %q, want 0", code, stdout, stderr)
	}

	// So the removal fails on its postconditions rather than waiting.
	code, stdout, stderr = l.virga(t, "env", "continue", l.name)
	if code != 0 {
		err = errors.Join(err, fmt.Errorf("env continue = %d, %q, %q, want 0", code, stdout, stderr))
	}

	return err
}

// awaitPause waits until user.virga.continue is waiting. It gives up once ended is closed or after personDeadline.
func (l *loseTest) awaitPause(server incus.InstanceServer, ended <-chan struct{}) error {
	deadline := time.After(personDeadline)
	tick := time.NewTicker(time.Second)

	defer tick.Stop()

	for {
		p, _, err := server.GetProject(env.ProjectName(l.name))
		if err != nil {
			return err
		}

		if p.Config["user.virga.continue"] == "waiting" {
			return nil
		}

		select {
		case <-ended:
			return errors.New("the removal ended before it waited for virga env continue")
		case <-deadline:
			return fmt.Errorf("user.virga.continue isn't waiting within %s, the project's keys are %v", personDeadline, slices.Sorted(maps.Keys(p.Config)))
		case <-tick.C:
		}
	}
}

// envStart stops and starts the environment by hand left with node-1 lost.
func (l *loseTest) envStart(t *testing.T) {
	requireUnlocked(t, l.name)

	code, stdout, stderr := l.virga(t, "env", "stop", l.name)
	if code != 0 {
		t.Fatalf("env stop = %d, %q, %q, want 0", code, stdout, stderr)
	}

	code, stdout, stderr = l.virga(t, "env", "start", l.name)
	if code != 0 || !strings.Contains(stdout, "left down, lost: node-1") {
		t.Fatalf("env start = %d, %q, %q, want 0 and node-1 left down", code, stdout, stderr)
	}

	machine, _, err := raw(t).UseProject(env.ProjectName(l.name)).GetInstance("node-1")
	if err != nil || machine.StatusCode == api.Running {
		t.Fatalf("node-1's machine after env start: %v, %v, want it not running", machine, err)
	}

	m, err := module.Observe(t.Context(), runtime.ForEnv(open(t, l.name)), l.setup.Modules)
	if err != nil {
		t.Fatalf("observing the cluster: %v", err)
	}

	err = cluster.Healthy(m)
	if err != nil {
		t.Fatalf("the cluster after env start isn't healthy: %v", err)
	}
}

// requireLost checks that env show lists nodes as lost, and no other.
func (l *loseTest) requireLost(t *testing.T, nodes ...string) {
	t.Helper()

	code, stdout, stderr := l.virga(t, "env", "show", l.name, "--format", "json")
	if code != 0 {
		t.Fatalf("env show = %d, %q, want 0", code, stderr)
	}

	var doc struct {
		Lost []string `json:"lost"`
	}

	err := json.Unmarshal([]byte(stdout), &doc)
	if err != nil {
		t.Fatalf("env show --format json: %v", err)
	}

	if !slices.Equal(doc.Lost, nodes) {
		t.Fatalf("env show lists %q as lost, want %q", doc.Lost, nodes)
	}
}

// trusted reports whether the cluster's trust store, read through node-2, has a certificate named name.
func (l *loseTest) trusted(t *testing.T, name string) bool {
	t.Helper()

	certificates, err := nodeClient(t, l.c.Env(), "node-2").GetCertificates()
	if err != nil {
		t.Fatalf("the trust store through node-2: %v", err)
	}

	return slices.ContainsFunc(certificates, func(c api.Certificate) bool { return c.Name == name })
}

// virga runs a command line with the setup's modules, layers and topology.
func (l *loseTest) virga(t *testing.T, args ...string) (int, string, string) {
	t.Helper()

	return runVirga(t.Context(), t, l.config(), args...)
}

// config has the setup's modules, layers and topology, so --env names the environment.
func (l *loseTest) config() cli.Config {
	return cli.Config{Modules: l.setup.Modules, Topology: l.setup.Topology, Layers: l.setup.Layers}
}

// runSteps runs each step as a subtest, in order, and stops at the first that fails.
func runSteps(t *testing.T, steps []step) {
	t.Helper()

	for _, s := range steps {
		if !t.Run(s.name, s.run) {
			t.FailNow()
		}
	}
}

// lose kills node-1 and waits until the cluster has it Offline.
func lose(t *testing.T, c *harness.Cluster) {
	t.Helper()

	c.Kill(t, "node-1")
	c.Eventually(t, cluster.MemberIs("node-1", cluster.Offline))
}

// notMember holds when the cluster is formed and has no member named member.
func notMember(member string) model.Check {
	return func(c *model.Cluster) error {
		_, ok := c.Members[member]

		switch {
		case c.Server == nil:
			return module.ErrNoCluster
		case ok:
			return fmt.Errorf("%s is a member", member)
		}

		return nil
	}
}

// recorder is a testing.TB that keeps its lines and its failure, for a call that has to fail.
type recorder struct {
	testing.TB

	out    bytes.Buffer
	failed string
}

// Output is where the call's lines go.
func (r *recorder) Output() io.Writer {
	return &r.out
}

// Fatalf keeps the text, then ends the call's goroutine as testing.T's does.
func (r *recorder) Fatalf(format string, args ...any) {
	r.failed = fmt.Sprintf(format, args...)
	goruntime.Goexit()
}

// Fatal keeps the text, then ends the call's goroutine.
func (r *recorder) Fatal(args ...any) {
	r.Fatalf("%s", fmt.Sprint(args...))
}

// recording runs call with a recorder in a goroutine of its own and is the recorder once call ends. The call's lines go to t's output too.
func recording(t *testing.T, call func(tb testing.TB)) *recorder {
	t.Helper()

	r := &recorder{TB: t}
	done := make(chan struct{})

	go func() {
		defer close(done)

		call(r)
	}()

	<-done

	_, _ = t.Output().Write(r.out.Bytes())

	if r.failed != "" {
		t.Logf("the call failed: %s", r.failed)
	}

	return r
}

// printed is what call printed, and fails the test when call failed.
func printed(t *testing.T, call func(tb testing.TB)) string {
	t.Helper()

	r := recording(t, call)
	if r.failed != "" {
		t.Fatal(r.failed)
	}

	return r.out.String()
}
