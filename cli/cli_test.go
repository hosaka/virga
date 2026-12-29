package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	osapi "github.com/lxc/incus-os/incus-osd/api"
	"github.com/lxc/incus-os/incus-osd/api/seed"
	"github.com/lxc/incus/v7/shared/api"
	incustls "github.com/lxc/incus/v7/shared/tls"

	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/internal/install"
	"hosaka.cc/virga/layer"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/topology"
)

// release is the IncusOS release lab's nodes run.
const release = "202612151427"

// What a test sets for the test binary it starts again. --detach sets its own.
const (
	virgaEnv = "VIRGA_TEST_RUN"   // set to run the command line as virga does
	shellEnv = "VIRGA_TEST_SHELL" // the address of the node to run the command line on as env shell does
)

// TestMain points the Incus client's configuration, Virga's state and its release store into a directory of the tests', so no test reaches a real remote. In a process --detach or a test started it runs that process's command line.
func TestMain(m *testing.M) {
	// It works on the configuration, the state and the fakes of the test that started it.
	if cli.Detached() || os.Getenv(virgaEnv) != "" || os.Getenv(shellEnv) != "" {
		os.Exit(runStarted())
	}

	dir, err := os.MkdirTemp("", "virga-cli-")
	if err != nil {
		panic(err)
	}

	for key, sub := range map[string]string{"INCUS_CONF": "incus", "INCUS_GLOBAL_CONF": "global", "XDG_STATE_HOME": "state", "XDG_CACHE_HOME": "cache"} {
		err = os.Setenv(key, filepath.Join(dir, sub))
		if err != nil {
			panic(err)
		}
	}

	m.Run()

	_ = os.RemoveAll(dir)
}

// runStarted runs the command line of a process --detach or a test started, cancelled by the signals virga.Run takes, and returns its exit code.
func runStarted() int {
	ctx, stop := signal.NotifyContext(context.Background(), engine.Interrupts()...)
	defer stop()

	context.AfterFunc(ctx, stop)

	node := os.Getenv(shellEnv)
	if node != "" {
		return runShell(ctx, stop, node, os.Args[1:])
	}

	return cli.Run(ctx, opsConfig(newOps(), nil), os.Args[1:], os.Stdout, os.Stderr)
}

// testBinary is the path of the test binary, for a test to start it again.
func testBinary(t *testing.T) string {
	t.Helper()

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("Executable: %v", err)
	}

	return exe
}

// process is argv to start with environ added to its environment, killed after a minute or when the test ends.
func process(t *testing.T, environ []string, argv ...string) *exec.Cmd {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	t.Cleanup(cancel)

	child := exec.CommandContext(ctx, argv[0], argv[1:]...)
	child.Env = append(os.Environ(), environ...)

	return child
}

func write(t *testing.T, path, content string) {
	t.Helper()

	err := os.MkdirAll(filepath.Dir(path), 0o700)
	if err == nil {
		err = os.WriteFile(path, []byte(content), 0o600)
	}

	if err != nil {
		t.Fatalf("writing %s: %v", path, err)
	}
}

// clientConfig writes an Incus client configuration with a new client certificate and each remote's server certificate pinned, makes it INCUS_CONF with a new XDG_STATE_HOME, and returns the client certificate.
func clientConfig(t *testing.T, config string, servers map[string]string) string {
	t.Helper()

	dir := t.TempDir()
	cert, key := fake.ClientCertificate(t)

	write(t, filepath.Join(dir, "client.crt"), cert)
	write(t, filepath.Join(dir, "client.key"), key)
	write(t, filepath.Join(dir, "config.yml"), config)

	for remote, server := range servers {
		write(t, filepath.Join(dir, "servercerts", remote+".crt"), server)
	}

	t.Setenv("INCUS_CONF", dir)
	t.Setenv("INCUS_GLOBAL_CONF", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())

	return cert
}

// lab is three fakes behind the remote lab that answer as the members of one cluster running IncusOS, node-3 offline, with the instance default/web and the pool data.
func lab(t *testing.T) []*fake.Node {
	t.Helper()

	nodes := fake.NewCluster(t, 3)
	cert := clientConfig(t, "remotes:\n  lab:\n    addr: "+nodes[0].URL()+"\n", map[string]string{"lab": nodes[0].Certificate()})

	fingerprint, err := incustls.CertFingerprintStr(nodes[0].Certificate())
	if err != nil {
		t.Fatalf("CertFingerprintStr: %v", err)
	}

	members := []api.ClusterMember{
		{ServerName: "node-1", URL: nodes[0].URL(), Status: "Online", Message: "Fully operational"},
		{ServerName: "node-2", URL: nodes[1].URL(), Status: "Online", Message: "Fully operational"},
		{ServerName: "node-3", URL: nodes[2].URL(), Status: "Offline", Message: "no heartbeat"},
	}

	members[0].Roles = []string{"database-leader"}
	members[1].Roles = []string{"database"}

	data := api.StoragePool{Name: "data", Driver: "zfs", Status: "Created"}

	for i, n := range nodes {
		s := api.Server{}
		s.APIExtensions = []string{"clustering", "instance_all_projects", "storage", "storage_volumes_all_projects"}
		s.Auth = "trusted"
		s.Config = map[string]string{"network.ovn.client_key": "PRIVATE-OVN"}
		s.Environment.ServerClustered = true
		s.Environment.ServerName = fmt.Sprintf("node-%d", i+1)
		s.Environment.ServerVersion = "7.8"
		s.Environment.CertificateFingerprint = fingerprint

		n.Handle("/1.0", s)
		n.Handle("/1.0/cluster/members", members)
		n.Handle("/1.0/certificates", []api.Certificate{})
		n.Handle("/1.0/instances", []api.Instance{{Name: "web", Project: "default", Type: "container", Location: "node-1", Status: "Running"}})
		n.HandleFunc("/1.0/storage-pools", func(r *http.Request) (int, any) {
			if r.URL.Query().Get("recursion") == "1" {
				return http.StatusOK, []api.StoragePool{data}
			}

			return http.StatusOK, []string{"/1.0/storage-pools/data"}
		})
		n.Handle("/1.0/storage-pools/data", data)
		n.Handle("/1.0/storage-pools/data/volumes", []api.StorageVolume{})

		n.Handle("/os/1.0", map[string]any{"environment": map[string]any{"os_version": release, "system_is_ready": true, "uptime": 300}})
		n.Handle("/os/1.0/system/update", osapi.SystemUpdate{Config: osapi.SystemUpdateConfig{Channel: "stable", CheckFrequency: "6h"}})
		n.Handle("/os/1.0/system/provider", osapi.SystemProvider{Config: osapi.SystemProviderConfig{
			Name:   "images",
			Config: map[string]string{"server_url": "https://images.linuxcontainers.org/os", "server_token": "PRIVATE-TOKEN"},
		}})
		n.Handle("/os/1.0/applications", []string{"/1.0/applications/incus"})
		n.Handle("/os/1.0/applications/incus", osapi.Application{State: osapi.ApplicationState{Version: release}})
		n.Handle("/os/1.0/system/storage", osapi.SystemStorage{})
		n.Handle("/os/1.0/system/security", osapi.SystemSecurity{
			Config: osapi.SystemSecurityConfig{EncryptionRecoveryKeys: []string{"RECOVERY-CONFIG"}},
			State: osapi.SystemSecurityState{
				SecureBootEnabled:    true,
				SystemStateIsTrusted: true,
				PoolRecoveryKeys:     map[string]string{"local": "RECOVERY-POOL"},
				DriveRecoveryKeys:    map[string]string{"root": "RECOVERY-DRIVE"},
			},
		})
		n.Handle("/os/1.0/system/fallback-listener", osapi.SystemFallbackListener{Config: osapi.SystemFallbackListenerConfig{
			ListenAddress:             ":8445",
			TrustedClientCertificates: []string{cert},
		}})
	}

	return nodes
}

// run runs the command line args with modules, and returns its exit code, stdout and stderr.
func run(t *testing.T, modules []module.Module, args ...string) (int, string, string) {
	t.Helper()

	return runWith(t, cli.Config{Modules: modules, Topology: topology.Reference()}, args...)
}

// runWith runs the command line args with c, and returns its exit code, stdout and stderr.
func runWith(t *testing.T, c cli.Config, args ...string) (int, string, string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	code := cli.Run(t.Context(), c, args, &stdout, &stderr)

	return code, stdout.String(), stderr.String()
}

// virga runs the command line args with both of Virga's modules and the clustered layer, as cmd/virga does.
func virga(t *testing.T, args ...string) (int, string, string) {
	t.Helper()

	return runWith(t, cli.Config{Modules: []module.Module{incusos.Module{}, cluster.Module{}}, Topology: topology.Reference(), Layers: []layer.Layer{cluster.Clustered}}, args...)
}

func TestMediaOfARemoteTheClientLacks(t *testing.T) {
	clientConfig(t, "remotes: {}\n", nil)
	t.Chdir(t.TempDir())

	code, stdout, stderr := virga(t, "incusos", "media", "node-1", "--remote", "nowhere")
	if code != 2 || !strings.Contains(stderr, "no remote nowhere") {
		t.Fatalf("media of a remote the client lacks = %d, %q, %q, want 2 naming it", code, stdout, stderr)
	}
}

// requests are the requests every fake saw.
func requests(nodes []*fake.Node) []string {
	var seen []string
	for _, n := range nodes {
		seen = append(seen, n.Requests()...)
	}

	return seen
}

func TestNeverTheDefaultRemote(t *testing.T) {
	prod := fake.NewNode(t)
	clientConfig(t, "default-remote: prod\nremotes:\n  prod:\n    addr: "+prod.URL()+"\n", map[string]string{"prod": prod.Certificate()})

	code, _, stderr := virga(t, "status")
	if code != 2 || !strings.Contains(stderr, "incus remote add virga unix://") {
		t.Fatalf("status without a virga remote = %d, %q, want 2 and how to add it", code, stderr)
	}

	if len(prod.Requests()) != 0 {
		t.Fatalf("the default remote saw %v, want nothing", prod.Requests())
	}
}

func TestEnvCreateRefusesTheNameLocal(t *testing.T) {
	code, _, stderr := virga(t, "env", "create", "local")
	if code != 2 || !strings.Contains(stderr, "can't be named local") || strings.Contains(stderr, "incus remote add virga") {
		t.Fatalf("env create local = %d, %q, want 2 and the refusal of the name before the remote is asked for", code, stderr)
	}
}

func TestMissingEnvironment(t *testing.T) {
	host := fake.NewNode(t)
	clientConfig(t, "remotes:\n  virga:\n    addr: "+host.URL()+"\n", map[string]string{"virga": host.Certificate()})

	s := api.Server{}
	s.APIExtensions = []string{"projects"}
	s.Auth = "trusted"
	host.Handle("/1.0", s)

	file := filepath.Join(t.TempDir(), "lab.json")

	for _, args := range [][]string{
		{"status", "--env", "lab"},
		{"model", "record", file, "--env", "lab"},
		{"env", "show", "lab"},
		{"env", "unlock", "lab"},
		{"env", "start", "lab"},
		{"env", "rebuild", "clustered", "lab"},
		{"env", "reinstall", "node-1", "lab"},
		{"env", "shell", "lab", "--", "true"},
		{"env", "continue", "lab"},
		{"env", "snapshot", "list", "lab"},
	} {
		code, _, stderr := virga(t, args...)
		if code != 2 || !strings.Contains(stderr, "environment lab doesn't exist") || !strings.Contains(stderr, "virga env create lab") || !strings.Contains(stderr, "virga env list") {
			t.Fatalf("%v = %d, %q, want 2 naming virga env create lab and virga env list", args, code, stderr)
		}
	}

	for _, request := range host.Requests() {
		if !strings.HasPrefix(request, "GET ") {
			t.Fatalf("the host saw %v, want GET requests alone", host.Requests())
		}
	}
}

func TestClusterAndEnvExclude(t *testing.T) {
	nodes := lab(t)

	code, _, stderr := virga(t, "status", "--cluster", "lab", "--env", "x")
	if code != 2 || !strings.Contains(stderr, "--cluster") || !strings.Contains(stderr, "--env") {
		t.Fatalf("status --cluster lab --env x = %d, %q, want 2 naming both flags", code, stderr)
	}

	if len(requests(nodes)) != 0 {
		t.Fatalf("the fakes saw %v, want nothing", requests(nodes))
	}
}

func TestUnknownRemote(t *testing.T) {
	nodes := lab(t)

	code, _, stderr := virga(t, "status", "--cluster", "nope")
	if code != 2 || !strings.Contains(stderr, "nope") {
		t.Fatalf("status --cluster nope = %d, %q, want 2 naming the remote", code, stderr)
	}

	if len(requests(nodes)) != 0 {
		t.Fatalf("the fakes saw %v, want nothing", requests(nodes))
	}
}

func TestBadFormat(t *testing.T) {
	nodes := lab(t)

	code, _, stderr := virga(t, "status", "--cluster", "lab", "--format", "xml")
	if code != 2 {
		t.Fatalf("status --format xml = %d, %q, want 2", code, stderr)
	}

	for _, format := range []string{"csv", "json", "table", "yaml", "compact"} {
		if !strings.Contains(stderr, format) {
			t.Fatalf("status --format xml says %q, want %s among the formats", stderr, format)
		}
	}

	if len(requests(nodes)) != 0 {
		t.Fatalf("the fakes saw %v, want nothing", requests(nodes))
	}
}

func TestUsageError(t *testing.T) {
	for _, args := range [][]string{{"status", "--no-such-flag"}, {"status", "extra"}, {"nope"}, {"model", "nope"}, {"model", "record"}} {
		code, _, stderr := virga(t, args...)
		if code != 2 || !strings.HasPrefix(stderr, "Error: ") || !strings.Contains(stderr, "--help") {
			t.Fatalf("%v = %d, %q, want 2 and an error naming --help", args, code, stderr)
		}
	}
}

func TestFailurePrintsTheLog(t *testing.T) {
	for _, n := range lab(t) {
		n.Stop()
	}

	code, _, stderr := virga(t, "status", "--cluster", "lab")

	log := regexp.MustCompile(`(?m)^log: (.+)$`).FindStringSubmatch(stderr)
	if code != 1 || !strings.HasPrefix(stderr, "Error: ") || log == nil {
		t.Fatalf("status with the fakes stopped = %d, %q, want 1 with the run's log", code, stderr)
	}

	_, err := os.Stat(log[1])
	if err != nil || !strings.HasPrefix(log[1], os.Getenv("XDG_STATE_HOME")) {
		t.Fatalf("the log is %s, %v, want a file under XDG_STATE_HOME", log[1], err)
	}
}

func TestModelRecord(t *testing.T) {
	lab(t)

	file := filepath.Join(t.TempDir(), "lab.json")

	code, stdout, stderr := virga(t, "model", "record", file, "--cluster", "lab")
	if code != 0 || stdout != "recorded 3 nodes of lab to "+file+"\n" {
		t.Fatalf("model record = %d, %q, %q, want 0 and what it recorded", code, stdout, stderr)
	}

	data, err := os.ReadFile(file)
	if err != nil || !strings.HasPrefix(string(data), "{\n  \"core\": {") || !strings.HasSuffix(string(data), "}\n") {
		t.Fatalf("the recorded file is %.40q, %v, want an indented document ending in a newline", data, err)
	}

	c, err := model.Load(file, module.Codec([]module.Module{incusos.Module{}, cluster.Module{}}))
	if err != nil || len(c.Members) != 3 || !slices.Equal(c.Modules(), []string{"cluster", "incusos"}) {
		t.Fatalf("Load = %v, %v, want three members and both parts", c, err)
	}
}

// readsCluster is a module that reads the cluster module's part.
type readsCluster struct{}

func (readsCluster) Name() string {
	return "reader"
}

func (readsCluster) Reads() []string {
	return []string{"cluster"}
}

func (readsCluster) Observe(context.Context, *module.Target, *model.Cluster, json.RawMessage) (any, error) {
	return nil, nil
}

func (readsCluster) DecodePart([]byte) (any, error) {
	return nil, nil
}

func (readsCluster) Checks() []model.NamedCheck {
	return nil
}

func TestMissingModule(t *testing.T) {
	nodes := lab(t)

	for _, args := range [][]string{{"status", "--cluster", "lab"}, {"--help"}} {
		code, _, stderr := run(t, []module.Module{readsCluster{}}, args...)
		if code != 2 || !strings.Contains(stderr, "cluster") {
			t.Fatalf("%v without the cluster module = %d, %q, want 2 naming it", args, code, stderr)
		}
	}

	if len(requests(nodes)) != 0 {
		t.Fatalf("the fakes saw %v, want nothing", requests(nodes))
	}
}

func TestLayersAreChecked(t *testing.T) {
	nodes := lab(t)

	twice := layer.New("clustered", layer.Installed, cluster.Bootstrap.With(cluster.BootstrapArgs{}))
	c := cli.Config{Modules: []module.Module{incusos.Module{}, cluster.Module{}}, Topology: topology.Reference(), Layers: []layer.Layer{cluster.Clustered, twice}}

	for _, args := range [][]string{{"status", "--cluster", "lab"}, {"--help"}} {
		code, stdout, stderr := runWith(t, c, args...)
		if code != 2 || stdout != "" || !strings.Contains(stderr, "clustered") {
			t.Fatalf("%v with two layers named clustered = %d, %q, %q, want 2 naming clustered and nothing on stdout", args, code, stdout, stderr)
		}
	}

	if len(requests(nodes)) != 0 {
		t.Fatalf("the fakes saw %v, want nothing", requests(nodes))
	}
}

func TestHelpIsComplete(t *testing.T) {
	paths := [][]string{
		{"status"},
		{"init"},
		{"model"},
		{"model", "record"},
		{"env"},
		{"env", "create"},
		{"env", "delete"},
		{"env", "list"},
		{"env", "show"},
		{"env", "start"},
		{"env", "stop"},
		{"env", "reinstall"},
		{"env", "shell"},
		{"env", "continue"},
		{"env", "rebuild"},
		{"env", "unlock"},
		{"env", "snapshot"},
		{"env", "snapshot", "create"},
		{"env", "snapshot", "restore"},
		{"env", "snapshot", "list"},
		{"env", "snapshot", "delete"},
		{"env", "snapshot", "prune"},
		{"release"},
		{"release", "list"},
		{"release", "fetch"},
		{"release", "delete"},
		{"cluster"},
		{"cluster", "bootstrap"},
		{"cluster", "healthy"},
		{"cluster", "join"},
		{"cluster", "poweroff"},
		{"cluster", "poweron"},
		{"incusos"},
		{"incusos", "media"},
		{"operation"},
		{"operation", "list"},
		{"operation", "show"},
		{"operation", "log"},
		{"operation", "wait"},
		{"operation", "resume"},
		{"operation", "abandon"},
		{"operation", "delete"},
	}

	for _, path := range paths {
		code, stdout, stderr := virga(t, slices.Concat(path, []string{"--help"})...)

		// The help starts with Long, then the usage with the examples.
		usage := strings.Index(stdout, "Usage:")
		exitCodes := strings.Index(stdout, "Exit codes")

		if code != 0 || exitCodes < 0 || usage < exitCodes || !strings.Contains(stdout[usage:], "Examples:") {
			t.Fatalf("%v --help = %d, %q, %q, want a description ending in the exit codes, then examples", path, code, stdout, stderr)
		}

		parent := path[:len(path)-1]
		_, listing, _ := virga(t, slices.Concat(parent, []string{"--help"})...)

		if !regexp.MustCompile(`(?m)^  ` + path[len(path)-1] + ` +\S`).MatchString(listing) {
			t.Fatalf("%v --help lists %v without its summary: %q", parent, path, listing)
		}
	}
}

func TestTheModelHasNoHardware(t *testing.T) {
	storeReleases(t)

	host := fake.NewNode(t)
	clientConfig(t, "remotes:\n  virga:\n    addr: "+host.URL()+"\n", map[string]string{"virga": host.Certificate()})

	s := api.Server{}
	s.APIExtensions = []string{"projects", "storage", "network"}
	s.Auth = "trusted"
	host.Handle("/1.0", s)
	host.Handle("/1.0/storage-pools/fast", api.StoragePool{Name: "fast", Driver: "btrfs", Status: "Created"})
	host.Handle("/1.0/networks", []string{})
	host.HandleFunc("/1.0/projects", func(*http.Request) (int, any) { return http.StatusBadRequest, "no projects today" })

	given := topology.Reference()
	given.Nodes[0].Hardware.Network = &seed.Network{SystemNetworkConfig: osapi.SystemNetworkConfig{
		Wireguard: []osapi.SystemNetworkWireguard{{Name: "wg0", PrivateKey: "PRIVATE-WIREGUARD"}},
	}}

	c := cli.Config{Modules: []module.Module{incusos.Module{}, cluster.Module{}}, Topology: given, Layers: []layer.Layer{cluster.Clustered}}

	// The host refuses the project, whose keys are what the environment would keep.
	code, _, stderr := runWith(t, c, "env", "create", "lab", "--release", "200", "--pool", "fast")
	if code != 1 || len(host.Bodies("/1.0/projects")) != 1 {
		t.Fatalf("env create = %d, %q, want 1 once the project is refused", code, stderr)
	}

	var project api.ProjectsPost

	err := json.Unmarshal([]byte(host.Bodies("/1.0/projects")[0]), &project)
	if err != nil {
		t.Fatalf("the project: %v", err)
	}

	host.Handle("/1.0/projects/virga-lab", api.Project{Name: "virga-lab", ProjectPut: project.ProjectPut})

	stored, err := topology.Parse([]byte(project.Config["user.virga.topology"]))
	if err != nil {
		t.Fatalf("the stored topology: %v", err)
	}

	recorded, err := json.Marshal(model.Cluster{Topology: stored})
	if err != nil {
		t.Fatalf("the model: %v", err)
	}

	documents := []string{string(recorded)}

	for _, format := range []string{"json", "yaml"} {
		code, stdout, stderr := runWith(t, c, "env", "show", "lab", "--format", format)
		if code != 0 {
			t.Fatalf("env show --format %s = %d, %q, want 0", format, code, stderr)
		}

		documents = append(documents, stdout)
	}

	for _, document := range documents {
		if strings.Contains(document, "PRIVATE-WIREGUARD") || strings.Contains(document, "hardware") {
			t.Fatalf("%s holds the hardware", document)
		}
	}

	if given.Nodes[0].Hardware.Network == nil {
		t.Fatal("Run took the hardware from the caller's topology")
	}
}

func TestAMistypedCommandIsSuggested(t *testing.T) {
	const want = "Error: unknown command \"ini\" for \"virga\"\n\nDid you mean this?\n\tenv\n\tinit\n\nvirga --help shows its usage\n"

	for _, args := range [][]string{{"ini"}, {"ini", "--help"}} {
		code, stdout, stderr := virga(t, args...)
		if code != 2 || stdout != "" || stderr != want {
			t.Errorf("%v = %d, %q, %q, want 2 and %q", args, code, stdout, stderr, want)
		}
	}

	code, _, stderr := virga(t, "list")
	if code != 2 || !strings.Contains(stderr, "\n\tenv\n") {
		t.Errorf("list = %d, %q, want 2 and env suggested", code, stderr)
	}
}

func TestAUsageErrorIsOneLine(t *testing.T) {
	code, _, stderr := virga(t, "status", "--bogus")
	if code != 2 || stderr != "Error: unknown flag: --bogus. virga status --help shows its usage\n" {
		t.Errorf("status --bogus = %d, %q, want 2 and one line", code, stderr)
	}
}

func TestEnvCreateFindsOnlyASettingNotGiven(t *testing.T) {
	storeReleases(t)

	for flag, want := range map[string]struct {
		project    string
		secureBoot bool
	}{
		"":                   {project: "vg-firmware-"},
		"--secureboot":       {project: "virga-lab", secureBoot: true},
		"--secureboot=false": {project: "virga-lab"},
	} {
		host := fake.NewNode(t)
		host.AsRemote(t, "projects", "storage", "network", "instance_nvram")
		host.Handle("/1.0/storage-pools/fast", api.StoragePool{Name: "fast", Driver: "btrfs", Status: "Created"})
		host.Handle("/1.0/networks", []string{})
		host.HandleFunc("/1.0/projects", func(r *http.Request) (int, any) {
			if r.Method == http.MethodGet {
				return http.StatusOK, []api.Project{}
			}

			return http.StatusBadRequest, "no projects today"
		})

		args := []string{"env", "create", "lab", "--release", "200", "--pool", "fast"}
		if flag != "" {
			args = append(args, flag)
		}

		code, _, stderr := runWith(t, cli.Config{Topology: topology.MustParse([]byte("name: lab\nnodes: [{name: node-1}]\n"))}, args...)

		bodies := host.Bodies("/1.0/projects")
		if code != 1 || len(bodies) != 1 {
			t.Fatalf("env create %s = %d, %q with %d projects, want 1 once the first is refused", flag, code, stderr, len(bodies))
		}

		var project api.ProjectsPost

		err := json.Unmarshal([]byte(bodies[0]), &project)
		if err != nil {
			t.Fatalf("the project: %v", err)
		}

		if !strings.HasPrefix(project.Name, want.project) {
			t.Errorf("env create %s made %s first, want %s", flag, project.Name, want.project)
		}

		if strings.Contains(project.Config["user.virga.host"], `"secureboot":true`) != want.secureBoot {
			t.Errorf("env create %s stores %s, want secureboot %t", flag, project.Config["user.virga.host"], want.secureBoot)
		}
	}
}

func TestEnvCreateSaysOnceHowToDelete(t *testing.T) {
	for name, tt := range map[string]struct {
		err  error
		want string
	}{
		"an error that says nothing of it": {
			errors.New("the pool is full"),
			"the pool is full. Environment lab is left as the failure left it, virga env delete lab removes it",
		},
		"the firmware's, whose own text has it": {
			fmt.Errorf("node-1: %w. Delete the environment with virga env delete lab", install.ErrSecureBoot),
			"node-1: " + install.ErrSecureBoot.Error() + ". Delete the environment with virga env delete lab",
		},
	} {
		err := cli.HowToDelete(tt.err, "lab")
		if !errors.Is(err, tt.err) || err.Error() != tt.want {
			t.Errorf("%s: howToDelete = %q, want %q", name, err, tt.want)
		}
	}
}

func TestNoVirgaRemote(t *testing.T) {
	const (
		add   = "Error: the Incus client has no remote named virga, the only server Virga builds virtual clusters on. Add it once with:\n\n    incus remote add virga unix://\n"
		named = "\nA real cluster needs no such remote. --cluster <remote> names its own\n"
	)

	clientConfig(t, "remotes: {}\n", nil)

	file := filepath.Join(t.TempDir(), "lab.json")

	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"env", "list"}, add},
		{[]string{"env", "show"}, add},
		{[]string{"env", "start"}, add},
		{[]string{"status"}, add + named},
		{[]string{"cluster", "healthy"}, add + named},
		{[]string{"cluster", "remove", "node-1"}, add + named},
		{[]string{"model", "record", file}, add + named},
	} {
		code, stdout, stderr := virga(t, tc.args...)
		if code != 2 || stdout != "" || stderr != tc.want {
			t.Errorf("%v with no virga remote = %d, %q, %q, want 2 and\n%s", tc.args, code, stdout, stderr, tc.want)
		}
	}
}
