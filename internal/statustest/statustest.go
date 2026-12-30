// Package statustest draws a module's status for a test and compares it with a file.
package statustest

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	incuscli "github.com/lxc/incus/v7/shared/cmd"

	"hosaka.cc/virga/module"
)

// update has Golden write its files.
var update = flag.Bool("update", false, "write the files that a drawn status is compared with")

// Draw is r as virga <module> status prints it in the table format, without the checks.
func Draw(r module.Report) string {
	var parts []string

	if r.Header != nil {
		var table strings.Builder

		err := incuscli.RenderTable(&table, incuscli.TableFormatTable, r.Header, r.Rows, nil)
		if err != nil {
			panic(err) // a strings.Builder takes every write, and the format is one of Incus's
		}

		parts = append(parts, table.String())
	}

	if len(r.Lines) > 0 {
		parts = append(parts, labelled(r.Lines))
	}

	return strings.Join(parts, "\n")
}

// labelled are lines with their labels padded to the widest label and two spaces.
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

// Golden fails the test unless got is what the file at path has. With -update it writes got there instead.
func Golden(t testing.TB, path, got string) {
	t.Helper()

	if *update {
		err := os.MkdirAll(filepath.Dir(path), 0o755)
		if err == nil {
			err = os.WriteFile(path, []byte(got), 0o644)
		}

		if err != nil {
			t.Fatal(err)
		}

		return
	}

	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v. go test with -update writes it", err)
	}

	if got != string(want) {
		t.Fatalf("the status is\n%s\nwant what %s has\n%s", got, path, want)
	}
}
