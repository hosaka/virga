package incusos

import (
	"fmt"
	"time"

	"hosaka.cc/virga/model"
)

// moduleName is the key of the module's part in the model.
const moduleName = "incusos"

// State is the part of this module in the model. It has what the IncusOS API of
// each node said in one observation, and the document that the module keeps
// about the cluster.
//
// [From] returns the State of a model. [Module.Observe] builds it, and it
// encodes to JSON with the keys in the tags of the fields.
type State struct {
	// Virtual is true when the nodes are the virtual machines of an
	// environment, which is a virtual cluster that Virga builds for tests.
	Virtual bool `json:"virtual"`

	// ClientFingerprint is the SHA-256 fingerprint of the client
	// certificate that the observation used, in hexadecimal.
	ClientFingerprint string `json:"client_fingerprint"`

	// Nodes has what each node said, by the name of the node. It has every
	// node of the model, and a node that couldn't be read has the reason in
	// its Unread.
	Nodes map[string]Node `json:"nodes"`

	// Offers are the newest releases that the images servers of the nodes
	// offer, sorted by the URL of the server and then by the channel. Only
	// [ObserveOffers] reads them. The operation Update has them in the
	// model that it builds its plan from, and the statuses of incusos and
	// linstor have them in their model. Every other model has none.
	Offers []Offer `json:"offers"`

	// Kept is the document that the module keeps about the cluster. Virga
	// saves it in a step of an operation and gives it back in each later
	// observation.
	Kept Kept `json:"kept"`
}

// Offer is the newest release that one images server has on one channel. An
// images server is a server from which a node with the provider "images" gets
// its updates.
type Offer struct {
	// ServerURL is the URL of the images server.
	ServerURL string `json:"server_url"`

	// Channel is the update channel, such as "stable".
	Channel string `json:"channel"`

	// Release is the newest release on the channel. It is "" when the
	// server has no release on the channel, and when the index of the
	// server couldn't be read.
	Release string `json:"release"`

	// Unread says why the index of the server couldn't be read. It is ""
	// when the index was read.
	Unread string `json:"unread,omitempty"`

	// Satellite is the version of the LINSTOR satellite in Release, without
	// the epoch and the revision of its Debian package. It is "" when no
	// member that follows the channel has the application incus-linstor,
	// and when the version couldn't be read.
	Satellite string `json:"satellite,omitempty"`

	// SatelliteUnread says why the version of the satellite couldn't be
	// read. It is "" when the version was read or wasn't asked for.
	SatelliteUnread string `json:"satellite_unread,omitempty"`
}

// Kept is the document that this module keeps about a cluster. It lists the
// pools that Virga created on the drives of the nodes, so that Virga knows them
// again after a node is reinstalled.
type Kept struct {
	// Pools has one entry for each drive that Virga put into a pool.
	Pools []KeptPool `json:"pools"`
}

// KeptPool says that Virga created a pool on one drive of one node.
type KeptPool struct {
	// Node is the name of the node.
	Node string `json:"node"`

	// Drive is the name of the drive in the topology, which is the
	// description of the cluster.
	Drive string `json:"drive"`

	// Pool is the name of the IncusOS pool.
	Pool string `json:"pool"`
}

// Node is what the IncusOS API of one node said in one observation.
//
// If Unread is not "", the node couldn't be read. Then every other field is
// zero, with three exceptions: Route can name a route that answered a part of
// the read, the Address of Fallback can come from an earlier model of a real
// cluster, and FallbackTried can have ports. So look at Unread before you read
// another field.
type Node struct {
	// Unread says why the node couldn't be read. It is "" when the node was
	// read.
	Unread string `json:"unread,omitempty"`

	// Route is the way on which the IncusOS API of the node answered last.
	// It is "" when no route answered.
	Route Route `json:"route,omitempty"`

	// Release is the release of IncusOS that runs on the node.
	Release string `json:"release"`

	// NextRelease is the release that the node staged. The node downloaded
	// it and starts it at its next boot. It is "" when no release is
	// staged.
	NextRelease string `json:"next_release"`

	// Ready is true when IncusOS reports that the system is ready.
	Ready bool `json:"ready"`

	// Uptime is the uptime that the node reported, in seconds.
	Uptime int64 `json:"uptime"`

	// Booted is the latest moment at which the node can have booted, in UTC
	// and to the second. It is the time of the answer less Uptime.
	Booted time.Time `json:"booted"`

	// BootSpread is how many seconds before Booted the node can have
	// booted. It covers the time that the request took, and the second that
	// IncusOS cuts off the uptime.
	BootSpread int64 `json:"boot_spread"`

	// BootID is the id that the kernel gave to the current boot of the
	// node. It is "" when the journal of the node couldn't be read.
	BootID string `json:"boot_id,omitempty"`

	// Update has the update configuration of the node and the state of its
	// last check for updates.
	Update Updates `json:"update"`

	// Provider says where the node gets its updates.
	Provider Provider `json:"provider"`

	// Applications has the IncusOS applications that the node installed, by
	// name, such as "incus".
	Applications map[string]Application `json:"applications"`

	// Drives are the drives of the node.
	Drives []Drive `json:"drives"`

	// Pools are the local storage pools that IncusOS has on the node.
	Pools []Pool `json:"pools"`

	// Security is the security state that IncusOS reports.
	Security Security `json:"security"`

	// Fallback is the fallback listener of the node, which is the second
	// way into its IncusOS API.
	Fallback Fallback `json:"fallback"`

	// FallbackTried are the ports at which the observation tried the fallback
	// listener of a node that it couldn't read and whose own port isn't
	// known. They are the ports that other nodes report. It is nil for every
	// other node.
	FallbackTried []int `json:"fallback_tried,omitempty"`
}

// Updates is the update configuration of one node and the state of its last
// check for updates. The values are those of GET /1.0/system/update on the
// IncusOS API.
type Updates struct {
	// AutoReboot is true when IncusOS reboots the node by itself after it
	// staged an update.
	AutoReboot bool `json:"auto_reboot"`

	// Channel is the update channel that the node follows, such as
	// "stable".
	Channel string `json:"channel"`

	// CheckFrequency is how often the node checks for updates. IncusOS
	// gives it as a duration such as "6h", or as "never".
	CheckFrequency string `json:"check_frequency"`

	// Status is the status text of the last check for updates.
	Status string `json:"status"`

	// LastCheck is when the node began its last check for updates.
	LastCheck time.Time `json:"last_check"`

	// NeedsReboot is the needs_reboot that IncusOS reports.
	NeedsReboot bool `json:"needs_reboot"`

	// InProgress points to true while a check for updates runs. It is nil
	// when the IncusOS of the node doesn't report this.
	InProgress *bool `json:"in_progress,omitempty"`

	// OSStatus is the os_status that IncusOS reports. It is "" when the
	// IncusOS of the node doesn't report one.
	OSStatus string `json:"os_status,omitempty"`
}

// Provider says where one node gets its updates.
type Provider struct {
	// Name is the name of the provider, such as "images".
	Name string `json:"name"`

	// Config is the configuration of the provider, without the keys that
	// hold a secret.
	Config map[string]string `json:"config"`
}

// Application is one IncusOS application that a node installed.
type Application struct {
	// Unread says why GET /1.0/applications/<name> failed. It is "" when
	// the application was read, and the other fields are zero when it
	// wasn't.
	Unread string `json:"unread,omitempty"`

	// Version is the version of the application.
	Version string `json:"version"`

	// FriendlyVersion is the friendly_version that IncusOS reports for the
	// application.
	FriendlyVersion string `json:"friendly_version"`

	// Pinned is true when the application is set to stay on its version, so
	// that IncusOS downloads no newer one.
	Pinned bool `json:"pinned"`
}

// Drive is one drive of a node, as IncusOS lists it.
type Drive struct {
	// ID is the path of the drive on the node, such as
	// "/dev/disk/by-id/nvme-Samsung_SSD_990".
	ID string `json:"id"`

	// Boot is true when the node boots from the drive.
	Boot bool `json:"boot"`

	// MemberPool is the name of the pool that the drive is in. It is ""
	// when the drive is in no pool.
	MemberPool string `json:"member_pool"`
}

// Pool is one local storage pool that IncusOS has on a node.
type Pool struct {
	// Name is the name of the pool.
	Name string `json:"name"`

	// Type is the type of the pool, such as "zfs-raid0".
	Type string `json:"type"`

	// Drives are the IDs of the drives of the pool.
	Drives []string `json:"drives"`

	// Volumes are the names of the volumes in the pool.
	Volumes []string `json:"volumes"`

	// Quotas has the quota of each volume of the pool in bytes, by the name of
	// the volume. A volume without a quota has no entry.
	Quotas map[string]int64 `json:"quotas,omitempty"`
}

// Security is the security state that IncusOS reports for one node. It has none
// of the recovery keys.
type Security struct {
	// SecureBoot is true when Secure Boot is on.
	SecureBoot bool `json:"secure_boot"`

	// TPM is the status of the TPM, as IncusOS gives it.
	TPM string `json:"tpm"`

	// Trusted is true when IncusOS reports the state of the system as
	// trusted.
	Trusted bool `json:"trusted"`

	// Status is the text that IncusOS gives for the state of the system.
	// When Trusted is false, it lists the reasons with ", " between them.
	Status string `json:"status"`
}

// Fallback is the fallback listener of one node. IncusOS opens this second way
// into its API when Incus fails to start, because the first way goes through
// Incus.
type Fallback struct {
	// Active is true when the listener is open now.
	Active bool `json:"active"`

	// Address is the address that the listener is set to listen on, such as
	// ":8445". It is "" when no address is set, and IncusOS then picks a
	// random port.
	Address string `json:"address"`

	// Persistent is true when IncusOS opens the listener at every boot, and
	// not only when Incus fails to start.
	Persistent bool `json:"persistent"`

	// Trusted are the SHA-256 fingerprints of the client certificates that
	// the listener trusts.
	Trusted []string `json:"trusted"`
}

// From returns the part of this module in the model c.
//
// From panics when c has no such part. Virga observes the modules in the order
// that their Reads give, so a module that calls From must name "incusos" in its
// Reads. Code that can get a model without parts, such as the Diagnose of a
// [module.Diagnoser], must first ask HasPart of [model.Cluster].
func From(c *model.Cluster) *State {
	part := c.Part(moduleName)

	s, ok := part.(*State)
	if !ok {
		panic(fmt.Sprintf("incusos: the model's part of module %s is a %T", moduleName, part))
	}

	return s
}
