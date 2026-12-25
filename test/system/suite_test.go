//go:build system

package system

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"testing"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"
	"github.com/lxc/incus/v7/shared/cliconfig"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/env"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/install"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/release"
	"hosaka.cc/virga/substrate"
	"hosaka.cc/virga/test/pick"
	"hosaka.cc/virga/topology"
)

// suiteDir is the directory of what the runs of the tests leave on the host.
func suiteDir() string {
	return filepath.Join(os.TempDir(), "virga-system")
}

// host connects to the virga remote.
func host(t *testing.T) *substrate.Host {
	t.Helper()

	h, err := substrate.Connect()
	if err != nil {
		t.Fatal(err)
	}

	return h
}

// raw is a plain Incus client on the virga remote's default project, for checks behind the substrate's back.
func raw(t *testing.T) incus.InstanceServer {
	t.Helper()

	conf, err := cliconfig.LoadConfig("")
	if err != nil {
		t.Fatal(err)
	}

	server, err := conf.GetInstanceServer(substrate.Remote)
	if err != nil {
		t.Fatal(err)
	}

	return server.UseProject("default")
}

// name is a fresh environment name whose project is deleted when the test ends.
func name(t *testing.T) string {
	t.Helper()

	b := make([]byte, 4)
	_, _ = rand.Read(b)
	n := "sys-" + hex.EncodeToString(b)
	h := host(t)

	t.Cleanup(func() {
		err := h.DeleteProject("virga-" + n)
		if err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})

	return n
}

// bridgeIn is a bridge on the subnet's .1 with DHCP from .129 to .254.
func bridgeIn(name string, subnet netip.Prefix) substrate.Bridge {
	b := subnet.Masked().Addr().As4()
	at := func(last byte) netip.Addr { return netip.AddrFrom4([4]byte{b[0], b[1], b[2], last}) }

	return substrate.Bridge{
		Name:     name,
		Gateway:  netip.PrefixFrom(at(1), subnet.Bits()),
		DHCPFrom: at(129),
		DHCPTo:   at(254),
	}
}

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

// testRelease is the release under test: the one VIRGA_RELEASE names, else the newest on VIRGA_CHANNEL that boots.
func testRelease(t *testing.T) string {
	t.Helper()

	return taken(t).Release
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

func settings(t *testing.T) env.Settings {
	t.Helper()

	s, err := env.SettingsFromEnv()
	if err != nil {
		t.Fatal(err)
	}

	return s
}

// modules are both of Virga's modules.
func modules() []module.Module {
	return []module.Module{incusos.Module{}, cluster.Module{}}
}

// oneNodeTopology is the reference topology cut to its first node.
func oneNodeTopology(name string) *topology.Topology {
	top := topology.Reference()
	top.Name = name
	top.Nodes = top.Nodes[:1]

	return top
}

const (
	lockProfile = "virga-lock"
	holderKey   = "user.virga.holder"
)

// setHolder writes the lock's holder behind env's back.
func setHolder(t *testing.T, name, value string) {
	t.Helper()

	r := raw(t).UseProject(env.ProjectName(name))

	profile, etag, err := r.GetProfile(lockProfile)
	if err != nil {
		t.Fatalf("raw GetProfile %s: %v", lockProfile, err)
	}

	put := profile.Writable()
	put.Config[holderKey] = value

	err = r.UpdateProfile(lockProfile, put, etag)
	if err != nil {
		t.Fatalf("raw UpdateProfile %s: %v", lockProfile, err)
	}
}

func requireUnlocked(t *testing.T, name string) {
	t.Helper()

	_, _, err := raw(t).UseProject(env.ProjectName(name)).GetProfile(lockProfile)
	if !api.StatusErrorCheck(err, http.StatusNotFound) {
		t.Fatalf("the profile %s is still there: %v", lockProfile, err)
	}
}

func open(t *testing.T, name string) *env.Env {
	t.Helper()

	e, err := env.Open(host(t), name)
	if err != nil {
		t.Fatalf("Open %s: %v", name, err)
	}

	return e
}

func projectConfig(t *testing.T, name string) map[string]string {
	t.Helper()

	p, _, err := raw(t).GetProject(env.ProjectName(name))
	if err != nil {
		t.Fatalf("raw GetProject %s: %v", env.ProjectName(name), err)
	}

	return p.Config
}

func poolConfig(t *testing.T, pool string) map[string]string {
	t.Helper()

	p, _, err := raw(t).GetStoragePool(pool)
	if err != nil {
		t.Fatalf("raw GetStoragePool %s: %v", pool, err)
	}

	return p.Config
}

// requireGone checks that nothing of the environment is left on the host.
func requireGone(t *testing.T, name, pool string) {
	t.Helper()

	r := raw(t)

	_, _, err := r.GetProject(env.ProjectName(name))
	if !api.StatusErrorCheck(err, http.StatusNotFound) {
		t.Fatalf("the project %s is still there: %v", env.ProjectName(name), err)
	}

	_, _, err = r.GetNetwork(env.BridgeName(name))
	if !api.StatusErrorCheck(err, http.StatusNotFound) {
		t.Fatalf("the bridge %s is still there: %v", env.BridgeName(name), err)
	}

	volumes, err := r.GetStoragePoolVolumeNamesAllProjects(pool)
	if err != nil || len(volumes[env.ProjectName(name)]) != 0 {
		t.Fatalf("volumes left: %v, %v", volumes[env.ProjectName(name)], err)
	}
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

// step is a part of a scenario, a subtest.
type step struct {
	name string
	run  func(t *testing.T)
}

// runSteps runs each step as a subtest, in order, and stops at the first that fails.
func runSteps(t *testing.T, steps []step) {
	t.Helper()

	for _, s := range steps {
		if !t.Run(s.name, s.run) {
			t.FailNow()
		}
	}
}
