// Command virga is Virga with this repository's modules and topology.
package main

import (
	_ "embed"

	"hosaka.cc/virga"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/module"
)

//go:embed topology.yaml
var topologyYAML []byte

var setup = virga.Setup{
	Modules:  []module.Module{incusos.Module{}, cluster.Module{}, linstor.Module{}},
	Topology: virga.Topology("topology.yaml", topologyYAML),
	Layers:   []layer.Layer{cluster.Clustered},
}

func main() { virga.Run(setup) }
