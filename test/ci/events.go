package main

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"
)

// testRun is what a run's events say: its first and last moment, its packages in the order they started and its top-level tests.
type testRun struct {
	from, to        time.Time
	packages        []packageRun
	passed          int
	failed, skipped []string
}

// packageRun is a package of a run, unfinished until it ends.
type packageRun struct {
	name, result string
	took         time.Duration
}

// readRun reads the events of go test -json, passing over the lines that are none.
func readRun(r io.Reader) (testRun, error) {
	var run testRun

	// latest is where each package's last start is in the run's packages.
	latest := map[string]int{}

	start := func(name string) {
		latest[name] = len(run.packages)
		run.packages = append(run.packages, packageRun{name: name, result: "unfinished"})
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
		case e.Test == "" || strings.Contains(e.Test, "/"):
		case e.Action == "pass":
			run.passed++
		case e.Action == "fail":
			run.failed = append(run.failed, e.name()+" "+e.Test)
		case e.Action == "skip":
			run.skipped = append(run.skipped, e.name()+" "+e.Test)
		}
	})

	return run, err
}

// markdown is the run's part of the summary, with envs environments at once.
func (run testRun) markdown(envs string) string {
	var b strings.Builder

	_, _ = fmt.Fprintf(&b, "- Environments at once: %s\n", envs)
	_, _ = fmt.Fprintf(&b, "- Ran: %s to %s, %.0f s\n", run.from.UTC().Format(time.RFC3339), run.to.UTC().Format(time.RFC3339), run.to.Sub(run.from).Seconds())
	_, _ = fmt.Fprintf(&b, "- Tests: %d passed, %d failed, %d skipped\n", run.passed, len(run.failed), len(run.skipped))

	if len(run.failed) != 0 {
		_, _ = fmt.Fprintf(&b, "- Failed: %s\n", strings.Join(run.failed, ", "))
	}

	if len(run.skipped) != 0 {
		_, _ = fmt.Fprintf(&b, "- Skipped: %s\n", strings.Join(run.skipped, ", "))
	}

	b.WriteString("\n| Package | Result | Seconds |\n|---|---|---|\n")

	for _, p := range run.packages {
		_, _ = fmt.Fprintf(&b, "| %s | %s | %.0f |\n", p.name, p.result, p.took.Seconds())
	}

	return b.String()
}

// appendRun prints what the events in file say of a run, and a line on stderr when there is no file to read.
func appendRun(file string, stdout, stderr io.Writer) error {
	if file == "" {
		_, err := fmt.Fprintln(stderr, "no events file is named, so the summary says nothing of the tests")

		return err
	}

	events, err := os.Open(file)
	if errors.Is(err, fs.ErrNotExist) {
		_, err = fmt.Fprintf(stderr, "the run's events: %v\n", err)

		return err
	}

	if err != nil {
		return err
	}

	defer events.Close()

	run, err := readRun(events)
	if err != nil {
		return err
	}

	_, err = io.WriteString(stdout, run.markdown(cmp.Or(os.Getenv("VIRGA_SYSTEM_ENVS"), "1")))

	return err
}
