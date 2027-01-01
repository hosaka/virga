package cluster

import (
	"fmt"
	"time"

	"hosaka.cc/virga/model"
)

// moduleName is the key of the module's part in the model.
const moduleName = "cluster"

// The statuses that Incus reports for a member. Each is the constant of the
// same name in the package model, so a caller can use either.
const (
	// Online is the status of a member that is in service.
	Online = model.Online

	// Offline is the status of a member that Incus got no heartbeat from in
	// time.
	Offline = model.Offline

	// Evacuated is the status of a member after its evacuation, until
	// someone restores it.
	Evacuated = model.Evacuated
)

// State is the part of the cluster module in the model. [From] returns it from
// a model.
//
// [Module.Observe] fills it. It fills Nodes and OwnPools from what each node
// answers, and Nodes has every node of the model. Observe reads the other
// fields through the cluster, so they are empty when the model has no cluster.
// When a read failed, the field for its reason says why, and the fields that
// the read fills are empty. Make sure that the reason is "" before you take an
// empty list for a fact.
type State struct {
	// Unread says why the instances and the certificates couldn't be read.
	// It is "" when they were read. Otherwise Instances, Certificates and
	// Volumes are empty.
	Unread string `json:"unread,omitempty"`

	// PoolsUnread says why the storage pools and their drivers couldn't be
	// read. It is "" when they were read. Otherwise Pools, PoolStatuses,
	// Drivers and Volumes are empty.
	PoolsUnread string `json:"pools_unread,omitempty"`

	// Nodes has what each node answered at its own address, by the name of
	// the node.
	Nodes map[string]Node `json:"nodes"`

	// OwnPools has the storage pools in the own Incus of each node that is no
	// member of a cluster, by the name of the node and then sorted by name. A
	// failed join can leave such pools on a node.
	//
	// A node that has no pool has an empty list here. A node has no entry when
	// its Incus is part of a cluster, when the node doesn't answer, and when
	// its pools couldn't be read. An earlier version of Virga didn't read these
	// pools, so a model from that version has no entry for any node.
	OwnPools map[string][]OwnPool `json:"own_pools,omitempty"`

	// Instances are the instances of every project, in the order in which
	// Incus lists them.
	Instances []Instance `json:"instances"`

	// Pools has the status and the source of each storage pool on each
	// member, by the name of the pool and then by the name of the member.
	Pools map[string]map[string]Pool `json:"pools"`

	// PoolStatuses has the status of each storage pool for the cluster, by
	// the name of the pool. Virga takes it from the list of pools that
	// Incus gives for the whole cluster. The status is "Pending" until
	// somebody creates the pool for the cluster. Incus then sets "Errored"
	// before it creates the pool on the first member, and "Created" after
	// the last one. So the status is "Errored" while the creation runs, and
	// it stays "Errored" if the creation fails.
	//
	// When a node joins, Incus gives it no pool that is Pending here, so
	// for [Join] the cluster doesn't have that pool yet.
	//
	// The status of a pool on one member is in Pools, and it can be a
	// different one. For example, the creation of a pool can fail on the
	// first member. The pool is then Errored for the cluster and still
	// Pending on each member.
	//
	// An earlier version of Virga didn't record this status. In a model
	// from that version, PoolStatuses is empty and Pools still has the
	// pools. Virga then takes it that the cluster has each of them.
	PoolStatuses map[string]string `json:"pool_statuses,omitempty"`

	// Drivers has the driver of each storage pool, by the name of the pool.
	Drivers map[string]Driver `json:"drivers"`

	// Volumes are the custom volumes of the pools that aren't remote,
	// sorted by pool, project and name. A volume on a remote pool, such as
	// one on LINSTOR, isn't in the list.
	Volumes []Volume `json:"volumes"`

	// VolumesUnread says why the volumes of a pool, or the projects,
	// couldn't be read. It is "" when all were read. Otherwise Volumes can
	// lack a volume, the Pools of an instance can lack a pool, and the
	// FixedBy of an instance can name a device that Incus can move.
	VolumesUnread string `json:"volumes_unread,omitempty"`

	// PhysicalNetworks are the names of the managed networks of the project
	// default that have the type physical, sorted. A network card that Incus
	// doesn't manage isn't in the list.
	//
	// An earlier version of Virga didn't record these names, so a model from
	// that version has none.
	PhysicalNetworks []string `json:"physical_networks,omitempty"`

	// NetworkStatuses has the status of each network of PhysicalNetworks for
	// the cluster, by the name of the network. Virga takes it from the list
	// of networks that Incus gives for the whole cluster. The status is
	// "Pending" until somebody creates the network for the cluster. After
	// that it is "Created", or "Errored" when the creation failed.
	//
	// When a node joins, Incus gives it only the networks that are Created
	// here, so for [Join] the cluster doesn't have the others yet.
	//
	// An earlier version of Virga didn't record this status. In a model from
	// that version, NetworkStatuses is empty and PhysicalNetworks can still
	// have networks. Virga then takes it that each of them is Created.
	NetworkStatuses map[string]string `json:"network_statuses,omitempty"`

	// PhysicalParents has the parent of each network of PhysicalNetworks on
	// each member, by the name of the network and then by the name of the
	// member. The parent is the device of the member that the network uses.
	// It is "" when Incus has no parent for the network on the member, which
	// is the case when the network is Pending and nobody defined it there. A
	// member whose parent couldn't be read is in ParentsUnread and not here.
	//
	// An earlier version of Virga didn't read the parents, so a model from
	// that version has none, also when PhysicalNetworks has networks.
	PhysicalParents map[string]map[string]string `json:"physical_parents,omitempty"`

	// ParentsUnread says why the parent of a network couldn't be read on a
	// member, by the name of the network and then by the name of the member.
	// It has no entry for a parent that was read.
	//
	// An earlier version of Virga didn't read the parents, so a model from
	// that version has no reason here, although it has no parents either.
	ParentsUnread map[string]map[string]string `json:"parents_unread,omitempty"`

	// NetworksUnread says why the managed networks couldn't be listed. It
	// is "" when they were. Otherwise PhysicalNetworks, NetworkStatuses,
	// PhysicalParents and ParentsUnread are empty, and the FixedBy of an
	// instance can lack a network device on a bridge that Incus doesn't
	// manage.
	NetworksUnread string `json:"networks_unread,omitempty"`

	// Certificates are the certificates that the cluster trusts, sorted by
	// name and then by fingerprint.
	Certificates []Certificate `json:"certificates"`

	// Kept is the document that the module keeps about the cluster. It is
	// nil when the module keeps none.
	Kept *Kept `json:"kept,omitempty"`
}

// Kept is the document that the cluster module keeps about a cluster. A kept
// document is JSON that a module saves in a step of an operation and gets back
// in each later observation.
//
// A power-off saves the document before it stops the apps, and a power-on reads
// it to know which apps to start. The power-on removes the document when no app
// is left to start.
type Kept struct {
	// Stopped lists the apps that a power-on starts. A power-off lists each
	// app that runs, and it keeps the entries of an earlier list whose apps
	// nobody started since. A power-on leaves the entry of each app that it
	// didn't get to run.
	Stopped []StoppedApp `json:"stopped"`

	// Infrastructure lists the instances that the modules named as
	// infrastructure when the power-off made the document. The power-on
	// waits until each of them runs, and it starts none of them as an app.
	Infrastructure []KeptInstance `json:"infrastructure,omitempty"`

	// ByPowerOff is true in a document that a power-off saved. It is false
	// in the document in which the last step of a power-on leaves the apps
	// that didn't start.
	ByPowerOff bool `json:"by_poweroff,omitempty"`
}

// KeptInstance names one instance in a document that a module keeps.
type KeptInstance struct {
	// Project is the project of the instance.
	Project string `json:"project"`

	// Name is the name of the instance.
	Name string `json:"name"`
}

// StoppedApp is one app on the list of [Kept] that a power-on starts.
//
// The entry stands for the app as long as the app is stopped and wasn't started
// since the entry was made. Virga finds that out from LastUsed.
type StoppedApp struct {
	// Project is the project of the app.
	Project string `json:"project"`

	// Name is the name of the app.
	Name string `json:"name"`

	// LastUsed is the last_used_at that the app had when the entry was
	// made. Incus sets last_used_at when it starts an instance. If the app
	// has another value now, someone started it since, and a power-on
	// leaves it alone. If LastUsed is the zero time, the entry stands for
	// the app whenever it is stopped.
	//
	// When a start of a power-on fails after Incus set last_used_at, the
	// power-on saves the entry with the new value, so that the next
	// power-on tries the app again.
	LastUsed time.Time `json:"last_used"`

	// AutostartPriority is the boot.autostart.priority that the app had
	// when the entry was made. A power-on uses it to order the start of an
	// app that it can't read yet.
	AutostartPriority string `json:"autostart_priority,omitempty"`
}

// Node is what one node answered at its own address.
type Node struct {
	// Answers is true when something accepts a TCP connection at the
	// address of the node.
	Answers bool `json:"answers"`

	// Clustered is true when the Incus of the node itself says that it is
	// part of a cluster.
	Clustered bool `json:"clustered"`

	// Unread says why the node couldn't be read: why the connection failed,
	// or why its Incus didn't answer. It is "" when the node was read, and
	// then Clustered is a fact.
	Unread string `json:"unread,omitempty"`

	// Unresolved is the host name in the address of the node when the
	// lookup of that name failed. Nothing was asked at the address then, so
	// the node can be on or off. It is "" otherwise.
	Unresolved string `json:"unresolved,omitempty"`
}

// OwnPool is one storage pool in the own Incus of a node that is no member of a
// cluster.
type OwnPool struct {
	// Name is the name of the pool.
	Name string `json:"name"`

	// Driver is the name of the driver of the pool, such as "zfs".
	Driver string `json:"driver"`

	// Source is the source that the config of the pool has, such as
	// "data/incus". It is "" when Virga can't read a source there.
	Source string `json:"source,omitempty"`

	// UsedBy has the URL of each thing that uses the pool, as Incus gives it,
	// such as "/1.0/instances/web". It is empty when Incus knows of nothing
	// that uses the pool. The storage under the pool can still hold data that
	// Incus doesn't know of.
	UsedBy []string `json:"used_by,omitempty"`
}

// Instance is one instance of the cluster, of any project. It has the
// configuration keys and the devices that decide how the instance evacuates,
// stops and starts. Each key has the value that applies to the instance, from
// its own configuration or from a profile, and "" when the key isn't set.
//
// While Incus can't reach the member that an instance is on, it lists the
// instance with the status Error and without its configuration and its devices.
// Status is "Error" then and the fields after it are empty, but Pools still has
// the pools that the instance's own volumes are on.
type Instance struct {
	// Project is the project of the instance.
	Project string `json:"project"`

	// Name is the name of the instance.
	Name string `json:"name"`

	// Type is "container" or "virtual-machine".
	Type string `json:"type"`

	// Member is the name of the member that the instance is on.
	Member string `json:"member"`

	// Status is the status that Incus gives the instance, such as
	// "Running", "Stopped" or "Error". IsRunning judges it.
	Status string `json:"status"`

	// Evacuate is the value of cluster.evacuate.
	Evacuate string `json:"evacuate"`

	// StopPriority is the value of boot.stop.priority.
	StopPriority string `json:"stop_priority"`

	// AutostartPriority is the value of boot.autostart.priority.
	AutostartPriority string `json:"autostart_priority"`

	// Autostart is the value of boot.autostart.
	Autostart string `json:"autostart,omitempty"`

	// HostShutdownTimeout is the value of boot.host_shutdown_timeout, in
	// seconds.
	HostShutdownTimeout string `json:"host_shutdown_timeout"`

	// ConfigUnread is true if Incus gave no config for the instance. Incus
	// gives none for an instance that it couldn't render, such as on a member
	// that Incus can't reach. A broken instance on a member that answers is
	// another cause, so this doesn't say that the member is down.
	//
	// Then Evacuate, StopPriority, AutostartPriority, Autostart and
	// HostShutdownTimeout are empty because they weren't read, and an empty
	// value isn't the default.
	//
	// The status "Error" doesn't tell this. Incus gives such an instance its
	// name, project, type, location and the status "Error" only, but an
	// instance that it did read can have that status too. An instance that
	// Incus read always has "volatile" keys in its config.
	ConfigUnread bool `json:"config_unread,omitempty"`

	// LastUsed is the last_used_at of the instance, which Incus sets when
	// it starts the instance.
	LastUsed time.Time `json:"last_used"`

	// Pools are the names of the storage pools that the instance has data
	// on, sorted: the pools of its disk devices and the pools that its own
	// volumes are on.
	Pools []string `json:"pools"`

	// FixedBy are the names of the devices that Incus can't move to another
	// member, sorted. With such a device, the instance stays on its member
	// and stops when the member evacuates and cluster.evacuate is "auto" or
	// not set.
	FixedBy []string `json:"fixed_by"`

	// Networks are the names of the managed networks that the network
	// devices of the instance name, sorted.
	Networks []string `json:"networks,omitempty"`
}

// Pool is what Incus has for one storage pool on one member.
type Pool struct {
	// Status is the status that Incus gives the pool on the member. It is
	// "Pending" when the pool is defined on the member and not created
	// there, and "Created" when it is created there. It is "Unavailable"
	// when the Incus of the member can't mount the pool. It is "Unknown" on
	// a member on which nobody defined the pool, such as a node that joined
	// while the pool was Pending for the cluster.
	Status string `json:"status"`

	// Source is the source that the pool's config has on the member, such
	// as "local/data". It is "" when the pool wasn't read. It is also ""
	// when the pool was read and its config has no source on the member.
	Source string `json:"source,omitempty"`

	// Unread says why the pool couldn't be read on the member. It is ""
	// when the pool was read.
	Unread string `json:"unread,omitempty"`
}

// Driver is the driver of one storage pool.
type Driver struct {
	// Name is the name of the driver, such as "zfs" or "linstor".
	Name string `json:"name"`

	// Remote is true when the volumes of the pool aren't kept on one
	// member, so an instance can move without a copy of its data. It is
	// true for linstor, and for each driver that Incus lists as remote in
	// its storage_supported_drivers. A pool that isn't remote is a local
	// pool.
	Remote bool `json:"remote"`

	// Listed is true when Incus has the driver in its
	// storage_supported_drivers. If it is false, Incus didn't say whether the
	// driver is remote. A driver other than linstor then has Remote false,
	// although its pool can be on shared storage.
	//
	// An earlier version of Virga didn't record this, so in a model from that
	// version Listed is false for every driver.
	Listed bool `json:"listed,omitempty"`
}

// Volume is one custom volume on a local pool, which is a storage pool whose
// driver isn't remote.
type Volume struct {
	// Pool is the name of the storage pool.
	Pool string `json:"pool"`

	// Project is the project of the volume.
	Project string `json:"project"`

	// Name is the name of the volume.
	Name string `json:"name"`

	// Member is the name of the member that the volume is on.
	Member string `json:"member"`
}

// Certificate is one certificate that the cluster trusts. The part has no
// certificate itself, only what names it.
type Certificate struct {
	// Name is the name that the certificate has in Incus. The server
	// certificate of a member has the name of the member.
	Name string `json:"name"`

	// Type is "client", "server" or "metrics".
	Type string `json:"type"`

	// Fingerprint is the fingerprint that Incus lists for the certificate.
	Fingerprint string `json:"fingerprint"`
}

// From returns the part of the cluster module in the model c.
//
// From panics when c has no such part. A model has the part when [Module] is
// among the loaded modules, and in [module.Observer.Observe] of your module
// when its Reads names "cluster". Call HasPart of [model.Cluster] first where a
// model can lack the part, as in [module.Diagnoser.Diagnose].
func From(c *model.Cluster) *State {
	part := c.Part(moduleName)

	s, ok := part.(*State)
	if !ok {
		panic(fmt.Sprintf("cluster: the model's part of module %s is a %T", moduleName, part))
	}

	return s
}
