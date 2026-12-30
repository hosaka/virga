package cli

import (
	"bytes"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"hosaka.cc/virga/module"
)

// statusName is the command of a module's status.
const statusName = "status"

// statusOf is m's status, and whether it has one.
func statusOf(m module.Module) (module.Status, bool) {
	owner, ok := m.(module.StatusOwner)
	if !ok {
		return module.Status{}, false
	}

	return owner.Status(), true
}

// moduleStatusCommand is virga <module> status, for the status s of m.
func (a *app) moduleStatusCommand(m module.Module, s module.Status) *cobra.Command {
	columns := ""
	if len(s.Columns) > 0 {
		columns = columnsHelp(append([]module.Column{coreColumns[0]}, s.Columns...)) + "\n\n"
	}

	return &cobra.Command{
		Use:   statusName,
		Short: "Show the status of the " + m.Name() + " module",
		Long: s.Description + `

` + readsOnly(a.modules) + `

` + columns + `Exit codes:
  0  the cluster was read, also when a check under the lines fails
  1  the cluster couldn't be read
` + refusedBeforeReading,
		Example: "  virga " + m.Name() + " status\n  virga " + m.Name() + " status --cluster home --format json",
		Args:    cobra.NoArgs,
		RunE: a.runs(func(cmd *cobra.Command, _ []string) error {
			return a.moduleStatus(cmd, m, s)
		}),
	}
}

// moduleStatus observes the cluster once, reads what s reads beyond that, and prints what s says of it and m's checks.
func (a *app) moduleStatus(cmd *cobra.Command, m module.Module, s module.Status) error {
	r, target, _, err := a.start(cmd, false)
	if err != nil {
		return err
	}

	c, err := r.Observe(cmd.Context())
	if err != nil {
		return err
	}

	if s.Observe != nil {
		err = s.Observe(cmd.Context(), target, c)
		if err != nil {
			return err
		}
	}

	report := module.ReportOf(s, c, a.modules)

	if a.format != formatTable && a.format != formatCompact {
		return render(a.stdout, a.format, report.Header, report.Rows, statusDocument{Model: c, Checks: evaluate(a.modules, c), Lines: report.Lines})
	}

	var table bytes.Buffer

	if report.Header != nil {
		err = render(&table, a.format, report.Header, report.Rows, nil)
		if err != nil {
			return err
		}
	}

	parts := []string{table.String(), labelledLines(report.Lines), checkLines(evaluate([]module.Module{m}, c))}
	parts = slices.DeleteFunc(parts, func(part string) bool { return part == "" })

	_, err = io.WriteString(a.stdout, strings.Join(parts, "\n"))

	return err
}

// labelledLines are a line per line of a status, its label padded to the widest label and two spaces.
func labelledLines(lines []module.Line) string {
	width := 0
	for _, line := range lines {
		width = max(width, utf8.RuneCountInString(line.Label))
	}

	var text strings.Builder

	for _, line := range lines {
		fmt.Fprintf(&text, "%-*s%s\n", width+2, line.Label, line.Text)
	}

	return text.String()
}
