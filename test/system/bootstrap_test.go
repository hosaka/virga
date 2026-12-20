//go:build system

package system

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/env"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/install"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/runtime"
	"hosaka.cc/virga/test/hooked"
	"hosaka.cc/virga/topology"
)

// installedSnapshot is the snapshot of every node as env create left it, which restore goes back to.
const installedSnapshot = "installed"

// stopGrace is how long a node may take to shut down before it is stopped by force.
const stopGrace = time.Minute

// joinWait is how long the failed join behind the engine's back may take to end.
const joinWait = 2 * time.Minute

// bootstrapTest is the environment TestBootstrap's steps share, each working on what the ones before it left.
type bootstrapTest struct {
	name     string
	topology *topology.Topology
	log      *hooked.Log
	kill     context.CancelFunc // set: a's step at the moment killAt cancels the run, once
	killAt   string             // a hook's moment, "formed" or "before node-3"
	env      *env.Env           // set by create
	killed   string             // the operation the kill left unfinished, set by killed
}

func TestBootstrap(t *testing.T) {
	n := name(t)
	top := topology.Reference()
	top.Name = n

	b := &bootstrapTest{name: n, topology: top, log: &hooked.Log{}}

	steps := []struct {
		name string
		run  func(t *testing.T)
	}{
		{"create", b.create},
		{"record", func(t *testing.T) { b.record(t, "three-installed.json") }},
		{"dryrun", b.dryRun},
		{"killed", b.killedRun},
		{"resume", b.resume},
		{"formed", b.formed},
		{"again", b.again},
		{"hooks", b.hooks},
		{"founder", b.founder},
		{"join", b.join},
		{"settles", b.settles},
		{"delete", b.delete},
	}

	for _, step := range steps {
		if !t.Run(step.name, step.run) {
			t.FailNow()
		}
	}
}

func (b *bootstrapTest) create(t *testing.T) {
	s := settings(t)
	args := []string{"env", "create", b.name, "--pool", s.Pool, "--secureboot=" + strconv.FormatBool(s.SecureBoot)}

	version := testRelease()
	if version != "" {
		args = append(args, "--release", version)
	}

	code, stdout, stderr := b.virga(t, args...)
	if code != 0 {
		t.Fatalf("env create = %d, %q, want 0", code, stderr)
	}

	lines := strings.Split(stdout, "\n")
	lastStart := -1

	for _, node := range b.nodes() {
		if !slices.Contains(lines, "install: "+node+": step 8, installed") {
			t.Fatalf("env create printed no line that %s is installed", node)
		}

		start := slices.IndexFunc(lines, func(line string) bool { return strings.HasPrefix(line, "install: "+node+": step 2,") })
		if start < 0 {
			t.Fatalf("env create printed no step 2 line of %s", node)
		}

		lastStart = max(lastStart, start)
	}

	firstEnd := slices.IndexFunc(lines, func(line string) bool {
		return strings.HasPrefix(line, "install: ") && strings.Contains(line, ": step 8,")
	})
	if lastStart > firstEnd {
		t.Fatalf("a node's step 8 line comes before another node's step 2 line, the installs didn't run at once")
	}

	b.env = open(t, b.name)
	if version != "" && b.env.Release != version {
		t.Fatalf("the environment is at %s, VIRGA_RELEASE names %s", b.env.Release, version)
	}

	b.eachNode(t, func(node string) error {
		m := b.env.Machine(node)

		err := m.Stop(stopGrace)
		if err != nil {
			return err
		}

		err = m.Snapshot(installedSnapshot)
		if err != nil {
			return err
		}

		return b.start(t.Context(), node)
	})
}

func (b *bootstrapTest) dryRun(t *testing.T) {
	before := projectConfig(t, b.name)

	code, stdout, stderr := b.virga(t, "cluster", "bootstrap", "--dry-run")
	if code != 0 || !hasLine(stdout, "step form the cluster on node-1: to do") {
		t.Fatalf("cluster bootstrap --dry-run = %d, %q, %q, want 0 and the form step to do", code, stdout, stderr)
	}

	list, err := runtime.OpenRecords("").List()
	if err != nil {
		t.Fatal(err)
	}

	if slices.ContainsFunc(list, func(r runtime.Record) bool { return r.Target == b.name }) {
		t.Fatalf("the dry run left a record")
	}

	if !maps.Equal(projectConfig(t, b.name), before) {
		t.Fatalf("the dry run changed the environment's keys")
	}

	code, stdout, stderr = b.virga(t, "cluster", "healthy")
	if code != 1 || !strings.Contains(stdout, "no cluster is formed") {
		t.Fatalf("cluster healthy = %d, %q, %q, want 1 and no cluster formed", code, stdout, stderr)
	}
}

func (b *bootstrapTest) killedRun(t *testing.T) {
	before := len(b.log.Lines())
	b.killed = b.bootstrapKilled(t, "formed")

	code, stdout, stderr := b.virga(t, "operation", "list", "--format", "csv")
	if code != 0 || !slices.ContainsFunc(records(t, stdout), func(r []string) bool { return r[0] == b.killed && r[3] == string(runtime.Unfinished) }) {
		t.Fatalf("operation list = %d, %q, %q, want %s unfinished", code, stdout, stderr, b.killed)
	}

	// The kill stops the run at its first hooked step, so a hooked gate it logged was checked before that step.
	lines := b.log.Lines()[before:]
	firstDo := slices.IndexFunc(lines, func(line string) bool { return strings.Contains(line, " do ") })

	if firstDo < 0 || slices.ContainsFunc(lines[firstDo:], func(line string) bool { return strings.Contains(line, " gate ") }) {
		t.Fatalf("the killed run's hooked log is %q, want every gate before the first do", lines)
	}

	for _, label := range []string{"a", "b"} {
		for _, moment := range []string{"formed", "before node-2", "after node-2", "before node-3", "after node-3"} {
			if !slices.Contains(lines[:firstDo], label+" gate "+moment) {
				t.Fatalf("the killed run's hooked log is %q, want %s's gate at %s before the first do", lines, label, moment)
			}
		}
	}

	code, _, stderr = b.virga(t, "cluster", "bootstrap")
	if code != 2 || !strings.Contains(stderr, "virga operation resume "+b.killed) || !strings.Contains(stderr, "virga operation abandon "+b.killed) {
		t.Fatalf("cluster bootstrap with %s unfinished = %d, %q, want 2 naming its resume and abandon", b.killed, code, stderr)
	}

	requireUnlocked(t, b.name)
	b.record(t, "founded.json")
}

func (b *bootstrapTest) resume(t *testing.T) {
	code, stdout, stderr := b.virga(t, "operation", "resume", b.killed)
	if code != 0 {
		t.Fatalf("operation resume %s = %d, %q, want 0", b.killed, code, stderr)
	}

	for _, line := range []string{"step form the cluster on node-1: done already", "step join node-2: done", "step join node-3: done", "post every node is an online member: ok"} {
		if !hasLine(stdout, line) {
			t.Fatalf("operation resume printed no line %q", line)
		}
	}

	rec, err := runtime.OpenRecords("").Get(b.killed)
	if err != nil || rec.Status != runtime.Done || len(rec.Runs) != 2 {
		t.Fatalf("the record of %s is %+v, %v, want it done with two runs", b.killed, rec, err)
	}
}

func (b *bootstrapTest) formed(t *testing.T) {
	for _, check := range [][]string{{"cluster", "healthy"}, {"incusos", "ready"}} {
		code, stdout, stderr := b.virga(t, check...)
		if code != 0 {
			t.Fatalf("%s = %d, %q, %q, want 0", strings.Join(check, " "), code, stdout, stderr)
		}
	}

	code, stdout, stderr := b.virga(t, "status")
	if code != 0 {
		t.Fatalf("status = %d, %q, want 0", code, stderr)
	}

	for _, node := range b.nodes() {
		member, clustered := tableCell(stdout, node, "MEMBER"), tableCell(stdout, node, "CLUSTERED")
		if member != string(cluster.Online) || clustered != "yes" {
			t.Fatalf("%s is member %q and clustered %q, want Online and yes", node, member, clustered)
		}
	}

	b.requireClustered(t, "node-1")

	var kept incusos.Kept

	err := json.Unmarshal([]byte(projectConfig(t, b.name)["user.virga.kept.incusos"]), &kept)
	if err != nil {
		t.Fatalf("the project's user.virga.kept.incusos: %v", err)
	}

	for _, node := range b.nodes() {
		if !slices.Contains(kept.Pools, incusos.KeptPool{Node: node, Drive: "data", Pool: "data"}) {
			t.Fatalf("incusos kept %+v, want pool data on %s's drive data", kept.Pools, node)
		}
	}

	b.record(t, "clustered.json")
}

func (b *bootstrapTest) again(t *testing.T) {
	before := projectConfig(t, b.name)

	code, stdout, stderr := b.virga(t, "cluster", "bootstrap")
	if code != 0 || !hasLine(stdout, "step form the cluster on node-1: done already") {
		t.Fatalf("cluster bootstrap on the cluster = %d, %q, %q, want 0 with the form step done already", code, stdout, stderr)
	}

	// A first run's record has the run's id.
	id := doneOperation(stdout)
	if id == "" {
		t.Fatalf("cluster bootstrap on the cluster printed %q, want a line operation <id>: done", stdout)
	}

	for line := range strings.Lines(stdout) {
		step, ok := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "step ")
		name, status, _ := strings.Cut(step, ": ")

		if ok && !strings.HasPrefix(name, "a ") && !strings.HasPrefix(name, "b ") && status != "done already" {
			t.Fatalf("cluster bootstrap on the cluster printed %q, want every step but the hooked ones done already", line)
		}
	}

	changes := b.changes(runLog(t, id))
	if len(changes) > 0 {
		t.Fatalf("cluster bootstrap on the cluster changed the nodes: %q", changes)
	}

	if !maps.Equal(projectConfig(t, b.name), before) {
		t.Fatalf("cluster bootstrap on the cluster changed the environment's keys")
	}
}

func (b *bootstrapTest) hooks(t *testing.T) {
	lines := b.log.Lines()

	for _, moment := range []string{"formed", "before node-2"} {
		first, second := slices.Index(lines, "a do "+moment), slices.Index(lines, "b do "+moment)
		if first < 0 || second < 0 || first > second {
			t.Fatalf("the hooked log is %q, want a's step at %s before b's", lines, moment)
		}
	}
}

func (b *bootstrapTest) founder(t *testing.T) {
	b.restore(t)

	code, stdout, stderr := b.virga(t, "cluster", "bootstrap", "--founder", "node-2")
	if code != 0 || !hasLine(stdout, "step form the cluster on node-2: done") || !hasLine(stdout, "step join node-1: done") {
		t.Fatalf("cluster bootstrap --founder node-2 = %d, %q, %q, want 0 with node-2 forming the cluster and node-1 joining", code, stdout, stderr)
	}

	code, stdout, stderr = b.virga(t, "cluster", "healthy")
	if code != 0 {
		t.Fatalf("cluster healthy = %d, %q, %q, want 0", code, stdout, stderr)
	}

	b.requireClustered(t, "node-2")
}

// join joins node-3, its drive wiped, to the cluster a bootstrap killed before node-3's storage left.
func (b *bootstrapTest) join(t *testing.T) {
	b.restore(t)

	id := b.bootstrapKilled(t, "before node-3")

	code, stdout, stderr := b.virga(t, "operation", "abandon", id)
	if code != 0 {
		t.Fatalf("operation abandon %s = %d, %q, %q, want 0", id, code, stdout, stderr)
	}

	before := projectConfig(t, b.name)

	code, stdout, stderr = b.virga(t, "cluster", "join", "node-3", "--wipe", "node-2:data", "--dry-run")
	if code != 2 || !strings.Contains(stderr, "--wipe node-2:data") {
		t.Fatalf("cluster join node-3 --wipe node-2:data --dry-run = %d, %q, %q, want 2 naming --wipe node-2:data", code, stdout, stderr)
	}

	rec, err := runtime.OpenRecords("").Unfinished(runtime.ForEnv(b.env).ID)
	if err != nil || rec != nil {
		t.Fatalf("after the refused join the environment's unfinished operation is %+v, %v, want none", rec, err)
	}

	if !maps.Equal(projectConfig(t, b.name), before) {
		t.Fatalf("the refused join changed the environment's keys")
	}

	code, stdout, stderr = b.virga(t, "cluster", "join", "node-3", "--wipe", "node-3:data")
	if code != 0 {
		t.Fatalf("cluster join node-3 --wipe node-3:data = %d, %q, %q, want 0", code, stdout, stderr)
	}

	for _, line := range []string{"step wipe node-3:data: done", "step create pool data on node-3: done", "step join node-3: done", "post node-3 is an online member: ok"} {
		if !hasLine(stdout, line) {
			t.Fatalf("cluster join node-3 --wipe node-3:data printed %q, want the line %q", stdout, line)
		}
	}

	code, stdout, stderr = b.virga(t, "cluster", "healthy")
	if code != 0 {
		t.Fatalf("cluster healthy = %d, %q, %q, want 0", code, stdout, stderr)
	}

	b.requireClustered(t, "node-1")
}

// settles is what a join that fails on its pools leaves in the trust store, and whether the resume's clear step deletes it.
func (b *bootstrapTest) settles(t *testing.T) {
	b.restore(t)

	id := b.bootstrapKilled(t, "formed")
	founder := nodeClient(t, b.env, "node-1")
	b.failJoin(t, founder)

	certificates, err := founder.GetCertificates()
	if err != nil {
		t.Fatal(err)
	}

	found := slices.ContainsFunc(certificates, func(c api.Certificate) bool { return c.Type == api.CertificateTypeServer && c.Name == "node-3" })
	t.Logf("SETTLED: a failed join leaves the certificate trusted: %v", found)

	server, _, err := founder.GetServer()
	if err != nil {
		t.Fatal(err)
	}

	t.Logf("SETTLED: on Incus %s", server.Environment.ServerVersion)

	code, stdout, stderr := b.virga(t, "operation", "resume", id)
	if code != 0 {
		t.Fatalf("operation resume %s after the failed join = %d, %q, want 0", id, code, stderr)
	}

	deleted := slices.ContainsFunc(strings.Split(stdout, "\n"), func(line string) bool {
		return strings.Contains(line, "deleted the server certificate") && strings.Contains(line, "named node-3")
	})
	t.Logf("SETTLED: the resume's clear step deleted a certificate: %v", deleted)

	code, stdout, stderr = b.virga(t, "cluster", "healthy")
	if code != 0 {
		t.Fatalf("cluster healthy = %d, %q, %q, want 0", code, stdout, stderr)
	}
}

func (b *bootstrapTest) delete(t *testing.T) {
	code, stdout, stderr := b.virga(t, "env", "delete", b.name)
	if code != 0 {
		t.Fatalf("env delete = %d, %q, %q, want 0", code, stdout, stderr)
	}

	requireGone(t, b.name, b.env.Settings.Pool)
}

// bootstrapKilled runs cluster bootstrap with the kill armed at moment, which has to leave the operation unfinished, and is its id.
func (b *bootstrapTest) bootstrapKilled(t *testing.T, moment string) string {
	t.Helper()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	b.kill, b.killAt = cancel, moment

	code, _, stderr := runVirga(ctx, t, b.config(), "cluster", "bootstrap")
	if b.kill != nil {
		t.Fatalf("cluster bootstrap = %d, %q, and a's step at the moment %s never ran", code, stderr, moment)
	}

	rec, err := runtime.OpenRecords("").Unfinished(runtime.ForEnv(b.env).ID)
	if err != nil || rec == nil {
		t.Fatalf("the environment's unfinished operation is %v, %v, want the killed bootstrap", rec, err)
	}

	if code != 1 || !strings.Contains(stderr, "virga operation resume "+rec.ID) {
		t.Fatalf("the killed cluster bootstrap = %d, %q, want 1 naming virga operation resume %s", code, stderr, rec.ID)
	}

	requireUnlocked(t, b.name)

	return rec.ID
}

// onDo is a's step: at the moment killAt with the kill armed, it cancels the run and disarms the kill.
func (b *bootstrapTest) onDo(ctx context.Context, moment string) error {
	if moment != b.killAt || b.kill == nil {
		return nil
	}

	b.kill()
	b.kill = nil

	return ctx.Err()
}

// failJoin joins node-3 behind the engine's back with a source of pool data that doesn't exist, and fails the test unless the join fails.
func (b *bootstrapTest) failJoin(t *testing.T, founder incus.InstanceServer) {
	t.Helper()

	server, _, err := founder.GetServer()
	if err != nil {
		t.Fatal(err)
	}

	o, err := founder.CreateClusterMember(api.ClusterMembersPost{ServerName: "node-3"})
	if err != nil {
		t.Fatalf("a join token for node-3: %v", err)
	}

	given := o.Get()

	token, err := given.ToClusterJoinToken()
	if err != nil {
		t.Fatalf("the join token for node-3: %v", err)
	}

	addresses := runtime.ForEnv(b.env).Addresses

	o, err = nodeClient(t, b.env, "node-3").UpdateCluster(api.ClusterPut{
		Cluster: api.Cluster{
			ServerName:   "node-3",
			Enabled:      true,
			MemberConfig: []api.ClusterMemberConfigKey{{Entity: "storage-pool", Name: "data", Key: "source", Value: "nope/incus"}},
		},
		ClusterAddress:     addresses["node-1"],
		ClusterCertificate: server.Environment.Certificate,
		ServerAddress:      addresses["node-3"],
		ClusterToken:       token.String(),
	}, "")
	if err == nil {
		ctx, cancel := context.WithTimeout(t.Context(), joinWait)
		defer cancel()

		err = o.WaitContext(ctx)
	}

	// Failing on its pool, the join failed after Incus trusted node-3, which is what settles asks about.
	if err == nil || (!strings.Contains(err.Error(), "nope/incus") && !strings.Contains(err.Error(), `storage pool "data"`)) {
		t.Fatalf("the join of node-3 with nope/incus as the source of pool data = %v, want it to fail on that source", err)
	}

	t.Logf("the join of node-3 with nope/incus as the source of pool data failed: %v", err)
}

// requireClustered checks through a plain client of node that the members are the topology's nodes, each with pool data Created on its own source.
func (b *bootstrapTest) requireClustered(t *testing.T, node string) {
	t.Helper()

	srv := nodeClient(t, b.env, node)

	members, err := srv.GetClusterMembers()
	if err != nil {
		t.Fatal(err)
	}

	var names []string
	for _, m := range members {
		names = append(names, m.ServerName)
	}

	slices.Sort(names)

	if !slices.Equal(names, b.nodes()) {
		t.Fatalf("the members are %q, want %q", names, b.nodes())
	}

	for _, member := range names {
		pool, _, err := srv.UseTarget(member).GetStoragePool("data")
		if err != nil || pool.Status != api.StoragePoolStatusCreated || pool.Config["source"] != "data/"+incusos.IncusVolume {
			t.Fatalf("pool data on %s is %+v, %v, want it Created with the source data/incus", member, pool, err)
		}
	}
}

// restore brings every node back to its installed snapshot, with nothing kept and no operation unfinished, and starts it until it's ready.
func (b *bootstrapTest) restore(t *testing.T) {
	t.Helper()

	ctx := t.Context()

	b.eachNode(t, func(node string) error {
		m := b.env.Machine(node)

		err := m.Stop(stopGrace)
		if err != nil {
			return err
		}

		return m.Restore(installedSnapshot)
	})

	target := runtime.ForEnv(b.env)

	err := target.Keeper.Save(ctx, "", "incusos", nil)
	if err != nil {
		t.Fatal(err)
	}

	records := runtime.OpenRecords("")

	rec, err := records.Unfinished(target.ID)
	if err != nil {
		t.Fatal(err)
	}

	if rec != nil {
		err = records.Abandon(rec.ID)
		if err != nil {
			t.Fatal(err)
		}
	}

	b.eachNode(t, func(node string) error { return b.start(ctx, node) })
}

// start starts node's machine and waits until its IncusOS is ready.
func (b *bootstrapTest) start(ctx context.Context, node string) error {
	err := b.env.Machine(node).Start()
	if err != nil {
		return err
	}

	return install.Ready(ctx, b.env, node)
}

// eachNode runs do on every node at once, and fails the test with every error.
func (b *bootstrapTest) eachNode(t *testing.T, do func(node string) error) {
	t.Helper()

	nodes := b.nodes()
	errs := make([]error, len(nodes))

	var wg sync.WaitGroup
	for i, node := range nodes {
		wg.Go(func() { errs[i] = do(node) })
	}

	wg.Wait()

	err := errors.Join(errs...)
	if err != nil {
		t.Fatal(err)
	}
}

// changes are the lines of log that are requests to a node other than GET.
func (b *bootstrapTest) changes(log string) []string {
	hosts := map[string]bool{}

	for _, address := range runtime.ForEnv(b.env).Addresses {
		host, _, err := net.SplitHostPort(address)
		if err == nil {
			hosts[host] = true
		}
	}

	var changes []string

	for line := range strings.Lines(log) {
		fields := strings.Fields(line)
		if len(fields) < 3 || !slices.Contains([]string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}, fields[1]) {
			continue
		}

		u, err := url.Parse(fields[2])
		if err == nil && hosts[u.Hostname()] {
			changes = append(changes, line)
		}
	}

	return changes
}

// nodeClient is a plain Incus client of node's own API with the environment's certificate.
func nodeClient(t *testing.T, e *env.Env, node string) incus.InstanceServer {
	t.Helper()

	srv, err := incus.ConnectIncus("https://"+runtime.ForEnv(e).Addresses[node], &incus.ConnectionArgs{
		TLSClientCert:      string(e.ClientCertificate),
		TLSClientKey:       string(e.ClientKey),
		InsecureSkipVerify: true,
	})
	if err != nil {
		t.Fatalf("connecting to %s's Incus: %v", node, err)
	}

	return srv
}

// virga runs a command line with the test's modules and topology, so --env names the environment.
func (b *bootstrapTest) virga(t *testing.T, args ...string) (int, string, string) {
	t.Helper()

	return runVirga(t.Context(), t, b.config(), args...)
}

// config has the modules incusos, cluster, b after a, and a, whose step may kill the run, the two hooked ones sharing the test's log.
func (b *bootstrapTest) config() cli.Config {
	return cli.Config{
		Modules: []module.Module{
			incusos.Module{},
			cluster.Module{},
			hooked.Module{Label: "b", After: []string{"a"}, Log: b.log},
			hooked.Module{Label: "a", Log: b.log, OnDo: b.onDo},
		},
		Topology: b.topology,
	}
}

// record runs model record with incusos and cluster alone, whose codec the decide tests read the model with.
func (b *bootstrapTest) record(t *testing.T, file string) {
	t.Helper()

	recordModel(t, cli.Config{Modules: modules(), Topology: b.topology}, file)
}

// nodes are the topology's nodes by name, in its order.
func (b *bootstrapTest) nodes() []string {
	var names []string
	for _, n := range b.topology.Nodes {
		names = append(names, n.Name)
	}

	return names
}

// doneOperation is the id in the line operation <id>: done of what a run printed, "" when it has none.
func doneOperation(stdout string) string {
	for line := range strings.Lines(stdout) {
		rest, ok := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "operation ")
		id, done := strings.CutSuffix(rest, ": done")

		if ok && done {
			return id
		}
	}

	return ""
}

// hasLine reports whether text has line as one of its lines.
func hasLine(text, line string) bool {
	return slices.Contains(strings.Split(text, "\n"), line)
}

// tableCell is the cell under header in node's row of a table that status printed, "" when it has none.
func tableCell(table, node, header string) string {
	var headers []string

	for line := range strings.Lines(table) {
		cells := strings.Split(line, "│")
		if len(cells) < 3 {
			continue
		}

		cells = cells[1 : len(cells)-1]
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}

		i := slices.Index(headers, header)

		switch {
		case headers == nil:
			headers = cells
		case cells[0] == node && i >= 0 && i < len(cells):
			return cells[i]
		}
	}

	return ""
}
