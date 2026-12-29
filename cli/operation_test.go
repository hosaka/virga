package cli_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/lxc/incus-os/incus-osd/api/seed"
	"github.com/lxc/incus/v7/shared/api"
	incustls "github.com/lxc/incus/v7/shared/tls"

	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/runtime"
	"hosaka.cc/virga/topology"
)

// world is the keys the ops module observes, which a step of mark sets.
type world struct {
	mu   sync.Mutex
	keys map[string]bool
}

func (w *world) put(key string) {
	w.mu.Lock()
	defer w.mu.Unlock()

	w.keys[key] = true
}

func (w *world) copy() map[string]bool {
	w.mu.Lock()
	defer w.mu.Unlock()

	return maps.Clone(w.keys)
}

// markArgs are the arguments of ops mark.
type markArgs struct {
	Key  string   `arg:"key" help:"the key to mark"`
	Fail bool     `flag:"fail" help:"add a step that fails after the key's"`
	Also []string `flag:"also" help:"another key to mark after it"`
}

// formsArgs are the arguments of ops forms.
type formsArgs struct {
	Fail bool `flag:"fail" help:"add a step that fails after the key's"`
}

// marksToo is a module that takes part in ops mark.
type marksToo interface {
	MarksToo()
}

// ops observes a copy of its world's keys. It owns the operations mark and forms, and has the checks ops.fine, which holds, and ops.broken, which doesn't.
type ops struct {
	w          *world
	operations []op.Definition
}

func newOps() ops {
	w := &world{keys: map[string]bool{}}

	mark := op.New(op.Spec[markArgs]{
		Name:        "mark",
		Summary:     "Mark a key of the test's world",
		Description: "Mark a key of the test's world, then each --also key.",
		Examples:    []string{"virga ops mark a", "virga ops mark a --also b --also c"},
		Plan:        w.planMark,
		TakesPart: func(m module.Module) bool {
			_, ok := m.(marksToo)

			return ok
		},
	})

	forms := op.New(op.Spec[formsArgs]{
		Name:        "forms",
		Summary:     "Form the test's cluster",
		Description: "Form the test's cluster, which marks the key formed.",
		Examples:    []string{"virga ops forms"},
		Plan: func(p *plan.Plan, c *model.Cluster, a formsArgs) {
			w.planMark(p, c, markArgs{Key: "formed", Fail: a.Fail})
		},
		Forms: true,
	})

	return ops{w: w, operations: []op.Definition{mark, forms}}
}

// planMark refuses the key "blocked", and "foreground" in a process --detach started, marks the key, fails with --fail, and marks each --also key.
func (w *world) planMark(p *plan.Plan, _ *model.Cluster, a markArgs) {
	p.Gate("key isn't blocked", func(*model.Cluster) error {
		switch {
		case a.Key == "blocked":
			return errors.New("the key is blocked")
		case a.Key == "foreground" && cli.Detached():
			return errors.New("the key is blocked in the background")
		}

		return nil
	})

	p.Step(plan.Step{Name: "mark " + a.Key, Do: w.set(a.Key), Done: marked(a.Key)})

	if a.Fail {
		p.Step(plan.Step{Name: "fail", Do: func(context.Context, *plan.Action) error { return errors.New("it fails") }})
	}

	for _, key := range a.Also {
		p.Step(plan.Step{Name: "mark " + key, Do: w.set(key), Done: marked(key)})
	}

	p.Post(a.Key+" is marked", marked(a.Key))
}

// set is a Do that sets key, "slow" after a second. "dies" ends a process --detach started.
func (w *world) set(key string) func(context.Context, *plan.Action) error {
	return func(ctx context.Context, _ *plan.Action) error {
		if key == "dies" && cli.Detached() {
			os.Exit(7) //nolint:revive // The process is to die without a word, as a killed one does.
		}

		if key == "slow" {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
		}

		w.put(key)

		return nil
	}
}

// marked is the check that the ops part has key.
func marked(key string) model.Check {
	return func(c *model.Cluster) error {
		keys, ok := c.Part("ops").(map[string]bool)
		if !ok || !keys[key] {
			return fmt.Errorf("%s isn't marked", key)
		}

		return nil
	}
}

func (ops) Name() string {
	return "ops"
}

func (ops) Reads() []string {
	return nil
}

func (o ops) Observe(context.Context, *module.Target, *model.Cluster, json.RawMessage) (any, error) {
	return o.w.copy(), nil
}

func (ops) DecodePart(data []byte) (any, error) {
	keys := map[string]bool{}
	err := json.Unmarshal(data, &keys)

	return keys, err
}

func (ops) Checks() []model.NamedCheck {
	return []model.NamedCheck{
		{Name: "ops.fine", Check: func(*model.Cluster) error { return nil }},
		{Name: "ops.broken", Check: func(*model.Cluster) error { return errors.New("it is broken") }},
	}
}

func (o ops) Operations() []op.Definition {
	return o.operations
}

// helper is a module that takes part in ops mark, where the module guest answers a hook of its own.
type helper struct {
	readsCluster
}

func (helper) Name() string {
	return "helper"
}

func (helper) MarksToo() {}

func (helper) TakesPartThrough(_ op.Definition, m module.Module) bool {
	return m == bare("guest")
}

// bare is a module of that name with no part, check or operation.
type bare string

func (b bare) Name() string {
	return string(b)
}

func (bare) Reads() []string {
	return nil
}

func (bare) Observe(context.Context, *module.Target, *model.Cluster, json.RawMessage) (any, error) {
	return nil, nil
}

func (bare) DecodePart([]byte) (any, error) {
	return nil, nil
}

func (bare) Checks() []model.NamedCheck {
	return nil
}

// opsConfig is the configuration of Virga's modules and o, asking confirm.
func opsConfig(o ops, confirm func(string) (bool, error)) cli.Config {
	return cli.Config{Modules: []module.Module{incusos.Module{}, cluster.Module{}, o}, Topology: topology.Reference(), Confirm: confirm}
}

// withOps runs the command line args with Virga's modules and o, asking confirm.
func withOps(t *testing.T, o ops, confirm func(string) (bool, error), args ...string) (int, string, string) {
	t.Helper()

	return runWith(t, opsConfig(o, confirm), args...)
}

// records are the operation records of the test's state.
func records(t *testing.T) []runtime.Record {
	t.Helper()

	list, err := runtime.OpenRecords("").List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	return list
}

func TestOperationNeedsYesOnARealCluster(t *testing.T) {
	nodes := lab(t)
	o := newOps()

	code, _, stderr := withOps(t, o, nil, "ops", "mark", "a", "--cluster", "lab")
	if code != 2 || !strings.Contains(stderr, "--yes") || len(o.w.copy()) != 0 || len(records(t)) != 0 {
		t.Fatalf("ops mark a without --yes = %d, %q, the world %v, want 2 naming --yes, nothing set and no record", code, stderr, o.w.copy())
	}

	code, stdout, stderr := withOps(t, o, nil, "ops", "mark", "a", "--cluster", "lab", "--yes")
	if code != 0 || !o.w.copy()["a"] {
		t.Fatalf("ops mark a --yes = %d, %q, %q, want 0 and a set", code, stdout, stderr)
	}

	fingerprint, err := incustls.CertFingerprintStr(nodes[0].Certificate())
	if err != nil {
		t.Fatalf("CertFingerprintStr: %v", err)
	}

	header := regexp.MustCompile(`(?m)^plan ops\.mark on lab: .*$`).FindString(stdout)
	addressed := slices.ContainsFunc(nodes, func(n *fake.Node) bool { return strings.Contains(header, n.Addr()) })

	if !addressed || !strings.Contains(header, "certificate "+fingerprint) || !strings.HasSuffix(header, ", 3 members") {
		t.Fatalf("ops mark a --yes prints the plan's header %q in\n%s\nwant it with an address of lab, its fingerprint and 3 members", header, stdout)
	}
}

func TestOperationConfirms(t *testing.T) {
	lab(t)
	o := newOps()

	var asked string

	answer := false
	confirm := func(prompt string) (bool, error) {
		asked = prompt

		return answer, nil
	}

	code, _, stderr := withOps(t, o, confirm, "ops", "mark", "a", "--cluster", "lab")
	if code != 2 || o.w.copy()["a"] {
		t.Fatalf("ops mark a not confirmed = %d, %q, want 2 and a not set", code, stderr)
	}

	answer = true

	code, _, stderr = withOps(t, o, confirm, "ops", "mark", "a", "--cluster", "lab")
	if code != 0 || !o.w.copy()["a"] || !strings.Contains(asked, "lab") {
		t.Fatalf("ops mark a confirmed = %d, %q after the prompt %q, want 0, a set and a prompt naming lab", code, stderr, asked)
	}
}

func TestOperationDryRun(t *testing.T) {
	lab(t)
	o := newOps()

	code, stdout, stderr := withOps(t, o, nil, "ops", "mark", "a", "--cluster", "lab", "--dry-run")
	if code != 0 || !strings.Contains(stdout, "step mark a: to do\n") || len(o.w.copy()) != 0 || len(records(t)) != 0 {
		t.Fatalf("ops mark a --dry-run = %d, %q, %q, want 0, the step to do, nothing set and no record", code, stdout, stderr)
	}
}

// opsAt is opsConfig of o whose topology is the reference's first nodes, at the addresses of nodes.
func opsAt(o ops, nodes ...*fake.Node) cli.Config {
	c := opsConfig(o, nil)
	c.Topology.Nodes = c.Topology.Nodes[:len(nodes)]

	for i, n := range nodes {
		c.Topology.Nodes[i].Address = n.Addr()
	}

	return c
}

// standalone makes node answer as the server name of no cluster.
func standalone(node *fake.Node, name string) {
	s := api.Server{}
	s.Auth = "trusted"
	s.Environment.ServerName = name

	node.Handle("/1.0", s)
}

func TestFormsTakesAClusterTheClientLacks(t *testing.T) {
	clientConfig(t, "remotes: {}\n", nil)

	nodes := []*fake.Node{fake.NewNode(t), fake.NewNode(t), fake.NewNode(t)}
	for i, n := range nodes {
		standalone(n, fmt.Sprintf("node-%d", i+1))
	}

	c := opsAt(newOps(), nodes...)

	code, stdout, stderr := runWith(t, c, "ops", "forms", "--cluster", "home", "--dry-run")
	if code != 0 || !strings.Contains(stdout, "plan ops.forms on home: not formed yet, 3 nodes\n") {
		t.Fatalf("ops forms --cluster home --dry-run = %d, %q, %q, want 0 and the header of home, not formed yet with 3 nodes", code, stdout, stderr)
	}

	for _, args := range [][]string{{"ops", "mark", "a", "--cluster", "home", "--dry-run"}, {"status", "--cluster", "home"}} {
		code, _, stderr := runWith(t, c, args...)
		if code != 2 || !strings.Contains(stderr, "the Incus client has no remote home") {
			t.Fatalf("%v = %d, %q, want 2 saying the Incus client has no remote home", args, code, stderr)
		}
	}
}

func TestFormsRefusesARemoteOfNoCluster(t *testing.T) {
	clientConfig(t, "remotes: {}\n", nil)

	node := fake.NewNode(t)
	standalone(node, "node-1")
	setRemote(t, node, node.Certificate())

	code, stdout, stderr := runWith(t, opsAt(newOps(), node), "ops", "forms", "--cluster", "home", "--dry-run")
	if code != 2 || !strings.Contains(stderr, "the server of the remote home isn't in a cluster") || !strings.Contains(stderr, "incus remote remove home") {
		t.Fatalf("ops forms --cluster home --dry-run through a remote = %d, %q, %q, want 2 saying its server isn't in a cluster and naming incus remote remove home", code, stdout, stderr)
	}
}

func TestOperationRefused(t *testing.T) {
	lab(t)
	o := newOps()

	code, _, stderr := withOps(t, o, nil, "ops", "mark", "blocked", "--cluster", "lab", "--yes")
	if code != 2 || !strings.Contains(stderr, "blocked") || len(o.w.copy()) != 0 || len(records(t)) != 0 {
		t.Fatalf("ops mark blocked = %d, %q, want 2 naming the gate, nothing set and no record", code, stderr)
	}
}

func TestOperationUsage(t *testing.T) {
	nodes := lab(t)
	o := newOps()

	code, _, stderr := withOps(t, o, nil, "ops", "mark", "--cluster", "lab")
	if code != 2 || !strings.Contains(stderr, "key") || !strings.Contains(stderr, "--help") {
		t.Fatalf("ops mark = %d, %q, want 2 naming the key and --help", code, stderr)
	}

	code, _, stderr = withOps(t, o, nil, "ops", "mark", "a", "--nope", "--cluster", "lab")
	if code != 2 || !strings.Contains(stderr, "--help") {
		t.Fatalf("ops mark a --nope = %d, %q, want 2 naming --help", code, stderr)
	}

	if len(requests(nodes)) != 0 {
		t.Fatalf("the fakes saw %v, want nothing", requests(nodes))
	}
}

func TestChecks(t *testing.T) {
	lab(t)
	o := newOps()

	code, stdout, stderr := withOps(t, o, nil, "ops", "fine", "--cluster", "lab")
	if code != 0 || stdout != "ok    ops.fine\n" {
		t.Fatalf("ops fine = %d, %q, %q, want 0 and the check holding", code, stdout, stderr)
	}

	code, stdout, stderr = withOps(t, o, nil, "ops", "broken", "--cluster", "lab")
	if code != 1 || stdout != "fail  ops.broken: it is broken\n" || stderr != "" {
		t.Fatalf("ops broken = %d, %q, %q, want 1, the check failing and nothing on stderr", code, stdout, stderr)
	}

	code, stdout, stderr = withOps(t, o, nil, "ops", "broken", "--cluster", "lab", "--format", "json")
	if code != 1 || stdout != `{"name":"ops.broken","holds":false,"reason":"it is broken"}`+"\n" || stderr != "" {
		t.Fatalf("ops broken --format json = %d, %q, %q, want 1 and the result's document", code, stdout, stderr)
	}
}

// clashing is ops with an operation named as its check ops.fine.
type clashing struct {
	ops
}

func (clashing) Operations() []op.Definition {
	return []op.Definition{op.New(op.Spec[struct{}]{Name: "fine", Plan: func(*plan.Plan, *model.Cluster, struct{}) {}})}
}

// localOps is ops with local commands.
type localOps struct {
	ops
	locals []op.Local
}

func (l localOps) Locals() []op.Local {
	return l.locals
}

// localBare is a module with local commands, which seeds its name as an application on each node.
type localBare struct {
	bare
	locals []op.Local
}

func (l localBare) Seeds(*topology.Topology, string) module.Seeds {
	return module.Seeds{Applications: []string{l.Name()}}
}

func (l localBare) Locals() []op.Local {
	return l.locals
}

func TestNounsAreRefused(t *testing.T) {
	virgas := []module.Module{incusos.Module{}, cluster.Module{}}
	linstor := topology.Reference()
	linstor.Modules["linstor"] = map[string]any{}

	refusals := []struct {
		name string
		c    cli.Config
		want string // in the refusal
	}{
		{"a module named env", cli.Config{Modules: slices.Concat(virgas, []module.Module{bare("env")}), Topology: topology.Reference()}, "env"},
		{"an operation and a check of one name", cli.Config{Modules: slices.Concat(virgas, []module.Module{clashing{newOps()}}), Topology: topology.Reference()}, "fine"},
		{"an operation and a local command of one name", cli.Config{Modules: slices.Concat(virgas, []module.Module{localOps{newOps(), []op.Local{{Name: "mark"}}}}), Topology: topology.Reference()}, "mark"},
		{"a check and a local command of one name", cli.Config{Modules: slices.Concat(virgas, []module.Module{localOps{newOps(), []op.Local{{Name: "fine"}}}}), Topology: topology.Reference()}, "fine"},
		{"a section of a module the binary lacks", cli.Config{Modules: virgas, Topology: linstor}, "linstor"},
	}

	for _, r := range refusals {
		code, _, stderr := runWith(t, r.c, "--help")
		if code != 2 || !strings.Contains(stderr, r.want) {
			t.Fatalf("%s: --help = %d, %q, want 2 naming %s", r.name, code, stderr, r.want)
		}
	}
}

func TestOperationHelp(t *testing.T) {
	o := newOps()

	code, stdout, stderr := withOps(t, o, nil, "ops", "mark", "--help")
	if code != 0 {
		t.Fatalf("ops mark --help = %d, %q, want 0", code, stderr)
	}

	for _, want := range []string{
		"Mark a key of the test's world, then each --also key.",
		"No other module takes part.",
		"0  done",
		"1  failed, and unfinished. virga operation resume goes on with it",
		"2  refused with nothing changed",
		"  virga ops mark a --also b --also c",
		"mark <key>",
		"<key>  the key to mark",
		"--also",
		"--fail",
		"--dry-run",
		"--yes",
		"--detach",
	} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("ops mark --help is\n%s\nwant %q in it", stdout, want)
		}
	}

	_, listing, _ := withOps(t, o, nil, "ops", "--help")
	if !strings.Contains(listing, "Mark a key of the test's world") || !strings.Contains(listing, "Operations and checks of the ops module") {
		t.Fatalf("ops --help is\n%s\nwant the module's summary and the operation's", listing)
	}

	modules := []module.Module{incusos.Module{}, cluster.Module{}, o, helper{}, bare("guest"), bare("idle")}

	_, stdout, _ = runWith(t, cli.Config{Modules: modules, Topology: topology.Reference()}, "ops", "mark", "--help")
	if !strings.Contains(stdout, "Modules that take part: helper, guest\n") {
		t.Fatalf("ops mark --help with the modules helper, guest and idle is\n%s\nwant it to name helper and guest", stdout)
	}
}

func TestCommandOperationHelp(t *testing.T) {
	o := newOps()
	o.operations = append(o.operations, op.New(op.Spec[struct{}]{
		Name:        "carry",
		Summary:     "Carry the test's world by a script",
		Description: "Carry the test's world by a script.",
		Examples:    []string{"virga ops carry"},
		Command:     "./carry.sh",
	}))

	code, stdout, stderr := withOps(t, o, nil, "ops", "carry", "--help")
	if code != 0 || !strings.Contains(stdout, "The external command ./carry.sh carries this operation out.\nIt gets the arguments as JSON on stdin. Virga checks the result.") ||
		strings.Contains(stdout, "virga operation resume goes on") {
		t.Fatalf("ops carry --help = %d, %q, %q, want the command named and no record to resume", code, stdout, stderr)
	}
}

func TestLocalCommand(t *testing.T) {
	var (
		got    op.LocalInput
		values map[string][]string
	)

	echo := op.Local{
		Name:        "echo",
		Summary:     "Echo a word",
		Description: "Echo a word, and refuse the word no.",
		Examples:    []string{"virga ops echo hi --loud"},
		Args: []op.Arg{
			{Name: "word", Help: "the word to echo", Positional: true},
			{Name: "loud", Help: "echo it loudly", Bool: true},
		},
		Run: func(_ context.Context, in op.LocalInput, given map[string][]string) error {
			got, values = in, given

			if given["word"][0] == "no" {
				return fmt.Errorf("%w: no is no word", op.ErrRefused)
			}

			_, err := fmt.Fprintln(in.Out, given["word"][0])

			return err
		},
	}

	c := opsConfig(newOps(), nil)
	c.Topology.Nodes[0].Hardware.Install = &seed.Install{Version: "1"}
	c.Modules = []module.Module{localOps{newOps(), []op.Local{echo}}, localBare{"tool", []op.Local{echo}}, incusos.Module{}, cluster.Module{}}

	code, stdout, stderr := runWith(t, c, "ops", "echo", "hi", "--loud")
	if code != 0 || stdout != "hi\n" {
		t.Fatalf("ops echo hi --loud = %d, %q, %q, want 0 and hi", code, stdout, stderr)
	}

	if !maps.EqualFunc(values, map[string][]string{"word": {"hi"}, "loud": {"true"}}, slices.Equal) {
		t.Fatalf("ops echo hi --loud was given %v, want both values", values)
	}

	if got.Topology.Nodes[0].Hardware.Install == nil || got.Store == nil {
		t.Fatalf("ops echo was given %+v, want the topology with its hardware and a store", got)
	}

	if got.Seeds == nil || !slices.Equal(got.Seeds("node-1").Applications, []string{"tool"}) {
		t.Fatal("ops echo wasn't given the seeds of the module tool")
	}

	exits := []struct {
		args []string
		want string // on stderr
	}{
		{[]string{"ops", "echo", "no"}, "no is no word"},
		{[]string{"ops", "echo"}, "argument word is missing"},
		{[]string{"ops", "echo", "hi", "ho"}, "--help"},
		{[]string{"ops", "echo", "hi", "--cluster", "home"}, "takes no --cluster"},
		{[]string{"ops", "echo", "hi", "--env", "lab"}, "takes no --env"},
	}

	for _, e := range exits {
		code, stdout, stderr = runWith(t, c, e.args...)
		if code != 2 || stdout != "" || !strings.Contains(stderr, e.want) {
			t.Fatalf("%v = %d, %q, %q, want 2 with %q", e.args, code, stdout, stderr, e.want)
		}
	}

	helps := []struct {
		args []string
		want []string
	}{
		{[]string{"ops", "--help"}, []string{"Operations, checks and local commands of the ops module", "Echo a word", "virga ops echo hi --loud"}},
		{[]string{"tool", "--help"}, []string{"Local commands of the tool module", "Echo a word"}},
		{[]string{"ops", "echo", "--help"}, []string{"echo <word>", "<word>  the word to echo", "--loud", "2  refused with nothing changed"}},
	}

	for _, h := range helps {
		_, stdout, _ = runWith(t, c, h.args...)

		for _, want := range h.want {
			if !strings.Contains(stdout, want) {
				t.Fatalf("%v is\n%s\nwant %q in it", h.args, stdout, want)
			}
		}
	}
}

// detachedOutput is what the process that operation id's first run detached printed on stdout.
func detachedOutput(t *testing.T, id string) string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(os.Getenv("XDG_STATE_HOME"), "virga", "runs", id, "detached.stdout"))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}

	return string(data)
}

func TestDetachAsksThenHandsOver(t *testing.T) {
	lab(t)
	t.Cleanup(cli.WaitForChildren)

	o := newOps()
	asked := 0
	confirm := func(string) (bool, error) {
		asked++

		return true, nil
	}

	code, stdout, stderr := withOps(t, o, confirm, "ops", "mark", "a", "--cluster", "lab", "--detach")

	detached := regexp.MustCompile(`operation (\S+): detached, virga operation wait (\S+) waits for it\n$`).FindStringSubmatch(stdout)
	if code != 0 || !strings.Contains(stdout, "step mark a: to do\n") || detached == nil || detached[1] != detached[2] || asked != 1 {
		t.Fatalf("ops mark a --detach = %d, %q, %q with %d confirmations, want 0, the plan, the detached line last and one confirmation", code, stdout, stderr, asked)
	}

	id := detached[1]

	code, stdout, stderr = withOps(t, o, nil, "operation", "wait", id, "--timeout", "1m")
	if code != 0 || stdout != "operation "+id+": done\n" {
		t.Fatalf("operation wait %s = %d, %q, %q, want 0 and it done", id, code, stdout, stderr)
	}

	rec, err := runtime.OpenRecords("").Get(id)
	if err != nil || len(rec.Runs) != 2 || rec.Runs[0] != id {
		t.Fatalf("Get() = %+v, %v, want the foreground's run and the detached process's", rec, err)
	}

	cli.WaitForChildren()

	if !strings.Contains(detachedOutput(t, id), "operation "+id+": done\n") {
		t.Fatalf("the detached process printed %q, want operation %s: done", detachedOutput(t, id), id)
	}
}

func TestDetachRefusedInTheForeground(t *testing.T) {
	lab(t)
	t.Cleanup(cli.WaitForChildren)

	o := newOps()
	o.operations = append(o.operations, op.New(op.Spec[struct{}]{
		Name:        "carry",
		Summary:     "Carry the test's world by a script",
		Description: "Carry the test's world by a script.",
		Examples:    []string{"virga ops carry"},
		Command:     "./carry.sh",
	}))

	no := func(string) (bool, error) { return false, nil }

	cases := []struct {
		name    string
		confirm func(string) (bool, error)
		args    []string
		want    string // in stderr
	}{
		{"a gate that fails", nil, []string{"ops", "mark", "blocked"}, "the key is blocked"},
		{"a confirmation that says no", no, []string{"ops", "mark", "a"}, "not confirmed"},
		{"a dry run", nil, []string{"ops", "mark", "a", "--dry-run"}, "--detach runs in the background and --dry-run changes nothing"},
		{"an operation a command carries out", nil, []string{"ops", "carry"}, "keeps no record"},
	}

	for _, tc := range cases {
		code, stdout, stderr := withOps(t, o, tc.confirm, slices.Concat(tc.args, []string{"--cluster", "lab", "--detach"})...)
		if code != 2 || !strings.Contains(stderr, tc.want) || strings.Contains(stdout, "detached") || len(records(t)) != 0 || len(o.w.copy()) != 0 {
			t.Fatalf("%s: %v --detach = %d, %q, %q, the world %v, want 2 with %q, no detached line, no record and nothing set", tc.name, tc.args, code, stdout, stderr, o.w.copy(), tc.want)
		}
	}

	id := failed(t, o, "b")

	code, _, stderr := withOps(t, o, nil, "operation", "resume", id, "--detach", "--dry-run")
	if code != 2 || !strings.Contains(stderr, "--detach runs in the background and --dry-run changes nothing") {
		t.Fatalf("operation resume %s --detach --dry-run = %d, %q, want 2 saying --detach and --dry-run exclude", id, code, stderr)
	}
}

func TestAKeyWithAPasswordNeedsATerminal(t *testing.T) {
	lab(t)
	t.Cleanup(cli.WaitForChildren)

	o := newOps()
	id := failed(t, o, "b")
	file := filepath.Join(os.Getenv("INCUS_CONF"), "client.key")

	key, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}

	write(t, file, fake.PasswordKey(t, string(key), "secret"))

	var asked []string

	confirm := func(prompt string) (bool, error) {
		asked = append(asked, prompt)

		return true, nil
	}

	c := opsConfig(o, confirm)
	c.Password = func(file string) (string, error) {
		asked = append(asked, file)

		return "secret", nil
	}

	before := fmt.Sprintf("%+v", records(t))
	want := "a detached run can't ask for the password of " + file + ". Run it without --detach"

	for _, args := range [][]string{{"ops", "mark", "a", "--cluster", "lab"}, {"operation", "resume", id}} {
		code, stdout, stderr := runWith(t, c, slices.Concat(args, []string{"--detach"})...)
		if code != 2 || !strings.Contains(stderr, want) || strings.Contains(stdout, "detached") || len(asked) != 0 || fmt.Sprintf("%+v", records(t)) != before {
			t.Fatalf("%v --detach = %d, %q, %q, asked %q, want 2 with %q, nothing asked and the records as they were", args, code, stdout, stderr, asked, want)
		}
	}

	code, stdout, stderr := runWith(t, c, "ops", "mark", "a", "--cluster", "lab", "--dry-run")
	if code != 0 || !slices.Equal(asked, []string{file}) {
		t.Fatalf("ops mark a --dry-run = %d, %q, %q, asked %q, want 0 and the password of %s asked once", code, stdout, stderr, asked, file)
	}

	c.Password = nil
	want = "stdin isn't a terminal to ask for the password of " + file + " at. Run it at one"

	code, _, stderr = runWith(t, c, "ops", "mark", "a", "--cluster", "lab", "--dry-run")
	if code != 2 || !strings.Contains(stderr, want) {
		t.Fatalf("ops mark a --dry-run without a terminal = %d, %q, want 2 with %q", code, stderr, want)
	}
}

func TestDetachWhoseChildIsRefused(t *testing.T) {
	lab(t)
	t.Cleanup(cli.WaitForChildren)

	o := newOps()

	code, stdout, stderr := withOps(t, o, nil, "ops", "mark", "foreground", "--cluster", "lab", "--detach", "--yes")

	list := records(t)
	if len(list) != 1 {
		t.Fatalf("the records are %+v, want the one the foreground wrote", list)
	}

	id := list[0].ID

	if code != 1 || strings.Contains(stdout, "detached") || !strings.Contains(stderr, "the key is blocked in the background") ||
		!strings.Contains(stderr, "ended before it began with operation "+id) || !strings.Contains(stderr, "virga operation resume "+id) {
		t.Fatalf("ops mark foreground --detach = %d, %q, %q, want 1, no detached line, the gate's reason, that the process ended before it began with %s and how to go on", code, stdout, stderr, id)
	}

	if list[0].Status != runtime.Unfinished || list[0].Holder != (runtime.Holder{}) {
		t.Fatalf("the record is %+v, want it unfinished and held by no process", list[0])
	}
}

func TestARunWithSIGHUPIgnoredGoesOn(t *testing.T) {
	// A process starts with the default effect of a signal its parent takes, so nohup around the tests changes nothing.
	hangups := make(chan os.Signal, 1)
	signal.Notify(hangups, syscall.SIGHUP)

	defer signal.Stop(hangups)

	mark := []string{testBinary(t), "ops", "mark", "slow", "--cluster", "lab", "--yes"}

	cases := []struct {
		name   string
		argv   []string
		code   int
		status runtime.Status
	}{
		{"SIGHUP ignored", slices.Concat([]string{"sh", "-c", `trap "" HUP; exec "$@"`, "sh"}, mark), 0, runtime.Done},
		{"SIGHUP not ignored", mark, 1, runtime.Unfinished},
	}

	for _, tc := range cases {
		lab(t)

		child := process(t, []string{virgaEnv + "=1"}, tc.argv...)

		err := child.Start()
		if err != nil {
			t.Fatalf("%s: Start: %v", tc.name, err)
		}

		deadline := time.Now().Add(30 * time.Second)
		for len(records(t)) == 0 {
			if time.Now().After(deadline) {
				t.Fatalf("%s: ops mark slow wrote no record in 30 seconds", tc.name)
			}

			time.Sleep(10 * time.Millisecond)
		}

		err = child.Process.Signal(syscall.SIGHUP)
		if err != nil {
			t.Fatalf("%s: Signal: %v", tc.name, err)
		}

		// Its state says how it ended.
		_ = child.Wait()

		list := records(t)
		if child.ProcessState.ExitCode() != tc.code || len(list) != 1 || list[0].Status != tc.status {
			t.Fatalf("%s: ops mark slow after a SIGHUP ended with %v and the records %+v, want exit code %d and one that is %s", tc.name, child.ProcessState, list, tc.code, tc.status)
		}
	}
}
