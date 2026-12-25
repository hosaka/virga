package cli_test

import (
	"strings"
	"testing"

	"github.com/fatih/color"
)

// heading is how a terminal shows a section's name in incus's own help.
const heading = "\x1b[96;1;4m"

func TestHelpSectionsAreHighlighted(t *testing.T) {
	before := color.NoColor
	color.NoColor = false

	t.Cleanup(func() { color.NoColor = before })

	for command, sections := range map[string][]string{
		"":           {"Usage:", "Examples:", "Available Commands:", "Flags:"},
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
