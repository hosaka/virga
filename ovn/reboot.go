package ovn

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/plan"
)

var _ incusos.Rebooter = Module{}

// BeforeReboot adds to the plan p what OVN needs before the member a.Member
// goes down for a reboot. Virga calls it as a method of [incusos.Rebooter]: for
// virga incusos reboot, and for each member that virga incusos update reboots,
// before it evacuates the member.
//
// It adds these gates, the first three once for a plan and the last one for
// each member:
//
//   - "OVN's centrals are known": Virga knows which instance each central runs
//     in, or that no running instance has the address of the central.
//   - "no central is on an OVN network": no instance of a central has a network
//     device on an OVN network.
//   - "OVN is complete": [RaftComplete] passes.
//   - "OVN keeps its majority without <member>": more than half of the centrals
//     run on other members, so the databases still take changes while the
//     member is down.
//
// Then it adds the wait "OVN is ready for <member>'s reboot", with a deadline
// of 5 minutes. The wait asks for the same majority, and that [RaftComplete]
// and [NetworksStarted] pass and every member that is online is a chassis.
//
// When virga operation resume goes on with an operation that began its work on
// a member, BeforeReboot adds no gate, and the wait can ask for less, have a
// deadline of 15 minutes or be left out. The gates also ask for less while a
// member has the status Evacuated or Blocked, so that the operation can finish
// a reboot that an earlier operation abandoned.
//
// If the centrals run in no instance of the cluster, BeforeReboot adds a note
// about that, it leaves out the last two gates, and the wait asks for
// [NetworksStarted] alone.
func (Module) BeforeReboot(p *plan.Plan, c *model.Cluster, a incusos.RebootArgs) {
	s, member := From(c), a.Member
	if s.Connection == "" {
		return
	}

	if s.Outside && !slices.Contains(p.Notes(), outsideNote(s)) {
		p.Note(outsideNote(s))
	}

	if !underWay(p, c) {
		centralGates(p, c, false)

		if !s.Outside {
			p.Gate("OVN keeps its majority without "+member, unlessBlocked(keepsMajority(member)))
		}
	}

	rebootBegan := incusos.RebootBegan(p, member)

	began := rebootBegan || incusos.EvacuationBegan(p, member)
	if began && s.Outside || incusos.LaterEvacuationBegan(p, c, member) {
		return
	}

	wait := plan.Wait{Name: "OVN is ready for " + member + "'s reboot", Check: canGoDown(s, member), Deadline: waitDeadline}
	if began {
		wait.Check = ifEvacuatedAgain(c, member, unlessOutside(majorityUpWithout(member)))
	}

	// The member can be booting still, and no other may give the list of the members.
	if rebootBegan {
		wait.Deadline = bootDeadline
		wait.OnFailure = func(error) string { return incusos.RestoreAdvice(p, member, "Once its Incus answers") }
	}

	p.Wait(wait)
}

// AfterReboot adds the wait "OVN has a leader before <member>'s restore" to the
// plan p: [HasLeader] passes, within 5 minutes. Virga calls it as a method of
// [incusos.Rebooter], for the time after the member a.Member is back and before
// Virga restores it.
//
// It adds nothing when the centrals run in no instance of the cluster. It also
// adds nothing when virga operation resume goes on with an update that began to
// evacuate a later member.
func (Module) AfterReboot(p *plan.Plan, c *model.Cluster, a incusos.RebootArgs) {
	s, member := From(c), a.Member
	if s.Connection == "" || s.Outside || incusos.LaterEvacuationBegan(p, c, member) {
		return
	}

	p.Wait(plan.Wait{
		Name:      "OVN has a leader before " + member + "'s restore",
		Check:     unlessOutside(HasLeader),
		Deadline:  waitDeadline,
		OnFailure: func(error) string { return incusos.RestoreAdvice(p, member, "") },
	})
}

// AfterRestore adds the wait "OVN is ready with <member> back" to the plan p,
// with a deadline of 5 minutes. Virga calls it as a method of
// [incusos.Rebooter], for the time right after it restored the member a.Member.
// The wait asks that [RaftComplete] and [NetworksStarted] pass and that every
// member that is online is a chassis. So an update takes the next member down
// only when OVN is whole again.
//
// If the centrals run in no instance of the cluster, the wait asks for
// [NetworksStarted] alone. AfterRestore adds nothing when virga operation
// resume goes on with an update that began to evacuate a later member.
func (Module) AfterRestore(p *plan.Plan, c *model.Cluster, a incusos.RebootArgs) {
	s, member := From(c), a.Member
	if s.Connection == "" || incusos.LaterEvacuationBegan(p, c, member) {
		return
	}

	p.Wait(plan.Wait{
		Name:     "OVN is ready with " + member + " back",
		Check:    ready(s),
		Deadline: waitDeadline,
		OnFailure: func(error) string {
			return member + " is restored, and OVN has to be complete before a member goes down again. See to what the report names and resume the operation"
		},
	})
}

// underWay reports whether an earlier run of p's operation began the check, the evacuation or the reboot of a member of c. A central can be unread, stopped or elsewhere since then, and only going on with the operation brings it back.
func underWay(p *plan.Plan, c *model.Cluster) bool {
	for member := range c.Members {
		if incusos.CheckBegan(p, member) || incusos.EvacuationBegan(p, member) || incusos.RebootBegan(p, member) {
			return true
		}
	}

	return false
}

// unlessBlocked is check for a gate, met while a member is Blocked. An update that was cut short in its stage leaves one so, and the Incus of the member that waits for it gives nothing of what runs there.
func unlessBlocked(check model.Check) model.Check {
	return func(c *model.Cluster) error {
		for _, m := range c.Members {
			if m.Status == model.Blocked {
				return nil
			}
		}

		return check(c)
	}
}

// completeBesideEvacuated is databasesComplete, and with a member that is Evacuated asks only for a majority up without it, since a central that stays there is stopped until its restore.
func completeBesideEvacuated(c *model.Cluster) error {
	var errs []error

	for _, member := range slices.Sorted(maps.Keys(c.Members)) {
		if c.Members[member].Status == model.Evacuated {
			errs = append(errs, orRestore(member, unlessOutside(majorityUpWithout(member)))(c))
		}
	}

	if len(errs) == 0 {
		return databasesComplete(c)
	}

	unknown := centralsKnown(c)
	if unknown != nil {
		return model.Unjudged(unknown, knownGate)
	}

	return report(errs)
}

// orRestore is check, whose failure names the restore of member, which is Evacuated, when a central is known to be on it.
func orRestore(member string, check model.Check) model.Check {
	return func(c *model.Cluster) error {
		err := check(c)
		if err == nil || !slices.ContainsFunc(From(c).Centrals, func(central Central) bool { return central.Member == member }) {
			return err
		}

		return fmt.Errorf("%w. incus cluster restore <remote>:%s starts the central that stopped with %s", err, member, member)
	}
}

// keepsMajority holds when majorityWithout does for the centrals as the model has them. While the instance of a central isn't known it judges the others, and when those hold it waits on knownGate.
func keepsMajority(member string) model.Check {
	return func(c *model.Cluster) error {
		err := majorityWithout(c, member)
		if err != nil {
			return err
		}

		return model.Unjudged(centralsKnown(c), knownGate)
	}
}

// majorityWithout is why the centrals of c on other members than member are no majority, whether those on it stay or move, nil when they are one or none is known to run on it.
func majorityWithout(c *model.Cluster, member string) error {
	centrals := From(c).Centrals
	on, all := 0, len(centrals)

	for _, central := range centrals {
		if central.Member == member {
			on++
		}
	}

	most := (all - 1) / 2 // on one member, so that the others are a majority
	if on <= most {
		return nil
	}

	runs, way := fmt.Sprintf("%d of OVN's %d centrals", on, all), move(on-most)
	if all == 1 {
		runs = "OVN's only central"
	}

	if len(c.Members)*most < all {
		way = "Run three centrals on three members"
	}

	return fmt.Errorf("%s runs %s, and the databases take no change while it reboots. %s", member, runs, way)
}

// move is the advice to move n centrals away from their member.
func move(n int) string {
	if n == 1 {
		return "Move one to another member"
	}

	number := cmp.Or(map[int]string{2: "two", 3: "three", 4: "four"}[n], strconv.Itoa(n))

	return "Move " + number + " to other members"
}

// isUp is why central isn't up in both databases, nil when it is.
func (central Central) isUp() error {
	var errs []error
	for _, db := range central.databases() {
		errs = append(errs, central.vouches(db))
	}

	return report(errs)
}

// majorityUpWithout holds when more than half of the centrals are up on other members than member, in both databases. One that is known to run on member isn't asked for.
func majorityUpWithout(member string) model.Check {
	return onDatabases(func(c *model.Cluster, s *State) error {
		err := majorityWithout(c, member)
		if err != nil {
			return err
		}

		up, needed := 0, len(s.Centrals)/2+1

		var down []error

		for _, central := range s.Centrals {
			if central.Member == member {
				continue
			}

			err := central.isUp()
			if err == nil {
				up++
			}

			down = append(down, err)
		}

		if up >= needed {
			return nil
		}

		return fmt.Errorf("OVN has %d of its %s up on other members than %s, and needs %d while %s reboots: %w", up, counted(len(s.Centrals), "central"), member, needed, member, report(down))
	})
}

// ifEvacuatedAgain is check for a resume that began to take member down, met where nothing evacuates it again: it is Evacuated or Evacuating, or has booted again since planned. In any other status it can come back Online first.
func ifEvacuatedAgain(planned *model.Cluster, member string, check model.Check) model.Check {
	again := incusos.Rebooted(planned, member)

	return onOVN(func(c *model.Cluster, _ *State) error {
		status := c.Members[member].Status
		if status == model.Evacuated || status == model.Evacuating || again(c) == nil {
			return nil
		}

		return check(c)
	})
}

// canGoDown is the check before member's evacuation, that OVN is ready and keeps a majority without what runs on member. Of a member that is Evacuated already it asks for that majority alone, since its own central may be stopped.
func canGoDown(planned *State, member string) model.Check {
	if planned.Outside {
		return ready(planned)
	}

	all, others := ready(planned), unlessOutside(majorityUpWithout(member))

	return onOVN(func(c *model.Cluster, _ *State) error {
		if c.Members[member].Status == model.Evacuated {
			return others(c)
		}

		return report([]error{all(c), majorityWithout(c, member)})
	})
}

// ready is the check around a reboot: the databases are complete, and every member that is online is a chassis with its networks started. Where planned has the centrals outside the cluster it is for the networks alone.
func ready(planned *State) model.Check {
	if planned.Outside {
		return NetworksStarted
	}

	complete, chassis := unlessOutside(RaftComplete), unlessOutside(onlineMembersAreChassis)

	return onOVN(func(c *model.Cluster, _ *State) error {
		return report([]error{complete(c), chassis(c), NetworksStarted(c)})
	})
}

// onlineMembersAreChassis holds when ChassisOn does for every member of c that is online.
func onlineMembersAreChassis(c *model.Cluster) error {
	members, err := c.MemberNames()
	if err != nil {
		return err
	}

	return areChassis(c, slices.DeleteFunc(members, func(member string) bool { return c.Members[member].Status != model.Online }))
}
