package cli

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	incustls "github.com/lxc/incus/v7/shared/tls"
	"github.com/spf13/cobra"

	"hosaka.cc/virga/internal/reporttext"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

func (a *app) statusCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show the cluster's nodes and the result of every check",
		Long: `Show the cluster's nodes and the result of every check.

` + readsOnly(a.modules) + `

The output has a row for each node, then a line for each check: ok, or fail with the
reason. Every check is a command of its own too, such as virga cluster healthy, and its
--help says what the check covers. After the checks and an empty line, a line says each
difference between the topology and the cluster that fails no check.

` + columnsHelp(append(tableColumns(a.modules), ownCertificateColumn)) + `

The checks and the lines are in the table and compact formats. csv has only the rows. json
and yaml have everything that Virga read, with the results of the checks and the lines.

Exit codes:
  0  the cluster was read, whether its checks pass or not
  1  the cluster couldn't be read
` + refusedBeforeReading,
		Example: `  virga status
  virga status --env lab
  virga status --cluster home
  virga status --cluster home --format json`,
		Args: cobra.NoArgs,
		RunE: a.runs(a.status),
	}
}

// status observes the cluster once and prints its nodes and every check's result.
func (a *app) status(cmd *cobra.Command, _ []string) error {
	r, _, _, err := a.start(cmd, false)
	if err != nil {
		return err
	}

	c, err := r.Observe(cmd.Context())
	if err != nil {
		return err
	}

	results := evaluate(a.modules, c)
	header, rows := nodeTable(a.modules, c)

	differences := module.DifferencesOf(a.modules, c)

	err = render(a.stdout, a.format, header, rows, statusDocument{Model: c, Checks: results, Lines: differences})
	if err != nil {
		return err
	}

	if a.format != formatTable && a.format != formatCompact {
		return nil
	}

	drawn, err := reporttext.Draw(module.Report{Lines: differences}, string(a.format))
	if err != nil {
		return err
	}

	parts := []string{checkLines(results), drawn}
	parts = slices.DeleteFunc(parts, func(part string) bool { return part == "" })

	_, err = io.WriteString(a.stdout, "\n"+strings.Join(parts, "\n"))

	return err
}

// checkLines are a line per result, "ok    <name>" or "fail  <name>: <reason>".
func checkLines(results []result) string {
	var lines strings.Builder

	for _, r := range results {
		if r.Holds {
			fmt.Fprintf(&lines, "ok    %s\n", r.Name)
		} else {
			fmt.Fprintf(&lines, "fail  %s: %s\n", r.Name, r.Reason)
		}
	}

	return lines.String()
}

// statusDocument is what status and a module's status print in json and yaml.
type statusDocument struct {
	Model  *model.Cluster `json:"model"`
	Checks []result       `json:"checks"`
	Lines  []module.Line  `json:"lines,omitempty"`
}

// result is what a check says of the model.
type result struct {
	Name   string `json:"name"`
	Holds  bool   `json:"holds"`
	Reason string `json:"reason,omitempty"`
}

// evaluate judges c by every module's checks, in module order.
func evaluate(modules []module.Module, c *model.Cluster) []result {
	results := []result{}

	for _, m := range modules {
		for _, check := range module.ChecksOf(m) {
			results = append(results, judge(check, c))
		}
	}

	return results
}

// judge is what check says of c.
func judge(check model.NamedCheck, c *model.Cluster) result {
	err := check.Check(c)

	r := result{Name: check.Name, Holds: err == nil}
	if err != nil {
		r.Reason = err.Error()
	}

	return r
}

// coreColumns are the columns of every node table: its name, its address, and its status and roles as a member.
var coreColumns = []module.Column{
	{Header: "NODE", Help: "the node's name", Value: func(_ *model.Cluster, node string) string { return node }},
	{Header: "ADDRESS", Help: "the address of its Incus", Value: func(c *model.Cluster, node string) string { return c.Nodes[node].Address }},
	{Header: "MEMBER", Help: "its status in the Incus cluster, such as Online or Evacuated. - when it isn't a member", Value: memberStatus},
	{Header: "ROLES", Help: "its roles in the Incus cluster, such as database-leader", Value: roles},
}

// ownCertificateColumn is the last column, which the table has only when a node was read on a certificate of its own.
var ownCertificateColumn = module.Column{
	Header: "OWN CERTIFICATE",
	Help:   "the SHA-256 of the certificate that a node presents, which nothing has verified. The column is only there when a node of a real cluster's topology isn't a member, and the incusos checks fail on such a node",
	Value:  ownCertificate,
}

// tableColumns are the core's columns, then each module's in module order.
func tableColumns(modules []module.Module) []module.Column {
	columns := slices.Clone(coreColumns)

	for _, m := range modules {
		s, ok := m.(module.StatusColumns)
		if ok {
			columns = append(columns, s.StatusColumns()...)
		}
	}

	return columns
}

// nodeTable is the header and a row per node by name: the core's columns, then each module's in module order, then a node's own certificate when one was read on it.
func nodeTable(modules []module.Module, c *model.Cluster) ([]string, [][]string) {
	columns := tableColumns(modules)

	if slices.ContainsFunc(slices.Collect(maps.Values(c.Nodes)), func(n model.Node) bool { return n.OwnCertificate != "" }) {
		columns = append(columns, ownCertificateColumn)
	}

	header := make([]string, 0, len(columns))
	for _, column := range columns {
		header = append(header, column.Header)
	}

	rows := [][]string{}

	for _, node := range slices.Sorted(maps.Keys(c.Nodes)) {
		row := make([]string, 0, len(columns))
		for _, column := range columns {
			row = append(row, column.Value(c, node))
		}

		rows = append(rows, row)
	}

	return header, rows
}

// ownCertificate is the SHA-256 of the certificate node was read on in place of the cluster's, "-" for a node held to the cluster's.
func ownCertificate(c *model.Cluster, node string) string {
	own := c.Nodes[node].OwnCertificate
	if own == "" {
		return "-"
	}

	fingerprint, err := incustls.CertFingerprintStr(own)
	if err != nil {
		fingerprint = err.Error()
	}

	return fingerprint + " unverified"
}

// memberStatus is "-" for a node that isn't a member.
func memberStatus(c *model.Cluster, node string) string {
	m, ok := c.Members[node]
	if !ok {
		return "-"
	}

	return string(m.Status)
}

// roles are the member's roles comma-joined, "-" when it has none.
func roles(c *model.Cluster, node string) string {
	r := c.Members[node].Roles
	if len(r) == 0 {
		return "-"
	}

	return strings.Join(r, ", ")
}
