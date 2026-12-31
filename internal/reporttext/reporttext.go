// Package reporttext draws what a module's status says as text.
package reporttext

import (
	"fmt"
	"strings"
	"unicode/utf8"

	incuscli "github.com/lxc/incus/v7/shared/cmd"

	"hosaka.cc/virga/module"
)

// Draw is r's table in format, one of Incus's table formats, then an empty line and r's lines. A part that r doesn't have is left out with the empty line.
func Draw(r module.Report, format string) (string, error) {
	var parts []string

	if r.Header != nil {
		var table strings.Builder

		err := incuscli.RenderTable(&table, format, r.Header, r.Rows, nil)
		if err != nil {
			return "", err
		}

		parts = append(parts, table.String())
	}

	if len(r.Lines) > 0 {
		parts = append(parts, labelled(r.Lines))
	}

	return strings.Join(parts, "\n"), nil
}

// labelled are a line per line of a status, its label padded to the widest label and two spaces.
func labelled(lines []module.Line) string {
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
