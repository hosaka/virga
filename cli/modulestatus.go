package cli

import (
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"hosaka.cc/virga/internal/reporttext"
	"hosaka.cc/virga/module"
)

// statusName is the command of a module's status.
const statusName = "status"

// statusOf is m as the owner of a status, and whether it has one.
func statusOf(m module.Module) (module.StatusOwner, bool) {
	owner, ok := m.(module.StatusOwner)

	return owner, ok
}

// moduleStatusCommand is virga <module> status, for the status of m, which owner is.
func (a *app) moduleStatusCommand(m module.Module, owner module.StatusOwner) *cobra.Command {
	s := owner.Status()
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
			return a.moduleStatus(cmd, m, owner, s)
		}),
	}
}

// moduleStatus observes the cluster once, reads what s reads beyond that, and prints what s says of it and m's checks.
func (a *app) moduleStatus(cmd *cobra.Command, m module.Module, owner module.StatusOwner, s module.Status) error {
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

	report := module.ReportOf(owner, c, a.modules)

	if a.format != formatTable && a.format != formatCompact {
		return render(a.stdout, a.format, report.Header, report.Rows, statusDocument{Model: c, Checks: evaluate(a.modules, c), Lines: report.Lines})
	}

	drawn, err := reporttext.Draw(report, string(a.format))
	if err != nil {
		return err
	}

	parts := []string{drawn, checkLines(evaluate([]module.Module{m}, c))}
	parts = slices.DeleteFunc(parts, func(part string) bool { return part == "" })

	_, err = io.WriteString(a.stdout, strings.Join(parts, "\n"))

	return err
}
