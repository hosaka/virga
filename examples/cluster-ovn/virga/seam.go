package main

import (
	"net/netip"

	"hosaka.cc/virga/seam"
)

// The host numbers this repository gives addresses of a virtual cluster's subnet, which leaves .101 to .128 to it.
const (
	firstCentral = 101 // of three
	firstOVN     = 111 // what OVN's routers take, up to lastOVN
	lastOVN      = 120
)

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

	return seam.Values(map[string]any{
		"cluster": map[string]string{"remote": f.Name, "address": f.Address},
		"members": members,
		"lan": map[string]any{
			"gateway":   f.Gateway.String(),
			"prefix":    f.Subnet.Bits(),
			"ovn_range": host(f, firstOVN) + "-" + host(f, lastOVN),
		},
		"ovn_central_addresses": []string{host(f, firstCentral), host(f, firstCentral+1), host(f, firstCentral+2)},
	})
}

// host is the address with the number given in the subnet.
func host(f seam.Facts, number byte) string {
	address := f.Subnet.Masked().Addr().As4()
	address[3] = number

	return netip.AddrFrom4(address).String()
}

// secrets is secrets.auto.tfvars for a virtual cluster, every value in it made up.
func secrets(seam.Facts) ([]byte, error) {
	return seam.Values(map[string]any{"app_token": "made-up-for-the-test"})
}
