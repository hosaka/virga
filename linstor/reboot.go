package linstor

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/plan"
)

// The deadlines of the waits around a member's reboot, and how long a report stays the same before the remedy runs.
const (
	inSyncDeadline = 15 * time.Minute // in sync before the reboot, before the restore and after it
	backDeadline   = 5 * time.Minute  // the member's satellite, then its storage pools
	reattachStall  = 5 * time.Minute
)

// What stopped on a member is looked at every startRetry, and started again within startWithin. Tests shorten both.
var (
	startWithin = time.Minute
	startRetry  = 10 * time.Second
)

// stopInPlace is the evacuation mode that stops every instance where it is, whatever its cluster.evacuate says.
const stopInPlace = "stop"

// bringController comes before what to do once a controller that gave no lists runs. Incus starts no instance on a member that is Evacuated.
const bringController = "If LINSTOR's controller runs in an instance that is stopped, start it with incus start, or on a member that is Evacuated with incus cluster restore <remote>:<member>"

var (
	_ incusos.Rebooter      = Module{}
	_ incusos.Evacuator     = Module{}
	_ incusos.RollEvacuator = Module{}
)

// EvacuationMode says how member evacuates before it reboots. It returns the
// mode "stop" and the reason when every instance on member must stop where it
// is, whatever its cluster.evacuate says. It returns "" and "" when each
// instance can do what its cluster.evacuate says, and when Incus uses no
// controller.
//
// It returns "stop" in three cases:
//
//   - The members or the lists of the controller weren't read, so Virga can't
//     tell whether an app on LINSTOR can start on another member.
//   - Another member is Online and its satellite isn't ONLINE, so no app on
//     LINSTOR can start there.
//   - The instance of the controller is on member, and its configuration
//     doesn't make it stop there in an evacuation. The evacuation then moves
//     the controller with the other instances.
func (Module) EvacuationMode(c *model.Cluster, member string) (mode, why string) {
	s := From(c)
	if s.Controller.Connection == "" {
		return "", ""
	}

	members, err := c.MemberNames()
	if err != nil {
		return stopInPlace, unknownStart(err)
	}

	return evacuationBeside(c, member, members)
}

// unknownStart is why a member stops every instance where it is when err kept LINSTOR's state from being read.
func unknownStart(err error) string {
	return fmt.Sprintf("whether an app on LINSTOR can start on another member isn't known, %v", err)
}

// evacuationBeside is member's evacuation mode as the satellites of others have it, any other member's counting as ONLINE.
func evacuationBeside(c *model.Cluster, member string, others []string) (mode, why string) {
	s := From(c)

	err := controllerLists(s)
	if err != nil {
		return stopInPlace, unknownStart(err)
	}

	var unready []string

	for _, other := range others {
		connection := cmp.Or(s.Satellites[other].Connection, "not listed")
		if other != member && c.Members[other].Status == model.Online && connection != online {
			unready = append(unready, fmt.Sprintf("%s's satellite is %s", other, connection))
		}
	}

	if len(unready) > 0 {
		return stopInPlace, strings.Join(unready, " and ") + ", and no app on LINSTOR can start there"
	}

	ctl, found := controllerOn(c, member)
	if found && !ctl.StopsOnEvacuation() {
		return stopInPlace, controllerMoves(ctl)
	}

	return "", ""
}

// controllerMoves is why a member whose evacuation would move ctl, LINSTOR's controller, stops every instance where it is.
func controllerMoves(ctl cluster.Instance) string {
	return fmt.Sprintf("LINSTOR's controller %s would move with the others", refOf(ctl))
}

// RollEvacuationMode returns what [Module.EvacuationMode] answers at the turn
// of member in an update, when the members before it rebooted already. later
// are the members that reboot after member.
//
// If the update changes the version of LINSTOR and later isn't empty, it
// returns "stop". The members of later still run the old satellite at that
// time, so no app on LINSTOR can start on them. In every other case it judges
// as [Module.EvacuationMode] does, but it looks at the satellites of later
// only.
func (Module) RollEvacuationMode(c *model.Cluster, member string, later []string) (mode, why string) {
	if From(c).Controller.Connection == "" {
		return "", ""
	}

	current := From(c).Controller.Version

	version, err := comingVersion(c)
	if err != nil || current == "" || version == current || len(later) == 0 {
		return evacuationBeside(c, member, later)
	}

	run := "still runs"
	if len(later) > 1 {
		run = "still run"
	}

	return stopInPlace, fmt.Sprintf("%s %s LINSTOR's satellite %s then, and no app on LINSTOR can start there", strings.Join(later, " and "), run, current)
}

// noteController notes on p what cluster.evacuate=stop on the controller would have the other instances on the member of a do, where its move is why they all stop.
func noteController(p *plan.Plan, c *model.Cluster, a incusos.RebootArgs) {
	ctl, found := controllerOn(c, a.Member)
	if !found {
		return
	}

	_, why := incusos.PlannedEvacuation(p, c, a)
	if why != controllerMoves(ctl) {
		return
	}

	const only = "with cluster.evacuate=stop on LINSTOR's controller it would stop after the others left, and "

	e, unlisted := cluster.EvacuationOf(c, a.Member), cluster.From(c).VolumesUnread
	isController := func(i cluster.Instance) bool { return refOf(i) == refOf(ctl) }

	copied := slices.DeleteFunc(e.Copied, isController)
	moved := len(copied) + len(slices.DeleteFunc(e.Moved, isController))
	moves, its := fmt.Sprintf("%d instances would move to other members and back", moved), "their"

	if moved == 1 {
		moves, its = "1 instance would move to another member and back", "its"
	}

	switch {
	case e.Unread != "":
		p.Note(only + "what the others would do isn't known, " + e.Unread)
	case moved == 0:
	case unlisted != "":
		p.Note(fmt.Sprintf("%s%s. Whether %s data would be copied isn't known, the pools' volumes weren't all listed: %s", only, moves, its, unlisted))
	case len(copied) == 0:
		p.Note(only + moves + ", with nothing to copy")
	default:
		p.Note(fmt.Sprintf("%s%s, %d of them with a copy of the data each way. cluster.evacuate=stop on those keeps them here too", only, moves, len(copied)), cluster.WithLocalPools(c, copied)...)
	}
}

// BeforeReboot adds the part of the module that comes before the evacuation to
// the plan of a reboot of the member a.Member. Virga calls it for virga incusos
// reboot and for each reboot of an update. It adds nothing when Incus uses no
// controller.
//
// It adds these entries:
//
//   - A gate that the sizes of the volumes with an exact size on the member
//     were read.
//   - On a first run, a gate that LINSTOR is in sync. Outside an update, a
//     second gate makes sure that the member has the version of the controller
//     staged.
//   - A wait of up to 15 minutes until LINSTOR is in sync and the member has
//     the version of the controller staged.
//   - A step that clears DrbdOptions/ExactSize for each volume on the member
//     whose DRBD device is larger than its exact size, so that the device keeps
//     its size when the member attaches it again.
//   - If the controller runs on the member, a step that keeps the list of the
//     instances that run beside it, as the Ran of a [Kept].
//
// On a resume after the evacuation began, the two steps are left out.
func (Module) BeforeReboot(p *plan.Plan, c *model.Cluster, a incusos.RebootArgs) {
	if From(c).Controller.Connection == "" {
		return
	}

	member := a.Member
	noteController(p, c, a)

	syncGate := "LINSTOR is in sync for " + member + "'s reboot"

	p.Gate("the sizes of "+member+"'s volumes were read", unjudgedWithout(syncGate, sizesPlannedOn(c, member)))

	// A resume can find any member of a roll on its way back, which the waits of that member judge.
	if !p.Resumed() {
		// An update has the gate syncName as well, which asks the same and gives the reason for each of its reboots.
		p.GateWithin(syncGate, syncedWithin(c), func(c *model.Cluster) error { return model.Unjudged(syncedOrStartAgain(c), syncName) })

		if !upgrades(p) {
			p.Gate(member+" starts the controller's satellite", unjudgedWithout(syncGate, startsControllers(member)))
		}
	}

	p.Wait(plan.Wait{
		Name:      syncedBefore(member),
		Check:     orRebootUnderWay(c, member, readyToReboot(member)),
		Deadline:  inSyncDeadline,
		OnFailure: withController,
	})

	// The member's containers, which the sizes are read through, are gone once it is evacuated.
	if incusos.EvacuationBegan(p, member) {
		return
	}

	p.Step(keepSizesStep(c, member))

	ctl, found := controllerOn(c, member)
	if found {
		p.Step(noteRanStep(c, member, ctl))
	}
}

// AfterReboot adds the part of the module that comes after the member a.Member
// is back and before Incus restores it. It adds nothing when Incus uses no
// controller, and on a resume that is past this point of the reboot.
//
// If the controller ran on the member, two steps come first. One brings the
// member back into the cluster with nothing started on it, and one starts the
// instance of the controller. Then three waits follow:
//
//   - Up to 5 minutes until the satellite of the member is ONLINE.
//   - Up to 5 minutes until the member has its storage pools.
//   - Up to 15 minutes until LINSTOR is in sync, as [Synced] says. If an
//     instance that ran on the member is stopped there, the wait ends as soon
//     as every replica on the member can be opened.
//
// When the report of the last wait stays the same for 5 minutes, Virga
// deactivates and activates in LINSTOR each replica whose disk is behind, that
// nothing uses and that its peers can do without. This makes DRBD attach the
// disk again.
func (Module) AfterReboot(p *plan.Plan, c *model.Cluster, a incusos.RebootArgs) {
	member := a.Member
	if From(c).Controller.Connection == "" || incusos.RestoreBegan(p, member) || laterUnderWay(p, c) {
		return
	}

	ctl, found := controllerOn(c, member)
	if found {
		p.Step(incusos.ReadmitStep(c, member))
		p.Step(startControllerStep(c, member, ctl))
	}

	wayOn := beforeRestore(p, member)

	p.Wait(plan.Wait{Name: member + "'s satellite is back", Check: SatelliteOnline(member), Deadline: backDeadline, OnFailure: wayOn})
	p.Wait(plan.Wait{Name: member + " has its storage pools", Check: cluster.PoolsCreatedOn(member), Deadline: backDeadline, OnFailure: wayOn})
	p.Wait(plan.Wait{Name: member + " can be restored", Check: canBeRestored(c, member), Deadline: inSyncDeadline, Remedy: reattachRemedy(member), Stall: reattachStall, OnFailure: wayOn})
}

// AfterRestore adds the part of the module that comes right after Incus
// restored the member a.Member. It adds nothing when Incus uses no controller,
// and on a resume that is past the reboot of this member.
//
// If the controller runs on the member, a step starts each instance in the Ran
// of the [Kept] that is still stopped, because the restore can leave such an
// instance stopped. Then a wait of up to 15 minutes follows until LINSTOR is in
// sync, as [Synced] says. The wait re-attaches replicas as the last wait of
// [Module.AfterReboot] does.
func (Module) AfterRestore(p *plan.Plan, c *model.Cluster, a incusos.RebootArgs) {
	member := a.Member
	if From(c).Controller.Connection == "" || laterUnderWay(p, c) {
		return
	}

	_, found := controllerOn(c, member)
	if found && !p.Finished(startStoppedName(member)) {
		p.Step(startStoppedStep(c, member))
	}

	p.Wait(plan.Wait{
		Name:     "LINSTOR is in sync with " + member + " back",
		Check:    Synced,
		Deadline: inSyncDeadline,
		Remedy:   reattachRemedy(""),
		Stall:    reattachStall,
		OnFailure: func(report error) string {
			return cmp.Or(withController(report), fmt.Sprintf("%s is restored, and LINSTOR has to be in sync before a member goes down again. See to what the report names and resume the operation", member))
		},
	})
}

// upgrades reports whether p, an update, brings the satellites and the controller to one version before it reboots a member.
func upgrades(p *plan.Plan) bool {
	return slices.ContainsFunc(p.Entries(), func(e plan.Entry) bool { return e.Name() == afterUpgrade })
}

// syncedBefore is the name of the wait before member's reboot, which every member of a roll has.
func syncedBefore(member string) string {
	return "LINSTOR is in sync before " + member + " reboots"
}

// laterUnderWay reports whether an earlier run of p's operation left a member evacuated that p has no entries for yet. That one may be down, and the reboots of those before it are over.
func laterUnderWay(p *plan.Plan, c *model.Cluster) bool {
	for member := range c.Members {
		planned := slices.ContainsFunc(p.Entries(), func(e plan.Entry) bool { return e.Name() == syncedBefore(member) })
		if !planned && incusos.EvacuationBegan(p, member) && !incusos.RestoreBegan(p, member) {
			return true
		}
	}

	return false
}

// controllerOn is the instance on member that c has the controller in, if any.
func controllerOn(c *model.Cluster, member string) (ctl cluster.Instance, found bool) {
	known, instances := From(c).Controller, cluster.From(c).Instances

	at := slices.IndexFunc(instances, func(i cluster.Instance) bool {
		return i.Project == known.Project && i.Name == known.Instance && i.Member == member
	})
	if known.Instance == "" || at < 0 {
		return cluster.Instance{}, false
	}

	return instances[at], true
}

// sizesPlannedOn is SizesRead for the volumes on member, on planned, whatever model it is asked on. By a resume no container may be left to read a size through.
func sizesPlannedOn(planned *model.Cluster, member string) model.Check {
	read := onCluster(func(c *model.Cluster, s *State) error {
		err := listsRead(c, s)
		if err != nil {
			return err
		}

		return report(sizesUnread(s, s.on(member, s.Volumes)))
	})

	return func(*model.Cluster) error { return read(planned) }
}

// syncedOrStartAgain is Synced, whose failure says how a first run goes on while the controller's lists weren't read.
func syncedOrStartAgain(c *model.Cluster) error {
	err := Synced(c)
	if errors.Is(err, errListsUnread) {
		return fmt.Errorf("%w. %s", err, bringController+", and start this again")
	}

	return err
}

// orRebootUnderWay is check, and holds too where nothing more can be done before member's reboot: once member has booted again since planned, and while it is Evacuated with the controller on it, which gives no lists then.
func orRebootUnderWay(planned *model.Cluster, member string, check model.Check) model.Check {
	again := incusos.Rebooted(planned, member)
	_, hasController := controllerOn(planned, member)

	return func(c *model.Cluster) error {
		stopped := hasController && c.Members[member].Status == model.Evacuated && From(c).Unread != ""
		if stopped || again(c) == nil {
			return nil
		}

		return check(c)
	}
}

// readyToReboot holds when LINSTOR is in sync and member boots the controller's version.
func readyToReboot(member string) model.Check {
	return onCluster(func(c *model.Cluster, s *State) error {
		err := controllerLists(s)
		if err != nil {
			return err
		}

		return report([]error{Synced(c), startsControllers(member)(c)})
	})
}

// startsControllers holds when the satellite member starts at its next boot is the controller's version. When it is another its failure says which of the two to change.
func startsControllers(member string) model.Check {
	return onCluster(func(_ *model.Cluster, s *State) error {
		err := controllerRead(s)
		if err != nil {
			return err
		}

		err = stagedForGood(s, member)
		if errors.Is(err, model.ErrWontRecover) {
			return fmt.Errorf("%w. %s", err, toOneVersion(member, s.Nodes[member].Staged, s.Controller.Version))
		}

		return err
	})
}

// keepSizesStep clears the exact size of the volumes on member that grew by c or by the newest model, which has those that grew since.
func keepSizesStep(c *model.Cluster, member string) plan.Step {
	return plan.Step{
		Name: "keep the size of " + member + "'s volumes that grew",
		Say:  fmt.Sprintf("clear %s on the definition of each volume with a replica on %s whose device grew past it by this plan's model or by then, so the device keeps its size when %s attaches it again. It isn't set again, since LINSTOR takes it only before a replica is deployed", exactProperty, member, member),
		Do: func(ctx context.Context, a *plan.Action) error {
			planned, s := From(c), From(newest(a, c))
			volumes := stillGrown(planned, s, member)
			named := s.byName(volumes)

			for _, name := range slices.Sorted(maps.Keys(named)) {
				var sizes []string
				for _, v := range named[name] {
					sizes = append(sizes, fmt.Sprintf("%d KiB", largestIn(v, planned, s)))
				}

				a.Say(fmt.Sprintf("clear the exact size of %s, which keeps its %s", name, strings.Join(sizes, " and ")))
			}

			return clearExactSize(ctx, a, c, definitionsOf(volumes))
		},
		Done: orRebootUnderWay(c, member, noneGrewOn(c, member)),
	}
}

// stillGrown are the volumes on member that have their exact size in now and grew past it by planned or by now, since either can lack a size that the other has.
func stillGrown(planned, now *State, member string) []VolumeDefinition {
	return slices.DeleteFunc(now.on(member, now.Volumes), func(v VolumeDefinition) bool { return !v.Exact || largestIn(v, planned, now) <= v.SizeKiB })
}

// largestIn is the largest size in KiB of v's devices that counts in planned or in now, 0 when none does.
func largestIn(v VolumeDefinition, planned, now *State) int64 {
	var size int64

	for _, s := range []*State{planned, now} {
		for _, own := range s.Volumes {
			if own.Resource == v.Resource && own.Number == v.Number {
				size = max(size, s.largest(own))
			}
		}
	}

	return size
}

// noneGrewOn holds when the controller's lists were read and no volume on member that grew by planned or by now still has its exact size.
func noneGrewOn(planned *model.Cluster, member string) model.Check {
	return onCluster(func(_ *model.Cluster, s *State) error {
		err := controllerLists(s)
		if err != nil {
			return err
		}

		var errs []error

		for _, v := range stillGrown(From(planned), s, member) {
			errs = append(errs, fmt.Errorf("%s is larger than its exact size", s.volumeName(v.Resource)))
		}

		return report(errs)
	})
}

// startControllerStep starts ctl, which the controller runs in, on member.
func startControllerStep(c *model.Cluster, member string, ctl cluster.Instance) plan.Step {
	return plan.Step{
		Name: "start LINSTOR's controller on " + member,
		Say:  fmt.Sprintf("start %s, the instance LINSTOR's controller runs in, through Incus, before anything else on %s", refOf(ctl), member),
		Do: func(ctx context.Context, a *plan.Action) error {
			_, err := cluster.StartInstance(ctx, a, c, ctl)

			return err
		},
		Done: func(c *model.Cluster) error {
			local := cluster.From(c)
			if local.Unread != "" {
				return fmt.Errorf("the instances weren't read: %s", local.Unread)
			}

			if !slices.Contains(thatRun(local.Instances), refOf(ctl)) {
				return fmt.Errorf("%s isn't running", refOf(ctl))
			}

			return nil
		},
	}
}

// startStoppedName is the name of the step that starts what stopped on member.
func startStoppedName(member string) string {
	return "start what stopped on " + member
}

// noteRanStep keeps what runs on member beside ctl by the newest model, in place of any earlier list. It has no Keeps, since the list is for a step of the same plan, which a command or a person carries out too.
func noteRanStep(c *model.Cluster, member string, ctl cluster.Instance) plan.Step {
	return plan.Step{
		Name:  "note what runs on " + member,
		Say:   fmt.Sprintf("note the instances that run on %s beside %s", member, refOf(ctl)),
		Again: true,
		Do: func(ctx context.Context, a *plan.Action) error {
			now := newest(a, c)

			unread := cluster.From(now).Unread
			if unread != "" {
				return fmt.Errorf("the instances weren't read: %s", unread)
			}

			apps := slices.DeleteFunc(instancesOn(now, member), func(i cluster.Instance) bool { return refOf(i) == refOf(ctl) })

			// Incus lists what is on a member it can't connect to in Error, whether it runs or not.
			apps, err := cluster.ReadInError(ctx, a.Target, c, apps)
			if err != nil {
				return fmt.Errorf("what Incus lists in Error on %s wasn't read: %w", member, err)
			}

			apps = slices.DeleteFunc(apps, func(i cluster.Instance) bool { return i.Member != member })
			refs := slices.Sorted(slices.Values(thatRun(apps)))

			ran := make([]cluster.KeptInstance, len(refs))
			for n, ref := range refs {
				ran[n].Project, ran[n].Name, _ = strings.Cut(ref, "/")
			}

			said := "running on " + member + ": " + cmp.Or(strings.Join(refs, ", "), "none")

			unknown := withStatus(apps, api.Error)
			if len(unknown) > 0 {
				said += ", not known whether they run: " + strings.Join(unknown, ", ")
			}

			a.Say(said)

			if len(ran) == 0 {
				return a.Keep(moduleName, nil)
			}

			return a.Keep(moduleName, Kept{Ran: map[string][]cluster.KeptInstance{member: ran}})
		},
	}
}

// startStoppedStep starts each instance that noteRanStep kept and that doesn't run, wherever it is now, and removes the list once all of them run. The record decides whether it ran, since they can run before it as after it.
func startStoppedStep(c *model.Cluster, member string) plan.Step {
	return plan.Step{
		Name: startStoppedName(member),
		Say:  fmt.Sprintf("start through Incus each instance that ran on %s before its evacuation and is still stopped, since the restore leaves one whose start failed before it", member),
		Do: func(ctx context.Context, a *plan.Action) error {
			now := From(newest(a, c))
			ran := now.Kept.Ran[member]
			errs := make([]error, len(ran))

			var wg sync.WaitGroup
			for n, i := range ran {
				wg.Go(func() { errs[n] = startUntilItRuns(ctx, a, c, cluster.Instance{Project: i.Project, Name: i.Name}) })
			}

			wg.Wait()

			if ctx.Err() != nil {
				return ctx.Err()
			}

			err := report(errs)
			if err == nil {
				return a.Keep(moduleName, nil)
			}

			// A resume has no wait on the controller before this step.
			way := withController(controllerLists(now))
			if way != "" {
				return fmt.Errorf("%w. %s", err, way)
			}

			return err
		},
	}
}

// startUntilItRuns starts i unless it is gone, until two looks in a row find it running, since Incus lists one as Running too while it cleans up after one that ended. A start that fails or doesn't last is tried again within startWithin, since Incus may be trying i at that very time. After that it only looks, and ends at the first look that finds i stopped or the second that finds it running.
func startUntilItRuns(ctx context.Context, a *plan.Action, c *model.Cluster, i cluster.Instance) error {
	end := time.Now().Add(startWithin)
	started, ran := false, false
	failure := fmt.Errorf("%s: it stopped again", refOf(i))

	for over := false; ; over = !time.Now().Before(end) {
		var (
			asked, runs bool
			err         error
		)

		if over {
			runs, err = isRunning(ctx, a, c, i)
		} else {
			asked, err = cluster.StartInstance(ctx, a, c, i)
			runs = err == nil && !asked
		}

		switch {
		case runs && ran:
			return nil
		case err != nil && isGone(ctx, a, c, i):
			a.Say(fmt.Sprintf("left alone: %s, it is gone", refOf(i)))

			return nil
		case err != nil:
			failure = err
		case asked:
			failure = fmt.Errorf("%s: it was started and stopped again", refOf(i))

			if !started {
				a.Say(fmt.Sprintf("started: %s, it didn't run", refOf(i)))
			}

			started = true
		}

		if over && !runs {
			return failure
		}

		ran = runs

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(startRetry):
		}
	}
}

// isRunning reports whether Incus reads i as an instance that runs.
func isRunning(ctx context.Context, a *plan.Action, c *model.Cluster, i cluster.Instance) (bool, error) {
	srv, err := a.Target.Cluster(ctx, c)
	if err != nil {
		return false, err
	}

	now, _, err := srv.UseProject(i.Project).GetInstance(i.Name)
	if err != nil {
		return false, fmt.Errorf("%s: %w", refOf(i), err)
	}

	return cluster.IsRunning(now.Status), nil
}

// isGone reports whether Incus answers that it has no instance i.
func isGone(ctx context.Context, a *plan.Action, c *model.Cluster, i cluster.Instance) bool {
	_, err := isRunning(ctx, a, c, i)

	return api.StatusErrorCheck(err, http.StatusNotFound)
}

// withStatus are those of instances with status, as project/name.
func withStatus(instances []cluster.Instance, status api.StatusCode) []string {
	return refsWith(instances, func(s string) bool { return s == status.String() })
}

// thatRun are those of instances that run, as project/name.
func thatRun(instances []cluster.Instance) []string {
	return refsWith(instances, cluster.IsRunning)
}

// refsWith are those of instances for whose status has is true, as project/name.
func refsWith(instances []cluster.Instance, has func(status string) bool) []string {
	var refs []string

	for _, i := range instances {
		if has(i.Status) {
			refs = append(refs, refOf(i))
		}
	}

	return refs
}

// instancesOn are c's instances on member.
func instancesOn(c *model.Cluster, member string) []cluster.Instance {
	return slices.DeleteFunc(slices.Clone(cluster.From(c).Instances), func(i cluster.Instance) bool { return i.Member != member })
}

// canBeRestored holds when LINSTOR is in sync, and while an instance that ran on member in planned is stopped there as soon as every replica on member can be opened, since what still syncs then only keeps that instance down.
func canBeRestored(planned *model.Cluster, member string) model.Check {
	ran := thatRun(instancesOn(planned, member))

	return onCluster(func(c *model.Cluster, s *State) error {
		stopped := withStatus(instancesOn(c, member), api.Stopped)
		down := slices.ContainsFunc(ran, func(ref string) bool { return slices.Contains(stopped, ref) })

		err := Synced(c)
		if err == nil || !down || controllerLists(s) != nil {
			return err
		}

		errs := []error{satelliteOnline(c, s, member)}

		for _, r := range s.Resources {
			for _, replica := range r.Replicas {
				if replica.Node == member {
					errs = append(errs, s.usable(r, replica))
				}
			}
		}

		if report(errs) == nil {
			return nil
		}

		// The remedy runs once the report stands still, so what syncs has to show in it.
		return report(append(errs, syncing(s)...))
	})
}

// syncing are the disks of s that sync, each with how far it is.
func syncing(s *State) []error {
	var errs []error

	for _, r := range s.Resources {
		for _, replica := range r.Replicas {
			for _, disk := range replica.Disks {
				if hasPercentage(disk) {
					errs = append(errs, fmt.Errorf("%s on %s has a disk %s", s.volumeName(r.Name), replica.Node, disk))
				}
			}
		}
	}

	return errs
}

// usable holds when r's replica can be opened on its node: with its connected peers it is a majority and has the votes, and it or one of them has the data. A tie isn't enough, since a tie breaker keeps a quorum and gives none.
func (s *State) usable(r Resource, replica Replica) error {
	name, all := s.volumeName(r.Name), len(r.Replicas)

	var (
		peers []Replica // those it is connected to
		lost  []string  // the nodes of the others with a disk
	)

	for _, p := range r.Replicas {
		switch {
		case p.Node == replica.Node:
		case replica.Connections[p.Node] == connected:
			peers = append(peers, p)
		case hasDisk(p):
			lost = append(lost, p.Node)
		}
	}

	switch {
	case !isMajority(len(peers)+1, all):
		counted, _ := count(all-1, "peer")

		return fmt.Errorf("%s on %s reaches %d of its %s", name, replica.Node, len(peers), counted)
	case !haveTheVotes(append(peers, replica), r.Replicas, false):
		return fmt.Errorf("%s on %s needs more than half of its %d replicas with a disk and doesn't reach %s", name, replica.Node, tally(r.Replicas, hasDisk), strings.Join(lost, " and "))
	case !isUpToDate(replica) && !slices.ContainsFunc(peers, mayBeUpToDate):
		return fmt.Errorf("%s on %s isn't up to date and reaches no peer that is", name, replica.Node)
	}

	return nil
}

// mayBeUpToDate reports whether r has a disk and none that is known to be behind or lost. A satellite of another version than the controller's gives no state of its own.
func mayBeUpToDate(r Replica) bool {
	return !r.Diskless && !slices.ContainsFunc(r.Disks, func(disk string) bool { return disk != "" && disk != upToDate })
}

// gaveNothing reports whether err is that the controller gave no answer or no lists.
func gaveNothing(err error) bool {
	return errors.Is(err, errListsUnread) || errors.Is(err, errControllerUnread)
}

// withController is how a wait goes on when it failed because the controller gave no answer or no lists, "" after any other report.
func withController(report error) string {
	if gaveNothing(report) {
		return bringController + ", and resume the operation"
	}

	return ""
}

// beforeRestore is how a wait between member's boot and its restore goes on when it fails. What ran on member may be down until the restore.
func beforeRestore(p *plan.Plan, member string) func(report error) string {
	return func(report error) string {
		controller := withController(report)
		if controller != "" {
			return controller
		}

		way := incusos.RestoreAdvice(p, member, "")

		journal := journalOf(member)(report)
		if journal != "" {
			return journal + ". " + way
		}

		return way
	}
}
