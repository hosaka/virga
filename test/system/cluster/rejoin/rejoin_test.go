//go:build system

package rejoin

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	osapi "github.com/lxc/incus-os/incus-osd/api"
	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/harness"
	"hosaka.cc/virga/harness/probe"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/fault"
	"hosaka.cc/virga/internal/harnessenv"
	"hosaka.cc/virga/internal/install"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/test/suite"
	"hosaka.cc/virga/topology"
)

// uplink is the physical network of the reference topology, and its parent on every member.
const uplink = "uplink"

// removeTest is the kept environment, and what TestClusterRemoveAndRejoin's steps share, each working on what the ones before it left.
type removeTest struct {
	suite.OnEnv

	c     *harness.Cluster
	probe *probe.Probe // on node-2, which survives
	own   *probe.Probe // on node-1, which is lost

	unfinished *harness.Unfinished // node-1's join, which the old pool on its drive stopped
}

// TestClusterRemoveAndRejoin loses node-1 of a cluster with a physical network, removes it, rebuilds it and joins it again over the pool that a refused join left, then keeps the cluster as a named layer.
func TestClusterRemoveAndRejoin(t *testing.T) {
	suite.CopySource(t)
	suite.KeptAt(t, cluster.Clustered)

	l := &removeTest{OnEnv: suite.Kept(t)}
	l.c = harness.Start(t, l.Setup, cluster.Clustered, nil)

	suite.RunSteps(t, []suite.Step{
		{Name: "probe", Run: l.startProbes},
		{Name: "network", Run: l.network},
		{Name: "kill", Run: l.kill},
		{Name: "answers", Run: l.answers},
		{Name: "fails", Run: l.fails},
		{Name: "remove", Run: l.remove},
		{Name: "reinstall", Run: l.reinstall},
		{Name: "old pool", Run: l.oldPool},
		{Name: "leftover", Run: l.leftover},
		{Name: "rejoin", Run: l.rejoin},
		{Name: "parent", Run: l.parent},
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

// network creates the physical network uplink as the code of a repository does, on each member and then for the cluster.
func (l *removeTest) network(t *testing.T) {
	e := harnessenv.Of(l.c)
	srv := suite.NodeClient(t, e, "node-2")

	create := func(srv incus.InstanceServer, config map[string]string) {
		err := srv.CreateNetwork(api.NetworksPost{Name: uplink, Type: "physical", NetworkPut: api.NetworkPut{Config: config}})
		if err != nil {
			t.Fatalf("creating the network %s: %v", uplink, err)
		}
	}

	for _, n := range e.Topology.Nodes {
		create(srv.UseTarget(n.Name), map[string]string{"parent": uplink})
	}

	create(srv, nil)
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

// oldPool finds the join stopped by the pool that node-1's drive has from before the reinstall.
func (l *removeTest) oldPool(t *testing.T) {
	l.unfinished = l.c.Fails(t, cluster.Join.With(cluster.JoinArgs{Node: "node-1"}))

	for _, want := range []string{"--wipe node-1:data", ":import-pool"} {
		if !strings.Contains(l.unfinished.Err.Error(), want) {
			t.Fatalf("the join over the old pool failed with %v, want an error that offers %q", l.unfinished.Err, want)
		}
	}
}

// leftover has Incus refuse a join of node-1 that lacks the answer for the network uplink, which leaves the pool data in node-1's own Incus and no network.
func (l *removeTest) leftover(t *testing.T) {
	// Incus creates the pools before the networks, so it gets to the network only over storage that is ready.
	l.prepareStorage(t)

	err := l.request(t, api.ClusterMemberConfigKey{Entity: "storage-pool", Name: "data", Key: "source", Value: "data/incus"})
	if err == nil || !strings.Contains(err.Error(), `option "parent": Required value`) {
		t.Fatalf("the join without the parent of %s ended with %v, want an error that the parent is required", uplink, err)
	}

	t.Logf("SETTLED: Incus refuses a join without the parent with %q", err)

	own := suite.NodeClient(t, harnessenv.Of(l.c), "node-1")

	pool, _, err := own.GetStoragePool("data")
	if err != nil || pool.Config["source"] != "data/incus" {
		t.Fatalf("after the refused join node-1's own Incus has the pool data as %+v, %v, want it with the source data/incus", pool, err)
	}

	network, _, err := own.GetNetwork(uplink)
	if err != nil || network.Managed {
		t.Fatalf("after the refused join node-1's own Incus has the network %s as %+v, %v, want the node's device alone", uplink, network, err)
	}
}

// prepareStorage wipes node-1's drive and makes the pool data and its volume there through the node's IncusOS, as a join with --wipe does.
func (l *removeTest) prepareStorage(t *testing.T) {
	t.Helper()

	target := l.c.Target()
	drive := topology.VirtualDriveID(topology.Drive{Name: "data"})

	client, err := incusos.NewClient(target, incusos.Endpoint{Name: "node-1", Address: target.Addresses["node-1"]})
	if err != nil {
		t.Fatal(err)
	}

	var storage osapi.SystemStorage

	for _, step := range []func(ctx context.Context) error{
		func(ctx context.Context) error {
			return client.Within(5*time.Minute).Do(ctx, http.MethodPost, "/1.0/system/storage/:wipe-drive", osapi.SystemStorageWipe{ID: drive}, nil)
		},
		func(ctx context.Context) error { return client.Get(ctx, "/1.0/system/storage", &storage) },
		func(ctx context.Context) error {
			storage.Config.Pools = []osapi.SystemStoragePool{{Name: "data", Type: "zfs-raid0", Devices: []string{drive}}}

			return client.Do(ctx, http.MethodPut, "/1.0/system/storage", storage, nil)
		},
		func(ctx context.Context) error {
			return client.Do(ctx, http.MethodPost, "/1.0/system/storage/:create-volume", map[string]string{"pool": "data", "name": "incus", "use": "incus"}, nil)
		},
	} {
		err := step(t.Context())
		if err != nil {
			t.Fatalf("preparing node-1's storage: %v", err)
		}
	}
}

// request joins node-1 through node-2 with config alone, past Virga and its answers, and is what Incus ends the join with.
func (l *removeTest) request(t *testing.T, config ...api.ClusterMemberConfigKey) error {
	t.Helper()

	e, addresses := harnessenv.Of(l.c), l.c.Target().Addresses
	srv := suite.NodeClient(t, e, "node-2")

	server, _, err := srv.GetServer()
	if err != nil {
		t.Fatal(err)
	}

	o, err := srv.CreateClusterMember(api.ClusterMembersPost{ServerName: "node-1"})
	if err != nil {
		t.Fatalf("asking for a join token: %v", err)
	}

	given := o.Get()

	token, err := given.ToClusterJoinToken()
	if err != nil {
		t.Fatalf("the join token: %v", err)
	}

	o, err = suite.NodeClient(t, e, "node-1").UpdateCluster(api.ClusterPut{
		Cluster:            api.Cluster{ServerName: "node-1", Enabled: true, MemberConfig: config},
		ClusterAddress:     addresses["node-2"],
		ClusterCertificate: server.Environment.Certificate,
		ServerAddress:      addresses["node-1"],
		ClusterToken:       token.String(),
	}, "")
	if err != nil {
		return err
	}

	return o.WaitContext(t.Context())
}

// rejoin goes on with the join, which deletes the pool that the refused one left and makes its volume again.
func (l *removeTest) rejoin(t *testing.T) {
	out := suite.Printed(t, func(tb testing.TB) {
		l.unfinished.Resume(tb, cluster.Join.With(cluster.JoinArgs{Node: "node-1", Wipe: []string{"node-1:data"}}))
	})

	for _, want := range []string{"deleted the pool data in node-1's own Incus", "step create volume data/incus on node-1: done"} {
		if !strings.Contains(out, want) {
			t.Fatalf("the join printed %q, want %q in it", out, want)
		}
	}

	l.c.Eventually(t, cluster.Healthy)
}

// parent finds the network uplink created on node-1 with the topology's parent.
func (l *removeTest) parent(t *testing.T) {
	network, _, err := suite.NodeClient(t, harnessenv.Of(l.c), "node-2").UseTarget("node-1").GetNetwork(uplink)
	if err != nil || network.Status != api.NetworkStatusCreated || network.Config["parent"] != uplink {
		t.Fatalf("the network %s on node-1 is %+v, %v, want it %s with the parent %s", uplink, network, err, api.NetworkStatusCreated, uplink)
	}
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
			return model.ErrNoCluster
		case ok:
			return fmt.Errorf("%s is a member", member)
		}

		return nil
	}
}
