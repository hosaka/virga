package linstor

import (
	"fmt"

	"hosaka.cc/virga/model"
)

// State is the module's part: the topology's section, the controller and what it lists, each node's satellite, and what Incus has in the LINSTOR pool.
type State struct {
	Settings    *Settings            `json:"settings,omitempty"` // nil without a section, and for one SettingsOf refuses
	Controller  Controller           `json:"controller"`
	Members     map[string]Member    `json:"members"`                // by node
	Satellites  map[string]Satellite `json:"satellites"`             // by LINSTOR node name
	Resources   []Resource           `json:"resources"`              // by name
	Volumes     []VolumeDefinition   `json:"volumes"`                // by resource, then number
	Incus       []string             `json:"incus"`                  // the volumes and snapshots Incus has in the pool, by LINSTOR's names, "containers/incus-volume-app/s1"
	Unread      string               `json:"unread,omitempty"`       // why the controller's lists weren't read
	IncusUnread string               `json:"incus_unread,omitempty"` // why what Incus has in the pool wasn't read
}

// Controller is the LINSTOR controller the cluster uses.
type Controller struct {
	Connection     string `json:"connection"` // storage.linstor.controller_connection, "" when unset
	Version        string `json:"version"`
	Project        string `json:"project"` // of the instance it runs in, "" when none owns its address
	Instance       string `json:"instance"`
	Member         string `json:"member"`
	Unread         string `json:"unread,omitempty"`
	InstanceUnread string `json:"instance_unread,omitempty"` // why an instance that may own its address couldn't be read
}

// Member is a node's satellite as the node's IncusOS has it.
type Member struct {
	Staged   string `json:"staged"` // the satellite its next start runs, "1.35.3", "" on a node without the application
	Pinned   bool   `json:"pinned"`
	Enabled  bool   `json:"enabled"`  // the IncusOS service is switched on, which doesn't say that the satellite runs
	Diskless bool   `json:"diskless"` // the topology's section has the node without LINSTOR storage
	Unread   string `json:"unread,omitempty"`
}

// Satellite is a node as LINSTOR lists it.
type Satellite struct {
	Address      string   `json:"address"`
	Connection   string   `json:"connection"`    // "ONLINE", "OFFLINE", "VERSION_MISMATCH", ...
	StoragePools []string `json:"storage_pools"` // without DfltDisklessStorPool, which every node has
}

// Resource is a resource definition with its replicas.
type Resource struct {
	Name      string    `json:"name"`
	IncusType string    `json:"incus_type"` // its definition's Aux/Incus/type, "containers"
	IncusName string    `json:"incus_name"` // its definition's Aux/Incus/name, "incus-volume-app"
	Snapshots []string  `json:"snapshots"`  // what follows Aux/Incus/snapshot-name/ in its definition's keys
	Replicas  []Replica `json:"replicas"`   // by node
}

// Replica is a resource on one node.
type Replica struct {
	Node        string            `json:"node"`
	Diskless    bool              `json:"diskless"` // the flag DISKLESS, as a tie breaker has it
	InUse       *bool             `json:"in_use"`   // nil when its satellite gives no state: unknown, not false
	Deleting    bool              `json:"deleting"`
	Disks       []string          `json:"disks"`       // each volume's disk state, "" when its satellite gives none
	Connections map[string]string `json:"connections"` // peer's LINSTOR node name to its connection state
	Replication map[string]string `json:"replication"` // peer's LINSTOR node name to its replication state, of several volumes one that isn't Established
}

// VolumeDefinition is a volume of a resource.
type VolumeDefinition struct {
	Resource string `json:"resource"`
	Number   int    `json:"number"`
	SizeKiB  int64  `json:"size_kib"`
	Exact    bool   `json:"exact"` // the resource definition's DrbdOptions/ExactSize
}

// From is the module's part of c, and panics when c has none.
func From(c *model.Cluster) *State {
	part := c.Part(moduleName)

	s, ok := part.(*State)
	if !ok {
		panic(fmt.Sprintf("linstor: the model's part of module %s is a %T", moduleName, part))
	}

	return s
}
