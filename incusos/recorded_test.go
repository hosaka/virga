package incusos_test

import (
	"testing"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

// recorded is a model the system test TestCLI recorded of its virtual node.
func recorded(t *testing.T, file string) *model.Cluster {
	t.Helper()

	c, err := model.Load("../test/models/"+file, module.Codec([]module.Module{incusos.Module{}, cluster.Module{}}))
	if err != nil {
		t.Fatal(err)
	}

	return c
}

// requireHold fails the test unless every check holds on c.
func requireHold(t *testing.T, c *model.Cluster, checks map[string]model.Check) {
	t.Helper()

	for name, check := range checks {
		err := check(c)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func TestChecksOnRecordedModels(t *testing.T) {
	installed := recorded(t, "installed.json")
	requireHold(t, installed, map[string]model.Check{
		"Ready":             incusos.Ready,
		"NodeReady(node-1)": incusos.NodeReady("node-1"),
		"Diagnosable":       incusos.Diagnosable,
		"Trusted":           incusos.Trusted,
	})

	paused := recorded(t, "paused.json")
	requireFails(t, incusos.Ready(paused), "node-1 doesn't answer")
	requireFails(t, incusos.Diagnosable(paused), "node-1 doesn't answer")
	requireFails(t, incusos.Trusted(paused), "node-1 doesn't answer")

	// With Incus stopped incus-osd can't say how Incus is, so the node is read by its fallback listener and not whole.
	fallback := recorded(t, "fallback.json")
	requireFails(t, incusos.Ready(fallback), "node-1 doesn't answer: GET /1.0/applications/incus: 500")
	requireFails(t, incusos.Trusted(fallback), "GET /1.0/applications/incus")

	n := incusos.From(fallback).Nodes["node-1"]
	if n.Route != incusos.RouteFallback {
		t.Fatalf("node-1 answered by the %q route, want its fallback listener", n.Route)
	}
}
