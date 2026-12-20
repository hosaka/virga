package cluster

import (
	"hosaka.cc/virga/layer"
)

// Clustered is the cluster formed, every node joined with its local pools.
var Clustered = layer.New("clustered", layer.Installed, Bootstrap.With(BootstrapArgs{}))
