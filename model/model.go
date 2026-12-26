// Package model is the typed state of one cluster at one moment, and the checks that judge it.
package model

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"hosaka.cc/virga/topology"
)

// CoreName is the document's key for the core, so no module may take it.
const CoreName = "core"

var (
	// ErrNoCluster means that no cluster is formed.
	ErrNoCluster = errors.New("no cluster is formed")

	// ErrMembersUnread means that a formed cluster's member list wasn't read, so nothing is known of its members.
	ErrMembersUnread = errors.New("the cluster gives no list of its members")
)

// MemberStatus is a member's status as Incus reports it, kept as it is when it's none of those below.
type MemberStatus string

// The statuses Incus reports for a member.
const (
	Online     MemberStatus = "Online"
	Offline    MemberStatus = "Offline"
	Evacuating MemberStatus = "Evacuating"
	Evacuated  MemberStatus = "Evacuated"
	Restoring  MemberStatus = "Restoring"
	Blocked    MemberStatus = "Blocked"
)

// Cluster is the model: the core the engine owns and one part per loaded module.
type Cluster struct {
	// Topology is the cluster's description as it was given, nil when a real cluster is read without one.
	Topology *topology.Topology `json:"topology,omitempty"`

	// Nodes holds every node of the topology and every member, by name.
	Nodes map[string]Node `json:"nodes"`

	// Server is what GET /1.0 says, nil until the cluster is formed and while its member list can't be read.
	Server *Server `json:"server,omitempty"`

	// MembersUnread is why a cluster that answered gave no list of its members, as without a quorum. Server is nil then. It is "" when the list was read or no cluster answered.
	MembersUnread string `json:"members_unread,omitempty"`

	// Members holds what GET /1.0/cluster/members says, by name. A check goes through them by MemberNames, since a list that wasn't read is empty here too.
	Members map[string]Member `json:"members"`

	parts map[string]any
}

// Node is a machine of the cluster.
type Node struct {
	Address        string `json:"address"`                   // host:port of its Incus API
	OwnCertificate string `json:"own_certificate,omitempty"` // PEM that a node which is no member of a formed real cluster is held to in place of the cluster's. Nothing has verified it.
}

// Server is the server's version, its cluster-wide config keys and where it answered.
type Server struct {
	Version     string            `json:"version"`
	Config      map[string]string `json:"config"`
	Address     string            `json:"address"`     // host:port of the server that answered
	Fingerprint string            `json:"fingerprint"` // of the cluster's certificate
}

// Member is a node that Incus counts in the cluster.
type Member struct {
	Address       string       `json:"address"`
	Roles         []string     `json:"roles"`
	Status        MemberStatus `json:"status"`
	Message       string       `json:"message"`
	Architecture  string       `json:"architecture"`
	FailureDomain string       `json:"failure_domain"`
	Groups        []string     `json:"groups"`
}

// New returns a model with no nodes, no members, no server and no parts.
func New() *Cluster {
	return &Cluster{Nodes: map[string]Node{}, Members: map[string]Member{}}
}

// MemberNames are the names of c's members in order. It fails when their list wasn't read, as ErrMembersUnread or ErrNoCluster. A formed cluster has a member, so an empty list counts as unread.
func (c *Cluster) MemberNames() ([]string, error) {
	switch {
	case c.MembersUnread != "":
		return nil, fmt.Errorf("%w: %s", ErrMembersUnread, c.MembersUnread)
	case c.Server == nil:
		return nil, ErrNoCluster
	case len(c.Members) == 0:
		return nil, fmt.Errorf("%w: the list is empty", ErrMembersUnread)
	}

	return slices.Sorted(maps.Keys(c.Members)), nil
}

// SetPart sets the part of a module, replacing the one it had.
func (c *Cluster) SetPart(module string, part any) {
	if module == CoreName {
		panic("model: a module can't be named " + CoreName)
	}

	if c.parts == nil {
		c.parts = map[string]any{}
	}

	c.parts[module] = part
}

// Part returns a module's part, and panics naming the module when the model has none.
func (c *Cluster) Part(module string) any {
	part, ok := c.parts[module]
	if !ok {
		panic("model: the model has no part of module " + module)
	}

	return part
}

// HasPart reports whether the model has a part of module.
func (c *Cluster) HasPart(module string) bool {
	_, ok := c.parts[module]

	return ok
}

// Modules names the modules the model has parts of, sorted.
func (c *Cluster) Modules() []string {
	return slices.Sorted(maps.Keys(c.parts))
}

// The server config keys Incus hides, cmd/incusd/daemon_config.go at b2f925d, besides logging.<name>.target.password.
var hiddenKeys = map[string]bool{
	"acme.eab.hmac":                   true,
	"acme.provider.environment":       true,
	"core.proxy_http":                 true,
	"core.proxy_https":                true,
	"instances.tpm.platform_key":      true,
	"loki.auth.password":              true,
	"authorization.openfga.api.token": true,
	"network.ovn.client_key":          true,
	"storage.linstor.client_key":      true,
}

// The words that mark a key as a secret when they end its last dotted segment.
var secretWords = []string{"key", "password", "secret", "token"}

// Secret reports whether a config key holds a secret: one Incus hides, or one whose last dotted segment's last _ or - word is key, password, secret or token.
func Secret(key string) bool {
	if hiddenKeys[key] || (strings.HasPrefix(key, "logging.") && strings.HasSuffix(key, ".target.password")) {
		return true
	}

	last := key[strings.LastIndexAny(key, "._-")+1:]

	return slices.Contains(secretWords, strings.ToLower(last))
}
