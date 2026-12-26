package plan

import (
	"context"
	"time"
)

// PeersDeadline bounds PeersWait, which takes Incus a heartbeat, 10 seconds.
const PeersDeadline = 2 * time.Minute

// PeersWait is the wait until every member the cluster lists passes a request to every other, with those of except left out on both sides.
func PeersWait(except ...string) Wait {
	return Wait{
		Name:     "every member reaches the others",
		Probe:    func(ctx context.Context, a *Action) error { return a.Target.AskPeers(ctx, except...) },
		Deadline: PeersDeadline,
	}
}
