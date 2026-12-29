package cli_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/fatih/color"

	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/topology"
)

// heading is how a terminal shows a section's name in incus's own help.
const heading = "\x1b[96;1;4m"

func TestHelpSectionsAreHighlighted(t *testing.T) {
	before := color.NoColor
	color.NoColor = false

	t.Cleanup(func() { color.NoColor = before })

	for command, sections := range map[string][]string{
		"":           {"Usage:", "Examples:", "Available Commands:", "Modules:", "Flags:"},
		"env create": {"Usage:", "Examples:", "Flags:", "Global Flags:"},
	} {
		code, stdout, stderr := virga(t, append(strings.Fields(command), "--help")...)
		if code != 0 {
			t.Fatalf("%s --help = %d, %q", command, code, stderr)
		}

		for _, section := range sections {
			if !strings.Contains(stdout, "\n"+heading+section) {
				t.Errorf("%s --help doesn't highlight %s: %q", command, section, stdout)
			}
		}
	}
}

// sectionOf are the first words of the lines under a section's name in a command's help, up to the next empty line.
func sectionOf(help, section string) []string {
	_, rest, _ := strings.Cut(help, "\n"+section+"\n")
	rest, _, _ = strings.Cut(rest, "\n\n")

	var words []string

	for line := range strings.Lines(rest) {
		words = append(words, strings.Fields(line)[0])
	}

	return words
}

func TestModulesHaveTheirOwnSection(t *testing.T) {
	_, help, _ := virga(t, "--help")

	got := sectionOf(help, "Modules:")
	if !slices.Equal(got, []string{"cluster", "incusos"}) {
		t.Errorf("virga --help has the modules %q, want cluster and incusos:\n%s", got, help)
	}

	want := []string{"env", "help", "init", "model", "operation", "release", "status", "test"}

	got = sectionOf(help, "Available Commands:")
	if !slices.Equal(got, want) {
		t.Errorf("virga --help has the commands %q, want %q", got, want)
	}

	if strings.Index(help, "Modules:") < strings.Index(help, "Available Commands:") {
		t.Errorf("virga --help has the modules before its own commands:\n%s", help)
	}

	_, help, _ = virga(t, "cluster", "--help")
	if strings.Contains(help, "Modules:") || !slices.Contains(sectionOf(help, "Available Commands:"), "bootstrap") {
		t.Errorf("virga cluster --help has a section of modules, or lacks bootstrap among its commands:\n%s", help)
	}

	_, help, _ = runWith(t, cli.Config{Topology: topology.Reference()}, "--help")
	if strings.Contains(help, "Modules:") {
		t.Errorf("virga --help of a binary with no module has a section of them:\n%s", help)
	}
}

// color sets NoColor itself for a stdout that isn't a terminal and for NO_COLOR.
func TestHelpIsPlainWithoutColor(t *testing.T) {
	before := color.NoColor
	color.NoColor = true

	t.Cleanup(func() { color.NoColor = before })

	for _, args := range [][]string{{"--help"}, {"env", "create", "--help"}, {"cluster", "join", "--help"}} {
		code, stdout, _ := virga(t, args...)
		if code != 0 || strings.Contains(stdout, "\x1b") {
			t.Errorf("%v = %d, %q, want 0 and no escape codes", args, code, stdout)
		}
	}
}
