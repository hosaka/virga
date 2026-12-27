package linstor

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"strings"

	golinstor "github.com/LINBIT/golinstor/client"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/plan"
)

// reattach is a replica to take down and bring up again, so DRBD attaches its disk anew.
type reattach struct {
	Resource string // by LINSTOR's name
	Node     string
}

// reattachRemedy re-attaches the replicas that are reattachable, of a resource the one on the node first before another. "" is no such node.
func reattachRemedy(first string) *plan.Remedy {
	return &plan.Remedy{
		Name: "re-attach the replicas that are behind",
		Say:  "deactivate and activate, in LINSTOR, a replica whose disk is behind and that nothing uses, one of each volume, where peers that are connected to each other and one of them up to date are a majority without it",
		Do: func(ctx context.Context, a *plan.Action, c *model.Cluster) (bool, error) {
			return reattachBehind(ctx, a, c, first)
		},
	}
}

// reattachable are the replicas of s to re-attach, one of a resource at most, since the next can be spared only once that one is connected again. It is the one on the node first where that can be taken.
func reattachable(s *State, first string) []reattach {
	var found []reattach

	for _, r := range s.Resources {
		nodes := s.reattachableOf(r)

		switch {
		case slices.Contains(nodes, first):
			found = append(found, reattach{Resource: r.Name, Node: first})
		case len(nodes) > 0:
			found = append(found, reattach{Resource: r.Name, Node: nodes[0]})
		}
	}

	return found
}

// reattachableOf are the nodes whose replica of r is behind and not in use, doesn't sync unseen, and can be spared by its peers.
func (s *State) reattachableOf(r Resource) []string {
	var nodes []string

	for _, replica := range r.Replicas {
		unused := !mayBeInUse(replica) && !replica.Deleting
		reports := s.Satellites[replica.Node].Connection == online

		if reports && unused && isBehind(replica) && !syncsUnseen(replica) && spared(replica, r.Replicas) {
			nodes = append(nodes, replica.Node)
		}
	}

	return nodes
}

// mayBeInUse reports whether r is in use or its satellite doesn't say.
func mayBeInUse(r Replica) bool {
	return r.InUse == nil || *r.InUse
}

// isBehind reports whether r has a disk that is attached and not up to date.
func isBehind(r Replica) bool {
	return !r.Diskless && slices.ContainsFunc(r.Disks, func(disk string) bool { return disk != "" && disk != diskless && disk != upToDate })
}

// isUpToDate reports whether r has disks and each is up to date.
func isUpToDate(r Replica) bool {
	return !r.Diskless && len(r.Disks) > 0 && !slices.ContainsFunc(r.Disks, func(disk string) bool { return disk != upToDate })
}

// syncsUnseen reports whether r syncs with a disk that has no percentage, so a report that stands still doesn't tell that the sync does.
func syncsUnseen(r Replica) bool {
	unseen := slices.ContainsFunc(r.Disks, func(disk string) bool { return disk != upToDate && !hasPercentage(disk) })

	return unseen && slices.Contains(slices.Collect(maps.Values(r.Replication)), syncTarget)
}

// hasPercentage reports whether disk says how far its sync is.
func hasPercentage(disk string) bool {
	return strings.HasPrefix(disk, syncTarget+"(")
}

// spared reports whether a group of r's peers among replicas keeps the data and the quorum without it, with each that may be in use in it. A tie is enough, since the quorum is there already.
func spared(r Replica, replicas []Replica) bool {
	peers := slices.DeleteFunc(slices.Clone(replicas), func(p Replica) bool { return p.Node == r.Node || p.Deleting })

	return suffices(nil, peers, func(group []Replica) bool {
		return slices.ContainsFunc(group, isUpToDate) &&
			tally(group, mayBeInUse) == tally(replicas, mayBeInUse) &&
			isMajority(len(group), len(replicas)) && haveTheVotes(group, replicas, true)
	})
}

// suffices reports whether group, or group with some of more that are all linked to each other, is enough, which it stays with another in it. Each of group is linked to every other of group and of more.
func suffices(group, more []Replica, enough func(group []Replica) bool) bool {
	switch {
	case enough(group):
		return true
	case !enough(slices.Concat(group, more)):
		return false
	}

	for i, peer := range more {
		rest := slices.DeleteFunc(slices.Clone(more[i+1:]), func(p Replica) bool { return !linked(peer, p) })

		if suffices(slices.Concat(group, []Replica{peer}), rest, enough) {
			return true
		}
	}

	return false
}

// reattachBehind re-attaches one after another the replicas that c has as reattachable, and reports whether it did one. It goes on only after a deactivation that was sent and not refused and an activation that worked.
func reattachBehind(ctx context.Context, a *plan.Action, c *model.Cluster, first string) (fixed bool, err error) {
	if c == nil {
		return false, nil
	}

	s := From(c)

	replicas := reattachable(s, first)
	if len(replicas) == 0 {
		return false, nil
	}

	client, err := controllerOf(ctx, a, c, s.Controller.Version)
	if err != nil {
		return false, err
	}

	var errs []error

	for _, r := range replicas {
		if ctx.Err() != nil {
			return fixed, report(append(errs, ctx.Err()))
		}

		// A request without an answer can take as long as RequestTimeout, so c may be out of date.
		if len(errs) > 0 {
			still, err := client.stillReattachable(ctx, r)

			switch {
			case err != nil:
				return fixed, report(append(errs, err))
			case !still:
				continue
			}
		}

		a.Say(fmt.Sprintf("re-attach %s on %s", s.volumeName(r.Resource), r.Node))

		sent, err := client.reattach(ctx, r)
		fixed = fixed || sent

		if err != nil {
			errs = append(errs, err)
		}

		switch {
		case plan.IsFinal(err):
			return fixed, plan.Final(report(errs))
		case !sent:
			return fixed, report(errs)
		}
	}

	return fixed, report(errs)
}

// stillReattachable reports whether r is reattachable by what the controller lists by now.
func (c *controllerClient) stillReattachable(ctx context.Context, r reattach) (bool, error) {
	_, l, _, unread := readController(ctx, c)
	s := &State{Satellites: l.satellites, Resources: l.resources, Unread: unread}

	if s.Unread != "" {
		return false, fmt.Errorf("%s on %s wasn't re-attached: %w", r.Resource, r.Node, listsUnread(s))
	}

	return slices.Contains(s.reattachableOf(s.resource(r.Resource)), r.Node), nil
}

// reattach deactivates r and activates it again, whatever comes in between, and reports whether the deactivation was sent and not refused. LINSTOR takes r for inactive before the satellite acts, so a deactivation that failed can leave it down too, and activating a replica that is active changes nothing.
func (c *controllerClient) reattach(ctx context.Context, r reattach) (sent bool, err error) {
	down := answered(c.Resources.Deactivate(ctx, r.Resource, r.Node))
	up := c.Resources.Activate(context.WithoutCancel(ctx), r.Resource, r.Node)
	gone := errors.Is(down, golinstor.NotFoundError) && errors.Is(up, golinstor.NotFoundError)
	sent = !plan.IsFinal(down) && !undialed(down)

	switch {
	case undialed(down) && undialed(up):
		return sent, fmt.Errorf("%s on %s wasn't re-attached: LINSTOR's controller can't be reached, %w, so nothing was sent to it", r.Resource, r.Node, down)
	case up != nil && !gone:
		return sent, plan.Final(fmt.Errorf("%s on %s may be down: %w. Run linstor resource activate %s %s where the controller runs", r.Resource, r.Node, report([]error{down, up}), r.Node, r.Resource))
	case down != nil:
		return sent, fmt.Errorf("%s on %s may not have been re-attached: %w", r.Resource, r.Node, down)
	}

	return sent, nil
}

// undialed reports whether err is that no connection was made, so the request never left.
func undialed(err error) bool {
	op, ok := errors.AsType[*net.OpError](err)

	return ok && op.Op == "dial"
}
