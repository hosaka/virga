package runtime_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strings"
	"syscall"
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

// signalledEnv has TestFindSecureBootEndsAProcessWithoutAHandler look for the setting, in the process it starts.
const signalledEnv = "VIRGA_TEST_SIGNALLED"

// signalled is a check during which this process gets the signal s, and which calls cleanUp once its context has ended.
func signalled(s syscall.Signal, cleanUp func()) func(context.Context) (bool, error) {
	return func(ctx context.Context) (bool, error) {
		err := syscall.Kill(os.Getpid(), s)
		if err != nil {
			return false, err
		}

		select {
		case <-ctx.Done():
			cleanUp()

			return false, ctx.Err()
		case <-time.After(10 * time.Second):
			return false, errors.New("the context goes on")
		}
	}
}

func TestFindSecureBootReturnsToAHandler(t *testing.T) {
	// As virga.Run takes them.
	ctx, stop := signal.NotifyContext(t.Context(), runtime.Interrupts()...)
	defer stop()

	context.AfterFunc(ctx, stop)

	_, err := runtime.FindSecureBoot(ctx, signalled(syscall.SIGINT, func() {}))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("FindSecureBoot = %v, want context.Canceled", err)
	}
}

func TestFindSecureBootEndsAProcessWithoutAHandler(t *testing.T) {
	// Not SIGINT, which a shell has its background jobs ignore.
	const sent = syscall.SIGTERM

	if os.Getenv(signalledEnv) != "" {
		_, err := runtime.FindSecureBoot(t.Context(), signalled(sent, func() { _, _ = fmt.Println("cleaned up") }))
		t.Fatalf("the process goes on after FindSecureBoot = %v", err)
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("Executable: %v", err)
	}

	child := exec.CommandContext(t.Context(), exe, "-test.run=^"+t.Name()+"$")
	child.Env = append(os.Environ(), signalledEnv+"=1")

	out, err := child.CombinedOutput()

	exit, isExit := errors.AsType[*exec.ExitError](err)
	if !isExit {
		t.Fatalf("the process ended with %v, want %s to end it:\n%s", err, sent, out)
	}

	status, ok := exit.Sys().(syscall.WaitStatus)
	if !ok || status.Signal() != sent || !strings.Contains(string(out), "cleaned up") {
		t.Errorf("the process ended with %v, want %s to end it once it cleaned up:\n%s", err, sent, out)
	}
}
