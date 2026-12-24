package main

import (
	"net/netip"

	"hosaka.cc/virga/seam"
)

// controllerHost is the controller's host number in the subnet. A virtual cluster leaves .101 to .128 to its repository.
const controllerHost = 101

// seamManifest names the files of the root that aren't structure, and the provider it needs.
var seamManifest = seam.Manifest{
	Placement: "placement.auto.tfvars",
	Providers: []string{"lxc/incus"},
	Environment: []seam.File{
		{Path: "environment.auto.tfvars", Write: environment},
		{Path: "secrets.auto.tfvars", Write: secrets},
	},
}

// environment is environment.auto.tfvars for a virtual cluster.
func environment(f seam.Facts) ([]byte, error) {
	members := make([]string, len(f.Nodes))
	for i, n := range f.Nodes {
		members[i] = n.Name
	}

	controller := f.Subnet.Masked().Addr().As4()
	controller[3] = controllerHost

	return seam.Values(map[string]any{
		"cluster": map[string]string{"remote": f.Name, "address": f.Address},
		"members": members,
		"linstor_controller": map[string]any{
			"address": netip.AddrFrom4(controller).String(),
			"prefix":  f.Subnet.Bits(),
			"gateway": f.Gateway.String(),
		},
	})
}

// secrets is secrets.auto.tfvars for a virtual cluster, every value in it made up.
func secrets(seam.Facts) ([]byte, error) {
	return seam.Values(map[string]any{"app_token": "made-up-for-the-test"})
}
