package suite

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"testing"
	"time"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"
	"github.com/lxc/incus/v7/shared/cliconfig"

	"hosaka.cc/virga"
	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/install"
	"hosaka.cc/virga/internal/release"
	"hosaka.cc/virga/internal/substrate"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/test/pick"
	"hosaka.cc/virga/topology"
)

// mainRan is whether Main ran, which keeps the tests' state apart from the user's.
var mainRan bool

// own is this process's place, nil until a test takes one. The reference holds it until the process exits.
var own *place

// Main runs a package's tests and exits. A process that --detach started is Virga itself with the setup detached, nil for a package that starts none.
func Main(m *testing.M, detached *virga.Setup) {
	os.Exit(run(m, detached)) //nolint:revive // Main is the test binary's main.
}

// run is Main but for the exit, and returns the exit code.
func run(m *testing.M, detached *virga.Setup) int {
	if cli.Detached() {
		if detached == nil {
			fmt.Fprintln(os.Stderr, "this package's tests start no detached run, give suite.Main its setup")

			return 1
		}

		virga.Run(*detached)
	}

	// For a test that needs no environment. Taking a place sets the place's own.
	err := useState(0)
	if err != nil {
		panic(err)
	}

	mainRan = true

	code := m.Run()

	if code == 0 && keptUsed {
		err = stopOwn()
		if err != nil {
			fmt.Fprintf(os.Stderr, "stopping environment %s: %v\n", keptIn(own.number), err)
		}
	}

	return code
}

// Alone takes the whole host for this process until it exits, and gives back the place it had.
func Alone(t *testing.T) {
	t.Helper()

	if own != nil {
		err := errors.Join(own.release(), useState(0))
		own = nil

		if err != nil {
			t.Fatal(err)
		}
	}

	takePlace(t, true)
}

// needPlace takes this process's place, unless it has one.
func needPlace(t *testing.T) {
	t.Helper()

	if own == nil {
		takePlace(t, false)
	}
}

// takePlace waits for a place, makes it this process's and stops the machines a failed run left.
func takePlace(t *testing.T, alone bool) {
	t.Helper()

	if !mainRan {
		t.Fatal("suite.Main didn't run, call it in this package's TestMain")
	}

	n, err := envs()
	if err != nil {
		t.Fatal(err)
	}

	c := claim{dir: suiteDir(), envs: n, alone: alone, holder: holder(), waiting: func(line string) { t.Log(line) }}

	deadline, ok := t.Deadline()
	if ok {
		// So a test that waited has the time to delete its environment.
		c.giveUp = time.Now().Add(time.Until(deadline) / 2)
	}

	p, err := c.take()
	if err != nil {
		t.Fatal(err)
	}

	// The stops log a run each, which a test that looks for its own mustn't find, so the place's state comes after them.
	err = stopLeft(c, p.number)
	if err == nil {
		err = useState(p.number)
	}

	if err != nil {
		t.Fatal(errors.Join(err, p.release()))
	}

	own = p
}

// holder names this process to those that wait for its place, by its package's path under test/system and its pid.
func holder() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return fmt.Sprintf("pid %d", os.Getpid())
	}

	path := strings.TrimPrefix(strings.TrimSuffix(info.Path, ".test"), info.Main.Path+"/")

	return fmt.Sprintf("%s (pid %d)", strings.TrimPrefix(path, "test/system/"), os.Getpid())
}

// suiteDir is the directory of what the runs of the tests leave on the host.
func suiteDir() string {
	return filepath.Join(os.TempDir(), "virga-system")
}

// useState gives this process the state directory of the place number, 0 for a process in no place.
func useState(number int) error {
	return os.Setenv("XDG_STATE_HOME", filepath.Join(suiteDir(), "state", strconv.Itoa(number)))
}

// Host connects to the virga remote.
func Host(t *testing.T) *substrate.Host {
	t.Helper()

	h, err := substrate.Connect()
	if err != nil {
		t.Fatal(err)
	}

	return h
}

// Raw is a plain Incus client on the virga remote's default project, for checks behind the substrate's back.
func Raw(t *testing.T) incus.InstanceServer {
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

// Name is a fresh environment name whose project is deleted when the test ends. It takes the process's place.
func Name(t *testing.T) string {
	t.Helper()

	needPlace(t)

	b := make([]byte, 4)
	_, _ = rand.Read(b)
	n := "sys-" + hex.EncodeToString(b)
	h := Host(t)

	t.Cleanup(func() {
		err := h.DeleteProject("virga-" + n)
		if err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})

	return n
}

// BridgeIn is a bridge on the subnet's .1 with DHCP from .129 to .254.
func BridgeIn(name string, subnet netip.Prefix) substrate.Bridge {
	b := subnet.Masked().Addr().As4()
	at := func(last byte) netip.Addr { return netip.AddrFrom4([4]byte{b[0], b[1], b[2], last}) }

	return substrate.Bridge{
		Name:     name,
		Gateway:  netip.PrefixFrom(at(1), subnet.Bits()),
		DHCPFrom: at(129),
		DHCPTo:   at(254),
	}
}

// Store is the user's release store on the channel VIRGA_CHANNEL names.
func Store() *release.Store {
	return &release.Store{Dir: release.DefaultDir(), Upstream: release.Upstream, Channel: os.Getenv("VIRGA_CHANNEL")}
}

// taken is what the run takes: the release under test and the stable one before it.
func taken(t *testing.T) pick.Run {
	t.Helper()

	r, err := pick.For(t.Context(), Store(), os.Getenv("VIRGA_RELEASE"))
	if err != nil {
		t.Fatal(err)
	}

	return r
}

// Release is the release under test: the one VIRGA_RELEASE names, else the newest on VIRGA_CHANNEL that boots.
func Release(t *testing.T) string {
	t.Helper()

	return taken(t).Release
}

// Pair is the stable release before the one under test and the one under test, which the run has to have.
func Pair(t *testing.T) (older, newer string) {
	t.Helper()

	older, newer, err := taken(t).Pair()
	if err != nil {
		t.Fatal(err)
	}

	return older, newer
}

// Settings are the host settings the run's variables give.
func Settings(t *testing.T) env.Settings {
	t.Helper()

	s, err := env.SettingsFromEnv()
	if err != nil {
		t.Fatal(err)
	}

	return s
}

// Modules are both of Virga's modules.
func Modules() []module.Module {
	return []module.Module{incusos.Module{}, cluster.Module{}}
}

// OneNodeTopology is the reference topology cut to its first node.
func OneNodeTopology(name string) *topology.Topology {
	top := topology.Reference()
	top.Name = name
	top.Nodes = top.Nodes[:1]

	return top
}

// The profile that locks an environment, and the key in it that says who holds the lock.
const (
	LockProfile = "virga-lock"
	HolderKey   = "user.virga.holder"
)

// SetHolder writes the lock's holder behind env's back.
func SetHolder(t *testing.T, name, value string) {
	t.Helper()

	r := Raw(t).UseProject(env.ProjectName(name))

	profile, etag, err := r.GetProfile(LockProfile)
	if err != nil {
		t.Fatalf("raw GetProfile %s: %v", LockProfile, err)
	}

	put := profile.Writable()
	put.Config[HolderKey] = value

	err = r.UpdateProfile(LockProfile, put, etag)
	if err != nil {
		t.Fatalf("raw UpdateProfile %s: %v", LockProfile, err)
	}
}

// RequireUnlocked checks behind env's back that nobody holds the environment's lock.
func RequireUnlocked(t *testing.T, name string) {
	t.Helper()

	_, _, err := Raw(t).UseProject(env.ProjectName(name)).GetProfile(LockProfile)
	if !api.StatusErrorCheck(err, http.StatusNotFound) {
		t.Fatalf("the profile %s is still there: %v", LockProfile, err)
	}
}

// Open opens the environment.
func Open(t *testing.T, name string) *env.Env {
	t.Helper()

	e, err := env.Open(Host(t), name)
	if err != nil {
		t.Fatalf("Open %s: %v", name, err)
	}

	return e
}

// ProjectConfig is the configuration of the environment's project, read behind env's back.
func ProjectConfig(t *testing.T, name string) map[string]string {
	t.Helper()

	p, _, err := Raw(t).GetProject(env.ProjectName(name))
	if err != nil {
		t.Fatalf("raw GetProject %s: %v", env.ProjectName(name), err)
	}

	return p.Config
}

// PoolConfig is the pool's configuration, read behind env's back.
func PoolConfig(t *testing.T, pool string) map[string]string {
	t.Helper()

	p, _, err := Raw(t).GetStoragePool(pool)
	if err != nil {
		t.Fatalf("raw GetStoragePool %s: %v", pool, err)
	}

	return p.Config
}

// RequireGone checks that nothing of the environment is left on the host.
func RequireGone(t *testing.T, name, pool string) {
	t.Helper()

	r := Raw(t)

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

// RequireAtRelease checks that the node is ready and that it and each of its applications are at the version.
func RequireAtRelease(t *testing.T, st install.Status, version string) {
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

// Step is a part of a scenario, a subtest.
type Step struct {
	Name string
	Run  func(t *testing.T)
}

// RunSteps runs each step as a subtest, in order, and stops at the first that fails.
func RunSteps(t *testing.T, steps []Step) {
	t.Helper()

	for _, s := range steps {
		if !t.Run(s.Name, s.Run) {
			t.FailNow()
		}
	}
}
