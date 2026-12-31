package linstor

import (
	"fmt"
	"slices"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/model"
)

// State is the part of the model that the linstor module owns. [From] returns
// it from a model.
//
// When no member of a cluster answered, the model has no Server. Then
// everything but Settings, Nodes and Kept is empty, and Unread and IncusUnread
// are "" too.
type State struct {
	// Settings is the linstor section of the topology, with its defaults
	// set. It is nil when the topology has no such section, and when the
	// section isn't valid.
	Settings *Settings `json:"settings,omitempty"`

	// Controller is the LINSTOR controller that the Incus of the cluster
	// uses.
	Controller Controller `json:"controller"`

	// Nodes has what the module read about each node of the model apart
	// from the lists of the controller, by the name of the node. It also
	// has the nodes that aren't members of the cluster.
	Nodes map[string]Node `json:"nodes"`

	// Satellites has the nodes that the controller lists, by the name that
	// LINSTOR has for the node. Virga registers a node in LINSTOR under the
	// name that the node has in the model.
	Satellites map[string]Satellite `json:"satellites"`

	// Resources are the resource definitions that the controller lists,
	// each with its replicas, sorted by name.
	Resources []Resource `json:"resources"`

	// Volumes are the volumes of those resource definitions, sorted by
	// resource and then by number.
	Volumes []VolumeDefinition `json:"volumes"`

	// Incus has the volumes and the snapshots that Incus has in its pools
	// on LINSTOR, of every project, sorted. Each one is written as LINSTOR
	// knows it: "containers/incus-volume-app" for the volume of the
	// container app, and "containers/incus-volume-app/s1" for its snapshot
	// s1. Incus is empty when IncusUnread is set.
	Incus []string `json:"incus"`

	// ResourceGroups has the name of the resource group in LINSTOR of each
	// Incus pool on LINSTOR, by the name of the pool. The group is the
	// linstor.resource_group.name of the pool, or the name of the pool when
	// the key isn't set.
	ResourceGroups map[string]string `json:"resource_groups"`

	// PlacesOn has the LINSTOR storage pools that the resource group of
	// each Incus pool places volumes on, by the name of the Incus pool. An
	// empty list means that the group places on any storage pool. A pool
	// has no entry when the controller didn't list its group, and when the
	// lists weren't read.
	PlacesOn map[string][]string `json:"places_on"`

	// PlaceCounts has the place count of each resource group that the
	// controller lists, by the name of the group. The place count is how
	// many replicas with a disk LINSTOR makes of a volume in the group. A
	// group without a place count has no entry. PlaceCounts is nil when no
	// group has one, and when the lists weren't read.
	PlaceCounts map[string]int `json:"place_counts,omitempty"`

	// Unread is why the lists of the controller weren't read. It is "" when
	// they were read, and when Incus uses no controller.
	Unread string `json:"unread,omitempty"`

	// IncusUnread is why Virga didn't read what Incus has in its pools on
	// LINSTOR. It is "" when that was read.
	IncusUnread string `json:"incus_unread,omitempty"`

	// Kept is the document that the module kept about this cluster.
	Kept Kept `json:"kept,omitzero"`
}

// Kept is the document that the module keeps about a cluster. A kept document
// is JSON that a module saves in a step of an operation and gets back in each
// later observation.
type Kept struct {
	// Ran has the instances that ran on a member beside the instance of the
	// controller before a reboot evacuated the member, by the name of the
	// member. The module keeps the list only for a member that the
	// controller runs on. After the restore of the member it starts each of
	// them that is still stopped, and then it removes the list.
	Ran map[string][]cluster.KeptInstance `json:"ran"`
}

// Controller is the LINSTOR controller that the Incus of a cluster uses. It is
// the zero value when Incus uses none.
type Controller struct {
	// Connection is the value of storage.linstor.controller_connection in
	// the configuration of Incus, which lists the addresses of the
	// controllers. It is "" when the key isn't set, and when no member of
	// the cluster answered.
	Connection string `json:"connection"`

	// Version is the version of the controller, such as "1.35.3". It is ""
	// when Unread is set.
	Version string `json:"version"`

	// Project is the project of the instance that the controller runs in.
	// Virga finds the instance by the address of the controller. Project,
	// Instance and Member are "" when InstanceUnread is set, and when no
	// instance has that address.
	Project string `json:"project"`

	// Instance is the name of the instance that the controller runs in.
	Instance string `json:"instance"`

	// Member is the member of the cluster that the instance is on.
	Member string `json:"member"`

	// Unread is why the controller wasn't read. It is "" when the
	// controller gave its version, and when Incus uses no controller.
	Unread string `json:"unread,omitempty"`

	// InstanceUnread is why the instance of the controller isn't known:
	// Virga couldn't look for it, Virga couldn't read an instance that can
	// be the one, or more than one instance has the address.
	InstanceUnread string `json:"instance_unread,omitempty"`

	// InstanceSettled is true when Virga looked for the instance and found
	// that no instance that runs has the address of the controller. Every
	// instance that runs showed its addresses in that search. While
	// InstanceSettled is false and Instance is "", the next observation of
	// the same run looks again.
	InstanceSettled bool `json:"instance_settled,omitempty"`
}

// Node is what the module read about one node apart from the lists of the
// controller: the satellite as the IncusOS of the node has it, what the section
// of the topology says about the node's storage, and the IP addresses of the
// node.
type Node struct {
	// Staged is the version of the satellite that the node runs after its
	// next start, such as "1.35.3". It is "" on a node without the
	// application incus-linstor, and on a node that wasn't read.
	Staged string `json:"staged"`

	// Pinned is true when the application incus-linstor is pinned on the
	// node, so that IncusOS leaves the satellite at its version when it
	// looks for updates.
	Pinned bool `json:"pinned"`

	// Enabled is true when the LINSTOR service of IncusOS is switched on.
	// It doesn't say that the satellite runs.
	Enabled bool `json:"enabled"`

	// Diskless is true when the section of the topology lists the node as
	// diskless. It says nothing about the storage pools that the node's
	// satellite has.
	Diskless bool `json:"diskless"`

	// Addresses are the IP addresses of the host in the node's address,
	// sorted. For a host name, they are all the addresses that the name
	// resolves to on the machine that runs Virga. Virga registers the
	// satellite of the node in LINSTOR at the first of them. Addresses is
	// empty when AddressesUnread is set.
	Addresses []string `json:"addresses"`

	// Unread is why the application or the LINSTOR service of the node
	// wasn't read. It is "" when no read failed.
	Unread string `json:"unread,omitempty"`

	// AddressesUnread is why the host in the node's address didn't resolve.
	AddressesUnread string `json:"addresses_unread,omitempty"`
}

// Satellite is a node as the LINSTOR controller lists it.
type Satellite struct {
	// Address is the IP address of the node's active network interface in
	// LINSTOR, or of its first interface when none is active. It is "" when
	// LINSTOR has no address for the node.
	Address string `json:"address"`

	// Connection is the status of the controller's connection to the
	// satellite, such as "ONLINE", "OFFLINE" or "VERSION_MISMATCH". A
	// satellite at VERSION_MISMATCH runs another version than the
	// controller, and it gives no state of its replicas.
	Connection string `json:"connection"`

	// StoragePools are the names of the storage pools that LINSTOR has on
	// the node, sorted. DfltDisklessStorPool, which every node has, is left
	// out.
	StoragePools []string `json:"storage_pools"`

	// OSPools has the IncusOS pool under each ZFS storage pool of the node,
	// by the name of the storage pool. It is the pool of the dataset that the
	// storage pool is on. A storage pool of another kind, such as a diskless
	// one, has no entry, and neither has a ZFS one whose answer has no
	// dataset property. OSPools is nil when no storage pool has one.
	OSPools map[string]string `json:"os_pools,omitempty"`
}

// Resource is a resource definition of LINSTOR with its replicas. Incus makes
// one for each of its volumes, and it sets the properties that IncusType,
// IncusName and Snapshots come from.
type Resource struct {
	// Name is the name of the resource definition in LINSTOR.
	Name string `json:"name"`

	// IncusType is the property Aux/Incus/type of the definition, such as
	// "containers". It is "" for a resource that Incus didn't make.
	IncusType string `json:"incus_type"`

	// IncusName is the property Aux/Incus/name of the definition, such as
	// "incus-volume-app".
	IncusName string `json:"incus_name"`

	// Snapshots are the names that the snapshots of the volume have in
	// Incus, sorted. They come from the properties of the definition whose
	// keys start with Aux/Incus/snapshot-name/.
	Snapshots []string `json:"snapshots"`

	// Replicas are the replicas of the resource, sorted by node.
	Replicas []Replica `json:"replicas"`
}

// Replica is one resource on one node.
type Replica struct {
	// Node is the name that LINSTOR has for the node.
	Node string `json:"node"`

	// Diskless is true when the replica has the flag DISKLESS. Such a
	// replica is meant to have no disk, as a tie breaker is.
	Diskless bool `json:"diskless"`

	// InUse says whether the replica is in use on its node. It is nil when
	// the satellite gives no state, which means unknown and not false.
	InUse *bool `json:"in_use"`

	// Deleting is true when the replica has the flag DELETE or DRBD_DELETE.
	Deleting bool `json:"deleting"`

	// Disks has the DRBD disk state of each volume of the replica, such as
	// "UpToDate", "Diskless" or "SyncTarget(75.23%)". A state is "" when
	// the satellite gives none.
	Disks []string `json:"disks"`

	// Connections has the state of the DRBD connection to each peer, such
	// as "Connected" or "StandAlone", by the name that LINSTOR has for the
	// peer. A peer that LINSTOR lists no node for is there by its hostname.
	Connections map[string]string `json:"connections"`

	// Replication has the state of the replication with each peer, such as
	// "Established", by the name that LINSTOR has for the peer. If the
	// replica has more than one volume and one of them isn't "Established",
	// the map has the state of such a volume.
	Replication map[string]string `json:"replication"`
}

// VolumeDefinition is one volume of a resource definition. A resource
// definition can have more than one, and that of a virtual machine has two.
type VolumeDefinition struct {
	// Resource is the name of the resource definition.
	Resource string `json:"resource"`

	// Number is the number of the volume in its resource definition.
	Number int `json:"number"`

	// SizeKiB is the size that LINSTOR has for the volume, in KiB.
	SizeKiB int64 `json:"size_kib"`

	// Exact is true when the resource definition has the property
	// DrbdOptions/ExactSize. The comments of this package then say that the
	// volume has an exact size. LINSTOR can shrink the DRBD device of such
	// a volume back to SizeKiB after the device grew.
	Exact bool `json:"exact"`

	// Minor is the minor number of the volume's DRBD device, which is the
	// same on every node. It is 0 when LINSTOR gives none.
	Minor int `json:"minor"`

	// Devices has the size of the DRBD device in KiB on each node where
	// Virga read it, by the name of the node. Virga reads the device only
	// for a volume with an exact size, on the nodes that have a replica,
	// and through a container that runs on the node.
	Devices map[string]int64 `json:"devices,omitempty"`

	// DevicesUnread has why the size wasn't read on each other node that
	// has a replica, such as "no container runs there", by the name of the
	// node.
	DevicesUnread map[string]string `json:"devices_unread,omitempty"`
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

// From returns the part of the linstor module in the model c. It panics when c
// has no such part. Where a model can be without parts, as in the Diagnose of a
// [module.Diagnoser], call [model.Cluster.HasPart] first.
func From(c *model.Cluster) *State {
	part := c.Part(moduleName)

	s, ok := part.(*State)
	if !ok {
		panic(fmt.Sprintf("linstor: the model's part of module %s is a %T", moduleName, part))
	}

	return s
}
