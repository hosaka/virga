package linstor

import (
	"fmt"
	"slices"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/model"
)

// State is the module's part: the topology's section, the controller and what it lists, each node's satellite, and what Incus has in the LINSTOR pool. When no member of the cluster answered, so that the model has no Server, all but Settings, Members and Kept is empty, Unread and IncusUnread too.
type State struct {
	Settings       *Settings            `json:"settings,omitempty"` // nil without a section, and for one SettingsOf refuses
	Controller     Controller           `json:"controller"`
	Members        map[string]Member    `json:"members"`                // by node
	Satellites     map[string]Satellite `json:"satellites"`             // by LINSTOR node name
	Resources      []Resource           `json:"resources"`              // by name
	Volumes        []VolumeDefinition   `json:"volumes"`                // by resource, then number
	Incus          []string             `json:"incus"`                  // the volumes and snapshots Incus has in the pool, by LINSTOR's names, "containers/incus-volume-app/s1"
	ResourceGroups map[string]string    `json:"resource_groups"`        // by Incus pool on LINSTOR, the name of its resource group
	PlacesOn       map[string][]string  `json:"places_on"`              // by Incus pool, the storage pools its resource group places on, empty for any. A pool has no entry when LINSTOR didn't list its group and when the lists weren't read
	Unread         string               `json:"unread,omitempty"`       // why the controller's lists weren't read, "" without a connection too
	IncusUnread    string               `json:"incus_unread,omitempty"` // why what Incus has in the pool wasn't read
	Kept           Kept                 `json:"kept,omitzero"`
}

// Kept is what the module keeps: what ran beside LINSTOR's controller on a member that reboots, by member, from before its evacuation until all of it runs again.
type Kept struct {
	Ran map[string][]cluster.KeptInstance `json:"ran"`
}

// Controller is the LINSTOR controller the cluster uses, empty without a connection.
type Controller struct {
	Connection      string `json:"connection"` // storage.linstor.controller_connection, "" when unset and when no member of the cluster answered
	Version         string `json:"version"`    // "" when Unread is set
	Project         string `json:"project"`    // of the instance it runs in, "" when InstanceUnread is set, and when no instance has its address
	Instance        string `json:"instance"`
	Member          string `json:"member"`
	Unread          string `json:"unread,omitempty"`
	InstanceUnread  string `json:"instance_unread,omitempty"`  // why its instance isn't known: it couldn't be looked for, one that may be it couldn't be read, or several have its address
	InstanceSettled bool   `json:"instance_settled,omitempty"` // no instance has its address, by a search in which every one that runs showed its own. Without it and without an instance the run's next observation looks again
}

// Member is a node's part in LINSTOR: its satellite as its IncusOS has it, what the topology's section says of its storage, and where LINSTOR may have it.
type Member struct {
	Staged          string   `json:"staged"` // the satellite its next start runs, "1.35.3", "" on a node without the application and on one that wasn't read
	Pinned          bool     `json:"pinned"`
	Enabled         bool     `json:"enabled"`   // the IncusOS service is switched on, which doesn't say that the satellite runs
	Diskless        bool     `json:"diskless"`  // the topology's section lists the node as diskless, whatever storage pools its satellite has
	Addresses       []string `json:"addresses"` // the IP addresses of the host in the node's address, every one a name resolves to where Virga runs, in order. Empty when AddressesUnread is set
	Unread          string   `json:"unread,omitempty"`
	AddressesUnread string   `json:"addresses_unread,omitempty"` // why the name in its address didn't resolve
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
	Resource      string            `json:"resource"`
	Number        int               `json:"number"`
	SizeKiB       int64             `json:"size_kib"`
	Exact         bool              `json:"exact"`                    // the resource definition's DrbdOptions/ExactSize
	Minor         int               `json:"minor"`                    // of its DRBD device, the same on every member. 0 when LINSTOR gives none
	Devices       map[string]int64  `json:"devices,omitempty"`        // an exact volume's device size in KiB, by node, where it was read
	DevicesUnread map[string]string `json:"devices_unread,omitempty"` // why it wasn't, by the other nodes with a replica
}

// resource is the resource definition name, one with nothing in it when the lists have none.
func (s *State) resource(name string) Resource {
	i := slices.IndexFunc(s.Resources, func(r Resource) bool { return r.Name == name })
	if i < 0 {
		return Resource{}
	}

	return s.Resources[i]
}

// volumeName is what a person knows resource's volumes by: "containers/incus-volume-app" for one that Incus made, and else resource itself.
func (s *State) volumeName(resource string) string {
	r := s.resource(resource)
	if r.IncusType == "" {
		return resource
	}

	return r.IncusType + "/" + r.IncusName
}

// byName are volumes by what a person knows them by, which a virtual machine's two share as they share their definition.
func (s *State) byName(volumes []VolumeDefinition) map[string][]VolumeDefinition {
	named := map[string][]VolumeDefinition{}

	for _, v := range volumes {
		name := s.volumeName(v.Resource)
		named[name] = append(named[name], v)
	}

	return named
}

// on are those of volumes that have a replica on node.
func (s *State) on(node string, volumes []VolumeDefinition) []VolumeDefinition {
	return slices.DeleteFunc(slices.Clone(volumes), func(v VolumeDefinition) bool {
		return !slices.ContainsFunc(s.resource(v.Resource).Replicas, func(r Replica) bool { return r.Node == node })
	})
}

// definitionsOf are the resource definitions of volumes, by name.
func definitionsOf(volumes []VolumeDefinition) []string {
	var names []string
	for _, v := range volumes {
		names = append(names, v.Resource)
	}

	slices.Sort(names)

	return slices.Compact(names)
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
