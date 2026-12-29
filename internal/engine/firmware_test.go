package engine_test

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

	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/layerkey"
	"hosaka.cc/virga/internal/substrate"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/topology"
)

func TestEnsureKeepsAnEnvironmentsSecureBoot(t *testing.T) {
	const release = "202612151427"

	top := topology.MustParse([]byte("name: lab\nnodes: [{name: node-1}]\n"))
	stored := env.Settings{Pool: "fast", SecureBoot: true}
	modules := []module.Module{worldModule{w: newWorld()}}

	taken, err := layerkey.Wanted(layer.Installed, layerkey.Data{Topology: top, Release: release, Host: stored}, modules, coder{})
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

	r, err := engine.Start(engine.Options{StateDir: t.TempDir(), Out: t.Output(), Modules: modules})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	t.Cleanup(func() { _ = r.Close() })

	e, err := r.Ensure(t.Context(), connected, engine.Want{
		Layer: "installed", FindSecureBoot: true, Command: "test",
		Layers: engine.Layers{Topology: top, Code: coder{}},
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

// signalledEnv has TestInterruptibleEndsAProcessWithoutAHandler do its work, in the process it starts.
const signalledEnv = "VIRGA_TEST_SIGNALLED"

// signalled is work during which this process gets the signal s, and which calls cleanUp once its context has ended.
func signalled(s syscall.Signal, cleanUp func()) func(context.Context) error {
	return func(ctx context.Context) error {
		err := syscall.Kill(os.Getpid(), s)
		if err != nil {
			return err
		}

		select {
		case <-ctx.Done():
			cleanUp()

			return ctx.Err()
		case <-time.After(10 * time.Second):
			return errors.New("the context goes on")
		}
	}
}

func TestInterruptibleReturnsToAHandler(t *testing.T) {
	// As virga.Run takes them.
	ctx, stop := signal.NotifyContext(t.Context(), engine.Interrupts()...)
	defer stop()

	context.AfterFunc(ctx, stop)

	err := engine.Interruptible(ctx, signalled(syscall.SIGINT, func() { <-ctx.Done() }))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Interruptible = %v, want context.Canceled", err)
	}
}

func TestInterruptiblePassesOnTheFirstSignal(t *testing.T) {
	// A handler that ends no context gets what Interruptible sends too.
	taken := make(chan os.Signal, 3)
	signal.Notify(taken, engine.Interrupts()...)

	defer signal.Stop(taken)

	var got []os.Signal

	err := engine.Interruptible(t.Context(), signalled(syscall.SIGTERM, func() {
		got = append(got, <-taken)

		err := syscall.Kill(os.Getpid(), syscall.SIGINT)
		if err != nil {
			t.Errorf("sending the second signal: %v", err)

			return
		}

		got = append(got, <-taken)
	}))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Interruptible = %v, want context.Canceled", err)
	}

	select {
	case s := <-taken:
		got = append(got, s)
	case <-time.After(10 * time.Second):
	}

	want := []os.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGTERM}
	if !slices.Equal(got, want) {
		t.Errorf("the process got %v, want %v, the first one again at the end", got, want)
	}
}

func TestInterruptibleEndsAProcessWithoutAHandler(t *testing.T) {
	// Not SIGINT, which a shell has its background jobs ignore.
	const sent = syscall.SIGTERM

	cleanUp := func() { _, _ = fmt.Println("cleaned up") }

	cases := []struct {
		name string
		f    func(t *testing.T, ctx context.Context) error
	}{
		{"one signal", func(_ *testing.T, ctx context.Context) error {
			return signalled(sent, cleanUp)(ctx)
		}},
		{"a second one meanwhile", func(t *testing.T, ctx context.Context) error {
			return signalled(sent, func() {
				interrupt(t, sent)
				cleanUp()
			})(ctx)
		}},
		{"one as the work ends", func(*testing.T, context.Context) error {
			cleanUp()

			return syscall.Kill(os.Getpid(), sent)
		}},
		{"one after the work ended its goroutine", func(t *testing.T, _ context.Context) error {
			t.Cleanup(func() {
				cleanUp()
				interrupt(t, sent)
				time.Sleep(10 * time.Second)
			})
			t.SkipNow()

			return nil
		}},
		{"one within another", func(t *testing.T, ctx context.Context) error {
			taken := make(chan os.Signal, 2)
			signal.Notify(taken, sent)

			err := engine.Interruptible(ctx, signalled(sent, func() { <-ctx.Done() }))

			signal.Stop(taken)

			if len(taken) == 1 {
				cleanUp()
			} else {
				_, _ = fmt.Printf("the process got %d signals while the outer one's work ran, want 1\n", len(taken))
			}

			return err
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if os.Getenv(signalledEnv) != "" {
				err := engine.Interruptible(t.Context(), func(ctx context.Context) error { return tc.f(t, ctx) })

				// The kernel can hand the signal over late.
				time.Sleep(10 * time.Second)
				t.Fatalf("the process goes on after Interruptible = %v", err)
			}

			exe, err := os.Executable()
			if err != nil {
				t.Fatalf("Executable: %v", err)
			}

			parent, name, _ := strings.Cut(t.Name(), "/")
			child := exec.CommandContext(t.Context(), exe, "-test.run=^"+parent+"$/^"+name+"$")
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
		})
	}
}
