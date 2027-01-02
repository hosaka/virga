package topology

import (
	_ "embed"
)

//go:embed reference.yaml
var reference []byte

// Reference returns the reference topology of Virga, as a new value on each
// call, so the caller can change it. Its name is reference. It has the nodes
// node-1, node-2 and node-3 with one drive named data each, and a section for
// the cluster module with one zfs pool on that drive and one physical network
// uplink, whose parent is the interface uplink. Its nodes have no addresses.
//
// The command virga init writes this topology, under another name, as the
// topology.yaml of a new virga/ directory.
func Reference() *Topology {
	t, err := Parse(reference)
	if err != nil {
		panic("the embedded reference topology is invalid: " + err.Error())
	}

	return t
}
