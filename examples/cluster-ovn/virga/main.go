// This is the setup of Virga for this repository: its modules, its topology, the layers its tests start from, and the files that Virga fills in for a test.
package main

import (
	_ "embed"

	"cluster-ovn/virga/centrals" // this repository's own module

	"hosaka.cc/virga"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/ovn"
	"hosaka.cc/virga/tofu"
)

//go:embed topology.yaml
var topologyYAML []byte

// platform is the cluster with OVN up and the repository's root applied.
var platform = layer.New("platform", cluster.Clustered, centrals.Setup.With(centrals.SetupArgs{}))

// setup loads the modules in Modules. After you import another one and add it there, run go mod tidy in this directory.
var setup = virga.Setup{
	Modules:  []module.Module{incusos.Module{}, cluster.Module{}, ovn.Module{}, tofu.Module{}, centrals.Module{}},
	Topology: virga.Topology("topology.yaml", topologyYAML),
	Layers:   []layer.Layer{cluster.Clustered, platform},
	Seam:     &seamManifest,
}

func main() { virga.Run(setup) }
