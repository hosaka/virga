package ovn

import (
	"fmt"

	"hosaka.cc/virga/model"
)

// State is the part of the model that this module reads: what Virga knows about
// the OVN of one cluster at one moment. [From] returns it from a model.
//
// A cluster uses OVN when Connection is not "". On a cluster without OVN, and
// when no cluster is formed, the State has only Nodes, and its lists are empty.
//
// Where a read failed, a field named Unread or ending in Unread has the reason
// as one line of text, and the checks of this package report it. Such a field
// is "" when the read worked.
type State struct {
	// Connection is the value of the key network.ovn.northbound_connection
	// in the configuration of Incus, such as
	// "tcp:10.0.0.101:6641,tcp:10.0.0.102:6641". It has an address for each
	// central. It is "" when the key is unset, and when no server answered
	// as a member of a cluster.
	Connection string `json:"connection,omitempty"`

	// Unread says why Connection doesn't give the addresses of the
	// centrals, for example because one entry is not an address like
	// tcp:10.0.0.101:6641. Centrals is empty then.
	Unread string `json:"unread,omitempty"`

	// Outside is true when no central runs in an instance of this cluster.
	// Virga sets it only after it looked at the instances that run and
	// found none of the addresses there. It reads the databases through
	// those instances, so with Outside it knows nothing about the databases
	// and the chassis.
	Outside bool `json:"outside,omitempty"`

	// Centrals has one entry for each address in Connection, in the order
	// of Connection.
	Centrals []Central `json:"centrals"`

	// Chassis are the chassis that OVN's southbound database lists, sorted
	// by host name and then by name.
	Chassis []Chassis `json:"chassis"`

	// ChassisUnread says why the chassis weren't read. Chassis is empty
	// then. When Unread is set, ChassisUnread has the same text.
	ChassisUnread string `json:"chassis_unread,omitempty"`

	// Nodes has what Virga read from the IncusOS API of each node, by the
	// name of the node. It has every node of the model, members or not.
	Nodes map[string]Node `json:"nodes"`

	// Networks are the OVN networks that Incus manages, from every project,
	// sorted by project and then by name.
	Networks []Network `json:"networks"`

	// NetworksUnread says why Virga couldn't list the networks. Networks is
	// empty then.
	NetworksUnread string `json:"networks_unread,omitempty"`
}

// Central is one central of OVN, which is a server of OVN's northbound and
// southbound databases. Virga knows a central by its address in the key
// network.ovn.northbound_connection, and it looks for the instance of the
// cluster that has this address.
type Central struct {
	// Address is the host of the central in the key, such as "10.0.0.101".
	// It has no scheme, no port and no square brackets.
	Address string `json:"address"`

	// Project is the project of the central's instance. It is "" when
	// Instance is "".
	Project string `json:"project,omitempty"`

	// Instance is the name of the instance that has the address. It is ""
	// when Virga found no such instance. Virga finds the instance by its
	// address while the instance runs. After the instance stopped, Virga
	// still knows it from the Earlier of the module.Target, if that model
	// has the central with its instance.
	Instance string `json:"instance,omitempty"`

	// Member is the member of the cluster that the instance is on. It is ""
	// when Instance is "".
	Member string `json:"member,omitempty"`

	// Unread says why Virga read no database of this central: no running
	// instance has the address, or Virga can't tell which instance has it.
	// Northbound and Southbound have the same text in their Unread then.
	Unread string `json:"unread,omitempty"`

	// Northbound is the northbound database as this central sees it.
	Northbound Raft `json:"northbound"`

	// Southbound is the southbound database as this central sees it.
	Southbound Raft `json:"southbound"`
}

// Raft is one database of OVN as one central sees it. The centrals replicate
// each database among themselves with the Raft protocol, and each central runs
// one server of each database. The fields are what that server answers to
// ovs-appctl cluster/status.
type Raft struct {
	// Status is the status of the server. It is "cluster member" when the
	// server takes part in the cluster of the database.
	Status string `json:"status,omitempty"`

	// Leader is the leader of the database that the server names: "self",
	// the short ID of another server, or "unknown" when the server knows no
	// leader.
	Leader string `json:"leader,omitempty"`

	// Servers are the addresses of the servers that the server lists, such
	// as "tcp:10.0.0.101:6643", sorted.
	Servers []string `json:"servers,omitempty"`

	// Unread says why Virga didn't read the database on this central. The
	// other fields are empty then.
	Unread string `json:"unread,omitempty"`
}

// Chassis is one chassis that OVN's southbound database lists. A chassis is a
// host that OVN runs networks on.
type Chassis struct {
	// Name is the name of the chassis in OVN.
	Name string `json:"name"`

	// Hostname is the host name of the chassis. The checks compare it with
	// the Hostname of each Node to find the chassis of a member.
	Hostname string `json:"hostname"`

	// Addresses are the addresses of the tunnels of the chassis, sorted,
	// each address once.
	Addresses []string `json:"addresses"`
}

// Node is what Virga read about OVN from the IncusOS API of one node.
type Node struct {
	// Hostname is the host name that the node reports. OVN lists the
	// chassis of the node under this name.
	Hostname string `json:"hostname,omitempty"`

	// Service is the configuration of the OVN service of the node.
	Service Service `json:"service"`

	// Unread says why Virga didn't read the node. If only the read of the
	// OVN service failed, Hostname is set and Service is the zero value.
	Unread string `json:"unread,omitempty"`
}

// Service is the configuration of the OVN service of one node, as the IncusOS
// API of the node gives it. A node whose service is on connects to OVN's
// southbound database and becomes a chassis. The model leaves out the
// certificates and the key of the service.
type Service struct {
	// Enabled is true when the service is on.
	Enabled bool `json:"enabled"`

	// Database is the connection to OVN's southbound database, such as
	// "tcp:10.0.0.101:6642,tcp:10.0.0.102:6642".
	Database string `json:"database,omitempty"`

	// TunnelAddress is the address that the node uses for its tunnels. It
	// is "" when the configuration names none.
	TunnelAddress string `json:"tunnel_address,omitempty"`

	// TunnelProtocol is the protocol of the node's tunnels, as the
	// configuration names it.
	TunnelProtocol string `json:"tunnel_protocol,omitempty"`

	// TLS is true when the configuration has a TLS client key.
	TLS bool `json:"tls,omitempty"`
}

// Network is one OVN network that Incus manages.
type Network struct {
	// Project is the project of the network.
	Project string `json:"project"`

	// Name is the name of the network.
	Name string `json:"name"`

	// Status is the status that Incus gives the network in the whole
	// cluster, such as "Created". It is "Pending" until the creation is
	// done on every member, and "Errored" after the creation failed on a
	// member.
	Status string `json:"status"`

	// Uplink is the value of the network's key network, which names its
	// uplink network. It is "" or "none" for a network without an uplink,
	// as Incus has it.
	Uplink string `json:"uplink,omitempty"`

	// Members has the network on each member whose status is Online, by the
	// name of the member.
	Members map[string]NetworkOn `json:"members"`
}

// NetworkOn is one OVN network on one member.
type NetworkOn struct {
	// Status is the status that Incus gives the network on this member,
	// such as "Created", "Unavailable" or "Unknown".
	Status string `json:"status"`

	// PortMissing is true when the uplink of the network has a bridge as
	// its parent on this member, and the bridge has fewer ports to OVN than
	// the uplinks on it need. Virga counts the ports, because it can't tell
	// which port belongs to which uplink. PortMissing is never true for a
	// network whose Status in the cluster is "Pending" or "Errored".
	PortMissing bool `json:"port_missing,omitempty"`

	// Unread says why Virga doesn't know the status or the port.
	Unread string `json:"unread,omitempty"`
}

// From returns the part of this module from the model c, as [Module.Observe]
// built it or [Module.DecodePart] read it.
//
// From panics when c has no part of this module, for example because the setup
// doesn't load the module. A module of your own that calls From names "ovn" in
// its Reads. Virga then observes this module first, and it refuses to start
// when the setup lacks this module. Where a model can lack its parts, as in
// [module.Diagnoser], make sure with [model.Cluster.HasPart] that the part is
// there.
func From(c *model.Cluster) *State {
	part := c.Part(moduleName)

	s, ok := part.(*State)
	if !ok {
		panic(fmt.Sprintf("ovn: the model's part of module %s is a %T", moduleName, part))
	}

	return s
}
