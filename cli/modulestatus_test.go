package cli_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"

	osapi "github.com/lxc/incus-os/incus-osd/api"
	"go.yaml.in/yaml/v4"

	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/topology"
)

// probe is a module with a status, and the commands that are set.
type probe struct {
	grouped

	status module.Status
}

func (p probe) Status() module.Status {
	return p.status
}

// probeStatus has a column KERNEL and two lines.
func probeStatus() module.Status {
	return module.Status{
		Description: "Show what the probe knows.\nIt has two lines.",
		Columns: []module.Column{{Header: "KERNEL", Help: "the kernel of the node", Value: func(_ *model.Cluster, node string) string {
			return "k-" + node
		}}},
		Lines: func(*model.Cluster, []module.Module) []module.Line {
			return []module.Line{{Label: "controller", Text: "on node-1"}, {Label: "next update", Text: "brings nothing"}}
		},
	}
}

// probeChecks are a check that holds and one that fails.
func probeChecks() []model.NamedCheck {
	return []model.NamedCheck{
		{Name: "probe.fine", Check: func(*model.Cluster) error { return nil }},
		{Name: "probe.broken", Check: func(*model.Cluster) error { return errors.New("the probe is broken") }},
	}
}

func newProbe() probe {
	return probe{grouped{bare: "probe", checks: probeChecks()}, probeStatus()}
}

// probeModules are Virga's modules and p.
func probeModules(p probe) []module.Module {
	return []module.Module{incusos.Module{}, cluster.Module{}, p}
}

// probed runs probe status --cluster lab with p and args, and returns its stdout once it exits 0.
func probed(t *testing.T, p probe, args ...string) string {
	t.Helper()

	code, stdout, stderr := run(t, probeModules(p), slices.Concat([]string{"probe", "status", "--cluster", "lab"}, args)...)
	if code != 0 {
		t.Fatalf("probe status %v = %d, %q, want 0", args, code, stderr)
	}

	return stdout
}

const (
	probeLines   = "controller   on node-1\nnext update  brings nothing\n"
	probeResults = "ok    probe.fine\nfail  probe.broken: the probe is broken\n"
)

var probeCells = [][]string{{"NODE", "KERNEL"}, {"node-1", "k-node-1"}, {"node-2", "k-node-2"}, {"node-3", "k-node-3"}}

// probeDocument is the JSON document probe status prints, decoded.
type probeDocument struct {
	Model struct {
		Core struct {
			Members map[string]struct {
				Message string `json:"message"`
			} `json:"members"`
		} `json:"core"`
	} `json:"model"`
	Checks []struct {
		Name string `json:"name"`
	} `json:"checks"`
	Lines []module.Line `json:"lines"`
}

func TestModuleStatusFormats(t *testing.T) {
	lab(t)

	for _, format := range []string{"table", "compact"} {
		stdout := probed(t, newProbe(), "--format", format)

		table, under, _ := strings.Cut(stdout, "\n\n")
		got := cells(table)
		if !reflect.DeepEqual(got, probeCells) {
			t.Errorf("--format %s has the cells\n%q\nwant\n%q", format, got, probeCells)
		}

		if strings.Contains(table, "─") != (format == "table") {
			t.Errorf("--format %s is\n%s\nwant borders only on the table", format, table)
		}

		if under != probeLines+"\n"+probeResults {
			t.Errorf("--format %s has under the table\n%q\nwant\n%q", format, under, probeLines+"\n"+probeResults)
		}
	}

	csvOut := probed(t, newProbe(), "--format", "csv")
	want := "node-1,k-node-1\nnode-2,k-node-2\nnode-3,k-node-3\n"
	if csvOut != want {
		t.Errorf("--format csv is %q, want %q", csvOut, want)
	}

	lines := []module.Line{{Label: "controller", Text: "on node-1"}, {Label: "next update", Text: "brings nothing"}}

	var fromJSON, fromYAML probeDocument

	err := json.Unmarshal([]byte(probed(t, newProbe(), "--format", "json")), &fromJSON)
	if err != nil {
		t.Fatalf("decoding --format json: %v", err)
	}

	var plain any

	err = yaml.Unmarshal([]byte(probed(t, newProbe(), "--format", "yaml")), &plain)
	if err != nil {
		t.Fatalf("decoding --format yaml: %v", err)
	}

	data, err := json.Marshal(plain)
	if err != nil {
		t.Fatalf("encoding the YAML document: %v", err)
	}

	err = json.Unmarshal(data, &fromYAML)
	if err != nil {
		t.Fatalf("decoding the YAML document: %v", err)
	}

	for format, doc := range map[string]probeDocument{"json": fromJSON, "yaml": fromYAML} {
		var checks []string
		for _, c := range doc.Checks {
			checks = append(checks, c.Name)
		}

		if len(doc.Model.Core.Members) != 3 || !slices.Contains(checks, "incusos.ready") || !slices.Contains(checks, "probe.broken") || !slices.Equal(doc.Lines, lines) {
			t.Errorf("--format %s has %d members, the checks %q and the lines %v, want 3, every module's checks and %v", format, len(doc.Model.Core.Members), checks, doc.Lines, lines)
		}
	}

	out := status(t, "--format", "json")
	if strings.Contains(out, `"lines"`) {
		t.Errorf("virga status --format json is\n%s\nwant no lines", out)
	}
}

func TestModuleStatusLeavesEmptyPartsOut(t *testing.T) {
	lab(t)

	noColumns, noLines, noChecks := newProbe(), newProbe(), newProbe()
	noColumns.status.Columns = nil
	noLines.status.Lines = nil
	noChecks.checks = nil

	got := probed(t, noColumns)
	want := probeLines + "\n" + probeResults
	if got != want {
		t.Errorf("without columns it prints\n%q\nwant\n%q", got, want)
	}

	got = probed(t, noLines)

	table, under, _ := strings.Cut(got, "\n\n")
	if !reflect.DeepEqual(cells(table), probeCells) || under != probeResults {
		t.Errorf("without lines it prints\n%q\nwant the table, an empty line and the checks", got)
	}

	got = probed(t, noChecks)

	table, under, _ = strings.Cut(got, "\n\n")
	if !reflect.DeepEqual(cells(table), probeCells) || under != probeLines {
		t.Errorf("without checks it prints\n%q\nwant the table, an empty line and the lines", got)
	}

	got = probed(t, noColumns, "--format", "csv")
	if got != "" {
		t.Errorf("--format csv without columns prints %q, want nothing", got)
	}
}

func TestModuleStatusRunsItsObserve(t *testing.T) {
	lab(t)

	var calls []string

	p := newProbe()
	p.status.Observe = func(_ context.Context, target *module.Target, c *model.Cluster) error {
		calls = append(calls, "observe")

		if target == nil || len(c.Members) != 3 {
			t.Errorf("Observe got the target %v and %d members, want a target and the observed model", target, len(c.Members))
		}

		member := c.Members["node-1"]
		member.Message = "read by the status"
		c.Members["node-1"] = member

		return nil
	}

	lines := p.status.Lines
	p.status.Lines = func(c *model.Cluster, loaded []module.Module) []module.Line {
		calls = append(calls, "lines")

		return lines(c, loaded)
	}

	var doc probeDocument

	out := probed(t, p, "--format", "json")

	err := json.Unmarshal([]byte(out), &doc)
	if err != nil || doc.Model.Core.Members["node-1"].Message != "read by the status" {
		t.Errorf("--format json is %s, %v, want what Observe wrote", out, err)
	}

	want := []string{"observe", "lines"}
	if !slices.Equal(calls, want) {
		t.Errorf("the calls are %q, want %q", calls, want)
	}
}

func TestModuleStatusExitCodes(t *testing.T) {
	lab(t)
	probed(t, newProbe()) // a check of the module fails there

	p := newProbe()
	p.status.Observe = func(context.Context, *module.Target, *model.Cluster) error {
		return errors.New("the probe can't look")
	}

	code, stdout, stderr := run(t, probeModules(p), "probe", "status", "--cluster", "lab")
	if code != 1 || stdout != "" || !strings.Contains(stderr, "Error: the probe can't look\n") {
		t.Errorf("with an Observe that fails = %d, %q, %q, want 1 and its error", code, stdout, stderr)
	}

	clientConfig(t, "remotes:\n  lab:\n    addr: https://127.0.0.1:1\n", nil)

	code, stdout, stderr = run(t, probeModules(newProbe()), "probe", "status", "--cluster", "lab")
	if code != 1 || stdout != "" {
		t.Errorf("on a cluster that can't be read = %d, %q, %q, want 1 and nothing on stdout", code, stdout, stderr)
	}
}

func TestModuleStatusHelp(t *testing.T) {
	c := cli.Config{Modules: probeModules(newProbe()), Topology: topology.Reference()}

	code, help, stderr := runWith(t, c, "probe", "status", "--help")
	if code != 0 {
		t.Fatalf("probe status --help = %d, %q", code, stderr)
	}

	for _, want := range []string{
		"Show what the probe knows.\nIt has two lines.\n\nVirga reads the cluster once and changes nothing on it.",
		"nothing else.\n\nColumns:\n  NODE    the node's name\n  KERNEL  the kernel of the node\n\nExit codes:\n",
		"Exit codes:\n  0  the cluster was read, also when a check under the lines fails\n  1  the cluster couldn't be read\n  2  refused before anything was read",
		"virga probe status --cluster home",
	} {
		if !strings.Contains(help, want) {
			t.Errorf("probe status --help is\n%s\nwant %q in it", help, want)
		}
	}

	p := newProbe()
	p.status.Columns = nil

	_, help, _ = runWith(t, cli.Config{Modules: probeModules(p), Topology: topology.Reference()}, "probe", "status", "--help")
	if strings.Contains(help, "Columns:") || strings.Contains(help, "\n\n\n") {
		t.Errorf("the help of a status without columns is\n%s\nwant no section of columns", help)
	}
}

func TestModuleStatusTakesNoArgument(t *testing.T) {
	code, stdout, stderr := run(t, probeModules(newProbe()), "probe", "status", "x")
	if code != 2 || !strings.Contains(stderr, "virga probe status --help shows its usage") {
		t.Errorf("probe status x = %d, %q, %q, want a usage error", code, stdout, stderr)
	}
}

func TestAStatusAndACheckOfThatName(t *testing.T) {
	check, operation, local := newProbe(), newProbe(), newProbe()
	check.checks = []model.NamedCheck{{Name: "probe.status", Check: func(*model.Cluster) error { return nil }}}
	operation.operations = []op.Definition{op.New(op.Spec[struct{}]{Name: "status", Plan: func(*plan.Plan, *model.Cluster, struct{}) {}})}
	local.locals = []op.Local{{Name: "status"}}

	for kind, p := range map[string]probe{"a check": check, "an operation": operation, "a local command": local} {
		code, stdout, stderr := run(t, probeModules(p), "status")

		want := "Error: the probe module has a status and " + kind + " named status, and virga probe status can be only one of them\n"
		if code != 2 || stderr != want {
			t.Errorf("a status and %s of that name = %d, %q, %q, want 2 and %q", kind, code, stdout, stderr, want)
		}
	}
}

func TestTheGroupNamesItsStatus(t *testing.T) {
	alone := probe{grouped{bare: "probe"}, probeStatus()}
	all := newProbe()
	all.operations = newStager().Operations()
	all.locals = []op.Local{{Name: "echo", Summary: "Echo a word"}}

	for kinds, p := range map[string]probe{
		"A status":            alone,
		"Checks and a status": newProbe(),
		"Operations, checks, local commands and a status": all,
	} {
		c := cli.Config{Modules: probeModules(p), Topology: topology.Reference()}
		line := kinds + " of the probe module"

		_, root, _ := runWith(t, c, "--help")
		if !strings.Contains(root, "  "+line+"\n") {
			t.Errorf("virga --help is\n%s\nwant the line %q", root, line)
		}

		_, help, _ := runWith(t, c, "probe", "--help")
		if !strings.HasPrefix(help, line+".\n\n") || !strings.Contains(help, "A status reads the cluster once") || !strings.Contains(help, "virga probe status\n") {
			t.Errorf("virga probe --help is\n%s\nwant it to start with %q and name the status", help, line)
		}

		if !slices.Contains(sectionOf(help, "Available Commands:"), "status") {
			t.Errorf("virga probe --help is\n%s\nwant the command status", help)
		}
	}
}

func TestIncusOSStatusShowsItsDifference(t *testing.T) {
	images := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(images.Close)

	nodes := lab(t)
	for _, n := range nodes {
		n.Handle("/os/1.0/system/provider", osapi.SystemProvider{Config: osapi.SystemProviderConfig{Name: "images", Config: map[string]string{"server_url": images.URL}}})
	}

	// A real cluster's model has the topology only when every node has an address.
	top := topology.Reference()
	top.Release = "202611010000"

	for i, n := range nodes {
		top.Nodes[i].Address = n.Addr()
	}

	config := cli.Config{Modules: []module.Module{incusos.Module{}, cluster.Module{}}, Topology: top}

	code, stdout, stderr := runWith(t, config, "incusos", "status", "--cluster", "lab")
	if code != 0 {
		t.Fatalf("incusos status = %d, %q, want 0", code, stderr)
	}

	_, after, found := strings.Cut(stdout, "\nimages server  ")
	_, after, _ = strings.Cut(after, "\n")
	want := "differs        the topology pins a copy to IncusOS 202611010000, and no member runs it. The members run " + release + "\n"
	if !found || !strings.HasPrefix(after, want) {
		t.Errorf("incusos status is\n%s\nwant the line %q after images server", stdout, want)
	}
}
