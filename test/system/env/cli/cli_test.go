//go:build system

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	osapi "github.com/lxc/incus-os/incus-osd/api"
	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/install"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/runtime"
	"hosaka.cc/virga/test/suite"
)

// cliTest is the environment TestEnvCLI's steps share, each working on what the ones before it left.
type cliTest struct {
	name string
	env  *env.Env // set by create
}

func TestEnvCLI(t *testing.T) {
	c := &cliTest{name: suite.Name(t)}

	steps := []struct {
		name string
		run  func(t *testing.T)
	}{
		{"create", c.create},
		{"list", c.list},
		{"status", c.status},
		{"record", func(t *testing.T) { c.record(t, "installed.json") }},
		{"paused", c.paused},
		{"fallback", c.fallback},
		{"delete", c.delete},
	}

	for _, step := range steps {
		if !t.Run(step.name, step.run) {
			t.FailNow()
		}
	}
}

func (c *cliTest) create(t *testing.T) {
	s := suite.Settings(t)
	version := suite.Release(t)
	args := []string{"env", "create", c.name, "--release", version, "--pool", s.Pool}

	code, stdout, stderr := c.virga(t, args...)
	if code != 0 || !strings.Contains(stdout, "install: node-1: step 8, installed") || !strings.Contains(stdout, "is installed at") {
		t.Fatalf("env create = %d, %q, %q, want 0 with node-1's step 8 and the release", code, stdout, stderr)
	}

	log := newestLog(t)
	for _, want := range []string{"/1.0/instances", ":8443/os/1.0", "agent node-1: journalctl", "console node-1: "} {
		if !strings.Contains(log, want) {
			t.Fatalf("the log of env create has no line with %q", want)
		}
	}

	suite.RequireUnlocked(t, c.name)

	c.env = suite.Open(t, c.name)
	if c.env.Release != version {
		t.Fatalf("the environment is at %s, the release under test is %s", c.env.Release, version)
	}

	if c.env.Settings.SecureBoot != s.SecureBoot {
		t.Fatalf("env create found security.secureboot=%t, and VIRGA_SECUREBOOT says %t", c.env.Settings.SecureBoot, s.SecureBoot)
	}

	code, stdout, stderr = c.virga(t, "env", "snapshot", "list", c.name, "--format", "json")
	if code != 0 {
		t.Fatalf("env snapshot list = %d, %q, want 0", code, stderr)
	}

	// The setting is part of every layer's key.
	for _, state := range suite.LayerStates(t, stdout) {
		if (state.Layer == "empty" || state.Layer == "installed") && !state.Current {
			t.Errorf("env create left %s stale: %+v", state.Layer, state)
		}
	}

	before := suite.ProjectConfig(t, c.name)

	code, _, stderr = c.virga(t, args...)
	if code != 2 || !strings.Contains(stderr, "virga env delete") {
		t.Fatalf("a second env create = %d, %q, want 2 naming virga env delete", code, stderr)
	}

	if !maps.Equal(suite.ProjectConfig(t, c.name), before) {
		t.Fatalf("a refused env create changed the environment's keys")
	}

	suite.RequireUnlocked(t, c.name)
}

func (c *cliTest) list(t *testing.T) {
	code, stdout, stderr := c.virga(t, "env", "list", "--format", "csv")
	if code != 0 || !slices.ContainsFunc(suite.Records(t, stdout), func(r []string) bool { return r[0] == c.name && slices.Contains(r, c.env.Release) }) {
		t.Fatalf("env list = %d, %q, %q, want a record of %s at %s", code, stdout, stderr, c.name, c.env.Release)
	}

	u := c.listed(t)
	if u != nil {
		t.Fatalf("a new environment's use is %+v, want none", u)
	}

	code, stdout, stderr = c.virga(t, "env", "shell", c.name, "--", "true")
	if code != 0 {
		t.Fatalf("env shell -- true = %d, %q, %q, want 0", code, stdout, stderr)
	}

	u = c.listed(t)
	if u == nil || u.Test || u.Command != "virga env shell" {
		t.Fatalf("after a shell the use is %+v, want virga env shell's", u)
	}

	address := c.env.NodeAddress("node-1").Addr().String()

	code, stdout, stderr = c.virga(t, "env", "show", c.name)
	if code != 0 || !strings.Contains(stdout, "subnet: "+c.env.Subnet.String()) || !strings.Contains(stdout, "address: "+address) || strings.Contains(stdout, "PRIVATE KEY") {
		t.Fatalf("env show = %d, %q, %q, want the subnet %s and node-1 at %s, and no key", code, stdout, stderr, c.env.Subnet, address)
	}

	code, stdout, stderr = c.virga(t, "release", "list", "--format", "csv")
	if code != 0 || !slices.ContainsFunc(suite.Records(t, stdout), func(r []string) bool { return r[0] == c.env.Release && r[2] == "yes" }) {
		t.Fatalf("release list = %d, %q, %q, want %s with its ISO", code, stdout, stderr, c.env.Release)
	}
}

// listed is the use env list has of the environment. It fails the test unless the list says that its one machine runs, that it is new and that it is from the test's directory.
func (c *cliTest) listed(t *testing.T) *env.Use {
	t.Helper()

	code, stdout, stderr := c.virga(t, "env", "list", "--format", "json")

	var list []env.Summary

	err := json.Unmarshal([]byte(stdout), &list)
	if code != 0 || err != nil {
		t.Fatalf("env list --format json = %d, %q, %q, %v, want 0 and a document", code, stdout, stderr, err)
	}

	from, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}

	i := slices.IndexFunc(list, func(s env.Summary) bool { return s.Name == c.name })
	if i < 0 || list[i].Machines != 1 || list[i].Running != 1 || list[i].Created == nil || time.Since(*list[i].Created) > time.Hour || list[i].From != from {
		t.Fatalf("env list has %s, want %s with its one machine running, created within the hour from %s", stdout, c.name, from)
	}

	return list[i].Use
}

func (c *cliTest) status(t *testing.T) {
	out := map[string]string{}

	for _, format := range []string{"table", "compact", "csv", "json", "yaml"} {
		code, stdout, stderr := c.virga(t, "status", "--format", format)
		if code != 0 || strings.Contains(stdout, "PRIVATE KEY") {
			t.Fatalf("status --format %s = %d, %q, %q, want 0 and no key", format, code, stdout, stderr)
		}

		out[format] = stdout
	}

	row := tableRow(out["table"], "node-1")
	for _, cell := range []string{c.env.Release, "yes", "direct", ":8445"} {
		if !slices.Contains(row, cell) {
			t.Fatalf("node-1's row is %q, want %s in it", row, cell)
		}
	}

	for _, line := range []string{"ok    incusos.ready", "ok    incusos.diagnosable", "ok    incusos.trusted", "fail  cluster.healthy: no cluster is formed"} {
		if !strings.Contains(out["table"], line+"\n") {
			t.Fatalf("status has no line %q:\n%s", line, out["table"])
		}
	}

	var doc struct {
		Model struct {
			Incusos incusos.State `json:"incusos"`
			Cluster cluster.State `json:"cluster"`
		} `json:"model"`
	}

	err := json.Unmarshal([]byte(out["json"]), &doc)
	if err != nil {
		t.Fatalf("status --format json: %v", err)
	}

	n := doc.Model.Incusos.Nodes["node-1"]
	if !n.Ready || n.Route != incusos.RouteDirect || n.Uptime <= 0 || n.Applications["incus"].Version != c.env.Release || !doc.Model.Incusos.Virtual {
		t.Fatalf("node-1's IncusOS is %+v on a virtual cluster %v, want ready by the direct route, up, with incus at %s", n, doc.Model.Incusos.Virtual, c.env.Release)
	}

	if !slices.ContainsFunc(n.Drives, func(d incusos.Drive) bool { return d.Boot }) || n.Fallback.Address != ":8445" || n.Fallback.Active {
		t.Fatalf("node-1's drives are %+v and its fallback listener %+v, want a boot drive and an inactive listener on :8445", n.Drives, n.Fallback)
	}

	if doc.Model.Cluster.Nodes["node-1"] != (cluster.Node{Answers: true}) {
		t.Fatalf("node-1's Incus is %+v, want it answering and not clustered", doc.Model.Cluster.Nodes["node-1"])
	}
}

func (c *cliTest) paused(t *testing.T) {
	r := suite.Raw(t).UseProject(env.ProjectName(c.name))

	err := setState(r, "freeze")
	if err != nil {
		t.Fatalf("freezing node-1: %v", err)
	}

	t.Cleanup(func() {
		if t.Failed() {
			_ = setState(r, "unfreeze")
		}
	})

	out := c.timeout(t, plan.Wait{Name: "incusos.ready", Check: incusos.Ready, Deadline: time.Minute})

	for _, want := range []string{"node-1 doesn't answer", "diagnosis of"} {
		if !strings.Contains(out, want) {
			t.Fatalf("the wait on a paused node printed no %q", want)
		}
	}

	requireLineUnder(t, out, "console:", "IncusOS")

	if strings.Contains(out, "journal") {
		t.Fatalf("the diagnosis of a paused node has a journal")
	}

	c.record(t, "paused.json")

	err = setState(r, "unfreeze")
	if err != nil {
		t.Fatalf("unfreezing node-1: %v", err)
	}

	err = install.Ready(t.Context(), c.env, "node-1", nil)
	if err != nil {
		t.Fatalf("node-1 after its pause: %v", err)
	}
}

func (c *cliTest) fallback(t *testing.T) {
	ctx := t.Context()
	at := c.env.NodeAddress("node-1").Addr()
	direct := netip.AddrPortFrom(at, 8443).String()

	client, err := incusos.NewClient(runtime.ForEnv(c.env), incusos.Endpoint{Name: "node-1", Address: direct, Fallback: netip.AddrPortFrom(at, 8445).String()})
	if err != nil {
		t.Fatal(err)
	}

	const listener = "/1.0/system/fallback-listener"

	var f osapi.SystemFallbackListener

	err = client.Get(ctx, listener, &f)
	if err != nil {
		t.Fatal(err)
	}

	// The PUT replaces the whole configuration, and is refused without the trusted certificates.
	f.Config.Persistent = true

	err = client.Do(ctx, http.MethodPut, listener, osapi.SystemFallbackListener{Config: f.Config}, nil)
	if err != nil {
		t.Fatal(err)
	}

	poll(t, "the fallback listener is active", func() bool {
		var f osapi.SystemFallbackListener

		return client.Get(ctx, listener, &f) == nil && f.State.Active
	})

	err = client.Do(ctx, http.MethodPost, "/1.0/applications/incus/:stop", nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	// :stop returns before Incus is down.
	poll(t, "port 8443 refuses", func() bool {
		conn, err := net.DialTimeout("tcp", direct, 5*time.Second)
		if err == nil {
			_ = conn.Close()
		}

		return errors.Is(err, syscall.ECONNREFUSED)
	})

	byDirect := func(m *model.Cluster) error {
		route := incusos.From(m).Nodes["node-1"].Route
		if route != incusos.RouteDirect {
			return fmt.Errorf("node-1 answers by the %q route", route)
		}

		return nil
	}

	out := c.timeout(t, plan.Wait{Name: "direct", Check: byDirect, Deadline: 30 * time.Second})

	if !strings.Contains(out, "answers on its IncusOS API by the fallback route") {
		t.Fatalf("the diagnosis doesn't say node-1 answers by its fallback listener")
	}

	requireLineUnder(t, out, "incus-osd journal:", "Fallback HTTPS listener started")

	if strings.Contains(out, "console:") {
		t.Fatalf("the diagnosis of a node that answers has its console")
	}

	c.record(t, "fallback.json")
}

func (c *cliTest) delete(t *testing.T) {
	id := c.unfinished(t)

	code, stdout, stderr := c.virga(t, "env", "delete", c.name)
	if code != 0 || !strings.Contains(stdout, "abandoned the unfinished operation "+id+", test.fail") {
		t.Fatalf("env delete = %d, %q, %q, want 0 and operation %s abandoned", code, stdout, stderr, id)
	}

	rec, err := runtime.OpenRecords("").Get(id)
	if err != nil || rec.Status != runtime.Abandoned {
		t.Fatalf("the record of operation %s is %+v, %v, want it abandoned", id, rec, err)
	}

	suite.RequireGone(t, c.name, c.env.Settings.Pool)
}

// unfinished leaves an unfinished operation on the environment, test.fail, whose one step fails, and returns its id.
func (c *cliTest) unfinished(t *testing.T) string {
	t.Helper()

	fail := op.New(op.Spec[struct{}]{Name: "fail", Plan: func(p *plan.Plan, _ *model.Cluster, _ struct{}) {
		p.Step(plan.Step{Name: "fail", Do: func(context.Context, *plan.Action) error { return plan.Final(errors.New("on purpose")) }})
	}})

	r, err := runtime.Start(runtime.Options{Target: runtime.ForEnv(c.env), Modules: suite.Modules()})
	if err != nil {
		t.Fatal(err)
	}

	err = errors.Join(r.Operate(t.Context(), runtime.Request{Name: "test.fail", Intent: fail.With(struct{}{})}), r.Close())
	if err == nil || !strings.Contains(err.Error(), "on purpose") {
		t.Fatalf("test.fail = %v, want its step's error", err)
	}

	rec, err := r.Records().Unfinished(runtime.ForEnv(c.env).ID)
	if err != nil || rec == nil {
		t.Fatalf("the environment's unfinished operation is %v, %v, want test.fail's", rec, err)
	}

	return rec.ID
}

// virga runs a command line with both modules and the environment's topology, so --env names it, and returns the exit code, stdout and stderr.
func (c *cliTest) virga(t *testing.T, args ...string) (int, string, string) {
	t.Helper()

	return suite.RunVirga(t.Context(), t, c.config(), args...)
}

// config has both modules and the one-node topology under the test's name.
func (c *cliTest) config() cli.Config {
	return cli.Config{Modules: suite.Modules(), Topology: suite.OneNodeTopology(c.name)}
}

// record runs model record into file, as suite.RecordModel does.
func (c *cliTest) record(t *testing.T, file string) {
	t.Helper()

	suite.RecordModel(t, c.config(), file)
}

// newestLog is the log of the newest run under $XDG_STATE_HOME/virga/runs.
func newestLog(t *testing.T) string {
	t.Helper()

	runs := suite.RunDirs(t)
	if len(runs) == 0 {
		t.Fatal("there is no run, want one at least")
	}

	return suite.RunLog(t, filepath.Base(slices.Max(runs)))
}

// timeout waits on the environment for w, which has to time out, and returns what the run printed.
func (c *cliTest) timeout(t *testing.T, w plan.Wait) string {
	t.Helper()

	var out bytes.Buffer

	r, err := runtime.Start(runtime.Options{
		Out:     &out,
		Target:  runtime.ForEnv(c.env),
		Modules: suite.Modules(),
		Machine: func(node string) runtime.Machine { return c.env.Machine(node) },
	})
	if err != nil {
		t.Fatal(err)
	}

	err = errors.Join(r.Wait(t.Context(), w), r.Close())
	t.Logf("the wait printed:\n%s", out.String())

	if !errors.Is(err, runtime.ErrTimeout) {
		t.Fatalf("the wait for %s = %v, want ErrTimeout", w.Name, err)
	}

	return out.String()
}

// tableRow is the cells of the table's first row that holds cell.
func tableRow(table, cell string) []string {
	for line := range strings.Lines(table) {
		cells := strings.Fields(strings.ReplaceAll(line, "│", " "))
		if slices.Contains(cells, cell) {
			return cells
		}
	}

	return nil
}

// requireLineUnder checks that out has the line head, its indent aside, and that a line of the block indented under it holds want.
func requireLineUnder(t *testing.T, out, head, want string) {
	t.Helper()

	lines := strings.Split(out, "\n")

	for i, line := range lines {
		if strings.TrimSpace(line) != head {
			continue
		}

		indent := line[:len(line)-len(strings.TrimLeft(line, " "))] + "  "

		for _, under := range lines[i+1:] {
			if !strings.HasPrefix(under, indent) {
				break
			}

			if strings.Contains(under, want) {
				return
			}
		}
	}

	t.Fatalf("no line holding %q under %q", want, head)
}

// setState freezes or unfreezes node-1 behind the substrate's back.
func setState(r incus.InstanceServer, action string) error {
	operation, err := r.UpdateInstanceState("node-1", api.InstanceStatePut{Action: action, Timeout: -1}, "")
	if err != nil {
		return err
	}

	return operation.Wait()
}

// poll checks every second until done holds, and fails the test after a minute.
func poll(t *testing.T, what string, done func() bool) {
	t.Helper()

	deadline := time.Now().Add(time.Minute)

	for !done() {
		if time.Now().After(deadline) {
			t.Fatalf("not within a minute: %s", what)
		}

		time.Sleep(time.Second)
	}
}
