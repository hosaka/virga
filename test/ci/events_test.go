package main

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

const (
	installPackage = "hosaka.cc/virga/test/system/install/node"
	envPackage     = "hosaka.cc/virga/test/system/env"
)

// at is an event of pkg a number of seconds after 03:00 UTC.
func at(seconds float64, action, pkg, test string, elapsed float64) map[string]any {
	when := time.Date(2026, 12, 25, 3, 0, 0, 0, time.UTC).Add(time.Duration(seconds * float64(time.Second)))

	e := map[string]any{"Time": when.Format(time.RFC3339Nano), "Action": action, "Package": pkg, "Elapsed": elapsed}
	if test != "" {
		e["Test"] = test
	}

	return e
}

func TestReadRun(t *testing.T) {
	input := "go: downloading x\n" + stream(t,
		map[string]any{"Action": "build-output", "ImportPath": envPackage, "Output": "# env\n"},
		at(0, "start", updatePackage, "", 0),
		at(1, "start", hostPackage, "", 0),
		at(2, "start", envPackage, "", 0),
		at(2, "run", updatePackage, "TestUpdate", 0),
		at(2, "run", hostPackage, "TestHost", 0),
		at(2, "run", hostPackage, "TestHost/subtest", 0),
		at(2, "run", hostPackage, "TestSkipped", 0),
		// Two packages at once have a test of one name, and one of them finishes.
		at(2, "run", envPackage, "TestSame", 0),
		at(2, "run", hostPackage, "TestSame", 0),
		at(3, "pass", hostPackage, "TestSame", 1),
		at(3, "pass", updatePackage, "TestUpdate", 1),
		at(4, "fail", hostPackage, "TestHost/subtest", 1),
		at(5, "pass", hostPackage, "TestHost/another", 1),
		at(6, "fail", hostPackage, "TestHost", 3),
		at(7, "skip", hostPackage, "TestSkipped", 0),
		at(8, "fail", hostPackage, "", 7),
		at(738, "pass", updatePackage, "", 738),
		at(740, "output", envPackage, "TestEnv", 0),
	)

	got, err := readRun(strings.NewReader(input))
	if err != nil {
		t.Fatalf("readRun: %v", err)
	}

	start := time.Date(2026, 12, 25, 3, 0, 0, 0, time.UTC)
	want := testRun{
		from: start,
		to:   start.Add(740 * time.Second),
		packages: []packageRun{
			{name: "update", result: "pass", took: 738 * time.Second},
			{name: "host", result: "fail", took: 7 * time.Second},
			{name: "env", result: "unfinished"},
		},
		passed:     2,
		failed:     []string{"host TestHost"},
		skipped:    []string{"host TestSkipped"},
		unfinished: []string{"env TestSame"},
	}

	if !got.from.Equal(want.from) || !got.to.Equal(want.to) {
		t.Errorf("readRun ran from %s to %s, want %s to %s", got.from, got.to, want.from, want.to)
	}

	got.from, got.to = want.from, want.to
	if !reflect.DeepEqual(got, want) {
		t.Errorf("readRun = %+v, want %+v", got, want)
	}
}

// eventsFile is a file holding the events.
func eventsFile(t *testing.T, events ...map[string]any) string {
	t.Helper()

	file := filepath.Join(t.TempDir(), "events.json")

	err := os.WriteFile(file, []byte(stream(t, events...)), 0o644)
	if err != nil {
		t.Fatal(err)
	}

	return file
}

// appended is what summary prints on stdout and stderr for file after today's lines.
func appended(t *testing.T, file string) (string, string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	err := appendRun(file, &stdout, &stderr)
	if err != nil {
		t.Fatalf("appendRun(%q): %v", file, err)
	}

	return stdout.String(), stderr.String()
}

func TestSummaryOfARun(t *testing.T) {
	t.Setenv("VIRGA_SYSTEM_ENVS", "2")

	events := []map[string]any{at(0, "start", updatePackage, "", 0), at(1, "start", installPackage, "", 0)}
	for range 35 {
		events = append(events, at(2, "pass", updatePackage, "TestUpdate", 1))
	}

	events = append(events,
		at(3, "skip", installPackage, "TestInstallDetectsSecureBoot", 0),
		at(738, "pass", updatePackage, "", 737.6),
		at(2428, "pass", installPackage, "", 2426.2),
	)

	got, said := appended(t, eventsFile(t, events...))

	want := `- Environments at once: 2
- Ran: 2026-12-25T03:00:00Z to 2026-12-25T03:40:28Z, 2428 s
- Tests: 35 passed, 0 failed, 1 skipped
- Skipped: install/node TestInstallDetectsSecureBoot

| Package | Result | Seconds |
|---|---|---|
| update | pass | 738 |
| install/node | pass | 2426 |
`
	if got != want || said != "" {
		t.Errorf("the run's summary is:\n%s\nwith %q on stderr, want:\n%s", got, said, want)
	}
}

func TestSummaryNamesWhatFailed(t *testing.T) {
	t.Setenv("VIRGA_SYSTEM_ENVS", "")

	got, _ := appended(t, eventsFile(t,
		at(0, "start", hostPackage, "", 0),
		at(1, "fail", hostPackage, "TestHost", 1),
		at(2, "fail", hostPackage, "TestSubnet", 1),
		at(3, "fail", hostPackage, "", 3),
	))

	for _, want := range []string{"- Environments at once: 1\n", "- Tests: 0 passed, 2 failed, 0 skipped\n- Failed: host TestHost, host TestSubnet\n\n|"} {
		if !strings.Contains(got, want) {
			t.Errorf("the run's summary lacks %q:\n%s", want, got)
		}
	}
}

func TestSummaryNamesWhatDidNotFinish(t *testing.T) {
	t.Setenv("VIRGA_SYSTEM_ENVS", "")

	// A test that times out or exits ends its package alone.
	got, _ := appended(t, eventsFile(t,
		at(0, "start", hostPackage, "", 0),
		at(1, "run", hostPackage, "TestHost", 0),
		at(2, "pass", hostPackage, "TestHost", 1),
		at(3, "run", hostPackage, "TestHangs", 0),
		at(4, "fail", hostPackage, "", 4),
		at(5, "start", envPackage, "", 0),
	))

	want := `- Environments at once: 1
- Ran: 2026-12-25T03:00:00Z to 2026-12-25T03:00:05Z, 5 s
- Tests: 1 passed, 0 failed, 0 skipped, 1 unfinished
- Unfinished: host TestHangs

| Package | Result | Seconds |
|---|---|---|
| host | fail | 4 |
| env | unfinished | - |
`
	if got != want {
		t.Errorf("the run's summary is:\n%s\nwant:\n%s", got, want)
	}
}

func TestSummaryOfNoTest(t *testing.T) {
	t.Setenv("VIRGA_SYSTEM_ENVS", "")

	got, _ := appended(t, eventsFile(t, map[string]any{"Action": "build-output", "ImportPath": envPackage, "Output": "# env\n"}))

	want := "- Environments at once: 1\n- Ran: nothing, the events hold no test\n"
	if got != want {
		t.Errorf("the run's summary is:\n%s\nwant:\n%s", got, want)
	}
}

func TestSummaryWithoutEvents(t *testing.T) {
	for _, file := range []string{"", filepath.Join(t.TempDir(), "none.json")} {
		got, said := appended(t, file)
		if got != "" || said == "" {
			t.Errorf("appendRun(%q) prints %q and %q on stderr, want only a line on stderr", file, got, said)
		}
	}
}
