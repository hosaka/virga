package cli_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/topology"
)

// markup is a module whose check's help has what Markdown reads as markup, and a table.
type markup struct {
	bare
}

func (markup) Checks() []model.NamedCheck {
	covers := `The check reads the *.img and _test.go files of <name>, [all] of them & more,
- and # this line ` + "`starts`" + ` with a hyphen.
1. This one starts with a number.

Codes:
  0  full, as <name> says
  1  *empty*`

	return []model.NamedCheck{{Name: "markup.shelf", Check: func(*model.Cluster) error { return nil }, Summary: "Check the shelf <name>", Covers: covers}}
}

// markupConfig has Virga's modules and markup.
func markupConfig() cli.Config {
	return cli.Config{Modules: []module.Module{incusos.Module{}, cluster.Module{}, markup{bare("markup")}}, Topology: topology.Reference()}
}

// commandsUnder are the commands that --help lists at path and under it, each by its words, path itself first.
func commandsUnder(t *testing.T, c cli.Config, path []string) [][]string {
	t.Helper()

	code, help, stderr := runWith(t, c, slices.Concat(path, []string{"--help"})...)
	if code != 0 {
		t.Fatalf("%v --help = %d, %q", path, code, stderr)
	}

	paths := [][]string{path}

	for _, name := range slices.Concat(sectionOf(help, "Available Commands:"), sectionOf(help, "Modules:")) {
		if name != "help" {
			paths = append(paths, commandsUnder(t, c, slices.Concat(path, []string{name}))...)
		}
	}

	return paths
}

// description is what a command's --help says before its usage, line by line without the empty ones.
func description(t *testing.T, c cli.Config, path []string) []string {
	t.Helper()

	_, help, _ := runWith(t, c, slices.Concat(path, []string{"--help"})...)
	text, _, _ := strings.Cut(help, "\nUsage:\n")

	var lines []string

	for line := range strings.Lines(text) {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, strings.TrimRight(line, "\n"))
		}
	}

	return lines
}

func TestManpageWritesAPageForEveryCommand(t *testing.T) {
	commands := commandsUnder(t, markupConfig(), nil)
	if len(commands) < 40 || !slices.ContainsFunc(commands, func(path []string) bool { return slices.Equal(path, []string{"markup", "shelf"}) }) {
		t.Fatalf("--help lists %v, want every command of Virga and the module's check", commands)
	}

	for _, format := range []struct {
		name, separator, extension string
		plain                      *strings.Replacer // takes the format's escapes off a page
	}{
		{"man", "-", ".1", strings.NewReplacer(`\&`, "", `\fB`, "", `\fP`, "", `\-`, "-", `\e`, `\`)},
		{"md", "_", ".md", strings.NewReplacer(`\`, "")},
	} {
		dir := filepath.Join(t.TempDir(), "pages")

		code, stdout, stderr := runWith(t, markupConfig(), "manpage", "--format", format.name, dir)
		if code != 0 || stdout != "" || stderr != "" {
			t.Fatalf("manpage --format %s = %d, %q, %q, want 0 and no output", format.name, code, stdout, stderr)
		}

		for _, path := range commands {
			file := strings.Join(slices.Concat([]string{"virga"}, path), format.separator) + format.extension

			page, err := os.ReadFile(filepath.Join(dir, file))
			if err != nil {
				t.Fatalf("the %s page of %v: %v", format.name, path, err)
			}

			text := format.plain.Replace(string(page))

			for _, line := range description(t, markupConfig(), path) {
				if !strings.Contains(text, line) {
					t.Errorf("%s lacks the line %q of the command's help:\n%s", file, line, page)
				}
			}
		}

		pages, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}

		if len(pages) != len(commands) {
			t.Errorf("manpage --format %s wrote %d pages, want one for each of the %d commands that --help lists", format.name, len(pages), len(commands))
		}
	}
}

func TestManpageRefusesAnotherFormat(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pages")

	code, _, stderr := virga(t, "manpage", "--format", "rest", dir)
	if code != 2 || !strings.Contains(stderr, `man or md, not "rest"`) {
		t.Errorf("manpage --format rest = %d, %q, want 2 and the formats it takes", code, stderr)
	}

	_, err := os.Stat(dir)
	if !os.IsNotExist(err) {
		t.Errorf("manpage --format rest left %s: %v", dir, err)
	}
}

func TestManpageIsHidden(t *testing.T) {
	_, help, _ := virga(t, "--help")
	if strings.Contains(help, "manpage") {
		t.Errorf("virga --help lists manpage:\n%s", help)
	}

	code, help, _ := virga(t, "manpage", "--help")
	if code != 0 || !strings.Contains(help, "Exit codes:") || !strings.Contains(help, "Examples:") {
		t.Errorf("manpage --help = %d, %q, want its description with the exit codes, then examples", code, help)
	}
}
