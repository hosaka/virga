package seed

import (
	"fmt"
	"slices"

	osseed "github.com/lxc/incus-os/incus-osd/api/seed"

	"hosaka.cc/virga/module"
	"hosaka.cc/virga/topology"
)

// otherPrimaries are the applications IncusOS refuses beside incus, since a system has one primary application.
var otherPrimaries = []string{"incus-lts-7.0", "migration-manager", "operations-center"}

// Real returns the seed files of the real node named node in the topology t:
// the YAML content of each file, by the name of the file. t must have the
// hardware of the node, so it is the topology of a local command and not that
// of a target.
//
// The files come from the Hardware of the node, and Real adds to them:
//
//   - install.yaml is the Install of the hardware, as it is.
//   - network.yaml is the Network of the hardware, or an empty one when the
//     hardware has none. Where that sets no host name, domain or time zone,
//     Real sets the name of the node and the Domain and Timezone of t.
//   - incus.yaml starts Incus without its defaults, with clientCertificate,
//     which is PEM, as a certificate that it trusts.
//   - applications.yaml names incus first, then the Applications of the
//     hardware, then those of more, each one once. more is what the loaded
//     modules add, as [module.SeedsOf] returns it.
//   - update.yaml, provider.yaml and services.yaml are the Update, the Provider
//     and the Services of the hardware. Real leaves out each one that the
//     hardware doesn't have.
//
// Real returns an error in these cases:
//
//   - t has no node of that name.
//   - The hardware has no Install. An image without that seed runs IncusOS from
//     the USB stick and installs nothing.
//   - The hardware has a Network, and no interface, bond or VLAN in it has one
//     of the Interfaces of more.
//   - An application is incus-lts-7.0, migration-manager or operations-center.
//     IncusOS takes one primary application, and that is Incus.
//   - IncusOS doesn't accept the Update of the hardware.
//
// An error quotes no value of the hardware, because such a value can be a
// secret. It can name an application.
func Real(t *topology.Topology, node, clientCertificate string, more module.Seeds) (map[string][]byte, error) {
	i := slices.IndexFunc(t.Nodes, func(n topology.Node) bool { return n.Name == node })
	if i < 0 {
		return nil, fmt.Errorf("topology %s has no node %s", t.Name, node)
	}

	hardware := t.Nodes[i].Hardware
	if hardware.Install == nil {
		return nil, fmt.Errorf("node %s has no hardware.install in the topology. An image without it runs IncusOS from the stick and installs nothing", node)
	}

	missing := missingInterface(hardware.Network, more.Interfaces)
	if missing != "" {
		return nil, fmt.Errorf("%s: hardware.network has no interface, bond or VLAN named %s, which a module's section of the topology names, such as the parent of a network in the cluster section", node, missing)
	}

	names := realApplications(hardware.Applications, more.Applications)

	second := slices.IndexFunc(names, func(name string) bool { return slices.Contains(otherPrimaries, name) })
	if second >= 0 {
		return nil, fmt.Errorf("node %s: hardware.applications has %s, which can't be installed beside Incus. IncusOS takes one primary application, and that is Incus", node, names[second])
	}

	net := osseed.Network{Version: seedVersion}
	if hardware.Network != nil {
		net = *hardware.Network
	}

	net.SystemNetworkConfig = identified(net.SystemNetworkConfig, node, t.Domain, t.Timezone)

	seeds := map[string]any{
		"install":      hardware.Install,
		"network":      &net,
		"incus":        incus(clientCertificate),
		"applications": applications(names),
	}

	if hardware.Update != nil {
		if !validUpdate(*hardware.Update) {
			return nil, fmt.Errorf("node %s: IncusOS doesn't accept hardware.update in the topology. Its check_frequency or its maintenance_windows are wrong", node)
		}

		seeds["update"] = hardware.Update
	}

	if hardware.Provider != nil {
		seeds["provider"] = hardware.Provider
	}

	if hardware.Services != nil {
		seeds["services"] = hardware.Services
	}

	return marshal(seeds)
}

// missingInterface is the first of names that no interface, bond or VLAN of s has, "" when s has them all or is nil.
func missingInterface(s *osseed.Network, names []string) string {
	if s == nil {
		return ""
	}

	var have []string

	for _, i := range s.Interfaces {
		have = append(have, i.Name)
	}

	for _, b := range s.Bonds {
		have = append(have, b.Name)
	}

	for _, v := range s.VLANs {
		have = append(have, v.Name)
	}

	i := slices.IndexFunc(names, func(name string) bool { return !slices.Contains(have, name) })
	if i < 0 {
		return ""
	}

	return names[i]
}

// realApplications are incus, the applications of the hardware's seed and then more, each once.
func realApplications(s *osseed.Applications, more []string) []string {
	all := []string{"incus"}

	if s != nil {
		for _, a := range s.Applications {
			all = append(all, a.Name)
		}
	}

	var names []string

	for _, name := range append(all, more...) {
		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}

	return names
}

// validUpdate is whether IncusOS takes the seed, which it gives its own check_frequency when the seed has none.
func validUpdate(s osseed.Update) bool {
	if s.CheckFrequency == "" {
		s.CheckFrequency = "never"
	}

	return s.Validate() == nil
}
