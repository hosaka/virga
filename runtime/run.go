// Package runtime carries out Virga's work on a target: a run with its directory, log and printed events, waits on a check and the diagnosis of a timeout.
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

	"hosaka.cc/virga/env"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/seam"
)

// StateDir is Virga's state, $XDG_STATE_HOME or ~/.local/state, then /virga.
func StateDir() string {
	state := os.Getenv("XDG_STATE_HOME")
	if state == "" {
		home, _ := os.UserHomeDir()
		state = filepath.Join(home, ".local", "state")
	}

	return filepath.Join(state, "virga")
}

// Machine is what the diagnosis reads of a virtual node no API route reaches. *substrate.Machine satisfies it.
type Machine interface {
	AgentReady() (bool, error)
	ConsoleLog() (string, error)
	Exec(ctx context.Context, argv ...string) (string, error)
}

// Options are what a run works with.
type Options struct {
	StateDir string // "" is StateDir()
	Out      io.Writer
	JSON     bool           // events as JSON lines
	Color    bool           // events as text in color, for a terminal
	Target   *module.Target // nil until SetTarget gives the run one
	Modules  []module.Module
	Machine  func(node string) Machine // nil for a real cluster
	Dir      string                    // the adapter's directory, where a command's relative path is from, "" for the working directory
	Seam     *seam.Manifest            // the setup's, nil without one
	Facts    *seam.Facts               // the environment's, without Address, nil for a real cluster

	Bound map[op.Definition]Command // carries out these operations wherever the run starts them itself, a layer's build included
}

// Run is one invocation's work, its events printed and everything it did in its log.
type Run struct {
	ID  string // 20261219-101530-1a2b3c4d
	Dir string // <state>/virga/runs/<ID>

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

// Event is one line a run prints.
type Event struct {
	Time    time.Time `json:"time"`
	Section string    `json:"section,omitempty"` // the title of the plan's section it is in
	Kind    string    `json:"kind"`              // "plan", "summary", "caution", "gate", "note", "step", "wait", "post", "command", "by hand", "runbook", "operation", "diagnosis", "log", "env", "layer", "fault", "probe", or what Lines was given
	Name    string    `json:"name,omitempty"`
	Status  string    `json:"status,omitempty"` // "ok", "refused", "not judged", "to do", "done already", "to check", "waiting", "running", "done", "failed", "stopped", "already stopped", "no poweroff", "left down", "started", "restored", "stale", "building", "built", "taken", "deleted"
	Message string    `json:"message,omitempty"`
	Items   []string  `json:"items,omitempty"`   // what a note is about, such as instances
	Seconds float64   `json:"seconds,omitempty"` // how long an entry that ended took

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

// RunDir is the directory of run id under stateDir, "" is StateDir().
func RunDir(stateDir, id string) string {
	return filepath.Join(cmp.Or(stateDir, StateDir()), "runs", id)
}

// Start makes the run's directory, opens its log and sets the run's target through SetTarget when Options has one.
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

// SetTarget gives a run that started without a target the cluster it works on, once, before its first observation. It sets the target's Wrap to the run's Transport.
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

// Target is the run's target, nil before SetTarget.
func (r *Run) Target() *module.Target {
	return r.target
}

// Records are the operation records of the run's machine.
func (r *Run) Records() *Records {
	return r.records
}

// Close closes the run's log.
func (r *Run) Close() error {
	return r.log.Close()
}

// Observe builds the model of the run's target with its modules. A whole one that isn't FromEarlier becomes the target's Earlier, and the first names the cluster Keep saves under.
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

// Lines is a writer each of whose lines becomes an event of kind once its newline is written.
func (r *Run) Lines(kind string) io.Writer {
	return &lineWriter{line: func(text string) { r.event(Event{Kind: kind, Message: text}) }}
}

// Say prints text as it is, or in JSON an event of kind with text as its message.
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

// Say prints text to w as Run.Say does, for a command that starts no run.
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

// Log writes lines to the run's log with one time, each line of them on its own.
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

// Transport is next with each request in the run's log: its method, URL, status or error, and duration, never a body. Neither the log nor an error it returns quotes an answer.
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
