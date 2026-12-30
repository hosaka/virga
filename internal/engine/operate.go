package engine

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
)

// postDeadline is how long the postconditions may take to hold, which tests shorten.
var postDeadline = 5 * time.Minute

// ErrRefused is the error that this package wraps when it refuses to do
// something before it changed anything. Test for it with errors.Is.
//
// [Run.Operate] refuses an operation when a gate fails, when the cluster has an
// unfinished operation, and when nobody confirms a change to a real cluster.
// The functions for targets, layers and records refuse too, and the comment of
// each says when.
var ErrRefused = errors.New("refused, nothing changed")

// Request is one run of an operation, as [Run.Operate] takes it. Name and
// Intent are required.
type Request struct {
	// Name is the name of the operation after the name of its module, such
	// as "cluster.bootstrap". Virga prints it and saves it in the record.
	Name string

	// Intent is the operation with its arguments. It makes the plan.
	Intent op.Intent

	// DryRun makes Operate stop after it asked the gates and printed the
	// plan. It changes nothing and writes no record. A dry run on a cluster
	// with an unfinished operation is not refused. It notes that operation
	// in the plan.
	DryRun bool

	// Yes says that the user confirmed the change to a real cluster
	// already, so Operate doesn't ask.
	Yes bool

	// Confirm asks the user to confirm a change to a real cluster. It gets
	// the prompt and returns whether the user typed yes. If it is nil and
	// Yes is false, Operate refuses to change a real cluster. Operate never
	// asks about an environment.
	Confirm func(prompt string) (bool, error)

	// Resume is the id of the record of the unfinished operation to go on
	// with. If it is "", Operate starts a new operation.
	Resume string

	// Observed is the model to make the plan from. If it is nil, Operate
	// observes first.
	Observed *model.Cluster

	// By carries out the operation in place of the gates and the steps of
	// the plan. If it is nil, the external command of the operation's
	// definition does that when the definition has one. Otherwise Virga
	// carries out the plan itself.
	By Carrier

	// Detach makes Operate stop when it wrote the record, before the first
	// step. Operate then leaves the record without a holder and calls
	// Detach with the id of the record, so that another process can go on
	// with it as a resume. If Detach is nil, Operate carries the plan out
	// itself.
	Detach func(id string)

	// Begins is the function that Operate calls before the first change
	// that this run makes to the cluster. again is true when an earlier run
	// of the same operation changed something already, or may have. If
	// Begins returns an error, Operate doesn't make that change. Begins can
	// be nil.
	Begins func(again bool) error
}

// operation is one Operate: the request, its record, its plan and the newest model.
type operation struct {
	r       *Run
	q       Request
	by      Carrier           // nil when the plan's gates and steps carry it out
	rec     *Record           // a resume's from the start, a first run's once it begins, nil for a carrier's
	ran     map[string]bool   // the steps the record's log has done in an earlier run, by name
	began   []string          // the steps the record's log has started in an earlier run, without those that ended Unsent each time
	answers map[string]string // the error answer each step got last in an earlier run, by name
	p       *plan.Plan
	newest  *model.Cluster // nil once a Do or a wait ran after the last observation
	listed  bool           // the plan was printed, with its notes, before the run
	changes bool           // Begins was called, since something is about to change
}

// Operate carries out the operation of q on the target of the run. The run must
// have a target. Operate works in this order:
//
//  1. It observes the cluster, unless q has a model in Observed. Then the
//     operation reads what else it needs into the model.
//  2. It makes the plan and asks every gate. If a gate fails and the plan gives
//     it time, Operate observes again every 2 seconds for that long and asks
//     all gates again.
//  3. It prints the plan when the target is a real cluster, in a dry run, in a
//     resume and in a detached run. A dry run ends here.
//  4. It asks the user to confirm when the target is a real cluster, unless q
//     has Yes.
//  5. It creates the record of the operation, and it carries out the steps and
//     the waits in the order of the plan. It skips a step that is done already.
//  6. It waits until every postcondition holds, for 5 minutes at most, and then
//     it sets the record to done.
//
// Up to the confirmation, Operate changes nothing, and an error that wraps
// [ErrRefused] says that it refused. These are the main cases:
//
//   - A gate fails. The error has the reason of each gate that fails.
//   - The cluster has an unfinished operation, and q is neither a dry run nor a
//     resume.
//   - A module of the operation works on the staged copy, and the repository
//     can't be staged.
//   - The target is a real cluster, and the user doesn't confirm or can't be
//     asked.
//
// After Operate created the record, an error leaves the operation unfinished.
// The error then ends with the sentence of [GoOn], which names the commands
// that resume and abandon the operation. If a wait failed, the error wraps
// [ErrTimeout] or [ErrStalled]. Operate also stops when ctx ends.
//
// If q has the id of a record in Resume, Operate goes on with that operation.
// It makes the plan from the model in the record, and it asks the gates about a
// new observation. Operate refuses the resume when the record doesn't exist,
// when the operation is not unfinished, when the record is of another operation
// or of another cluster, and when a process may still carry the operation out.
// It also refuses when the model in the record can't be read with the modules
// of the run.
//
// If a carrier carries out the operation, which is the By of q or the external
// command of the operation, Operate asks no gate and creates no record. It runs
// only the steps of the plan that keep a fact, lets the carrier work, and then
// waits for the postconditions. A plan without a postcondition is an error
// then, because Virga can't tell whether the operation is done. Operate refuses
// a resume and a detached run for such an operation.
//
// Operate calls Pin of the target with the model that it makes the plan from.
// So a node that is not a member of a real cluster can't present another
// certificate in the middle of the operation.
func (r *Run) Operate(ctx context.Context, q Request) error {
	r.running = q.Intent.Definition()
	defer func() { r.running = nil }()

	o := &operation{r: r, q: q, p: plan.New(r.modules), by: carrierOf(q)}

	if o.by != nil && q.Resume != "" {
		return refused(fmt.Sprintf("%s is carried out by %s, which keeps no record to resume", q.Name, o.by.Entry()))
	}

	if o.by != nil && q.Detach != nil {
		return refused(fmt.Sprintf("%s is carried out by %s, which keeps no record to go on with in the background", q.Name, o.by.Entry()))
	}

	recorded, err := o.loadRecord()
	if err != nil {
		return err
	}

	if recorded != nil {
		r.target.Earlier = recorded
		r.target.Pin(recorded)
	}

	c := q.Observed
	if c == nil {
		c, err = r.Observe(ctx)
		if err != nil {
			return err
		}
	}

	if ctx.Err() != nil {
		return ctx.Err()
	}

	if recorded == nil {
		r.target.Pin(c)
	}

	err = o.prepare(ctx, c)
	if err != nil {
		return err
	}

	o.p.SetResumed(o.rec != nil)
	o.p.SetCarried(o.by != nil)
	o.p.SetBegan(o.began)
	o.p.SetFinished(o.ran)
	o.p.SetAnswered(o.answers)
	q.Intent.Plan(o.p, cmp.Or(recorded, c))

	err = o.p.Validate()
	if err != nil {
		return fmt.Errorf("the plan of %s: %w", q.Name, err)
	}

	o.newest = c

	// No gate is evaluated for a carrier: a command refuses on its own, and a person checks them first. It stages nothing either.
	if o.by == nil {
		err = o.gates(ctx, c)
		if err != nil {
			return err
		}

		err = r.checkRepository(ctx, q.Intent.Definition())
		if err != nil {
			return err
		}
	}

	// A detached run prints the plan, since another process carries it out.
	o.listed = q.DryRun || !r.target.Virtual || o.rec != nil || q.Detach != nil
	if o.listed {
		o.list(c)
	}

	if q.DryRun {
		return nil
	}

	err = o.confirm(c)
	if err != nil {
		return err
	}

	// An interrupt at the prompt cancels ctx, and a yes typed after it still comes back.
	if ctx.Err() != nil {
		return fmt.Errorf("%w: %w", ErrRefused, ctx.Err())
	}

	if o.by != nil {
		if !o.listed {
			r.notes(o.sections()[0].Notes)
		}

		return o.carried(ctx, c)
	}

	err = o.begin(c)
	if err != nil {
		return err
	}

	if q.Detach != nil {
		return o.detach()
	}

	if o.listed {
		r.event(Event{Kind: "operation", Name: o.rec.ID, Status: "started"})
	}

	return o.end(o.walk(ctx))
}

// loadRecord loads the record a resume goes on with and the steps its log has started and done, and is its recorded model, nil for a first run. It refuses a record that ended, that a live process may hold, that this binary can't read, or whose model lacks the part of a module that observes.
func (o *operation) loadRecord() (*model.Cluster, error) {
	id := o.q.Resume
	if id == "" {
		return nil, nil
	}

	rec, err := o.r.records.Get(id)

	switch {
	case errors.Is(err, ErrNoRecord):
		return nil, fmt.Errorf("%w: %w", ErrRefused, err)
	case err != nil:
		return nil, err
	case rec.Status != Unfinished:
		return nil, refused(fmt.Sprintf("operation %s is %s, and only an unfinished one goes on", id, rec.Status))
	case rec.Operation != o.q.Name:
		return nil, refused(fmt.Sprintf("operation %s is %s, not %s", id, rec.Operation, o.q.Name))
	}

	err = checkHolder(rec)
	if err != nil {
		return nil, err
	}

	recorded, err := o.r.records.Model(id, module.Codec(o.r.modules))
	if err != nil {
		return nil, fmt.Errorf("%w: operation %s: %w", ErrRefused, id, err)
	}

	for _, m := range o.r.modules {
		_, observes := m.(module.Observer)
		if observes && !recorded.HasPart(m.Name()) {
			return nil, refused(fmt.Sprintf("operation %s began in a virga without module %s, which is loaded now. Resume it with the virga that began it, or give it up with virga operation abandon %s", id, m.Name(), id))
		}
	}

	log, err := o.r.records.Log(id)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRefused, err)
	}

	o.rec, o.ran, o.began, o.answers = &rec, doneSteps(log), startedSteps(log), errorAnswers(log)

	return recorded, nil
}

// checkHolder refuses a record whose process may still run it: the live one of this host that took it, or any of another.
func checkHolder(rec Record) error {
	elsewhere, here, err := holding(rec)

	switch {
	case err != nil:
		return err
	case elsewhere:
		return refused(fmt.Sprintf("operation %s belongs to process %d on %s, and this host can't tell whether that process still runs. Resume the operation there, or give it up with virga operation abandon %s", rec.ID, rec.PID, rec.Host, rec.ID))
	case here:
		return refused(fmt.Sprintf("operation %s is still running, in process %d", rec.ID, rec.PID))
	}

	return nil
}

// doneSteps are the names of the steps log has as done.
func doneSteps(log []Outcome) map[string]bool {
	done := map[string]bool{}

	for _, out := range log {
		if out.Kind == "step" && out.Outcome == "done" {
			done[out.Name] = true
		}
	}

	return done
}

// startedSteps are the names of the steps log has as started, in the order they started, without the starts whose request changed nothing.
func startedSteps(log []Outcome) []string {
	var started []string

	for i, out := range log {
		if out.Kind == "step" && out.Outcome == "started" && !endedUnsent(out, log[i+1:]) {
			started = append(started, out.Name)
		}
	}

	return started
}

// endedUnsent reports whether the start of a step ended Unsent in its own run, by the log after it. A start without an outcome didn't, since its process was killed.
func endedUnsent(start Outcome, after []Outcome) bool {
	i := slices.IndexFunc(after, func(out Outcome) bool {
		return out.Kind == "step" && out.Name == start.Name && out.Run == start.Run
	})

	return i >= 0 && after[i].Unsent
}

// errorAnswers are the error answers log has of the steps' requests, the last of each by the step's name.
func errorAnswers(log []Outcome) map[string]string {
	answers := map[string]string{}

	for _, out := range log {
		if out.Kind == "step" && out.Answer != "" {
			answers[out.Name] = out.Answer
		}
	}

	return answers
}

// prepare refuses the cluster as checkCluster does, then has the operation read what else it needs into c.
func (o *operation) prepare(ctx context.Context, c *model.Cluster) error {
	err := o.checkCluster(c)
	if err != nil {
		return err
	}

	err = o.q.Intent.Observe(ctx, o.r.target, c)
	if err != nil {
		return fmt.Errorf("what %s reads: %w", o.q.Name, err)
	}

	return nil
}

// checkCluster refuses a cluster without a name, a resume on another cluster than its record's, a first run checkForming refuses, and one on a cluster with an unfinished operation, which a dry run notes instead.
func (o *operation) checkCluster(c *model.Cluster) error {
	identity := o.r.target.Identity(c)

	switch {
	case identity == "":
		return fmt.Errorf("%w: %w", ErrRefused, errNoName)
	case o.rec != nil && o.rec.Cluster != identity:
		return refused(fmt.Sprintf("operation %s is of %s, %s, not of %s, %s", o.rec.ID, o.rec.Target, o.rec.Cluster, o.r.target.Name, identity))
	case o.rec != nil:
		return nil
	}

	err := o.checkForming(identity)
	if err != nil {
		return err
	}

	rec, err := o.unfinished(identity)
	if err != nil || rec == nil {
		return err
	}

	text := fmt.Sprintf("%s has the unfinished operation %s, %s. %s", o.r.target.Name, rec.ID, rec.Operation, GoOn(rec.ID))

	switch {
	case !o.q.DryRun:
		return refused(text)
	case !slices.Contains(o.p.Notes(), text): // it is noted already when a gate observes again
		o.p.Note(text)
	}

	return nil
}

// checkForming refuses an operation that forms its cluster through a remote whose server isn't clustered. Its record would name the cluster as one begun on the topology's nodes does, and resume on those without the remote's certificate.
func (o *operation) checkForming(identity string) error {
	t := o.r.target
	if !o.q.Intent.Definition().Forms() || t.Virtual || t.ID != "" || t.Topology == nil || identity != module.RemoteID(t.Name) {
		return nil
	}

	return refused(fmt.Sprintf("the server of the remote %s isn't in a cluster. %s doesn't use a remote for such nodes, but their addresses in the topology. Remove the remote with incus remote remove %s, then run the command again. The certificates of the nodes aren't checked until it is done", t.Name, o.q.Name, t.Name))
}

// unfinished is the unfinished operation of the cluster identity, or for a real one of the RemoteID it had before its remote, nil when neither has one.
func (o *operation) unfinished(identity string) (*Record, error) {
	rec, err := o.r.records.Unfinished(identity)
	if err != nil || rec != nil || o.r.target.Virtual {
		return rec, err
	}

	return o.r.records.Unfinished(module.RemoteID(o.r.target.Name))
}

// GoOn returns the sentence that says how to go on with the unfinished
// operation id, or how to give it up: "Go on with virga operation resume <id>,
// or give it up with virga operation abandon <id>". Virga ends an error about
// an unfinished operation with it.
func GoOn(id string) string {
	return fmt.Sprintf("Go on with virga operation resume %s, or give it up with virga operation abandon %s", id, id)
}

// refused is the refusal of an operation for reason.
func refused(reason string) error {
	return fmt.Errorf("%w: %s", ErrRefused, reason)
}

// gates asks every gate on c, prints how each ended, and refuses with every reason when any fails. While each that is refused may take time to hold, it observes and asks every gate again, the last time on an observation that began once the longest of their times had passed. An observation that fails leaves the gates their last reports.
func (o *operation) gates(ctx context.Context, c *model.Cluster) error {
	var (
		began   = time.Now()
		waited  time.Duration // from began to the start of the last observation, 0 for c
		unread  error         // why the last observation gave no model
		reports gateReports
		printed = map[string][]string{} // the statuses each gate printed while it waited, by its name
	)

	ticker := time.NewTicker(probeInterval)
	defer ticker.Stop()

	for {
		if unread == nil {
			reports = ask(o.p.Gates(), c)
		}

		if waited >= o.patience(reports) {
			return o.decided(reports, unread, printed)
		}

		for _, g := range o.p.Gates() {
			status, message := reports.standing(g.Name)
			if status == gateRefused {
				status = "waiting"
			}

			if status != gateOK && !slices.Contains(printed[g.Name], status) {
				printed[g.Name] = append(printed[g.Name], status)
				o.r.event(Event{Kind: "gate", Name: g.Name, Status: status, Message: message})
			}
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}

		waited = time.Since(began)

		c, unread = o.r.observeListed(ctx)
		if unread == nil {
			unread = o.prepare(ctx, c)
		}

		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(unread, ErrRefused):
			return unread
		case unread == nil:
			o.newest = c
		}
	}
}

// patience is how long the gates may take until all of them hold, the longest of the times of those that reports has as refused. It is 0 when none is, and when one has no time or reports that waiting won't help.
func (o *operation) patience(reports gateReports) time.Duration {
	var longest time.Duration

	for name, report := range reports {
		status, _ := reports.standing(name)
		if status != gateRefused {
			continue
		}

		within := o.p.Within(name)
		if within == 0 || errors.Is(report, model.ErrWontRecover) {
			return 0
		}

		longest = max(longest, within)
	}

	return longest
}

// decided prints how each gate stands by reports, those that held at once in one line, and refuses with every one that doesn't hold and with why the last observation gave no model. printed has the gates that waited.
func (o *operation) decided(reports gateReports, unread error, printed map[string][]string) error {
	var reasons []string

	folds := func(name string) bool { return reports[name] == nil && len(printed[name]) == 0 }
	o.r.textOnly(o.r.style.gates(o.p.Gates(), folds), false)

	for _, g := range o.p.Gates() {
		status, message := reports.standing(g.Name)

		e := Event{Kind: "gate", Name: g.Name, Status: status, Message: message}
		if folds(g.Name) {
			o.r.unshown(e)
		} else {
			o.r.event(e)
		}

		failure := reports.failure(g.Name)
		if failure != nil {
			reasons = append(reasons, failure.Error())
		}
	}

	if unread != nil {
		reasons = append(reasons, fmt.Sprintf("the last observation: %v", unread))
	}

	if len(reasons) > 0 {
		return refused(strings.Join(reasons, ", "))
	}

	return nil
}

// How a gate stands by what the gates said of one model.
const (
	gateOK        = "ok"
	gateRefused   = "refused"
	gateNotJudged = "not judged"
)

// gateReports are what each gate of a plan said of one model, by name, nil for one that holds.
type gateReports map[string]error

// ask is what each of gates says of c.
func ask(gates []model.NamedCheck, c *model.Cluster) gateReports {
	reports := gateReports{}
	for _, g := range gates {
		reports[g.Name] = g.Check(c)
	}

	return reports
}

// standing is how the gate name stands, with its reason when it is refused and the refused gate it waits on when it isn't judged.
func (r gateReports) standing(name string) (status, message string) {
	if r[name] == nil {
		return gateOK, ""
	}

	on := r.waitsOn(name)
	if on != "" {
		return gateNotJudged, "it waits on the gate " + on
	}

	return gateRefused, r[name].Error()
}

// failure is why the gate name doesn't hold, nil when it does.
func (r gateReports) failure(name string) error {
	status, message := r.standing(name)

	switch status {
	case gateOK:
		return nil
	case gateNotJudged:
		return fmt.Errorf("gate %s: %s, %s", name, status, message)
	}

	return fmt.Errorf("gate %s: %w", name, r[name])
}

// waitsOn is the refused gate that the gate name waits on, itself or through others that wait, "" when it is refused for a reason of its own or no refused gate is at the end.
func (r gateReports) waitsOn(name string) string {
	at := name

	for range r {
		next, _ := model.WaitsOn(r[at])

		switch {
		case r[next] != nil:
			at = next
		case at != name:
			return at
		default:
			return ""
		}
	}

	return "" // the gates wait on each other
}

// notes prints a section's notes, each with its items under it.
func (r *Run) notes(notes []plan.Note) {
	for _, n := range notes {
		n.Text = oneLine(n.Text)
		r.print(Event{Kind: "note", Message: n.Text, Items: n.Items}, r.style.note(n), "note "+n.String())
	}
}

// list prints the plan: its header and summary, then its sections, each entry as c says it stands or the carrier's line in their place, and its postconditions.
func (o *operation) list(c *model.Cluster) {
	header, summary := o.header(c), o.summary(c)
	o.r.event(header)

	for _, l := range summary {
		kind := "summary"
		if l.Caution {
			kind = "caution"
		}

		o.r.print(Event{Kind: kind, Message: l.Text}, o.r.style.summary(l), kind+" "+l.Text)
	}

	_ = o.inSections(func(s plan.Section) error {
		o.r.notes(s.Notes)
		o.entries(c, s.Entries)

		return nil
	}, func() error {
		if o.by != nil {
			o.r.event(o.by.event("to do", ""))
		}

		for _, post := range o.p.Posts() {
			o.r.event(Event{Kind: "post", Name: post.Name, Status: "to check"})
		}

		return nil
	})
}

// sections are the plan's, or for a carrier one without a title that has every note and the steps that only keep a fact.
func (o *operation) sections() []plan.Section {
	if o.by == nil {
		return o.p.Sections()
	}

	flat := plan.Section{Entries: o.keeping()}
	for _, s := range o.p.Sections() {
		flat.Notes = append(flat.Notes, s.Notes...)
	}

	return []plan.Section{flat}
}

// inSections does do in each section of the plan and then posts in that of the postconditions, each under its heading. A plan without titles has no headings.
func (o *operation) inSections(do func(plan.Section) error, posts func() error) error {
	defer o.r.leave()

	sections := o.sections()
	at, total := 0, 0

	for _, s := range sections {
		if s.Title != "" {
			total++
		}
	}

	titled := total > 0
	if titled && len(o.p.Posts()) > 0 {
		total++
	}

	for _, s := range sections {
		if s.Title != "" {
			at++
			o.r.enter(s.Title, at, total)
		}

		err := do(s)
		if err != nil {
			return err
		}
	}

	if titled && len(o.p.Posts()) > 0 {
		o.r.enter(postconditions, total, total)
	}

	return posts()
}

// summary is what the plan says the operation does, and how many of its steps are left to do as c says they stand.
func (o *operation) summary(c *model.Cluster) []plan.Summary {
	summary := slices.Clone(o.p.Summaries())
	if o.by != nil {
		return summary
	}

	var left, done int

	for _, e := range o.p.Entries() {
		switch {
		case e.Step == nil:
		case o.doneAlready(e.Step, c):
			done++
		default:
			left++
		}
	}

	if left+done == 0 {
		return summary
	}

	text := counted(left, "step") + " to do"
	if done > 0 {
		text += fmt.Sprintf(", %d done already", done)
	}

	return append(summary, plan.Summary{Text: text})
}

// entries prints a line per step and wait of entries, each step as c says it stands.
func (o *operation) entries(c *model.Cluster, entries []plan.Entry) {
	for _, e := range entries {
		status := "to do"
		if e.Step != nil && o.doneAlready(e.Step, c) {
			status = "done already"
		}

		o.r.event(Event{Kind: e.Kind(), Name: e.Name(), Status: status})
	}
}

// doneAlready reports whether s needn't run: its Done holds on c, or it has none and doneByRecord holds.
func (o *operation) doneAlready(s *plan.Step, c *model.Cluster) bool {
	if s.Done == nil {
		return o.doneByRecord(s)
	}

	return s.Done(c) == nil
}

// doneByRecord reports whether the record's log has s done in an earlier run and s doesn't run again.
func (o *operation) doneByRecord(s *plan.Step) bool {
	return o.ran[s.Name] && !s.Again
}

// header is the plan's first line, which names the operation and the cluster.
func (o *operation) header(c *model.Cluster) Event {
	return Event{Kind: "plan", Name: o.q.Name + " on " + o.r.target.Name, Message: o.cluster(c)}
}

// cluster names the cluster c is of: an environment by its nodes, a real cluster by its address, certificate and members, or by its identity without a list of those.
func (o *operation) cluster(c *model.Cluster) string {
	_, err := c.MemberNames()

	switch {
	case o.r.target.Virtual:
		return fmt.Sprintf("%d nodes", len(c.Nodes))
	case errors.Is(err, model.ErrMembersUnread):
		return fmt.Sprintf("cluster %s, %d nodes, %v", o.r.target.Identity(c), len(c.Nodes), err)
	case c.Server == nil:
		return fmt.Sprintf("not formed yet, %d nodes", len(c.Nodes))
	default:
		return fmt.Sprintf("%s, certificate %s, %d members", c.Server.Address, c.Server.Fingerprint, len(c.Members))
	}
}

// confirm asks before a change to a real cluster, right under the plan's header and summary again, unless the request said yes already.
func (o *operation) confirm(c *model.Cluster) error {
	name := o.r.target.Name

	switch {
	case o.r.target.Virtual || o.q.Yes:
		return nil
	case o.q.Confirm == nil:
		return refused(fmt.Sprintf("changing the real cluster %s needs a confirmation and stdin isn't a terminal. Pass --yes", name))
	}

	o.r.textOnly(o.r.style.line(o.header(c)), true)

	for _, l := range o.summary(c) {
		o.r.textOnly(o.r.style.summary(l), false)
	}

	yes, err := o.q.Confirm("Type yes to run this on " + name + ": ")
	if err != nil {
		return fmt.Errorf("the confirmation: %w", err)
	}

	if !yes {
		return refused("not confirmed")
	}

	return nil
}

// begin creates a first run's record from c, or mends a resume's log and adds this run and its arguments to its record, held by this process.
func (o *operation) begin(c *model.Cluster) error {
	if o.rec != nil {
		err := o.r.records.mend(o.rec.ID)
		if err != nil {
			return fmt.Errorf("the log of operation %s: %w", o.rec.ID, err)
		}
	}

	holder, err := holderOf(os.Getpid())
	if err != nil {
		return fmt.Errorf("this process: %w", err)
	}

	first := o.rec == nil
	if first {
		var id string

		id, err = o.r.recordID()
		if err != nil {
			return fmt.Errorf("the record's id: %w", err)
		}

		o.rec = &Record{
			ID:        id,
			Operation: o.q.Name,
			Cluster:   o.r.target.Identity(c),
			Target:    o.r.target.Name,
			Virtual:   o.r.target.Virtual,
			Status:    Unfinished,
			Started:   time.Now().UTC(),
		}
	}

	o.rec.Args = append(o.rec.Args, o.q.Intent.JSON())
	o.rec.Runs = append(o.rec.Runs, o.r.ID)
	o.rec.Failure, o.rec.Holder = "", holder

	if first {
		err = o.r.records.create(*o.rec, c)
	} else {
		err = o.r.records.save(*o.rec)
	}

	if err != nil {
		return fmt.Errorf("the record of operation %s: %w", o.rec.ID, err)
	}

	return nil
}

// detach leaves the record held by no process, for the one that goes on with it, and gives Request.Detach its id.
func (o *operation) detach() error {
	o.rec.Holder = Holder{}

	err := o.r.records.save(*o.rec)
	if err != nil {
		return fmt.Errorf("the record of operation %s: %w", o.rec.ID, err)
	}

	o.q.Detach(o.rec.ID)

	return nil
}

// walk logs the gates, which held, then carries out every entry and waits for the postconditions.
func (o *operation) walk(ctx context.Context) error {
	for _, g := range o.p.Gates() {
		err := o.logged(nil, Outcome{Kind: "gate", Name: g.Name, Outcome: "ok"})
		if err != nil {
			return err
		}
	}

	return o.inSections(func(s plan.Section) error {
		if !o.listed {
			o.r.notes(s.Notes)
		}

		for _, e := range s.Entries {
			err := o.entry(ctx, e)
			if err != nil {
				return err
			}
		}

		return nil
	}, func() error { return o.posts(ctx) })
}

// end records how the run ended, done when err is nil, held by no process, and is the operation's error.
func (o *operation) end(err error) error {
	o.rec.Holder = Holder{}

	if err == nil {
		o.rec.Status, o.rec.Ended = Done, time.Now().UTC()
	} else {
		o.rec.Failure = err.Error()
	}

	saved := o.r.records.save(*o.rec)
	if saved != nil {
		saved = fmt.Errorf("its record: %w", saved)
	}

	if err != nil {
		return fmt.Errorf("%w. Operation %s is unfinished. %s", errors.Join(err, saved), o.rec.ID, GoOn(o.rec.ID))
	}

	if saved != nil {
		return fmt.Errorf("operation %s is done, and %w", o.rec.ID, saved)
	}

	o.r.event(Event{Kind: "operation", Name: o.rec.ID, Status: "done"})

	return nil
}

// logged adds out to the record's log, which a carried operation has none of, and is err, joined with the write's error when it failed.
func (o *operation) logged(err error, out Outcome) error {
	if o.rec == nil {
		return err
	}

	out.Time, out.Run, out.Section = time.Now().UTC(), o.r.ID, o.r.section

	logErr := o.r.records.appendOutcome(o.rec.ID, out)
	if logErr == nil {
		return err
	}

	return errors.Join(err, fmt.Errorf("the log of operation %s: %w", o.rec.ID, logErr))
}

// outcome is how the entry of kind and name ended, failed when err is set.
func outcome(kind, name string, err error) Outcome {
	if err != nil {
		return Outcome{Kind: kind, Name: name, Outcome: "failed", Message: err.Error()}
	}

	return Outcome{Kind: kind, Name: name, Outcome: "done"}
}

// begins calls the request's Begins before the run's first change.
func (o *operation) begins() error {
	if o.changes || o.q.Begins == nil {
		return nil
	}

	err := o.q.Begins(len(o.ran)+len(o.began) > 0)
	if err != nil {
		return err
	}

	o.changes = true

	return nil
}

// beginning is w with a remedy that calls begins first, since a wait changes something only through its remedy.
func (o *operation) beginning(w plan.Wait) plan.Wait {
	if w.Remedy == nil {
		return w
	}

	remedy := *w.Remedy
	w.Remedy = &remedy

	do := remedy.Do
	remedy.Do = func(ctx context.Context, a *plan.Action, c *model.Cluster) (bool, error) {
		err := o.begins()
		if err != nil {
			return false, err
		}

		return do(ctx, a, c)
	}

	return w
}

// entry carries out a step or a wait.
func (o *operation) entry(ctx context.Context, e plan.Entry) error {
	if e.Step != nil {
		return o.step(ctx, e.Step)
	}

	o.newest = nil
	err := o.r.Wait(ctx, o.beginning(*e.Wait))

	return o.logged(err, outcome("wait", e.Wait.Name, err))
}

// step logs that s started and runs its Do unless it is done already, then decides from Do's error and its probe, or without one its Done, whether it took effect.
func (o *operation) step(ctx context.Context, s *plan.Step) error {
	if s.Done == nil && o.doneByRecord(s) {
		return o.skipped(s)
	}

	if s.Done != nil {
		inEffect, err := o.inEffect(ctx, s)
		if err != nil {
			return o.ended(s, err, 0)
		}

		if inEffect {
			return o.skipped(s)
		}
	}

	err := o.begins()
	if err != nil {
		return o.ended(s, err, 0)
	}

	err = o.logged(nil, Outcome{Kind: "step", Name: s.Name, Outcome: "started"})
	if err != nil {
		return o.ended(s, err, 0)
	}

	stop := o.r.timed("step", s.Name)
	err = o.do(ctx, s)

	return o.ended(s, err, stop())
}

// do runs the Do of s and is nil once s took effect.
func (o *operation) do(ctx context.Context, s *plan.Step) error {
	err := s.Do(ctx, o.r.action(ctx, "step", s.Name))
	o.newest = nil

	if s.Done == nil || plan.IsFinal(err) {
		return err
	}

	deadline := cmp.Or(s.Deadline, plan.DefaultStepDeadline)

	// The answer may be lost, and the probe or Done tells whether the change took effect.
	if err != nil {
		decider := "Done"
		if s.Probe != nil {
			decider = "its probe"
		}

		o.r.Log(fmt.Sprintf("step %s: %v, %s decides within %s", s.Name, err, decider, deadline))
	}

	report := o.took(ctx, s, deadline)

	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case report == nil:
		return nil
	case err != nil:
		return err
	default:
		return fmt.Errorf("didn't take effect within %s: %w", deadline, report)
	}
}

// inEffect asks whether s took effect before it runs: its probe, or without one its Done on the latest model. An error is the observation's, or the context's when it ended during the probe, whose answer then says nothing.
func (o *operation) inEffect(ctx context.Context, s *plan.Step) (bool, error) {
	if s.Probe != nil {
		err := s.Probe(ctx, o.r.action(ctx, "step", s.Name))
		if ctx.Err() != nil {
			return false, ctx.Err()
		}

		return err == nil, nil
	}

	c, err := o.latest(ctx)
	if err != nil {
		return false, err
	}

	return s.Done(c) == nil, nil
}

// latest is the newest model, observed again once a Do or a wait ran after the last.
func (o *operation) latest(ctx context.Context) (*model.Cluster, error) {
	if o.newest != nil {
		return o.newest, nil
	}

	c, err := o.r.observeListed(ctx)
	if err != nil {
		return nil, err
	}

	o.newest = c

	return c, nil
}

// took polls the step's probe, or without one its Done on fresh observations, until it holds or the deadline passes, and is its last report. A probe's report goes to the run's log when it changes.
func (o *operation) took(ctx context.Context, s *plan.Step, deadline time.Duration) error {
	tookCtx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()

	reports := o.r.observations(tookCtx, s.Done, deadline)
	if s.Probe != nil {
		reports = probes(tookCtx, s.Probe, o.r.action(tookCtx, "step", s.Name), deadline)
	}

	var (
		report error
		logged string
	)

	for c, err := range reports {
		report = err
		if err == nil {
			o.newest = c

			break
		}

		// An interrupted probe's report says nothing of the step.
		if s.Probe != nil && ctx.Err() == nil && err.Error() != logged {
			logged = err.Error()
			o.r.Log(fmt.Sprintf("step %s: waiting, %s", s.Name, oneLine(logged)))
		}
	}

	return report
}

// skipped prints and logs that s was done already.
func (o *operation) skipped(s *plan.Step) error {
	o.r.event(Event{Kind: "step", Name: s.Name, Status: "done already"})

	return o.logged(nil, Outcome{Kind: "step", Name: s.Name, Outcome: "skipped"})
}

// ended prints and logs how s ended after took, and is its error.
func (o *operation) ended(s *plan.Step, err error, took time.Duration) error {
	if err != nil {
		o.r.event(Event{Kind: "step", Name: s.Name, Status: "failed", Message: err.Error()}.lasting(took))

		out := outcome("step", s.Name, err)
		out.Unsent, out.Answer = plan.IsUnsent(err), plan.Answer(err)

		return o.logged(fmt.Errorf("step %s: %w", s.Name, err), out)
	}

	o.r.event(Event{Kind: "step", Name: s.Name, Status: "done"}.lasting(took))

	return o.logged(nil, outcome("step", s.Name, nil))
}

// posts waits for every postcondition within one deadline, then prints each.
func (o *operation) posts(ctx context.Context) error {
	posts := o.p.Posts()
	if len(posts) == 0 {
		return nil
	}

	err := o.r.Wait(ctx, plan.Wait{Name: postconditions, Check: all(posts), Deadline: postDeadline})

	err = o.logged(err, outcome("wait", postconditions, err))
	if err != nil {
		return err
	}

	for _, post := range posts {
		o.r.event(Event{Kind: "post", Name: post.Name, Status: "ok"})

		err = o.logged(nil, Outcome{Kind: "post", Name: post.Name, Outcome: "ok"})
		if err != nil {
			return err
		}
	}

	return nil
}

// all is the check that every one of checks holds, reporting each that doesn't as <name>: <reason>.
func all(checks []model.NamedCheck) model.Check {
	return func(c *model.Cluster) error {
		var reasons []error

		for _, check := range checks {
			err := check.Check(c)
			if err != nil {
				reasons = append(reasons, fmt.Errorf("%s: %w", check.Name, err))
			}
		}

		return errors.Join(reasons...)
	}
}
