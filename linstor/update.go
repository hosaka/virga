package linstor

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"time"

	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
)

const (
	// stageDeadline is how long a member's check of the one application may take, its download included.
	stageDeadline = 30 * time.Minute

	// pinDeadline is how long pinning it again may take, which an interrupt doesn't cut short.
	pinDeadline = time.Minute
)

// pinName is the name of the gate on the pins.
const pinName = application + " is pinned on every member"

// The waits around the entries that upgrade the controller.
const (
	beforeUpgrade = "LINSTOR is in sync before its controller is upgraded"
	afterUpgrade  = "LINSTOR's controller runs the staged version"
)

// ControllerUpgrader is a module that installs a new version of the LINSTOR
// controller in virga incusos update. The linstor module doesn't upgrade the
// controller, because the repository decides where the controller runs.
//
// Implement ControllerUpgrader on a module of your own. The module needs
// nothing else to take part in the update. Without a ControllerUpgrader, an
// update that changes the version of LINSTOR stops before the first reboot. It
// goes on with virga operation resume after someone installed the new version
// of the controller.
type ControllerUpgrader interface {
	// UpgradeController adds to p the steps that bring the controller to
	// the version of the satellite that every member staged. The linstor
	// module calls it for every update that reboots a member, on a cluster
	// whose Incus uses a controller. The steps come after the steps that
	// stage the satellites and before the first reboot.
	//
	// The version isn't known when the plan is made, because the members
	// stage their satellites in earlier steps of the same plan. So the Do
	// of a step calls StagedVersion with the newest model of the run. That
	// model is the Earlier of the step's target, or c while the target has
	// none:
	//
	// 	newest := cmp.Or(a.Target.Earlier, c)
	// 	version, err := linstor.StagedVersion(newest)
	//
	// Give the step ControllerUpgraded as its Done and 5 minutes as its
	// Deadline. Virga doesn't run a step whose Done holds, so the step does
	// nothing when the controller has the version already. If an earlier
	// run was cut short, a resume runs the step again. The 5 minutes are
	// the time that the wait after the step gives the new controller to
	// answer.
	UpgradeController(p *plan.Plan, c *model.Cluster, a incusos.UpdateArgs)
}

var (
	_ incusos.Updater        = Module{}
	_ incusos.Orderer        = Module{}
	_ incusos.RebootRequirer = Module{}
	_ op.Through             = Module{}
)

// TakesPartThrough reports whether the module m takes part in the operation d
// through the linstor module. It reports true when d is [incusos.Update] and m
// is a [ControllerUpgrader]. Virga calls it to find the modules that work in an
// operation.
func (Module) TakesPartThrough(d op.Definition, m module.Module) bool {
	_, upgrades := m.(ControllerUpgrader)

	return upgrades && d == incusos.Update
}

// MemberOrder returns the order that the module needs for the reboots of an
// update, as pairs of members. Each member with LINSTOR storage comes before
// each member without it, and the member that the controller runs on comes
// after every other member with storage. A member has LINSTOR storage when its
// satellite has a storage pool.
//
// It returns an error when the lists of the controller weren't read, because
// only the lists say which member has storage.
func (Module) MemberOrder(c *model.Cluster) ([]plan.Before, error) {
	s := From(c)
	if s.Unread != "" {
		return nil, untoldWithoutLists(s)
	}

	stores := func(member string) bool { return len(s.Satellites[member].StoragePools) > 0 }

	var order []plan.Before

	for _, first := range slices.Sorted(maps.Keys(c.Members)) {
		if !stores(first) {
			continue
		}

		for _, then := range slices.Sorted(maps.Keys(c.Members)) {
			switch {
			case !stores(then):
				order = append(order, plan.Before{First: first, Then: then, Why: then + " has no LINSTOR storage"})
			case then == s.Controller.Member && then != first:
				order = append(order, plan.Before{First: first, Then: then, Why: then + " runs LINSTOR's controller"})
			}
		}
	}

	return order, nil
}

// NeedsReboot reports whether an update to release must reboot member for its
// satellite, also when the member runs the release already. It returns false
// and nil when the satellite needs no reboot, and when Incus uses no
// controller.
//
// It returns true, with the reason in why, in three cases:
//
//   - The member staged its satellite from an older release than the update
//     brings, so the update stages a new satellite.
//   - The member has another version of the satellite staged than the version
//     of the controller.
//   - The satellite of the member is at VERSION_MISMATCH.
//
// It returns false with an error in why when it can't tell, for example because
// the lists of the controller weren't read or the satellite isn't ONLINE.
func (Module) NeedsReboot(c *model.Cluster, member, release string) (needed bool, why error) {
	s := From(c)
	if s.Controller.Connection == "" {
		return false, nil
	}

	err := notBehind(c, s, member, release)
	if err != nil {
		return true, err
	}

	return false, runsStaged(c, s, member)
}

// notBehind holds unless member is read with a satellite that a reboot changes, or that an update to release does first.
func notBehind(c *model.Cluster, s *State, member, release string) error {
	staged, needed := releaseStaged(c, member), releaseNeeded(c, s, member, release)
	_, other := bootedOther(s, member)

	switch {
	case staged != "" && staged < needed:
		return stagedFrom(c, member, needed)
	case other:
		return otherStaged(s, member)
	case s.Satellites[member].Connection == versionMismatch:
		return satelliteOnline(c, s, member)
	}

	return nil
}

// otherStaged is why member, which has another version staged than the controller's, has to reboot. Where the controller is the newer one, no update goes on before a release has a satellite as new.
func otherStaged(s *State, member string) error {
	why := stagedMatches(s, member)
	if !older(s.Nodes[member].Staged, s.Controller.Version) {
		return why
	}

	return incusos.WaitsFor(fmt.Errorf("%w, and %w", why, errNewerController), "a release has the satellite "+s.Controller.Version+" or a newer one")
}

// releaseNeeded is the release whose satellite member has to have after an update to release: that one, or a newer one that another member staged a satellite of another version from. One of member's own version is no reason to reboot it.
func releaseNeeded(c *model.Cluster, s *State, member, release string) string {
	for other := range c.Members {
		if s.Nodes[other].Staged != s.Nodes[member].Staged {
			release = max(release, releaseStaged(c, other))
		}
	}

	return release
}

// runsStaged holds when member, which nothing shows to be behind, is known to run the satellite it has staged.
func runsStaged(c *model.Cluster, s *State, member string) error {
	const unknown = "whether %s has to reboot for its satellite isn't known, "

	m := s.Nodes[member]
	satellite, err := satelliteOf(s, member)
	unlisted := membersListed(c, s, []string{member})

	switch {
	case s.Unread != "":
		return untoldWithoutLists(s)
	case m.Staged == "" && m.Unread != "":
		return model.Unjudged(fmt.Errorf(unknown+"the one it has staged wasn't read: %s", member, m.Unread), pinName)
	case unlisted != nil:
		return model.Unjudged(fmt.Errorf(unknown+"%w", member, unlisted), syncName)
	case err != nil:
		return fmt.Errorf(unknown+"%w. Register it with %s", member, err, createCommand(s, member))
	case satellite.Connection != online:
		return model.Unjudged(fmt.Errorf(unknown+"it is %s. Bring the satellite back", member, satellite.Connection), syncName)
	}

	return nil
}

// untoldWithoutLists is why an update can't tell what the controller's lists would.
func untoldWithoutLists(s *State) error {
	return model.Unjudged(fmt.Errorf("%w. %s", listsUnread(s), bringController), syncName)
}

// createCommand registers member in LINSTOR by hand, at the IP address that join registers it at where s has one.
func createCommand(s *State, member string) string {
	command := "linstor node create " + member

	addresses, err := addressesOf(s, member)
	if err != nil {
		return command
	}

	return command + " " + addresses[0]
}

// BeforeStaging adds the part of the module that comes first in the plan of
// virga incusos update. It adds a line to the summary of the plan, which says
// whether the update changes the version of LINSTOR, and from which version to
// which. On a first run it also adds two gates: the application incus-linstor
// is pinned on every member, and LINSTOR is in sync, as [Synced] says.
//
// BeforeStaging adds nothing when Incus uses no controller.
func (Module) BeforeStaging(p *plan.Plan, c *model.Cluster, a incusos.UpdateArgs) {
	if From(c).Controller.Connection == "" {
		return
	}

	summarize(p, c, a)

	if p.Resumed() {
		return
	}

	p.Gate(pinName, everyMemberPins)
	p.GateWithin(syncName, syncedWithin(c), syncedOrStartAgain)

	if a.StageOnly {
		p.Note("the LINSTOR satellites are staged by the update that reboots the members")
	}
}

// BeforeCheck adds nothing. The application incus-linstor is pinned, so the
// satellite of a member stays as it is while the member checks for updates.
func (Module) BeforeCheck(*plan.Plan, *model.Cluster, incusos.UpdateArgs, string) {}

// BeforeFirstReboot adds the upgrade of LINSTOR to the plan of virga incusos
// update, after the members staged the release and before the first reboot. It
// adds nothing when Incus uses no controller.
//
// It adds the postcondition that the satellite of every member is ONLINE. Then
// these entries follow, unless an earlier run of the update evacuated a member
// already:
//
//   - For each member, a step that stages the satellite. It unpins the
//     application incus-linstor, has IncusOS check the application for an
//     update, and pins it again.
//   - A wait of up to 5 minutes until the members have one version of the
//     satellite staged and the controller isn't newer than that version.
//   - A wait of up to 15 minutes until LINSTOR is in sync, as [Synced] says.
//   - The entries of each [ControllerUpgrader].
//   - A wait of up to 5 minutes until the controller runs the staged version.
//
// If the version of LINSTOR changes and no [ControllerUpgrader] adds an entry,
// the plan has a caution that the controller must run the new version before
// the first reboot.
func (Module) BeforeFirstReboot(p *plan.Plan, c *model.Cluster, a incusos.UpdateArgs) {
	if From(c).Controller.Connection == "" {
		return
	}

	p.Post("every member's satellite is online", everySatelliteOnline)

	members := slices.Sorted(maps.Keys(c.Members))
	if slices.ContainsFunc(members, func(member string) bool { return incusos.EvacuationBegan(p, member) }) {
		return
	}

	release := releaseToStage(c)
	for _, member := range members {
		p.Step(stageStep(c, member, release))
	}

	p.Wait(plan.Wait{Name: "the members staged one satellite version", Check: orUpgradeBegan(p, oneVersionStaged), Deadline: controllerDeadline, OnFailure: orCutShort(p, beforeRoll)})
	p.Wait(plan.Wait{Name: beforeUpgrade, Check: orUpgradeBegan(p, Synced), Deadline: inSyncDeadline, OnFailure: orCutShort(p, withController)})

	planned := len(p.Entries())

	for _, h := range plan.Hooks[ControllerUpgrader](p) {
		h.UpgradeController(p, c, a)
	}

	if len(p.Entries()) == planned || p.Carried() {
		cautionOfController(p, c)
	}

	p.Wait(plan.Wait{Name: afterUpgrade, Check: controllerRunsStaged, Deadline: controllerDeadline, OnFailure: beforeRoll})
}

// comingVersion is the version of the satellite each member of c has once an update staged it, or why that isn't known, as the end of a plan's sentence.
func comingVersion(c *model.Cluster) (string, error) {
	coming := comingOf(c)
	if coming.why != "" {
		return "", errors.New(coming.why)
	}

	return coming.version, nil
}

// comingSatellite is the satellite that an update brings the members to, or why its version isn't known.
type comingSatellite struct {
	version    string
	release    string // the release that has the satellite
	why        string // why there is no version, as the end of a plan's sentence
	unread     string // the error of the read that didn't give the version, "" without one
	notOffered bool   // whether why is that no member staged the satellite and the provider doesn't offer the release
}

// comingOf is the satellite each member of c has once an update staged it: the one a member has from the update's release or a newer one already, or that of what the provider offers, which can be newer than the release too.
func comingOf(c *model.Cluster) comingSatellite {
	release := releaseToStage(c)

	for _, member := range slices.Sorted(maps.Keys(c.Members)) {
		staged := From(c).Nodes[member].Staged
		if staged != "" && release != "" && releaseStaged(c, member) >= release {
			return comingSatellite{version: staged, release: release}
		}
	}

	const noOffer = "nor what the members' provider offers"

	offer, found := incusos.Offered(c)

	switch {
	case !found:
		return comingSatellite{release: release, why: noOffer}
	case offer.Unread != "":
		return comingSatellite{release: release, why: "what the members' provider offers wasn't read: " + offer.Unread, unread: offer.Unread}
	case offer.Release == "" || offer.Release < release:
		return comingSatellite{release: release, why: noOffer, notOffered: offer.Channel != ""}
	case offer.SatelliteUnread != "":
		return comingSatellite{release: offer.Release, why: fmt.Sprintf("the version %s carries wasn't read: %s", offer.Release, offer.SatelliteUnread), unread: offer.SatelliteUnread}
	case offer.Satellite == "":
		return comingSatellite{release: offer.Release, why: fmt.Sprintf("the version %s carries wasn't read", offer.Release)}
	}

	return comingSatellite{version: offer.Satellite, release: offer.Release}
}

// summarize says which version of LINSTOR an update of c brings it to.
func summarize(p *plan.Plan, c *model.Cluster, a incusos.UpdateArgs) {
	current := From(c).Controller.Version
	version, err := comingVersion(c)

	switch {
	case current == "":
		p.Summary("whether LINSTOR's version changes isn't known, its controller wasn't read")
	case err != nil:
		p.Summary(fmt.Sprintf("whether LINSTOR's version changes isn't known, %v", err))
		cautionOfEvacuations(p, c, a)
	case version == current:
		p.Summary("LINSTOR stays at " + current)
	case older(version, current):
		p.Caution(fmt.Sprintf("LINSTOR's controller is %s, newer than the satellite %s of this release, and %v%s", current, version, errNewerController, stopsWhere(p, a)))
	case a.StageOnly:
		p.Summary(fmt.Sprintf("LINSTOR stays at %s until the update that reboots the members brings it to %s", current, version))
	default:
		p.Summary(fmt.Sprintf("LINSTOR goes from %s to %s", current, version))
	}
}

// cautionOfEvacuations says what an update that may change LINSTOR's version does to the instances then, which the lines on the members can't.
func cautionOfEvacuations(p *plan.Plan, c *model.Cluster, a incusos.UpdateArgs) {
	if a.StageOnly || len(c.Members) == 1 {
		return
	}

	p.Caution("if it changes, every member but the last to reboot stops its instances where they are until it is restored, whatever is said of them here")
}

// stopsWhere says which run a controller that is too new stops, nothing when a command or a person carries p out.
func stopsWhere(p *plan.Plan, a incusos.UpdateArgs) string {
	switch {
	case p.Carried():
		return ""
	case a.StageOnly:
		return ". The update that reboots the members stops before the first reboot"
	default:
		return ". This run stops before the first reboot"
	}
}

// cautionOfController says that nothing in p upgrades the controller where LINSTOR's version changes, so p stops for it unless a command or a person carries it out. A resume can find the controller upgraded.
func cautionOfController(p *plan.Plan, c *model.Cluster) {
	current := From(c).Controller.Version
	version, err := comingVersion(c)

	unknown := err != nil || current == ""

	switch {
	case unknown && p.Carried():
		p.Caution("if it changes, LINSTOR's controller has to run the new version before the first reboot. Virga doesn't see to that here")
	case unknown:
		p.Caution("if it changes, this run stops before the first reboot, since no module here upgrades LINSTOR's controller")
	case !older(current, version):
	case p.Carried():
		p.Caution(fmt.Sprintf("LINSTOR's controller has to run %s before the first reboot. Virga doesn't see to that here", version))
	case p.Resumed():
		p.Caution(fmt.Sprintf("this run stops before the first reboot unless LINSTOR's controller runs %s by now, since no module here upgrades it", version))
	default:
		p.Caution(fmt.Sprintf("this run stops before the first reboot, since no module here upgrades LINSTOR's controller. Once version %s is installed where it runs, virga operation resume goes on", version))
	}
}

// ControllerUpgraded is a check that passes when an update brought the
// controller to its new version. Every member must have staged the satellite of
// the release that the update brings, or of a newer release, and the controller
// must run the version of those satellites.
//
// Its error says how the update goes on. Use it as the Done of the step that a
// [ControllerUpgrader] adds.
var ControllerUpgraded = onCluster(checkControllerUpgraded)

func checkControllerUpgraded(c *model.Cluster, s *State) error {
	err := controllerRead(s)
	if err == nil {
		err = targetStaged(c)
	}

	if err == nil {
		err = controllerRunsStaged(c)
	}

	way := beforeRoll(err)
	if way == "" {
		return err
	}

	return fmt.Errorf("%w. %s", err, way)
}

// targetStaged holds when every member has staged the satellite of the update's target or of a newer release. Where no offer names a target, the release each member has staged itself takes its place. A resume stages what its first run would have, so the satellite of a release that shipped since takes another update.
func targetStaged(c *model.Cluster) error {
	release, _, unknown := incusos.Target(c)
	members := slices.Sorted(maps.Keys(c.Members))

	var errs []error

	for _, member := range members {
		// A run's models have no offer, so once every member runs the target only what each has staged names it.
		if unknown != nil {
			release = incusos.Staged(c, member)
		}

		errs = append(errs, stagedFrom(c, member, release))
	}

	err := report(errs)
	if err == nil || len(unstaged(c, members)) > 0 {
		return err
	}

	return fmt.Errorf("%w. No member was rebooted. %s, which stages it", err, incusos.StartOverAdvice(c))
}

// everyMemberPins holds when every member pins the application.
var everyMemberPins = onCluster(func(c *model.Cluster, s *State) error {
	var errs []error

	for _, member := range slices.Sorted(maps.Keys(c.Members)) {
		_, err := staged(s, member)
		if err == nil && !s.Nodes[member].Pinned {
			err = fmt.Errorf(`%s doesn't pin %s, so the check would move its satellite off the controller's version. PUT {"config":{"%s":true}} to %s on its IncusOS API`, member, application, pinKey, applicationPath)
		}

		errs = append(errs, err)
	}

	return withApplication(errs...)
})

// releaseToStage is the release whose satellite each member of c stages: the update's target, or a newer one that a member staged its satellite from already, so an update after one that a new release cut short brings the others to it.
func releaseToStage(c *model.Cluster) string {
	release, _, _ := incusos.Target(c) // a gate refuses the plan without one

	for member := range c.Members {
		release = max(release, releaseStaged(c, member))
	}

	return release
}

// releaseStaged is the release member's staged satellite is from. Releases are timestamps of one width, so they compare as strings.
func releaseStaged(c *model.Cluster, member string) string {
	return incusos.From(c).Nodes[member].Applications[application].Version
}

// stagedFrom holds when member has staged the satellite of release or of a newer one.
func stagedFrom(c *model.Cluster, member, release string) error {
	_, err := staged(From(c), member)
	if err != nil {
		return err
	}

	if releaseStaged(c, member) < release {
		return fmt.Errorf("%s has staged the %s of %s, not that of %s", member, application, releaseStaged(c, member), release)
	}

	return nil
}

// stageStep has member stage the satellite its provider offers, done once it has that of release or of a newer one and pins it.
func stageStep(c *model.Cluster, member, release string) plan.Step {
	return plan.Step{
		Name: "stage " + member + "'s satellite",
		Say:  fmt.Sprintf("unpin %s's application %s with PUT %s on its IncusOS API, check it for an update with POST %s/:check-update, which stages the satellite and leaves the running one alone, and pin it again, whether the check worked or not", member, application, applicationPath, applicationPath),
		Do: func(ctx context.Context, a *plan.Action) error {
			client, err := incusos.NodeClient(a.To(c, member), c, member)
			if err != nil {
				return plan.Final(err)
			}

			return checkUnpinned(ctx, client, member)
		},
		Done: func(c *model.Cluster) error {
			err := isPinned(member)(c)
			if err != nil {
				return err
			}

			return stagedFrom(c, member, release)
		},
	}
}

// checkUnpinned has member check its application for an update with the pin off, and pins it again however that ended, since any later check would otherwise move the satellite too.
func checkUnpinned(ctx context.Context, client *incusos.Client, member string) error {
	config, err := configAt(ctx, client, applicationPath)
	if err != nil {
		return err
	}

	config[pinKey] = false

	err = putConfig(ctx, client, applicationPath, config)
	if err == nil {
		err = client.Within(stageDeadline).Do(ctx, http.MethodPost, applicationPath+"/:check-update", nil, nil)
	}

	pinning, cancel := context.WithTimeout(context.WithoutCancel(ctx), pinDeadline)
	defer cancel()

	pinErr := pinAgain(pinning, client)
	if pinErr != nil {
		return plan.Final(fmt.Errorf("%s's %s may have stayed unpinned: %w. Resume the operation, which pins it", member, application, report([]error{err, pinErr})))
	}

	return err
}

// pinAgain pins the application of client's node. It sends that whatever the node says, since the request that unpins it may still be on its way.
func pinAgain(ctx context.Context, client *incusos.Client) error {
	config, err := configAt(ctx, client, applicationPath)
	if err != nil {
		return err
	}

	config[pinKey] = true

	return putConfig(ctx, client, applicationPath, config)
}

// upgradeBegan reports whether an earlier run of p's operation began a step that a ControllerUpgrader added. Those are known only once the hooks ran.
func upgradeBegan(p *plan.Plan) bool {
	entries := p.Entries()
	at := func(wait string) int {
		return slices.IndexFunc(entries, func(e plan.Entry) bool { return e.Name() == wait })
	}

	return slices.ContainsFunc(entries[at(beforeUpgrade):at(afterUpgrade)], func(e plan.Entry) bool { return e.Step != nil && p.Began(e.Name()) })
}

// orUpgradeBegan is check, and holds too while the controller is unread once an earlier run of p began to upgrade it, since an install that was cut short leaves it down until the upgrade runs again.
func orUpgradeBegan(p *plan.Plan, check model.Check) model.Check {
	return func(c *model.Cluster) error {
		err := check(c)
		if gaveNothing(err) && From(c).Controller.Unread != "" && upgradeBegan(p) {
			return nil
		}

		return err
	}
}

// orCutShort is wayOn, and names the upgrade of the controller once an earlier run of p began it, since its install may have been cut short.
func orCutShort(p *plan.Plan, wayOn func(report error) string) func(report error) string {
	const began = "An earlier run began to upgrade LINSTOR's controller. If that was cut short, "

	return func(report error) string {
		switch {
		case !upgradeBegan(p) || errors.Is(report, errNewerController):
			return wayOn(report)
		case errors.Is(report, errVersionsDiffer):
			return began + "finish the install where the controller runs first, since no update starts without a controller that answers. " + wayOn(report)
		}

		return began + "the resume runs it again. See to what the report names, or finish the install where the controller runs, and resume the operation"
	}
}

// oneVersionStaged holds when every member has one satellite version staged and the controller was read and isn't newer.
var oneVersionStaged = onCluster(func(c *model.Cluster, s *State) error {
	version, err := StagedVersion(c)

	switch {
	case errors.Is(err, errVersionsDiffer):
		return model.WontRecover(err)
	case err != nil:
		return err
	}

	err = controllerRead(s)
	if err != nil {
		return err
	}

	return controllerNotNewer(s, version)
})

// controllerNotNewer holds unless the controller is newer than version, which every member has staged. LINSTOR's database goes back only from a copy, so waiting won't help.
func controllerNotNewer(s *State, version string) error {
	if !older(version, s.Controller.Version) {
		return nil
	}

	return model.WontRecover(fmt.Errorf("LINSTOR's controller is %s, newer than the satellite %s the members staged, and %w", s.Controller.Version, version, errNewerController))
}

// controllerRunsStaged is ControllerAnswers, whose failure on an older controller says which version to install.
var controllerRunsStaged = onCluster(func(c *model.Cluster, s *State) error {
	err := ControllerAnswers(c)

	version, unknown := StagedVersion(c)
	if unknown != nil || !errors.Is(err, model.ErrWontRecover) {
		return err
	}

	err = controllerNotNewer(s, version)
	if err != nil {
		return err
	}

	return model.WontRecover(fmt.Errorf("LINSTOR's controller is %s and the members staged satellite %s. Install version %s where LINSTOR's controller runs, then run virga operation resume. No member was rebooted", s.Controller.Version, version, version))
})

// beforeRoll is how an update goes on that ends at the satellites its members staged or at its controller.
func beforeRoll(report error) string {
	switch {
	case errors.Is(report, errVersionsDiffer):
		return "A newer release shipped while this update ran. No member was rebooted. Run virga operation abandon and the update again"
	case errors.Is(report, errNewerController):
		return "No member was rebooted. Once every member has staged a release with that satellite or a newer one, with POST /1.0/system/update/:check on its IncusOS API, run virga operation abandon and the update again"
	}

	return withController(report)
}
