// This is the setup of Virga for this repository: its modules, its topology, the layers its tests start from, and the files that Virga fills in for a test.
package main

import (
	_ "embed"

	"cluster-linstor/virga/controller"

	"hosaka.cc/virga"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/tofu"
)

//go:embed topology.yaml
var topologyYAML []byte

// platform is the cluster with the repository's root applied.
var platform = layer.New("platform", cluster.Clustered, controller.Setup.With(controller.SetupArgs{}))

// setup loads the modules in Modules. After you import another one and add it there, run go mod tidy in this directory.
var setup = virga.Setup{
	Modules:  []module.Module{incusos.Module{}, cluster.Module{}, linstor.Module{}, tofu.Module{}, controller.Module{}},
	Topology: virga.Topology("topology.yaml", topologyYAML),
	Layers:   []layer.Layer{cluster.Clustered, platform},
	Seam:     &seamManifest,
}

func main() { virga.Run(setup) }
