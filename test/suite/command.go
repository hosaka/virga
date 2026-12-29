package suite

import (
	"bytes"
	"cmp"
	"context"
	"encoding/csv"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/internal/engine"
)

// RunVirga runs a command line in the test's process, built with config, and returns the exit code, stdout and stderr.
func RunVirga(ctx context.Context, t *testing.T, config cli.Config, args ...string) (int, string, string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	code := cli.Run(ctx, config, args, &stdout, &stderr)
	t.Logf("virga %s = %d\n%s%s", strings.Join(args, " "), code, stdout.String(), stderr.String())

	return code, stdout.String(), stderr.String()
}

// RecordModel runs model record, built with config, into $VIRGA_RECORD/<file>, or into the test's own directory when VIRGA_RECORD is unset.
func RecordModel(t *testing.T, config cli.Config, file string) {
	t.Helper()

	path := filepath.Join(cmp.Or(os.Getenv("VIRGA_RECORD"), t.TempDir()), file)

	code, stdout, stderr := RunVirga(t.Context(), t, config, "model", "record", path)
	if code != 0 {
		t.Fatalf("model record = %d, %q, %q", code, stdout, stderr)
	}

	data, err := os.ReadFile(path)
	if err != nil || bytes.Contains(data, []byte("PRIVATE KEY")) {
		t.Fatalf("the recorded model %s holds a key or can't be read: %v", path, err)
	}
}

// RunDirs are the directories of the runs under $XDG_STATE_HOME/virga/runs.
func RunDirs(t *testing.T) []string {
	t.Helper()

	runs, err := filepath.Glob(filepath.Join(os.Getenv("XDG_STATE_HOME"), "virga", "runs", "*"))
	if err != nil {
		t.Fatal(err)
	}

	return runs
}

// NewLog is the log of the one run that isn't in before, what RunDirs gave earlier. Two runs begun in the same second have ids in no order, so the newest id may be the other one.
func NewLog(t *testing.T, before []string) string {
	t.Helper()

	added := slices.DeleteFunc(RunDirs(t), func(dir string) bool { return slices.Contains(before, dir) })
	if len(added) != 1 {
		t.Fatalf("there are %d new runs, want one", len(added))
	}

	return RunLog(t, filepath.Base(added[0]))
}

// RunLog is the log of run id under $XDG_STATE_HOME/virga/runs.
func RunLog(t *testing.T, id string) string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(os.Getenv("XDG_STATE_HOME"), "virga", "runs", id, "log"))
	if err != nil {
		t.Fatalf("the log of run %s: %v", id, err)
	}

	return string(data)
}

// OutcomeAt is when the operation's log has the step's outcome.
func OutcomeAt(t *testing.T, log []engine.Outcome, step, outcome string) time.Time {
	t.Helper()

	i := slices.IndexFunc(log, func(o engine.Outcome) bool { return o.Kind == "step" && o.Name == step && o.Outcome == outcome })
	if i < 0 {
		t.Fatalf("the operation's log has no step %s %s", step, outcome)
	}

	return log[i].Time
}

// DoneOperation is the id in the line operation <id>: done of what a run printed, "" when it has none.
func DoneOperation(stdout string) string {
	for line := range strings.Lines(stdout) {
		rest, ok := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "operation ")
		id, done := strings.CutSuffix(rest, ": done")

		if ok && done {
			return id
		}
	}

	return ""
}

// Records are the records of text, which is CSV.
func Records(t *testing.T, text string) [][]string {
	t.Helper()

	r, err := csv.NewReader(strings.NewReader(text)).ReadAll()
	if err != nil {
		t.Fatalf("reading %q as csv: %v", text, err)
	}

	return r
}

// tookSuffix is how long an entry took, at the end of its line.
var tookSuffix = regexp.MustCompile(`: done, [0-9hms]+$`)

// Lines are the lines a run printed as they are without its layout: not indented, a note's items on the note's line, and no word on how long an entry took.
func Lines(text string) []string {
	var (
		lines  []string
		margin int // of the last line that isn't a note's items
	)

	for line := range strings.SplitSeq(text, "\n") {
		bare := strings.TrimLeft(line, " ")
		indented := len(line) - len(bare)

		if len(lines) > 0 && strings.HasPrefix(lines[len(lines)-1], "note ") && indented == margin+4 {
			lines[len(lines)-1] += " " + bare

			continue
		}

		margin = indented
		lines = append(lines, tookSuffix.ReplaceAllString(bare, ": done"))
	}

	return lines
}

// HasLine reports whether Lines of text has line.
func HasLine(text, line string) bool {
	return slices.Contains(Lines(text), line)
}

// TableCell is the cell under header in node's row of a table that status printed, "" when it has none.
func TableCell(table, node, header string) string {
	var headers []string

	for line := range strings.Lines(table) {
		cells := strings.Split(line, "│")
		if len(cells) < 3 {
			continue
		}

		cells = cells[1 : len(cells)-1]
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}

		i := slices.Index(headers, header)

		switch {
		case headers == nil:
			headers = cells
		case cells[0] == node && i >= 0 && i < len(cells):
			return cells[i]
		}
	}

	return ""
}
