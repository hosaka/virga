package cluster

import (
	"hosaka.cc/virga/layer"
)

// Clustered is the layer of an environment in which the cluster is formed.
// [Bootstrap] builds it without arguments on the layer [layer.Installed], so
// every node of the topology is a member and has the storage pools of the
// topology. Its name is "clustered", as in virga env create --layer clustered.
//
// Add Clustered to the Layers of your [hosaka.cc/virga.Setup], and build the
// layers of your own on it:
//
//	var platform = layer.New("platform", cluster.Clustered, tofu.Apply.With(tofu.ApplyArgs{}))
//
// A test that needs no more than the cluster gives Clustered to
// [hosaka.cc/virga/harness.Start].
var Clustered = layer.New("clustered", layer.Installed, Bootstrap.With(BootstrapArgs{}))
