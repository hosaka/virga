package cluster

import (
	"fmt"
	"slices"
	"strings"

	"github.com/lxc/incus/v7/shared/api"
	"github.com/lxc/incus/v7/shared/util"

	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/plan"
)

var _ incusos.Rebooter = Module{}

// stoppingModes are the values of cluster.evacuate that stop an instance in place of moving it.
var stoppingModes = []string{"stop", "stateful-stop", "force-stop"}

// Stays reports whether an evacuation as configured stops i on its member.
func (i Instance) Stays() bool {
	byDevice := len(i.FixedBy) > 0 && (i.Evacuate == "" || i.Evacuate == "auto")

	return byDevice || slices.Contains(stoppingModes, i.Evacuate)
}

// BeforeReboot adds the gate that the instances on the member were read, and notes what its evacuation does to them.
func (Module) BeforeReboot(p *plan.Plan, c *model.Cluster, a incusos.RebootArgs) {
	p.Gate("the instances on "+a.Member+" were read", instancesRead)

	for _, note := range evacuationNotes(p, c, a.Member) {
		p.Note(note)
	}
}

// AfterReboot adds the postcondition that what ran on the member runs again.
func (Module) AfterReboot(p *plan.Plan, c *model.Cluster, a incusos.RebootArgs) {
	p.Post("what ran on "+a.Member+" runs again", runsAgain(c, a.Member))
}

// AfterRestore adds nothing, since the postcondition waits for what ran on the member.
func (Module) AfterRestore(*plan.Plan, *model.Cluster, incusos.RebootArgs) {}

// evacuationNotes say what evacuating member does to the instances c has on it. One note says it when a module of p stops them all. Else each is stopped already or starts where it moves, stops by its cluster.evacuate or by a device, may fail, or moves with or without a copy of its data.
func evacuationNotes(p *plan.Plan, c *model.Cluster, member string) []string {
	mode, why := incusos.EvacuationMode(p, c, member)
	if mode != "" {
		return []string{fmt.Sprintf("evacuating %s stops every instance on it: %s", member, why)}
	}

	s := From(c)
	if s.Unread != "" {
		return []string{fmt.Sprintf("the cluster's instances weren't read, so what evacuating %s moves and stops is unknown: %s", member, s.Unread)}
	}

	if s.PoolsUnread != "" {
		return []string{fmt.Sprintf("the cluster's pools weren't read, so what evacuating %s moves and stops is unknown: %s", member, s.PoolsUnread)}
	}

	var already, starting, stopped, fixed, failing, copied, moved []string

	for _, i := range sortedInstances(c) {
		if i.Member != member {
			continue
		}

		local := slices.DeleteFunc(slices.Clone(i.Pools), s.remote)

		stays := i.Stays()

		if i.Status == api.Stopped.String() {
			// Incus starts a stopped instance it moves when its boot.autostart is true.
			if !stays && util.IsTrue(i.Autostart) {
				starting = append(starting, i.ref())
			} else {
				already = append(already, i.ref())
			}

			// The evacuation has nothing of it to stop.
			if stays {
				continue
			}
		}

		switch {
		case slices.Contains(stoppingModes, i.Evacuate):
			stopped = append(stopped, i.ref())
		case stays:
			fixed = append(fixed, withDevices(i))
		case len(i.FixedBy) > 0:
			failing = append(failing, withDevices(i))
		case len(local) > 0:
			copied = append(copied, fmt.Sprintf("%s (pool %s)", i.ref(), strings.Join(local, ", ")))
		default:
			moved = append(moved, i.ref())
		}
	}

	alreadyFormat := "%[2]s is stopped already and stays so, the restore starts only what ran"
	if len(already) > 1 {
		alreadyFormat = "%[2]s are stopped already and stay so, the restore starts only what ran"
	}

	lines := []struct {
		refs   []string
		format string // of the member, then the refs
	}{
		{stopped, "evacuating %[1]s stops %[2]s, as their cluster.evacuate says, and the restore starts them"},
		{fixed, "evacuating %[1]s stops %[2]s, which a device keeps on %[1]s, and the restore starts them"},
		{already, alreadyFormat},
		{starting, "evacuating %[1]s starts %[2]s, stopped now, on the member they move to, as their boot.autostart says"},
		{failing, "evacuating %[1]s may fail on %[2]s, whose cluster.evacuate asks for a move that a device can't make"},
		{copied, "evacuating %[1]s moves %[2]s to another member with a copy of their data on a local pool, and the restore copies them back"},
		{moved, "evacuating %[1]s moves %[2]s, whose volumes are on remote pools"},
	}

	var notes []string

	for _, line := range lines {
		if len(line.refs) > 0 {
			notes = append(notes, fmt.Sprintf(line.format, member, strings.Join(line.refs, ", ")))
		}
	}

	if len(notes) == 0 {
		return []string{fmt.Sprintf("no instance is on %s, so evacuating it moves and stops nothing", member)}
	}

	if s.VolumesUnread != "" {
		notes = append(notes, fmt.Sprintf("the pools' volumes weren't all listed, so which instances a device keeps on %s and which are copied isn't known: %s", member, s.VolumesUnread))
	}

	if s.NetworksUnread != "" {
		notes = append(notes, fmt.Sprintf("the networks of the cluster weren't read, so an instance on a bridge can stop where this says that it moves: %s", s.NetworksUnread))
	}

	return notes
}

// withDevices is i by project and name, with the devices that keep it on its member.
func withDevices(i Instance) string {
	return fmt.Sprintf("%s (device %s)", i.ref(), strings.Join(i.FixedBy, ", "))
}

// runsAgain holds when each instance planned has Running on member is Running in c, on any member.
func runsAgain(planned *model.Cluster, member string) model.Check {
	ran := slices.DeleteFunc(sortedInstances(planned), func(i Instance) bool {
		return i.Member != member || i.Status != api.Running.String()
	})

	return func(c *model.Cluster) error {
		s := From(c)
		if s.Unread != "" {
			return fmt.Errorf("the cluster's instances weren't read: %s", s.Unread)
		}

		var errs []error

		for _, i := range ran {
			now := instanceOf(s.Instances, i.Project, i.Name)

			switch {
			case now == nil:
				errs = append(errs, fmt.Errorf("%s is gone", i.ref()))
			case now.Status != api.Running.String():
				errs = append(errs, fmt.Errorf("%s is %s on %s", i.ref(), now.Status, now.Member))
			}
		}

		return join(errs)
	}
}
