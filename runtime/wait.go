package runtime

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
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

// ErrStalled means a wait's remedy ran and its report still didn't change.
var ErrStalled = errors.New("the wait's remedy changed nothing")

// Wait observes and evaluates the check at once and then every interval until it holds, it reports that waiting won't help, or the deadline passes. The deadline bounds each observation too: one it cuts short reports only when no whole observation did, and one it cut short of a model reports that none finished. A remedy runs once when the report stayed the same for the stall period, and the wait fails when it then stays the same for as long again.
func (r *Run) Wait(ctx context.Context, w plan.Wait) error {
	waitCtx, cancel := context.WithTimeout(ctx, w.Deadline)
	defer cancel()

	var (
		last     *model.Cluster
		report   error
		printed  string
		since    = time.Now() // when the report changed last before the remedy, then when the remedy returned
		remedied bool
		changed  bool // the report changed after the remedy
	)

	for c, err := range r.poll(waitCtx, w.Check, w.Deadline) {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		if c != nil {
			last = c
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

			if remedied {
				changed = true
			} else {
				since = time.Now()
			}
		}

		if w.Remedy == nil || changed || time.Since(since) < w.Stall {
			continue
		}

		if remedied {
			r.diagnosed(ctx, w.Name, fmt.Sprintf("remedy %s changed nothing within %s", w.Remedy.Name, w.Stall), last)

			return fmt.Errorf("wait %s: %w, the last report: %w", w.Name, ErrStalled, report)
		}

		err = r.remedy(waitCtx, w)
		if err != nil {
			return err
		}

		remedied, since = true, time.Now()
	}

	if ctx.Err() != nil {
		return ctx.Err()
	}

	r.diagnosed(ctx, w.Name, "not within "+w.Deadline.String(), last)

	return fmt.Errorf("wait %s: %w, the last report: %w", w.Name, ErrTimeout, report)
}

// poll observes within ctx at once and then every interval until ctx is done, yielding each model and check's report on it. Once ctx is done, an observation it cut short is yielded only when no whole one came before, and one it cut short of a model as the report that none finished within deadline.
func (r *Run) poll(ctx context.Context, check model.Check, deadline time.Duration) iter.Seq2[*model.Cluster, error] {
	return func(yield func(*model.Cluster, error) bool) {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		whole := false

		for {
			c, err := r.Observe(ctx)
			cut := ctx.Err() != nil

			switch {
			case cut && whole:
				return
			case cut && err != nil:
				err = fmt.Errorf("no observation finished within %s", deadline)
			case err == nil:
				err = check(c)
			}

			if !yield(c, err) || cut {
				return
			}

			whole = true

			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}

			// A tick and the deadline can be ready together, and the deadline wins.
			if ctx.Err() != nil {
				return
			}
		}
	}
}

// remedy runs the wait's remedy once. An error the cluster answered fails the wait, and any other goes to the log for the report to decide.
func (r *Run) remedy(ctx context.Context, w plan.Wait) error {
	r.event(Event{Kind: "wait", Name: w.Name, Message: "remedy " + w.Remedy.Name})

	err := w.Remedy.Do(ctx, r.action(ctx, "wait", w.Name))

	switch {
	case plan.IsFinal(err):
		r.event(Event{Kind: "wait", Name: w.Name, Status: "failed", Message: fmt.Sprintf("remedy %s: %v", w.Remedy.Name, err)})

		return fmt.Errorf("wait %s: remedy %s: %w", w.Name, w.Remedy.Name, err)
	case err != nil:
		r.logLines(fmt.Sprintf("wait %s: remedy %s: %v", w.Name, w.Remedy.Name, err))
	}

	return nil
}

// diagnosed prints why a wait failed, the diagnosis of the last model, or without one of the core the target knows, and the log's path.
func (r *Run) diagnosed(ctx context.Context, name, why string, last *model.Cluster) {
	r.event(Event{Kind: "wait", Name: name, Status: "failed", Message: why})

	if last == nil {
		last = r.target.Known()
	}

	r.Diagnose(ctx, last)
	r.event(Event{Kind: "log", Message: filepath.Join(r.Dir, "log")})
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
