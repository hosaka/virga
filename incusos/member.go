package incusos

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
)

// memberUnavailable is the text of the 500 Incus answers a request it can't forward to a member it has no event connection to.
const memberUnavailable = "Target cluster member is unavailable"

// memberRetry is how long a change of a member's state waits before it asks the cluster again. Tests shorten it.
var memberRetry = 5 * time.Second

// evacuate evacuates member through the cluster's API, as p's modules have it. An evacuation under way already is waited for instead, until no read has answered for rebootDeadline, and nothing is asked. It says after each rebootDeadline that member still evacuates, since Incus never shows a member that died meanwhile as Offline.
func evacuate(ctx context.Context, a *plan.Action, p *plan.Plan, c *model.Cluster, member string) error {
	status, err := memberStatus(ctx, a, c, member)
	if err != nil || status != model.Evacuating {
		return memberState(ctx, a, c, member, evacuation(a, p, c, member), "the evacuation of "+member)
	}

	a.Say(member + " is evacuating already, waiting for it")

	read, said := time.Now(), time.Now()

	for status == model.Evacuating {
		if !paused(ctx) {
			return ctx.Err()
		}

		latest, err := memberStatus(ctx, a, c, member)

		switch {
		case err == nil:
			status, read = latest, time.Now()
		case time.Since(read) > rebootDeadline:
			return err
		}

		if err == nil && status == model.Evacuating && time.Since(said) > rebootDeadline {
			a.Say(member + " still evacuates")

			said = time.Now()
		}
	}

	if status != model.Evacuated {
		return plan.Final(fmt.Errorf("the evacuation that was under way ended with the member %s", status))
	}

	return nil
}

// evacuation is the change that evacuates member in the mode p's modules give for the run's newest model, before any the plan's, c. It says when that stops every instance on member.
func evacuation(a *plan.Action, p *plan.Plan, c *model.Cluster, member string) api.ClusterMemberStatePost {
	mode, why := evacuationMode(p, cmp.Or(a.Target.Earlier, c), member)
	if mode != "" {
		a.Say(fmt.Sprintf("every instance on %s stops where it is: %s", member, why))
	}

	return api.ClusterMemberStatePost{Action: "evacuate", Mode: mode}
}

// memberStatus is member's status as the cluster's API gives it within RequestTimeout.
func memberStatus(ctx context.Context, a *plan.Action, c *model.Cluster, member string) (model.MemberStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	srv, err := a.Target.Cluster(ctx, c)
	if err != nil {
		return "", err
	}

	m, _, err := srv.GetClusterMember(member)
	if err != nil {
		return "", err
	}

	return model.MemberStatus(m.Status), nil
}

// memberState asks the cluster's API for change on member, an evacuation or a restore, and waits for its operation, what, for as long as it runs.
func memberState(ctx context.Context, a *plan.Action, c *model.Cluster, member string, change api.ClusterMemberStatePost, what string) error {
	srv, err := a.Target.Cluster(ctx, c)
	if err != nil {
		return err
	}

	o, err := asked(ctx, srv, member, change)
	if err != nil {
		return answered(err)
	}

	return waited(ctx, a, o, what)
}

// asked is the operation of change on member. It asks again within rebootDeadline while Incus answers that the others don't reach member yet, as after its boot, which its status hides while it is Evacuated.
func asked(ctx context.Context, srv incus.InstanceServer, member string, change api.ClusterMemberStatePost) (incus.Operation, error) {
	ctx, cancel := context.WithTimeout(ctx, rebootDeadline)
	defer cancel()

	for {
		o, err := srv.UpdateClusterMemberState(member, change)
		if !unreached(err) || !paused(ctx) {
			return o, err
		}
	}
}

// unreached is whether err is Incus's answer for a member that just booted: 503 until a heartbeat reaches it, then memberUnavailable until the member asked listens to its events.
func unreached(err error) bool {
	if api.StatusErrorCheck(err, http.StatusServiceUnavailable) {
		return true
	}

	return api.StatusErrorCheck(err, http.StatusInternalServerError) && strings.Contains(err.Error(), memberUnavailable)
}

// waited waits for the operation o, what, for as long as it runs, and says so after each rebootDeadline. A wait that breaks off before goes on when Incus still answers for o.
func waited(ctx context.Context, a *plan.Action, o incus.Operation, what string) error {
	for {
		slice, cancel := context.WithTimeout(ctx, rebootDeadline)
		err := o.WaitContext(slice)
		over := slice.Err() != nil

		cancel()

		switch {
		case o.Get().StatusCode.IsFinal():
			return failure(o)
		case ctx.Err() != nil, api.StatusErrorCheck(err):
			return answered(err)
		case !over && (!paused(ctx) || o.Refresh() != nil):
			return err
		}

		if o.Get().StatusCode == api.Running {
			a.Say(what + " still runs")
		}
	}
}

// paused waits memberRetry, and is false when ctx ended first.
func paused(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(memberRetry):
		return true
	}
}

// failure is why o, which has ended, failed, marked final. nil when it didn't.
func failure(o incus.Operation) error {
	if o.Get().Err == "" {
		return nil
	}

	return plan.Final(errors.New(o.Get().Err))
}

// answered marks err final when Incus answered it with an error status. Any other error got no answer.
func answered(err error) error {
	if api.StatusErrorCheck(err) {
		return plan.Final(err)
	}

	return err
}
