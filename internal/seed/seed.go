// Package seed writes the seeds of a node, and puts them into the image that
// carries them to the node. The seeds are the files from which IncusOS reads
// the configuration of a node during the install, such as install.yaml and
// network.yaml.
//
// Only Virga's own packages can import this package. A module author meets the
// seeds in two other places:
//
//   - A module adds IncusOS applications to the seeds of a node with
//     [module.Seeder].
//   - A topology has the seeds of a real node in the [topology.Hardware] of the
//     node.
//
// The types of the seeds themselves are not here. They are in the package
// [github.com/lxc/incus-os/incus-osd/api/seed] of IncusOS.
//
// # Two kinds of node
//
// A virtual node is a virtual machine in an environment, which is a virtual
// cluster that Virga builds for tests. [Files] makes its seeds from a [Node],
// and [Image] writes them into an ISO 9660 image that the machine gets as a
// disk.
//
// A real node gets its seeds in the image that installs it, which the command
// virga incusos media builds. [Real] makes the seeds from the topology, [Tar]
// packs them, and [Inject] writes them into the seed partition of the raw image
// of IncusOS.
package seed

import (
	"cmp"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	osapi "github.com/lxc/incus-os/incus-osd/api"
	osseed "github.com/lxc/incus-os/incus-osd/api/seed"
	incusapi "github.com/lxc/incus/v7/shared/api"
	"go.yaml.in/yaml/v4"

	"hosaka.cc/virga/topology"
)

const (
	seedVersion = "1"

	// The id a virtio-scsi disk named root gets.
	rootDiskID = "scsi-0QEMU_QEMU_HARDDISK_incus_root"

	// No release carries this channel, so a node is only offered its own release.
	pinnedChannel = "virga-pinned"
)

// DefaultInterface is the name of the network interface of a virtual node when no module names one.
const DefaultInterface = "uplink"

// Interface returns the name of the one network interface of the virtual node, from the names that the modules give for it.
func Interface(node string, names []string) (string, error) {
	switch last := len(names) - 1; last {
	case -1:
		return DefaultInterface, nil
	case 0:
		return names[0], nil
	default:
		return "", fmt.Errorf("the modules name the interfaces %s and %s for %s, and a virtual node has one interface", strings.Join(names[:last], ", "), names[last], node)
	}
}

// SharedInterface returns the one name that the network interface has on each of nodes, the nodes of a virtual environment, from names, which has it by the name of the node.
func SharedInterface(nodes []topology.Node, names map[string]string) (string, error) {
	if len(nodes) == 0 {
		return DefaultInterface, nil
	}

	first := nodes[0].Name

	for _, n := range nodes {
		if names[n.Name] != names[first] {
			return "", fmt.Errorf("the interface has the name %s for %s and %s for %s, and the nodes of a virtual environment have one name for it%s", names[first], first, names[n.Name], n.Name, defaultText(names[first], names[n.Name]))
		}
	}

	return names[first], nil
}

// defaultText says that DefaultInterface is the default name, when it is one of names.
func defaultText(names ...string) string {
	if !slices.Contains(names, DefaultInterface) {
		return ""
	}

	return ". " + DefaultInterface + " is the default name, which a node has when no module names its interface"
}

// Node is what [Files] makes the seeds of a virtual node from.
type Node struct {
	// Name, Domain and Timezone are the host name, the DNS domain and the
	// time zone of the node.
	Name, Domain, Timezone string

	// Interface is the name of the network interface of the node. If it is
	// empty, the name is DefaultInterface.
	Interface string

	// MAC is the MAC address of the network interface of the node. The
	// network seed finds the interface by it.
	MAC string

	// Address is the address of the node with the prefix length of its
	// network, such as 10.0.0.11/24.
	Address netip.Prefix

	// Gateway is the address of the gateway of the node. The node also
	// takes it as its nameserver.
	Gateway netip.Addr

	// ClientCertificate is the certificate, as PEM, of the client that the
	// Incus of the node trusts from the start.
	ClientCertificate string

	// MirrorURL is the base URL of the server that the node gets its
	// release from, in the form http://<gateway>:<port>/os. Virga gives the
	// URL of its mirror, which is the part of Virga that serves a release
	// to the nodes of an environment.
	MirrorURL string

	// Applications are the names of the IncusOS applications that the node
	// installs, such as "incus". Files adds none of its own.
	Applications []string
}

// Files returns the seed files of the virtual node n: the YAML content of each
// file, by the name of the file. The files are install.yaml, network.yaml,
// incus.yaml, update.yaml, provider.yaml and applications.yaml.
//
// The seeds tell IncusOS this:
//
//   - To install on the disk of the virtual machine that is named root.
//   - To take the Name, Domain and Timezone of n as its host name, DNS domain
//     and time zone.
//   - To give the one network interface the name in Interface, or
//     DefaultInterface, and to give it the address of n, a default route for
//     IPv4 through the gateway, and the roles management, cluster and
//     instances. The gateway is also the nameserver.
//   - To start Incus without its defaults, with the client certificate of n as
//     a certificate that it trusts.
//   - To take its updates from the MirrorURL of n and from the channel
//     virga-pinned, which no release of IncusOS is on. Also never to look for
//     an update by itself, and never to restart by itself after one.
//   - To install the applications of n.
//
// Files returns an error when a seed can't be written as YAML.
func Files(n Node) (map[string][]byte, error) {
	update := &osseed.Update{
		Version: seedVersion,
		SystemUpdateConfig: osapi.SystemUpdateConfig{
			AutoReboot:     false,
			Channel:        pinnedChannel,
			CheckFrequency: "never",
		},
	}

	err := update.Validate()
	if err != nil {
		return nil, err
	}

	return marshal(map[string]any{
		"install": &osseed.Install{
			Version: seedVersion,
			Target:  &osseed.InstallTarget{ID: rootDiskID},
		},
		"network": network(n),
		"incus":   incus(n.ClientCertificate),
		"update":  update,
		"provider": &osseed.Provider{
			Version: seedVersion,
			SystemProviderConfig: osapi.SystemProviderConfig{
				Name:   "images",
				Config: map[string]string{"server_url": n.MirrorURL},
			},
		},
		"applications": applications(n.Applications),
	})
}

// marshal is the seeds, by name, as seed files, file name to YAML.
func marshal(seeds map[string]any) (map[string][]byte, error) {
	files := map[string][]byte{}

	for name, s := range seeds {
		data, err := yaml.Marshal(s)
		if err != nil {
			return nil, err
		}

		files[name+".yaml"] = data
	}

	return files, nil
}

func network(n Node) *osseed.Network {
	gateway := n.Gateway.String()

	return &osseed.Network{
		Version: seedVersion,
		SystemNetworkConfig: identified(osapi.SystemNetworkConfig{
			DNS: &osapi.SystemNetworkDNS{Nameservers: []string{gateway}},
			Interfaces: []osapi.SystemNetworkInterface{{
				Name:      cmp.Or(n.Interface, DefaultInterface),
				Hwaddr:    n.MAC,
				Addresses: []string{n.Address.String()},
				Routes:    []osapi.SystemNetworkRoute{{To: "0.0.0.0/0", Via: gateway}},
				Roles: []string{
					osapi.SystemNetworkInterfaceRoleManagement,
					osapi.SystemNetworkInterfaceRoleCluster,
					osapi.SystemNetworkInterfaceRoleInstances,
				},
			}},
		}, n.Name, n.Domain, n.Timezone),
	}
}

// identified is config with the hostname, the domain and the timezone it leaves empty filled in.
func identified(config osapi.SystemNetworkConfig, hostname, domain, timezone string) osapi.SystemNetworkConfig {
	var (
		dns   osapi.SystemNetworkDNS
		clock osapi.SystemNetworkTime
	)

	if config.DNS != nil {
		dns = *config.DNS
	}

	if config.Time != nil {
		clock = *config.Time
	}

	dns.Hostname = cmp.Or(dns.Hostname, hostname)
	dns.Domain = cmp.Or(dns.Domain, domain)
	clock.Timezone = cmp.Or(clock.Timezone, timezone)

	config.DNS, config.Time = &dns, &clock

	return config
}

func applications(names []string) *osseed.Applications {
	s := &osseed.Applications{Version: seedVersion}
	for _, name := range names {
		s.Applications = append(s.Applications, osseed.Application{Name: name})
	}

	return s
}

func incus(clientCertificate string) *osseed.Incus {
	preseed := &incusapi.InitPreseed{}
	preseed.Certificates = []incusapi.CertificatesPost{{
		CertificatePut: incusapi.CertificatePut{
			Name:        "virga",
			Type:        "client",
			Certificate: clientCertificate,
		},
	}}

	return &osseed.Incus{
		Version:       seedVersion,
		ApplyDefaults: false,
		Preseed:       preseed,
	}
}
