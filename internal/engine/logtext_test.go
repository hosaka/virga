package engine_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hosaka.cc/virga/internal/engine"
)

const (
	firstRun  = "20261219-101500-1a2b3c4d"
	secondRun = "20261219-111500-5e6f7a8b"
)

// written is what WriteLog prints of log, whose times count in seconds from 10:15, with a full log for each of runs.
func written(t *testing.T, colored bool, log []engine.Outcome, runs ...string) string {
	t.Helper()

	state := t.TempDir()

	dir := filepath.Join(state, "operations", firstRun)

	err := os.MkdirAll(dir, 0o700)
	if err != nil {
		t.Fatal(err)
	}

	var data strings.Builder

	for _, out := range log {
		line, err := json.Marshal(out)
		if err != nil {
			t.Fatal(err)
		}

		data.WriteString(string(line) + "\n")
	}

	err = os.WriteFile(filepath.Join(dir, "log.jsonl"), []byte(data.String()), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	for _, run := range runs {
		err = errors.Join(os.MkdirAll(engine.RunDir(state, run), 0o700), os.WriteFile(filepath.Join(engine.RunDir(state, run), "log"), nil, 0o600))
		if err != nil {
			t.Fatal(err)
		}
	}

	var out strings.Builder

	err = engine.OpenRecords(state).WriteLog(&out, firstRun, colored)
	if err != nil {
		t.Fatalf("WriteLog: %v", err)
	}

	return strings.ReplaceAll(out.String(), state, "STATE")
}

func at(seconds int) time.Time {
	return time.Date(2026, 12, 19, 10, 15, 0, 0, time.UTC).Add(time.Duration(seconds) * time.Second)
}

func TestWriteLog(t *testing.T) {
	log := []engine.Outcome{
		{Time: at(0), Run: firstRun, Kind: "gate", Name: "g1", Outcome: "ok"},
		{Time: at(0), Run: firstRun, Kind: "gate", Name: "g2", Outcome: "ok"},
		{Time: at(1), Run: firstRun, Section: "node-1", Kind: "step", Name: "join node-1", Outcome: "started"},
		{Time: at(4), Run: firstRun, Section: "node-1", Kind: "step", Name: "join node-1", Outcome: "done"},
		{Time: at(76), Run: firstRun, Section: "node-1", Kind: "wait", Name: "node-1 is online", Outcome: "done"},
		{Time: at(77), Run: firstRun, Section: "node-2", Kind: "step", Name: "join node-2", Outcome: "started"},
		{Time: at(97), Run: firstRun, Section: "node-2", Kind: "step", Name: "join node-2", Outcome: "failed", Message: "no route\nto it"},
		{Time: at(3600), Run: secondRun, Kind: "gate", Name: "g1", Outcome: "ok"},
		{Time: at(3601), Run: secondRun, Section: "node-1", Kind: "step", Name: "join node-1", Outcome: "skipped"},
		{Time: at(3602), Run: secondRun, Section: "node-2", Kind: "step", Name: "join node-2", Outcome: "started"},
	}

	want := `run 20261219-101500-1a2b3c4d
2026-12-19T10:15:00Z 2 gates ok

node-1
  2026-12-19T10:15:04Z step join node-1: done
  2026-12-19T10:16:16Z wait node-1 is online: done, 1m12s

node-2
  2026-12-19T10:16:37Z step join node-2: failed, no route, to it, 20s

full log: STATE/runs/20261219-101500-1a2b3c4d/log

run 20261219-111500-5e6f7a8b
2026-12-19T11:15:00Z 1 gate ok

node-1
  2026-12-19T11:15:01Z step join node-1: skipped

node-2
  2026-12-19T11:15:02Z step join node-2: started

full log: gone, it was STATE/runs/20261219-111500-5e6f7a8b/log
`

	got := written(t, false, log, firstRun)
	if got != want {
		t.Errorf("WriteLog() =\n%s\nwant\n%s", got, want)
	}

	if !strings.Contains(written(t, true, log), "\x1b[") {
		t.Error("in color WriteLog has no escape codes")
	}
}

func TestWriteLogWithoutSections(t *testing.T) {
	want := `run 20261219-101500-1a2b3c4d
2026-12-19T10:15:00Z 1 gate ok
2026-12-19T10:15:02Z step a: done
2026-12-19T10:15:03Z post p: ok

full log: STATE/runs/20261219-101500-1a2b3c4d/log
`

	got := written(t, false, []engine.Outcome{
		{Time: at(0), Run: firstRun, Kind: "gate", Name: "g1", Outcome: "ok"},
		{Time: at(1), Run: firstRun, Kind: "step", Name: "a", Outcome: "started"},
		{Time: at(2), Run: firstRun, Kind: "step", Name: "a", Outcome: "done"},
		{Time: at(3), Run: firstRun, Kind: "post", Name: "p", Outcome: "ok"},
	}, firstRun)
	if got != want {
		t.Errorf("WriteLog() =\n%s\nwant\n%s", got, want)
	}

	if written(t, false, nil) != "" {
		t.Error("the log of an operation that logged nothing isn't empty")
	}
}
