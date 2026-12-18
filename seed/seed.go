// Package seed writes a virtual node's IncusOS seeds and the image that carries them.
package seed

import (
	"net/netip"

	osapi "github.com/lxc/incus-os/incus-osd/api"
	osseed "github.com/lxc/incus-os/incus-osd/api/seed"
	incusapi "github.com/lxc/incus/v7/shared/api"
	"go.yaml.in/yaml/v4"
)

const (
	seedVersion = "1"

	// The id a virtio-scsi disk named root gets, section 5.2 of the spec.
	rootDiskID = "scsi-0QEMU_QEMU_HARDDISK_incus_root"

	// No release carries this channel, so a node is only offered its own release.
	pinnedChannel = "virga-pinned"
)

// Node is what a virtual node's seeds are made from.
type Node struct {
	Name, Domain, Timezone string
	MAC                    string

	// Address is the node's address with its /24.
	Address netip.Prefix

	// Gateway is the bridge, also the nameserver.
	Gateway netip.Addr

	// ClientCertificate is the PEM certificate the node's Incus trusts.
	ClientCertificate string

	// MirrorURL is the mirror's base URL, http://<gateway>:<port>/os.
	MirrorURL string

	// Applications are the IncusOS applications to install.
	Applications []string
}

// Files are the node's seed files, file name to YAML.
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

	applications := &osseed.Applications{Version: seedVersion}
	for _, name := range n.Applications {
		applications.Applications = append(applications.Applications, osseed.Application{Name: name})
	}

	seeds := map[string]any{
		"install": &osseed.Install{
			Version: seedVersion,
			Target:  &osseed.InstallTarget{ID: rootDiskID},
		},
		"network": network(n),
		"incus":   incus(n),
		"update":  update,
		"provider": &osseed.Provider{
			Version: seedVersion,
			SystemProviderConfig: osapi.SystemProviderConfig{
				Name:   "images",
				Config: map[string]string{"server_url": n.MirrorURL},
			},
		},
		"applications": applications,
	}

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
		SystemNetworkConfig: osapi.SystemNetworkConfig{
			DNS: &osapi.SystemNetworkDNS{
				Domain:      n.Domain,
				Hostname:    n.Name,
				Nameservers: []string{gateway},
			},
			Time: &osapi.SystemNetworkTime{Timezone: n.Timezone},
			Interfaces: []osapi.SystemNetworkInterface{{
				Name:      "uplink",
				Hwaddr:    n.MAC,
				Addresses: []string{n.Address.String()},
				Routes:    []osapi.SystemNetworkRoute{{To: "0.0.0.0/0", Via: gateway}},
				Roles: []string{
					osapi.SystemNetworkInterfaceRoleManagement,
					osapi.SystemNetworkInterfaceRoleCluster,
					osapi.SystemNetworkInterfaceRoleInstances,
				},
			}},
		},
	}
}

func incus(n Node) *osseed.Incus {
	preseed := &incusapi.InitPreseed{}
	preseed.Certificates = []incusapi.CertificatesPost{{
		CertificatePut: incusapi.CertificatePut{
			Name:        "virga",
			Type:        "client",
			Certificate: n.ClientCertificate,
		},
	}}

	return &osseed.Incus{
		Version:       seedVersion,
		ApplyDefaults: false,
		Preseed:       preseed,
	}
}
