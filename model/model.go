// Package model has the model, which is the state of one cluster as Virga read
// it at one moment, and the checks that judge a model.
//
// A [Cluster] is one model. It has a core, which Virga reads itself: the nodes,
// the server and the members. A node is a machine, and a member is a node that
// Incus counts in the cluster. Beside the core, the model has one part for each
// loaded module that observes the cluster, which that module reads and owns.
//
// A module author meets the model in three places:
//
//   - The Observe of a module gets the model so far and returns the module's
//     part.
//   - A [Check] judges a model. A module lists its checks as [NamedCheck]
//     values, and virga status runs them.
//   - The plan function of an operation gets the model and decides from it what
//     the operation does.
//
// # Saved models
//
// A model encodes to JSON, and [Decode] and [Load] read it back. The command
// virga model record saves the model of a cluster to a file. A test loads such
// a file and judges checks and plans on it without a cluster.
//
// # Failures of a check
//
// A check returns a plain error for a state that can still change.
// [WontRecover] marks a failure that waiting can't fix, and [Unjudged] marks
// the failure of a gate that waits on another gate.
//
// Start with [Cluster] and [Check].
package model

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"hosaka.cc/virga/topology"
)

// CoreName is the key of the core in a saved model. A module can't have this
// name.
const CoreName = "core"

// The reasons that a model has no list of the members. [Cluster.MemberNames]
// returns an error that wraps one of them.
var (
	// ErrNoCluster means that no cluster is formed: no server answered as a
	// member of one.
	ErrNoCluster = errors.New("no cluster is formed")

	// ErrMembersUnread means that a cluster is formed, but its list of the
	// members wasn't read. Nothing is known about its members then.
	ErrMembersUnread = errors.New("the cluster didn't list its members")
)

// MemberStatus is the status of a member as Incus reports it. A status that
// Incus adds later is kept as Incus writes it.
type MemberStatus string

// The statuses that Incus reports for a member.
const (
	// Online is the status of a member that is in service.
	Online MemberStatus = "Online"

	// Offline is the status of a member that Incus got no heartbeat from in
	// time.
	Offline MemberStatus = "Offline"

	// Evacuating is the status of a member while incus cluster evacuate
	// moves or stops its instances.
	Evacuating MemberStatus = "Evacuating"

	// Evacuated is the status of a member after its evacuation, until
	// someone restores it.
	Evacuated MemberStatus = "Evacuated"

	// Restoring is the status of a member while incus cluster restore
	// brings its instances back.
	Restoring MemberStatus = "Restoring"

	// Blocked is the status of a member that runs an older version of Incus
	// than the others, so the cluster waits for its update.
	Blocked MemberStatus = "Blocked"
)

// Cluster is the model: the state of one cluster as Virga read it at one
// moment. The exported fields are the core, which Virga reads itself. The part
// of each loaded module that observes the cluster is behind [Cluster.Part].
//
// A model is for reading. The Observe of a module returns its part, and Virga
// puts it into the model.
type Cluster struct {
	// Topology is the description of the cluster as the setup gave it. It
	// is nil when Virga reads a real cluster without a topology.
	Topology *topology.Topology `json:"topology,omitempty"`

	// Nodes has every node of the topology and every member of the cluster,
	// by name.
	Nodes map[string]Node `json:"nodes"`

	// Server is what the cluster answers on GET /1.0. It is nil while no
	// cluster is formed, and while a formed cluster doesn't list its
	// members.
	Server *Server `json:"server,omitempty"`

	// MembersUnread says why a cluster that answered gave no list of its
	// members, for example because it has no quorum. Server is nil then. It
	// is "" when the list was read, and when no cluster answered.
	MembersUnread string `json:"members_unread,omitempty"`

	// Members has what the cluster answers on GET /1.0/cluster/members, by
	// the name of the member. It is empty too when the list wasn't read, so
	// a check gets the names from MemberNames, which tells the two cases
	// apart.
	Members map[string]Member `json:"members"`

	parts map[string]any
}

// Node is one machine of the cluster, whether Incus counts it as a member or
// not.
type Node struct {
	// Address is the host and port of the node's Incus API.
	Address string `json:"address"`

	// OwnCertificate is the certificate, as PEM, that the node must present
	// in place of the cluster's certificate. Only a node that is not a
	// member of a formed real cluster has one. Nothing verified it: it is
	// the certificate that the node presented when Virga first read it.
	OwnCertificate string `json:"own_certificate,omitempty"`
}

// Server is what the cluster says about itself on GET /1.0.
type Server struct {
	// Version is the version of Incus on the server that answered.
	Version string `json:"version"`

	// Config has the configuration keys of the server that hold for the
	// whole cluster, without the keys that hold a secret.
	Config map[string]string `json:"config"`

	// Address is the host and port of the server that answered.
	Address string `json:"address"`

	// Fingerprint is the fingerprint of the cluster's certificate.
	Fingerprint string `json:"fingerprint"`
}

// Member is a node that Incus counts in the cluster, with what Incus lists for
// it.
type Member struct {
	// Address is the host and port that the cluster lists for the member.
	Address string `json:"address"`

	// Roles are the roles of the member in the cluster, such as
	// "database-leader".
	Roles []string `json:"roles"`

	// Status is the status of the member, such as Online.
	Status MemberStatus `json:"status"`

	// Message is what Incus says beside the status.
	Message string `json:"message"`

	// Architecture is the architecture of the member, such as "x86_64".
	Architecture string `json:"architecture"`

	// FailureDomain is the failure domain that the member is in.
	FailureDomain string `json:"failure_domain"`

	// Groups are the cluster groups that the member is in.
	Groups []string `json:"groups"`
}

// New returns an empty model: no nodes, no members, no server and no parts. A
// test fills one to judge a check on it.
func New() *Cluster {
	return &Cluster{Nodes: map[string]Node{}, Members: map[string]Member{}}
}

// MemberNames returns the names of the members, sorted. A check uses it to go
// through the members, because it tells a cluster without members apart from a
// list that wasn't read.
//
// It returns an error that wraps [ErrNoCluster] when no cluster is formed, and
// one that wraps [ErrMembersUnread] when the list wasn't read. A formed cluster
// has at least one member, so an empty list counts as not read.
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

// SetPart puts part into the model as the part of module, in place of the part
// that the module had. Virga calls it with what the Observe of a module
// returns, and a test calls it to build a model. It panics when module is
// "core".
func (c *Cluster) SetPart(module string, part any) {
	if module == CoreName {
		panic("model: a module can't be named " + CoreName)
	}

	if c.parts == nil {
		c.parts = map[string]any{}
	}

	c.parts[module] = part
}

// Part returns the part of module, as the value that the module's Observe or
// DecodePart returned. The caller asserts its type. Virga's own modules have a
// function From that does both, such as From of [hosaka.cc/virga/cluster].
//
// Part panics when the model has no part of that module. A module can rely on
// the part of a module that its Reads names, when that module observes the
// cluster. Other code asks [Cluster.HasPart] first.
func (c *Cluster) Part(module string) any {
	part, ok := c.parts[module]
	if !ok {
		panic("model: the model has no part of module " + module)
	}

	return part
}

// HasPart reports whether the model has a part of module. A model has none when
// the module isn't loaded, when the module observes nothing, and when the model
// was made before any module observed.
func (c *Cluster) HasPart(module string) bool {
	_, ok := c.parts[module]

	return ok
}

// Modules returns the names of the modules that the model has a part of,
// sorted.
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

// Secret reports whether the Incus configuration key holds a secret, so that
// its value must stay out of a model and out of what Virga prints. It is true
// for the server keys that Incus itself hides, and for a key whose last word is
// key, password, secret or token. A period, an underscore or a hyphen ends a
// word.
func Secret(key string) bool {
	if hiddenKeys[key] || (strings.HasPrefix(key, "logging.") && strings.HasSuffix(key, ".target.password")) {
		return true
	}

	last := key[strings.LastIndexAny(key, "._-")+1:]

	return slices.Contains(secretWords, strings.ToLower(last))
}
