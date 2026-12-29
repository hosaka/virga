//go:build system

package rejoin

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/harness"
	"hosaka.cc/virga/harness/probe"
	"hosaka.cc/virga/internal/fault"
	"hosaka.cc/virga/internal/harnessenv"
	"hosaka.cc/virga/internal/install"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/test/suite"
)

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
	out := suite.Printed(t, func(tb testing.TB) { l.c.Start(tb, "node-1") })
	if !suite.HasLine(out, "wait every member reaches the others: done") {
		t.Fatalf("the start of node-1 printed %q, want it to wait until every member reaches the others", out)
	}

	l.c.Eventually(t, cluster.MemberIs("node-1", cluster.Online))

	err := l.c.Refused(t, suite.RemoveNode1)
	if !strings.Contains(err.Error(), "Online") {
		t.Fatalf("the removal of node-1 that answers is refused with %v, want a refusal that says it is Online", err)
	}

	err = fault.Start(t.Context(), harnessenv.Of(l.c), "node-1")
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

	lines := suite.Lines(out)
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

	err := install.Ready(t.Context(), harnessenv.Of(l.c), "node-1", nil)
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

// trusted reports whether the cluster's trust store, read through node-2, has a certificate named name.
func (l *removeTest) trusted(t *testing.T, name string) bool {
	t.Helper()

	certificates, err := suite.NodeClient(t, harnessenv.Of(l.c), "node-2").GetCertificates()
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
