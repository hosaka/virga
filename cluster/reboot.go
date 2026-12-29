package cluster

import (
	"fmt"
	"slices"
	"strings"

	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/plan"
)

var _ incusos.Rebooter = Module{}

// stoppingModes are the values of cluster.evacuate that stop an instance in place of moving it.
var stoppingModes = []string{"stop", "stateful-stop", "force-stop"}

// StopsOnEvacuation reports whether the evacuation of its member stops the
// instance there and doesn't move it. That is the case when the
// cluster.evacuate of the instance is "stop", "stateful-stop" or "force-stop".
// It is also the case when cluster.evacuate is "auto" or not set and FixedBy
// names a device.
func (i Instance) StopsOnEvacuation() bool {
	byDevice := len(i.FixedBy) > 0 && (i.Evacuate == "" || i.Evacuate == "auto")

	return byDevice || slices.Contains(stoppingModes, i.Evacuate)
}

// BeforeReboot adds what the cluster module does before a member is evacuated
// for its reboot. Virga calls it for [incusos.Rebooter].
//
// It adds the gate that the instances on the member were read. It also adds
// notes and a line of the summary that say what the evacuation does to the
// instances on the member: which stop until the restore, which move, and which
// may fail to move.
func (Module) BeforeReboot(p *plan.Plan, c *model.Cluster, a incusos.RebootArgs) {
	member := a.Member
	p.Gate("the instances on "+member+" were read", instancesRead)

	s, e := From(c), EvacuationOf(c, member)
	mode, why := incusos.PlannedEvacuation(p, c, a)

	var summary string

	over := incusos.RebootOver(p, member)

	switch {
	case mode != "":
		p.Note(fmt.Sprintf("evacuating %s stops every instance on it: %s", member, why))

		summary = member + ": " + stopsAll(c, member)
	case e.Unread != "":
		p.Note(fmt.Sprintf("what evacuating %s moves and stops isn't known, %s", member, e.Unread))

		summary = member + ": which of its instances stop and which move isn't known"
	default:
		e.notes(p, c, member)
		noteUnlisted(p, s, member)

		summary = e.summary(member)
	}

	if over {
		return
	}

	p.Summary(summary)

	if mode == "" && e.Unread == "" && !e.empty() {
		cautionUnlisted(p, s, member)
	}
}

// cautionUnlisted cautions of what wasn't read that an instance on member may stop or be copied for.
func cautionUnlisted(p *plan.Plan, s *State, member string) {
	if s.VolumesUnread != "" {
		p.Caution("more of " + member + "'s instances may be copied, since the pools' volumes weren't all listed")
	}

	if s.NetworksUnread != "" {
		p.Caution("more of " + member + "'s instances may stop, since the cluster's networks weren't read")
	}
}

// stopsAll says how many instances that run on member stop with all of them.
func stopsAll(c *model.Cluster, member string) string {
	if From(c).Unread != "" {
		return "every instance on it stops, and is down until it is restored"
	}

	n := len(slices.DeleteFunc(sortedInstances(c), func(i Instance) bool { return i.Member != member || !IsRunning(i.Status) }))
	if n == 0 {
		return "no instance runs on it"
	}

	return downUntilRestored(n)
}

// noteUnlisted notes on p what wasn't read that an instance on member may stop or be copied for.
func noteUnlisted(p *plan.Plan, s *State, member string) {
	if s.VolumesUnread != "" {
		p.Note(fmt.Sprintf("the pools' volumes weren't all listed, so which instances a device keeps on %s and which are copied isn't known: %s", member, s.VolumesUnread))
	}

	if s.NetworksUnread != "" {
		p.Note("the networks of the cluster weren't read, so an instance on a bridge can stop where this says that it moves: " + s.NetworksUnread)
	}
}

// AfterReboot adds the postcondition that each instance that ran on the member
// before the reboot runs again, on any member. Virga calls it for
// [incusos.Rebooter].
func (Module) AfterReboot(p *plan.Plan, c *model.Cluster, a incusos.RebootArgs) {
	p.Post("what ran on "+a.Member+" runs again", runsAgain(c, a.Member))
}

// AfterRestore adds nothing to the plan. It is there because [incusos.Rebooter]
// has it.
func (Module) AfterRestore(*plan.Plan, *model.Cluster, incusos.RebootArgs) {}

// withDevices are the instances by project and name, each with the devices that keep it on its member.
func withDevices(instances []Instance) []string {
	named := make([]string, len(instances))
	for n, i := range instances {
		named[n] = fmt.Sprintf("%s (device %s)", i.ref(), strings.Join(i.FixedBy, ", "))
	}

	return named
}

// runsAgain holds when each instance that runs on member in planned runs in c, on any member.
func runsAgain(planned *model.Cluster, member string) model.Check {
	ran := slices.DeleteFunc(sortedInstances(planned), func(i Instance) bool {
		return i.Member != member || !IsRunning(i.Status)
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
			case !IsRunning(now.Status):
				errs = append(errs, fmt.Errorf("%s is %s on %s", i.ref(), now.Status, now.Member))
			}
		}

		return join(errs)
	}
}
