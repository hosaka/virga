package ovn

import (
	"fmt"

	"hosaka.cc/virga/model"
)

// State is the module's part: the centrals, the chassis, each node's OVN service and the OVN networks. Without a formed cluster, and while Connection is "", all but Nodes is empty.
type State struct {
	Connection     string          `json:"connection,omitempty"`      // network.ovn.northbound_connection
	Unread         string          `json:"unread,omitempty"`          // why Connection doesn't tell the centrals, of which there are none then
	Outside        bool            `json:"outside,omitempty"`         // no central is in an instance of the cluster
	Centrals       []Central       `json:"centrals"`                  // in the key's order
	Chassis        []Chassis       `json:"chassis"`                   // by host name, then name
	ChassisUnread  string          `json:"chassis_unread,omitempty"`  // why the chassis weren't read, Unread when that is set
	Nodes          map[string]Node `json:"nodes"`                     // by node
	Networks       []Network       `json:"networks"`                  // by project and name
	NetworksUnread string          `json:"networks_unread,omitempty"` // why the networks couldn't be listed
}

// Central is an address of the key, with the instance that has it and the two databases there.
type Central struct {
	Address    string `json:"address"` // "10.0.0.101", without scheme, port or brackets
	Project    string `json:"project,omitempty"`
	Instance   string `json:"instance,omitempty"` // known while it is stopped too, once the run saw it run
	Member     string `json:"member,omitempty"`
	Unread     string `json:"unread,omitempty"` // why no running instance is known to have the address. Both rafts have it too then
	Northbound Raft   `json:"northbound"`
	Southbound Raft   `json:"southbound"`
}

// Raft is a database as one central's server of it sees its raft.
type Raft struct {
	Status  string   `json:"status,omitempty"`  // "cluster member"
	Leader  string   `json:"leader,omitempty"`  // "self", a server's short id or "unknown"
	Servers []string `json:"servers,omitempty"` // their addresses in order, "tcp:10.0.0.101:6643"
	Unread  string   `json:"unread,omitempty"`
}

// Chassis is a chassis the southbound database lists.
type Chassis struct {
	Name      string   `json:"name"`
	Hostname  string   `json:"hostname"`
	Addresses []string `json:"addresses"` // of its tunnels, in order
}

// Node is a node's host name, which its chassis has, and its OVN service.
type Node struct {
	Hostname string  `json:"hostname,omitempty"`
	Service  Service `json:"service"`
	Unread   string  `json:"unread,omitempty"`
}

// Service is a node's OVN service, without its certificates and its key.
type Service struct {
	Enabled        bool   `json:"enabled"`
	Database       string `json:"database,omitempty"` // the southbound database
	TunnelAddress  string `json:"tunnel_address,omitempty"`
	TunnelProtocol string `json:"tunnel_protocol,omitempty"`
	TLS            bool   `json:"tls,omitempty"` // it has a client key
}

// Network is an OVN network.
type Network struct {
	Project string               `json:"project"`
	Name    string               `json:"name"`
	Status  string               `json:"status"`           // the cluster's, "Errored" once its creation failed on a member and "Pending" until it is done
	Uplink  string               `json:"uplink,omitempty"` // "" and "none" as Incus has it
	Members map[string]NetworkOn `json:"members"`          // those that are Online
}

// NetworkOn is an OVN network on one member.
type NetworkOn struct {
	Status      string `json:"status"`                 // what Incus gives it there, "Created", "Unavailable", "Unknown", ...
	PortMissing bool   `json:"port_missing,omitempty"` // the uplink's bridge there has no port of Incus's, never set of a network whose creation failed or isn't done
	Unread      string `json:"unread,omitempty"`       // why its status or its port isn't known
}

// From is the module's part of c, and panics when c has none.
func From(c *model.Cluster) *State {
	part := c.Part(moduleName)

	s, ok := part.(*State)
	if !ok {
		panic(fmt.Sprintf("ovn: the model's part of module %s is a %T", moduleName, part))
	}

	return s
}
