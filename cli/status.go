package cli

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	incustls "github.com/lxc/incus/v7/shared/tls"
	"github.com/spf13/cobra"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

func (a *app) statusCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show the cluster's nodes and whether every module's checks hold",
		Long: `Show the cluster's nodes and whether every module's checks hold.

status observes the cluster once, with GET requests alone, and prints a row per node:
its address, its member status and roles, then each module's columns. table and
compact then print a line per check, ok or fail with the reason. csv prints the rows
alone, json and yaml the whole model and every check's result.

A node of a real cluster's topology that isn't a member presents a certificate of its
own, which nothing has verified. A last column gives its SHA-256, and the checks that
judge every node fail on it.

Exit codes:
  0  the cluster was observed, whatever its checks say
  1  the observation failed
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

	err = render(a.stdout, a.format, header, rows, statusDocument{Model: c, Checks: results})
	if err != nil {
		return err
	}

	if a.format == formatTable || a.format == formatCompact {
		_, err = io.WriteString(a.stdout, "\n"+checkLines(results))
	}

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

// statusDocument is what status prints in json and yaml.
type statusDocument struct {
	Model  *model.Cluster `json:"model"`
	Checks []result       `json:"checks"`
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
		for _, check := range m.Checks() {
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
	{Header: "NODE", Value: func(_ *model.Cluster, node string) string { return node }},
	{Header: "ADDRESS", Value: func(c *model.Cluster, node string) string { return c.Nodes[node].Address }},
	{Header: "MEMBER", Value: memberStatus},
	{Header: "ROLES", Value: roles},
}

// nodeTable is the header and a row per node by name: the core's columns, then each module's in module order, then a node's own certificate when one was read on it.
func nodeTable(modules []module.Module, c *model.Cluster) ([]string, [][]string) {
	columns := slices.Clone(coreColumns)

	for _, m := range modules {
		s, ok := m.(module.StatusColumns)
		if ok {
			columns = append(columns, s.StatusColumns()...)
		}
	}

	if slices.ContainsFunc(slices.Collect(maps.Values(c.Nodes)), func(n model.Node) bool { return n.OwnCertificate != "" }) {
		columns = append(columns, module.Column{Header: "OWN CERTIFICATE", Value: ownCertificate})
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
