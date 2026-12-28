package ovn

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strings"
	"sync"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"
	"golang.org/x/sync/errgroup"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

// networkReads is how many of a member's networks are read at once.
const networkReads = 10

// The types of the networks the module reads.
const (
	ovnNetwork    = "ovn"
	bridgeNetwork = "bridge"
)

// uplinkKey is the config key of an OVN network with its uplink, and none what it has without one, as an uplink's parent has.
const (
	uplinkKey = "network"
	none      = "none"
)

// uplinkOn is an uplink on one member.
type uplinkOn struct {
	bridge string // its parent, which can be a device that is no bridge, "" when it has none
	vlan   string
	unread string
}

// bridgeOn is a device on one member that an uplink has as its parent.
type bridgeOn struct {
	native  bool // it is a bridge of the kernel's, on which Incus puts its ports
	filters bool // it filters VLANs
	ports   int  // those of Incus's OVN networks
	unread  string
}

// observeNetworks reads the OVN networks of every project and what each member that is online has of them, all within RequestTimeout. When they can't be listed there are none, and unread says why.
func observeNetworks(ctx context.Context, t *module.Target, c *model.Cluster) (networks []Network, unread string) {
	ctx, cancel := context.WithTimeout(ctx, module.RequestTimeout)
	defer cancel()

	var listed []api.Network

	srv, err := t.Cluster(ctx, c)
	if err == nil {
		listed, err = srv.GetNetworksAllProjects()
	}

	if err != nil {
		return []Network{}, module.WhyUnread(ctx, "the networks' read", err)
	}

	networks, bridges := ovnNetworks(listed)

	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)

	for name, member := range c.Members {
		if member.Status != model.Online {
			continue
		}

		wg.Go(func() {
			on := networksOn(ctx, srv.UseTarget(name), networks, bridges)

			mu.Lock()
			defer mu.Unlock()

			for i, n := range networks {
				n.Members[name] = on[i]
			}
		})
	}

	wg.Wait()

	return networks, ""
}

// ovnNetworks are the OVN networks of listed by project and name, still without a member, and the names of the bridges Incus manages, which are in the project default as every uplink is.
func ovnNetworks(listed []api.Network) (networks []Network, bridges map[string]bool) {
	networks, bridges = []Network{}, map[string]bool{}

	for _, n := range listed {
		switch {
		case !n.Managed:
		case n.Type == ovnNetwork:
			networks = append(networks, Network{Project: n.Project, Name: n.Name, Status: n.Status, Uplink: n.Config[uplinkKey], Members: map[string]NetworkOn{}})
		case n.Type == bridgeNetwork:
			bridges[n.Name] = true
		}
	}

	slices.SortFunc(networks, func(a, b Network) int {
		return cmp.Or(strings.Compare(a.Project, b.Project), strings.Compare(a.Name, b.Name))
	})

	return networks, bridges
}

// networksOn is what the member srv targets has of each of networks: its status, and whether the port to its uplink is missing.
func networksOn(ctx context.Context, srv incus.InstanceServer, networks []Network, bridges map[string]bool) []NetworkOn {
	var (
		mu      sync.Mutex
		on      = make([]NetworkOn, len(networks))
		uplinks = map[string]uplinkOn{}
		reads   errgroup.Group
	)

	reads.SetLimit(networkReads)

	for i, n := range networks {
		reads.Go(func() error {
			on[i] = readNetwork(ctx, srv, n)

			return nil
		})
	}

	for _, name := range uplinksOf(networks) {
		reads.Go(func() error {
			// A bridge is its own parent.
			u := uplinkOn{bridge: name}
			if !bridges[name] {
				u = readUplink(ctx, srv, name)
			}

			mu.Lock()
			defer mu.Unlock()

			uplinks[name] = u

			return nil
		})
	}

	_ = reads.Wait() // no read returns an error

	missing, unread := missingPorts(uplinks, readBridges(ctx, srv, uplinks))

	for i, n := range networks {
		if n.starts() {
			on[i].PortMissing, on[i].Unread = missing[n.Uplink], cmp.Or(on[i].Unread, unread[n.Uplink])
		}
	}

	return on
}

// starts reports whether Incus starts n as a member boots, which it does with none whose creation failed or isn't done.
func (n Network) starts() bool {
	return n.Status != api.NetworkStatusPending && n.Status != api.NetworkStatusErrored
}

// uplinksOf are the uplinks of those of networks that Incus starts, by name.
func uplinksOf(networks []Network) []string {
	used := map[string]bool{}

	for _, n := range networks {
		if n.starts() && n.Uplink != "" && n.Uplink != none {
			used[n.Uplink] = true
		}
	}

	return slices.Sorted(maps.Keys(used))
}

// readNetwork is n's status on the member srv targets. Incus's list of networks has the cluster's.
func readNetwork(ctx context.Context, srv incus.InstanceServer, n Network) NetworkOn {
	own, _, err := srv.UseProject(n.Project).GetNetwork(n.Name)
	if err != nil {
		return NetworkOn{Unread: module.WhyUnread(ctx, "the network's read", err)}
	}

	return NetworkOn{Status: own.Status}
}

// readUplink is the physical uplink name on the member srv targets. Incus's list of networks leaves the parent out.
func readUplink(ctx context.Context, srv incus.InstanceServer, name string) uplinkOn {
	own, _, err := srv.GetNetwork(name)
	if err != nil {
		return uplinkOn{unread: "its uplink " + name + ": " + module.WhyUnread(ctx, "the network's read", err)}
	}

	parent := own.Config["parent"]
	if parent == none {
		parent = ""
	}

	return uplinkOn{bridge: parent, vlan: own.Config["vlan"]}
}

// readBridges reads the parent of each of uplinks once on the member srv targets, by name.
func readBridges(ctx context.Context, srv incus.InstanceServer, uplinks map[string]uplinkOn) map[string]bridgeOn {
	names := map[string]bool{}

	for _, u := range uplinks {
		if u.bridge != "" {
			names[u.bridge] = true
		}
	}

	var (
		mu      sync.Mutex
		bridges = map[string]bridgeOn{}
		reads   errgroup.Group
	)

	reads.SetLimit(networkReads)

	for name := range names {
		reads.Go(func() error {
			b := readBridge(ctx, srv, name)

			mu.Lock()
			defer mu.Unlock()

			bridges[name] = b

			return nil
		})
	}

	_ = reads.Wait() // no read returns an error

	return bridges
}

// readBridge is the device name on the member srv targets.
func readBridge(ctx context.Context, srv incus.InstanceServer, name string) bridgeOn {
	state, err := srv.GetNetworkState(name)
	if err != nil {
		return bridgeOn{unread: "its uplink's bridge " + name + ": " + module.WhyUnread(ctx, "the read of its state", err)}
	}

	if state.Bridge == nil {
		return bridgeOn{}
	}

	b := bridgeOn{native: true, filters: state.Bridge.VLANFiltering}

	for _, device := range state.Bridge.UpperDevices {
		if isPort(device) {
			b.ports++
		}
	}

	return b
}

// isPort reports whether device is Incus's end of a pair to an uplink's bridge, incusovn<id>a with the uplink's id.
func isPort(device string) bool {
	return strings.HasPrefix(device, "incusovn") && strings.HasSuffix(device, "a")
}

// missingPorts says of each of uplinks whether its bridge has fewer ports than uplinks, since which port is whose can't be told, or why that isn't known.
func missingPorts(uplinks map[string]uplinkOn, bridges map[string]bridgeOn) (missing map[string]bool, unread map[string]string) {
	missing, unread = map[string]bool{}, map[string]string{}
	wanted := map[string]int{} // by bridge

	for _, u := range uplinks {
		if u.hasPort(bridges[u.bridge]) {
			wanted[u.bridge]++
		}
	}

	for name, u := range uplinks {
		b := bridges[u.bridge]
		missing[name] = u.hasPort(b) && b.ports < wanted[u.bridge]
		unread[name] = cmp.Or(u.unread, b.unread)
	}

	return missing, unread
}

// hasPort reports whether Incus connects u to its parent b by a port on it. For a VLAN of a bridge that doesn't filter them it takes the VLAN's own device, which is no bridge.
func (u uplinkOn) hasPort(b bridgeOn) bool {
	return b.native && (u.vlan == "" || b.filters)
}
