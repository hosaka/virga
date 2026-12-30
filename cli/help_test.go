package cli_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/fatih/color"

	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/seam"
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

// grouped is a module with the commands that are set.
type grouped struct {
	bare

	operations []op.Definition
	checks     []model.NamedCheck
	locals     []op.Local
}

func (g grouped) Operations() []op.Definition {
	return g.operations
}

func (g grouped) Checks() []model.NamedCheck {
	return g.checks
}

func (g grouped) Locals() []op.Local {
	return g.locals
}

func TestAGroupNamesOnlyWhatItsModuleHas(t *testing.T) {
	operations := newStager().Operations()
	checks := []model.NamedCheck{{Name: "group.fine", Check: func(*model.Cluster) error { return nil }}}
	locals := []op.Local{{Name: "echo", Summary: "Echo a word"}}

	about := []string{"An operation changes the cluster.", "A check reads the cluster once", "A local command works on this machine only."}

	for _, tc := range []struct {
		m     module.Module
		kinds string
		about []string // of all of about, those the help has
	}{
		{newStager(), "Operations", about[:1]}, // it is no module.Checker
		{grouped{bare: "group", checks: checks}, "Checks", about[1:2]},
		{grouped{bare: "group", locals: locals}, "Local commands", about[2:]},
		{grouped{bare: "group", operations: operations, checks: checks}, "Operations and checks", about[:2]},
		{grouped{bare: "group", operations: operations, locals: locals}, "Operations and local commands", []string{about[0], about[2]}},
		{grouped{bare: "group", checks: checks, locals: locals}, "Checks and local commands", about[1:]},
		{grouped{bare: "group", operations: operations, checks: checks, locals: locals}, "Operations, checks and local commands", about},
	} {
		c := cli.Config{Modules: []module.Module{incusos.Module{}, cluster.Module{}, tc.m}, Topology: topology.Reference(), Seam: &seam.Manifest{}}
		line := tc.kinds + " of the " + tc.m.Name() + " module"

		_, root, _ := runWith(t, c, "--help")
		if !strings.Contains(root, "  "+line+"\n") {
			t.Errorf("virga --help is\n%s\nwant the line %q", root, line)
		}

		_, help, _ := runWith(t, c, tc.m.Name(), "--help")
		if !strings.HasPrefix(help, line+".\n\n") {
			t.Errorf("virga %s --help is\n%s\nwant it to start with %q", tc.m.Name(), help, line)
		}

		for _, text := range about {
			if strings.Contains(help, text) != slices.Contains(tc.about, text) {
				t.Errorf("the help of a module with %s says %q: %t, want %t", tc.kinds, text, strings.Contains(help, text), slices.Contains(tc.about, text))
			}
		}
	}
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

// described is a module whose checks and columns say what they cover, and whose observation runs a command.
type described struct {
	bare
}

func (described) Checks() []model.NamedCheck {
	pass := func(*model.Cluster) error { return nil }

	return []model.NamedCheck{
		{Name: "described.full", Check: pass, Summary: "Check that the shelf is full", Covers: "The check passes when every shelf is full.\nIt doesn't look into the boxes."},
		{Name: "described.plain", Check: pass},
	}
}

func (described) StatusColumns() []module.Column {
	value := func(*model.Cluster, string) string { return "" }

	return []module.Column{{Header: "SHELF", Help: "the shelf it is on", Value: value}, {Header: "BOX", Value: value}}
}

func (described) Executes() string {
	return "runs ls on every shelf"
}

// describedConfig has Virga's modules and described.
func describedConfig() cli.Config {
	return cli.Config{Modules: []module.Module{incusos.Module{}, cluster.Module{}, described{bare("described")}}, Topology: topology.Reference()}
}

func TestCheckHelpSaysWhatItCovers(t *testing.T) {
	_, listing, _ := runWith(t, describedConfig(), "described", "--help")
	for _, want := range []string{"  full        Check that the shelf is full\n", "  plain       Run the check described.plain\n"} {
		if !strings.Contains(listing, want) {
			t.Errorf("described --help is\n%s\nwant %q in it", listing, want)
		}
	}

	_, full, _ := runWith(t, describedConfig(), "described", "full", "--help")
	if !strings.HasPrefix(full, "Check that the shelf is full.\n\nThe check passes when every shelf is full.\nIt doesn't look into the boxes.\n\n") {
		t.Errorf("described full --help is\n%s\nwant its summary, then what it covers", full)
	}

	_, plain, _ := runWith(t, describedConfig(), "described", "plain", "--help")
	if !strings.HasPrefix(plain, "Run the check described.plain.\n\n") || strings.Contains(plain, "\n\n\n") {
		t.Errorf("described plain --help is\n%s\nwant the check's name and no gap for what it covers", plain)
	}
}

func TestStatusHelpListsTheColumns(t *testing.T) {
	_, help, _ := runWith(t, describedConfig(), "status", "--help")

	want := []string{"NODE", "ADDRESS", "MEMBER", "ROLES", "RELEASE", "NEXT", "READY", "ROUTE", "FALLBACK", "ANSWERS", "CLUSTERED", "SHELF", "BOX", "OWN"}

	var got []string

	for _, word := range sectionOf(help, "Columns:") {
		if strings.ToUpper(word) == word && word != "-" {
			got = append(got, word)
		}
	}

	if !slices.Equal(got, want) {
		t.Errorf("status --help has the columns %q, want %q:\n%s", got, want, help)
	}

	if !strings.Contains(help, "the shelf it is on") || !strings.Contains(help, "\n  BOX\n") {
		t.Errorf("status --help is\n%s\nwant what SHELF says, and BOX alone", help)
	}
}

func TestHelpSaysWhatReadingRuns(t *testing.T) {
	const getsAlone = "GET requests and nothing else"

	for _, args := range [][]string{{"status"}, {"cluster", "healthy"}, {"model", "record"}} {
		args = append(args, "--help")

		_, help, _ := virga(t, args...)
		if !strings.Contains(strings.Join(strings.Fields(help), " "), getsAlone) {
			t.Errorf("%v is\n%s\nwant %q in it", args, help, getsAlone)
		}

		_, help, _ = runWith(t, describedConfig(), args...)

		text := strings.Join(strings.Fields(help), " ")
		if strings.Contains(text, getsAlone) || !strings.Contains(text, "The described module also runs ls on every shelf.") {
			t.Errorf("%v with a module that runs a command is\n%s\nwant the command and no promise of GET requests alone", args, help)
		}
	}
}
