package incusos

import (
	"context"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/plan"
)

// memberState asks the cluster's API to evacuate or restore member, action evacuate or restore, and waits for its operation within rebootDeadline.
func memberState(ctx context.Context, a *plan.Action, c *model.Cluster, member, action string) error {
	srv, err := a.Target.Cluster(ctx, c)
	if err != nil {
		return err
	}

	o, err := srv.UpdateClusterMemberState(member, api.ClusterMemberStatePost{Action: action})
	if err != nil {
		return answered(nil, err)
	}

	ctx, cancel := context.WithTimeout(ctx, rebootDeadline)
	defer cancel()

	return answered(o, o.WaitContext(ctx))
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
