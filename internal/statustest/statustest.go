// Package statustest draws a module's status for a test and compares it with a file.
package statustest

import (
	"flag"
	"os"
	"path/filepath"
	"testing"

	incuscli "github.com/lxc/incus/v7/shared/cmd"

	"hosaka.cc/virga/internal/reporttext"
	"hosaka.cc/virga/module"
)

// update has Golden write its files.
var update = flag.Bool("update", false, "write the files that a drawn status is compared with")

// Draw is r as virga <module> status prints it in the table format, without the checks.
func Draw(r module.Report) string {
	text, err := reporttext.Draw(r, incuscli.TableFormatTable)
	if err != nil {
		panic(err) // the format is one of Incus's
	}

	return text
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
