package cluster

import (
	"fmt"
	"time"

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

// State is the module's part: each node's answer, the cluster's instances, each pool's status on each member and its driver, the custom volumes of the local pools, the trust store and what the module kept.
type State struct {
	Unread         string                     `json:"unread,omitempty"`       // why the instances and certificates couldn't be read
	PoolsUnread    string                     `json:"pools_unread,omitempty"` // why the pools and their drivers couldn't be read
	Nodes          map[string]Node            `json:"nodes"`
	Instances      []Instance                 `json:"instances"`
	Pools          map[string]map[string]Pool `json:"pools"`                     // pool, then member
	Drivers        map[string]Driver          `json:"drivers"`                   // pool, then its driver
	Volumes        []Volume                   `json:"volumes"`                   // the custom volumes of the pools that aren't remote, by pool, project and name
	VolumesUnread  string                     `json:"volumes_unread,omitempty"`  // why a pool's volumes or the projects couldn't be read
	NetworksUnread string                     `json:"networks_unread,omitempty"` // why the networks couldn't be listed
	Certificates   []Certificate              `json:"certificates"`              // by name, then fingerprint
	Kept           *Kept                      `json:"kept,omitempty"`            // nil when no list is kept
}

// Kept is what the module keeps: the apps a power-off stopped or a power-on failed to start that none has started yet, and the infrastructure the power-off left running, for the power-on alone.
type Kept struct {
	Stopped        []StoppedApp   `json:"stopped"`
	Infrastructure []KeptInstance `json:"infrastructure,omitempty"`
	ByPowerOff     bool           `json:"by_poweroff,omitempty"` // a power-off made the list, unset in what a power-on leaves of it
}

// KeptInstance is an instance in what a module keeps.
type KeptInstance struct {
	Project string `json:"project"`
	Name    string `json:"name"`
}

// StoppedApp is an app a power-off stopped, with its LastUsed and boot.autostart.priority when the power-off noted it, or one a power-on tried to start, with its LastUsed after that.
type StoppedApp struct {
	Project           string    `json:"project"`
	Name              string    `json:"name"`
	LastUsed          time.Time `json:"last_used"`
	AutostartPriority string    `json:"autostart_priority,omitempty"`
}

// Node is whether a node answers at its address and says it's clustered.
type Node struct {
	Answers    bool   `json:"answers"`   // something accepts a connection at its address
	Clustered  bool   `json:"clustered"` // its own GET /1.0 says so
	Unread     string `json:"unread,omitempty"`
	Unresolved string `json:"unresolved,omitempty"` // the name in its address when the lookup failed, so nothing was asked there
}

// Instance is an instance of any project, with the config keys and the devices that decide how it evacuates, stops and starts.
type Instance struct {
	Project             string    `json:"project"`
	Name                string    `json:"name"`
	Type                string    `json:"type"`
	Member              string    `json:"member"`
	Status              string    `json:"status"`
	Evacuate            string    `json:"evacuate"`              // cluster.evacuate
	StopPriority        string    `json:"stop_priority"`         // boot.stop.priority
	AutostartPriority   string    `json:"autostart_priority"`    // boot.autostart.priority
	Autostart           string    `json:"autostart,omitempty"`   // boot.autostart
	HostShutdownTimeout string    `json:"host_shutdown_timeout"` // boot.host_shutdown_timeout
	LastUsed            time.Time `json:"last_used"`             // last_used_at, which Incus sets when it starts the instance
	Pools               []string  `json:"pools"`                 // the pools of its disk devices and its own volumes, by name
	FixedBy             []string  `json:"fixed_by"`              // the devices that keep it on its member when it evacuates by auto, by name
	Networks            []string  `json:"networks,omitempty"`    // the managed networks its NICs name, in order
}

// Pool is a storage pool's status on one member.
type Pool struct {
	Status string `json:"status"`
	Unread string `json:"unread,omitempty"`
}

// Driver is a storage pool's driver.
type Driver struct {
	Name   string `json:"name"`
	Remote bool   `json:"remote"` // its volumes live off the members, as on linstor or as Incus's storage_supported_drivers says
}

// Volume is a custom volume on one member's local pool.
type Volume struct {
	Pool    string `json:"pool"`
	Project string `json:"project"`
	Name    string `json:"name"`
	Member  string `json:"member"` // the volume's location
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
