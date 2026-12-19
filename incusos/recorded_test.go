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

	fallback := recorded(t, "fallback.json")
	requireHold(t, fallback, map[string]model.Check{"Ready": incusos.Ready, "Trusted": incusos.Trusted})

	n := incusos.From(fallback).Nodes["node-1"]
	if n.Route != incusos.RouteFallback || !n.Fallback.Active || !n.Fallback.Persistent {
		t.Fatalf("node-1 answered by the %q route with its fallback listener %+v, want the fallback route, active and persistent", n.Route, n.Fallback)
	}

	// incus-osd asks Incus how it is, and Incus is stopped.
	if n.Applications["incus"].Unread == "" {
		t.Fatalf("incus on fallback.json is %+v, want it unread", n.Applications["incus"])
	}
}
