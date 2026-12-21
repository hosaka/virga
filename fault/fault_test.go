package fault_test

import (
	"strings"
	"testing"

	"hosaka.cc/virga/env"
	"hosaka.cc/virga/fault"
	"hosaka.cc/virga/install"
	"hosaka.cc/virga/topology"
)

func TestFaultsRefuseANodeTheTopologyLacks(t *testing.T) {
	// No project, so a fault that reached one would panic.
	e := &env.Env{Name: "lab", Topology: topology.Reference()}

	faults := map[string]func() error{
		"Kill":      func() error { return fault.Kill(t.Context(), e, "node-9") },
		"Start":     func() error { return fault.Start(t.Context(), e, "node-9") },
		"Reinstall": func() error { return fault.Reinstall(t.Context(), e, "node-9", install.Options{}) },
	}

	for name, do := range faults {
		err := do()
		if err == nil || !strings.Contains(err.Error(), "node-9") {
			t.Errorf("%s(node-9) = %v, want an error naming node-9", name, err)
		}
	}
}
