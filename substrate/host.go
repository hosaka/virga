// Package substrate makes the machines of an environment. An environment is a
// virtual cluster that Virga builds for tests, on the Incus server that the
// Incus client has as the remote virga. This package talks to that server. It
// makes the Incus project of an environment, the virtual machine of each node
// with its volumes and snapshots, and the bridge of the test network.
//
// # What a module author does with it
//
// A module doesn't import this package, and most of it is for Virga itself. A
// module author meets three of its types, because other packages hand them on:
//
//   - [Machine] is the virtual machine of one node. The Machine method of
//     [hosaka.cc/virga/env.Env] returns it. In a scenario, which is a Go test
//     in your virga/ directory, [Machine.Exec] runs a command on the node,
//     [Machine.Running] says whether the machine runs, and [Machine.ConsoleLog]
//     returns what the node wrote to its console.
//   - [Project] is the Incus project of an environment, and the Project field
//     of hosaka.cc/virga/env.Env has it. [Project.Keys] returns what Virga
//     stores about the environment.
//   - [Host] is the Incus server. [Connect] returns it, and the functions of
//     hosaka.cc/virga/env that create, open, list and delete environments take
//     it.
//
// Start reading at [Machine].
//
// # What Virga calls
//
// Virga calls every other name when it creates, saves, restores and deletes an
// environment. These functions change the server and record nothing about the
// environment. Virga's own code records, for example, which nodes a test
// stopped and which saved state the machines run from.
//
// So a scenario doesn't stop, start, snapshot or restore a machine with this
// package. It calls the methods of [hosaka.cc/virga/harness.Cluster] for that,
// such as Kill and Snapshot, which also record what they did.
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
	// Remote is the name of the remote for environments. A remote is an
	// entry of the Incus client that names a server. Virga builds
	// environments on the server of this remote and on no other.
	Remote = "virga"

	// OwnedKey is the configuration key that Virga sets to "true" on what
	// it makes on the server: its projects, its bridges and its own storage
	// pool. Virga opens and deletes only a project that has it.
	OwnedKey = "user.virga.owned"

	// DefaultPool is the name of the storage pool that Virga uses when the
	// caller names none. Virga creates the pool when the server doesn't
	// have it.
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

// ErrNoRemote is the error that [Connect] returns when the configuration of the
// Incus client has no remote named virga. Its text has the command that adds
// the remote.
var ErrNoRemote = errors.New("the Incus client has no remote named virga, the only server Virga builds virtual clusters on. Add it once with:\n\n    incus remote add virga unix://")

// Host is the Incus server behind the remote virga, on which Virga builds
// environments. [Connect] returns one.
//
// The methods of Host work on what belongs to the whole server: the projects,
// the storage pool and the subnets of the networks. Most of them take no
// context, so the caller can't end them early.
type Host struct {
	server incus.InstanceServer
	note   func(lines ...string) // nil notes nothing
}

// Trace says where a [Host] reports what it does. [Host.SetTrace] takes one.
// Virga uses it to write the requests and the commands of a run into the log of
// the run.
type Trace struct {
	// Wrap wraps the transport of the host's HTTP client, so that every
	// request of the host, of its projects and of their machines goes
	// through the result. If it is nil, the transport stays as it is.
	Wrap func(http.RoundTripper) http.RoundTripper

	// Note gets lines of text about what the requests don't show: each
	// command that Exec of Machine ran, with its error and its output, the
	// size of each console log that ConsoleLog of Machine read, and what
	// SecureBoot of Host found. If it is nil, the host notes nothing.
	Note func(lines ...string)
}

// SetTrace makes h report to t from now on. That holds for the projects and the
// machines of h too, also for those that the caller has already.
//
// Call SetTrace once for a Host. A second call puts its Wrap around the first
// one and replaces Note. SetTrace returns an error when the HTTP client of the
// server has a transport of a type that it can't wrap.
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

// Connect connects to the server behind the remote virga and returns it as a
// [Host]. It reads the configuration of the Incus client from the directory
// that INCUS_CONF names, or from the default directory of the client. If the
// configuration has no remote named virga, Connect returns [ErrNoRemote].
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

// PoolName returns the name of the storage pool that an environment gets. It is
// given, or [DefaultPool] when given is "".
func PoolName(given string) string {
	return cmp.Or(given, DefaultPool)
}

// EnsurePool makes sure that the server has a storage pool that Virga can use.
// It returns the name of the pool and whether this call created the pool.
//
// If given isn't "", EnsurePool uses the pool of that name and creates nothing.
// A pool that the server doesn't have is an error. If given is "", it uses the
// pool [DefaultPool]. It creates that pool when the server doesn't have it, as
// a btrfs pool of 200 GiB. Then it waits up to one minute until Incus has the
// pool as created.
//
// The pool must use the btrfs driver. For a pool with any other driver,
// EnsurePool returns an error whose text says why.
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

// FreeSubnet returns the first subnet 10.171.N.0/24, with N from 0 to 255, that
// overlaps no address of a network on the server. It returns an error when all
// of them are in use.
//
// FreeSubnet reserves nothing, so another process can get the same subnet.
// [Host.ClaimSubnet] handles that.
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

// ClaimSubnet finds a free subnet as [Host.FreeSubnet] does and calls create
// with it. create must make the network that uses the subnet, and return an
// error when it can't.
//
// If create fails, ClaimSubnet looks for a free subnet again. If it finds
// another one, because a new network took the first, it calls create with that
// one. If the same subnet is still free, it returns the error of create, with
// one exception. Incus says "Address already in use" while a network that was
// deleted a moment ago still holds the address. ClaimSubnet then waits half a
// second and calls create with the same subnet again, up to 10 times.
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
