package main

import (
	"hosaka.cc/virga/seam"
)

// seamManifest names the files of the root that aren't structure.
var seamManifest = seam.Manifest{
	Placement:   "placement.auto.tfvars",
	Environment: []seam.File{{Path: "environment.auto.tfvars", Write: environment}},
}

// environment is environment.auto.tfvars for a virtual cluster.
func environment(f seam.Facts) ([]byte, error) {
	members := make([]string, len(f.Nodes))
	for i, n := range f.Nodes {
		members[i] = n.Name
	}

	return seam.Values(map[string]any{
		"cluster":   map[string]string{"remote": f.Name, "address": f.Address},
		"members":   members,
		"app_token": "made-up-for-the-test",
	})
}
