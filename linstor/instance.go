package linstor

import (
	"context"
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
	ctl.InstanceSettled = known && i == nil

	if !known && len(running(local.Instances)) > 0 {
		holders, settled := cluster.HoldersOf(ctx, t, c, "the controller's", []string{host})
		i, ctl.InstanceUnread = holders[host].Instance, holders[host].Unread
		ctl.InstanceSettled = settled && i == nil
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
