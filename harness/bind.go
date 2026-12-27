package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"testing"

	"hosaka.cc/virga/env"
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

// Command binds an operation to an external command, SPEC 7.1.
func Command(path string) Binding {
	return command{path: path}
}

// ByHand binds an operation to a person, who carries it out and runs virga env continue.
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

// Do carries the operation out through its binding and checks its postconditions.
func (c *Cluster) Do(t testing.TB, i op.Intent) {
	t.Helper()

	restore := c.out.to(t)
	defer restore()

	err := c.operate(t, c.request(t, i))
	if err != nil {
		c.fail(t, err)
	}
}

// Refused expects the operation to be refused with nothing changed, and is its refusal.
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

// Fails expects the operation to fail midway and is the unfinished operation. It fails the test for a bound operation.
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

// Unfinished is an operation that failed midway.
type Unfinished struct {
	ID  string // its record's
	Err error  // how it failed

	c    *Cluster
	name string // "cluster.join"
}

// Resume goes on with the operation with i, an intent of the same operation whose positionals are the record's.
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
