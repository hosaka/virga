package seed

import (
	"fmt"
	"slices"

	osseed "github.com/lxc/incus-os/incus-osd/api/seed"

	"hosaka.cc/virga/topology"
)

// Real are the seed files of a real node, file name to YAML: its hardware's seeds, the applications with incus first, and an Incus that trusts clientCertificate, PEM. Its errors name no value of the hardware's, which may be a secret.
func Real(t *topology.Topology, node, clientCertificate string) (map[string][]byte, error) {
	i := slices.IndexFunc(t.Nodes, func(n topology.Node) bool { return n.Name == node })
	if i < 0 {
		return nil, fmt.Errorf("topology %s has no node %s", t.Name, node)
	}

	hardware := t.Nodes[i].Hardware
	if hardware.Install == nil {
		return nil, fmt.Errorf("node %s has no hardware.install, and an image with no install seed runs from the stick and installs nothing", node)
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
		"applications": applications(realApplications(hardware.Applications)),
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

// realApplications are incus and then the applications of the hardware's seed, each once.
func realApplications(s *osseed.Applications) []string {
	names := []string{"incus"}
	if s == nil {
		return names
	}

	for _, a := range s.Applications {
		if !slices.Contains(names, a.Name) {
			names = append(names, a.Name)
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
