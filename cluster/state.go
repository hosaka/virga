package cluster

import (
	"fmt"

	"hosaka.cc/virga/model"
)

// moduleName is the key of the module's part in the model.
const moduleName = "cluster"

// The statuses Incus reports for a member.
const (
	Online    = model.Online
	Offline   = model.Offline
	Evacuated = model.Evacuated
	Blocked   = model.Blocked
)

// State is the module's part: each node's answer, the cluster's instances, each pool's status on each member and the trust store.
type State struct {
	Unread       string                     `json:"unread,omitempty"` // why the cluster's lists couldn't be read
	Nodes        map[string]Node            `json:"nodes"`
	Instances    []Instance                 `json:"instances"`
	Pools        map[string]map[string]Pool `json:"pools"`        // pool, then member
	Certificates []Certificate              `json:"certificates"` // by name, then fingerprint
}

// Node is whether a node answers at its address and says it's clustered.
type Node struct {
	Answers   bool   `json:"answers"`   // something accepts a connection at its address
	Clustered bool   `json:"clustered"` // its own GET /1.0 says so
	Unread    string `json:"unread,omitempty"`
}

// Instance is an instance of any project, with the config keys that decide how it evacuates, stops and starts.
type Instance struct {
	Project             string `json:"project"`
	Name                string `json:"name"`
	Type                string `json:"type"`
	Member              string `json:"member"`
	Status              string `json:"status"`
	Evacuate            string `json:"evacuate"`              // cluster.evacuate
	StopPriority        string `json:"stop_priority"`         // boot.stop.priority
	AutostartPriority   string `json:"autostart_priority"`    // boot.autostart.priority
	HostShutdownTimeout string `json:"host_shutdown_timeout"` // boot.host_shutdown_timeout
}

// Pool is a storage pool's status on one member.
type Pool struct {
	Status string `json:"status"`
	Unread string `json:"unread,omitempty"`
}

// Certificate is a certificate of the cluster's trust store.
type Certificate struct {
	Name        string `json:"name"`
	Type        string `json:"type"` // "client", "server" or "metrics"
	Fingerprint string `json:"fingerprint"`
}

// From is the module's part of c, and panics when c has none.
func From(c *model.Cluster) *State {
	part := c.Part(moduleName)

	s, ok := part.(*State)
	if !ok {
		panic(fmt.Sprintf("cluster: the model's part of module %s is a %T", moduleName, part))
	}

	return s
}
