package runtime

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"hosaka.cc/virga/internal/process"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/plan"
)

// pauseInterval is how often a test that waits on a person reads whether it may go on, and commandGrace how long a command may take to end once an interrupt told it to, before it is killed. Tests shorten both.
var (
	pauseInterval = 2 * time.Second
	commandGrace  = 10 * time.Second
)

// stderrTail is how many of its last stderr lines a command's failure gives.
const stderrTail = 20

// Carrier is who carries out an operation in place of the gates and the steps
// of its plan. This package has two: [Command], which is an external command,
// and [ByHand], which is a person. No other package can implement Carrier,
// because it has unexported methods.
//
// [Run.Operate] takes the carrier from the By of a [Request]. Virga still makes
// the plan, runs the steps of the plan that only keep a fact, and waits for the
// postconditions after the carrier ended. An operation that a carrier carries
// out has no record.
type Carrier interface {
	// Entry returns the words that name the carrier in a line of the run:
	// "command <path>" for a Command, and "by hand" for ByHand.
	Entry() string

	// event is its line with status and message.
	event(status, message string) Event

	// carry carries q's operation out on the cluster q.Observed models, p being its plan, and prints how it ended. left is what it left running that no interrupt has reached, nil for nothing.
	carry(ctx context.Context, r *Run, q Request, p *plan.Plan) (left *process.Group, err error)
}

// carrierOf is who carries q's operation out in place of its plan: q.By, else its spec's command, nil when its plan does.
func carrierOf(q Request) Carrier {
	switch {
	case q.By != nil:
		return q.By
	case q.Intent.Definition().Command() != "":
		return Command{Path: q.Intent.Definition().Command()}
	default:
		return nil
	}
}

// carried runs the steps that keep a fact, has the operation's carrier carry it out on the cluster c models, then waits for the plan's postconditions, without which it isn't done. It keeps no record.
func (o *operation) carried(ctx context.Context, c *model.Cluster) error {
	q := o.q
	q.Observed = c

	for _, e := range o.keeping() {
		err := o.step(ctx, e.Step)
		if err != nil {
			return err
		}

		// A Do may return nil after ctx ended, and no carrier starts then.
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}

	err := o.begins()
	if err != nil {
		return err
	}

	left, err := o.by.carry(ctx, o.r, q, o.p)
	if left != nil {
		stop := endLeft(ctx, *left)
		defer stop()
	}

	if err != nil {
		return err
	}

	if len(o.p.Posts()) == 0 {
		return fmt.Errorf("%s: its plan has no postcondition, so Virga checked nothing and can't tell whether it is done", q.Name)
	}

	err = o.posts(ctx)
	if err != nil {
		return err
	}

	o.r.event(Event{Kind: "operation", Name: q.Name, Status: "done"})

	return nil
}

// keeps reports whether e is a step that only keeps a fact.
func keeps(e plan.Entry) bool {
	return e.Step != nil && e.Step.Keeps
}

// keeping are the plan's steps that only keep a fact, which run before a carrier.
func (o *operation) keeping() []plan.Entry {
	return slices.DeleteFunc(slices.Clone(o.p.Entries()), func(e plan.Entry) bool { return !keeps(e) })
}

// endLeft ends left once ctx ends, until stop is called. It looks at left every second and gives it up once it is empty, since another group can take its id then.
func endLeft(ctx context.Context, left process.Group) (stop func()) {
	stopped, ended := make(chan struct{}), make(chan struct{})

	go func() {
		defer close(ended)

		tick := time.NewTicker(time.Second)
		defer tick.Stop()

		for left.Alive() {
			select {
			case <-tick.C:
				continue
			case <-ctx.Done():
			case <-stopped:
			}

			// The end of ctx stops the operation too, so both may have come.
			if ctx.Err() != nil {
				_ = left.End()
			}

			return
		}
	}()

	return func() {
		close(stopped)
		<-ended
	}
}

// Command is an external command that carries out an operation in place of the
// plan of the operation. [Run.Operate] runs it once, without arguments, and
// gives it these things:
//
//   - On stdin, one line of JSON: an object with every argument of the
//     operation under its name.
//   - INCUS_CONF and INCUS_GLOBAL_CONF, as [ClientEnv] sets them. They name an
//     Incus client configuration that Virga wrote for this call, whose default
//     remote is the cluster. Virga removes it when the command ended.
//   - VIRGA_OPERATION, which is the name of the operation, such as
//     "cluster.join".
//   - VIRGA_TARGET, which is "virtual" for an environment and "real" for a real
//     cluster.
//
// A line of stdout that is a JSON object with a string under "message" becomes
// a line of the run with that message. Every other line of stdout and every
// line of stderr goes to the log of the run.
//
// The exit code says how the command ended:
//
//   - 0: the command did its work. Virga then waits for the postconditions.
//   - 2: the command refused and changed nothing. Operate returns an error that
//     wraps [ErrRefused], with the last line of stderr that isn't blank as the
//     reason.
//   - Any other code: the command failed. The error has the last 20 lines of
//     stderr.
//
// If the context of the run ends, Virga sends SIGTERM to the command and to
// every process that the command started in its process group. If the command
// still runs 10 seconds later, Virga kills it.
//
// In the build of a layer, Virga runs the command only if its file is still the
// one that the key of the layer was made from.
type Command struct {
	// Path is the path of the executable. A relative path starts at Dir.
	// Virga never looks the name up in PATH.
	Path string

	// Dir is the directory at which a relative Path starts. If it is "",
	// the Dir of the run's Options takes its place, and the working
	// directory when that is "" too.
	Dir string
}

// Entry returns "command " and the Path of the command, which is how a line of
// the run names the command.
func (c Command) Entry() string {
	return c.event("", "").line()
}

// event is the command's line with status and message.
func (c Command) event(status, message string) Event {
	return Event{Kind: "command", Name: c.Path, Status: status, Message: message}
}

// file is where the command's executable is, a relative Path being from Dir, else from dir, else from the working directory.
func (c Command) file(dir string) string {
	name := c.Path

	from := cmp.Or(c.Dir, dir)
	if from != "" && !filepath.IsAbs(name) {
		name = filepath.Join(from, name)
	}

	// A layer's key hashes the file at the path, so a bare name is the working directory's, not one on PATH.
	if !strings.ContainsRune(name, filepath.Separator) {
		name = "." + string(filepath.Separator) + name
	}

	return name
}

// carry runs the command with a client configuration of the cluster, in a directory it removes once the command ends, and prints how the command ended. In a layer's build it runs the command only as the layer's key has it. Once ctx ends it holds interrupts until the directory is gone, so a second one doesn't leave the client key behind.
func (c Command) carry(ctx context.Context, r *Run, q Request, _ *plan.Plan) (left *process.Group, err error) {
	release := r.holdInterrupts(ctx)
	defer release()

	dir, _, err := ClientConfig(ctx, r.target, q.Observed)
	if errors.Is(err, ErrRefused) {
		r.event(c.event("refused", strings.TrimPrefix(err.Error(), ErrRefused.Error()+": ")))

		return nil, err
	}

	if err != nil {
		return nil, c.ended(ctx, r, nil, err)
	}

	defer func() {
		removed := removeClientConfig(dir, r.target)
		// A client key that is left behind makes a refusal a failure.
		if removed != nil && errors.Is(err, ErrRefused) {
			err = errors.New(strings.TrimPrefix(err.Error(), ErrRefused.Error()+": "))
		}

		err = errors.Join(err, removed)
	}()

	err = r.holdCommand(q.Intent.Definition())
	if err != nil {
		r.event(c.event("failed", err.Error()))

		return nil, err
	}

	left, stderr, err := c.run(ctx, r, q, dir)

	return left, c.ended(ctx, r, stderr, err)
}

// run runs the command with the configuration in dir and the intent's JSON on stdin, and is what it left running that no interrupt has reached, its stderr's last lines and its error. Its stdout's messages print, and every other line of its output goes to the run's log.
func (c Command) run(ctx context.Context, r *Run, q Request, dir string) (left *process.Group, stderr []string, err error) {
	target := "real"
	if r.target.Virtual {
		target = "virtual"
	}

	cmd := exec.Command(c.file(r.commandDir))
	cmd.Env = append(ClientEnv(dir), "VIRGA_OPERATION="+q.Name, "VIRGA_TARGET="+target)
	cmd.Stdin = bytes.NewReader(append(q.Intent.JSON(), '\n'))

	r.Log(fmt.Sprintf("command %s: runs with INCUS_CONF %s, VIRGA_OPERATION %s and VIRGA_TARGET %s, and %s on stdin", c.Path, dir, q.Name, target, q.Intent.JSON()))

	tail := process.NewTail(stderrTail)
	interrupted := false

	err = process.Run(ctx, cmd, process.Options{
		Stdout: func(line string) { c.stdout(r, line) },
		Stderr: func(line string) {
			r.Log(fmt.Sprintf("command %s stderr: %s", c.Path, line))
			tail.Add(line)
		},
		// An interrupt tells the command and every process it started to end.
		Interrupt: func(cmd *exec.Cmd) error {
			interrupted = true

			return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		},
		Grace: commandGrace,
	})

	// What the interrupt reached gets no second signal, at which a tofu that saves its state would quit.
	group, ok := process.Left(cmd)
	if ok && !interrupted {
		left = &group
	}

	return left, tail.Lines(), err
}

// stdout prints a line of the command's stdout that is a JSON object with a string message as that message, and logs any other.
func (c Command) stdout(r *Run, line string) {
	var progress map[string]any

	if json.Unmarshal([]byte(line), &progress) == nil {
		message, ok := progress["message"].(string)
		if ok {
			r.event(c.event("", message))

			return
		}
	}

	r.Log(fmt.Sprintf("command %s stdout: %s", c.Path, line))
}

// ended prints how the command ended and is its error: a refusal for exit code 2 with stderr's last line that isn't blank, any other failure with stderr's last lines.
func (c Command) ended(ctx context.Context, r *Run, stderr []string, err error) error {
	exit, isExit := errors.AsType[*exec.ExitError](err)

	switch {
	case err == nil:
		r.event(c.event("done", ""))

		return nil
	case ctx.Err() != nil:
		err = ctx.Err()
	case isExit && exit.ExitCode() == 2:
		reason := refusalReason(stderr)

		r.event(c.event("refused", reason))

		return refused(fmt.Sprintf("the command %s refused: %s", c.Path, reason))
	}

	if len(stderr) > 0 {
		err = fmt.Errorf("%w. Its stderr ended with: %s", err, strings.Join(stderr, "\n"))
	}

	r.event(c.event("failed", err.Error()))

	return fmt.Errorf("command %s: %w", c.Path, err)
}

// refusalReason is the last of stderr's lines that isn't blank, trimmed, or that there is none.
func refusalReason(stderr []string) string {
	for _, line := range slices.Backward(stderr) {
		reason := strings.TrimSpace(line)
		if reason != "" {
			return reason
		}
	}

	return "it gave no reason on stderr"
}

// ByHand is a person who carries out an operation on an environment, in place
// of the plan of the operation.
//
// [Run.Operate] prints the plan as a runbook: the gates to check first, the
// steps and the waits with numbers, in order, and the postconditions that Virga
// checks afterwards. Then it waits until the person runs virga env continue
// with the name of the environment. It reads every 2 seconds whether that
// happened. The wait has no time limit of its own, and it ends with the context
// of the run.
type ByHand struct {
	// Env is the environment that the person works on. A *env.Env
	// implements Pauser.
	Env Pauser
}

// Pauser is the environment as [ByHand] needs it: the place that records that a
// test waits for a person. [env.Env] implements it.
type Pauser interface {
	// Pause records that a test waits for a person. After it, virga env
	// continue works on the environment.
	Pause() error

	// Continued reports whether virga env continue ran since the last
	// Pause.
	Continued() (bool, error)

	// Unpause removes the record of Pause, whether virga env continue ran
	// or not.
	Unpause() error
}

// Entry returns "by hand", which is how a line of the run names the person.
func (b ByHand) Entry() string {
	return b.event("", "").line()
}

// event is the person's line with status and message.
func (ByHand) event(status, message string) Event {
	return Event{Kind: "by hand", Status: status, Message: message}
}

// carry prints p as a runbook and waits until a person runs virga env continue, and prints how the wait ended.
func (b ByHand) carry(ctx context.Context, r *Run, _ Request, p *plan.Plan) (*process.Group, error) {
	err := b.wait(ctx, r, p)
	if err != nil {
		r.event(b.event("failed", err.Error()))

		return nil, fmt.Errorf("by hand: %w", err)
	}

	r.event(b.event("done", ""))

	return nil, nil
}

// wait pauses, prints the runbook and waits until the person continued or ctx ends, and ends the pause either way.
func (b ByHand) wait(ctx context.Context, r *Run, p *plan.Plan) (err error) {
	err = b.Env.Pause()
	if err != nil {
		return fmt.Errorf("pausing: %w", err)
	}

	defer func() {
		unpaused := b.Env.Unpause()
		if unpaused != nil {
			err = errors.Join(err, fmt.Errorf("ending the pause: %w", unpaused))
		}
	}()

	runbook(r, p)

	name := r.target.Name
	r.Say("by hand", fmt.Sprintf("waiting for virga env continue %s. virga env shell %s opens a shell on its cluster", name, name))

	return b.continued(ctx, r)
}

// continued reads whether virga env continue ran every pauseInterval until it did or ctx ends. It prints a failed read unless it printed the same failure last.
func (b ByHand) continued(ctx context.Context, r *Run) error {
	tick := time.NewTicker(pauseInterval)
	defer tick.Stop()

	printed := ""

	for {
		continued, err := b.Env.Continued()

		switch {
		case err != nil && err.Error() != printed:
			printed = err.Error()
			r.Say("by hand", fmt.Sprintf("reading whether virga env continue ran: %s. Trying again", printed))
		case err == nil && continued:
			return nil
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

// runbook prints p as a person carries it out, lines of kind runbook: its gates to check first, its waits and the steps that keep no fact numbered in order, and its postconditions. Virga ran the others.
func runbook(r *Run, p *plan.Plan) {
	for _, g := range p.Gates() {
		r.Say("runbook", "check first: "+g.Name)
	}

	for i, e := range slices.DeleteFunc(slices.Clone(p.Entries()), keeps) {
		if e.Step != nil {
			r.Say("runbook", fmt.Sprintf("%d. %s", i+1, cmp.Or(e.Step.Say, e.Step.Name)))
		} else {
			r.Say("runbook", fmt.Sprintf("%d. wait until %s, within %s", i+1, e.Wait.Name, e.Wait.Deadline))
		}
	}

	for _, post := range p.Posts() {
		r.Say("runbook", "then Virga checks: "+post.Name)
	}
}
