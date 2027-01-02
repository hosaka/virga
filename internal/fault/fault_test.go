package fault_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/internal/fault"
	"hosaka.cc/virga/internal/install"
	"hosaka.cc/virga/internal/release"
	"hosaka.cc/virga/internal/substrate"
	"hosaka.cc/virga/module"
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

// seeder is a module that gives the interface of its name for each node.
type seeder struct{ module.Module }

func (seeder) Seeds(*topology.Topology, string) module.Seeds {
	return module.Seeds{Interfaces: []string{"lan"}}
}

func TestReinstallRefusesAnotherInterface(t *testing.T) {
	// No project, so a reinstall that reached one would panic.
	e := &env.Env{Name: "lab", Topology: topology.Reference(), Interface: "uplink"}

	err := fault.Reinstall(t.Context(), e, "node-1", install.Options{Modules: []module.Module{seeder{}}})

	want := "node-1 would be installed with the interface lan, and the environment's nodes have uplink. Build the environment again"
	if err == nil || err.Error() != want {
		t.Fatalf("Reinstall(node-1) = %v, want %s", err, want)
	}
}

// roundTripFunc is a function as an http.RoundTripper.
type roundTripFunc func(r *http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

// updated is the environment lab, recorded at release 100, on a fake host whose machines run, with every node answered by one fake node, others, at release 200.
func updated(t *testing.T) (e *env.Env, host, others *fake.Node, o install.Options) {
	t.Helper()

	host, others = fake.NewNode(t), fake.NewNode(t)

	host.Handle("/1.0", api.Server{ServerUntrusted: api.ServerUntrusted{APIExtensions: []string{"projects"}, Auth: "trusted"}})
	host.HandleFunc("/1.0/projects/lab", func(*http.Request) (int, any) {
		return http.StatusOK, api.Project{Name: "lab", ProjectPut: api.ProjectPut{Config: map[string]string{substrate.OwnedKey: "true"}}}
	})

	for _, node := range []string{"node-1", "node-2"} {
		host.Handle("/1.0/instances/"+node+"/state", api.InstanceState{Status: api.Running.String(), StatusCode: api.Running})
	}

	others.Handle("/os/1.0", map[string]any{"environment": map[string]any{"os_version": "200", "system_is_ready": true}})

	dir := t.TempDir()
	cert, key := fake.ClientCertificate(t)

	for file, content := range map[string]string{
		"config.yml":            "remotes:\n  virga:\n    addr: " + host.URL() + "\n",
		"client.crt":            cert,
		"client.key":            key,
		"servercerts/virga.crt": host.Certificate(),
	} {
		path := filepath.Join(dir, file)

		err := os.MkdirAll(filepath.Dir(path), 0o700)
		if err != nil {
			t.Fatal(err)
		}

		err = os.WriteFile(path, []byte(content), 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}

	t.Setenv("INCUS_CONF", dir)
	t.Setenv("INCUS_GLOBAL_CONF", t.TempDir())

	h, err := substrate.Connect()
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}

	project, err := h.OpenProject("lab")
	if err != nil {
		t.Fatalf("OpenProject: %v", err)
	}

	// An upstream that lists no release, so an install fails once it has asked for its own.
	upstream := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(upstream.Close)

	e = &env.Env{
		Name:              "lab",
		Topology:          topology.Reference(),
		Release:           "100",
		Interface:         "uplink",
		Subnet:            netip.MustParsePrefix("127.0.0.0/24"),
		ClientCertificate: []byte(cert),
		ClientKey:         []byte(key),
		Project:           project,
	}

	o = install.Options{
		Store: &release.Store{Dir: t.TempDir(), Upstream: upstream.URL},
		Wrap: func(next http.RoundTripper) http.RoundTripper {
			return roundTripFunc(func(r *http.Request) (*http.Response, error) {
				r = r.Clone(r.Context())
				r.URL.Host = others.Addr()

				return next.RoundTrip(r)
			})
		},
	}

	return e, host, others, o
}

func TestReinstallTakesTheOthersRelease(t *testing.T) {
	e, host, _, o := updated(t)

	err := fault.Reinstall(t.Context(), e, "node-3", o)
	if err == nil || !strings.Contains(err.Error(), "release 200 isn't in the store") {
		t.Fatalf("Reinstall(node-3) = %v, want the install to fail for want of release 200", err)
	}

	if e.Release != "200" {
		t.Fatalf("the environment's release is %s after the reinstall, want 200", e.Release)
	}

	puts := host.Bodies("/1.0/projects/lab")
	if len(puts) != 1 || !strings.Contains(puts[0], `"user.virga.release":"200"`) {
		t.Fatalf("the project got %q, want one PUT with user.virga.release at 200", puts)
	}
}

func TestReinstallRefusedChangesNothing(t *testing.T) {
	e, host, others, o := updated(t)

	var asked atomic.Int64

	// Every answer names another release, so the two nodes that run differ.
	others.HandleFunc("/os/1.0", func(*http.Request) (int, any) {
		version := strconv.FormatInt(200+asked.Add(1), 10)

		return http.StatusOK, map[string]any{"environment": map[string]any{"os_version": version, "system_is_ready": true}}
	})

	err := fault.Reinstall(t.Context(), e, "node-3", o)
	if !errors.Is(err, install.ErrReleasesDiffer) {
		t.Fatalf("Reinstall(node-3) = %v, want ErrReleasesDiffer", err)
	}

	puts := host.Bodies("/1.0/projects/lab")
	if e.Release != "100" || len(puts) != 0 {
		t.Fatalf("the refused reinstall left the release at %s and the project with %q, want 100 and no PUT", e.Release, puts)
	}
}
