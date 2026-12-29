package runtime

import (
	"cmp"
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
	"hosaka.cc/virga/substrate"
)

// interval is how often a wait observes, and probeInterval how often a wait or a step asks its probe, which tests shorten.
var (
	interval      = 10 * time.Second
	probeInterval = 2 * time.Second
)

// nodeDiagnosis bounds the diagnosis of one node.
const nodeDiagnosis = 60 * time.Second

// The tails a diagnosis prints of what a machine says.
const (
	journalEntries = "20"
	consoleLines   = 40
)

// ErrTimeout means a wait's check didn't hold by its deadline.
var ErrTimeout = errors.New("the wait's deadline passed")

// ErrStalled means a wait's remedy fixed something and its report still didn't change.
var ErrStalled = errors.New("the wait's remedy changed nothing")

// Wait waits as held does, without the model.
func (r *Run) Wait(ctx context.Context, w plan.Wait) error {
	_, err := r.held(ctx, w)

	return err
}

// held asks the wait's probe, or without one its check on an observation, at once and then every interval of its kind until it holds, it reports that waiting won't help, or the deadline passes, and is the model the check held on, nil for a probe. The deadline bounds each ask too: one it cuts short reports only when no whole one did, and one it cut short of an answer reports that none finished. A remedy runs when the report stayed the same for the stall period, and again after each further one until it fixes something. The wait then fails when the report stays the same for the remedy's Settle, or without one for the stall period again. What the wait's OnFailure says follows the last report at each of these ends.
func (r *Run) held(ctx context.Context, w plan.Wait) (*model.Cluster, error) {
	waitCtx, cancel := context.WithTimeout(ctx, w.Deadline)
	defer cancel()

	began := time.Now()

	var (
		last     *model.Cluster
		report   error
		printed  string
		since    = time.Now() // when the report changed last or the remedy returned, only the latter once it fixed something
		remedied bool         // the remedy fixed something
		changed  bool         // the report changed after the remedy fixed something
	)

	reports := r.observations(waitCtx, w.Check, w.Deadline)
	if w.Probe != nil {
		reports = probes(waitCtx, w.Probe, r.action(waitCtx, "wait", w.Name), w.Deadline)
	}

	for c, err := range reports {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}

		if c != nil {
			last = c
		}

		report = err

		switch {
		case report == nil:
			r.event(Event{Kind: "wait", Name: w.Name, Status: "done"}.lasting(time.Since(began)))

			return c, nil
		case errors.Is(report, model.ErrWontRecover):
			r.event(Event{Kind: "wait", Name: w.Name, Status: "failed", Message: report.Error()}.lasting(time.Since(began)))

			return nil, withWayOn(w, fmt.Errorf("wait %s: %w", w.Name, report), report)
		case report.Error() != printed:
			printed = report.Error()
			r.event(Event{Kind: "wait", Name: w.Name, Status: "waiting", Message: printed})

			if remedied {
				changed = true
			} else {
				since = time.Now()
			}
		}

		if w.Remedy == nil || changed {
			continue
		}

		allowed := w.Stall
		if remedied {
			allowed = cmp.Or(w.Remedy.Settle, w.Stall)
		}

		if time.Since(since) < allowed {
			continue
		}

		if remedied {
			r.diagnosed(ctx, w.Name, fmt.Sprintf("remedy %s changed nothing within %s", w.Remedy.Name, allowed), last)

			return nil, withWayOn(w, fmt.Errorf("wait %s: %w, the last report: %w", w.Name, ErrStalled, report), report)
		}

		remedied, err = r.remedy(waitCtx, w, c)
		if err != nil {
			return nil, err
		}

		since = time.Now()
	}

	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	r.diagnosed(ctx, w.Name, "not within "+w.Deadline.String(), last)

	return nil, withWayOn(w, fmt.Errorf("wait %s: %w, the last report: %w", w.Name, ErrTimeout, report), report)
}

// withWayOn is err, which w ended with, and what w's OnFailure says after its last report.
func withWayOn(w plan.Wait, err, report error) error {
	if w.OnFailure == nil {
		return err
	}

	text := w.OnFailure(report)
	if text == "" {
		return err
	}

	return fmt.Errorf("%w. %s", err, text)
}

// observations polls check on a fresh observation every interval. An observation that ctx cut short of a model reports that none finished within deadline.
func (r *Run) observations(ctx context.Context, check model.Check, deadline time.Duration) iter.Seq2[*model.Cluster, error] {
	return poll(ctx, interval, func(ctx context.Context) (*model.Cluster, error) {
		c, err := r.observeListed(ctx)

		switch {
		case err == nil:
			return c, check(c)
		case ctx.Err() != nil:
			return nil, fmt.Errorf("no observation finished within %s", deadline)
		default:
			return nil, err
		}
	})
}

// probes polls probe with a every probeInterval, yielding no model. A probe that ctx cut short reports that none finished within deadline, even one that is nil, since a dial cut short fails as one to a member that is off does.
func probes(ctx context.Context, probe plan.Probe, a *plan.Action, deadline time.Duration) iter.Seq2[*model.Cluster, error] {
	return poll(ctx, probeInterval, func(ctx context.Context) (*model.Cluster, error) {
		err := probe(ctx, a)
		if ctx.Err() != nil {
			return nil, fmt.Errorf("no probe finished within %s", deadline)
		}

		return nil, err
	})
}

// poll asks within ctx at once and then at each tick of every until ctx is done, yielding each answer. An ask that ctx cut short is yielded only when no whole one came before.
func poll(ctx context.Context, every time.Duration, ask func(context.Context) (*model.Cluster, error)) iter.Seq2[*model.Cluster, error] {
	return func(yield func(*model.Cluster, error) bool) {
		ticker := time.NewTicker(every)
		defer ticker.Stop()

		whole := false

		for {
			c, err := ask(ctx)
			cut := ctx.Err() != nil

			if cut && whole {
				return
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

// remedy runs the wait's remedy once on c, the model of the last ask, and reports whether it fixed something. An error the cluster answered fails the wait, and any other goes to the log for the report to decide.
func (r *Run) remedy(ctx context.Context, w plan.Wait, c *model.Cluster) (bool, error) {
	r.event(Event{Kind: "wait", Name: w.Name, Message: "remedy " + w.Remedy.Name})

	fixed, err := w.Remedy.Do(ctx, r.action(ctx, "wait", w.Name), c)

	switch {
	case plan.IsFinal(err):
		r.event(Event{Kind: "wait", Name: w.Name, Status: "failed", Message: fmt.Sprintf("remedy %s: %v", w.Remedy.Name, err)})

		return false, fmt.Errorf("wait %s: remedy %s: %w", w.Name, w.Remedy.Name, err)
	case err != nil:
		r.Log(fmt.Sprintf("wait %s: remedy %s: %v", w.Name, w.Remedy.Name, err))
	case !fixed:
		r.event(Event{Kind: "wait", Name: w.Name, Message: fmt.Sprintf("remedy %s found nothing to fix", w.Remedy.Name)})
	}

	return fixed, nil
}

// diagnosed prints why a wait failed, the diagnosis of the last model, or without one of the run's earlier model, else of the core the target knows, and the log's path.
func (r *Run) diagnosed(ctx context.Context, name, why string, last *model.Cluster) {
	r.event(Event{Kind: "wait", Name: name, Status: "failed", Message: why})

	if last == nil {
		last = cmp.Or(r.target.Earlier, r.target.Known())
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

	return append(lines, fromMachine(ctx, r.machine(node))...)
}

// fromMachine is the node's journals through its agent when it answers, then the last readable lines of its console log.
func fromMachine(ctx context.Context, m Machine) []string {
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
			lines = append(lines, indent(textLines(agent(ctx, m, "journalctl", "-b", "-u", unit, "-n", journalEntries, "-o", "cat")))...)
		}
	}

	console, err := m.ConsoleLog()
	if err != nil {
		console = err.Error()
	}

	lines = append(lines, "console:")

	return append(lines, indent(lastLines(substrate.ReadableLines(console), consoleLines))...)
}

// agent runs argv through the machine's agent. An error is the output.
func agent(ctx context.Context, m Machine, argv ...string) string {
	out, err := m.Exec(ctx, argv...)
	if err != nil {
		return err.Error()
	}

	return out
}

// lastLines are the last n of lines.
func lastLines(lines []string, n int) []string {
	return lines[max(0, len(lines)-n):]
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
