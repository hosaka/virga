package cli

import (
	"github.com/fatih/color"
)

// heading is a section's name in a command's help, highlighted as incus highlights its own. It is plain where stdout isn't a terminal and with NO_COLOR.
func heading(section string) string {
	return color.New(color.FgHiCyan, color.Bold, color.Underline).Sprint(section)
}

// usageTemplate is cobra's own with its headings highlighted, and without what no command here has: aliases, groups of commands and help topics.
func usageTemplate() string {
	return heading("Usage:") + `{{if .Runnable}}
  {{.UseLine}}{{end}}{{if .HasAvailableSubCommands}}
  {{.CommandPath}} [command]{{end}}{{if .HasExample}}

` + heading("Examples:") + `
{{.Example}}{{end}}{{if .HasAvailableSubCommands}}

` + heading("Available Commands:") + `{{range .Commands}}{{if (or .IsAvailableCommand (eq .Name "help"))}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{end}}{{if .HasAvailableLocalFlags}}

` + heading("Flags:") + `
{{.LocalFlags.FlagUsages | trimTrailingWhitespaces}}{{end}}{{if .HasAvailableInheritedFlags}}

` + heading("Global Flags:") + `
{{.InheritedFlags.FlagUsages | trimTrailingWhitespaces}}{{end}}{{if .HasAvailableSubCommands}}

Use "{{.CommandPath}} [command] --help" for more information about a command.{{end}}
`
}
