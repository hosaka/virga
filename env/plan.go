package env

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strconv"

	"hosaka.cc/virga/topology"
)

const (
	firstNodeHost = 11

	// Nodes stop below the DHCP range, which starts at .129.
	maxNodes = 118
)

// Settings are the settings of an environment that depend on the Incus server:
// the storage pool and Secure Boot.
type Settings struct {
	// Pool is the name of the storage pool for the disks of the machines.
	// If it is "", Create uses Virga's own pool and puts its name here.
	Pool string `json:"pool"`

	// SecureBoot is the security.secureboot of every machine.
	SecureBoot bool `json:"secureboot"`
}

// SettingsFromEnv returns the [Settings] that the environment variables of a
// test run ask for. Pool is the value of VIRGA_POOL. SecureBoot is the value of
// VIRGA_SECUREBOOT, which is true or false in a form that [strconv.ParseBool]
// reads, and false when the variable is unset or empty. Any other value is an
// error.
func SettingsFromEnv() (Settings, error) {
	s := Settings{Pool: os.Getenv("VIRGA_POOL")}

	value := os.Getenv("VIRGA_SECUREBOOT")
	if value == "" {
		return s, nil
	}

	secureBoot, err := strconv.ParseBool(value)
	if err != nil {
		return Settings{}, fmt.Errorf("VIRGA_SECUREBOOT=%q: %w", value, err)
	}

	s.SecureBoot = secureBoot

	return s, nil
}

// SecureBootGiven reports whether VIRGA_SECUREBOOT is set and not empty. If it
// isn't, a test run finds the Secure Boot setting of a new environment from the
// firmware of the Incus server.
func SecureBootGiven() bool {
	return os.Getenv("VIRGA_SECUREBOOT") != ""
}

// CheckName returns an error when name is "local" or "images", and nil for
// every other name. An environment can't have these two names, because its name
// is also the name of its remote in each configuration of the Incus client that
// Virga writes, and such a configuration has the remotes local and images
// already.
func CheckName(name string) error {
	switch name {
	case "local":
		return errors.New("an environment can't be named local, the Incus client keeps that remote name for itself")
	case "images":
		return errors.New("an environment can't be named images, that remote name is the public image server's")
	default:
		return nil
	}
}

// CheckTopology returns an error when t can't be the topology of an
// environment. That is the case when [topology.Topology.Validate] fails, and
// when t has more than 118 nodes.
func CheckTopology(t *topology.Topology) error {
	err := t.Validate()
	if err != nil {
		return err
	}

	if len(t.Nodes) > maxNodes {
		return fmt.Errorf("topology %s has %d nodes, a virtual cluster holds %d at most", t.Name, len(t.Nodes), maxNodes)
	}

	return nil
}

// ProjectName returns the name of the Incus project of the environment env,
// which is "virga-" and the name of the environment.
func ProjectName(env string) string {
	return "virga-" + env
}

// BridgeName returns the name of the bridge of the environment env. It is "vg-"
// and the first 8 hexadecimal digits of the SHA-256 hash of the environment's
// name, so it is short enough for the name of a network interface.
func BridgeName(env string) string {
	sum := sha256.Sum256([]byte(env))

	return "vg-" + hex.EncodeToString(sum[:])[:8]
}

// Gateway returns the address of the bridge, which is the first address of
// Subnet, such as 10.171.0.1. The nodes use it as their gateway.
func (e *Env) Gateway() netip.Addr {
	return e.host(1)
}

// NodeAddress returns the address of node with the prefix length of Subnet,
// such as 10.171.0.11/24. The first node of the topology has the address .11,
// the second .12, and so on. It returns the zero [netip.Prefix] when the
// topology has no node of that name.
func (e *Env) NodeAddress(node string) netip.Prefix {
	for i, n := range e.Topology.Nodes {
		if n.Name == node {
			return netip.PrefixFrom(e.host(byte(firstNodeHost+i)), e.Subnet.Bits())
		}
	}

	return netip.Prefix{}
}

// MAC returns the MAC address of the network interface of node, such as
// "02:76:67:1a:2b:3c". Its last three bytes come from a hash of the ID of the
// environment and the name of the node, so a node keeps its address for as long
// as the environment exists. MAC doesn't make sure that the topology has the
// node.
func (e *Env) MAC(node string) string {
	sum := sha256.Sum256([]byte(e.ID + "/" + node))

	return fmt.Sprintf("02:76:67:%02x:%02x:%02x", sum[0], sum[1], sum[2])
}

func (e *Env) host(last byte) netip.Addr {
	b := e.Subnet.Masked().Addr().As4()
	b[3] = last

	return netip.AddrFrom4(b)
}
