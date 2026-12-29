package linstor

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/plan"
)

// The deadlines of the waits, before a power-off's first member goes off and before a power-on's first app starts.
const (
	stoppedDeadline = 5 * time.Minute  // in sync once the apps have stopped
	idleDeadline    = 2 * time.Minute  // no replica in use
	resyncDeadline  = 15 * time.Minute // in sync once every member is back
)

// satellitesDeadline is how long a power-on waits for every member's satellite, before the wait on Synced. Tests shorten it.
var satellitesDeadline = 5 * time.Minute

// The names of the gate and the waits on Synced, and of the gate on the instance the controller runs in.
const (
	syncName     = "LINSTOR is in sync"
	instanceGate = "LINSTOR's controller is known"
)

// The ways on of a power-off that began and of a power-on.
const (
	// powerOnInstead is for a controller that isn't read. When the power-off stopped it as an app, a resume would only stop it again.
	powerOnInstead = "Abandon this operation and run virga cluster poweron"

	// seeToReport is for any other report on a resume. A power-on starts no app before LINSTOR is in sync either.
	seeToReport = "See to what the report names and resume the operation. If the apps have to run before that, abandon it and start those that are stopped with incus start"

	// startController comes before what to do once it runs.
	startController = "If LINSTOR's controller runs in an instance that is stopped, start it with incus start and "
)

var (
	_ cluster.PowerOffer     = Module{}
	_ cluster.PowerOner      = Module{}
	_ cluster.Infrastructure = Module{}
)

// Infrastructure names the instance that the controller runs in as
// infrastructure, which is an instance that the cluster itself needs. A
// power-off doesn't stop such an instance. The result has the project and the
// name of the instance and no other field. It is nil while the model has no
// instance for the controller.
func (Module) Infrastructure(c *model.Cluster) []cluster.Instance {
	ctl := From(c).Controller
	if ctl.Instance == "" {
		return nil
	}

	return []cluster.Instance{{Project: ctl.Project, Name: ctl.Instance}}
}

// AppsRunning adds the part of the module that comes before the apps stop to
// the plan of virga cluster poweroff. It adds nothing when Incus uses no
// controller, and on a resume after an earlier run began to power a member off.
//
// The gates make sure of these things:
//
//   - The instance that the controller runs in is known, and the power-off
//     leaves it running.
//   - No instance that a module names as infrastructure has a volume on
//     LINSTOR.
//   - LINSTOR is in sync, as [Synced] says.
//   - Every member has the version of the controller staged, as
//     [ControllerAnswers] says.
//   - The satellites say of each replica whether it is in use, as [UseKnown]
//     says.
//   - The size of every volume with an exact size was read, as [SizesRead]
//     says, and no volume grew after the plan was made.
//
// For each volume whose DRBD device is larger than its exact size, a step
// clears DrbdOptions/ExactSize on the resource definition, so that the device
// keeps its size. These steps come before the first stop, because a stop can
// make LINSTOR shrink a device back to its exact size.
func (Module) AppsRunning(p *plan.Plan, c *model.Cluster, _ cluster.PowerOffArgs) {
	if !powersOff(p, c) {
		return
	}

	s := From(c)

	if s.Controller.Instance == "" && s.Controller.InstanceUnread == "" {
		p.Note(inNoInstance(s.Controller.Connection))
	}

	p.GateWithin(instanceGate, reconnectTime, unjudgedWithout(syncName, controllerLeftRunning(p, c)))
	p.Gate("no infrastructure has a volume on LINSTOR", unjudgedWithoutInstance(p, resumable(p, noInfrastructureOnLINSTOR(p))))
	p.GateWithin(syncName, syncedWithin(c), syncedOrWayOn(p))
	p.Gate("every member starts the controller's satellite", unjudgedWithout(syncName, resumable(p, ControllerAnswers)))
	p.GateWithin("whether each replica is in use is known", reconnectTime, unjudgedWithout(syncName, resumable(p, UseKnown)))
	p.Gate("the size of every exact volume was read", unjudgedWithout(syncName, sizesPlanned(p, c)))
	p.Gate("no volume grew since this was planned", unjudgedWithout(syncName, noneGrewBut(p, grown(s))))

	volumes := s.byName(grown(s))
	for _, name := range slices.Sorted(maps.Keys(volumes)) {
		p.Step(clearStep(c, name, volumes[name]))
	}
}

// AppsStopped adds two waits to the plan of virga cluster poweroff, after the
// apps stopped and before the first member powers off. The first wait is up to
// 5 minutes until LINSTOR is in sync, as [Synced] says. The second wait is up
// to 2 minutes until no replica is in use, as [Idle] says.
//
// AppsStopped adds nothing in the cases in which [Module.AppsRunning] adds
// nothing.
func (Module) AppsStopped(p *plan.Plan, c *model.Cluster, _ cluster.PowerOffArgs) {
	if !powersOff(p, c) {
		return
	}

	p.Wait(plan.Wait{
		Name:      syncName,
		Check:     Synced,
		Deadline:  stoppedDeadline,
		OnFailure: afterStops("The apps are stopped. LINSTOR has to be in sync before a member goes off and before an app starts again. See to what the report names and resume the operation"),
	})
	p.Wait(plan.Wait{
		Name:      "no replica is in use",
		Check:     Idle,
		Deadline:  idleDeadline,
		OnFailure: afterStops("Stop what still uses them or see to the satellite the report names, and resume the operation. Once it is abandoned, virga cluster poweron starts the apps again when LINSTOR is in sync"),
	})
}

// InfrastructureRunning adds two waits to the plan of virga cluster poweron,
// after the infrastructure runs and before the first app starts. The first wait
// is up to 5 minutes until the satellite of every member is ONLINE. The second
// wait is up to 15 minutes until LINSTOR is in sync, as [Synced] says.
//
// InfrastructureRunning adds nothing when Incus uses no controller.
func (Module) InfrastructureRunning(p *plan.Plan, c *model.Cluster, _ cluster.PowerOnArgs) {
	if From(c).Controller.Connection == "" {
		return
	}

	p.Wait(plan.Wait{Name: "every member's satellite is online", Check: everySatelliteOnline, Deadline: satellitesDeadline, OnFailure: beforeStarts(p)})
	p.Wait(plan.Wait{Name: syncName, Check: Synced, Deadline: resyncDeadline, OnFailure: beforeStarts(p)})
}

// syncedOrWayOn is Synced, whose failure says how p, a power-off, goes on where the report itself doesn't.
func syncedOrWayOn(p *plan.Plan) model.Check {
	return func(c *model.Cluster) error {
		err := Synced(c)
		unread := errors.Is(err, errListsUnread)

		switch {
		case err == nil:
			return nil
		case unread && p.Resumed():
			return fmt.Errorf("%w. %s", err, powerOnInstead)
		case unread:
			return fmt.Errorf("%w. %sstart the power-off again", err, startController)
		case p.Resumed():
			return fmt.Errorf("%w. %s", err, seeToReport)
		}

		return err
	}
}

// resumable is check, whose failure on a resume says how p, a power-off, goes on. Where LINSTOR isn't in sync the gate on that says it.
func resumable(p *plan.Plan, check model.Check) model.Check {
	return func(c *model.Cluster) error {
		err := check(c)
		if err == nil || !p.Resumed() || Synced(c) != nil {
			return err
		}

		return fmt.Errorf("%w. %s", err, seeToReport)
	}
}

// afterStops is how a power-off goes on after a wait that follows its stops: as way says, and by a power-on while the controller isn't read.
func afterStops(way string) func(report error) string {
	return func(report error) string {
		if errors.Is(report, errListsUnread) {
			return "The apps are stopped. " + powerOnInstead
		}

		return way
	}
}

// beforeStarts is how p, a power-on, goes on after a wait before its first start. The power-off may have stopped the controller as an app, which no step of p starts before the wait holds.
func beforeStarts(p *plan.Plan) func(report error) string {
	return func(report error) string {
		if errors.Is(report, errListsUnread) {
			return startController + "resume the operation"
		}

		const way = "LINSTOR has to be in sync first. See to what the report names and resume the operation. incus start starts an app that can't wait"

		if cluster.AppStartsBegan(p) {
			return way
		}

		return "No app was started. " + way
	}
}

// powersOff reports whether the module has a part in p, a power-off of c: c's Incus uses a controller, and no earlier run began to power a member off.
func powersOff(p *plan.Plan, c *model.Cluster) bool {
	return From(c).Controller.Connection != "" && !cluster.PowerOffBegan(p, c)
}

// inNoInstance is the note on the controller at connection, whose address no instance shows.
func inNoInstance(connection string) string {
	var hosts []string

	urls, _ := controllerURLs(connection) // the observation reached one of them
	for _, u := range urls {
		hosts = append(hosts, u.Hostname())
	}

	return fmt.Sprintf("no instance of this cluster shows the address of LINSTOR's controller, %s. If one runs it all the same, it is stopped as an app unless a module names it as infrastructure", strings.Join(hosts, " or "))
}

// controllerLeftRunning holds when it is known which instance the controller runs in, if any, and p, planned from planned, leaves that one running.
func controllerLeftRunning(p *plan.Plan, planned *model.Cluster) model.Check {
	known := resumable(p, instanceKnown(p))

	return onCluster(func(c *model.Cluster, s *State) error {
		err := known(c)
		if err != nil {
			return err
		}

		ctl := s.Controller
		if ctl.Instance == "" || namedAsInfrastructure(p, planned, ctl.Project, ctl.Instance) {
			return nil
		}

		return model.WontRecover(fmt.Errorf("it runs in %s/%s, which wasn't known when this was planned and would be stopped as an app. %s", ctl.Project, ctl.Instance, startAgain(p)))
	})
}

// instanceKnown holds when it is known which instance the controller runs in, if any. An app that is broken for good never has the state that would tell, so p goes on once it is gone.
func instanceKnown(p *plan.Plan) model.Check {
	return func(c *model.Cluster) error {
		s := From(c)

		reason := s.Controller.InstanceUnread
		if reason == "" {
			return nil
		}

		why := errors.New(reason)

		// Without a controller that answers there was no address to look for.
		if reason == s.Controller.Unread {
			why = controllerRead(s)
		}

		err := fmt.Errorf("the instance it runs in isn't known and could be stopped as an app: %w", why)

		switch {
		case !strings.HasPrefix(reason, cluster.NoState):
			return err
		case p.Resumed():
			return fmt.Errorf("%w. Delete it if it is broken for good", err)
		}

		return fmt.Errorf("%w. Delete it if it is broken for good and start the power-off again", err)
	}
}

// unjudgedWithoutInstance is check, of p's infrastructure. While it isn't known which instance the controller runs in, one that holds hasn't looked at that instance and waits on instanceGate.
func unjudgedWithoutInstance(p *plan.Plan, check model.Check) model.Check {
	known := instanceKnown(p)

	return func(c *model.Cluster) error {
		err := check(c)
		if err != nil {
			return err
		}

		return model.Unjudged(known(c), instanceGate)
	}
}

// namedAsInfrastructure reports whether a module of p names the instance name of project as infrastructure of c.
func namedAsInfrastructure(p *plan.Plan, c *model.Cluster, project, name string) bool {
	return slices.ContainsFunc(plan.Hooks[cluster.Infrastructure](p), func(h cluster.Infrastructure) bool {
		return slices.ContainsFunc(h.Infrastructure(c), func(i cluster.Instance) bool { return i.Project == project && i.Name == name })
	})
}

// noInfrastructureOnLINSTOR holds when no instance that a module of p names as infrastructure has a volume on LINSTOR. A power-off leaves it running, so a replica of the volume stays in use.
func noInfrastructureOnLINSTOR(p *plan.Plan) model.Check {
	return onCluster(func(c *model.Cluster, _ *State) error {
		local := cluster.From(c)
		if local.PoolsUnread != "" {
			return fmt.Errorf("Virga can't tell which pools are on LINSTOR: %s", local.PoolsUnread)
		}

		var errs []error

		for _, i := range local.Instances {
			for _, pool := range i.Pools {
				if local.Drivers[pool].Name == driver && namedAsInfrastructure(p, c, i.Project, i.Name) {
					errs = append(errs, fmt.Errorf("%s is infrastructure and has a volume in the LINSTOR pool %s. Move it to a local pool first", refOf(i), pool))
				}
			}
		}

		return report(errs)
	})
}

// sizesPlanned is SizesRead on planned, the model p was planned from, whatever model it is asked on. By a resume no container may be left to read a size through, and none started since changes the record.
func sizesPlanned(p *plan.Plan, planned *model.Cluster) model.Check {
	return func(*model.Cluster) error {
		err := SizesRead(planned)
		if err != nil && p.Resumed() {
			return fmt.Errorf("%w. %s", err, startAgain(p))
		}

		return err
	}
}

// noneGrewBut holds when the lists were read and every volume that grew has the definition of one of cleared, those whose exact size p clears. Any other would shrink back.
func noneGrewBut(p *plan.Plan, cleared []VolumeDefinition) model.Check {
	return onCluster(func(c *model.Cluster, s *State) error {
		err := listsRead(c, s)
		if err != nil {
			return err
		}

		var names []string

		for _, v := range grown(s) {
			if !slices.ContainsFunc(cleared, func(c VolumeDefinition) bool { return c.Resource == v.Resource }) {
				names = append(names, s.volumeName(v.Resource))
			}
		}

		if len(names) == 0 {
			return nil
		}

		slices.Sort(names)

		return fmt.Errorf("%s grew since this was planned. %s", strings.Join(slices.Compact(names), " and "), startAgain(p))
	})
}

// startAgain says how to get a plan of the cluster as it is now.
func startAgain(p *plan.Plan) string {
	if p.Resumed() {
		return "Abandon this operation and start the power-off again"
	}

	return "Start the power-off again"
}

// clearStep clears the exact size on the definitions of volumes, all of them known as name and grown in c.
func clearStep(c *model.Cluster, name string, volumes []VolumeDefinition) plan.Step {
	s, definitions := From(c), definitionsOf(volumes)

	var larger int64

	for _, v := range volumes {
		larger = max(larger, s.largest(v)-v.SizeKiB)
	}

	return plan.Step{
		Name: "clear the exact size of " + name,
		Say:  fmt.Sprintf("clear %s on the definition of %s, whose device is %d KiB larger, so the device keeps its size. It isn't set again, since LINSTOR takes it only before a replica is deployed. Incus drops it too when it resizes a volume", exactProperty, name, larger),
		Do: func(ctx context.Context, a *plan.Action) error {
			return clearExactSize(ctx, a, c, definitions)
		},
		Done: cleared(name, definitions),
	}
}

// cleared holds when the controller's lists were read and none of definitions, known as name, has an exact size. One that is gone has none.
func cleared(name string, definitions []string) model.Check {
	return onCluster(func(_ *model.Cluster, s *State) error {
		err := controllerLists(s)
		if err != nil {
			return err
		}

		if slices.ContainsFunc(s.Volumes, func(v VolumeDefinition) bool { return v.Exact && slices.Contains(definitions, v.Resource) }) {
			return fmt.Errorf("%s still has its exact size", name)
		}

		return nil
	})
}
