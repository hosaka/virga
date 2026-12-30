package incusos

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
)

// stageDeadline is how long a member's check may take, its downloads included.
var stageDeadline = 30 * time.Minute

// The last statuses of a check that finished, incus-osd's internal/update/update.go at f64ffc4: one that staged nothing, and one that staged a release.
const (
	checkCompleted = "OS update check completed"
	checkStaged    = " has been updated to version "
)

// The statuses a check may still be running under, whole or by their beginnings, incus-osd's internal/update/update.go at f64ffc4.
var (
	runningStatuses = []string{"Checking for Secure Boot updates", "Secure Boot update check completed", "Checking for application updates", "Application update check completed", "Checking for OS updates"}
	// The application failures a check goes on past, and the scheduler's skip, which can overwrite a running check's status.
	runningPrefixes = []string{"Failed to check for update for application '", "Failed to reload application", "Failed to load application", "Failed to start application", "Skipping update check outside of maintenance window"}
)

// stageOnlyHint ends why what the provider offers isn't known.
const stageOnlyHint = ". With --stage-only the update stages what it offers, and a new virga incusos update rolls it"

// The gate on the members that a module couldn't tell of when the update was planned, and the postcondition on every member.
const (
	rebootsKnown = "whether each member has to reboot is known"
	noneLeft     = "no member is left to reboot"
)

// knownWithin is how long that gate rides out what one observation can miss on a cluster that is well.
const knownWithin = 10 * time.Second

// pinnedHint ends why a virtual cluster has no target.
const pinnedHint = ". A virtual cluster stays on its release until a test offers it another one with c.Offer. virga incusos update --help shows such a test"

// UpdateArgs are the arguments of the operation [Update], which is the command
// virga incusos update. The hooks of an update get them.
type UpdateArgs struct {
	// StageOnly is true when the update stages the release on every member
	// and reboots none. It is the flag --stage-only.
	StageOnly bool `flag:"stage-only" help:"Stage the release on every member, and reboot none"`
}

// Updater is a module that takes part in an update. Virga calls the three
// methods when it builds the plan of [Update]. Each method adds entries to the
// plan p at one place of the update, with the methods of [plan.Plan]. c is the
// model that the plan is built from.
//
// An update has two parts. In the first part, the stage, each member checks for
// updates, which downloads the new release and stages it. In the second part
// the members reboot, one at a time. A module that has work around each reboot
// also implements [Rebooter].
type Updater interface {
	// BeforeStaging adds what the module does once, before the check of the
	// first member. Virga calls it with --stage-only too, and also when
	// every member staged the release already. Virga doesn't call it when
	// the update has nothing to do, and when a gate refuses the update
	// because it has no release to bring the members to.
	BeforeStaging(p *plan.Plan, c *model.Cluster, a UpdateArgs)

	// BeforeCheck adds what the module does before member checks for
	// updates. Virga calls it for each member that didn't stage the release
	// yet. If Virga doesn't know which release the update brings, that is
	// every member.
	BeforeCheck(p *plan.Plan, c *model.Cluster, a UpdateArgs, member string)

	// BeforeFirstReboot adds what the module does once, after the stage and
	// before the reboot of the first member. Virga doesn't call it with
	// --stage-only, and when the update reboots no member.
	BeforeFirstReboot(p *plan.Plan, c *model.Cluster, a UpdateArgs)
}

// Orderer is a module that needs an update to reboot the members in a certain
// order.
//
// Without an Orderer, the members that have no vote in the database of the
// cluster reboot first, then the members with a vote, and the database leader
// last. Virga moves a member in that order only where a constraint of an
// Orderer needs it. If the constraints of all modules can't hold together, a
// gate refuses the update.
type Orderer interface {
	// MemberOrder returns the constraints of the module on the members of
	// the model c. Each plan.Before says that one member reboots before
	// another member, and why.
	//
	// If the module can't tell all of its constraints from c, it also
	// returns an error that says why. A gate then refuses the update with
	// that error, and Virga adds that the user can run the update again.
	MemberOrder(c *model.Cluster) ([]plan.Before, error)
}

// RebootRequirer is a module that can need the reboot of a member in an update
// although the member runs the new release already. An update alone reboots
// only the members that don't run the release.
type RebootRequirer interface {
	// NeedsReboot reports whether an update to release must reboot member,
	// whatever release member runs. release is "" when the update has no
	// release to bring the members to.
	//
	// The two results have three meanings:
	//
	//   - true means that member must reboot. The error can say why, for
	//     the summary of the plan. Wrap the error with WaitsFor when no
	//     update can do this reboot before a condition holds.
	//   - false and nil mean that the module needs no reboot of member.
	//   - false and an error mean that the module can't tell. The error
	//     says why, and what the user must bring back first. Virga adds how
	//     to go on.
	//
	// Virga asks when it builds the plan, and the model c of that moment
	// alone decides which members the update reboots. If the module
	// couldn't tell about a member there, a gate asks again on newer
	// models, and it refuses the update when the module still can't tell or
	// now needs the reboot. A postcondition asks about every member at the
	// end. The State of those later models has no Offers.
	NeedsReboot(c *model.Cluster, member, release string) (needed bool, why error)
}

// Update is the operation that updates IncusOS on every member, one member at a
// time. It is the command virga incusos update.
//
// The update has two parts. In the stage, each member checks for updates, which
// updates its applications at once and stages the new release of IncusOS. Then
// each member that doesn't run the release reboots, as [Reboot] does it. With
// StageOnly in the arguments, the update ends after the stage. [Target] returns
// the release that the update brings the members to.
//
// A module takes part in the update with [Updater], [Orderer] and
// [RebootRequirer], and in each reboot with [Rebooter] and [Evacuator].
//
// A test in your virga/ directory runs the operation with an intent, which is
// the operation with its arguments. An environment stays on the release that it
// was installed with, so the test first offers it another one:
//
//	c.Offer(t, "202612240411")
//	c.Do(t, incusos.Update.With(incusos.UpdateArgs{}))
var Update = op.New(updateSpec)

// updateSpec is what declares Update: its help and its plan.
var updateSpec = op.Spec[UpdateArgs]{
	Name:    "update",
	Summary: "Update IncusOS on every member, one member at a time",
	Description: `Update IncusOS on every member, one member at a time. The first part of the update
stages the new release: every member downloads it, and starts it at its next reboot.
This restarts Incus on the member. The second part reboots the members. While a member
reboots, its instances run on another member or are stopped.

Virga updates to the newest release on the channel that the members follow. It reads
that from the index of the server that they get their updates from. If every member has
already staged one release, and a member doesn't run it yet, Virga updates to that
release.

Part one, the stage:
  - Each member that hasn't staged the release checks for updates, one after the other
    (POST /1.0/system/update/:check on its IncusOS API).
  - IncusOS updates the member's applications at once, which restarts its Incus, and
    stages the release.
  - Until every member runs the same version of Incus, those with the older version have
    the status Blocked. The stage ends when every member is Online again.
  - With --stage-only the update ends here.

Part two, the reboots:
  - Each member that doesn't run the release reboots, one after the other, as with
    virga incusos reboot. A module can ask for the reboot of other members too.
  - Members without a vote in the cluster's database go first, then those with one, and
    the database leader goes last. A module can put members in another order.
  - If a member starts another release than the new one, the update stops there.
  - The update ends when every member can reach every other member.

The update is refused before it changes anything if:
  - no release is on the members' channel
  - a member runs a newer release than the newest one on the channel, because IncusOS
    doesn't install an older release
  - a module can't tell whether a member has to reboot
  - Virga can't tell which release is offered, because the members' provider isn't images,
    they name no channel, or the index can't be read or verified

If Virga can't tell which release is offered, --stage-only still works. Every member
checks for updates, and Virga waits until the checks end. Then run virga incusos update
again to reboot the members into the release that they staged.

Virtual clusters:
A virtual cluster stays on the release that it was installed with, until a test offers it
another one. So without such a test this command is refused on an environment. To try a
release before you update a real cluster, add a test like this to virga/, and import
hosaka.cc/virga/incusos there:

    func TestUpdate(t *testing.T) {
    	c := harness.Start(t, setup, cluster.Clustered, nil)

    	c.Offer(t, "202612240411")
    	c.Do(t, incusos.Update.With(incusos.UpdateArgs{}))
    	c.Check(t, cluster.Healthy)
    }

c.Offer names the release to update to. It must be the newest one on its channel, or one
that Virga downloaded while it was the newest. VIRGA_RELEASE names the one to start from:

    VIRGA_RELEASE=202612192303 virga test -- -run TestUpdate`,
	Examples: []string{"virga incusos update --cluster home --dry-run", "virga incusos update --cluster home", "virga incusos update --cluster home --stage-only", "virga incusos update --cluster home --detach"},
	Observe:  ObserveOffers,
	Plan:     planUpdate,
	TakesPart: func(m module.Module) bool {
		_, updater := m.(Updater)
		_, orderer := m.(Orderer)
		_, requirer := m.(RebootRequirer)

		return updater || orderer || requirer || takesPartInReboot(m)
	},
}

// planUpdate stages the target on each member that hasn't and, unless a.StageOnly, rolls the members toReboot names, ending at one that boots another release.
func planUpdate(p *plan.Plan, c *model.Cluster, a UpdateArgs) {
	release, unknown, targetErr := Target(c)
	if unknown && a.StageOnly {
		targetErr = nil
	}

	order, orderErr := rollOrder(p, c)
	rolled, untold, rolledErr := toReboot(p, c, order, release)
	nothingToDo := upToDate(c, release) && len(rolled) == 0
	evacuated := slices.DeleteFunc(slices.Clone(order), func(name string) bool { return !EvacuationBegan(p, name) })

	p.Gate("every member is online, answers on its IncusOS API and is ready", unreadInReboot(p, order, orWayOut(p, c, evacuated, membersReady(p))))
	p.Gate("the members agree on provider and channel", agree)
	p.Gate("no member is evacuated", unreadInReboot(p, order, noneEvacuated(p)))
	p.Gate("the provider offers a release", func(*model.Cluster) error { return targetErr })

	// --stage-only reboots no one, so there it matters only where the plan has nothing to do. A resume's first run got past the gate.
	if rolledErr != nil && (nothingToDo || !a.StageOnly) && !p.Resumed() {
		within := knownWithin
		if orderErr != nil {
			within = 0 // this plan stays without an order
		}

		p.GateWithin(rebootsKnown, within, knownToStay(p, untold, release))

		// A reason that both have is given once.
		if orderErr != nil && orderErr.Error() == rolledErr.Error() {
			orderErr = model.Unjudged(orderErr, rebootsKnown)
		}
	}

	p.Gate("the order among members holds", func(*model.Cluster) error { return orderErr })
	gateLinstor(p)
	p.Gate("no member reboots by itself after an update", noAutoReboot)

	// A target its gate refuses leaves nothing to plan after the gates.
	if targetErr != nil {
		return
	}

	switch {
	case nothingToDo && rolledErr == nil:
		p.Note(onNewest(c, release) + ", nothing to update")
	case nothingToDo:
		p.Note(onNewest(c, release))
	default:
		summarize(p, c, a, rolled, release)
		p.Section("stage " + cmp.Or(release, "the newest release"))

		for _, h := range plan.Hooks[Updater](p) {
			h.BeforeStaging(p, c, a)
		}
	}

	stage(p, c, a, release)

	if a.StageOnly {
		if release == "" {
			p.Post("the members staged one release", oneStaged)
		} else {
			p.Post("every member staged "+release, eachMember(func(c *model.Cluster, name string) error { return stagedOn(c, name, release) }))
		}

		p.Post("every member is online", allOnline)

		return
	}

	if len(rolled) > 0 {
		p.Summary(rollSummary(p, rolled))
		p.Section("before the first reboot")

		for _, h := range plan.Hooks[Updater](p) {
			h.BeforeFirstReboot(p, c, a)
		}
	}

	for i, name := range rolled {
		p.Section(name)
		rebootEntries(p, c, RebootArgs{Member: name, rolled: true, later: rolled[i+1:]})
		p.Wait(plan.Wait{Name: name + " runs " + release, Check: bootedTarget(c, name, release), Deadline: rebootDeadline, OnFailure: startsOver})
	}

	if len(rolled) > 0 {
		p.Section("after the last reboot")
		p.Wait(lastWait("every member runs " + release))
	}

	p.Post("every member runs "+release, eachMember(func(c *model.Cluster, name string) error { return runs(c, name, release) }))
	p.Post("every member is online", allOnline)

	if len(plan.Hooks[RebootRequirer](p)) > 0 {
		p.Post(noneLeft, noneLeftToReboot(p, release))
	}
}

// summarize says which releases an update of c to release, "" when unknown, brings the members from and to, and what reboots one that runs release already.
func summarize(p *plan.Plan, c *model.Cluster, a UpdateArgs, rolled []string, release string) {
	if a.StageOnly {
		behind := slices.DeleteFunc(slices.Sorted(maps.Keys(c.Members)), func(name string) bool { return release != "" && Staged(c, name) == release })
		if len(behind) == 0 {
			p.Summary("every member has staged IncusOS " + release + " already, and no member is rebooted")
		} else {
			p.Summary(fmt.Sprintf("stages %s on %s and reboots no member", staging(c, release), strings.Join(behind, ", ")))
		}

		return
	}

	on := map[string][]string{} // the members to update, by the release they run

	for _, name := range slices.Sorted(slices.Values(rolled)) {
		if runs(c, name, release) == nil {
			text := fmt.Sprintf("%s runs %s already and has to reboot", name, release)

			_, why := needsReboot(p, c, name, release)
			if len(why) > 0 {
				text += ": " + join(why...).Error()
			}

			p.Summary(text)

			continue
		}

		from := From(c).Nodes[name].Release
		on[from] = append(on[from], name)
	}

	for _, from := range slices.Sorted(maps.Keys(on)) {
		p.Summary(fmt.Sprintf("IncusOS goes from %s to %s on %s", from, release, strings.Join(on[from], ", ")))
	}
}

// staging names release, or what a member's provider is asked for while no release is known.
func staging(c *model.Cluster, release string) string {
	channel := From(c).Nodes[membersRead(c)[0]].Update.Channel

	switch {
	case release != "":
		return "IncusOS " + release
	case channel == "":
		return "the newest IncusOS its provider has"
	default:
		return "the newest IncusOS on channel " + channel
	}
}

// rollSummary says in which order the members rolled reboot, those whose reboot an earlier run finished apart.
func rollSummary(p *plan.Plan, rolled []string) string {
	over := func(name string) bool { return RebootOver(p, name) }
	left := slices.DeleteFunc(slices.Clone(rolled), over)
	done := slices.DeleteFunc(slices.Clone(rolled), func(name string) bool { return !over(name) })

	var text string

	switch len(left) {
	case 0:
		return "reboots no other member"
	case 1:
		text = fmt.Sprintf("reboots %s alone", left[0])
	default:
		text = "reboots one member at a time: " + strings.Join(left, ", ")
	}

	if len(done) > 0 {
		text += ". An earlier run did " + strings.Join(done, ", ")
	}

	return text
}

// onNewest says that every member of c runs release, the newest on their channel.
func onNewest(c *model.Cluster, release string) string {
	return fmt.Sprintf("every member runs %s, the newest on %s", release, From(c).Nodes[membersRead(c)[0]].Update.Channel)
}

// toReboot are the members of order the roll reboots: each that doesn't run release, and each that a module needs rebooted all the same. untold are those of the others that a module can't tell of, and unknown is why.
func toReboot(p *plan.Plan, c *model.Cluster, order []string, release string) (rolled, untold []string, unknown error) {
	var reasons []error

	for _, name := range order {
		needed, why := needsReboot(p, c, name, release)

		switch {
		case needed || runs(c, name, release) != nil:
			rolled = append(rolled, name)
		case len(why) > 0:
			untold, reasons = append(untold, name), append(reasons, why...)
		}
	}

	return rolled, untold, runAgain(joinOnce(reasons))
}

// needsReboot reports whether a module needs member rebooted, with why where one says it, or why modules can't tell.
func needsReboot(p *plan.Plan, c *model.Cluster, member, release string) (needed bool, why []error) {
	var unknown []error

	for _, h := range plan.Hooks[RebootRequirer](p) {
		needs, err := h.NeedsReboot(c, member, release)
		needed = needed || needs

		switch {
		case err == nil:
		case needs:
			why = append(why, err)
		default:
			unknown = append(unknown, err)
		}
	}

	if needed {
		return true, why
	}

	return false, unknown
}

// WaitsFor returns the error why with a condition that the next update waits
// for. A [RebootRequirer] wraps its reason with WaitsFor when a member has to
// reboot and no update can reboot it before condition holds.
//
// condition is a phrase that follows the word "once", such as "a release has
// the satellite 1.36.0 or a newer one". Where Virga tells the user how the
// update goes on, it adds "once" and the condition. The result has the text of
// why, and errors.Is and errors.As find why in it.
func WaitsFor(why error, condition string) error {
	return waiting{error: why, condition: condition}
}

// waiting is an error with what an update that takes it away waits for.
type waiting struct {
	error

	condition string
}

// Unwrap is the error alone.
func (w waiting) Unwrap() error {
	return w.error
}

// nextUpdate is err with way, which says how the update after this one goes on, and with what that one waits for first.
func nextUpdate(err error, way string) error {
	first, waits := errors.AsType[waiting](err)
	if waits {
		way += " once " + first.condition
	}

	return fmt.Errorf("%w. %s", err, way)
}

// leftToReboot is why members have to reboot on c in an update to release, each as said of it and why, and why that isn't known of others.
func leftToReboot(p *plan.Plan, c *model.Cluster, members []string, release, said string) (left, unknown error) {
	var needing, reasons []error

	for _, name := range members {
		needed, why := needsReboot(p, c, name, release)

		switch {
		case !needed:
			reasons = append(reasons, why...)
		case len(why) == 0:
			needing = append(needing, fmt.Errorf("%s %s", name, said))
		default:
			needing = append(needing, fmt.Errorf("%s %s: %w", name, said, join(why...)))
		}
	}

	return join(needing...), joinOnce(reasons)
}

// knownToStay holds when none of members has to reboot. It won't recover once one has to, since p has no reboot of it.
func knownToStay(p *plan.Plan, members []string, release string) model.Check {
	return func(c *model.Cluster) error {
		_, err := c.MemberNames()
		if err != nil {
			return err
		}

		left, unknown := leftToReboot(p, c, members, release, "has to reboot, which this update was planned without")
		if left != nil {
			return model.WontRecover(runAgain(left))
		}

		return runAgain(unknown)
	}
}

// noneLeftToReboot holds when no member has to reboot in an update to release. One that has to may be on its way down, so waiting can help.
func noneLeftToReboot(p *plan.Plan, release string) model.Check {
	return func(c *model.Cluster) error {
		members, err := c.MemberNames()
		if err != nil {
			return err
		}

		left, unknown := leftToReboot(p, c, members, release, "has to reboot")
		if left != nil {
			left = nextUpdate(left, "The next update does that")
		}

		return join(left, unknown)
	}
}

// runAgain is err with how a refused update goes on, waiting on the gate that err waits on. nil when err is nil.
func runAgain(err error) error {
	if err == nil {
		return nil
	}

	again := nextUpdate(err, "Run the update again")

	gate, unjudged := model.WaitsOn(err)
	if unjudged {
		return model.Unjudged(again, gate)
	}

	return again
}

// joinOnce is join with each text once, which waits on another gate when every one of errs waits on that one.
func joinOnce(errs []error) error {
	var (
		once         []error
		texts, gates []string
	)

	for _, err := range errs {
		if err == nil || slices.Contains(texts, err.Error()) {
			continue
		}

		gate, _ := model.WaitsOn(err)
		once, texts, gates = append(once, err), append(texts, err.Error()), append(gates, gate)
	}

	err := join(once...)
	if len(slices.Compact(gates)) == 1 && gates[0] != "" {
		return model.Unjudged(err, gates[0])
	}

	return err
}

// missedError is a check's failure on a model that a resume fails on again, since a member of it is past the update's target or has to boot once more.
type missedError struct {
	error

	startOver string // how the next update is reached from that model
}

// Unwrap gives the check's failure.
func (e missedError) Unwrap() error {
	return e.error
}

// startsOver is how a wait goes on that failed with a missedError, "" after any other report.
func startsOver(report error) string {
	missed, ok := errors.AsType[missedError](report)
	if !ok {
		return ""
	}

	return missed.startOver + ", which brings every member to the newest release"
}

// missed is err as a missedError on c, in an update planned from planned. A member whose restore is left is brought back first, since no update starts with one Evacuated.
func missed(planned, c *model.Cluster, err error) error {
	var first []string

	for _, name := range slices.Sorted(maps.Keys(c.Members)) {
		switch {
		case c.Members[name].Status != model.Evacuated:
		case Rebooted(planned, name)(c) == nil:
			first = append(first, "incus cluster restore <remote>:"+name)
		default:
			first = append(first, "virga incusos reboot "+name+" once every other member is Online")
		}
	}

	return missedError{err, StartOverAdvice(c, first...)}
}

// StartOverAdvice returns the sentence that tells the user to give an update up
// and to start a new one, such as "Run virga operation abandon and the update
// again". first are the commands that the user must run between the two, and
// the sentence names them in that order.
//
// StartOverAdvice puts virga incusos update --stage-only after first when a new
// update of c has no release to bring the members to. That is so when the
// provider of the members doesn't say what it offers, unless every member
// staged the same release and one of them doesn't run it yet.
func StartOverAdvice(c *model.Cluster, first ...string) string {
	read := membersRead(c)
	if len(read) > 0 {
		_, staged := stagedByAll(c, read)
		if !staged && neverSaid(From(c).Nodes[read[0]]) != "" {
			first = append(first, "virga incusos update --stage-only")
		}
	}

	if len(first) == 0 {
		return "Run virga operation abandon and the update again"
	}

	return fmt.Sprintf("Run virga operation abandon, then %s, then the update again", strings.Join(first, ", then "))
}

// bootedTarget holds when member runs release. It won't recover once member is read running another.
func bootedTarget(planned *model.Cluster, member, release string) model.Check {
	return func(c *model.Cluster) error {
		n, err := readOf(c, member)
		if err != nil {
			return err
		}

		if n.Release != release {
			err = fmt.Errorf("%s booted %s, not %s. IncusOS may have staged a newer release mid-roll, or the older image was picked at the boot menu", member, n.Release, release)

			return model.WontRecover(missed(planned, c, err))
		}

		return nil
	}
}

// upToDate reports whether every member runs release and has staged no other.
func upToDate(c *model.Cluster, release string) bool {
	return eachMember(func(c *model.Cluster, name string) error {
		return errors.Join(runs(c, name, release), stagedOn(c, name, release))
	})(c) == nil
}

// stage checks each member that hasn't staged release, every member when release is unknown, then waits until every member is online but one whose evacuation an earlier run began.
func stage(p *plan.Plan, c *model.Cluster, a UpdateArgs, release string) {
	var checked bool

	members := slices.Sorted(maps.Keys(c.Members))
	rebooted := slices.ContainsFunc(members, func(name string) bool { return RebootBegan(p, name) })
	wayOn := func(report error) string {
		way := startsOver(report)
		if way == "" || rebooted {
			return way
		}

		return "No member was rebooted. " + way
	}

	for _, name := range members {
		if release != "" && Staged(c, name) == release {
			continue
		}

		for _, h := range plan.Hooks[Updater](p) {
			h.BeforeCheck(p, c, a, name)
		}

		p.Step(checkStep(c, name, release))

		if release == "" {
			p.Wait(plan.Wait{Name: name + " finished its check", Check: checkFinished(c, name), Deadline: stageDeadline})
		} else {
			p.Wait(plan.Wait{Name: name + " staged " + release, Check: hasStaged(c, name, release), Deadline: stageDeadline, OnFailure: wayOn})
		}

		checked = true
	}

	if checked {
		p.Note("Incus restarts on each member as its check updates it, and the members behind are Blocked until the last one is staged")
		p.Wait(plan.Wait{Name: "every member is online", Check: onlineOrEvacuatedEarlier(p), Deadline: rebootDeadline})
	}
}

// Target returns the release that an update brings every member of c to.
//
// If every member that was read staged the same release, and one of them
// doesn't run it yet, that release is the target. Otherwise the target is the
// newest release that the provider of the members offers on their channel, as
// [Offered] returns it.
//
// If there is no target, release is "" and err says why. unknown is true when
// the reason is that Virga doesn't know what the provider offers: the provider
// isn't images, the members name no channel, or the offer wasn't read. An
// update with --stage-only works all the same then. unknown is false for every
// other reason: no member was read, the members don't follow the same provider
// and channel, the provider has no release on the channel, or a member runs a
// newer release than the offered one.
//
// Only a model that [ObserveOffers] read into has the offers. That is the model
// that [Update] builds its plan from, and the model of the statuses of incusos
// and linstor. On any other model, Target finds a release only when the members
// staged one.
//
// err is for the plan of an update, so it can end with advice on how to go on.
// [NextUpdate] names the same release with a text for a status.
func Target(c *model.Cluster) (release string, unknown bool, err error) {
	t := targetOf(c)
	if t.why != "" {
		return "", t.unknown, errors.New(t.why + t.advice)
	}

	return t.release, false, nil
}

// updateTarget is what an update brings the members to: its release, or why it has none.
type updateTarget struct {
	release string
	why     string // why there is no release, without advice
	advice  string // what a plan says after why
	unknown bool   // whether why is that Virga doesn't know what the provider offers
	status  string // what a status says in place of why, "" where it says why
}

// targetOf is the target of an update of c, which Target gives to a plan and NextUpdate to a status.
func targetOf(c *model.Cluster) updateTarget {
	s := From(c)

	read := membersRead(c)
	if len(read) == 0 {
		t := updateTarget{why: "Virga couldn't read the IncusOS API of any member"}

		_, err := c.MemberNames()
		if errors.Is(err, model.ErrNoCluster) {
			t.status = "not known, no cluster is formed"
		}

		return t
	}

	err := agree(c)
	if err != nil {
		return updateTarget{why: err.Error(), status: "not known, " + apart(c, read)}
	}

	staged, ok := stagedByAll(c, read)
	if ok {
		return updateTarget{release: staged}
	}

	n := s.Nodes[read[0]]
	url, channel := serverURL(n), n.Update.Channel
	offer, found := Offered(c)

	t := updateTarget{why: neverSaid(n), advice: stageOnlyHint + virtualHint(s), unknown: true}

	switch {
	case t.why != "":
	case !found:
		t.why = fmt.Sprintf("Virga didn't read what %s offers on channel %s", url, channel)
		t.status = "not known, Virga didn't read what the images server offers on the channel " + channel
	case offer.Unread != "":
		t.why = fmt.Sprintf("the index at %s couldn't be read when the update began: %s", url, offer.Unread)
		t.status = "not known, the images server wasn't read"
	case offer.Release == "":
		t.why = fmt.Sprintf("%s has no release on the members' channel %s, so there is no update", url, channel)
		t.advice, t.unknown = virtualHint(s), false
		t.status = "none, the images server has no release on the channel " + channel
	default:
		t = offeredTarget(c, read, offer)
	}

	return t
}

// offeredTarget is the release that o has, unless a member of read runs a newer one, since IncusOS installs no older one.
func offeredTarget(c *model.Cluster, read []string, o Offer) updateTarget {
	var newer, running []string

	for _, name := range read {
		release := From(c).Nodes[name].Release
		// Releases are timestamps of one width, so they compare as strings.
		if release > o.Release {
			newer = append(newer, fmt.Sprintf("%s (%s)", name, release))
			running = append(running, name+" runs "+release)
		}
	}

	if len(newer) == 0 {
		return updateTarget{release: o.Release}
	}

	return updateTarget{
		why:    fmt.Sprintf("the provider offers %s on channel %s, older than what runs on %s, and IncusOS installs no older release, so no update brings every member to it", o.Release, o.Channel, strings.Join(newer, ", ")),
		status: fmt.Sprintf("none, %s, newer than the offered %s", strings.Join(running, " and "), o.Release),
	}
}

// neverSaid is why what n's provider offers is never known, "" where its index says it.
func neverSaid(n Node) string {
	switch {
	case n.Provider.Name != imagesProvider:
		return fmt.Sprintf("provider %s doesn't say what it offers", n.Provider.Name)
	case n.Update.Channel == "":
		return "the members name no channel, and IncusOS takes a release of any, so Virga can't tell what the provider offers"
	default:
		return ""
	}
}

// virtualHint is how a virtual cluster gets a release to update to, "" for a real one.
func virtualHint(s *State) string {
	if s.Virtual {
		return pinnedHint
	}

	return ""
}

// membersRead are the members whose nodes were read, by name.
func membersRead(c *model.Cluster) []string {
	return slices.DeleteFunc(slices.Sorted(maps.Keys(c.Members)), func(name string) bool {
		_, err := readOf(c, name)

		return err != nil
	})
}

// stagedByAll is the release every member read has staged, when one of them doesn't run it yet.
func stagedByAll(c *model.Cluster, read []string) (string, bool) {
	staged := Staged(c, read[0])
	behind := false

	for _, name := range read {
		if Staged(c, name) != staged {
			return "", false
		}

		behind = behind || From(c).Nodes[name].Release != staged
	}

	return staged, behind
}

// agree holds when the members read agree on provider, server URL and channel, and names two that differ when they don't.
func agree(c *model.Cluster) error {
	s := From(c)
	read := membersRead(c)

	for _, name := range read {
		if follows(s.Nodes[name]) != follows(s.Nodes[read[0]]) {
			return fmt.Errorf("%s follows %s and %s follows %s", read[0], follows(s.Nodes[read[0]]), name, follows(s.Nodes[name]))
		}
	}

	return nil
}

// follows is the node's provider, server URL and channel.
func follows(n Node) string {
	return fmt.Sprintf("channel %s of provider %s at %s", n.Update.Channel, n.Provider.Name, serverURL(n))
}

// rollOrder is the members in the order they reboot, and why the hooks' constraints can't hold together, when they reboot in the preferred order, or why a hook can't tell all of its own.
func rollOrder(p *plan.Plan, c *model.Cluster) ([]string, error) {
	var others, voters, leader []string

	for _, name := range slices.Sorted(maps.Keys(c.Members)) {
		roles := c.Members[name].Roles

		switch {
		case slices.Contains(roles, "database-leader"):
			leader = append(leader, name)
		case slices.Contains(roles, "database"):
			voters = append(voters, name)
		default:
			others = append(others, name)
		}
	}

	preferred := slices.Concat(others, voters, leader)

	var (
		constraints []plan.Before
		unknown     []error
	)

	for _, h := range plan.Hooks[Orderer](p) {
		before, err := h.MemberOrder(c)
		constraints, unknown = append(constraints, before...), append(unknown, err)
	}

	order, err := plan.Order(preferred, constraints)
	if err != nil {
		return preferred, err
	}

	return order, runAgain(join(unknown...))
}

// checkName is the name of the step that checks member for updates.
func checkName(member string) string {
	return "check " + member
}

// CheckBegan reports whether an earlier run of the operation of p began the
// step that has member check for updates. It reports false in the first run of
// an operation.
func CheckBegan(p *plan.Plan, member string) bool {
	return p.Began(checkName(member))
}

// checkStep checks member for updates, done once it has staged release, or a check since planned is running or, with release unknown or a later one staged, has finished.
func checkStep(planned *model.Cluster, member, release string) plan.Step {
	before := lastCheck(planned, member)

	return plan.Step{
		Name: checkName(member),
		Say:  fmt.Sprintf("check %s for updates with POST /1.0/system/update/:check on its IncusOS API, which updates its applications at once and stages the OS", member),
		Do: func(ctx context.Context, a *plan.Action) error {
			return post(ctx, a, planned, member, "/1.0/system/update/:check")
		},
		Done: func(c *model.Cluster) error {
			n, err := readOf(c, member)

			switch {
			case err != nil:
				return err
			case release != "" && Staged(c, member) == release:
				return nil
			case !n.Update.LastCheck.After(before):
				return fmt.Errorf("%s hasn't begun a check since the plan read it", member)
			case ended(n, before) && (!finished(n.Update.Status) || Staged(c, member) < release):
				return endedOn(member, n)
			}

			return nil
		},
	}
}

// hasStaged holds when member has staged release. It won't recover once a check since planned has ended without it.
func hasStaged(planned *model.Cluster, member, release string) model.Check {
	before := lastCheck(planned, member)

	return func(c *model.Cluster) error {
		n, err := readOf(c, member)
		if err != nil {
			return err
		}

		staged := Staged(c, member)
		over := ended(n, before)

		switch {
		case staged == release:
			return nil
		case over && finished(n.Update.Status):
			err = fmt.Errorf("%s finished its check and staged %s, not %s", member, staged, release)
			if staged > release {
				err = missed(planned, c, err)
			}

			return model.WontRecover(err)
		case over:
			return model.WontRecover(endedOn(member, n))
		}

		return fmt.Errorf("%s has staged %s, its check says: %s", member, staged, n.Update.Status)
	}
}

// checkFinished holds once a check of member since planned has finished. It won't recover once one ended any other way.
func checkFinished(planned *model.Cluster, member string) model.Check {
	before := lastCheck(planned, member)

	return func(c *model.Cluster) error {
		n, err := readOf(c, member)
		if err != nil {
			return err
		}

		over := ended(n, before)

		switch {
		case over && finished(n.Update.Status):
			return nil
		case over:
			return model.WontRecover(endedOn(member, n))
		}

		return fmt.Errorf("%s has staged %s, its check says: %s", member, Staged(c, member), n.Update.Status)
	}
}

// lastCheck is when member's node last began a check in c, the zero time when it wasn't read.
func lastCheck(c *model.Cluster, member string) time.Time {
	return From(c).Nodes[member].Update.LastCheck
}

// ended reports whether n began a check after since that is over.
func ended(n Node, since time.Time) bool {
	switch {
	case !n.Update.LastCheck.After(since):
		return false
	case n.Update.InProgress != nil:
		return !*n.Update.InProgress
	default:
		return !checkUnderWay(n.Update.Status)
	}
}

// checkUnderWay reports whether a check may still be running under status.
func checkUnderWay(status string) bool {
	return slices.Contains(runningStatuses, status) || slices.ContainsFunc(runningPrefixes, func(prefix string) bool { return strings.HasPrefix(status, prefix) })
}

// endedOn says which status member's check ended on.
func endedOn(member string, n Node) error {
	if n.Update.Status == "" {
		return fmt.Errorf("%s's check ended with an empty status", member)
	}

	return fmt.Errorf("%s's check ended on: %s", member, n.Update.Status)
}

// finished reports whether status is the last of a check, which staged a release or found none.
func finished(status string) bool {
	return status == checkCompleted || strings.Contains(status, checkStaged)
}

// membersReady holds when each member was read and is ready, unless an earlier run began its reboot, and is Online, Evacuated, which another gate judges, Blocked once a stage began, or under a change an earlier run asked for.
func membersReady(p *plan.Plan) model.Check {
	return func(c *model.Cluster) error {
		staging, err := stageBegan(p, c)
		if err != nil {
			return err
		}

		return eachMember(func(c *model.Cluster, name string) error {
			err := NodeReady(name)(c)
			status := c.Members[name].Status

			switch {
			case err != nil && !RebootBegan(p, name):
				return err
			case status == model.Online, status == model.Evacuated, status == model.Blocked && staging, underWay(p, name, status):
				return nil
			}

			return fmt.Errorf("%s is %s: %s", name, status, c.Members[name].Message)
		})(c)
	}
}

// stageBegan reports whether an earlier run of p's operation began a member's check, or a member of c has staged a release it doesn't run.
func stageBegan(p *plan.Plan, c *model.Cluster) (bool, error) {
	members, err := c.MemberNames()

	return slices.ContainsFunc(members, func(name string) bool {
		_, staged := BootsAnother(c, name)

		return staged || CheckBegan(p, name)
	}), err
}

// noneEvacuated holds when no member is Evacuated but one an earlier run of p's operation evacuated.
func noneEvacuated(p *plan.Plan) model.Check {
	return eachMember(func(c *model.Cluster, name string) error {
		if c.Members[name].Status != model.Evacuated || evacuatedEarlier(p, c, name) {
			return nil
		}

		return fmt.Errorf("%s is Evacuated, as after a reboot that didn't finish. Finish it with virga incusos reboot %s", name, name)
	})
}

// onlineOrEvacuatedEarlier holds when every member is Online but one whose evacuation an earlier run of p's operation began.
func onlineOrEvacuatedEarlier(p *plan.Plan) model.Check {
	return eachMember(func(c *model.Cluster, name string) error {
		if evacuatedEarlier(p, c, name) {
			return nil
		}

		return online(c, name)
	})
}

// evacuatedEarlier reports whether member is Evacuated, or still Evacuating, and an earlier run of p's operation began its evacuation.
func evacuatedEarlier(p *plan.Plan, c *model.Cluster, member string) bool {
	status := c.Members[member].Status

	return (status == model.Evacuated || status == model.Evacuating) && EvacuationBegan(p, member)
}

// noAutoReboot holds when no member read has auto_reboot set, which reboots it unevacuated as soon as a check stages an update.
func noAutoReboot(c *model.Cluster) error {
	var members []string

	for _, name := range membersRead(c) {
		if From(c).Nodes[name].Update.AutoReboot {
			members = append(members, name)
		}
	}

	if len(members) == 0 {
		return nil
	}

	return fmt.Errorf("IncusOS on %s reboots by itself once it has staged an update, with no evacuation, and Virga doesn't change a node's update settings (auto_reboot in PUT /1.0/system/update)", strings.Join(members, ", "))
}

// oneStaged holds when every member was read and they staged one release.
func oneStaged(c *model.Cluster) error {
	members, err := c.MemberNames()
	if err != nil {
		return err
	}

	var said, releases []string

	for _, name := range members {
		_, err := readOf(c, name)
		if err != nil {
			return err
		}

		releases = append(releases, Staged(c, name))
		said = append(said, name+" has staged "+Staged(c, name))
	}

	slices.Sort(releases)

	if len(slices.Compact(releases)) > 1 {
		return errors.New(strings.Join(said, ", "))
	}

	return nil
}

// stagedOn holds when member was read and has staged release.
func stagedOn(c *model.Cluster, member, release string) error {
	_, err := readOf(c, member)
	if err != nil {
		return err
	}

	if Staged(c, member) != release {
		return fmt.Errorf("%s has staged %s", member, Staged(c, member))
	}

	return nil
}

// runs holds when member was read and runs release.
func runs(c *model.Cluster, member, release string) error {
	n, err := readOf(c, member)
	if err != nil {
		return err
	}

	if n.Release != release {
		return fmt.Errorf("%s runs %s", member, n.Release)
	}

	return nil
}

// allOnline holds when every member is Online.
func allOnline(c *model.Cluster) error {
	return eachMember(online)(c)
}

// online holds when member is Online.
func online(c *model.Cluster, member string) error {
	m := c.Members[member]
	if m.Status != model.Online {
		return fmt.Errorf("%s is %s: %s", member, m.Status, m.Message)
	}

	return nil
}

// eachMember holds when the members were read and check holds of each, and joins what it says of those it doesn't on one line, by name.
func eachMember(check func(c *model.Cluster, member string) error) model.Check {
	return func(c *model.Cluster) error {
		members, err := c.MemberNames()
		if err != nil {
			return err
		}

		errs := make([]error, len(members))
		for i, name := range members {
			errs[i] = check(c, name)
		}

		return join(errs...)
	}
}
