//go:build system

package power

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/env"
	"hosaka.cc/virga/harness/probe"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/runtime"
	"hosaka.cc/virga/test/suite"
)

// powerTest is the kept environment, which TestClusterPowerOffAndOn's steps share, each working on what the ones before it left.
type powerTest struct {
	suite.OnEnv

	probe *probe.Probe // on node-2, the cluster's only app
}

// TestClusterPowerOffAndOn powers a running cluster off and on, once with a deadline no start can meet, asks a member through an evacuated one, and stops the cluster without a quorum.
func TestClusterPowerOffAndOn(t *testing.T) {
	suite.KeptAt(t, cluster.Clustered)

	c := &powerTest{OnEnv: suite.Kept(t)}
	c.RequireCode(t, 0, "env", "start")

	suite.RunSteps(t, []suite.Step{
		{Name: "probe", Run: func(t *testing.T) { c.probe = suite.StartProbe(t, c.Name, "node-2") }},
		{Name: "stop", Run: c.stop},
		{Name: "timeout", Run: c.timeout},
		{Name: "start", Run: c.start},
		{Name: "evacuated", Run: c.evacuated},
		{Name: "no quorum", Run: c.noQuorum},
	})
}

func (c *powerTest) stop(t *testing.T) {
	leader := suite.DatabaseLeader(t, suite.NodeClient(t, suite.Open(t, c.Name), "node-1"))

	code, stdout, stderr := c.Virga(t, "env", "stop")
	if code != 0 || !suite.HasLine(stdout, "post no member answers: ok") {
		t.Fatalf("env stop = %d, %q, %q, want 0 with no member answering", code, stdout, stderr)
	}

	ref := "default/" + c.probe.Instance
	noted := slices.ContainsFunc(strings.Split(stdout, "\n"), func(line string) bool {
		return strings.HasPrefix(line, "note the apps it stops: ") && strings.Contains(line, ref)
	})

	if !noted || !suite.HasLine(stdout, "step stop the apps of priority 0: done") || strings.Contains(stdout, "stopping it by force") {
		t.Fatalf("env stop = %q, want a note that names %s among the apps it stops, and it stopped cleanly", stdout, ref)
	}

	var off []string

	for line := range strings.Lines(stdout) {
		rest, step := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "step power off ")
		member, done := strings.CutSuffix(rest, ": done")

		if step && done {
			off = append(off, member)
		}
	}

	if len(off) != 3 || off[2] != leader {
		t.Fatalf("env stop powered off %q, want the three members with the database leader %s last", off, leader)
	}

	c.RequireMachines(t, api.Stopped)

	log, err := runtime.OpenRecords("").Log(suite.DoneOperation(stdout))
	if err != nil {
		t.Fatalf("the log of the power-off: %v", err)
	}

	for _, member := range off {
		asked, gone := suite.OutcomeAt(t, log, "power off "+member, "started"), suite.OutcomeAt(t, log, "power off "+member, "done")
		t.Logf("SETTLED: %s was off %s after it was asked", member, gone.Sub(asked))
	}

	code, stdout, stderr = c.Virga(t, "env", "stop")
	if code != 0 || !strings.Contains(stdout, "already stopped") {
		t.Fatalf("env stop on a stopped environment = %d, %q, %q, want 0 and already stopped", code, stdout, stderr)
	}

	c.RequireCode(t, 1, "cluster", "healthy")
}

// timeout starts the stopped environment with a second for the nodes to say whether they are a cluster.
func (c *powerTest) timeout(t *testing.T) {
	deadline := runtime.FormedDeadline
	runtime.FormedDeadline = time.Second

	t.Cleanup(func() { runtime.FormedDeadline = deadline })

	code, stdout, stderr := c.Virga(t, "env", "start")
	diagnosed := slices.ContainsFunc(strings.Split(stdout, "\n"), func(line string) bool { return strings.HasPrefix(line, "diagnosis ") })

	again, force := strings.Index(stderr, "virga env start "+c.Name), strings.Index(stderr, "virga env stop --force "+c.Name)

	if code != 1 || again < 0 || again > force || !diagnosed {
		t.Fatalf("env start within a second = %d, %q, %q, want 1 with a diagnosis, naming virga env start and then virga env stop --force", code, stdout, stderr)
	}

	c.RequireMachines(t, api.Running)
}

func (c *powerTest) start(t *testing.T) {
	kept := suite.ProjectConfig(t, c.Name)["user.virga.kept.cluster"]

	code, stdout, stderr := c.Virga(t, "env", "start")
	if code != 0 || !suite.HasLine(stdout, "wait every member is online and answers for its pools: done") || !suite.HasLine(stdout, "step start the apps of priority 0: done") || !suite.HasLine(stdout, "wait every member reaches the others: done") {
		t.Fatalf("env start = %d, %q, %q, want 0 with every member online, the apps of priority 0 started and every member reaching the others", code, stdout, stderr)
	}

	probed, _, err := suite.NodeClient(t, suite.Open(t, c.Name), c.probe.Node).GetInstance(c.probe.Instance)
	if err != nil {
		t.Fatalf("the probe's container after the power-on: %v", err)
	}

	if !cluster.IsRunning(probed.Status) {
		t.Fatalf("the probe's container is %s after the power-on, last used at %s, and the kept list was %s", probed.Status, probed.LastUsedAt, kept)
	}

	c.probe.Check(t, probe.MarkerIntact)

	c.RequireCode(t, 0, "cluster", "healthy")
	c.RequireCode(t, 0, "incusos", "ready")

	t.Logf("SETTLED: the leader remedy ran: %v", strings.Contains(stdout, "remedy restart Incus"))

	_, ok := suite.ProjectConfig(t, c.Name)["user.virga.kept.cluster"]
	if ok {
		t.Fatalf("the project still has user.virga.kept.cluster after the power-on")
	}

	code, stdout, stderr = c.Virga(t, "env", "start")
	if code != 0 || !strings.Contains(stdout, "no list of apps a power-off stopped is kept") {
		t.Fatalf("env start on a running environment = %d, %q, %q, want 0 with a note that no list of apps is kept", code, stdout, stderr)
	}
}

// evacuated asks node-3's IncusOS through node-2 while node-2 is Evacuated, as a machine that dials node-2 alone does while its reboot waits for the others.
func (c *powerTest) evacuated(t *testing.T) {
	target := runtime.ForEnv(suite.Open(t, c.Name))

	changeState(t, suite.NodeClient(t, suite.Open(t, c.Name), "node-1"), "evacuate", cluster.Evacuated)

	through, throughErr := bootOf(t, target, incusos.Endpoint{Name: "node-3", Via: []string{target.Addresses["node-2"]}})
	own, ownErr := bootOf(t, target, incusos.Endpoint{Name: "node-3", Address: target.Addresses["node-3"]})

	changeState(t, suite.NodeClient(t, suite.Open(t, c.Name), "node-1"), "restore", cluster.Online)

	if throughErr != nil || ownErr != nil || through != own {
		t.Fatalf("node-3 is in boot %q, %v through the evacuated node-2 and in boot %q, %v at its own address, want one boot", through, throughErr, own, ownErr)
	}

	t.Logf("SETTLED: node-2 passed GET /os/1.0?target=node-3 on while it was Evacuated")

	c.RequireCode(t, 0, "cluster", "healthy")
}

// changeState has the cluster behind srv do action to node-2, which leaves it with status.
func changeState(t *testing.T, srv incus.InstanceServer, action string, status model.MemberStatus) {
	t.Helper()

	o, err := srv.UpdateClusterMemberState("node-2", api.ClusterMemberStatePost{Action: action})
	if err == nil {
		err = o.Wait()
	}

	if err != nil {
		t.Fatalf("%s node-2: %v", action, err)
	}

	m, _, err := srv.GetClusterMember("node-2")
	if err != nil || m.Status != string(status) {
		t.Fatalf("node-2 after its %s is %+v, %v, want it %s", action, m, err, status)
	}
}

// bootOf is the boot of the node at e, once its GET /1.0 answered there.
func bootOf(t *testing.T, target *module.Target, e incusos.Endpoint) (string, error) {
	t.Helper()

	client, err := incusos.NewClient(target, e)
	if err != nil {
		return "", err
	}

	var root json.RawMessage

	err = client.Get(t.Context(), "/1.0", &root)
	if err != nil {
		return "", err
	}

	return client.BootID(t.Context())
}

// noQuorum stops the environment while the database leader alone runs, which has no quorum, and starts it again.
func (c *powerTest) noQuorum(t *testing.T) {
	e := suite.Open(t, c.Name)
	leader := suite.DatabaseLeader(t, suite.NodeClient(t, e, "node-1"))

	for _, n := range e.Topology.Nodes {
		if n.Name == leader {
			continue
		}

		err := e.Machine(n.Name).Stop(t.Context(), 0)
		if err != nil {
			t.Fatalf("stop %s by force: %v", n.Name, err)
		}
	}

	eventually(t, func() error { return givesNoList(t, e, leader) })

	code, stdout, stderr := c.Virga(t, "env", "stop")
	printed := strings.Split(stdout, "\n")
	skipped := slices.IndexFunc(printed, func(line string) bool { return strings.HasPrefix(line, "env "+c.Name+": no poweroff, ") })

	if code != 0 || skipped < 0 {
		t.Fatalf("env stop without a quorum = %d, %q, %q, want 0 with a line that no poweroff ran", code, stdout, stderr)
	}

	t.Logf("SETTLED: the stop without a quorum printed %q", printed[skipped])

	c.RequireMachines(t, api.Stopped)

	c.RequireCode(t, 0, "env", "start")
	c.RequireCode(t, 0, "cluster", "healthy")

	// Incus itself starts an app that ran when its member went down.
	eventually(t, func() error {
		probed, _, err := suite.NodeClient(t, e, c.probe.Node).GetInstance(c.probe.Instance)
		if err != nil {
			return err
		}

		if !cluster.IsRunning(probed.Status) {
			return fmt.Errorf("the probe's container is %s after a start that no power-off came before", probed.Status)
		}

		return nil
	})
}

// givesNoList holds when the Incus of node answers the list of the members with an error. The database leader still gives the list right after the others went down.
func givesNoList(t *testing.T, e *env.Env, node string) error {
	t.Helper()

	// As long as an observation gives the list.
	ctx, cancel := context.WithTimeout(t.Context(), module.RequestTimeout)
	defer cancel()

	target := runtime.ForEnv(e)

	srv, err := target.Incus(ctx, "https://"+target.Addresses[node])
	if err == nil {
		_, err = srv.GetClusterMembers()
	}

	_, answered := api.StatusErrorMatch(err)

	switch {
	case err == nil:
		return fmt.Errorf("%s still lists the members", node)
	case !answered:
		return err
	}

	t.Logf("SETTLED: %s gives no list of the members: %v", node, err)

	return nil
}

// eventually asks check every second until it holds, for 2 minutes.
func eventually(t *testing.T, check func() error) {
	t.Helper()

	end := time.Now().Add(2 * time.Minute)

	for {
		err := check()
		if err == nil {
			return
		}

		if time.Now().After(end) {
			t.Fatalf("not within 2 minutes: %v", err)
		}

		time.Sleep(time.Second)
	}
}
