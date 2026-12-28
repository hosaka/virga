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

// ControllerUpgrader is a module that installs a new version of the LINSTOR controller, since where it runs is the repository's to decide.
type ControllerUpgrader interface {
	// UpgradeController adds what brings the controller to the satellite version every member has staged. That is known only once they staged it, so a step takes Version of the run's newest model, and ControllerUpgraded as its Done. Its Deadline should be the 5 minutes that the wait after it gives the new controller to answer.
	UpgradeController(p *plan.Plan, c *model.Cluster, a incusos.UpdateArgs)
}

var (
	_ incusos.Updater        = Module{}
	_ incusos.Orderer        = Module{}
	_ incusos.RebootRequirer = Module{}
)

// MemberOrder puts the members with LINSTOR storage before those without, and the controller's member after every other with storage. Only the controller's lists tell.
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

// NeedsReboot reports whether member has to reboot to run the satellite an update to release leaves it with, and why, or why that isn't known.
func (Module) NeedsReboot(c *model.Cluster, member, release string) (needed bool, why error) {
	s := From(c)
	if s.Controller.Connection == "" {
		return false, nil
	}

	err := notBehind(c, s, member, release)
	if err != nil {
		return true, err
	}

	return false, runsStaged(s, member)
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
		return satelliteOnline(s, member)
	}

	return nil
}

// otherStaged is why member, which has another version staged than the controller's, has to reboot. Where the controller is the newer one, no update goes on before a release has a satellite as new.
func otherStaged(s *State, member string) error {
	why := stagedMatches(s, member)
	if !older(s.Members[member].Staged, s.Controller.Version) {
		return why
	}

	return incusos.WaitsFor(fmt.Errorf("%w, and %w", why, errNewerController), "a release has the satellite "+s.Controller.Version+" or a newer one")
}

// releaseNeeded is the release whose satellite member has to have after an update to release: that one, or a newer one that another member staged a satellite of another version from. One of member's own version is no reason to reboot it.
func releaseNeeded(c *model.Cluster, s *State, member, release string) string {
	for other := range c.Members {
		if s.Members[other].Staged != s.Members[member].Staged {
			release = max(release, releaseStaged(c, other))
		}
	}

	return release
}

// runsStaged holds when member, which nothing shows to be behind, is known to run the satellite it has staged.
func runsStaged(s *State, member string) error {
	const unknown = "whether %s has to reboot for its satellite isn't known, "

	m := s.Members[member]
	satellite, err := satelliteOf(s, member)

	switch {
	case s.Unread != "":
		return untoldWithoutLists(s)
	case m.Staged == "" && m.Unread != "":
		return model.Unjudged(fmt.Errorf(unknown+"the one it has staged wasn't read: %s", member, m.Unread), pinName)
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

// BeforeStaging says what the update does to LINSTOR's version, and adds the gates on the pins and on Synced, but on a resume, whose earlier run can have left a member unpinned or out of sync.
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

// BeforeCheck adds nothing, since the pin keeps the satellite as it is through a member's whole check.
func (Module) BeforeCheck(*plan.Plan, *model.Cluster, incusos.UpdateArgs, string) {}

// BeforeFirstReboot stages the satellites and has the repository's modules upgrade the controller to their version, unless an earlier run got past that and evacuated a member.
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

// comingVersion is the version of the satellite each member of c has once an update staged it: the one a member has from the update's release or a newer one already, or that of what the provider offers, which can be newer than the release too.
func comingVersion(c *model.Cluster) (string, error) {
	release := releaseToStage(c)

	for _, member := range slices.Sorted(maps.Keys(c.Members)) {
		staged := From(c).Members[member].Staged
		if staged != "" && release != "" && releaseStaged(c, member) >= release {
			return staged, nil
		}
	}

	offer, _ := incusos.Offered(c)

	switch {
	case offer.Unread != "":
		return "", fmt.Errorf("what the members' provider offers wasn't read: %s", offer.Unread)
	case offer.Release == "" || offer.Release < release:
		return "", errors.New("nor what the members' provider offers")
	case offer.SatelliteUnread != "":
		return "", fmt.Errorf("the version %s carries wasn't read: %s", offer.Release, offer.SatelliteUnread)
	case offer.Satellite == "":
		return "", fmt.Errorf("the version %s carries wasn't read", offer.Release)
	}

	return offer.Satellite, nil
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

// ControllerUpgraded holds when every member has staged the satellite of the update's target or of a newer release, and the controller runs that version. Its failure says how the update goes on.
var ControllerUpgraded = onCluster(func(c *model.Cluster, s *State) error {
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
})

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

	return fmt.Errorf("%w. No member was rebooted. %s, which stages it", err, incusos.StartOver(c))
}

// everyMemberPins holds when every member pins the application.
var everyMemberPins = onCluster(func(c *model.Cluster, s *State) error {
	var errs []error

	for _, member := range slices.Sorted(maps.Keys(c.Members)) {
		_, err := staged(s, member)
		if err == nil && !s.Members[member].Pinned {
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
	version, err := Version(c)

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

	version, unknown := Version(c)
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
