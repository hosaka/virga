package cli

import (
	"fmt"
	"strings"

	"github.com/fatih/color"

	"hosaka.cc/virga/module"
)

// helpWidth is how long a line of a help text gets.
const helpWidth = 88

// heading is a section's name in a command's help, highlighted as incus highlights its own. It is plain where stdout isn't a terminal and with NO_COLOR.
func heading(section string) string {
	return color.New(color.FgHiCyan, color.Bold, color.Underline).Sprint(section)
}

// modulesGroup is the group of the root's commands that are the loaded modules, which the usage template lists on their own.
const modulesGroup = "modules"

// usageTemplate is cobra's own with its headings highlighted, the commands of a group after those of none, and without what no command here has: aliases and help topics.
func usageTemplate() string {
	return heading("Usage:") + `{{if .Runnable}}
  {{.UseLine}}{{end}}{{if .HasAvailableSubCommands}}
  {{.CommandPath}} [command]{{end}}{{if .HasExample}}

` + heading("Examples:") + `
{{.Example}}{{end}}{{if .HasAvailableSubCommands}}

` + heading("Available Commands:") + `{{range .Commands}}{{if (and (eq .GroupID "") (or .IsAvailableCommand (eq .Name "help")))}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{$commands := .Commands}}{{range $group := .Groups}}

{{.Title}}{{range $commands}}{{if (and (eq .GroupID $group.ID) .IsAvailableCommand)}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{end}}{{end}}{{if .HasAvailableLocalFlags}}

` + heading("Flags:") + `
{{.LocalFlags.FlagUsages | trimTrailingWhitespaces}}{{end}}{{if .HasAvailableInheritedFlags}}

` + heading("Global Flags:") + `
{{.InheritedFlags.FlagUsages | trimTrailingWhitespaces}}{{end}}{{if .HasAvailableSubCommands}}

Use "{{.CommandPath}} [command] --help" for more information about a command.{{end}}
`
}

// wrapped is text broken into lines of width characters at most, each after the first starting with indent.
func wrapped(text string, width int, indent string) string {
	var (
		lines []string
		line  string
	)

	for _, word := range strings.Fields(text) {
		if line != "" && len(line)+1+len(word) > width {
			lines, line = append(lines, line), ""
		}

		line = strings.TrimPrefix(line+" "+word, " ")
	}

	return strings.Join(append(lines, line), "\n"+indent)
}

// readsOnly is the paragraph of a help text on how a command reads the cluster with modules, and that it changes nothing.
func readsOnly(modules []module.Module) string {
	var also []string

	for _, m := range modules {
		e, ok := m.(module.ExecDescriber)
		if ok {
			also = append(also, fmt.Sprintf("The %s module also %s.", m.Name(), e.Executes()))
		}
	}

	if len(also) == 0 {
		return wrapped("Virga reads the cluster once and changes nothing on it. It sends GET requests and nothing else.", helpWidth, "")
	}

	return wrapped("Virga reads the cluster once and changes nothing on it. It sends GET requests. "+strings.Join(also, " "), helpWidth, "")
}

// columnsHelp is the section of a help text on columns, a name and what its values say on each line.
func columnsHelp(columns []module.Column) string {
	width := 0
	for _, column := range columns {
		width = max(width, len(column.Header))
	}

	lines := []string{"Columns:"}

	for _, column := range columns {
		line := fmt.Sprintf("  %-*s  ", width, column.Header)
		lines = append(lines, strings.TrimRight(line+wrapped(column.Help, helpWidth-len(line), strings.Repeat(" ", len(line))), " "))
	}

	return strings.Join(lines, "\n")
}
