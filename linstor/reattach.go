package linstor

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/plan"
)

// reattach is a replica to take down and bring up again, so DRBD attaches its disk anew.
type reattach struct {
	Resource string // by LINSTOR's name
	Node     string
}

// reattachRemedy re-attaches each replica that is behind and can be spared.
var reattachRemedy = &plan.Remedy{
	Name: "re-attach the replicas that are behind",
	Say:  "deactivate and activate, in LINSTOR, each replica whose disk is behind, that nothing uses and that doesn't sync, while two of its peers are connected and one of them is up to date",
	Do:   reattachBehind,
}

// reattachable are the replicas of s that are behind and not in use, that nothing under way brings up to date, and that their peers can spare.
func reattachable(s *State) []reattach {
	var found []reattach

	for _, r := range s.Resources {
		for _, replica := range r.Replicas {
			unused := replica.InUse != nil && !*replica.InUse && !replica.Deleting
			reports := s.Satellites[replica.Node].Connection == online

			if reports && unused && isBehind(replica) && settled(replica) && spared(replica, r.Replicas) {
				found = append(found, reattach{Resource: r.Name, Node: replica.Node})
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

// settled reports whether r replicates with every peer, so none is on its way to bring it up to date.
func settled(r Replica) bool {
	for _, state := range r.Replication {
		if state != established {
			return false
		}
	}

	return true
}

// spared reports whether two peers of r among replicas are connected to each other, one of them up to date, so they keep a majority and the data while r is down.
func spared(r Replica, replicas []Replica) bool {
	peers := slices.DeleteFunc(slices.Clone(replicas), func(p Replica) bool { return p.Node == r.Node })

	return slices.ContainsFunc(peers, func(source Replica) bool {
		return isUpToDate(source) && slices.ContainsFunc(peers, func(other Replica) bool {
			lost, unknown := linksOf(other, []Replica{source})

			return other.Node != source.Node && len(lost) == 0 && !unknown
		})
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

		err := client.reattach(ctx, r)
		if err != nil {
			return fixed, err
		}

		fixed = true
	}

	return fixed, nil
}

// reattach deactivates r and activates it again. An interrupt in between doesn't leave r down.
func (c *controllerClient) reattach(ctx context.Context, r reattach) error {
	down := answered(c.Resources.Deactivate(ctx, r.Resource, r.Node))
	if plan.IsFinal(down) {
		return fmt.Errorf("%s on %s wasn't deactivated: %w", r.Resource, r.Node, down)
	}

	// Without an answer r may be down all the same.
	err := c.Resources.Activate(context.WithoutCancel(ctx), r.Resource, r.Node)
	if err != nil {
		return plan.Final(fmt.Errorf("%s on %s stays down: %w. Run linstor resource activate %s %s where the controller runs", r.Resource, r.Node, errors.Join(down, err), r.Node, r.Resource))
	}

	return down
}
