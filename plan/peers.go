package plan

import (
	"context"
	"time"
)

// peersDeadline leaves room for the 10 seconds of the heartbeat that shows Incus a member is back.
const peersDeadline = 2 * time.Minute

// PeersWait returns a wait that holds when every member of the cluster reaches
// every other member. Add it after a step that restarts a member or changes the
// network between the members.
//
// The wait asks with AskPeers of [hosaka.cc/virga/module.Target] every two
// seconds, for up to 2 minutes. It leaves out the members that except
// names: it doesn't ask them, and it asks no other member for them.
func PeersWait(except ...string) Wait {
	return Wait{
		Name:     "every member reaches the others",
		Probe:    func(ctx context.Context, a *Action) error { return a.Target.AskPeers(ctx, except...) },
		Deadline: peersDeadline,
	}
}
