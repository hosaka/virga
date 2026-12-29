// Package runtime carries out a run of Virga. A run is the work of one command
// or of one test: it makes the target of a cluster, reads the cluster, carries
// out the plan of an operation, and saves a record of the operation.
//
// Most of this package is what Virga itself calls, from its command line and
// from its test harness. A module author meets only a few of its names, and
// only in a test.
//
// # What a module author uses
//
// A scenario is a Go test in the virga/ directory of your repository. It runs
// on an environment, which is a virtual cluster that Virga builds for tests. A
// scenario uses this package for two things:
//
//   - [ForEnv] returns the target of an environment. A target is one cluster as
//     a module reaches it. A test sends requests to the nodes through it, for
//     example with Incus of [module.Target].
//   - [OpenRecords] opens the records of the operations that ran on this
//     machine. An operation is a command that changes a cluster, such as virga
//     cluster join, and a record is what Virga saves of it. [Records.List] and
//     [Records.Get] return a [Record]. [Records.Model] returns the state of the
//     cluster at the start of an operation, and [Records.Log] returns an
//     [Outcome] for each part of an operation that ended.
//
// A Record has a [Status] and a [Holder]. Read [ForEnv] first, and then
// [Records].
//
// # What Virga calls
//
// Every other name is for Virga's own packages. The names are in these groups:
//
//   - A run. [Start] makes a [Run] from [Options]. The run has a directory with
//     a log, it prints an [Event] for each thing that it does, and it works on
//     one target. [ForRemote] and [ForTopology] make the target of a real
//     cluster, which is a cluster behind a remote of the Incus client.
//   - An operation. [Run.Operate] carries out a [Request]. It observes first,
//     which means that it reads the cluster and builds the model. The model is
//     the state of the cluster at one moment, and a check is a function that
//     judges a model. Then Operate makes the plan, which is what the operation
//     will do, and carries the plan out. A plan has gates, steps, waits and
//     postconditions. A gate is a check that must hold before the first step,
//     and a step is one change. A wait is a check that must hold within a
//     deadline, and a postcondition is a check that says that the operation
//     worked. A [Carrier] is a [Command] or a person ([ByHand]) that carries
//     out an operation in place of the plan. [Run.Wait] and [Run.Diagnose] are
//     the parts of Operate that other code calls too.
//   - An environment. [Run.Ensure] brings an environment to a layer, which is
//     the saved state of the whole environment at one point of its build. A
//     layer has a key, which is a hash of everything that the layer is built
//     from. A snapshot of a layer is current while its key is the key that this
//     binary gives the layer, and it is stale after that. [Run.StartEnv] and
//     [Run.StopEnv] start and stop the machines. [LayerStates],
//     [Run.RestoreLayer], [Run.SnapshotLayer], [Run.DeleteLayer] and
//     [Run.PruneLayers] list, restore, take and delete layers.
//   - The Incus client. [ClientConfig] and [ClientEnv] give another program,
//     such as incus or tofu, a way to the cluster of a target.
//   - The repository. [Repository], [Staged] and [CheckSeam] are about the
//     staged copy, which is the copy of your repository that Virga builds and
//     runs tofu on. The seam manifest describes that copy. It is a part of the
//     setup, which is the [hosaka.cc/virga.Setup] value in the main.go of the
//     virga/ directory.
//   - Signals. [Interruptible] and [Interrupts] end a piece of work when the
//     process gets a signal such as SIGINT.
//
// # Errors
//
// Test for these errors with errors.Is. An error that wraps [ErrRefused] says
// that Virga refused to do something before it changed anything. [ErrTimeout]
// and [ErrStalled] are the errors of a wait that failed. [ErrNoRecord] and
// [ErrRunning] come from [Records].
package runtime

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/seam"
)

// StateDir returns the directory in which Virga keeps its state on this
// machine: the directories of the runs, the records of the operations, and the
// documents that the modules keep about real clusters. It is
// $XDG_STATE_HOME/virga, or ~/.local/state/virga when XDG_STATE_HOME is not
// set.
func StateDir() string {
	state := os.Getenv("XDG_STATE_HOME")
	if state == "" {
		home, _ := os.UserHomeDir()
		state = filepath.Join(home, ".local", "state")
	}

	return filepath.Join(state, "virga")
}

// Machine is the virtual machine of one node of an environment, as far as a
// diagnosis reads it. When a wait runs out of time and a node answers no
// module, Virga reads what the machine of the node says. [substrate.Machine]
// implements this interface.
type Machine interface {
	// AgentReady reports whether the Incus agent in the machine answers.
	AgentReady() (bool, error)

	// ConsoleLog returns the text of the console log of the machine.
	ConsoleLog() (string, error)

	// Exec runs the command argv in the machine through the Incus agent and
	// returns what the command printed.
	Exec(ctx context.Context, argv ...string) (string, error)
}

// Options are what [Start] makes a run from. The zero Options make a run that
// prints nothing, has no target and no module, and keeps its directory under
// [StateDir].
type Options struct {
	// StateDir is the directory of Virga's state. The run makes its own
	// directory under it, and it reads and writes the records of operations
	// there. If it is "", the run uses the result of StateDir.
	StateDir string

	// Out is where the run prints its events. If it is nil, the run prints
	// nothing. The log of the run has every event in both cases.
	Out io.Writer

	// JSON makes the run print each event as one line of JSON, which is an
	// Event. Without it the run prints text for a person.
	JSON bool

	// Color makes the run print its text in color, for a terminal. It does
	// nothing when JSON is true.
	Color bool

	// Target is the cluster that the run works on. If it is nil, the run
	// has no target until Run.SetTarget or Run.Ensure gives it one.
	Target *module.Target

	// Modules are the modules of the run. The run observes with them, and
	// it carries out their operations. Start returns an error when
	// module.Order refuses them.
	Modules []module.Module

	// Machine returns the virtual machine of a node of an environment, for
	// the diagnosis. It is nil for a real cluster. Start uses it only when
	// Target is set.
	Machine func(node string) Machine

	// Dir is the virga/ directory of the repository. The relative path of
	// an external command that carries out an operation starts there, and
	// Virga finds the repository from it when it makes the staged copy. If
	// it is "", the working directory takes its place.
	Dir string

	// Seam is the seam manifest of the setup, which describes the staged
	// copy of the repository. It is nil for a setup without one, and then
	// no step can ask for a staged copy.
	Seam *seam.Manifest

	// Facts are the facts of the environment, such as the addresses of its
	// nodes, as FactsOf returns them. Virga writes the inputs of your
	// OpenTofu code from them. Leave Address empty, because the run finds
	// it for each staged copy. Facts is nil for a real cluster.
	Facts *seam.Facts

	// Bound names the external command that carries out an operation in
	// place of the plan of the operation, for each operation that has such
	// a command. The run uses it wherever it starts an operation itself: in
	// the build of a layer, and when it powers the cluster of an
	// environment off and on. Run.Operate doesn't read it, because the
	// Request names its own carrier with By. The file of each command is
	// also a part of the key of the layer that its operation builds.
	Bound map[op.Definition]Command
}

// Run is the work of one invocation of a command, or of one test. It has an id
// and a directory of its own, and it works on one target.
//
// A run prints its events to the Out of its [Options]. It also writes the file
// log in its directory, which has each event, each line of [Run.Log], and each
// HTTP request that went through [Run.Transport], all with their times.
//
// [Start] makes a run. Call [Run.Close] when the work is over.
type Run struct {
	// ID is the id of the run. It is the time of the start in UTC and 8
	// random hexadecimal digits, as in "20261219-101530-1a2b3c4d". The
	// first record of an operation that the run creates gets the same id.
	ID string

	// Dir is the directory of the run, which is runs/<ID> under the
	// directory of Virga's state. It has the log of the run, and the staged
	// copy when a step asks for one.
	Dir string

	out     io.Writer
	json    bool
	style   style
	target  *module.Target
	modules []module.Module // in module order
	machine func(node string) Machine
	cluster string // the identity of the run's first whole observation, which Keep saves under
	records *Records
	named   bool // a record has the run's id, so the record of a later operation needs its own

	commandDir string                    // Options.Dir
	bound      map[op.Definition]Command // Options.Bound

	manifest  *seam.Manifest
	facts     func() seam.Facts // the environment's as they are now, nil for a real cluster
	placement []seam.Edit       // what each staging edits in the placement file
	building  *layer.Manifest   // the layer that is being built, nil outside a build
	running   op.Definition     // the operation Operate is carrying out, nil outside it

	mu      sync.Mutex
	log     *os.File
	section string // the title of the plan's section that is printed or carried out, "" outside one
	shown   bool   // a line was shown, so an empty line divides it from what comes next
	left    bool   // the last line shown was in a section that has ended
}

// Event is one line that a run prints. When JSON is set in the [Options], the
// run prints each event as one line of JSON with these fields. Otherwise it
// prints text for a person. Most events have the form "<kind> <name>: <status>,
// <message>", without the parts that are empty. If a step or a wait took 10
// seconds or more, the line also says how long.
type Event struct {
	// Time is when the run printed the event, in UTC.
	Time time.Time `json:"time"`

	// Section is the title of the section of the plan that the event
	// belongs to. It is "" for an event outside a section.
	Section string `json:"section,omitempty"`

	// Kind says what the event is about. The kinds of this package are
	// "plan", "summary", "caution", "gate", "note", "step", "wait", "post",
	// "command", "by hand", "runbook", "operation", "diagnosis", "log",
	// "env" and "layer". A caller of Run.Lines or Run.Say gives a kind of
	// its own, such as "install", "fault" or "probe".
	Kind string `json:"kind"`

	// Name is the name of the thing that the event is about, such as a
	// step, a wait, a gate, a layer or an environment. It is "" when the
	// kind needs no name.
	Name string `json:"name,omitempty"`

	// Status says how that thing stands. The statuses of this package are
	// "ok", "refused", "not judged", "to do", "done already", "to check",
	// "waiting", "running", "done", "failed", "stopped", "already stopped",
	// "no poweroff", "left down", "started", "restored", "stale",
	// "building", "built", "taken" and "deleted". It is "" for an event
	// that is only a message.
	Status string `json:"status,omitempty"`

	// Message is free text on one line. The run puts ", " in the place of
	// each line break.
	Message string `json:"message,omitempty"`

	// Items are the things that a note is about, such as the names of
	// instances. Only an event of the kind "note" has them.
	Items []string `json:"items,omitempty"`

	// Seconds is how long a step or a wait took, in seconds, rounded to the
	// millisecond. Only an event that says how a step or a wait ended has
	// it.
	Seconds float64 `json:"seconds,omitempty"`

	took time.Duration
}

// line is the event as the log has it.
func (e Event) line() string {
	return style{}.line(e)
}

// lasting is e of an entry that took d.
func (e Event) lasting(d time.Duration) Event {
	e.took, e.Seconds = d, d.Round(time.Millisecond).Seconds()

	return e
}

func nonEmpty(parts ...string) []string {
	return slices.DeleteFunc(parts, func(part string) bool { return part == "" })
}

// RunDir returns the directory of the run id under stateDir, which is the
// directory of Virga's state. If stateDir is "", RunDir uses [StateDir]. The
// log of the run is the file log in that directory.
//
// RunDir only builds the path. It doesn't make sure that such a run exists.
func RunDir(stateDir, id string) string {
	return filepath.Join(cmp.Or(stateDir, StateDir()), "runs", id)
}

// Start makes a run from o. It makes the directory of the run and opens the log
// in it. If o has a Target, Start gives it to the run as [Run.SetTarget] does.
// Call [Run.Close] when the work is over.
//
// Start returns an error when [module.Order] refuses the modules of o, and when
// it can't make the directory or the log.
func Start(o Options) (*Run, error) {
	modules, err := module.Order(o.Modules)
	if err != nil {
		return nil, err
	}

	id, err := newID()
	if err != nil {
		return nil, err
	}

	dir := RunDir(o.StateDir, id)

	err = os.MkdirAll(dir, 0o700)
	if err != nil {
		return nil, fmt.Errorf("the run's directory: %w", err)
	}

	log, err := os.OpenFile(filepath.Join(dir, "log"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("the run's log: %w", err)
	}

	r := &Run{
		ID:      id,
		Dir:     dir,
		out:     cmp.Or[io.Writer](o.Out, io.Discard),
		json:    o.JSON,
		style:   style{colored: o.Color && !o.JSON},
		modules: modules,
		records: OpenRecords(o.StateDir),
		log:     log,

		commandDir: o.Dir,
		bound:      o.Bound,
		manifest:   o.Seam,
	}

	if o.Facts != nil {
		facts := *o.Facts
		r.facts = func() seam.Facts { return facts }
	}

	if o.Target != nil {
		r.SetTarget(o.Target, o.Machine)
	}

	return r, nil
}

// newID is a new id of a run or a record, the time and 8 random hex digits.
func newID() (string, error) {
	random := make([]byte, 4)

	_, err := rand.Read(random)
	if err != nil {
		return "", err
	}

	return time.Now().UTC().Format("20060102-150405") + "-" + hex.EncodeToString(random), nil
}

// recordID is the id of a record the run creates: the run's own for the first, a new one for each after it.
func (r *Run) recordID() (string, error) {
	if r.named {
		return newID()
	}

	r.named = true

	return r.ID, nil
}

// SetTarget gives the run the target t to work on. Call it once, for a run that
// started without a Target in its [Options], and before the first observation.
// It panics when the run has a target already.
//
// machine returns the virtual machine of a node of an environment, for the
// diagnosis. Give nil for a real cluster.
//
// SetTarget sets the Wrap of t to [Run.Transport], so the log of the run has
// each request that goes through t.
func (r *Run) SetTarget(t *module.Target, machine func(node string) Machine) {
	if r.target != nil {
		panic("runtime: SetTarget on a run that has a target already")
	}

	r.target, r.machine = t, machine
	r.target.Wrap = r.Transport
}

// setEnv gives a run that started without a target the environment e, its facts read from e at each staging, since a reinstall changes e's release.
func (r *Run) setEnv(e *env.Env) {
	r.facts = func() seam.Facts { return FactsOf(e) }
	r.SetTarget(ForEnv(e), func(node string) Machine { return e.Machine(node) })
}

// Target returns the target of the run. It is nil until the run has one, from
// its [Options], from [Run.SetTarget] or from [Run.Ensure].
func (r *Run) Target() *module.Target {
	return r.target
}

// Records returns the records of the operations of this machine, as
// [OpenRecords] does for the StateDir of the run's [Options]. [Run.Operate]
// writes its records there.
func (r *Run) Records() *Records {
	return r.records
}

// Close closes the log of the run. Call it once, when the work of the run is
// over.
func (r *Run) Close() error {
	return r.log.Close()
}

// Observe reads the cluster of the run's target and returns its model, as
// [module.Observe] does with the modules of the run. It changes nothing on the
// cluster. The run must have a target.
//
// If the observation worked, Observe keeps the model as the Earlier of the
// target, for a later observation that can't read the list of the members. It
// doesn't keep a model that took its own nodes from Earlier. The first
// observation that worked also sets the identity of the cluster for the run.
// The steps of the run keep the documents of the modules under that identity.
func (r *Run) Observe(ctx context.Context) (*model.Cluster, error) {
	c, err := module.Observe(ctx, r.target, r.modules)
	if err != nil || ctx.Err() != nil {
		return c, err
	}

	// One FromEarlier leaves Earlier, which names the cluster.
	if !r.target.FromEarlier(c) {
		r.target.Earlier = c
	}

	if r.cluster == "" {
		r.cluster = r.target.Identity(c)
	}

	return c, nil
}

// observeListed is Observe, which fails where the cluster gave no list of its members. An operation's first observation is Observe itself, so its gates judge such a model. The reason goes to the log and not into the error, since a wait's remedy runs once its report stays the same.
func (r *Run) observeListed(ctx context.Context) (*model.Cluster, error) {
	c, err := r.Observe(ctx)
	if err != nil || c.MembersUnread == "" {
		return c, err
	}

	r.Log(fmt.Sprintf("%v: %s", model.ErrMembersUnread, c.MembersUnread))

	return nil, model.ErrMembersUnread
}

// action is what a Do works with, its lines printed as events of kind and name.
func (r *Run) action(ctx context.Context, kind, name string) *plan.Action {
	return &plan.Action{
		Target: r.target,
		Say:    func(text string) { r.event(Event{Kind: kind, Name: name, Message: text}) },
		Keep:   func(owner string, doc any) error { return r.keep(ctx, owner, doc) },

		Workspace: r.workspace,
		Kept:      r.kept,
		Log:       r.Log,
	}
}

// keep replaces what the module owner keeps about the run's cluster with doc, and a nil doc, typed or not, removes it. Every error is final, since no observation undoes a document that wasn't saved.
func (r *Run) keep(ctx context.Context, owner string, doc any) error {
	if r.target.Keeper == nil {
		return plan.Final(fmt.Errorf("module %s can't keep its document, %s keeps nothing", owner, r.target.Name))
	}

	data, err := document(doc)
	if err != nil {
		return plan.Final(fmt.Errorf("the document of module %s: %w", owner, err))
	}

	err = r.target.Keeper.Save(ctx, r.cluster, owner, data)
	if err != nil {
		return plan.Final(fmt.Errorf("keeping the document of module %s: %w", owner, err))
	}

	return nil
}

// kept is what the module owner keeps about the run's cluster now, nil when it keeps nothing. Its error is final, as keep's is.
func (r *Run) kept(ctx context.Context, owner string) (json.RawMessage, error) {
	if r.target.Keeper == nil {
		return nil, nil
	}

	docs, err := r.target.Keeper.Load(ctx, r.cluster)
	if err != nil {
		return nil, plan.Final(fmt.Errorf("reading the document of module %s: %w", owner, err))
	}

	return docs[owner], nil
}

// document is doc as JSON, nil for an untyped nil and for a nil pointer, slice or map.
func document(doc any) (json.RawMessage, error) {
	if doc == nil || isNil(reflect.ValueOf(doc)) {
		return nil, nil
	}

	return json.Marshal(doc)
}

// isNil reports whether v is a nil pointer, slice or map.
func isNil(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Map:
		return v.IsNil()
	default:
		return false
	}
}

// Lines returns a writer that makes an event of each line that it gets. The
// event has the kind kind and the line as its message. The run prints and logs
// a line when the writer gets the newline at its end, so the run never prints
// text without a last newline.
func (r *Run) Lines(kind string) io.Writer {
	return &lineWriter{line: func(text string) { r.event(Event{Kind: kind, Message: text}) }}
}

// Say prints text and writes it to the log of the run. As text for a person,
// the line is text alone, without the kind. As JSON, it is an event of the kind
// kind with text as its message. Say puts ", " in the place of each line break
// in text.
func (r *Run) Say(kind, text string) {
	text = oneLine(text)
	r.print(Event{Kind: kind, Message: text}, text, text)
}

// lineWriter calls line with each line written to it, without its newline.
type lineWriter struct {
	line func(text string)

	mu      sync.Mutex
	partial []byte
}

// Write calls line with each line p completes.
func (l *lineWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()

	l.partial = append(l.partial, p...)

	for {
		line, rest, found := bytes.Cut(l.partial, []byte("\n"))
		if !found {
			return len(p), nil
		}

		l.line(string(line))
		l.partial = rest
	}
}

// event prints e and logs it.
func (r *Run) event(e Event) {
	e.Message = oneLine(e.Message)
	r.print(e, r.style.line(e), e.line())
}

// unshown logs e and prints it as JSON alone, for one that the text folds into another line.
func (r *Run) unshown(e Event) {
	r.print(e, "", e.line())
}

// oneLine is s with its line breaks as commas, so an event stays one line.
func oneLine(s string) string {
	return strings.ReplaceAll(s, "\n", ", ")
}

// timed says once that the entry of kind and name is still running when it is slow. stop ends that and is how long the entry ran.
func (r *Run) timed(kind, name string) (stop func() time.Duration) {
	began, said := time.Now(), make(chan struct{})

	timer := time.AfterFunc(slow, func() {
		defer close(said)

		r.event(Event{Kind: kind, Name: name, Status: "running"})
	})

	return func() time.Duration {
		// The line of a timer that fired comes before that of the entry's end.
		if !timer.Stop() {
			<-said
		}

		return time.Since(began)
	}
}

// print prints e, as the text shown or as JSON, and logs the line logged with its time.
func (r *Run) print(e Event, shown, logged string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	e.Time, e.Section = time.Now().UTC(), r.section

	if r.json {
		_ = json.NewEncoder(r.out).Encode(e)
	} else {
		r.show(shown)
	}

	r.writeLog(e.Time, logged)
}

// show writes text, indented in a section and after an empty line when the one before it has ended, r.mu held.
func (r *Run) show(text string) {
	if text == "" {
		return
	}

	if r.left {
		_, _ = fmt.Fprintln(r.out)
	}

	if r.section != "" {
		text = indented(text, margin)
	}

	_, _ = fmt.Fprintln(r.out, text)
	r.shown, r.left = true, false
}

// textOnly shows text, which neither the log nor JSON has, after an empty line when apart is set.
func (r *Run) textOnly(text string, apart bool) {
	if r.json {
		return
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	r.left = r.left || apart && r.shown
	r.show(text)
}

// enter starts the section title, the one at of total, whose lines are indented until leave or the next enter.
func (r *Run) enter(title string, at, total int) {
	r.leave()
	r.textOnly(r.style.heading(title, at, total), true)

	r.mu.Lock()
	defer r.mu.Unlock()

	r.section = title
}

// leave ends the section.
func (r *Run) leave() {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.left = r.left || r.section != ""
	r.section = ""
}

// Say prints text to w as [Run.Say] does, for a command that starts no run. If
// asJSON is true, it prints an [Event] as one line of JSON. It writes to no
// log.
func Say(w io.Writer, asJSON bool, kind, text string) {
	text = oneLine(text)
	write(w, asJSON, Event{Time: time.Now().UTC(), Kind: kind, Message: text}, text)
}

// write prints e as JSON, or else text.
func write(w io.Writer, asJSON bool, e Event, text string) {
	if asJSON {
		_ = json.NewEncoder(w).Encode(e)

		return
	}

	_, _ = fmt.Fprintln(w, text)
}

// Log writes lines to the log of the run and prints nothing. Every line gets
// the same time in front of it. A line break inside one of lines starts a new
// line of the log.
func (r *Run) Log(lines ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.writeLog(time.Now().UTC(), strings.Join(lines, "\n"))
}

// writeLog writes each line of text after the time, r.mu held.
func (r *Run) writeLog(t time.Time, text string) {
	stamp := t.Format(time.RFC3339)

	for line := range strings.Lines(text) {
		_, _ = fmt.Fprintf(r.log, "%s %s\n", stamp, strings.TrimSuffix(line, "\n"))
	}
}

// Transport returns a transport that sends each request through next and writes
// one line about it to the log of the run. The line has the method, the URL,
// the status or the error, and how long the request took. It never has a body.
//
// An error of a request can quote a part of the answer, and an answer can have
// a secret in it. So Transport gives such an error a fixed text, also when the
// error comes from a read of the answer's body. errors.Is and errors.As still
// find the first error behind the text. Transport leaves an error of the
// network, of TLS or of a context as it is, because those quote no answer. It
// also removes a Location header that is not a URL from an answer, because an
// http.Client quotes that header in its error.
//
// [Run.SetTarget] puts Transport into the Wrap of the target, so the log has
// each request to the cluster.
func (r *Run) Transport(next http.RoundTripper) http.RoundTripper {
	return logged{next: next, r: r}
}

// logged is a transport that logs each request's method, URL, status or error, and duration, and never a body.
type logged struct {
	next http.RoundTripper
	r    *Run
}

// RoundTrip sends the request and logs it.
func (l logged) RoundTrip(req *http.Request) (*http.Response, error) {
	var connected atomic.Bool

	ctx := req.Context()
	trace := &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }}

	begin := time.Now()
	resp, err := l.next.RoundTrip(req.WithContext(httptrace.WithClientTrace(ctx, trace)))
	took := time.Since(begin).Round(time.Millisecond)

	// Without a connection there was no answer to quote.
	if connected.Load() {
		err = unquote(ctx, err)
	}

	outcome := fmt.Sprint(err)

	switch {
	case err == nil:
		outcome = strconv.Itoa(resp.StatusCode)

		unquoteAnswer(ctx, resp)
	case isCanceled(err) && pastDeadline(ctx):
		outcome += " (timeout)"
	}

	l.r.Log(fmt.Sprintf("%s %s %s %s", req.Method, req.URL, outcome, took))

	return resp, err
}

// pastDeadline reports whether ctx has a deadline that passed.
func pastDeadline(ctx context.Context) bool {
	deadline, ok := ctx.Deadline()

	return ok && !time.Now().Before(deadline)
}
