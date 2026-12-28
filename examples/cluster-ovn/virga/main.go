// Command virga is Virga with this repository's modules, topology and seam.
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

var setup = virga.Setup{
	Modules:  []module.Module{incusos.Module{}, cluster.Module{}, ovn.Module{}, tofu.Module{}, centrals.Module{}},
	Topology: virga.Topology("topology.yaml", topologyYAML),
	Layers:   []layer.Layer{cluster.Clustered, platform},
	Seam:     &seamManifest,
}

func main() { virga.Run(setup) }
