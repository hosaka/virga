package incusos

import (
	"fmt"
	"time"

	"hosaka.cc/virga/model"
)

// moduleName is the key of the module's part in the model.
const moduleName = "incusos"

// State is the module's part: each node's IncusOS, by node name, and what the module kept.
type State struct {
	Virtual bool            `json:"virtual"` // the nodes are an environment's machines
	Client  string          `json:"client"`  // fingerprint of the certificate the observation used
	Nodes   map[string]Node `json:"nodes"`
	Offers  []Offer         `json:"offers"` // what each images provider offers, by server URL, then channel. Only an update's Observe sets them
	Kept    Kept            `json:"kept"`
}

// Offer is the newest release an images provider has on a channel.
type Offer struct {
	ServerURL string `json:"server_url"`
	Channel   string `json:"channel"`
	Release   string `json:"release"`          // "" when no release carries the channel
	Unread    string `json:"unread,omitempty"` // why the index couldn't be read

	Satellite       string `json:"satellite,omitempty"`        // the version of LINSTOR's satellite in the release, "" when no member that follows the channel has one
	SatelliteUnread string `json:"satellite_unread,omitempty"` // why that couldn't be read
}

// Kept is what the module keeps: the pools Virga created, by node and drive.
type Kept struct {
	Pools []KeptPool `json:"pools"`
}

// KeptPool is a pool Virga created on a node's drive.
type KeptPool struct {
	Node  string `json:"node"`
	Drive string `json:"drive"` // the topology's name
	Pool  string `json:"pool"`
}

// Node is what one node's IncusOS API says, or why it couldn't be read.
type Node struct {
	Unread       string                 `json:"unread,omitempty"` // why the node couldn't be read
	Route        Route                  `json:"route,omitempty"`
	Release      string                 `json:"release"`
	NextRelease  string                 `json:"next_release"`
	Ready        bool                   `json:"ready"`
	Uptime       int64                  `json:"uptime"`            // seconds
	Booted       time.Time              `json:"booted"`            // when it booted at the latest: the answer's time less its uptime, to the second, UTC
	BootSpread   int64                  `json:"boot_spread"`       // seconds it may have booted earlier: the read's round trip, up to the second, and the second its uptime is truncated to
	BootID       string                 `json:"boot_id,omitempty"` // the kernel's id of its boot, "" when its journal couldn't be read
	Update       Updates                `json:"update"`
	Provider     Provider               `json:"provider"`
	Applications map[string]Application `json:"applications"`
	Drives       []Drive                `json:"drives"`
	Pools        []Pool                 `json:"pools"`
	Security     Security               `json:"security"`
	Fallback     Fallback               `json:"fallback"`
}

// Updates is the node's update policy and the state of its last check.
type Updates struct {
	AutoReboot     bool      `json:"auto_reboot"` // IncusOS reboots by itself once it has staged an update
	Channel        string    `json:"channel"`
	CheckFrequency string    `json:"check_frequency"`
	Status         string    `json:"status"`
	LastCheck      time.Time `json:"last_check"`
	NeedsReboot    bool      `json:"needs_reboot"`
	InProgress     *bool     `json:"in_progress,omitempty"` // a check is running, nil on a node that doesn't report it
	OSStatus       string    `json:"os_status,omitempty"`
}

// Provider is where the node gets its updates, its config without secrets.
type Provider struct {
	Name   string            `json:"name"`
	Config map[string]string `json:"config"`
}

// Application is an installed application's version, or why it couldn't be read.
type Application struct {
	Unread          string `json:"unread,omitempty"` // why GET /1.0/applications/<name> failed
	Version         string `json:"version"`
	FriendlyVersion string `json:"friendly_version"`
	Pinned          bool   `json:"pinned"`
}

// Drive is one of the node's drives.
type Drive struct {
	ID         string `json:"id"`
	Boot       bool   `json:"boot"`
	MemberPool string `json:"member_pool"`
}

// Pool is one of the node's local storage pools.
type Pool struct {
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	Drives  []string `json:"drives"`
	Volumes []string `json:"volumes"`
}

// Security is the node's security state, without its recovery keys.
type Security struct {
	SecureBoot bool   `json:"secure_boot"`
	TPM        string `json:"tpm"`
	Trusted    bool   `json:"trusted"`
	Status     string `json:"status"`
}

// Fallback is the node's fallback listener.
type Fallback struct {
	Active     bool     `json:"active"`
	Address    string   `json:"address"`
	Persistent bool     `json:"persistent"`
	Trusted    []string `json:"trusted"` // fingerprints
}

// From is the module's part of c, and panics when c has none.
func From(c *model.Cluster) *State {
	part := c.Part(moduleName)

	s, ok := part.(*State)
	if !ok {
		panic(fmt.Sprintf("incusos: the model's part of module %s is a %T", moduleName, part))
	}

	return s
}
