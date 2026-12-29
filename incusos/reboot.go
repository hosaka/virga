package incusos

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
)

// rebootDeadline bounds each of the reboot's waits, each step's Done after its Do, and the asking for a change of a member's state. Tests shorten it.
var rebootDeadline = 15 * time.Minute

// linstorApplication is the IncusOS application of LINSTOR, whose replicas the module linstorModule waits for.
const (
	linstorApplication = "incus-linstor"
	linstorModule      = "linstor"
)

// RebootArgs are the arguments of the operation [Reboot], which is the command
// virga incusos reboot. A [Rebooter] gets a RebootArgs for each member that an
// operation reboots.
//
// When [Update] reboots a member, the RebootArgs for the hooks also knows the
// place of the member in the update. So pass the value on as you got it, for
// example to [PlannedEvacuation], and don't make a new one from Member.
type RebootArgs struct {
	// Member is the name of the member to reboot.
	Member string `arg:"member" help:"The member to reboot"`

	rolled bool     // whether an update reboots Member at its turn
	later  []string // the members that the update reboots after Member
}

// Rebooter is a module that takes part in the reboot of a member. Virga calls
// the three methods when it builds the plan of [Reboot]. When it builds the
// plan of [Update], it calls them once for each member that the update reboots,
// in the order of the reboots.
//
// Each method adds entries to the plan p at one place of the reboot, with the
// methods of [plan.Plan]. c is the model that the plan is built from, and
// a.Member is the member. A method that has nothing to add leaves p as it is.
//
// The reboot of one member has these entries, in this order:
//
//   - What BeforeReboot adds.
//   - A wait until every other member is Online and ready.
//   - The step that evacuates the member through Incus.
//   - A wait that every other member is still up.
//   - The step that reboots the member through its IncusOS API.
//   - A wait until the member is ready and back in the cluster.
//   - A wait until the member and the other members reach each other.
//   - What AfterReboot adds.
//   - The step that restores the member through Incus.
//   - What AfterRestore adds.
//
// Virga builds the plan again when the user resumes an operation, and it calls
// the methods again. [EvacuationBegan], [RebootBegan], [RestoreBegan] and
// [RebootOver] then say how far the earlier run got with the member.
type Rebooter interface {
	// BeforeReboot adds what the module does before Incus evacuates the
	// member. A gate that it adds must hold before the first step of the
	// whole operation, as every gate of a plan.
	BeforeReboot(p *plan.Plan, c *model.Cluster, a RebootArgs)

	// AfterReboot adds what the module does when the member booted again
	// and is back in the cluster, before Incus restores it. At this place
	// the instances that the evacuation moved or stopped aren't back yet.
	AfterReboot(p *plan.Plan, c *model.Cluster, a RebootArgs)

	// AfterRestore adds what the module does after Incus restored the
	// member. An example is a wait that must not hold back the instances
	// that ran on the member.
	AfterRestore(p *plan.Plan, c *model.Cluster, a RebootArgs)
}

// Evacuator is a module that can have every instance on a member stop where it
// is when Incus evacuates the member. Without an Evacuator, each instance moves
// to another member or stops, as its cluster.evacuate says. A module decides
// otherwise when what runs on the member can't start on another member.
type Evacuator interface {
	// EvacuationMode returns the mode with which member must evacuate on
	// the model c, and why. Return the mode "stop" to stop every instance
	// on member where it is. Virga sends the mode to Incus with the
	// evacuation, and it prints why after a colon, so write why as the end
	// of a sentence, without a period. Return "" as the mode to leave each
	// instance to its cluster.evacuate.
	//
	// Virga asks every Evacuator in the order of the modules and takes the
	// first mode that isn't "". It asks when it builds the plan, and again
	// right before the evacuation with the newest model of the run.
	EvacuationMode(c *model.Cluster, member string) (mode, why string)
}

// evacuationMode is the first answer of the plan's Evacuators on how member evacuates, empty when none decides.
func evacuationMode(p *plan.Plan, c *model.Cluster, member string) (mode, why string) {
	for _, h := range plan.Hooks[Evacuator](p) {
		mode, why = h.EvacuationMode(c, member)
		if mode != "" {
			return mode, why
		}
	}

	return "", ""
}

// RollEvacuator is an [Evacuator] that can tell ahead how a member evacuates at
// its turn in an update. An update reboots one member after the other. When the
// turn of a member comes, the members before it booted again, so the model that
// the plan was built from no longer shows what EvacuationMode sees then.
//
// Virga asks RollEvacuationMode only when it builds the plan of an update, to
// say there what each evacuation does. The evacuation itself asks
// EvacuationMode.
type RollEvacuator interface {
	Evacuator

	// RollEvacuationMode returns what EvacuationMode will answer at the
	// turn of member. c is the model that the plan is built from, and later
	// are the members that the update reboots after member.
	RollEvacuationMode(c *model.Cluster, member string, later []string) (mode, why string)
}

// PlannedEvacuation returns how the modules of the plan p expect the member of
// a to evacuate when the plan gets to it. c is the model that the plan is built
// from. A [Rebooter] calls it to say in the plan what the evacuation does to
// the instances.
//
// For the reboot of one member alone, it asks EvacuationMode of each
// [Evacuator]. For a member that an update reboots, it asks RollEvacuationMode
// of each [RollEvacuator] and EvacuationMode of each other [Evacuator]. In both
// cases it asks in the order of the modules, and returns the first answer whose
// mode isn't "". It returns two empty strings when no module decides, and each
// instance then does what its cluster.evacuate says.
//
// The result is a forecast. The evacuation asks the modules again, with the
// newest model of the run.
func PlannedEvacuation(p *plan.Plan, c *model.Cluster, a RebootArgs) (mode, why string) {
	if !a.rolled {
		return evacuationMode(p, c, a.Member)
	}

	for _, h := range plan.Hooks[Evacuator](p) {
		roll, ok := h.(RollEvacuator)
		if ok {
			mode, why = roll.RollEvacuationMode(c, a.Member, a.later)
		} else {
			mode, why = h.EvacuationMode(c, a.Member)
		}

		if mode != "" {
			return mode, why
		}
	}

	return "", ""
}

// Reboot is the operation that reboots one member and brings back what ran on
// it. It is the command virga incusos reboot.
//
// Incus evacuates the member, the member reboots through its IncusOS API, Virga
// waits until it is ready and back in the cluster, and Incus restores it. The
// operation refuses to start unless every other member is Online and its
// IncusOS reports it as ready. A module takes part in it with [Rebooter] and
// [Evacuator].
//
// A test in your virga/ directory runs the operation on an environment. It
// gives an intent, which is the operation with its arguments:
//
//	c.Do(t, incusos.Reboot.With(incusos.RebootArgs{Member: "node-2"}))
var Reboot = op.New(rebootSpec)

// rebootSpec is what declares Reboot: its help and its plan.
var rebootSpec = op.Spec[RebootArgs]{
	Name:    "reboot",
	Summary: "Reboot one member, and bring back what ran on it",
	Description: `Reboot one member, and bring back what ran on it. While it reboots, its instances run on
another member or are stopped. Every other member must be Online, and its IncusOS must
report it as ready, so that the cluster never loses a second member. The member itself
must be Online or Evacuated.

Virga does this:
  - Incus evacuates the member. Each instance moves to another member or stops, as its
    cluster.evacuate says. A module can decide that all of them stop where they are.
    linstor does so if an app on LINSTOR might not start on another member. Virga waits
    for as long as this takes.
  - If every other member is still up, the member reboots through its own IncusOS API
    (POST /1.0/system/:reboot).
  - Virga waits until the member is ready and back in the cluster, and the members can
    reach each other.
  - The modules that take part do their work after a reboot. This comes before the
    instances, because an instance can't start while its storage isn't ready.
  - Incus restores the member. The member is Online then, and every instance that ran on
    it runs again, there or on another member.

The reboot ends when every member can reach every other member.`,
	Examples:  []string{"virga incusos reboot node-2", "virga incusos reboot node-2 --dry-run"},
	Plan:      planReboot,
	TakesPart: takesPartInReboot,
}

// takesPartInReboot reports whether m implements a hook of a member's reboot.
func takesPartInReboot(m module.Module) bool {
	_, rebooter := m.(Rebooter)
	_, evacuator := m.(Evacuator)

	return rebooter || evacuator
}

// planReboot reboots a.Member once it answers and is online or evacuated, every other member is up and no node runs LINSTOR without its module, then waits until every member reaches the others.
func planReboot(p *plan.Plan, c *model.Cluster, a RebootArgs) {
	member := a.Member
	itself := []string{member}

	p.Gate(member+" is a member and answers", answers(p, member))
	p.Gate(member+" is online or evacuated", ownStatus(p, member))
	p.Gate(othersOnlineName(member), unreadInReboot(p, itself, orWayOut(p, c, itself, othersUp(member))))
	gateLinstor(p)
	p.Post(member+" is online", hasStatus(member, model.Online))
	p.Summary("reboots " + member)

	rebootEntries(p, c, a)
	p.Wait(lastWait(member + " has rebooted and is restored"))
}

// lastWait is the wait that every member reaches the others, whose failure says that the work, done, is over.
func lastWait(done string) plan.Wait {
	w := plan.PeersWait()
	w.OnFailure = func(error) string { return done + ". Only this wait is left" }

	return w
}

// rebootEntries adds one member's reboot: the hooks, the wait, evacuate, the wait, reboot, two waits, the hooks, restore, the hooks.
func rebootEntries(p *plan.Plan, c *model.Cluster, a RebootArgs) {
	member := a.Member

	for _, h := range plan.Hooks[Rebooter](p) {
		h.BeforeReboot(p, c, a)
	}

	// Once member has booted again, nothing left of its reboot takes it down.
	others := markEvacuated(member, orRebooted(c, member, othersUp(member)))
	wayOut := func(report error) string {
		_, listed := errors.AsType[evacuatedError](report)

		return waysOn(member, listed, true)
	}

	first := plan.Wait{Name: othersOnlineName(member), Check: others, Deadline: rebootDeadline}
	if evacuatedBefore(p, c, member) {
		first.OnFailure = func(report error) string {
			// A list that was read without member as Evacuated leaves nothing to go on from.
			_, listed := errors.AsType[evacuatedError](report)
			if !listed && !errors.Is(report, model.ErrMembersUnread) {
				return ""
			}

			return wayOut(report)
		}
	}

	p.Wait(first)
	p.Step(evacuateStep(p, c, a))
	// An evacuation can take long enough for another member to go down meanwhile.
	p.Wait(plan.Wait{Name: "every member but " + member + " is still up", Check: others, Deadline: rebootDeadline, OnFailure: wayOut})
	p.Step(rebootStep(c, member))
	p.Wait(plan.Wait{
		Name:      member + " is ready and back in the cluster",
		Check:     back(member),
		Deadline:  rebootDeadline,
		OnFailure: func(error) string { return RestoreAdvice(p, member, "Once its Incus answers") },
	})
	p.Wait(reachedWait(p, member))

	for _, h := range plan.Hooks[Rebooter](p) {
		h.AfterReboot(p, c, a)
	}

	restore := restoreStep(c, member)
	if readmitted(p, member) {
		// The member is Online before its restore, so the record decides whether that ran.
		restore.Done = nil
	}

	p.Step(restore)

	for _, h := range plan.Hooks[Rebooter](p) {
		h.AfterRestore(p, c, a)
	}
}

// reachedWait is the wait until member and the other members pass requests to each other, which they may not yet once it is back.
func reachedWait(p *plan.Plan, member string) plan.Wait {
	return plan.Wait{
		Name:      member + " and the others reach each other",
		Probe:     func(ctx context.Context, a *plan.Action) error { return a.Target.AskPeer(ctx, member) },
		Deadline:  rebootDeadline,
		OnFailure: func(error) string { return RestoreAdvice(p, member, "Through a member that reaches it") }, // as the restore's request goes
	}
}

// RestoreAdvice returns the text that tells the user how to go on when a wait
// between the boot of member and its restore fails. Use it as the result of
// OnFailure of a [plan.Wait] that a [Rebooter] adds in AfterReboot. What ran on
// the member can be down until the restore, so the text names two ways.
//
// The text says to see to what the report names and to resume the operation.
// Then it says that incus cluster restore brings back by hand what can't wait.
// condition is what such a restore by hand needs first, as the start of that
// sentence, such as "Once its Incus answers". Give "" when it needs nothing.
//
// RestoreAdvice returns "" when an earlier run of the operation carried out the
// restore of member to its end.
func RestoreAdvice(p *plan.Plan, member, condition string) string {
	if RebootOver(p, member) {
		return ""
	}

	resume := "See to what the report names and resume the operation"
	if !RestoreBegan(p, member) {
		resume += ", which restores " + member
	}

	if condition != "" {
		condition += ", "
	}

	return fmt.Sprintf("%s. %sincus cluster restore <remote>:%s brings back what can't wait", resume, condition, member)
}

// evacuateStep evacuates the member of a through the cluster's API, done once it is Evacuated or has booted again since c.
func evacuateStep(p *plan.Plan, c *model.Cluster, a RebootArgs) plan.Step {
	member := a.Member
	how := ", each instance moving or stopping as its cluster.evacuate says"

	mode, why := PlannedEvacuation(p, c, a)
	if mode != "" {
		how = fmt.Sprintf(" and mode %s, which stops every instance on it where it is: %s", mode, why)
	}

	return plan.Step{
		Name: evacuateName(member),
		Say:  fmt.Sprintf("evacuate %s through Incus, POST /1.0/cluster/members/%s/state with action evacuate%s", member, member, how),
		Do: func(ctx context.Context, a *plan.Action) error {
			return evacuate(ctx, a, p, c, member)
		},
		Done:     orRebooted(c, member, hasStatus(member, model.Evacuated)),
		Deadline: rebootDeadline,
	}
}

// rebootStep reboots member through its IncusOS API, done once it has booted again.
func rebootStep(c *model.Cluster, member string) plan.Step {
	return plan.Step{
		Name: rebootName(member),
		Say:  fmt.Sprintf("reboot %s with POST /1.0/system/:reboot on its IncusOS API, done once it has booted again", member),
		Do: func(ctx context.Context, a *plan.Action) error {
			return rebootNode(ctx, a, c, member)
		},
		Done:     Rebooted(c, member),
		Deadline: rebootDeadline,
	}
}

// restoreStep restores member through the cluster's API, done once it is Online and has booted again since c.
func restoreStep(c *model.Cluster, member string) plan.Step {
	return plan.Step{
		Name: restoreName(member),
		Say:  fmt.Sprintf("restore %s through Incus, action restore, which brings back what the evacuation moved or stopped", member),
		Do: func(ctx context.Context, a *plan.Action) error {
			return memberState(ctx, a, c, member, api.ClusterMemberStatePost{Action: "restore"}, "the restore of "+member)
		},
		Done:     restored(c, member),
		Deadline: rebootDeadline,
	}
}

// ReadmitStep returns the step that brings member back into the cluster through
// Incus with nothing started on it. The step asks Incus to restore the member
// with the mode skip. Its name is "readmit <member>". It is done when member is
// Online and booted again since c, which is the model that the plan is built
// from.
//
// A [Rebooter] adds the step in AfterReboot when an instance on member has to
// run before the restore of the member. The member is then Online before its
// restore, so the restore step of the plan takes from the record of the
// operation whether it ran.
func ReadmitStep(c *model.Cluster, member string) plan.Step {
	return plan.Step{
		Name: readmitName(member),
		Say:  fmt.Sprintf("bring %s back through Incus with nothing started on it, action restore with mode skip", member),
		Do: func(ctx context.Context, a *plan.Action) error {
			return memberState(ctx, a, c, member, api.ClusterMemberStatePost{Action: "restore", Mode: "skip"}, "the readmission of "+member)
		},
		Done:     restored(c, member),
		Deadline: rebootDeadline,
	}
}

// orRebooted holds once member has booted again since planned, else when check holds.
func orRebooted(planned *model.Cluster, member string, check model.Check) model.Check {
	again := Rebooted(planned, member)

	return func(c *model.Cluster) error {
		if again(c) == nil {
			return nil
		}

		return check(c)
	}
}

// restored holds when member is Online and has booted again since planned, so a member the reboot hasn't reached isn't restored.
func restored(planned *model.Cluster, member string) model.Check {
	online, again := hasStatus(member, model.Online), Rebooted(planned, member)

	return func(c *model.Cluster) error {
		err := online(c)
		if err != nil {
			return err
		}

		return again(c)
	}
}

// evacuateName is the name of the step that evacuates member.
func evacuateName(member string) string {
	return "evacuate " + member
}

// rebootName is the name of the step that reboots member.
func rebootName(member string) string {
	return "reboot " + member
}

// readmitted reports whether the hooks added member's readmission to p, or an earlier run of p's operation began it.
func readmitted(p *plan.Plan, member string) bool {
	return p.Began(readmitName(member)) || slices.ContainsFunc(p.Entries(), func(e plan.Entry) bool { return e.Step != nil && e.Name() == readmitName(member) })
}

// readmitName is the name of the step that readmits member.
func readmitName(member string) string {
	return "readmit " + member
}

// restoreName is the name of the step that restores member.
func restoreName(member string) string {
	return "restore " + member
}

// EvacuationBegan reports whether an earlier run of the operation of p began
// the step that evacuates member. It reports false in the first run of an
// operation, so it tells a hook on a resume how far the reboot of member got.
func EvacuationBegan(p *plan.Plan, member string) bool {
	return p.Began(evacuateName(member))
}

// RebootBegan reports whether an earlier run of the operation of p began the
// step that reboots member. When member was Evacuated before the operation
// started, the plan passes over its evacuation, and the reboot is the first
// step of the member to begin.
func RebootBegan(p *plan.Plan, member string) bool {
	return p.Began(rebootName(member))
}

// RestoreBegan reports whether an earlier run of the operation of p began the
// step that restores member.
func RestoreBegan(p *plan.Plan, member string) bool {
	return p.Began(restoreName(member))
}

// RebootOver reports whether an earlier run of the operation of p carried out
// the reboot of member to its end, which is the end of the step that restores
// member.
func RebootOver(p *plan.Plan, member string) bool {
	return p.Finished(restoreName(member))
}

// LaterEvacuationBegan reports whether an earlier run of the operation of p
// began the evacuation of another member of c than member, while p has no step
// yet that evacuates that other member.
//
// It is for the methods of a [Rebooter]. Virga calls them for one member after
// the other, so p has the steps of the members up to this one and of no later
// member. When LaterEvacuationBegan reports true there, the earlier run got
// past member, so the reboot of member is over, and a later member may be down.
func LaterEvacuationBegan(p *plan.Plan, c *model.Cluster, member string) bool {
	for later := range c.Members {
		planned := slices.ContainsFunc(p.Entries(), func(e plan.Entry) bool { return e.Step != nil && e.Name() == evacuateName(later) })
		if later != member && !planned && EvacuationBegan(p, later) {
			return true
		}
	}

	return false
}

// othersOnlineName is the name of the gate and the wait that every member but member is online.
func othersOnlineName(member string) string {
	return "every member but " + member + " is online"
}

// answers holds when member is a member and its node was read, or once an earlier run of p's operation began its reboot, since a resume may find it down.
func answers(p *plan.Plan, member string) model.Check {
	return func(c *model.Cluster) error {
		if RebootBegan(p, member) {
			return nil
		}

		_, err := memberOf(c, member)
		if err != nil {
			return err
		}

		_, err = readOf(c, member)

		return err
	}
}

// ownStatus holds when member is Online or Evacuated, or as an earlier run of p's operation may have left it: Evacuating once it began the evacuation, and any status once it began the reboot.
func ownStatus(p *plan.Plan, member string) model.Check {
	return func(c *model.Cluster) error {
		if RebootBegan(p, member) {
			return nil
		}

		m, err := memberOf(c, member)

		switch {
		case err != nil:
			return err
		case m.Status == model.Online, m.Status == model.Evacuated, underWay(p, member, m.Status):
			return nil
		}

		return fmt.Errorf("%s is %s: %s", member, m.Status, m.Message)
	}
}

// underWay reports whether status is that of a change an earlier run of p's operation may have asked for member: Evacuating once it began the evacuation, Restoring once it began the reboot.
func underWay(p *plan.Plan, member string, status model.MemberStatus) bool {
	switch status {
	case model.Evacuating:
		return EvacuationBegan(p, member)
	case model.Restoring:
		return RebootBegan(p, member)
	default:
		return false
	}
}

// memberOf is member as the cluster lists it. It fails when the cluster lists no such member or its list wasn't read.
func memberOf(c *model.Cluster, member string) (model.Member, error) {
	_, err := c.MemberNames()
	if err != nil {
		return model.Member{}, err
	}

	m, ok := c.Members[member]
	if !ok {
		return model.Member{}, fmt.Errorf("%s isn't a member of the cluster", member)
	}

	return m, nil
}

// unreadInReboot is check, and holds without a list of the members when an earlier run of p's operation began a reboot of one of members, the plan's, and evacuated none since. Nothing then takes a member down before a wait has read the list.
func unreadInReboot(p *plan.Plan, members []string, check model.Check) model.Check {
	return func(c *model.Cluster) error {
		_, err := c.MemberNames()
		if err != nil && inReboot(p, members) {
			return nil
		}

		return check(c)
	}
}

// inReboot reports whether an earlier run of p's operation began the reboot of one of members and of each whose evacuation it began.
func inReboot(p *plan.Plan, members []string) bool {
	return slices.ContainsFunc(members, func(m string) bool { return RebootBegan(p, m) }) &&
		!slices.ContainsFunc(members, func(m string) bool { return EvacuationBegan(p, m) && !RebootBegan(p, m) })
}

// evacuatedError is a check's failure on a model that lists the member as Evacuated.
type evacuatedError struct {
	error
}

// Unwrap gives the check's failure.
func (e evacuatedError) Unwrap() error {
	return e.error
}

// markEvacuated is check, whose failure is an evacuatedError when the model lists member as Evacuated.
func markEvacuated(member string, check model.Check) model.Check {
	return func(c *model.Cluster) error {
		err := check(c)
		if err != nil && c.Members[member].Status == model.Evacuated {
			return evacuatedError{err}
		}

		return err
	}
}

// evacuatedBefore reports whether member was Evacuated in the plan's model or an earlier run of p's operation began its evacuation or its reboot, so it can be Evacuated still.
func evacuatedBefore(p *plan.Plan, planned *model.Cluster, member string) bool {
	return planned.Members[member].Status == model.Evacuated || EvacuationBegan(p, member) || RebootBegan(p, member)
}

// orWayOut is check, and says how to go on when it fails with one of members Evacuated, or on a resume that can't tell since the list of the members wasn't read.
func orWayOut(p *plan.Plan, planned *model.Cluster, members []string, check model.Check) model.Check {
	return func(c *model.Cluster) error {
		err := check(c)
		if err == nil {
			return nil
		}

		_, unread := c.MemberNames()

		// A roll evacuates one member after the other, so the last is the one that can be left.
		for _, member := range slices.Backward(members) {
			listed := c.Members[member].Status == model.Evacuated
			if listed || unread != nil && evacuatedBefore(p, planned, member) {
				return fmt.Errorf("%w. %s", err, waysOn(member, listed, p.Resumed()))
			}
		}

		return err
	}
}

// waysOn says that member is Evacuated, as listed, or may be, and both ways on: once the other members are back, and without one that is lost. unfinished says that an operation has to be resumed or abandoned for them.
func waysOn(member string, listed, unfinished bool) string {
	status, resume, abandon := "may still be", "start this again", ""
	if listed {
		status = "is still"
	}

	if unfinished {
		resume, abandon = "go on with virga operation resume", "virga operation abandon, then "
	}

	return fmt.Sprintf("%s %s Evacuated. Once the other members are back, %s. When one of them is lost for good, run %sincus cluster restore <remote>:%s, then virga cluster remove <lost member>", member, status, resume, abandon, member)
}

// othersUp holds when every member but member is Online and ready by its own API, since Incus can list one Online that is gone or still booting.
func othersUp(member string) model.Check {
	return eachMember(func(c *model.Cluster, name string) error {
		if name == member {
			return nil
		}

		err := online(c, name)
		if err != nil {
			return err
		}

		return NodeReady(name)(c)
	})
}

// gateLinstor refuses a cluster on LINSTOR unless the linstor module is among p's modules.
func gateLinstor(p *plan.Plan) {
	if slices.ContainsFunc(plan.Hooks[module.Module](p), func(m module.Module) bool { return m.Name() == linstorModule }) {
		return
	}

	p.Gate("no node runs "+linstorApplication, noLinstor)
}

// noLinstor holds when no node that was read and has a say has the application incus-linstor.
func noLinstor(c *model.Cluster) error {
	read := withSay(c, From(c).Nodes)

	var nodes []string

	for _, name := range slices.Sorted(maps.Keys(read)) {
		_, ok := read[name].Applications[linstorApplication]
		if ok && read[name].Unread == "" {
			nodes = append(nodes, name)
		}
	}

	if len(nodes) == 0 {
		return nil
	}

	verb := "run"
	if len(nodes) == 1 {
		verb = "runs"
	}

	return fmt.Errorf("%s %s %s, and this Virga has no linstor module to wait for its replicas, so nothing would wait for Synced before the next member goes down", strings.Join(nodes, ", "), verb, linstorApplication)
}

// hasStatus holds when member is a member with status.
func hasStatus(member string, status model.MemberStatus) model.Check {
	return func(c *model.Cluster) error {
		m, err := memberOf(c, member)

		switch {
		case err != nil:
			return err
		case m.Status != status:
			return fmt.Errorf("%s is %s, not %s", member, m.Status, status)
		}

		return nil
	}
}

// Rebooted returns the check that passes when member booted again since the
// model planned. Use it as the Done of a step or in a wait, with the model that
// the plan is built from as planned.
//
// The check compares the boot id of the node in the two models. If one of the
// models has no boot id for the node, it compares the boot times. It then
// passes only when the earliest moment at which the node can have booted is
// after the latest such moment in planned. It fails when the node of member
// wasn't read.
//
// Rebooted reads planned when you call it, and it panics when planned has no
// part of this module.
func Rebooted(planned *model.Cluster, member string) model.Check {
	before := From(planned).Nodes[member]

	return func(c *model.Cluster) error {
		n, err := readOf(c, member)
		if err != nil {
			return err
		}

		if before.BootID != "" && n.BootID != "" {
			if n.BootID == before.BootID {
				return fmt.Errorf("%s hasn't booted again: it is in boot %s, as the plan saw it", member, n.BootID)
			}

			return nil
		}

		earliest := n.Booted.Add(-time.Duration(n.BootSpread) * time.Second)
		if !earliest.After(before.Booted) {
			return fmt.Errorf("%s hasn't booted again: it booted between %s and %s, and the plan saw it boot at %s", member, earliest.Format(time.RFC3339), n.Booted.Format(time.RFC3339), before.Booted.Format(time.RFC3339))
		}

		return nil
	}
}

// back holds when member's node was read and is ready, and member is Online or Evacuated.
func back(member string) model.Check {
	return func(c *model.Cluster) error {
		err := NodeReady(member)(c)
		if err != nil {
			return err
		}

		m, err := memberOf(c, member)

		switch {
		case err != nil:
			return err
		case m.Status != model.Online && m.Status != model.Evacuated:
			return fmt.Errorf("%s is %s: %s", member, m.Status, m.Message)
		}

		return nil
	}
}
