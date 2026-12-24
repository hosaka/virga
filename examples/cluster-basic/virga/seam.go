package main

import (
	"hosaka.cc/virga/seam"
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
	})
}

// secrets is secrets.auto.tfvars for a virtual cluster, every value in it made up.
func secrets(seam.Facts) ([]byte, error) {
	return seam.Values(map[string]any{"app_token": "made-up-for-the-test"})
}
