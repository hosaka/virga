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

// Real are the seed files of a real node, file name to YAML: its hardware's seeds, the applications with incus first and more's last, and an Incus that trusts clientCertificate, PEM. Its errors name no value of the hardware's, which may be a secret, but a primary application.
func Real(t *topology.Topology, node, clientCertificate string, more module.Seeds) (map[string][]byte, error) {
	i := slices.IndexFunc(t.Nodes, func(n topology.Node) bool { return n.Name == node })
	if i < 0 {
		return nil, fmt.Errorf("topology %s has no node %s", t.Name, node)
	}

	hardware := t.Nodes[i].Hardware
	if hardware.Install == nil {
		return nil, fmt.Errorf("node %s has no hardware.install, and an image with no install seed runs from the stick and installs nothing", node)
	}

	names := realApplications(hardware.Applications, more.Applications)

	second := slices.IndexFunc(names, func(name string) bool { return slices.Contains(otherPrimaries, name) })
	if second >= 0 {
		return nil, fmt.Errorf("node %s: an image has one primary application, Incus, and the node's applications name %s too", node, names[second])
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
			return nil, fmt.Errorf("node %s: IncusOS refuses its hardware.update, by the check_frequency or the maintenance_windows", node)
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
