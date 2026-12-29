// Package substrate is the only code that talks to the host's Incus: projects, machines, volumes, snapshots, the bridge.
package substrate

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"time"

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

	poolWait = time.Minute

	// addressInUse is in Incus's error when dnsmasq can't listen on the bridge's address.
	addressInUse = "Address already in use"

	// claimWaits is how many times a claim waits for an address to come free.
	claimWaits = 10
)

// poolPoll is how often a pool that isn't Created yet is read again.
var poolPoll = time.Second

// claimPoll is how long a claim waits for an address to come free before it tries again.
var claimPoll = 500 * time.Millisecond

// ErrNoRemote means the Incus client has no remote named virga.
var ErrNoRemote = errors.New("the Incus client has no remote named virga, the only server Virga builds virtual clusters on. Add it once with:\n\n    incus remote add virga unix://")

// Host is the Incus server behind the virga remote.
type Host struct {
	server incus.InstanceServer
	note   func(lines ...string) // nil notes nothing
}

// Trace is where a host reports what it does: its requests, its agent commands and its console reads.
type Trace struct {
	Wrap func(http.RoundTripper) http.RoundTripper
	Note func(lines ...string)
}

// SetTrace sends every request the host, its projects and their machines send from now on through t.Wrap, and what they run and read to t.Note.
func (h *Host) SetTrace(t Trace) error {
	client, err := h.server.GetHTTPClient()
	if err != nil {
		return fmt.Errorf("the %s remote: %w", Remote, err)
	}

	// The Incus client dials websockets, as exec's, with the *http.Transport under any wrapping.
	var base *http.Transport

	switch transport := client.Transport.(type) {
	case *http.Transport:
		base = transport
	case incus.HTTPTransporter:
		base = transport.Transport()
	default:
		return fmt.Errorf("the %s remote's client has the transport %T", Remote, client.Transport)
	}

	if t.Wrap != nil {
		client.Transport = traced{RoundTripper: t.Wrap(client.Transport), transport: base}
	}

	h.note = t.Note

	return nil
}

// traced is a wrapped transport in the shape the Incus client takes it.
type traced struct {
	http.RoundTripper
	transport *http.Transport
}

// Transport is the transport under the wrapping.
func (t traced) Transport() *http.Transport {
	return t.transport
}

// noted reports lines to the trace's Note, when there is one.
func (h *Host) noted(lines ...string) {
	if h.note != nil {
		h.note(lines...)
	}
}

// within is the host with every request it, its projects and their machines send ended by ctx.
func (h *Host) within(ctx context.Context) *Host {
	limited := *h

	// The interface has no WithContext, the one client behind it does.
	protocol, ok := h.server.(*incus.ProtocolIncus)
	if ok {
		limited.server = protocol.WithContext(ctx)
	}

	return &limited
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

// PoolName is the pool an environment gets: the given one, or with none given Virga's own.
func PoolName(given string) string {
	return cmp.Or(given, DefaultPool)
}

// EnsurePool checks the given pool, or with none given uses Virga's own pool, creating it when missing and waiting until it is Created.
func (h *Host) EnsurePool(given string) (string, bool, error) {
	name := PoolName(given)

	created := false

	pool, _, err := h.server.GetStoragePool(name)

	switch {
	case given == "" && api.StatusErrorCheck(err, http.StatusNotFound):
		pool, created, err = h.createPool(name)
		if err != nil {
			return "", false, err
		}

	case err != nil:
		return "", false, fmt.Errorf("storage pool %s: %w", name, err)
	}

	if given == "" {
		pool, err = h.awaitPool(pool)
		if err != nil {
			return "", false, err
		}
	}

	switch pool.Driver {
	case "btrfs":
		return name, created, nil
	case "dir":
		return "", false, fmt.Errorf("storage pool %s uses the dir driver, which copies every disk at each snapshot and restore. Give Virga a btrfs pool", name)
	default:
		return "", false, fmt.Errorf("storage pool %s uses the %s driver, which isn't tested with Virga yet. Give Virga a btrfs pool", name, pool.Driver)
	}
}

// createPool creates the pool, or takes the one another create made first, and says whether it was this call that created it.
func (h *Host) createPool(name string) (*api.StoragePool, bool, error) {
	createErr := h.server.CreateStoragePool(api.StoragePoolsPost{
		Name:   name,
		Driver: "btrfs",
		StoragePoolPut: api.StoragePoolPut{
			Config:      map[string]string{"size": defaultPoolSize, OwnedKey: "true"},
			Description: "Virga's virtual clusters",
		},
	})

	pool, _, err := h.server.GetStoragePool(name)

	switch {
	case createErr != nil && err != nil:
		return nil, false, fmt.Errorf("creating storage pool %s: %w", name, createErr)
	case err != nil:
		return nil, false, fmt.Errorf("storage pool %s: %w", name, err)
	}

	return pool, createErr == nil, nil
}

// awaitPool reads the pool again until it is Created.
func (h *Host) awaitPool(pool *api.StoragePool) (*api.StoragePool, error) {
	name := pool.Name
	deadline := time.Now().Add(poolWait)

	for pool.Status != api.StoragePoolStatusCreated {
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("storage pool %s is still %s after %s", name, pool.Status, poolWait)
		}

		time.Sleep(poolPoll)

		var err error

		pool, _, err = h.server.GetStoragePool(name)
		if err != nil {
			return nil, fmt.Errorf("storage pool %s: %w", name, err)
		}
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
		if api.StatusErrorCheck(err, http.StatusNotFound) {
			continue
		}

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

// ClaimSubnet calls create with a free subnet, and again with the next one when a network took the first meanwhile. It waits for a subnet whose address a deleted network's dnsmasq still has.
func (h *Host) ClaimSubnet(create func(subnet netip.Prefix) error) error {
	subnet, err := h.FreeSubnet()
	if err != nil {
		return err
	}

	for waits := 0; ; {
		err = create(subnet)
		if err == nil {
			return nil
		}

		next, freeErr := h.FreeSubnet()
		if freeErr != nil {
			return errors.Join(err, freeErr)
		}

		if next == subnet {
			if waits == claimWaits || !strings.Contains(err.Error(), addressInUse) {
				return err
			}

			waits++

			time.Sleep(claimPoll)
		}

		subnet = next
	}
}

func overlapsAny(p netip.Prefix, used []netip.Prefix) bool {
	for _, u := range used {
		if p.Overlaps(u) {
			return true
		}
	}

	return false
}
