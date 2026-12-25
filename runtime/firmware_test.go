package runtime_test

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/env"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/runtime"
	"hosaka.cc/virga/substrate"
	"hosaka.cc/virga/topology"
)

func TestEnsureKeepsAnEnvironmentsSecureBoot(t *testing.T) {
	const release = "202612151427"

	top := topology.MustParse([]byte("name: lab\nnodes: [{name: node-1}]\n"))
	stored := env.Settings{Pool: "fast", SecureBoot: true}
	modules := []module.Module{worldModule{w: newWorld()}}

	taken, err := layer.Wanted(layer.Installed, layer.Data{Topology: top, Release: release, Host: stored}, modules, coder{})
	if err != nil {
		t.Fatalf("Wanted: %v", err)
	}

	h, _ := hostOf(t, top, release, taken)
	h.keys["user.virga.host"] = `{"pool":"fast","secureboot":true}`

	// A server that could tell what the firmware wrote.
	s := api.Server{}
	s.APIExtensions, s.Auth = []string{"projects", "instances", "instance_nvram"}, "trusted"
	h.Handle("/1.0", s)

	connected, err := substrate.Connect()
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}

	r, err := runtime.Start(runtime.Options{StateDir: t.TempDir(), Out: t.Output(), Modules: modules})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	t.Cleanup(func() { _ = r.Close() })

	e, err := r.Ensure(t.Context(), connected, runtime.Want{
		Layer: "installed", FindSecureBoot: true, Command: "test",
		Layers: runtime.Layers{Topology: top, Code: coder{}},
	})
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	if e.Settings != stored {
		t.Errorf("the environment has %+v, want the stored %+v", e.Settings, stored)
	}

	if slices.ContainsFunc(h.Requests(), func(r string) bool { return strings.HasPrefix(r, "POST /1.0/projects") }) {
		t.Errorf("Ensure looked for the setting of an environment that has one: %v", h.Requests())
	}
}

func TestFindSecureBootTakesAnInterrupt(t *testing.T) {
	_, err := runtime.FindSecureBoot(t.Context(), func(ctx context.Context) (bool, error) {
		self, err := os.FindProcess(os.Getpid())
		if err == nil {
			err = self.Signal(os.Interrupt)
		}

		if err != nil {
			return false, err
		}

		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(10 * time.Second):
			return false, errors.New("the context goes on")
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("FindSecureBoot = %v, want context.Canceled", err)
	}
}
