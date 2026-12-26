package linstor

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	golinstor "github.com/LINBIT/golinstor/client"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/plan"
)

// reconnectTime is how long a power-off's gate rides out what one observation can miss on a cluster that is well, as a satellite that connects anew.
const reconnectTime = 10 * time.Second

// The deadlines of the waits, before a power-off's first member goes off and before a power-on's first app starts.
const (
	stoppedDeadline = 5 * time.Minute  // in sync once the apps have stopped
	idleDeadline    = 2 * time.Minute  // no replica in use
	resyncDeadline  = 15 * time.Minute // in sync once every member is back
)

// satellitesDeadline is how long a power-on waits for every member's satellite, before the wait on Synced. Tests shorten it.
var satellitesDeadline = 5 * time.Minute

// syncName is the name of the gate and the waits on Synced.
const syncName = "LINSTOR is in sync"

var (
	_ cluster.PowerOffer     = Module{}
	_ cluster.PowerOner      = Module{}
	_ cluster.Infrastructure = Module{}
)

// Infrastructure is the instance the controller runs in, none while that isn't known.
func (Module) Infrastructure(c *model.Cluster) []cluster.Instance {
	ctl := From(c).Controller
	if ctl.Instance == "" {
		return nil
	}

	return []cluster.Instance{{Project: ctl.Project, Name: ctl.Instance}}
}

// AppsRunning adds the gates, and clears the exact size of each volume that grew. That comes before the first stop, since a stop can have LINSTOR shrink a device back to its exact size.
func (Module) AppsRunning(p *plan.Plan, c *model.Cluster, _ cluster.PowerOffArgs) {
	if !powersOff(p, c) {
		return
	}

	s := From(c)

	if s.Controller.Instance == "" && s.Controller.InstanceUnread == "" {
		p.Note(inNoInstance(s.Controller.Connection))
	}

	p.GateWithin("LINSTOR's controller is known", reconnectTime, controllerLeftRunning(p, c))
	p.Gate("no infrastructure has a volume on LINSTOR", noInfrastructureOnLINSTOR(p))
	p.GateWithin(syncName, reconnectTime, Synced)
	p.Gate("every member starts the controller's satellite", ControllerAnswers)
	p.GateWithin("whether each replica is in use is known", reconnectTime, UseKnown)
	p.Gate("the size of every exact volume was read", sizesPlanned(p, c))
	p.Gate("no volume grew since this was planned", noneGrewBut(p, grown(s)))

	volumes := grownByName(s)
	for _, name := range slices.Sorted(maps.Keys(volumes)) {
		p.Step(clearStep(c, name, volumes[name]))
	}
}

// AppsStopped waits until LINSTOR is in sync and no replica is in use.
func (Module) AppsStopped(p *plan.Plan, c *model.Cluster, _ cluster.PowerOffArgs) {
	if !powersOff(p, c) {
		return
	}

	p.Wait(plan.Wait{
		Name:     syncName,
		Check:    Synced,
		Deadline: stoppedDeadline,
		OnFailure: func(error) string {
			return "The apps are stopped. LINSTOR has to be in sync before a member goes off and before an app starts again. See to what the report names and resume the operation"
		},
	})
	p.Wait(plan.Wait{
		Name:     "no replica is in use",
		Check:    Idle,
		Deadline: idleDeadline,
		OnFailure: func(error) string {
			return "Stop what still uses them and resume the operation. Once it is abandoned, virga cluster poweron starts the apps again"
		},
	})
}

// InfrastructureRunning waits for every member's satellite and until LINSTOR is in sync, on a cluster whose Incus uses a controller.
func (Module) InfrastructureRunning(p *plan.Plan, c *model.Cluster, _ cluster.PowerOnArgs) {
	if From(c).Controller.Connection == "" {
		return
	}

	p.Wait(plan.Wait{Name: "every member's satellite is online", Check: everySatelliteOnline, Deadline: satellitesDeadline, OnFailure: startController})
	p.Wait(plan.Wait{Name: syncName, Check: Synced, Deadline: resyncDeadline, OnFailure: startController})
}

// startController is how to go on after a power-on's wait whose last report is that the controller wasn't read. The power-off may have stopped it as an app, and no app starts before the wait holds.
func startController(report error) string {
	if !errors.Is(report, errListsUnread) {
		return ""
	}

	return "If LINSTOR's controller runs in an instance that is stopped, start it with incus start and resume the operation"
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

	return fmt.Sprintf("no instance of this cluster shows the address of LINSTOR's controller, %s. If one runs it all the same, it is stopped as an app", strings.Join(hosts, " or "))
}

// controllerLeftRunning holds when it is known which instance the controller runs in, if any, and p, planned from planned, leaves that one running.
func controllerLeftRunning(p *plan.Plan, planned *model.Cluster) model.Check {
	return onCluster(func(_ *model.Cluster, s *State) error {
		ctl := s.Controller

		switch {
		case ctl.InstanceUnread != "":
			return fmt.Errorf("the instance it runs in isn't known and could be stopped as an app: %s", ctl.InstanceUnread)
		case ctl.Instance == "" || namedAsInfrastructure(p, planned, ctl.Project, ctl.Instance):
			return nil
		}

		return model.WontRecover(fmt.Errorf("it runs in %s/%s, which wasn't known when this was planned and would be stopped as an app. %s", ctl.Project, ctl.Instance, startAgain(p)))
	})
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
			return fmt.Errorf("which pools are on LINSTOR isn't known: %s", local.PoolsUnread)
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

// noneGrewBut holds when every volume that grew has the definition of one of cleared, those whose exact size p clears. Any other would shrink back.
func noneGrewBut(p *plan.Plan, cleared []VolumeDefinition) model.Check {
	return onCluster(func(_ *model.Cluster, s *State) error {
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

// grownByName are the volumes of s that grew, by what a person knows them by, which a virtual machine's two share as they share their definition.
func grownByName(s *State) map[string][]VolumeDefinition {
	volumes := map[string][]VolumeDefinition{}

	for _, v := range grown(s) {
		name := s.volumeName(v.Resource)
		volumes[name] = append(volumes[name], v)
	}

	return volumes
}

// clearStep clears the exact size on the definitions of volumes, all of them known as name and grown in c.
func clearStep(c *model.Cluster, name string, volumes []VolumeDefinition) plan.Step {
	s := From(c)

	var (
		definitions []string
		larger      int64
	)

	for _, v := range volumes {
		if !slices.Contains(definitions, v.Resource) {
			definitions = append(definitions, v.Resource)
		}

		larger = max(larger, s.largest(v)-v.SizeKiB)
	}

	return plan.Step{
		Name: "clear the exact size of " + name,
		Say:  fmt.Sprintf("clear %s on the definition of %s, whose device is %d KiB larger, so the device keeps its size. It isn't set again, since LINSTOR takes it only before a replica is deployed. Incus drops it too when it resizes a volume", exactProperty, name, larger),
		Do: func(ctx context.Context, a *plan.Action) error {
			client, err := controllerOf(ctx, a, c, s.Controller.Version)
			if err != nil {
				return err
			}

			for _, definition := range definitions {
				err := client.ResourceDefinitions.Modify(ctx, definition, golinstor.GenericPropsModify{DeleteProps: golinstor.DeleteProps{exactProperty}})
				if err != nil && !errors.Is(err, golinstor.NotFoundError) { // a volume that is gone has no device to shrink
					return answered(err)
				}
			}

			return nil
		},
		Done: cleared(name, definitions),
	}
}

// cleared holds when the controller's lists were read and none of definitions, known as name, has an exact size. One that is gone has none.
func cleared(name string, definitions []string) model.Check {
	return onCluster(func(_ *model.Cluster, s *State) error {
		switch {
		case s.Unread != "":
			return listsUnread(s)
		case s.Controller.Connection == "":
			return errUnset
		case slices.ContainsFunc(s.Volumes, func(v VolumeDefinition) bool { return v.Exact && slices.Contains(definitions, v.Resource) }):
			return fmt.Errorf("%s still has its exact size", name)
		}

		return nil
	})
}
