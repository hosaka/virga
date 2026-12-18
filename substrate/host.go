// Package substrate is the only code that talks to the host's Incus: projects, machines, volumes, snapshots, the bridge.
package substrate

import (
	"errors"
	"fmt"
	"net/http"
	"net/netip"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"
	"github.com/lxc/incus/v7/shared/cliconfig"
)

const (
	// Remote names the Incus server Virga builds on, and no other.
	Remote = "virga"

	// OwnedKey marks what Virga made and may change or delete.
	OwnedKey = "user.virga.owned"

	// DefaultPool is the pool Virga creates when none is given.
	DefaultPool = "virga"

	defaultPoolSize = "200GiB"
)

// ErrNoRemote means the Incus client has no remote named virga.
var ErrNoRemote = errors.New("the Incus client has no remote named virga, the only server Virga builds virtual clusters on. Add it once with:\n\n    incus remote add virga unix://")

// Host is the Incus server behind the virga remote.
type Host struct {
	server incus.InstanceServer
}

// Connect reaches the virga remote of the Incus client's configuration, INCUS_CONF or the client's default.
func Connect() (*Host, error) {
	return connect("")
}

func connect(configPath string) (*Host, error) {
	conf, err := cliconfig.LoadConfig(configPath)
	if err != nil {
		return nil, err
	}

	_, ok := conf.Remotes[Remote]
	if !ok {
		return nil, ErrNoRemote
	}

	server, err := conf.GetInstanceServer(Remote)
	if err != nil {
		return nil, fmt.Errorf("the %s remote: %w", Remote, err)
	}

	return &Host{server: server.UseProject(api.ProjectDefaultName)}, nil
}

// EnsurePool checks the given pool, or with none given uses Virga's own pool and creates it when missing.
func (h *Host) EnsurePool(given string) (string, bool, error) {
	name := given
	if name == "" {
		name = DefaultPool
	}

	created := false

	pool, _, err := h.server.GetStoragePool(name)
	if err != nil {
		if given != "" || !api.StatusErrorCheck(err, http.StatusNotFound) {
			return "", false, fmt.Errorf("storage pool %s: %w", name, err)
		}

		pool, err = h.createPool(name)
		if err != nil {
			return "", false, err
		}

		created = true
	}

	switch pool.Driver {
	case "btrfs":
		return name, created, nil
	case "dir":
		return "", false, fmt.Errorf("storage pool %s uses the dir driver, which copies every disk at each snapshot and restore. Give Virga a btrfs pool", name)
	default:
		return "", false, fmt.Errorf("storage pool %s uses the %s driver, which Virga hasn't proven yet. Give Virga a btrfs pool", name, pool.Driver)
	}
}

func (h *Host) createPool(name string) (*api.StoragePool, error) {
	err := h.server.CreateStoragePool(api.StoragePoolsPost{
		Name:   name,
		Driver: "btrfs",
		StoragePoolPut: api.StoragePoolPut{
			Config:      map[string]string{"size": defaultPoolSize, OwnedKey: "true"},
			Description: "Virga's virtual clusters",
		},
	})
	if err != nil {
		return nil, fmt.Errorf("creating storage pool %s: %w", name, err)
	}

	pool, _, err := h.server.GetStoragePool(name)
	if err != nil {
		return nil, fmt.Errorf("storage pool %s: %w", name, err)
	}

	return pool, nil
}

// FreeSubnet is the first 10.171.N.0/24 that no network on the host overlaps.
func (h *Host) FreeSubnet() (netip.Prefix, error) {
	names, err := h.server.GetNetworkNames()
	if err != nil {
		return netip.Prefix{}, err
	}

	var used []netip.Prefix

	for _, name := range names {
		state, err := h.server.GetNetworkState(name)
		if err != nil {
			return netip.Prefix{}, fmt.Errorf("network %s: %w", name, err)
		}

		for _, a := range state.Addresses {
			p, err := netip.ParsePrefix(a.Address + "/" + a.Netmask)
			if err == nil {
				used = append(used, p)
			}
		}
	}

	for n := range 256 {
		candidate := netip.PrefixFrom(netip.AddrFrom4([4]byte{10, 171, byte(n), 0}), 24)
		if !overlapsAny(candidate, used) {
			return candidate, nil
		}
	}

	return netip.Prefix{}, errors.New("every subnet in 10.171.0.0/16 is in use on the host")
}

func overlapsAny(p netip.Prefix, used []netip.Prefix) bool {
	for _, u := range used {
		if p.Overlaps(u) {
			return true
		}
	}

	return false
}
