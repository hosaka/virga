package main

import (
	"bytes"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"

	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/ovn"
	"hosaka.cc/virga/seam"
	"hosaka.cc/virga/tofu"
	"hosaka.cc/virga/topology"
)

// The most a help text may ask of its reader at once.
const (
	sentenceWords  = 32
	paragraphLines = 6
	lineWidth      = 90
)

// unexplained are words from inside Virga, and marks that hold two sentences together.
var unexplained = []string{";", "—", "–", "decide test", "another schema", "passes a request", "pass a request", "seam", "observe", "binary", "unasked"}

// explained are the words of Virga's output that a help text may use, each with what the text has to say of it.
var explained = map[string]string{
	"gates":          "must be true",
	"postconditions": "must be true after",
}

// everyModule has all of Virga's modules.
func everyModule() cli.Config {
	return cli.Config{
		Modules:  []module.Module{incusos.Module{}, cluster.Module{}, linstor.Module{}, ovn.Module{}, tofu.Module{}},
		Topology: topology.Reference(),
		Layers:   []layer.Layer{cluster.Clustered},
		Seam:     &seam.Manifest{},
	}
}

// helps are the help texts of command and every command under it, by command line.
func helps(t *testing.T, c cli.Config, command ...string) map[string]string {
	t.Helper()

	var stdout, stderr bytes.Buffer

	code := cli.Run(t.Context(), c, append(slices.Clone(command), "--help"), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("%q --help = %d, %q", command, code, &stderr)
	}

	help := stdout.String()

	all := map[string]string{strings.Join(append([]string{"virga"}, command...), " "): help}

	for _, sub := range slices.Concat(sectionOf(help, "Available Commands:"), sectionOf(help, "Modules:")) {
		if sub != "help" {
			maps.Copy(all, helps(t, c, append(slices.Clone(command), sub)...))
		}
	}

	return all
}

// sectionOf are the first words of the lines in the section of a help text, none when it has no such section.
func sectionOf(help, section string) []string {
	_, rest, _ := strings.Cut(help, "\n"+section+"\n")
	rest, _, _ = strings.Cut(rest, "\n\n")

	var words []string

	for line := range strings.Lines(rest) {
		words = append(words, strings.Fields(line)[0])
	}

	return words
}

// paragraphs are the paragraphs and list items of a help text, without its examples and other indented lines.
func paragraphs(help string) []string {
	var (
		all     []string
		current []string
	)

	end := func() {
		if len(current) > 0 {
			all = append(all, strings.Join(current, "\n"))
		}

		current = nil
	}

	for line := range strings.Lines(help) {
		line = strings.TrimSuffix(line, "\n")
		item, listed := strings.CutPrefix(line, "  - ")

		switch {
		case listed:
			end()

			current = []string{item}
		case strings.HasPrefix(line, "    ") && !strings.HasPrefix(line, "     ") && len(current) > 0:
			current = append(current, strings.TrimSpace(line))
		case line == "", strings.HasPrefix(line, " "):
			end()
		default:
			current = append(current, line)
		}
	}

	end()

	return all
}

var sentenceEnd = regexp.MustCompile(`[.:](\s|$)`)

// TestHelpIsPlain is here and not in cli, since the go.sum of every virga directory lists what the tests of cli import.
func TestHelpIsPlain(t *testing.T) {
	all := helps(t, everyModule())
	if len(all) < 55 {
		t.Fatalf("%d commands have a help text, want the whole tree", len(all))
	}

	for name, help := range all {
		text, _, _ := strings.Cut(help, "\nUsage:\n")
		joined := strings.Join(strings.Fields(text), " ")

		for _, word := range unexplained {
			if strings.Contains(help, word) {
				t.Errorf("%s --help has %q", name, word)
			}
		}

		for word, meaning := range explained {
			if strings.Contains(joined, word) && !strings.Contains(joined, meaning) && !strings.Contains(joined, "--help explains") {
				t.Errorf("%s --help has %q and doesn't say what it is", name, word)
			}
		}

		for line := range strings.Lines(text) {
			if len(line) > lineWidth+1 {
				t.Errorf("%s --help has a line of %d characters, %d at most: %q", name, len(line)-1, lineWidth, line)
			}
		}

		for _, paragraph := range paragraphs(text) {
			lines := strings.Count(paragraph, "\n") + 1
			if lines > paragraphLines {
				t.Errorf("%s --help has a paragraph of %d lines, %d at most:\n%s", name, lines, paragraphLines, paragraph)
			}

			for _, sentence := range sentenceEnd.Split(paragraph, -1) {
				words := len(strings.Fields(sentence))
				if words > sentenceWords {
					t.Errorf("%s --help has a sentence of %d words, %d at most: %q", name, words, sentenceWords, sentence)
				}
			}
		}
	}
}

// TestHelpWarnsFirst holds the first two paragraphs of a help text to what the command deletes, stops or can't do.
func TestHelpWarnsFirst(t *testing.T) {
	all := helps(t, everyModule())

	for name, warning := range map[string]string{
		"virga env rebuild":          "delete the whole environment with all of its snapshots",
		"virga env delete":           "doesn't ask you to confirm",
		"virga env reinstall":        "doesn't ask you to confirm",
		"virga env snapshot restore": "doesn't ask you to confirm",
		"virga env snapshot delete":  "doesn't ask you to confirm",
		"virga env snapshot prune":   "deletes snapshots that you saved with virga env snapshot create",
		"virga test":                 "The next test replaces it",
		"virga cluster poweron":      "Power the machines on yourself first",
		"virga incusos reboot":       "its instances run on another member or are stopped",
		"virga incusos update":       "its instances run on another member or are stopped",
		"virga operation resume":     "needs your confirmation again",
	} {
		help, ok := all[name]
		if !ok {
			t.Errorf("there is no command %s", name)
			continue
		}

		text := paragraphs(help)
		first := strings.Join(strings.Fields(strings.Join(text[:min(2, len(text))], " ")), " ")

		if !strings.Contains(first, warning) {
			t.Errorf("the first two paragraphs of %s --help don't say %q:\n%s", name, warning, first)
		}
	}
}

func TestHelpOfAModuleWithChecksAloneNamesNoOperation(t *testing.T) {
	help := helps(t, everyModule())["virga linstor"]
	if !strings.HasPrefix(help, "Checks of the linstor module.\n\nA check reads") || strings.Contains(help, "An operation") {
		t.Errorf("virga linstor --help is\n%s\nwant what a check is, and no operation", help)
	}
}
