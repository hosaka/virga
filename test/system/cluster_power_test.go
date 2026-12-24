//go:build system

package system

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/harness/probe"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/runtime"
)

// powerTest is the kept environment, which TestClusterPowerOffAndOn's steps share, each working on what the ones before it left.
type powerTest struct {
	onEnv

	probe *probe.Probe // on node-2, the cluster's only app
}

// TestClusterPowerOffAndOn powers a running cluster off and on, once with a deadline no start can meet.
func TestClusterPowerOffAndOn(t *testing.T) {
	keptAt(t, cluster.Clustered)

	c := &powerTest{onEnv: kept()}
	c.requireCode(t, 0, "env", "start")

	runSteps(t, []step{
		{"probe", func(t *testing.T) { c.probe = startProbe(t, keptName, "node-2") }},
		{"stop", c.stop},
		{"timeout", c.timeout},
		{"start", c.start},
	})
}

func (c *powerTest) stop(t *testing.T) {
	leader := databaseLeader(t, nodeClient(t, open(t, c.name), "node-1"))

	code, stdout, stderr := c.virga(t, "env", "stop")
	if code != 0 || !hasLine(stdout, "post no member answers: ok") {
		t.Fatalf("env stop = %d, %q, %q, want 0 with no member answering", code, stdout, stderr)
	}

	ref := "default/" + c.probe.Instance
	noted := slices.ContainsFunc(strings.Split(stdout, "\n"), func(line string) bool {
		return strings.HasPrefix(line, "note the apps it stops: ") && strings.Contains(line, ref)
	})

	if !noted || !hasLine(stdout, "step stop the apps of priority 0: done") || strings.Contains(stdout, "stopping it by force") {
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

	c.requireMachines(t, api.Stopped)

	log, err := runtime.OpenRecords("").Log(doneOperation(stdout))
	if err != nil {
		t.Fatalf("the log of the power-off: %v", err)
	}

	for _, member := range off {
		asked, gone := outcomeAt(t, log, "power off "+member, "started"), outcomeAt(t, log, "power off "+member, "done")
		t.Logf("SETTLED: %s was off %s after it was asked", member, gone.Sub(asked))
	}

	code, stdout, stderr = c.virga(t, "env", "stop")
	if code != 0 || !strings.Contains(stdout, "already stopped") {
		t.Fatalf("env stop on a stopped environment = %d, %q, %q, want 0 and already stopped", code, stdout, stderr)
	}

	c.requireCode(t, 1, "cluster", "healthy")
}

// timeout starts the stopped environment with a second for the nodes to say whether they are a cluster.
func (c *powerTest) timeout(t *testing.T) {
	deadline := runtime.FormedDeadline
	runtime.FormedDeadline = time.Second

	t.Cleanup(func() { runtime.FormedDeadline = deadline })

	code, stdout, stderr := c.virga(t, "env", "start")
	diagnosed := slices.ContainsFunc(strings.Split(stdout, "\n"), func(line string) bool { return strings.HasPrefix(line, "diagnosis ") })

	if code != 1 || !strings.Contains(stderr, "virga env stop --force") || !diagnosed {
		t.Fatalf("env start within a second = %d, %q, %q, want 1 with a diagnosis, naming virga env stop --force", code, stdout, stderr)
	}

	c.requireMachines(t, api.Running)
}

func (c *powerTest) start(t *testing.T) {
	kept := projectConfig(t, c.name)["user.virga.kept.cluster"]

	code, stdout, stderr := c.virga(t, "env", "start")
	if code != 0 || !hasLine(stdout, "wait every member is online and answers for its pools: done") || !hasLine(stdout, "step start the apps of priority 0: done") || !hasLine(stdout, "wait every member reaches the others: done") {
		t.Fatalf("env start = %d, %q, %q, want 0 with every member online, the apps of priority 0 started and every member reaching the others", code, stdout, stderr)
	}

	probed, _, err := nodeClient(t, open(t, c.name), c.probe.Node).GetInstance(c.probe.Instance)
	if err != nil {
		t.Fatalf("the probe's container after the power-on: %v", err)
	}

	if probed.StatusCode != api.Running {
		t.Fatalf("the probe's container is %s after the power-on, last used at %s, and the kept list was %s", probed.Status, probed.LastUsedAt, kept)
	}

	c.probe.Check(t, probe.MarkerIntact)

	c.requireCode(t, 0, "cluster", "healthy")
	c.requireCode(t, 0, "incusos", "ready")

	t.Logf("SETTLED: the leader remedy ran: %v", strings.Contains(stdout, "remedy restart Incus"))

	_, ok := projectConfig(t, c.name)["user.virga.kept.cluster"]
	if ok {
		t.Fatalf("the project still has user.virga.kept.cluster after the power-on")
	}

	code, stdout, stderr = c.virga(t, "env", "start")
	if code != 0 || !strings.Contains(stdout, "no list of apps a power-off stopped is kept") {
		t.Fatalf("env start on a running environment = %d, %q, %q, want 0 with a note that no list of apps is kept", code, stdout, stderr)
	}
}

// startProbe starts a probe on node of environment name, checks its marker and says how long its image took to upload.
func startProbe(t *testing.T, name, node string) *probe.Probe {
	t.Helper()

	var upload uploadTimer

	target := runtime.ForEnv(open(t, name))
	target.Wrap = upload.wrap

	m, err := module.Observe(t.Context(), target, modules())
	if err != nil {
		t.Fatalf("observing the cluster: %v", err)
	}

	p, err := probe.Start(t.Context(), target, m, node)
	if err != nil {
		t.Fatalf("probe.Start on %s: %v", node, err)
	}

	p.Check(t, probe.MarkerIntact)

	t.Logf("SETTLED: the probe's image is %d bytes and took %s to upload", upload.size, upload.took)

	return p
}

// uploadTimer notes the size and the round trip of the request that uploads an image, which Incus answers once it has read the whole image.
type uploadTimer struct {
	size int64
	took time.Duration
}

// wrap times the uploads that pass through next.
func (u *uploadTimer) wrap(next http.RoundTripper) http.RoundTripper {
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {
		begun := time.Now()
		resp, err := next.RoundTrip(req)

		if req.Method == http.MethodPost && req.URL.Path == "/1.0/images" {
			u.size, u.took = req.ContentLength, time.Since(begun)
		}

		return resp, err
	})
}

// roundTripFunc is a function as an http.RoundTripper.
type roundTripFunc func(*http.Request) (*http.Response, error)

// RoundTrip calls f.
func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

// databaseLeader is the member with the role database-leader, as the plain client srv reads it.
func databaseLeader(t *testing.T, srv incus.InstanceServer) string {
	t.Helper()

	members, err := srv.GetClusterMembers()
	if err != nil {
		t.Fatal(err)
	}

	for _, m := range members {
		if slices.Contains(m.Roles, "database-leader") {
			return m.ServerName
		}
	}

	t.Fatalf("no member of %+v has the role database-leader", members)

	return ""
}

// outcomeAt is when the operation's log has the step's outcome.
func outcomeAt(t *testing.T, log []runtime.Outcome, step, outcome string) time.Time {
	t.Helper()

	i := slices.IndexFunc(log, func(o runtime.Outcome) bool { return o.Kind == "step" && o.Name == step && o.Outcome == outcome })
	if i < 0 {
		t.Fatalf("the operation's log has no step %s %s", step, outcome)
	}

	return log[i].Time
}

// machineStatuses are each instance's name and status.
func machineStatuses(instances []api.Instance) []string {
	var list []string
	for _, i := range instances {
		list = append(list, i.Name+" "+i.Status)
	}

	return list
}
