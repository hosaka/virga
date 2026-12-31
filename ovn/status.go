package ovn

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

// Status returns the status of the module, which is the command virga ovn
// status. Its table has these columns:
//
//   - SERVICE is "on" or "off", for the OVN service of the node's IncusOS. It
//     is "-" for a node that wasn't read.
//   - TUNNEL is the tunnel address and the tunnel protocol of the node's
//     [Service]. It is "-" without an address.
//   - CHASSIS is "yes" or "no", and it says whether OVN's southbound database
//     lists a chassis with the host name of the node. It is "-" when the
//     chassis weren't read, and when the node's host name isn't known.
//
// The lines under the table are:
//
//   - connection is the value of the key network.ovn.northbound_connection,
//     and whether OVN is outside the cluster.
//   - central is there once for each central, with its instance and its part
//     in each database, or with why Virga read no database of it.
//   - chassis is there when OVN lists a chassis whose host name no node has,
//     and when the chassis weren't read. Virga can't tell which chassis
//     belongs to no node while a node's host name isn't known, so the status
//     then has no such line.
//   - networks names each OVN network with its status.
//
// The status reads nothing beyond the observation, so it has no Observe.
func (Module) Status() module.Status {
	return module.Status{
		Description: `Show the OVN service of every node, OVN's centrals and the OVN networks.

A central is a server of OVN's two databases, northbound and southbound. A chassis is a
host that OVN runs networks on, and every member of the cluster must be one.

The lines under the table give the value of network.ovn.northbound_connection, the part
of each central in each database, and the status of each network. A line also names the
chassis that belong to no node, if OVN lists any.`,
		Columns: []module.Column{
			{Header: "SERVICE", Help: "on or off, for the OVN service of the node's IncusOS. - for a node that wasn't read", Value: service},
			{Header: "TUNNEL", Help: "the address and the protocol of the node's tunnels. - when its OVN service names no address or wasn't read", Value: tunnel},
			{Header: "CHASSIS", Help: "yes when OVN's southbound database lists a chassis with the node's host name, no when it doesn't. - when the chassis or the host name weren't read", Value: isListed},
		},
		Lines: ovnLines,
	}
}

// service is whether node's OVN service is on.
func service(c *model.Cluster, node string) string {
	n := From(c).Nodes[node]

	switch {
	case n.Unread != "":
		return "-"
	case n.Service.Enabled:
		return "on"
	default:
		return "off"
	}
}

// tunnel is the address and the protocol of node's tunnels.
func tunnel(c *model.Cluster, node string) string {
	s := From(c).Nodes[node].Service
	if s.TunnelAddress == "" {
		return "-"
	}

	return strings.TrimSpace(s.TunnelAddress + " " + s.TunnelProtocol)
}

// isListed is whether OVN lists a chassis of node's host name.
func isListed(c *model.Cluster, node string) string {
	s := From(c)
	host := s.Nodes[node].Hostname

	switch {
	case s.Connection == "" || s.ChassisUnread != "" || host == "":
		return "-"
	case slices.ContainsFunc(s.Chassis, func(chassis Chassis) bool { return chassis.Hostname == host }):
		return "yes"
	default:
		return "no"
	}
}

// ovnLines are the connection, the centrals, the chassis of no node and the networks.
func ovnLines(c *model.Cluster, _ []module.Module) []module.Line {
	s := From(c)
	lines := []module.Line{{Label: "connection", Text: connectionText(c)}}

	for _, central := range s.Centrals {
		lines = append(lines, module.Line{Label: "central", Text: centralText(central)})
	}

	text := strayText(c)
	if text != "" {
		lines = append(lines, module.Line{Label: "chassis", Text: text})
	}

	return append(lines, module.Line{Label: "networks", Text: networksText(c)})
}

// connectionText is the key's value, or why there is none.
func connectionText(c *model.Cluster) string {
	s := From(c)

	// Without the cluster's members the module's part is empty, which isn't a key that is unset.
	_, err := c.MemberNames()

	switch {
	case err != nil:
		return "not read: " + err.Error()
	case s.Connection == "":
		return "none, " + connectionKey + " is unset"
	case s.Outside:
		return s.Connection + ", outside the cluster"
	default:
		return s.Connection
	}
}

// centralText is where central runs and its part in each database, or why it wasn't read.
func centralText(central Central) string {
	if central.Unread != "" {
		return central.Address + ": " + central.Unread
	}

	return fmt.Sprintf("%s, the instance %s of the project %s on %s: northbound %s, southbound %s",
		central.Address, central.Instance, central.Project, central.Member, part(central.Northbound), part(central.Southbound))
}

// part is what the server of one database is in its raft.
func part(r Raft) string {
	switch {
	case r.Unread != "":
		return "not read"
	case !r.led():
		return "no leader"
	case r.Leader == "self":
		return "leader"
	default:
		return "follower"
	}
}

// strayText names the chassis whose host name no node has, "" when there is none or that can't be told.
func strayText(c *model.Cluster) string {
	s := From(c)
	if s.ChassisUnread != "" {
		return "not read: " + s.ChassisUnread
	}

	nodes := map[string]bool{}
	for name := range c.Nodes {
		host := s.Nodes[name].Hostname
		if host == "" {
			return ""
		}

		nodes[host] = true
	}

	var strays []string

	for _, chassis := range s.Chassis {
		if !nodes[chassis.Hostname] {
			strays = append(strays, chassis.Hostname)
		}
	}

	switch len(strays) {
	case 0:
		return ""
	case 1:
		return "OVN lists 1 that belongs to no node: " + strays[0]
	default:
		return fmt.Sprintf("OVN lists %d that belong to no node: %s", len(strays), strings.Join(strays, ", "))
	}
}

// networksText names each OVN network with its status.
func networksText(c *model.Cluster) string {
	s := From(c)

	var networks []string
	for _, n := range s.Networks {
		networks = append(networks, n.Project+"/"+n.Name+" "+n.Status)
	}

	_, err := c.MemberNames()

	switch {
	case err != nil:
		return "not read: " + err.Error()
	case s.NetworksUnread != "":
		return "not read: " + s.NetworksUnread
	default:
		return cmp.Or(strings.Join(networks, ", "), "none")
	}
}
