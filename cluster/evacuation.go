package cluster

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/lxc/incus/v7/shared/api"
	"github.com/lxc/incus/v7/shared/util"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/plan"
)

// Evacuation is what evacuating a member, each instance by its cluster.evacuate, does to the instances on it. Each is by project and name, with the device or the pool that decides.
type Evacuation struct {
	Unread string // what wasn't read of them and why, "" when all of it was

	Stopped  []string // by their cluster.evacuate
	Fixed    []string // stopped, since a device keeps them on the member
	Copied   []string // moved with a copy of their data on a local pool
	Moved    []string // moved with nothing to copy
	Failing  []string // asked to move, which a device can't
	Already  []string // stopped before, and left so
	Starting []string // stopped before, and started where they move to
}

// EvacuationOf is what evacuating member does to the instances c has on it.
func EvacuationOf(c *model.Cluster, member string) Evacuation {
	s := From(c)

	switch {
	case s.Unread != "":
		return Evacuation{Unread: "the cluster's instances weren't read: " + s.Unread}
	case s.PoolsUnread != "":
		return Evacuation{Unread: "the cluster's pools weren't read: " + s.PoolsUnread}
	}

	var e Evacuation

	for _, i := range sortedInstances(c) {
		if i.Member == member {
			e.add(i, slices.DeleteFunc(slices.Clone(i.Pools), s.remote))
		}
	}

	return e
}

// add sorts i, whose local pools are local, into e.
func (e *Evacuation) add(i Instance, local []string) {
	stays := i.Stays()

	if i.Status == api.Stopped.String() {
		// Incus starts a stopped instance it moves when its boot.autostart is true.
		if !stays && util.IsTrue(i.Autostart) {
			e.Starting = append(e.Starting, i.ref())
		} else {
			e.Already = append(e.Already, i.ref())
		}

		// The evacuation has nothing of it to stop.
		if stays {
			return
		}
	}

	switch {
	case slices.Contains(stoppingModes, i.Evacuate):
		e.Stopped = append(e.Stopped, i.ref())
	case stays:
		e.Fixed = append(e.Fixed, withDevices(i))
	case len(i.FixedBy) > 0:
		e.Failing = append(e.Failing, withDevices(i))
	case len(local) > 0:
		e.Copied = append(e.Copied, fmt.Sprintf("%s (pool %s)", i.ref(), strings.Join(local, ", ")))
	default:
		e.Moved = append(e.Moved, i.ref())
	}
}

// numbered is one for a single thing, else many with n for its %d, if it has one.
func numbered(n int, one, many string) string {
	if n == 1 {
		return one
	}

	return strings.ReplaceAll(many, "%d", strconv.Itoa(n))
}

// notes notes on p what e does to each instance on member.
func (e Evacuation) notes(p *plan.Plan, member string) {
	begin := "evacuating " + member + " "

	for _, group := range []struct {
		refs      []string
		one, many string
	}{
		{e.Stopped, begin + "stops 1 instance until the restore, by its cluster.evacuate", begin + "stops %d instances until the restore, by their cluster.evacuate"},
		{e.Fixed, begin + "stops 1 instance until the restore, kept there by a device", begin + "stops %d instances until the restore, kept there by a device"},
		{e.Already, "1 instance on " + member + " is stopped already and stays so", "%d instances on " + member + " are stopped already and stay so"},
		{e.Starting, begin + "starts 1 stopped instance on the member it moves to, by its boot.autostart", begin + "starts %d stopped instances on the members they move to, by their boot.autostart"},
		{e.Failing, begin + "may fail on 1 instance, whose cluster.evacuate asks for a move that a device can't make", begin + "may fail on %d instances, whose cluster.evacuate asks for a move that a device can't make"},
		{e.Copied, begin + "moves 1 instance to another member with a copy of its data on a local pool, and the restore copies it back", begin + "moves %d instances to other members with a copy of their data on a local pool, and the restore copies them back"},
		{e.Moved, begin + "moves 1 instance to another member with nothing to copy", begin + "moves %d instances to other members with nothing to copy"},
	} {
		if len(group.refs) > 0 {
			p.Note(numbered(len(group.refs), group.one, group.many), group.refs...)
		}
	}
}

// summary is what e does to the instances that run on member, in a line.
func (e Evacuation) summary(member string) string {
	stop, move := len(e.Stopped)+len(e.Fixed), len(e.Copied)+len(e.Moved)

	var parts []string

	if stop > 0 {
		parts = append(parts, downUntilRestored(stop))
	}

	if move > 0 {
		moves := numbered(move, "1 instance moves to another member and back", "%d instances move to other members and back")
		copies := numbered(len(e.Copied), " with a copy of its data", " with a copy of their data")

		switch len(e.Copied) {
		case 0:
		case move:
			moves += copies
		default:
			moves += fmt.Sprintf(", %d of them%s", len(e.Copied), copies)
		}

		parts = append(parts, moves)
	}

	if len(e.Failing) > 0 {
		parts = append(parts, numbered(len(e.Failing), "1 instance may fail to move", "%d instances may fail to move"))
	}

	if len(parts) == 0 {
		return member + ": no instance runs on it"
	}

	return member + ": " + strings.Join(parts, ", ")
}

// downUntilRestored says that n instances stop at a member's evacuation.
func downUntilRestored(n int) string {
	return numbered(n, "1 instance stops, and is down until it is restored", "%d instances stop, and are down until it is restored")
}
