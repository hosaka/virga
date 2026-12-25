//go:build system

package system

import (
	"bytes"
	"cmp"
	"context"
	"encoding/csv"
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
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	osapi "github.com/lxc/incus-os/incus-osd/api"
	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/env"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/install"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/runtime"
)

// cliTest is the environment TestEnvCLI's steps share, each working on what the ones before it left.
type cliTest struct {
	name string
	env  *env.Env // set by create
}

func TestEnvCLI(t *testing.T) {
	c := &cliTest{name: name(t)}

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
	s := settings(t)
	version := testRelease(t)
	args := []string{"env", "create", c.name, "--release", version, "--pool", s.Pool, "--secureboot=" + strconv.FormatBool(s.SecureBoot)}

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

	requireUnlocked(t, c.name)

	c.env = open(t, c.name)
	if c.env.Release != version {
		t.Fatalf("the environment is at %s, the release under test is %s", c.env.Release, version)
	}

	before := projectConfig(t, c.name)

	code, _, stderr = c.virga(t, args...)
	if code != 2 || !strings.Contains(stderr, "virga env delete") {
		t.Fatalf("a second env create = %d, %q, want 2 naming virga env delete", code, stderr)
	}

	if !maps.Equal(projectConfig(t, c.name), before) {
		t.Fatalf("a refused env create changed the environment's keys")
	}

	requireUnlocked(t, c.name)
}

func (c *cliTest) list(t *testing.T) {
	code, stdout, stderr := c.virga(t, "env", "list", "--format", "csv")
	if code != 0 || !slices.ContainsFunc(records(t, stdout), func(r []string) bool { return r[0] == c.name && slices.Contains(r, c.env.Release) }) {
		t.Fatalf("env list = %d, %q, %q, want a record of %s at %s", code, stdout, stderr, c.name, c.env.Release)
	}

	address := c.env.NodeAddress("node-1").Addr().String()

	code, stdout, stderr = c.virga(t, "env", "show", c.name)
	if code != 0 || !strings.Contains(stdout, "subnet: "+c.env.Subnet.String()) || !strings.Contains(stdout, "address: "+address) || strings.Contains(stdout, "PRIVATE KEY") {
		t.Fatalf("env show = %d, %q, %q, want the subnet %s and node-1 at %s, and no key", code, stdout, stderr, c.env.Subnet, address)
	}

	code, stdout, stderr = c.virga(t, "release", "list", "--format", "csv")
	if code != 0 || !slices.ContainsFunc(records(t, stdout), func(r []string) bool { return r[0] == c.env.Release && r[2] == "yes" }) {
		t.Fatalf("release list = %d, %q, %q, want %s with its ISO", code, stdout, stderr, c.env.Release)
	}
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
	r := raw(t).UseProject(env.ProjectName(c.name))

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

	requireGone(t, c.name, c.env.Settings.Pool)
}

// unfinished leaves an unfinished operation on the environment, test.fail, whose one step fails, and returns its id.
func (c *cliTest) unfinished(t *testing.T) string {
	t.Helper()

	fail := op.New(op.Spec[struct{}]{Name: "fail", Plan: func(p *plan.Plan, _ *model.Cluster, _ struct{}) {
		p.Step(plan.Step{Name: "fail", Do: func(context.Context, *plan.Action) error { return plan.Final(errors.New("on purpose")) }})
	}})

	r, err := runtime.Start(runtime.Options{Target: runtime.ForEnv(c.env), Modules: modules()})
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

	return runVirga(t.Context(), t, c.config(), args...)
}

// config has both modules and the one-node topology under the test's name.
func (c *cliTest) config() cli.Config {
	return cli.Config{Modules: modules(), Topology: oneNodeTopology(c.name)}
}

// record runs model record into file, as recordModel does.
func (c *cliTest) record(t *testing.T, file string) {
	t.Helper()

	recordModel(t, c.config(), file)
}

// runVirga runs a command line in the test's process, built with config, and returns the exit code, stdout and stderr.
func runVirga(ctx context.Context, t *testing.T, config cli.Config, args ...string) (int, string, string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	code := cli.Run(ctx, config, args, &stdout, &stderr)
	t.Logf("virga %s = %d\n%s%s", strings.Join(args, " "), code, stdout.String(), stderr.String())

	return code, stdout.String(), stderr.String()
}

// recordModel runs model record, built with config, into $VIRGA_RECORD/<file>, or into the test's own directory when VIRGA_RECORD is unset.
func recordModel(t *testing.T, config cli.Config, file string) {
	t.Helper()

	path := filepath.Join(cmp.Or(os.Getenv("VIRGA_RECORD"), t.TempDir()), file)

	code, stdout, stderr := runVirga(t.Context(), t, config, "model", "record", path)
	if code != 0 {
		t.Fatalf("model record = %d, %q, %q", code, stdout, stderr)
	}

	data, err := os.ReadFile(path)
	if err != nil || bytes.Contains(data, []byte("PRIVATE KEY")) {
		t.Fatalf("the recorded model %s holds a key or can't be read: %v", path, err)
	}
}

// newestLog is the log of the newest run under $XDG_STATE_HOME/virga/runs.
func newestLog(t *testing.T) string {
	t.Helper()

	runs := runDirs(t)
	if len(runs) == 0 {
		t.Fatal("there is no run, want one at least")
	}

	return runLog(t, filepath.Base(slices.Max(runs)))
}

// newLog is the log of the one run that isn't in before, what runDirs gave earlier. Two runs begun in the same second have ids in no order, so newestLog can't tell them apart.
func newLog(t *testing.T, before []string) string {
	t.Helper()

	added := slices.DeleteFunc(runDirs(t), func(dir string) bool { return slices.Contains(before, dir) })
	if len(added) != 1 {
		t.Fatalf("there are %d new runs, want one", len(added))
	}

	return runLog(t, filepath.Base(added[0]))
}

// runDirs are the directories of the runs under $XDG_STATE_HOME/virga/runs.
func runDirs(t *testing.T) []string {
	t.Helper()

	runs, err := filepath.Glob(filepath.Join(os.Getenv("XDG_STATE_HOME"), "virga", "runs", "*"))
	if err != nil {
		t.Fatal(err)
	}

	return runs
}

// runLog is the log of run id under $XDG_STATE_HOME/virga/runs.
func runLog(t *testing.T, id string) string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(os.Getenv("XDG_STATE_HOME"), "virga", "runs", id, "log"))
	if err != nil {
		t.Fatalf("the log of run %s: %v", id, err)
	}

	return string(data)
}

// timeout waits on the environment for w, which has to time out, and returns what the run printed.
func (c *cliTest) timeout(t *testing.T, w plan.Wait) string {
	t.Helper()

	var out bytes.Buffer

	r, err := runtime.Start(runtime.Options{
		Out:     &out,
		Target:  runtime.ForEnv(c.env),
		Modules: modules(),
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

// modules are both of Virga's modules.
func modules() []module.Module {
	return []module.Module{incusos.Module{}, cluster.Module{}}
}

func open(t *testing.T, name string) *env.Env {
	t.Helper()

	e, err := env.Open(host(t), name)
	if err != nil {
		t.Fatalf("Open %s: %v", name, err)
	}

	return e
}

func projectConfig(t *testing.T, name string) map[string]string {
	t.Helper()

	p, _, err := raw(t).GetProject(env.ProjectName(name))
	if err != nil {
		t.Fatalf("raw GetProject %s: %v", env.ProjectName(name), err)
	}

	return p.Config
}

func records(t *testing.T, text string) [][]string {
	t.Helper()

	r, err := csv.NewReader(strings.NewReader(text)).ReadAll()
	if err != nil {
		t.Fatalf("reading %q as csv: %v", text, err)
	}

	return r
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
