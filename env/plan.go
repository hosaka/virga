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

// Settings are the host settings an environment is created with.
type Settings struct {
	// Pool is the storage pool, "" until Create resolves it.
	Pool string `json:"pool"`

	// SecureBoot is the machines' security.secureboot.
	SecureBoot bool `json:"secureboot"`
}

// SettingsFromEnv reads VIRGA_POOL and VIRGA_SECUREBOOT, the settings of a test run.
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

// SecureBootGiven is whether VIRGA_SECUREBOOT says a test run's Secure Boot setting, which is found from the host's firmware otherwise.
func SecureBootGiven() bool {
	return os.Getenv("VIRGA_SECUREBOOT") != ""
}

// CheckName refuses the names local and images, remotes that every client configuration Virga writes has beside the environment's.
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

// CheckTopology validates a topology for a virtual cluster.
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

// ProjectName is the environment's Incus project.
func ProjectName(env string) string {
	return "virga-" + env
}

// BridgeName is the environment's bridge, short enough for an interface name.
func BridgeName(env string) string {
	sum := sha256.Sum256([]byte(env))

	return "vg-" + hex.EncodeToString(sum[:])[:8]
}

// Gateway is the bridge's address.
func (e *Env) Gateway() netip.Addr {
	return e.host(1)
}

// NodeAddress is the node's address with its /24, from .11 in topology order.
func (e *Env) NodeAddress(node string) netip.Prefix {
	for i, n := range e.Topology.Nodes {
		if n.Name == node {
			return netip.PrefixFrom(e.host(byte(firstNodeHost+i)), e.Subnet.Bits())
		}
	}

	return netip.Prefix{}
}

// MAC is the node's pinned MAC address.
func (e *Env) MAC(node string) string {
	sum := sha256.Sum256([]byte(e.ID + "/" + node))

	return fmt.Sprintf("02:76:67:%02x:%02x:%02x", sum[0], sum[1], sum[2])
}

func (e *Env) host(last byte) netip.Addr {
	b := e.Subnet.Masked().Addr().As4()
	b[3] = last

	return netip.AddrFrom4(b)
}
