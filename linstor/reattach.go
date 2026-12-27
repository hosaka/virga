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

// reattachRemedy re-attaches the replicas that are reattachable.
var reattachRemedy = &plan.Remedy{
	Name: "re-attach the replicas that are behind",
	Say:  "deactivate and activate, in LINSTOR, a replica whose disk is behind and that nothing uses, one of each volume, where peers that are connected to each other and one of them up to date are a majority without it",
	Do:   reattachBehind,
}

// reattachable are the replicas of s that are behind and not in use, that don't sync unseen, and that their peers can spare. It is one of a resource at most, since the next can be spared only once that one is connected again.
func reattachable(s *State) []reattach {
	var found []reattach

	for _, r := range s.Resources {
		for _, replica := range r.Replicas {
			unused := replica.InUse != nil && !*replica.InUse && !replica.Deleting
			reports := s.Satellites[replica.Node].Connection == online

			if reports && unused && isBehind(replica) && !syncsUnseen(replica) && spared(replica, r.Replicas) {
				found = append(found, reattach{Resource: r.Name, Node: replica.Node})

				break
			}
		}
	}

	return found
}

// isBehind reports whether r has a disk that is attached and not up to date.
func isBehind(r Replica) bool {
	return !r.Diskless && slices.ContainsFunc(r.Disks, func(disk string) bool { return disk != "" && disk != diskless && disk != upToDate })
}

// isUpToDate reports whether r has disks and each is up to date.
func isUpToDate(r Replica) bool {
	return len(r.Disks) > 0 && !slices.ContainsFunc(r.Disks, func(disk string) bool { return disk != upToDate })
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

// spared reports whether r's peers among replicas have the data and a majority without it: some that are all connected to each other, one of them up to date.
func spared(r Replica, replicas []Replica) bool {
	peers := slices.DeleteFunc(slices.Clone(replicas), func(p Replica) bool { return p.Node == r.Node })

	return slices.ContainsFunc(peers, func(source Replica) bool {
		group := []Replica{source}

		for _, peer := range peers {
			if !slices.ContainsFunc(group, func(other Replica) bool { return !linked(peer, other) }) {
				group = append(group, peer)
			}
		}

		return isUpToDate(source) && isMajority(len(group), len(replicas))
	})
}

// reattachBehind re-attaches one after another the replicas that c has as reattachable, and reports whether it did one.
func reattachBehind(ctx context.Context, a *plan.Action, c *model.Cluster) (fixed bool, err error) {
	if c == nil {
		return false, nil
	}

	s := From(c)

	replicas := reattachable(s)
	if len(replicas) == 0 {
		return false, nil
	}

	client, err := controllerOf(ctx, a, c, s.Controller.Version)
	if err != nil {
		return false, err
	}

	for _, r := range replicas {
		if ctx.Err() != nil {
			return fixed, ctx.Err()
		}

		a.Say(fmt.Sprintf("re-attach %s on %s", s.volumeName(r.Resource), r.Node))

		sent, err := client.reattach(ctx, r)
		fixed = fixed || sent

		if err != nil {
			return fixed, err
		}
	}

	return fixed, nil
}

// reattach deactivates r and activates it again, whatever comes in between, and reports whether the deactivation was sent and not refused. LINSTOR takes r for inactive before the satellite acts, so a deactivation that failed can leave it down too, and activating a replica that is active changes nothing.
func (c *controllerClient) reattach(ctx context.Context, r reattach) (sent bool, err error) {
	down := answered(c.Resources.Deactivate(ctx, r.Resource, r.Node))
	up := c.Resources.Activate(context.WithoutCancel(ctx), r.Resource, r.Node)
	gone := errors.Is(down, golinstor.NotFoundError) && errors.Is(up, golinstor.NotFoundError)
	sent = !plan.IsFinal(down) && !undialed(down)

	switch {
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
