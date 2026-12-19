package runtime

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

// interval is how often a wait observes, which tests shorten.
var interval = 10 * time.Second

// nodeDiagnosis bounds the diagnosis of one node.
const nodeDiagnosis = 60 * time.Second

// The tails a diagnosis prints of what a machine says.
const (
	journalEntries = "20"
	consoleLines   = 40
)

// ErrTimeout means a wait's check didn't hold by its deadline.
var ErrTimeout = errors.New("the wait's deadline passed")

// Wait is a check to wait for, within a deadline.
type Wait struct {
	Name     string
	Check    model.Check
	Deadline time.Duration
}

// Wait observes and evaluates the check at once and then every interval until it holds, it reports that waiting won't help, or the deadline passes. The deadline bounds each observation too: one it cuts short reports only when no whole observation did, and one it cut short of a model reports that none finished.
func (r *Run) Wait(ctx context.Context, w Wait) error {
	waitCtx, cancel := context.WithTimeout(ctx, w.Deadline)
	defer cancel()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	var (
		last    *model.Cluster
		report  error
		printed string
		whole   bool // report is from an observation the deadline didn't cut short
	)

	for {
		c, err := r.Observe(waitCtx)
		if ctx.Err() != nil {
			return ctx.Err()
		}

		cut := waitCtx.Err() != nil
		if cut && whole {
			break
		}

		// The error of an observation the deadline cut short is the cut's.
		if cut && err != nil {
			report = fmt.Errorf("no observation finished within %s", w.Deadline)

			break
		}

		whole = !cut

		if err == nil {
			last, err = c, w.Check(c)
		}

		report = err

		switch {
		case report == nil:
			r.event(Event{Kind: "wait", Name: w.Name, Status: "done"})

			return nil
		case errors.Is(report, model.ErrWontRecover):
			r.event(Event{Kind: "wait", Name: w.Name, Status: "failed", Message: report.Error()})

			return fmt.Errorf("wait %s: %w", w.Name, report)
		case report.Error() != printed:
			printed = report.Error()
			r.event(Event{Kind: "wait", Name: w.Name, Status: "waiting", Message: printed})
		}

		select {
		case <-waitCtx.Done():
		case <-ticker.C:
		}

		// A tick and the deadline can be ready together, and the deadline wins.
		if waitCtx.Err() != nil {
			break
		}
	}

	if ctx.Err() != nil {
		return ctx.Err()
	}

	return r.timedOut(ctx, w, last, report)
}

// timedOut fails a wait whose deadline passed, with the last report and the diagnosis of the last model, or without one of the core the target knows.
func (r *Run) timedOut(ctx context.Context, w Wait, last *model.Cluster, report error) error {
	r.event(Event{Kind: "wait", Name: w.Name, Status: "failed", Message: "not within " + w.Deadline.String()})

	if last == nil {
		last = r.target.Known()
	}

	r.Diagnose(ctx, last)
	r.event(Event{Kind: "log", Message: filepath.Join(r.Dir, "log")})

	return fmt.Errorf("wait %s: %w, the last report: %w", w.Name, ErrTimeout, report)
}

// Diagnose prints what each node of c sees on its own, the nodes asked in parallel, each within a minute.
func (r *Run) Diagnose(ctx context.Context, c *model.Cluster) {
	r.diagnosis(fmt.Sprintf("diagnosis of %s, what each node sees on its own:", r.target.Name))

	nodes := slices.Sorted(maps.Keys(c.Nodes))
	diagnoses := make([][]string, len(nodes))

	var wg sync.WaitGroup

	for i, node := range nodes {
		wg.Go(func() {
			diagnoses[i] = r.diagnoseNode(ctx, c, node)
		})
	}

	wg.Wait()

	for i, node := range nodes {
		r.diagnosis(node + ":")

		for _, line := range diagnoses[i] {
			r.diagnosis("  " + line)
		}
	}
}

// diagnosis prints one line of a diagnosis as it is.
func (r *Run) diagnosis(line string) {
	r.Say("diagnosis", line)
}

// diagnoseNode is each Diagnoser module's lines in module order, then, when none was answered on a virtual node, what its machine says.
func (r *Run) diagnoseNode(ctx context.Context, c *model.Cluster, node string) []string {
	ctx, cancel := context.WithTimeout(ctx, nodeDiagnosis)
	defer cancel()

	var (
		lines    []string
		answered bool
	)

	for _, m := range r.modules {
		d, ok := m.(module.Diagnoser)
		if !ok {
			continue
		}

		diagnosis := d.Diagnose(ctx, r.target, c, node)
		lines = append(lines, diagnosis.Lines...)
		answered = answered || diagnosis.Answered
	}

	if answered || r.machine == nil {
		return lines
	}

	return append(lines, r.fromMachine(ctx, node, r.machine(node))...)
}

// fromMachine is the node's journals through its agent when it answers, then the tail of its console log.
func (r *Run) fromMachine(ctx context.Context, node string, m Machine) []string {
	var lines []string

	ready, err := m.AgentReady()

	switch {
	case err != nil:
		lines = append(lines, "its agent doesn't answer: "+err.Error())
	case !ready:
		lines = append(lines, "its agent doesn't answer")
	default:
		for _, unit := range []string{"incus-osd", "incus"} {
			lines = append(lines, unit+" journal, through the agent:")
			lines = append(lines, indent(textLines(r.agent(ctx, node, m, "journalctl", "-b", "-u", unit, "-n", journalEntries, "-o", "cat")))...)
		}
	}

	console, err := m.ConsoleLog()
	if err != nil {
		console = err.Error()
	}

	lines = append(lines, "console:")

	return append(lines, indent(lastLines(console, consoleLines))...)
}

// agent runs argv through the machine's agent and logs it with its full output. An error is the output.
func (r *Run) agent(ctx context.Context, node string, m Machine, argv ...string) string {
	out, err := m.Exec(ctx, argv...)

	head := fmt.Sprintf("agent %s: %s", node, strings.Join(argv, " "))
	if err != nil {
		head += ": " + err.Error()
	}

	r.logLines(append([]string{head}, indent(textLines(out))...)...)

	if err != nil {
		return err.Error()
	}

	return out
}

// lastLines are the last n lines of s.
func lastLines(s string, n int) []string {
	lines := textLines(s)
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}

	return lines
}

// textLines are the lines of s without their line endings.
func textLines(s string) []string {
	var lines []string

	for line := range strings.Lines(s) {
		lines = append(lines, strings.TrimRight(line, "\r\n"))
	}

	return lines
}

func indent(lines []string) []string {
	indented := make([]string, len(lines))
	for i, line := range lines {
		indented[i] = "  " + line
	}

	return indented
}
