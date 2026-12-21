package incusos

import (
	"context"
	"net/http"
	"time"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/plan"
)

// memberRetry is how long memberState waits before it asks again, while the cluster can't reach the member. Tests shorten it.
var memberRetry = 5 * time.Second

// memberState asks the cluster's API to evacuate or restore member, action evacuate or restore, and waits for its operation, all within rebootDeadline.
// It asks again while Incus answers 503: a member that just booted is offline to the others until a heartbeat reaches it, which its status hides while it is Evacuated.
func memberState(ctx context.Context, a *plan.Action, c *model.Cluster, member, action string) error {
	srv, err := a.Target.Cluster(ctx, c)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, rebootDeadline)
	defer cancel()

	for {
		o, err := srv.UpdateClusterMemberState(member, api.ClusterMemberStatePost{Action: action})

		switch {
		case err == nil:
			return answered(o, o.WaitContext(ctx))
		case !api.StatusErrorCheck(err, http.StatusServiceUnavailable):
			return answered(nil, err)
		}

		select {
		case <-ctx.Done():
			return answered(nil, err)
		case <-time.After(memberRetry):
		}
	}
}

// answered marks err final when Incus answered it, with an error status or as an operation o that ended in failure. Any other error got no answer.
func answered(o incus.Operation, err error) error {
	if err == nil {
		return nil
	}

	if api.StatusErrorCheck(err) || (o != nil && o.Get().StatusCode.IsFinal()) {
		return plan.Final(err)
	}

	return err
}
