package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"testing"

	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/runtime"
)

// command is the binding of Command.
type command struct {
	path string
}

func (command) binding() {}

// byHand is the binding of ByHand.
type byHand struct{}

func (byHand) binding() {}

// Command returns the [Binding] that leaves an operation to the external
// command at path. Virga runs the command in place of the gates and the steps
// of the operation's plan. When the command ends with success, Virga waits for
// the postconditions of the plan, which are the checks that say that the
// operation worked. A plan without a postcondition fails the operation, because
// Virga then has nothing to judge the result with.
//
// A relative path is from the working directory of the test, which go test sets
// to the directory of the test's package. A name without a slash is a file in
// that directory, and not a program on PATH.
//
// Virga gives the command these inputs:
//
//   - Standard input has the arguments of the intent as one line of JSON, an
//     object with the names of the arguments as its keys.
//   - INCUS_CONF names a directory with a configuration of the Incus client.
//     Its default remote is the cluster, so the incus command reaches the
//     cluster without the name of a remote. Virga removes the directory when
//     the command ends.
//   - VIRGA_OPERATION is the name of the operation with its module, such as
//     cluster.remove.
//   - VIRGA_TARGET is virtual, because a scenario runs on an environment.
//
// The exit code of the command says how the operation ended:
//
//   - 0 means that the command did the work.
//   - 2 means that the command refused and changed nothing. The last line of
//     its standard error that isn't blank is the reason. [Cluster.Refused]
//     expects this result.
//   - Any other code means that the command failed.
//
// If a line of the standard output is a JSON object with a string "message",
// Virga prints the message. Every other line of the output goes to the log of
// the run. If the test is interrupted, Virga sends SIGTERM to the command and
// to the processes that it started, and kills them after 10 seconds.
//
// Before the command starts, Virga still runs the steps of the plan that only
// keep a fact, which have Keeps in their [plan.Step]. It evaluates no gate of
// the plan, because the command refuses on its own.
func Command(path string) Binding {
	return command{path: path}
}

// ByHand is the [Binding] that leaves an operation to a person. When the
// scenario gets to the operation, Virga prints the plan as a runbook: the gates
// to check first, the steps and the waits in order, and the postconditions.
// Then the test waits. The person does the steps on the cluster, for example in
// virga env shell, and runs virga env continue with the name of the
// environment. After that, Virga waits for the postconditions of the plan.
//
// The wait for the person has no time limit of its own. It ends when the
// context of the test ends.
var ByHand Binding = byHand{}

// carrierOf is who carries an operation bound to b out on e, nil for none. A command's relative path is from the working directory, which go test sets to the test's package.
func carrierOf(b Binding, e *env.Env) (runtime.Carrier, error) {
	switch b := b.(type) {
	case command:
		dir, err := os.Getwd()
		if err != nil {
			return nil, fmt.Errorf("the directory of the command %s: %w", b.path, err)
		}

		return runtime.Command{Path: b.path, Dir: dir}, nil
	case byHand:
		return runtime.ByHand{Env: e}, nil
	default:
		return nil, nil
	}
}

// Do runs the operation of the intent i and fails the test unless the operation
// is done. An intent is an operation with its arguments, and With of the
// operation makes one:
//
//	c.Do(t, cluster.Join.With(cluster.JoinArgs{Node: "node-1"}))
//
// Do runs the whole operation: it observes the cluster, builds the plan, makes
// sure that the gates hold, carries out the steps and the waits, and waits for
// the postconditions. If the [Bindings] of the scenario bind the operation, the
// command or the person carries it out, and Virga waits for the postconditions.
//
// Do fails the test when the operation is refused, when it fails, and when no
// module of the setup owns it.
func (c *Cluster) Do(t testing.TB, i op.Intent) {
	t.Helper()

	restore := c.out.to(t)
	defer restore()

	err := c.operate(t, c.request(t, i))
	if err != nil {
		c.fail(t, err)
	}
}

// Refused runs the operation of the intent i and expects a refusal. A refusal
// means that the operation stopped before it changed anything, for example
// because a gate of its plan doesn't hold.
//
// Refused returns the refusal, so that the scenario can read the reason in its
// text. The error wraps [runtime.ErrRefused]. Refused fails the test when the
// operation is done, and when it fails in another way than a refusal.
func (c *Cluster) Refused(t testing.TB, i op.Intent) error {
	t.Helper()

	restore := c.out.to(t)
	defer restore()

	q := c.request(t, i)
	err := c.operate(t, q)

	switch {
	case err == nil:
		c.fail(t, fmt.Errorf("%s is done, and the test wants it refused", q.Name))
	case !errors.Is(err, runtime.ErrRefused):
		c.fail(t, fmt.Errorf("%s failed, and the test wants it refused with nothing changed: %w", q.Name, err))
	}

	return err
}

// Fails runs the operation of the intent i and expects it to fail midway, which
// is after it began and before it was done. It returns the unfinished
// operation, and [Unfinished.Resume] goes on with it.
//
// Fails fails the test when the operation is done, when it is refused, and when
// it fails before Virga saved a record of it. It also fails the test for an
// operation that a command or a person carries out, because such an operation
// has no record to resume.
func (c *Cluster) Fails(t testing.TB, i op.Intent) *Unfinished {
	t.Helper()

	restore := c.out.to(t)
	defer restore()

	q := c.request(t, i)

	by := carriedBy(q)
	if by != "" {
		c.fail(t, fmt.Errorf("c.Fails needs the record a plan's run keeps, and %s is carried out by %s, which keeps none", q.Name, by))
	}

	err := c.operate(t, q)

	switch {
	case err == nil:
		c.fail(t, fmt.Errorf("%s is done, and the test wants it to fail midway", q.Name))
	case errors.Is(err, runtime.ErrRefused):
		c.fail(t, fmt.Errorf("%s was refused, and the test wants it to fail midway: %w", q.Name, err))
	}

	rec, recErr := c.run.Records().Unfinished(c.run.Target().ID)

	switch {
	case recErr != nil:
		c.fail(t, fmt.Errorf("%s failed, and its record can't be read: %w. It failed with: %w", q.Name, recErr, err))
	case rec == nil:
		c.fail(t, fmt.Errorf("%s failed before it began, and the test wants it to fail midway: %w", q.Name, err))
	}

	return &Unfinished{ID: rec.ID, Err: err, c: c, name: q.Name}
}

// Unfinished is an operation that failed midway, as [Cluster.Fails] returns it.
// Virga saved a record of the operation, so that a later run can go on with it.
type Unfinished struct {
	// ID is the id of the operation's record. The command virga operation
	// resume takes it.
	ID string

	// Err is the error that the operation failed with.
	Err error

	c    *Cluster
	name string // "cluster.join"
}

// Resume goes on with the unfinished operation, as the command virga operation
// resume does, and fails the test unless the operation is done then.
//
// i is an intent of the same operation. Its positional arguments must have the
// values of the first run, but its flags can differ, for example to allow what
// the first run stopped at:
//
//	u := c.Fails(t, cluster.Join.With(cluster.JoinArgs{Node: "node-1"}))
//	u.Resume(t, cluster.Join.With(cluster.JoinArgs{
//		Node: "node-1",
//		Wipe: []string{"node-1:data"},
//	}))
//
// A positional argument is one that has Positional in its [op.Arg]. Resume
// fails the test when i is an intent of another operation, and when a
// positional argument differs.
func (u *Unfinished) Resume(t testing.TB, i op.Intent) {
	t.Helper()

	c := u.c

	restore := c.out.to(t)
	defer restore()

	q := c.request(t, i)
	if q.Name != u.name {
		c.fail(t, fmt.Errorf("operation %s is %s, and Resume was given an intent of %s", u.ID, u.name, q.Name))
	}

	rec, err := c.run.Records().Get(u.ID)
	if err != nil {
		c.fail(t, err)
	}

	err = samePositionals(rec.Args[len(rec.Args)-1], i)
	if err != nil {
		c.fail(t, fmt.Errorf("resuming operation %s: %w", u.ID, err))
	}

	q.Resume = u.ID

	err = c.operate(t, q)
	if err != nil {
		c.fail(t, err)
	}
}

// operate carries q out. An interrupt ends what it runs, then this process.
func (c *Cluster) operate(t testing.TB, q runtime.Request) error {
	t.Helper()

	return runtime.Interruptible(t.Context(), func(ctx context.Context) error { return c.run.Operate(ctx, q) })
}

// request is the request that carries i out through its binding, under the name of the module that owns it. It fails the test when none of the setup's modules does.
func (c *Cluster) request(t testing.TB, i op.Intent) runtime.Request {
	t.Helper()

	d := i.Definition()

	_, name, ok := op.OwnerOf(c.modules, d)
	if !ok {
		c.fail(t, fmt.Errorf("no module of the setup owns the operation %s", d.Name()))
	}

	by, err := carrierOf(c.bind[d], c.env)
	if err != nil {
		c.fail(t, err)
	}

	return runtime.Request{Name: name, Intent: i, By: by}
}

// carriedBy is the entry of who carries q's operation out in place of its plan, "" when its plan does.
func carriedBy(q runtime.Request) string {
	command := q.Intent.Definition().Command()

	switch {
	case q.By != nil:
		return q.By.Entry()
	case command != "":
		return runtime.Command{Path: command}.Entry()
	default:
		return ""
	}
}

// samePositionals refuses i when one of its positionals differs from the one of recorded, the JSON of an earlier intent of its operation.
func samePositionals(recorded json.RawMessage, i op.Intent) error {
	var was, is map[string]any

	err := json.Unmarshal(recorded, &was)
	if err != nil {
		return fmt.Errorf("the recorded arguments: %w", err)
	}

	err = json.Unmarshal(i.JSON(), &is)
	if err != nil {
		return fmt.Errorf("the intent's arguments: %w", err)
	}

	for _, arg := range i.Definition().Args() {
		if arg.Positional && !reflect.DeepEqual(was[arg.Name], is[arg.Name]) {
			return fmt.Errorf("its positional %s is %s in the intent and %s in the record, and a resume can't change it", arg.Name, jsonOf(is[arg.Name]), jsonOf(was[arg.Name]))
		}
	}

	return nil
}

// jsonOf is v as JSON, which a value decoded from JSON always has.
func jsonOf(v any) string {
	b, _ := json.Marshal(v)

	return string(b)
}
