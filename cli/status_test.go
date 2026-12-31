package cli_test

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	incustls "github.com/lxc/incus/v7/shared/tls"
	"go.yaml.in/yaml/v4"

	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/topology"
)

// status runs status --cluster lab with args, and returns its stdout once it exits 0.
func status(t *testing.T, args ...string) string {
	t.Helper()

	code, stdout, stderr := virga(t, slices.Concat([]string{"status", "--cluster", "lab"}, args)...)
	if code != 0 {
		t.Fatalf("status %v = %d, %q, want 0", args, code, stderr)
	}

	return stdout
}

// ansi is a terminal's color escape.
var ansi = regexp.MustCompile("\x1b\\[[0-9;]*m")

// cells are the cells of each row of a table or compact table, its border lines left out.
func cells(table string) [][]string {
	var rows [][]string

	for line := range strings.Lines(ansi.ReplaceAllString(table, "")) {
		if strings.Trim(line, "─┌┬┐├┼┤└┴┘ \n") == "" {
			continue
		}

		rows = append(rows, strings.Fields(strings.ReplaceAll(line, "│", " ")))
	}

	return rows
}

// withoutBooted is the status document data, decoded as decoded does, with no node's booted.
func withoutBooted(t *testing.T, data []byte) any {
	t.Helper()

	doc := decoded(t, data)
	nodes := doc

	for _, key := range []string{"model", "incusos", "nodes"} {
		m, ok := nodes.(map[string]any)
		if !ok {
			t.Fatalf("the document %s has no %s", data, key)
		}

		nodes = m[key]
	}

	all, ok := nodes.(map[string]any)
	if !ok {
		t.Fatalf("the document %s has the nodes %v", data, nodes)
	}

	for name, n := range all {
		node, ok := n.(map[string]any)
		if !ok {
			t.Fatalf("the document %s has node %s as %v", data, name, n)
		}

		delete(node, "booted")
	}

	return doc
}

// document is the JSON document status prints, decoded.
type document struct {
	Model struct {
		Core struct {
			Members map[string]any `json:"members"`
		} `json:"core"`
		Incusos struct {
			Nodes map[string]struct {
				Ready      bool    `json:"ready"`
				BootSpread float64 `json:"boot_spread"`
			} `json:"nodes"`
		} `json:"incusos"`
	} `json:"model"`
	Checks []map[string]any `json:"checks"`
}

// decoded is data decoded into any by encoding/json, so documents compare whatever decoded them first.
func decoded(t *testing.T, data []byte) any {
	t.Helper()

	var v any

	err := json.Unmarshal(data, &v)
	if err != nil {
		t.Fatalf("decoding %s: %v", data, err)
	}

	return v
}

func TestAModuleWithNameAndReadsAlone(t *testing.T) {
	lab(t)

	modules := []module.Module{incusos.Module{}, cluster.Module{}}
	with := append(slices.Clone(modules), bare("idle"))

	_, want, _ := run(t, modules, "status", "--cluster", "lab")

	code, stdout, stderr := run(t, with, "status", "--cluster", "lab")
	if code != 0 || stdout != want {
		t.Fatalf("status with the module idle = %d, %q,\n%s\nwant 0 and what it prints without idle\n%s", code, stderr, stdout, want)
	}

	code, stdout, stderr = run(t, with, "--help")
	if code != 0 || slices.Contains(sectionOf(stdout, "Modules:"), "idle") || !slices.Contains(sectionOf(stdout, "Modules:"), "cluster") {
		t.Fatalf("--help with the module idle = %d, %q,\n%s\nwant 0, the commands of cluster and none of idle", code, stderr, stdout)
	}
}

func TestStatusFormats(t *testing.T) {
	nodes := lab(t)

	header := []string{"NODE", "ADDRESS", "MEMBER", "ROLES", "RELEASE", "NEXT", "READY", "ROUTE", "FALLBACK", "ANSWERS", "CLUSTERED"}
	rows := [][]string{
		{"node-1", nodes[0].Addr(), "Online", "database-leader", release, "-", "yes", "direct", ":8445", "yes", "yes"},
		{"node-2", nodes[1].Addr(), "Online", "database", release, "-", "yes", "direct", ":8445", "yes", "yes"},
		{"node-3", nodes[2].Addr(), "Offline", "-", release, "-", "yes", "direct", ":8445", "yes", "yes"},
	}

	for _, format := range []string{"table", "compact"} {
		stdout := status(t, "--format", format)

		table, checks, _ := strings.Cut(stdout, "\n\n")
		want := slices.Concat([][]string{header}, rows)

		got := cells(table)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("status --format %s has the cells\n%q\nwant\n%q", format, got, want)
		}

		if strings.Contains(table, "─") != (format == "table") {
			t.Fatalf("status --format %s is\n%s\nwant borders only on the table", format, table)
		}

		for _, line := range []string{"ok    incusos.ready", "fail  cluster.healthy: node-3 is Offline: no heartbeat", "ok    cluster.described"} {
			if !slices.Contains(strings.Split(checks, "\n"), line) {
				t.Fatalf("status --format %s prints the checks\n%s\nwant the line %q", format, checks, line)
			}
		}
	}

	records, err := csv.NewReader(strings.NewReader(status(t, "--format", "csv"))).ReadAll()
	if err != nil || !reflect.DeepEqual(records, rows) {
		t.Fatalf("status --format csv reads as %q, %v, want the rows alone\n%q", records, err, rows)
	}

	jsonOut := status(t, "--format", "json")

	var doc document

	err = json.Unmarshal([]byte(jsonOut), &doc)
	if err != nil || len(doc.Model.Core.Members) != 3 || !doc.Model.Incusos.Nodes["node-1"].Ready {
		t.Fatalf("status --format json is %s, %v, want three members and node-1 ready", jsonOut, err)
	}

	spread := doc.Model.Incusos.Nodes["node-1"].BootSpread
	if spread < 2 || spread > 5 || spread != math.Trunc(spread) {
		t.Fatalf("status --format json gives node-1 a boot_spread of %v, want whole seconds, 2 or a few more", spread)
	}

	if !slices.ContainsFunc(doc.Checks, func(c map[string]any) bool {
		return reflect.DeepEqual(c, map[string]any{"name": "incusos.ready", "holds": true})
	}) {
		t.Fatalf("status --format json has the checks %v, want incusos.ready holding without a reason", doc.Checks)
	}

	if !slices.ContainsFunc(doc.Checks, func(c map[string]any) bool {
		holds, ok := c["holds"].(bool)

		return c["name"] == "cluster.healthy" && ok && !holds && strings.Contains(fmt.Sprint(c["reason"]), "node-3")
	}) {
		t.Fatalf("status --format json has the checks %v, want cluster.healthy failing with a reason", doc.Checks)
	}

	var fromYAML any

	err = yaml.Unmarshal([]byte(status(t, "--format", "yaml")), &fromYAML)
	if err != nil {
		t.Fatalf("decoding status --format yaml: %v", err)
	}

	again, err := json.Marshal(fromYAML)
	// The two formats come from two observations, a second apart at most, and booted is each read's time less the uptime.
	if err != nil || !reflect.DeepEqual(withoutBooted(t, again), withoutBooted(t, []byte(jsonOut))) {
		t.Fatalf("status --format yaml decodes to %s, %v, want the JSON document\n%s", again, err, jsonOut)
	}
}

func TestStatusMarksANodeOnItsOwnCertificate(t *testing.T) {
	nodes := lab(t)
	outsider := fake.NewNode(t)

	fingerprint, err := incustls.CertFingerprintStr(outsider.Certificate())
	if err != nil {
		t.Fatalf("CertFingerprintStr: %v", err)
	}

	top := &topology.Topology{Name: "lab"}
	for i, n := range append(slices.Clone(nodes), outsider) {
		top.Nodes = append(top.Nodes, topology.Node{Name: fmt.Sprintf("node-%d", i+1), Address: n.Addr()})
	}

	config := cli.Config{Modules: []module.Module{incusos.Module{}, cluster.Module{}}, Topology: top}

	code, stdout, stderr := runWith(t, config, "status", "--cluster", "lab", "--format", "csv")
	if code != 0 {
		t.Fatalf("status = %d, %s", code, stderr)
	}

	rows, err := csv.NewReader(strings.NewReader(stdout)).ReadAll()
	if err != nil || len(rows) != 4 {
		t.Fatalf("status printed %q, %v, want four rows", stdout, err)
	}

	var last []string
	for _, row := range rows {
		last = append(last, row[len(row)-1])
	}

	want := []string{"-", "-", "-", fingerprint + " unverified"}
	if !slices.Equal(last, want) {
		t.Fatalf("the rows end with %q, want %q", last, want)
	}

	_, table, _ := runWith(t, config, "status", "--cluster", "lab")
	if !strings.Contains(table, "OWN CERTIFICATE") || !strings.Contains(table, want[3]) {
		t.Fatalf("the table is\n%s\nwant a column OWN CERTIFICATE with %q", table, want[3])
	}

	const absent = "fail  cluster.described: node-4 is in the topology and isn't a member. Run virga cluster join node-4\n"
	if !strings.HasSuffix(table, absent) {
		t.Fatalf("status printed\n%s\nwant it to end with %q", table, absent)
	}

	members := status(t)
	if strings.Contains(members, "OWN CERTIFICATE") {
		t.Fatalf("with every node a member status printed\n%s\nwant no column for a certificate", members)
	}
}

func TestStatusOnlyReads(t *testing.T) {
	nodes := lab(t)
	status(t)

	seen := requests(nodes)
	if len(seen) == 0 || slices.ContainsFunc(seen, func(r string) bool { return !strings.HasPrefix(r, "GET ") }) {
		t.Fatalf("status made the requests %v, want only GETs", seen)
	}
}

func TestStatusHoldsNoSecret(t *testing.T) {
	lab(t)

	var outputs []string
	for _, format := range []string{"csv", "json", "table", "yaml", "compact"} {
		outputs = append(outputs, status(t, "--format", format))
	}

	logs, err := filepath.Glob(filepath.Join(os.Getenv("XDG_STATE_HOME"), "virga", "runs", "*", "log"))
	if err != nil || len(logs) != 5 {
		t.Fatalf("the runs' logs are %v, %v, want one per format", logs, err)
	}

	for _, path := range logs {
		data, err := os.ReadFile(path)
		if err != nil || !strings.Contains(string(data), "GET ") {
			t.Fatalf("the log %s is %q, %v, want its requests", path, data, err)
		}

		outputs = append(outputs, string(data))
	}

	for _, out := range outputs {
		if strings.Contains(out, "PRIVATE") || strings.Contains(out, "RECOVERY") {
			t.Fatalf("an output holds a secret:\n%s", out)
		}
	}
}

// noting is a module with lines for virga status.
type noting struct {
	bare

	lines []module.Line
}

func (n noting) Differences(*model.Cluster) []module.Line {
	return n.lines
}

func TestStatusShowsTheDifferences(t *testing.T) {
	lab(t)

	lines := []module.Line{{Label: "differs", Text: "a quota"}, {Label: "repository", Text: "a section"}}
	modules := []module.Module{incusos.Module{}, cluster.Module{}}
	with := append(slices.Clone(modules), noting{"noting", lines})
	printed := func(loaded []module.Module, format string) string {
		t.Helper()

		code, stdout, stderr := run(t, loaded, "status", "--cluster", "lab", "--format", format)
		if code != 0 {
			t.Fatalf("status --format %s = %d, %q, want 0", format, code, stderr)
		}

		return stdout
	}

	for _, format := range []string{"table", "compact"} {
		want := printed(modules, format) + "\ndiffers     a quota\nrepository  a section\n"

		got := printed(with, format)
		if got != want {
			t.Errorf("status --format %s is\n%q\nwant\n%q", format, got, want)
		}
	}

	got, want := printed(with, "csv"), printed(modules, "csv")
	if got != want {
		t.Errorf("status --format csv is %q, want %q", got, want)
	}

	var doc, fromYAML struct {
		Lines []module.Line `json:"lines" yaml:"lines"`
	}

	err := json.Unmarshal([]byte(printed(with, "json")), &doc)
	if err != nil || !slices.Equal(doc.Lines, lines) {
		t.Errorf("status --format json has the lines %v, %v, want %v", doc.Lines, err, lines)
	}

	err = yaml.Unmarshal([]byte(printed(with, "yaml")), &fromYAML)
	if err != nil || !slices.Equal(fromYAML.Lines, lines) {
		t.Errorf("status --format yaml has the lines %v, %v, want %v", fromYAML.Lines, err, lines)
	}
}
