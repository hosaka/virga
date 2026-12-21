// Command virga is Virga with its own modules and the reference topology.
package main

import (
	"hosaka.cc/virga"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/topology"
)

func main() {
	virga.Run(virga.Setup{
		Modules:  []module.Module{incusos.Module{}, cluster.Module{}},
		Layers:   []layer.Layer{cluster.Clustered},
		Topology: topology.Reference(),
	})
}
