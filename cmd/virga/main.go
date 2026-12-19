// Command virga is Virga with its own modules and the reference topology.
package main

import (
	"hosaka.cc/virga"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/topology"
)

func main() {
	virga.Run(virga.Setup{Modules: []module.Module{incusos.Module{}, cluster.Module{}}, Topology: topology.Reference()})
}
