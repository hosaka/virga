package fake

import (
	"testing"

	"hosaka.cc/virga/topology"
)

// Topology is the topology that the YAML document is, and fails the test when it isn't one.
func Topology(t testing.TB, document string) *topology.Topology {
	t.Helper()

	top, err := topology.Parse([]byte(document))
	if err != nil {
		t.Fatal(err)
	}

	return top
}
