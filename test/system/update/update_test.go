//go:build system

package update

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"hosaka.cc/virga"
	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/harness"
	"hosaka.cc/virga/harness/probe"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/fault"
	"hosaka.cc/virga/internal/harnessenv"
	"hosaka.cc/virga/internal/install"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/runtime"
	"hosaka.cc/virga/test/hooked"
	"hosaka.cc/virga/test/suite"
	"hosaka.cc/virga/topology"
)

// watchInterval is how often the stage's watcher observes the cluster.
const watchInterval = 5 * time.Second

// updateTest is the environment TestUpdateFromThePreviousStable's steps share, each working on what the ones before it left.
type updateTest struct {
	name  string
	setup virga.Setup
	log   *hooked.Log
	older string       // the release the cluster is installed from
	newer string       // the release the update brings it to
	probe *probe.Probe // on node-2, which a device keeps there
	order []string     // the members in the order the dry run reboots them, the database leader first
	id    string       // the detached update's operation
}

// updateSetup has the modules incusos, cluster and a, which puts the database leader first and logs to log, the layer clustered and top.
func updateSetup(top *topology.Topology, log *hooked.Log) virga.Setup {
	return virga.Setup{
		Modules:  []module.Module{incusos.Module{}, cluster.Module{}, hooked.Module{Label: "a", Log: log, Order: leaderFirst}},
		Layers:   []layer.Layer{cluster.Clustered},
		Topology: top,
	}
}

// leaderFirst puts the member with the role database-leader before each other member.
func leaderFirst(c *model.Cluster) []plan.Before {
	var order []plan.Before

	for _, leader := range slices.Sorted(maps.Keys(c.Members)) {
		if !slices.Contains(c.Members[leader].Roles, "database-leader") {
			continue
		}

		for _, name := range slices.Sorted(maps.Keys(c.Members)) {
			if name != leader {
				order = append(order, plan.Before{First: leader, Then: name, Why: "the test reboots the leader first"})
			}
		}
	}

	return order
}

func TestUpdateFromThePreviousStable(t *testing.T) {
	older, newer := suite.Pair(t)

	n := suite.Name(t)
	top := topology.Reference()
	top.Name = n

	u := &updateTest{name: n, log: &hooked.Log{}, older: older, newer: newer}
	u.setup = updateSetup(top, u.log)

	suite.RunSteps(t, []suite.Step{
		{Name: "staged", Run: u.staged},
		{Name: "probe", Run: func(t *testing.T) { u.probe = suite.StartProbe(t, u.name, "node-2") }},
		{Name: "refused", Run: u.refused},
		{Name: "dryrun", Run: u.dryRun},
		{Name: "detach", Run: u.detach},
		{Name: "pieces", Run: u.pieces},
		{Name: "hooks", Run: u.hooks},
		{Name: "updated", Run: u.updated},
		{Name: "reinstall", Run: u.reinstall},
		{Name: "reboot", Run: u.reboot},
		{Name: "delete", Run: u.delete},
	})
}

// staged installs the cluster on the older release and stages the newer one, with the environment's lock and the mirror held until it ends.
func (u *updateTest) staged(t *testing.T) {
	t.Setenv("VIRGA_ENV", u.name)
	t.Setenv("VIRGA_RELEASE", u.older)

	c := harness.Start(t, u.setup, cluster.Clustered, nil)
	c.Check(t, everyMember(func(name string, _ model.Member, n incusos.Node) error {
		if n.Release != u.older {
			return fmt.Errorf("%s runs %s, not %s", name, n.Release, u.older)
		}

		return nil
	}))

	suite.RunSteps(t, []suite.Step{
		{Name: "pinned", Run: func(t *testing.T) { u.pinned(t, c) }},
		{Name: "stage", Run: func(t *testing.T) { u.stage(t, c) }},
		{Name: "record", Run: func(t *testing.T) {
			suite.RecordModel(t, cli.Config{Modules: suite.Modules(), Topology: u.setup.Topology}, "three-staged.json")
		}},
	})
}

func (u *updateTest) pinned(t *testing.T, c *harness.Cluster) {
	err := c.Refused(t, incusos.Update.With(incusos.UpdateArgs{}))
	if !strings.Contains(err.Error(), "c.Offer") {
		t.Fatalf("the update of a pinned cluster is refused with %v, want a refusal that says how a test offers it a release", err)
	}
}

// stage offers the newer release and stages it on every member while a watcher notes how each member is read.
func (u *updateTest) stage(t *testing.T, c *harness.Cluster) {
	var shipped string

	c.Check(t, func(m *model.Cluster) error {
		shipped = incusOf(m, "node-1")

		return nil
	})

	c.Offer(t, u.newer)

	logged := len(u.log.Lines())
	stop := watchMembers(t, harnessenv.Of(c))

	defer func() {
		watched, last := stop()
		t.Logf("settles: release %s ships Incus %s and release %s ships Incus %s, and while the stage ran the members were\n%s",
			u.older, shipped, u.newer, incusOf(last, "node-1"), strings.Join(watched, "\n"))
	}()

	c.Do(t, incusos.Update.With(incusos.UpdateArgs{StageOnly: true}))

	c.Check(t, everyMember(func(name string, m model.Member, n incusos.Node) error {
		if n.Release != u.older || n.NextRelease != u.newer || m.Status != model.Online {
			return fmt.Errorf("%s runs %s, has staged %q and is %s, want it to run %s, to have staged %s and to be Online", name, n.Release, n.NextRelease, m.Status, u.older, u.newer)
		}

		return nil
	}))

	var did []string

	for _, line := range u.log.Lines()[logged:] {
		if strings.HasPrefix(line, "a do ") {
			did = append(did, line)
		}
	}

	want := []string{"a do before staging", "a do before check node-1", "a do before check node-2", "a do before check node-3"}
	if !slices.Equal(did, want) {
		t.Fatalf("the stage did %q of module a, want %q", did, want)
	}
}

func (u *updateTest) refused(t *testing.T) {
	before := u.records(t)

	code, stdout, stderr := u.virga(t, "incusos", "reboot", "node-9", "--detach", "--env", u.name)
	if code != 2 || !strings.Contains(stderr, "node-9 isn't a member of the cluster") || strings.Contains(stdout, "detached") {
		t.Fatalf("incusos reboot node-9 --detach = %d, %q, %q, want 2 from the foreground, saying node-9 isn't a member", code, stdout, stderr)
	}

	after := u.records(t)
	if !slices.Equal(after, before) {
		t.Fatalf("the refused reboot left the records %q, there were %q", after, before)
	}
}

func (u *updateTest) dryRun(t *testing.T) {
	code, stdout, stderr := u.virga(t, "incusos", "update", "--dry-run", "--env", u.name)
	if code != 0 {
		t.Fatalf("incusos update --dry-run = %d, %q, %q, want 0", code, stdout, stderr)
	}

	lines := suite.Lines(stdout)
	if slices.ContainsFunc(lines, func(line string) bool { return strings.HasPrefix(line, "step check ") }) {
		t.Fatalf("the dry run lists a check step, want none on a staged cluster")
	}

	for _, line := range lines {
		rest, ok := strings.CutPrefix(line, "step reboot ")
		member, todo := strings.CutSuffix(rest, ": to do")

		if ok && todo {
			u.order = append(u.order, member)
		}
	}

	leader := suite.DatabaseLeader(t, suite.NodeClient(t, suite.Open(t, u.name), "node-1"))
	if len(u.order) != 3 || u.order[0] != leader {
		t.Fatalf("the dry run reboots %q, want the three members with the database leader %s first", u.order, leader)
	}

	note := "note evacuating node-2 stops 1 instance until the restore, kept there by a device: default/" + u.probe.Instance + " (device data)"
	if !suite.HasLine(stdout, note) {
		t.Fatalf("the dry run has no line %q", note)
	}
}

func (u *updateTest) detach(t *testing.T) {
	begun := time.Now()
	code, stdout, stderr := u.virga(t, "incusos", "update", "--detach", "--env", u.name)
	took := time.Since(begun)

	u.id = detachedOperation(stdout)
	if code != 0 || u.id == "" || took > time.Minute {
		t.Fatalf("incusos update --detach = %d, %q, %q in %s, want 0 and the operation detached within a minute", code, stdout, stderr, took)
	}

	t.Logf("SETTLED: the detached update was handed over after %s", took.Round(time.Millisecond))
}

// pieces waits for the detached update first for 20 seconds, then for 5 minutes at a time.
func (u *updateTest) pieces(t *testing.T) {
	code, stdout, stderr := u.virga(t, "operation", "wait", u.id, "--timeout", "20s")
	if code != 3 || !strings.Contains(stderr, "still running") {
		t.Fatalf("operation wait --timeout 20s = %d, %q, %q, want 3 and still running", code, stdout, stderr)
	}

	for range 8 {
		code, stdout, stderr = u.virga(t, "operation", "wait", u.id, "--timeout", "5m")

		switch code {
		case 0:
			if !suite.HasLine(stdout, "operation "+u.id+": done") {
				t.Fatalf("operation wait = 0, %q, want operation %s: done", stdout, u.id)
			}

			return
		case 3:
		default:
			t.Fatalf("operation wait --timeout 5m = %d, %q, %q, want 0 or 3", code, stdout, stderr)
		}
	}

	t.Fatalf("operation %s still runs after eight waits of 5 minutes", u.id)
}

// hooks checks that the detached update did module a's steps and the reboot's, each member's in the dry run's order.
func (u *updateTest) hooks(t *testing.T) {
	code, stdout, stderr := u.virga(t, "operation", "log", u.id, "--format", "json")
	if code != 0 {
		t.Fatalf("operation log = %d, %q, want 0", code, stderr)
	}

	var log []runtime.Outcome

	err := json.Unmarshal([]byte(stdout), &log)
	if err != nil {
		t.Fatalf("operation log --format json: %v", err)
	}

	var done []string

	for _, o := range log {
		if o.Kind == "step" && o.Outcome == "done" {
			done = append(done, o.Name)
		}
	}

	want := []string{"a before staging", "a before first reboot"}
	for _, m := range u.order {
		want = append(want, "a before reboot "+m, "evacuate "+m, "reboot "+m, "a after reboot "+m, "restore "+m, "a after the restore of "+m)
	}

	if !slices.Equal(done, want) {
		t.Fatalf("the update did the steps\n%q\nwant\n%q", done, want)
	}
}

func (u *updateTest) updated(t *testing.T) {
	m := u.status(t)

	err := everyMember(func(name string, member model.Member, n incusos.Node) error {
		if n.Release != u.newer || member.Status != model.Online {
			return fmt.Errorf("%s runs %s and is %s, want it to run %s and be Online", name, n.Release, member.Status, u.newer)
		}

		return nil
	})(m)
	if err != nil {
		t.Fatalf("after the update %v", err)
	}

	err = cluster.Healthy(m)
	if err != nil {
		t.Fatalf("after the update the cluster isn't healthy: %v", err)
	}

	u.probe.Check(t, probe.MarkerIntact)
}

// reinstall loses node-3 after the update, removes it, installs it again and joins it. The reinstall takes the release the others run, which the environment is recorded at from then on.
func (u *updateTest) reinstall(t *testing.T) {
	e := suite.Open(t, u.name)
	if e.Release != u.older {
		t.Fatalf("after the update the environment is recorded at %s, want %s, the release it was installed on", e.Release, u.older)
	}

	err := fault.Kill(t.Context(), e, "node-3")
	if err != nil {
		t.Fatalf("fault.Kill of node-3: %v", err)
	}

	u.eventually(t, e, cluster.MemberIs("node-3", cluster.Offline))

	code, stdout, stderr := u.virga(t, "cluster", "remove", "node-3", "--env", u.name)
	if code != 0 {
		t.Fatalf("cluster remove node-3 = %d, %q, %q, want 0", code, stdout, stderr)
	}

	begun := time.Now()
	code, stdout, stderr = u.virga(t, "env", "reinstall", "node-3", u.name)
	took := time.Since(begun)

	if code != 0 || !strings.Contains(stdout, "node node-3 is installed at "+u.newer) {
		t.Fatalf("env reinstall node-3 = %d, %q, %q, want 0 and node-3 installed at %s", code, stdout, stderr, u.newer)
	}

	e = suite.Open(t, u.name)
	if e.Release != u.newer {
		t.Fatalf("after the reinstall the environment is recorded at %s, want %s, the release the others run", e.Release, u.newer)
	}

	st, err := install.NodeStatus(t.Context(), e, "node-3")
	if err != nil {
		t.Fatalf("node-3 after its reinstall: %v", err)
	}

	suite.RequireAtRelease(t, st, u.newer)

	code, stdout, stderr = u.virga(t, "cluster", "join", "node-3", "--wipe", "node-3:data", "--env", u.name)
	if code != 0 {
		t.Fatalf("cluster join node-3 --wipe node-3:data = %d, %q, %q, want 0", code, stdout, stderr)
	}

	u.eventually(t, e, cluster.Healthy)
	u.updated(t)

	t.Logf("SETTLED: the reinstall of node-3 on the release the others run took %s", took.Round(time.Second))
}

// eventually waits on the environment, on a run of its own, until check holds.
func (u *updateTest) eventually(t *testing.T, e *env.Env, check model.Check) {
	t.Helper()

	r, err := runtime.Start(runtime.Options{
		Out:     t.Output(),
		Target:  runtime.ForEnv(e),
		Modules: suite.Modules(),
		Machine: func(node string) runtime.Machine { return e.Machine(node) },
	})
	if err != nil {
		t.Fatal(err)
	}

	err = errors.Join(r.Wait(t.Context(), plan.Wait{Name: "eventually", Check: check, Deadline: 5 * time.Minute}), r.Close())
	if err != nil {
		t.Fatalf("waiting on environment %s: %v", u.name, err)
	}
}

func (u *updateTest) reboot(t *testing.T) {
	code, stdout, stderr := u.virga(t, "incusos", "reboot", "node-2", "--env", u.name)
	if code != 0 {
		t.Fatalf("incusos reboot node-2 = %d, %q, %q, want 0", code, stdout, stderr)
	}

	log, err := runtime.OpenRecords("").Log(suite.DoneOperation(stdout))
	if err != nil {
		t.Fatalf("the log of the reboot: %v", err)
	}

	for _, s := range []string{"evacuate node-2", "reboot node-2", "restore node-2"} {
		suite.OutcomeAt(t, log, s, "done")
	}

	note := "note evacuating node-2 stops 1 instance until the restore, kept there by a device: default/" + u.probe.Instance + " (device data)"
	if !suite.HasLine(stdout, note) {
		t.Fatalf("the reboot has no line %q", note)
	}

	inst, _, err := suite.NodeClient(t, suite.Open(t, u.name), "node-2").GetInstance(u.probe.Instance)
	if err != nil {
		t.Fatalf("the probe's container after the reboot: %v", err)
	}

	if !cluster.IsRunning(inst.Status) || inst.Location != "node-2" {
		t.Fatalf("the probe's container is %s on %s after the reboot, want it Running on node-2", inst.Status, inst.Location)
	}

	u.probe.Check(t, probe.MarkerIntact)
}

func (u *updateTest) delete(t *testing.T) {
	pool := suite.Open(t, u.name).Settings.Pool

	code, stdout, stderr := u.virga(t, "env", "delete", u.name)
	if code != 0 {
		t.Fatalf("env delete = %d, %q, %q, want 0", code, stdout, stderr)
	}

	suite.RequireGone(t, u.name, pool)
}

// records are the ids of the operations virga operation list lists.
func (u *updateTest) records(t *testing.T) []string {
	t.Helper()

	code, stdout, stderr := u.virga(t, "operation", "list", "--format", "json")
	if code != 0 {
		t.Fatalf("operation list = %d, %q, want 0", code, stderr)
	}

	var list []runtime.Record

	err := json.Unmarshal([]byte(stdout), &list)
	if err != nil {
		t.Fatalf("operation list --format json: %v", err)
	}

	var ids []string
	for _, r := range list {
		ids = append(ids, r.ID)
	}

	return ids
}

// status is the model virga status --format json prints.
func (u *updateTest) status(t *testing.T) *model.Cluster {
	t.Helper()

	code, stdout, stderr := u.virga(t, "status", "--format", "json", "--env", u.name)
	if code != 0 {
		t.Fatalf("status = %d, %q, want 0", code, stderr)
	}

	var doc struct {
		Model json.RawMessage `json:"model"`
	}

	err := json.Unmarshal([]byte(stdout), &doc)
	if err != nil {
		t.Fatalf("status --format json: %v", err)
	}

	m, err := model.Decode(doc.Model, module.Codec(u.setup.Modules))
	if err != nil {
		t.Fatalf("the model status printed: %v", err)
	}

	return m
}

// virga runs a command line with the setup's modules, layers and topology.
func (u *updateTest) virga(t *testing.T, args ...string) (int, string, string) {
	t.Helper()

	return suite.RunVirga(t.Context(), t, cli.Config{Modules: u.setup.Modules, Topology: u.setup.Topology, Layers: u.setup.Layers}, args...)
}

// everyMember holds when the cluster has three members and want holds of each, with its node as incusos read it.
func everyMember(want func(name string, m model.Member, n incusos.Node) error) model.Check {
	return func(c *model.Cluster) error {
		if len(c.Members) != 3 {
			return fmt.Errorf("the cluster has the members %q, want three", slices.Sorted(maps.Keys(c.Members)))
		}

		var errs []error
		for _, name := range slices.Sorted(maps.Keys(c.Members)) {
			errs = append(errs, want(name, c.Members[name], incusos.From(c).Nodes[name]))
		}

		return errors.Join(errs...)
	}
}

// incusOf is the friendly version of the Incus node runs as incusos read it in c, "" when c is nil or has none.
func incusOf(c *model.Cluster, node string) string {
	if c == nil {
		return ""
	}

	return incusos.From(c).Nodes[node].Applications["incus"].FriendlyVersion
}

// watchMembers observes e every watchInterval on a run of its own until stop. stop is a line for each change of a member's status, its node's route, whether it was read, whether its fallback listener is active and its Incus, and the last model.
func watchMembers(t *testing.T, e *env.Env) (stop func() ([]string, *model.Cluster)) {
	t.Helper()

	r, err := runtime.Start(runtime.Options{
		Target:  runtime.ForEnv(e),
		Modules: suite.Modules(),
		Machine: func(node string) runtime.Machine { return e.Machine(node) },
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	ended := make(chan struct{})

	var (
		lines []string
		last  *model.Cluster
	)

	go func() {
		defer close(ended)

		seen := map[string]string{}
		tick := time.NewTicker(watchInterval)

		defer tick.Stop()

		for {
			m, err := r.Observe(ctx)

			switch {
			case ctx.Err() != nil:
				return
			case err != nil && seen[""] != err.Error():
				seen[""] = err.Error()
				lines = append(lines, time.Now().UTC().Format(time.TimeOnly)+" the observation failed: "+err.Error())
			case err == nil:
				seen[""] = ""
				last = m
				lines = append(lines, changes(seen, m)...)
			}

			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()

	return func() ([]string, *model.Cluster) {
		cancel()
		<-ended

		err := r.Close()
		if err != nil {
			t.Errorf("closing the watcher's log: %v", err)
		}

		return lines, last
	}
}

// changes are the lines of each node of m whose state differs from the one seen, which it updates.
func changes(seen map[string]string, m *model.Cluster) []string {
	var lines []string

	for _, name := range slices.Sorted(maps.Keys(m.Nodes)) {
		state := memberState(m, name)
		if seen[name] == state {
			continue
		}

		seen[name] = state
		lines = append(lines, fmt.Sprintf("%s %s: %s%s", time.Now().UTC().Format(time.TimeOnly), name, state, unread(m, name)))
	}

	return lines
}

// memberState is the member's status, its node's route, whether it was read, whether its fallback listener is active and its Incus.
func memberState(m *model.Cluster, name string) string {
	member, listed := m.Members[name]
	n := incusos.From(m).Nodes[name]

	status := string(member.Status)
	if !listed {
		status = "not listed"
	}

	if member.Message != "" && member.Status != model.Online {
		status += " (" + member.Message + ")"
	}

	read := "read"
	if n.Unread != "" {
		read = "unread"
	}

	return fmt.Sprintf("%s, route %s, %s, fallback active %t, incus %s", status, cmp.Or(string(n.Route), "none"), read, n.Fallback.Active, cmp.Or(incusOf(m, name), "unknown"))
}

// unread is ", unread: <why>" of a node whose IncusOS API wasn't read, "" of one that was.
func unread(m *model.Cluster, name string) string {
	why := incusos.From(m).Nodes[name].Unread
	if why == "" {
		return ""
	}

	return ", unread: " + why
}

// detachedOperation is the id in the line operation <id>: detached of what a run printed, "" when it has none.
func detachedOperation(stdout string) string {
	for line := range strings.Lines(stdout) {
		rest, ok := strings.CutPrefix(line, "operation ")
		id, _, detached := strings.Cut(rest, ": detached")

		if ok && detached {
			return id
		}
	}

	return ""
}
