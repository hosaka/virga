package linstor

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

// noState begins the reason of a controller whose instance may be one that Incus gives no state of.
const noState = "Incus gives no state of "

// findInstance sets the instance that has the address of host, the controller's, on ctl, or why it couldn't be found. It reads the instances only while the run's last observation doesn't tell.
func findInstance(ctx context.Context, t *module.Target, c *model.Cluster, host string, ctl *Controller) {
	local := cluster.From(c)
	if local.Unread != "" {
		ctl.InstanceUnread = "the instances weren't read: " + local.Unread

		return
	}

	i, known := knownInstance(t, local.Instances, ctl.Connection)
	ctl.InstanceSettled = known && i == nil

	if !known && len(running(local.Instances)) > 0 {
		i, ctl.InstanceSettled, ctl.InstanceUnread = instanceAt(ctx, t, c, host)
	}

	if i != nil {
		ctl.Project, ctl.Instance, ctl.Member = i.Project, i.Name, i.Member
	}
}

// knownInstance is the one of instances that the run's last observation had for the controller at connection, nil when it settled that none is. known is false when it doesn't tell, as for a connection of several, of which another may answer now.
func knownInstance(t *module.Target, instances []cluster.Instance, connection string) (i *cluster.Instance, known bool) {
	if t.Earlier == nil || !t.Earlier.HasPart(moduleName) || strings.Contains(connection, ",") {
		return nil, false
	}

	earlier := From(t.Earlier).Controller

	switch {
	case earlier.Connection != connection || earlier.InstanceUnread != "":
		return nil, false
	case earlier.Instance == "":
		// A controller that didn't answer may be an instance that had no address yet.
		return nil, earlier.InstanceSettled && earlier.Unread == "" && slices.Equal(running(cluster.From(t.Earlier).Instances), running(instances))
	}

	at := slices.IndexFunc(instances, func(i cluster.Instance) bool { return i.Project == earlier.Project && i.Name == earlier.Instance })
	if at < 0 {
		return nil, false
	}

	return &instances[at], true
}

// running are those of instances that aren't stopped, as project/name in order.
func running(instances []cluster.Instance) []string {
	var refs []string

	for _, i := range instances {
		if i.Status != api.Stopped.String() {
			refs = append(refs, refOf(i))
		}
	}

	slices.Sort(refs)

	return refs
}

// refOf is i as project/name.
func refOf(i cluster.Instance) string {
	return i.Project + "/" + i.Name
}

// instanceAt is the instance that has an address of host, nil when none has, within RequestTimeout. settled is set when none has and every one that runs showed its addresses, and unread is why it isn't known.
func instanceAt(ctx context.Context, t *module.Target, c *model.Cluster, host string) (i *cluster.Instance, settled bool, unread string) {
	addresses, unread := resolve(ctx, host)
	if unread != "" {
		return nil, false, "the controller's address isn't known: " + unread
	}

	ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	srv, err := t.Cluster(ctx, c)
	if err != nil {
		return nil, false, module.WhyUnread(ctx, "the read of the instances' addresses", err)
	}

	answer, err := srv.GetInstancesFullAllProjects(api.InstanceTypeAny)
	if err != nil {
		return nil, false, module.WhyUnread(ctx, "the read of the instances' addresses", err)
	}

	holders := holdersOf(addresses, answer)

	switch len(holders) {
	case 0:
		stateless, settled := unseen(cluster.From(c).Instances, answer)
		if len(stateless) > 0 {
			return nil, false, fmt.Sprintf("%s%s, which may have the controller's address", noState, strings.Join(stateless, ", "))
		}

		return nil, settled, ""
	case 1:
		return &holders[0], false, ""
	default:
		return nil, false, fmt.Sprintf("several instances have the address %s: %s", strings.Join(addresses, " or "), strings.Join(running(holders), " and "))
	}
}

// holdersOf are those of answer that have one of addresses, of the project default alone when one of them is in it.
func holdersOf(addresses []string, answer []api.InstanceFull) []cluster.Instance {
	var holders []cluster.Instance

	for _, i := range answer {
		if slices.ContainsFunc(addressesIn(i.State), func(a string) bool { return slices.Contains(addresses, a) }) {
			holders = append(holders, cluster.Instance{Project: i.Project, Name: i.Name, Member: i.Location, Status: i.Status})
		}
	}

	inDefault := slices.DeleteFunc(slices.Clone(holders), func(i cluster.Instance) bool { return i.Project != api.ProjectDefaultName })
	if len(inDefault) > 0 {
		return inDefault
	}

	return holders
}

// unseen are the instances that run and that answer has no state of, as project/name in order. Incus leaves one that moves out of its answer. settled is set when answer shows an address of every one that listed has as running.
func unseen(listed []cluster.Instance, answer []api.InstanceFull) (stateless []string, settled bool) {
	addressed := map[string]bool{} // by project/name, whether answer has an address of it

	for _, i := range answer {
		ref := i.Project + "/" + i.Name
		addressed[ref] = len(addressesIn(i.State)) > 0

		if i.State == nil && i.Status != api.Stopped.String() {
			stateless = append(stateless, ref)
		}
	}

	settled = true

	for _, ref := range running(listed) {
		has, answered := addressed[ref]
		settled = settled && has

		if !answered {
			stateless = append(stateless, ref)
		}
	}

	slices.Sort(stateless)

	return stateless, settled
}

// addressesIn are the addresses of an instance in state but those for itself alone or its link, none without a state.
func addressesIn(state *api.InstanceState) []string {
	if state == nil {
		return nil
	}

	var addresses []string

	for _, network := range state.Network {
		for _, a := range network.Addresses {
			if a.Scope == "global" {
				addresses = append(addresses, a.Address)
			}
		}
	}

	return addresses
}
