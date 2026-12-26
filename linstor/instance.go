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

// findInstance sets the instance that has the address of host, the controller's, on ctl, or why it couldn't be found. It reads the instances only while the run's last observation doesn't tell.
func findInstance(ctx context.Context, t *module.Target, c *model.Cluster, host string, ctl *Controller) {
	local := cluster.From(c)
	if local.Unread != "" {
		ctl.InstanceUnread = "the instances weren't read: " + local.Unread

		return
	}

	i, known := knownInstance(t, local.Instances, ctl.Connection)
	if !known && len(running(local.Instances)) > 0 {
		i, ctl.InstanceUnread = instanceAt(ctx, t, c, host)
	}

	if i != nil {
		ctl.Project, ctl.Instance, ctl.Member = i.Project, i.Name, i.Member
	}
}

// knownInstance is the one of instances that the run's last observation had for the controller at connection, nil when it found that none is. known is false when it doesn't tell, as for a connection of several, of which another may answer now.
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
		return nil, earlier.Unread == "" && slices.Equal(running(cluster.From(t.Earlier).Instances), running(instances))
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

// instanceAt is the instance that has an address of host, one of the project default before any other, nil when none has. unread is why it isn't known, within RequestTimeout.
func instanceAt(ctx context.Context, t *module.Target, c *model.Cluster, host string) (i *cluster.Instance, unread string) {
	addresses, unread := resolve(ctx, host)
	if unread != "" {
		return nil, "the controller's address isn't known: " + unread
	}

	ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	srv, err := t.Cluster(ctx, c)
	if err != nil {
		return nil, module.WhyUnread(ctx, "the read of the instances' addresses", err)
	}

	all, err := srv.GetInstancesFullAllProjects(api.InstanceTypeAny)
	if err != nil {
		return nil, module.WhyUnread(ctx, "the read of the instances' addresses", err)
	}

	i, err = holderOf(addresses, all)
	if err != nil {
		return nil, err.Error()
	}

	return i, ""
}

// holderOf is the one of instances that has one of addresses, one of the project default before any other, nil when none has. Its error is why that isn't known: several have one, or none does while Incus gives no state of some.
func holderOf(addresses []string, instances []api.InstanceFull) (*cluster.Instance, error) {
	var (
		holders   []cluster.Instance
		stateless []string
	)

	for _, full := range instances {
		i := cluster.Instance{Project: full.Project, Name: full.Name, Member: full.Location, Status: full.Status}

		switch {
		case full.State != nil && hasAddress(full.State, addresses):
			holders = append(holders, i)
		case full.State == nil && i.Status != api.Stopped.String():
			stateless = append(stateless, refOf(i))
		}
	}

	inDefault := slices.DeleteFunc(slices.Clone(holders), func(i cluster.Instance) bool { return i.Project != api.ProjectDefaultName })
	if len(inDefault) > 0 {
		holders = inDefault
	}

	switch {
	case len(holders) == 1:
		return &holders[0], nil
	case len(holders) > 1:
		return nil, fmt.Errorf("several instances have the address %s: %s", strings.Join(addresses, " or "), strings.Join(running(holders), " and "))
	case len(stateless) > 0:
		return nil, fmt.Errorf("Incus gives no state of %s, which may have the controller's address", strings.Join(stateless, ", "))
	}

	return nil, nil
}

// hasAddress reports whether an instance in state has one of addresses, other than for itself alone.
func hasAddress(state *api.InstanceState, addresses []string) bool {
	for _, network := range state.Network {
		for _, a := range network.Addresses {
			if a.Scope == "global" && slices.Contains(addresses, a.Address) {
				return true
			}
		}
	}

	return false
}
