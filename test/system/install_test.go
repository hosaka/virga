//go:build system

package system

import (
	"context"
	"errors"
	"maps"
	"os"
	"strings"
	"testing"
	"time"

	"hosaka.cc/virga/env"
	"hosaka.cc/virga/install"
	"hosaka.cc/virga/release"
	"hosaka.cc/virga/test/pick"
)

func store() *release.Store {
	return &release.Store{Dir: release.DefaultDir(), Upstream: release.Upstream, Channel: os.Getenv("VIRGA_CHANNEL")}
}

// taken is what the run takes: the release under test and the stable one before it.
func taken(t *testing.T) pick.Run {
	t.Helper()

	r, err := pick.For(t.Context(), store(), os.Getenv("VIRGA_RELEASE"))
	if err != nil {
		t.Fatal(err)
	}

	return r
}

// takenPair is the stable release before the one under test and the one under test, which the run has to have.
func takenPair(t *testing.T) (older, newer string) {
	t.Helper()

	older, newer, err := taken(t).Pair()
	if err != nil {
		t.Fatal(err)
	}

	return older, newer
}

// testLog writes the install's progress lines to the test's log.
type testLog struct{ t *testing.T }

func (l testLog) Write(p []byte) (int, error) {
	l.t.Log(strings.TrimRight(string(p), "\n"))

	return len(p), nil
}

// oneNode creates a one-node environment on the release, deleted when the test ends.
func oneNode(t *testing.T, version string, s env.Settings) *env.Env {
	t.Helper()

	n := name(t)

	e, err := env.Create(host(t), env.Spec{Topology: oneNodeTopology(n), Release: version, Settings: s})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	return e
}

func requireAtRelease(t *testing.T, st install.Status, version string) {
	t.Helper()

	if st.Version != version || !st.Ready || len(st.Applications) == 0 {
		t.Fatalf("status %+v, want ready at %s with applications", st, version)
	}

	for app, v := range st.Applications {
		if v != version {
			t.Fatalf("application %s is at %s, the release is %s", app, v, version)
		}
	}
}

func TestInstallUpstreamIndexVerifies(t *testing.T) {
	idx, err := release.ReadVerifiedIndex(t.Context(), nil, release.Upstream, release.Root())
	if err != nil {
		t.Fatalf("ReadVerifiedIndex: %v", err)
	}

	newest, ok := idx.Newest(release.StableChannel)
	if !ok || newest == "" {
		t.Fatalf("Newest(%q) = %q, %v, want a version", release.StableChannel, newest, ok)
	}
}

func TestInstallOneNode(t *testing.T) {
	ctx := context.Background()
	s := settings(t)

	pool, _, err := host(t).EnsurePool(s.Pool)
	if err != nil {
		t.Fatalf("EnsurePool: %v", err)
	}

	before := poolConfig(t, pool)

	e := oneNode(t, testRelease(t), s)

	err = install.Nodes(ctx, e, install.Options{Store: store(), Log: testLog{t}})
	if err != nil {
		t.Fatalf("Nodes: %v", err)
	}

	st, err := install.NodeStatus(ctx, e, "node-1")
	if err != nil {
		t.Fatalf("NodeStatus: %v", err)
	}

	requireAtRelease(t, st, e.Release)

	if st.FallbackAddress != ":8445" || st.FallbackActive {
		t.Fatalf("fallback listener at %q, active %v", st.FallbackAddress, st.FallbackActive)
	}

	m := e.Machine("node-1")

	for _, step := range []func() error{
		func() error { return m.Stop(ctx, 120*time.Second) },
		func() error { return m.Snapshot("installed") },
		func() error { return m.Start(ctx) },
		func() error { return install.Ready(ctx, e, "node-1", nil) },
		func() error { return m.Stop(ctx, 120*time.Second) },
		func() error { return m.Restore("installed") },
		func() error { return m.Start(ctx) },
		// Without its TPM state the node couldn't unlock its disk and would never be ready.
		func() error { return install.Ready(ctx, e, "node-1", nil) },
	} {
		err := step()
		if err != nil {
			t.Fatalf("after the install: %v", err)
		}
	}

	_, err = env.Delete(host(t), e.Name)
	if err != nil {
		t.Fatalf("Delete: %v", err)
	}

	requireGone(t, e.Name, pool)

	if !maps.Equal(poolConfig(t, pool), before) {
		t.Fatalf("the pool's config changed")
	}
}

func TestInstallDetectsSecureBoot(t *testing.T) {
	s := settings(t)
	if !s.SecureBoot {
		t.Skip("only a host that needs VIRGA_SECUREBOOT=true can show a wrong false")
	}

	s.SecureBoot = false
	e := oneNode(t, testRelease(t), s)
	start := time.Now()

	err := install.Nodes(context.Background(), e, install.Options{Store: store(), Log: testLog{t}})
	if !errors.Is(err, install.ErrSecureBoot) {
		t.Fatalf("Nodes = %v, want ErrSecureBoot", err)
	}

	if time.Since(start) > 4*time.Minute {
		t.Fatalf("Secure Boot was noticed after %s, the agent's deadline is 5 minutes", time.Since(start))
	}
}

func TestInstallPinHoldsThePreviousStable(t *testing.T) {
	ctx := context.Background()

	previous, newer := takenPair(t)
	e := oneNode(t, previous, settings(t))

	err := install.Nodes(ctx, e, install.Options{Store: store(), Log: testLog{t}})
	if err != nil {
		t.Fatalf("Nodes: %v", err)
	}

	st, err := install.NodeStatus(ctx, e, "node-1")
	if err != nil {
		t.Fatalf("NodeStatus: %v", err)
	}

	requireAtRelease(t, st, previous)

	for app, v := range st.Applications {
		if v == newer {
			t.Fatalf("application %s is at %s, the release under test", app, newer)
		}
	}
}
