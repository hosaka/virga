package cluster

import (
	"cmp"
	"fmt"
	"maps"
	"slices"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/model"
)

// parentKey is the key that gives a joining member parent for the network named network.
func parentKey(network, parent string) api.ClusterMemberConfigKey {
	return api.ClusterMemberConfigKey{Entity: "network", Name: network, Key: "parent", Value: parent}
}

// networkStatus is the status for the cluster of the physical network named network. One without that status, as an earlier Virga recorded it, counts as Created.
func networkStatus(s *State, network string) string {
	return cmp.Or(s.NetworkStatuses[network], api.NetworkStatusCreated)
}

// networksGate holds when a joining node gets one answer for each physical network that is Created: from byModule, the modules' keys, or from s with the parent that the members have.
func networksGate(s Settings, byModule []api.ClusterMemberConfigKey) model.Check {
	return func(c *model.Cluster) error {
		state := From(c)
		if state.NetworksUnread != "" {
			return fmt.Errorf("the cluster's networks weren't read: %s", state.NetworksUnread)
		}

		var errs []error

		for _, network := range state.PhysicalNetworks {
			if networkStatus(state, network) == api.NetworkStatusCreated {
				errs = append(errs, answeredOnce(c, s, byModule, network))
			}
		}

		return join(errs)
	}
}

// answeredOnce holds when either byModule or s answers a join for the network named network, and s with the parent that the members have.
func answeredOnce(c *model.Cluster, s Settings, byModule []api.ClusterMemberConfigKey, network string) error {
	listed := slices.IndexFunc(s.Networks, func(n NetworkSettings) bool { return n.Name == network })
	ofModule := slices.ContainsFunc(byModule, func(k api.ClusterMemberConfigKey) bool {
		return k.Entity == "network" && k.Name == network && k.Key == "parent"
	})

	switch {
	case ofModule && listed >= 0:
		return fmt.Errorf("network %s is in the cluster section of the topology, and a module answers the join for it. Take it out of the section", network)
	case ofModule:
		return nil
	case listed < 0:
		return fmt.Errorf("the cluster has the physical network %s, and the cluster section of the topology doesn't list it. Add the network to the section, with its parent", network)
	}

	return sameParent(c, s.Networks[listed])
}

// sameParent holds when every member of c that is Online, and whose parent was read, has the parent of n.
func sameParent(c *model.Cluster, n NetworkSettings) error {
	parents := From(c).PhysicalParents[n.Name]

	var errs []error

	for _, member := range slices.Sorted(maps.Keys(parents)) {
		if c.Members[member].Status != Online || parents[member] == n.Parent {
			continue
		}

		errs = append(errs, fmt.Errorf("network %s has %s on %s, and the topology gives it %s. A parent that differs by node can't be described", n.Name, parentText(parents[member]), member, n.Parent))
	}

	return join(errs)
}

// parentText says which parent a member has, for an error.
func parentText(parent string) string {
	if parent == "" {
		return "no parent"
	}

	return "the parent " + parent
}

// hasNetwork says whether the cluster has the physical network named network as Created.
func hasNetwork(s *State, network string) bool {
	return slices.Contains(s.PhysicalNetworks, network) && networkStatus(s, network) == api.NetworkStatusCreated
}

// parentsOn holds when node has the parent of each network of s that the cluster has, and fails when the networks weren't listed. A model without parents, as an earlier Virga recorded it, passes.
func parentsOn(node string, s Settings) model.Check {
	return func(c *model.Cluster) error {
		state := From(c)
		if len(s.Networks) > 0 && state.NetworksUnread != "" {
			return fmt.Errorf("the cluster's networks weren't read: %s", state.NetworksUnread)
		}

		var errs []error

		for _, n := range s.Networks {
			if !hasNetwork(state, n.Name) {
				continue
			}

			parent, read := state.PhysicalParents[n.Name][node]
			why, unread := state.ParentsUnread[n.Name][node]

			switch {
			case unread:
				errs = append(errs, fmt.Errorf("network %s's parent on %s wasn't read: %s", n.Name, node, why))
			case read && parent != n.Parent:
				errs = append(errs, fmt.Errorf("network %s has %s on %s, and the topology gives it %s. Set the parent on %s, or remove the member and install the node again", n.Name, parentText(parent), node, n.Parent, node))
			}
		}

		return join(errs)
	}
}

// networkAnswers are the keys that give a joining member the parent of each network of s that c's cluster has as Created.
func networkAnswers(c *model.Cluster, s Settings) []api.ClusterMemberConfigKey {
	state := From(c)

	var keys []api.ClusterMemberConfigKey

	for _, n := range s.Networks {
		if hasNetwork(state, n.Name) {
			keys = append(keys, parentKey(n.Name, n.Parent))
		}
	}

	return keys
}

// pendingNetwork says that node's join passes over network, which has status for the cluster and isn't Created.
func pendingNetwork(network, status, node string) string {
	return fmt.Sprintf("network %s is %s for the cluster, so %s doesn't get it. Somebody must define %s on %s before the network is created", network, status, node, network, node)
}
