package topology

import (
	_ "embed"
)

//go:embed reference.yaml
var reference []byte

// Reference returns Virga's reference topology, a fresh copy on each call.
func Reference() *Topology {
	t, err := Parse(reference)
	if err != nil {
		panic("the embedded reference topology is invalid: " + err.Error())
	}

	return t
}
