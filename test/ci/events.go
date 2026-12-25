package main

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"
)

// unfinished is the result of what has not ended.
const unfinished = "unfinished"

// testRun is what a run's events say: its first and last moment, its packages in the order they started and its top-level tests, unfinished until they end.
type testRun struct {
	from, to        time.Time
	packages        []packageRun
	passed          int
	failed, skipped []string
	unfinished      []string
}

// packageRun is a package of a run, unfinished until it ends.
type packageRun struct {
	name, result string
	took         time.Duration
}

// seconds is how long the package took, "-" while it is unfinished.
func (p packageRun) seconds() string {
	if p.result == unfinished {
		return "-"
	}

	return fmt.Sprintf("%.0f", p.took.Seconds())
}

// readRun reads the events of go test -json, passing over the lines that are none.
func readRun(r io.Reader) (testRun, error) {
	var run testRun

	// latest is where each package's last start is in the run's packages.
	latest := map[string]int{}

	start := func(name string) {
		latest[name] = len(run.packages)
		run.packages = append(run.packages, packageRun{name: name, result: unfinished})
	}

	err := eachLine(r, func(line []byte) {
		e, ok := parseEvent(line)
		if !ok {
			return
		}

		// A build's events have no time.
		if !e.Time.IsZero() {
			run.from = cmp.Or(run.from, e.Time)
			run.to = e.Time
		}

		test := e.name() + " " + e.Test
		isTest := e.Test != "" && !strings.Contains(e.Test, "/")

		if isTest && e.isResult() {
			run.unfinished = slices.DeleteFunc(run.unfinished, func(u string) bool { return u == test })
		}

		switch {
		case e.Action == "start":
			start(e.name())
		case e.ends():
			_, started := latest[e.name()]
			if !started {
				start(e.name())
			}

			p := &run.packages[latest[e.name()]]
			p.result = e.Action
			p.took = time.Duration(e.Elapsed * float64(time.Second))
		case !isTest:
		case e.Action == "run":
			run.unfinished = append(run.unfinished, test)
		case e.Action == "pass":
			run.passed++
		case e.Action == "fail":
			run.failed = append(run.failed, test)
		case e.Action == "skip":
			run.skipped = append(run.skipped, test)
		}
	})

	return run, err
}

// readRunIn is readRun on the events in file.
func readRunIn(file string) (testRun, error) {
	events, err := os.Open(file)
	if err != nil {
		return testRun{}, err
	}

	defer events.Close()

	return readRun(events)
}

// notPassed is a line for each test that failed or is unfinished, behind its package as in the log.
func (run testRun) notPassed() string {
	var b strings.Builder

	for _, test := range run.failed {
		pkg, name, _ := strings.Cut(test, " ")
		_, _ = fmt.Fprintf(&b, "[%s] failed: %s\n", pkg, name)
	}

	for _, test := range run.unfinished {
		pkg, name, _ := strings.Cut(test, " ")
		_, _ = fmt.Fprintf(&b, "[%s] unfinished: %s\n", pkg, name)
	}

	return b.String()
}

// markdown is the run's part of the summary, with envs environments at once.
func (run testRun) markdown(envs string) string {
	var b strings.Builder

	_, _ = fmt.Fprintf(&b, "- Environments at once: %s\n", envs)

	// Only a build's events have no time, so there is no test to tell of.
	if run.from.IsZero() {
		b.WriteString("- Ran: nothing, the events hold no test\n")

		return b.String()
	}

	_, _ = fmt.Fprintf(&b, "- Ran: %s to %s, %.0f s\n", run.from.UTC().Format(time.RFC3339), run.to.UTC().Format(time.RFC3339), run.to.Sub(run.from).Seconds())
	_, _ = fmt.Fprintf(&b, "- Tests: %d passed, %d failed, %d skipped", run.passed, len(run.failed), len(run.skipped))

	if len(run.unfinished) != 0 {
		_, _ = fmt.Fprintf(&b, ", %d unfinished", len(run.unfinished))
	}

	b.WriteString("\n")

	for _, named := range []struct {
		label string
		tests []string
	}{{"Failed", run.failed}, {"Skipped", run.skipped}, {"Unfinished", run.unfinished}} {
		if len(named.tests) != 0 {
			_, _ = fmt.Fprintf(&b, "- %s: %s\n", named.label, strings.Join(named.tests, ", "))
		}
	}

	b.WriteString("\n| Package | Result | Seconds |\n|---|---|---|\n")

	for _, p := range run.packages {
		_, _ = fmt.Fprintf(&b, "| %s | %s | %s |\n", p.name, p.result, p.seconds())
	}

	return b.String()
}

// appendRun prints what the events in file say of a run, and a line on stderr when there is no file to read.
func appendRun(file string, stdout, stderr io.Writer) error {
	if file == "" {
		_, err := fmt.Fprintln(stderr, "no events file is named, so the summary says nothing of the tests")

		return err
	}

	run, err := readRunIn(file)
	if errors.Is(err, fs.ErrNotExist) {
		_, err = fmt.Fprintf(stderr, "the run's events: %v\n", err)

		return err
	}

	if err != nil {
		return err
	}

	_, err = io.WriteString(stdout, run.markdown(cmp.Or(os.Getenv("VIRGA_SYSTEM_ENVS"), "1")))

	return err
}
