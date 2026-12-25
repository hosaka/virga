//go:build system

package system

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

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
	"hosaka.cc/virga/test/suite"
)

// personDeadline is how long the person by hand waits for the test to wait on them.
const personDeadline = 10 * time.Minute

// removeTest is the kept environment, and what TestClusterRemoveAndRejoin's steps share, each working on what the ones before it left.
type removeTest struct {
	suite.OnEnv

	c     *harness.Cluster
	probe *probe.Probe // on node-2, which survives
	own   *probe.Probe // on node-1, which is lost
}

// TestClusterRemoveAndRejoin loses node-1, removes it, rebuilds it and joins it again, then keeps the cluster as a named layer.
func TestClusterRemoveAndRejoin(t *testing.T) {
	suite.CopySource(t)
	suite.KeptAt(t, cluster.Clustered)

	l := &removeTest{OnEnv: suite.Kept(t)}
	l.c = harness.Start(t, l.Setup, cluster.Clustered, nil)

	suite.RunSteps(t, []suite.Step{
		{Name: "probe", Run: l.startProbes},
		{Name: "kill", Run: l.kill},
		{Name: "answers", Run: l.answers},
		{Name: "fails", Run: l.fails},
		{Name: "remove", Run: l.remove},
		{Name: "reinstall", Run: l.reinstall},
		{Name: "rejoin", Run: l.rejoin},
		{Name: "marker", Run: l.marker},
		{Name: "named", Run: l.named},
	})
}

func (l *removeTest) startProbes(t *testing.T) {
	l.probe = l.c.Probe(t, "node-2")
	l.own = l.c.Probe(t, "node-1")

	l.probe.Check(t, probe.MarkerIntact)
	l.own.Check(t, probe.MarkerIntact)
}

func (l *removeTest) kill(t *testing.T) {
	l.c.Kill(t, "node-1")
	killed := time.Now()

	l.c.Eventually(t, cluster.MemberIs("node-1", cluster.Offline))

	t.Logf("SETTLED: node-1 was Offline %s after its kill", time.Since(killed).Round(time.Second))

	l.RequireLost(t, "node-1")
}

func (l *removeTest) answers(t *testing.T) {
	l.c.Start(t, "node-1")
	l.c.Eventually(t, cluster.MemberIs("node-1", cluster.Online))

	err := l.c.Refused(t, suite.RemoveNode1)
	if !strings.Contains(err.Error(), "Online") {
		t.Fatalf("the removal of node-1 that answers is refused with %v, want a refusal that says it is Online", err)
	}

	err = fault.Start(t.Context(), l.c.Env(), "node-1")
	if err == nil || !strings.Contains(err.Error(), "node-1") || !strings.Contains(err.Error(), "isn't lost") {
		t.Fatalf("fault.Start of node-1 that runs = %v, want an error that says node-1 isn't lost", err)
	}
}

func (l *removeTest) fails(t *testing.T) {
	l.requireDiagnosed(t, suite.Recording(t, func(tb testing.TB) { l.c.Check(tb, cluster.MemberIs("node-1", cluster.Offline)) }), "node-1")
}

// requireDiagnosed checks that the call r recorded failed naming what and the run's log, after a diagnosis and the command that opens a shell.
func (l *removeTest) requireDiagnosed(t *testing.T, r *suite.Recorder, what string) {
	t.Helper()

	_, log, named := strings.Cut(r.Failure, "\nlog: ")
	if !named || !strings.Contains(r.Failure, what) {
		t.Fatalf("the call failed with %q, want it to name %s and the run's log", r.Failure, what)
	}

	_, err := os.Stat(log)
	if err != nil {
		t.Fatalf("the run's log the failure names: %v", err)
	}

	out := r.Out.String()
	diagnosed := slices.ContainsFunc(strings.Split(out, "\n"), func(line string) bool { return strings.HasPrefix(line, "diagnosis of ") })

	if !diagnosed || !suite.HasLine(out, "virga env shell "+l.Name+" opens a shell on its cluster") {
		t.Fatalf("the failed call printed %q, want a diagnosis and the command that opens a shell", out)
	}
}

func (l *removeTest) remove(t *testing.T) {
	suite.Lose(t, l.c)
	suite.RecordModel(t, l.Config(), "lost.json")

	t.Logf("SETTLED: the trust store, read through node-2, has a certificate named node-1 before its removal: %t", l.trusted(t, "node-1"))

	out := suite.Printed(t, func(tb testing.TB) { l.c.Do(tb, suite.RemoveNode1) })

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
	suite.RecordModel(t, l.Config(), "removed.json")
}

func (l *removeTest) reinstall(t *testing.T) {
	begun := time.Now()
	l.c.Reinstall(t, "node-1")
	took := time.Since(begun)

	err := install.Ready(t.Context(), l.c.Env(), "node-1", nil)
	if err != nil {
		t.Fatalf("node-1 after its reinstall: %v", err)
	}

	l.RequireLost(t)
	l.c.Check(t, notMember("node-1"))

	t.Logf("SETTLED: the reinstall of node-1 took %s", took.Round(time.Second))
}

func (l *removeTest) rejoin(t *testing.T) {
	u := l.c.Fails(t, cluster.Join.With(cluster.JoinArgs{Node: "node-1"}))

	for _, want := range []string{"--wipe node-1:data", ":import-pool"} {
		if !strings.Contains(u.Err.Error(), want) {
			t.Fatalf("the join over the old pool failed with %v, want an error that offers %q", u.Err, want)
		}
	}

	u.Resume(t, cluster.Join.With(cluster.JoinArgs{Node: "node-1", Wipe: []string{"node-1:data"}}))
	l.c.Eventually(t, cluster.Healthy)
}

func (l *removeTest) marker(t *testing.T) {
	if l.probe.Node != "node-2" {
		t.Fatalf("the probe that survives is on %s, want node-2", l.probe.Node)
	}

	l.probe.Check(t, probe.MarkerIntact)

	// On plain ZFS node-1's own data went with the wipe.
	l.own.Check(t, probe.Gone)

	l.requireDiagnosed(t, suite.Recording(t, func(tb testing.TB) { l.own.Check(tb, probe.MarkerIntact) }), l.own.Instance)
}

// named takes the rejoined cluster as a named layer and starts from it, keyed by this binary's code both times.
func (l *removeTest) named(t *testing.T) {
	l.c.Snapshot(t, "rejoined")

	before := suite.RunDirs(t)
	c := harness.Start(t, l.Setup, layer.Named("rejoined", cluster.Clustered), nil)

	log := suite.NewLog(t, before)
	if !strings.Contains(log, "layer rejoined: restored") || strings.Contains(log, ": building") {
		t.Fatal("the log of harness.Start has no line that rejoined is restored, or one that a layer is building")
	}

	c.Check(t, cluster.Healthy)
}

// TestClusterRemoveByCommand removes node-1 with the removal bound to the test script.
func TestClusterRemoveByCommand(t *testing.T) {
	suite.KeptAt(t, cluster.Clustered)

	l := suite.Kept(t)
	before := suite.RunDirs(t)
	c := harness.Start(t, l.Setup, cluster.Clustered, harness.Bindings{cluster.Remove: harness.Command("testdata/remove.sh")})

	if !strings.Contains(suite.NewLog(t, before), "layer clustered: restored") {
		t.Fatal("the log of harness.Start has no line that clustered is restored. suite.KeptAt and harness.Start may have given it different keys")
	}

	suite.Lose(t, c)
	out := suite.Printed(t, func(tb testing.TB) { c.Do(tb, suite.RemoveNode1) })

	for _, want := range []string{
		"command testdata/remove.sh: removing node-1 from " + l.Name + " for cluster.remove on a virtual cluster",
		"post node-1 isn't a member: ok",
	} {
		if !suite.HasLine(out, want) {
			t.Fatalf("the removal by the script printed %q, want the line %q", out, want)
		}
	}

	c.Eventually(t, cluster.Healthy)
	l.RequireLost(t, "node-1")
}

// TestClusterRemoveByHand removes node-1 with the removal bound to a person, whom a goroutine plays.
func TestClusterRemoveByHand(t *testing.T) {
	suite.KeptAt(t, cluster.Clustered)

	l := &removeTest{OnEnv: suite.Kept(t)}
	c := harness.Start(t, l.Setup, cluster.Clustered, harness.Bindings{cluster.Remove: harness.ByHand})

	code, stdout, stderr := l.Virga(t, "env", "continue", l.Name)
	if code != 2 || !strings.Contains(stderr, "no test waits") {
		t.Fatalf("env continue with no test waiting = %d, %q, %q, want 2 and no test waits", code, stdout, stderr)
	}

	code, stdout, stderr = l.Virga(t, "env", "shell", l.Name, "--", "sh", "-c", `echo "$INCUS_CONF"; incus remote get-default; exit 3`)

	lines := strings.Split(stdout, "\n")
	if code != 3 || len(lines) < 2 || lines[0] == "" || lines[1] != l.Name {
		t.Fatalf("env shell -- sh = %d, %q, %q, want 3, INCUS_CONF and remote %s", code, stdout, stderr, l.Name)
	}

	_, err := os.Stat(lines[0])
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the shell's INCUS_CONF %s after it exited 3: %v, want it gone", lines[0], err)
	}

	suite.Lose(t, c)

	server := suite.Raw(t)
	ended := make(chan struct{})
	person := make(chan error, 1)

	go func() { person <- l.person(t, server, ended) }()

	r := suite.Recording(t, func(tb testing.TB) { c.Do(tb, suite.RemoveNode1) })
	close(ended)

	err = <-person
	if err != nil {
		t.Fatalf("the person: %v. The removal: %s", err, cmp.Or(r.Failure, "done"))
	}

	if r.Failure != "" {
		t.Fatal(r.Failure)
	}

	out := r.Out.String()

	for _, want := range []string{"check first: node-1 is lost", "1. remove node-1", "then Virga checks:", "by hand: done"} {
		if !strings.Contains(out, want) {
			t.Fatalf("the removal by hand printed %q, want %q", out, want)
		}
	}

	value, ok := suite.ProjectConfig(t, l.Name)["user.virga.continue"]
	if ok {
		t.Fatalf("after the removal by hand user.virga.continue is %q, want it gone", value)
	}

	c.Eventually(t, cluster.Healthy)
	l.RequireLost(t, "node-1")
}

// person waits until the test waits on them, removes node-1 with incus in virga env shell and runs virga env continue, after a removal that failed too. It gives up once ended is closed or after personDeadline.
func (l *removeTest) person(t *testing.T, server incus.InstanceServer, ended <-chan struct{}) (err error) {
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

	code, stdout, stderr := l.Virga(t, "env", "shell", l.Name, "--", "incus", "cluster", "remove", "--force", "--yes", l.Name+":node-1")
	if code != 0 {
		err = fmt.Errorf("env shell -- incus cluster remove = %d, %q, %q, want 0", code, stdout, stderr)
	}

	// So the removal fails on its postconditions rather than waiting.
	code, stdout, stderr = l.Virga(t, "env", "continue", l.Name)
	if code != 0 {
		err = errors.Join(err, fmt.Errorf("env continue = %d, %q, %q, want 0", code, stdout, stderr))
	}

	return err
}

// awaitPause waits until user.virga.continue is waiting. It gives up once ended is closed or after personDeadline.
func (l *removeTest) awaitPause(server incus.InstanceServer, ended <-chan struct{}) error {
	deadline := time.After(personDeadline)
	tick := time.NewTicker(time.Second)

	defer tick.Stop()

	for {
		p, _, err := server.GetProject(env.ProjectName(l.Name))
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

// TestClusterStartLeavesALostNodeDown stops and starts a cluster that lost node-1 and removed it.
func TestClusterStartLeavesALostNodeDown(t *testing.T) {
	suite.KeptAt(t, cluster.Clustered)

	l := suite.Kept(t)

	// A subtest, so the environment's lock is released before env stop.
	lost := t.Run("lost", func(t *testing.T) {
		c := harness.Start(t, l.Setup, cluster.Clustered, nil)

		suite.Lose(t, c)
		c.Do(t, suite.RemoveNode1)
		c.Eventually(t, cluster.Healthy)
		l.RequireLost(t, "node-1")
	})
	if !lost {
		t.FailNow()
	}

	suite.RequireUnlocked(t, l.Name)

	code, stdout, stderr := l.Virga(t, "env", "stop", l.Name)
	if code != 0 {
		t.Fatalf("env stop = %d, %q, %q, want 0", code, stdout, stderr)
	}

	code, stdout, stderr = l.Virga(t, "env", "start", l.Name)
	if code != 0 || !strings.Contains(stdout, "left down, lost: node-1") {
		t.Fatalf("env start = %d, %q, %q, want 0 and node-1 left down", code, stdout, stderr)
	}

	machine, _, err := suite.Raw(t).UseProject(env.ProjectName(l.Name)).GetInstance("node-1")
	if err != nil || machine.StatusCode == api.Running {
		t.Fatalf("node-1's machine after env start: %v, %v, want it not running", machine, err)
	}

	m, err := module.Observe(t.Context(), runtime.ForEnv(suite.Open(t, l.Name)), l.Setup.Modules)
	if err != nil {
		t.Fatalf("observing the cluster: %v", err)
	}

	err = cluster.Healthy(m)
	if err != nil {
		t.Fatalf("the cluster after env start isn't healthy: %v", err)
	}
}

// trusted reports whether the cluster's trust store, read through node-2, has a certificate named name.
func (l *removeTest) trusted(t *testing.T, name string) bool {
	t.Helper()

	certificates, err := suite.NodeClient(t, l.c.Env(), "node-2").GetCertificates()
	if err != nil {
		t.Fatalf("the trust store through node-2: %v", err)
	}

	return slices.ContainsFunc(certificates, func(c api.Certificate) bool { return c.Name == name })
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
