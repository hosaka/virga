package incusos_test

import (
	"bytes"
	"encoding/json"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	osapi "github.com/lxc/incus-os/incus-osd/api"
	"github.com/lxc/incus-os/incus-osd/api/images"

	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

// The drives of a node phase 1 installed.
const (
	rootDrive = "scsi-0QEMU_QEMU_HARDDISK_incus_root"
	dataDrive = "scsi-0QEMU_QEMU_HARDDISK_incus_data"
	localPart = "/dev/disk/by-id/" + rootDrive + "-part11"
)

// installedRoot is what GET /1.0 answers on a node phase 1 installed.
var installedRoot = map[string]any{"environment": map[string]any{
	"os_version":      release,
	"os_version_next": "",
	"system_is_ready": true,
	"uptime":          300,
}}

// newTarget is a target with a new client certificate, which verifies no server.
func newTarget(t *testing.T, virtual bool) *module.Target {
	t.Helper()

	cert, key := fake.ClientCertificate(t)

	return &module.Target{Name: "test", Virtual: virtual, ClientCertificate: cert, ClientKey: key, Insecure: true}
}

// indexServer is an images server, which serves a signed index at /os/index.sjson until the test ends.
type indexServer struct {
	*httptest.Server

	requests atomic.Int32
	files    map[string][]byte // by path under /os/
}

// serveIndex is an images server whose index lists updates, newest first.
func serveIndex(t *testing.T, updates ...images.UpdateFull) *indexServer {
	t.Helper()

	return serveSigned(t, fake.SignedIndex(t, images.Index{Format: "1.0", Updates: updates}))
}

// serveSigned is an images server whose index.sjson is signed.
func serveSigned(t *testing.T, signed []byte) *indexServer {
	t.Helper()

	s := &indexServer{}
	s.Server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.requests.Add(1)

		file, ok := s.files[strings.TrimPrefix(r.URL.Path, "/os/")]
		if ok {
			_, _ = w.Write(file)

			return
		}

		if r.URL.Path != "/os/index.sjson" {
			http.NotFound(w, r)

			return
		}

		_, _ = w.Write(signed)
	}))
	_ = s.Listener.Close()
	s.Listener = fake.Listen(t)

	s.Start()
	t.Cleanup(s.Close)

	return s
}

// serverURL is what a provider names as the server's server_url.
func (s *indexServer) serverURL() string {
	return s.URL + "/os"
}

// releaseOn is an index's entry for version on channels.
func releaseOn(version string, channels ...string) images.UpdateFull {
	return images.UpdateFull{Update: images.Update{Version: version, Channels: channels}}
}

// provider is a provider named name with server_url url, and a token.
func provider(name, url string) osapi.SystemProvider {
	return osapi.SystemProvider{Config: osapi.SystemProviderConfig{
		Name:   name,
		Config: map[string]string{"server_url": url, "server_token": "PRIVATE"},
	}}
}

// installedAPI is what GET answers at each path of the IncusOS API of a node phase 1 installed, its provider an images server of its own and its fallback listener trusting target's certificate.
func installedAPI(t *testing.T, target *module.Target) map[string]any {
	t.Helper()

	return map[string]any{
		"/os/1.0":                    installedRoot,
		"/os/1.0/system/update":      osapi.SystemUpdate{Config: osapi.SystemUpdateConfig{Channel: "virga-pinned", CheckFrequency: "never"}},
		"/os/1.0/system/provider":    provider("images", serveIndex(t, releaseOn(release, "stable")).serverURL()),
		"/os/1.0/applications":       []string{"/1.0/applications/incus"},
		"/os/1.0/applications/incus": osapi.Application{State: osapi.ApplicationState{Version: release}},
		"/os/1.0/system/storage": osapi.SystemStorage{
			Config: osapi.SystemStorageConfig{Pools: []osapi.SystemStoragePool{{Name: "local", Type: "zfs-raid0", Devices: []string{localPart}}}},
			State:  osapi.SystemStorageState{Drives: []osapi.SystemStorageDrive{{ID: rootDrive, Boot: true, MemberPool: "local"}, {ID: dataDrive}}},
		},
		"/os/1.0/system/security": osapi.SystemSecurity{
			Config: osapi.SystemSecurityConfig{EncryptionRecoveryKeys: []string{"RECOVERY-CONFIG"}},
			State: osapi.SystemSecurityState{
				SecureBootEnabled: true,
				TPMStatus:         osapi.TPMStatusSWTPM,
				SystemStateStatus: "using swtpm, incus-agent is/was fully enabled",
				PoolRecoveryKeys:  map[string]string{"local": "RECOVERY-POOL"},
				DriveRecoveryKeys: map[string]string{"root": "RECOVERY-DRIVE"},
			},
		},
		"/os/1.0/system/fallback-listener": osapi.SystemFallbackListener{Config: osapi.SystemFallbackListenerConfig{
			ListenAddress:             ":8445",
			TrustedClientCertificates: []string{target.ClientCertificate},
		}},
	}
}

// installedNode answers every endpoint as a node phase 1 installed.
func installedNode(t *testing.T, target *module.Target) *fake.Node {
	t.Helper()

	n := fake.NewNode(t)
	for path, metadata := range installedAPI(t, target) {
		n.Handle(path, metadata)
	}

	return n
}

// observe sets the part incusos observes on c through target, and returns it.
func observe(t *testing.T, target *module.Target, c *model.Cluster) *incusos.State {
	t.Helper()

	part, err := incusos.Module{}.Observe(t.Context(), target, c, nil)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	c.SetPart("incusos", part)

	return incusos.From(c)
}

// offersRead has an update read into c, through target, what the images providers of its nodes offer, and returns it.
func offersRead(t *testing.T, target *module.Target, c *model.Cluster) []incusos.Offer {
	t.Helper()

	err := incusos.Update.With(incusos.UpdateArgs{}).Observe(t.Context(), target, c)
	if err != nil {
		t.Fatalf("the update's Observe: %v", err)
	}

	return incusos.From(c).Offers
}

// observed is the model of node-1 at address, observed through target.
func observed(t *testing.T, target *module.Target, address string) *model.Cluster {
	t.Helper()

	c := model.New()
	c.Nodes["node-1"] = model.Node{Address: address}
	observe(t, target, c)

	return c
}

// fixture is the model of node-1 as phase 1 installed it, on a virtual cluster.
func fixture(t *testing.T) *model.Cluster {
	t.Helper()

	target := newTarget(t, true)

	return observed(t, target, installedNode(t, target).Addr())
}

// shorten bounds reaching a server by dial and request for the test.
func shorten(t *testing.T, dial, request time.Duration) {
	t.Helper()

	savedDial, savedRequest := module.DialTimeout, module.RequestTimeout
	module.DialTimeout, module.RequestTimeout = dial, request

	t.Cleanup(func() {
		module.DialTimeout, module.RequestTimeout = savedDial, savedRequest
	})
}

func TestObserveInstalledNode(t *testing.T) {
	target := newTarget(t, true)
	node, mirror := installedNode(t, target), serveIndex(t)
	node.Handle("/os/1.0/system/provider", provider("images", mirror.serverURL()))
	c := observed(t, target, node.Addr())

	fingerprint, err := target.Fingerprint()
	if err != nil {
		t.Fatalf("Fingerprint: %v", err)
	}

	s := incusos.From(c)
	if !s.Virtual || s.ClientFingerprint != fingerprint {
		t.Fatalf("the state is virtual %t with client %q, want virtual with %q", s.Virtual, s.ClientFingerprint, fingerprint)
	}

	got := s.Nodes["node-1"]
	want := incusos.Node{
		Route:        incusos.RouteDirect,
		Release:      release,
		Ready:        true,
		Uptime:       300,
		Booted:       got.Booted, // TestObserveBooted checks it
		BootSpread:   got.BootSpread,
		Update:       incusos.Updates{Channel: "virga-pinned", CheckFrequency: "never"},
		Provider:     incusos.Provider{Name: "images", Config: map[string]string{"server_url": mirror.serverURL()}},
		Applications: map[string]incusos.Application{"incus": {Version: release}},
		Drives:       []incusos.Drive{{ID: rootDrive, Boot: true, MemberPool: "local"}, {ID: dataDrive}},
		Pools:        []incusos.Pool{{Name: "local", Type: "zfs-raid0", Drives: []string{localPart}}},
		Security:     incusos.Security{SecureBoot: true, TPM: "swtpm", Status: "using swtpm, incus-agent is/was fully enabled"},
		Fallback:     incusos.Fallback{Address: ":8445", Trusted: []string{fingerprint}},
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("node-1 is\n%+v\nwant\n%+v", got, want)
	}

	data, err := json.Marshal(s)
	if err != nil || bytes.Contains(data, []byte("RECOVERY")) || bytes.Contains(data, []byte("PRIVATE")) {
		t.Fatalf("the part marshals to %s, %v, want no recovery key and no token", data, err)
	}
}

func TestObserveReadsNoIndex(t *testing.T) {
	mirror := serveIndex(t, releaseOn(release, "stable"))

	for _, virtual := range []bool{true, false} {
		target := newTarget(t, virtual)
		node := installedNode(t, target)
		node.Handle("/os/1.0/system/provider", provider("images", mirror.serverURL()))
		node.Handle("/os/1.0/system/update", osapi.SystemUpdate{Config: osapi.SystemUpdateConfig{Channel: "stable"}})

		s := incusos.From(observed(t, target, node.Addr()))
		if s.Nodes["node-1"].Unread != "" || len(s.Offers) != 0 || mirror.requests.Load() != 0 {
			t.Fatalf("on a target that is virtual %t the part is %+v and the index server got %d requests, want node-1 read, no offer and no request", virtual, s, mirror.requests.Load())
		}
	}
}

func TestObserveReadsACheckInProgress(t *testing.T) {
	target := newTarget(t, true)
	node := installedNode(t, target)

	silent := incusos.From(observed(t, target, node.Addr())).Nodes["node-1"]
	if silent.Update.InProgress != nil {
		t.Fatalf("a node that doesn't report in_progress has it %t, want unset", *silent.Update.InProgress)
	}

	node.Handle("/os/1.0/system/update", map[string]any{"state": map[string]any{"status": "Checking for OS updates", "in_progress": true, "os_status": "update_pending"}})

	n := incusos.From(observed(t, target, node.Addr())).Nodes["node-1"]
	if n.Update.InProgress == nil || !*n.Update.InProgress || n.Update.OSStatus != "update_pending" || n.Update.Status != "Checking for OS updates" {
		t.Fatalf("node-1's update is %+v, want in_progress true, os_status update_pending and the status", n.Update)
	}
}

func TestObserveACheckThatEndsBetweenItsReads(t *testing.T) {
	const next = "202612200000"

	target := newTarget(t, true)
	node := installedNode(t, target)
	node.Handle("/os/1.0/system/provider", provider("images", serveIndex(t, releaseOn(next, "virga-pinned")).serverURL()))

	c := observed(t, target, node.Addr())
	c.Members["node-1"] = model.Member{Status: model.Online}
	offersRead(t, target, c)

	wait := waitOf(t, updatePlan(c, incusos.UpdateArgs{StageOnly: true}, nil), "node-1 staged "+next)

	// The check stages next and ends as its state is read.
	node.HandleFunc("/os/1.0/system/update", func(*http.Request) (int, any) {
		node.Handle("/os/1.0", map[string]any{"environment": map[string]any{"os_version": release, "os_version_next": next, "system_is_ready": true, "uptime": 300}})

		return http.StatusOK, osapi.SystemUpdate{
			Config: osapi.SystemUpdateConfig{Channel: "virga-pinned"},
			State:  osapi.SystemUpdateState{LastCheck: time.Now(), Status: "IncusOS has been updated to version " + next},
		}
	})
	observe(t, target, c)

	requireHolds(t, "with the check ended during the read, the wait", wait.Check(c))
}

func TestObserveBooted(t *testing.T) {
	target := newTarget(t, true)
	node := installedNode(t, target)
	node.Handle("/os/1.0", map[string]any{"environment": map[string]any{"os_version": release, "uptime": 100}})

	n := incusos.From(observed(t, target, node.Addr())).Nodes["node-1"]
	want := time.Now().Add(-100 * time.Second)

	if n.Booted.Sub(want).Abs() > 5*time.Second || n.Booted.Location() != time.UTC || n.Booted.Nanosecond() != 0 {
		t.Fatalf("with an uptime of 100 s node-1 booted at %s, want %s to the second, in UTC", n.Booted, want)
	}

	// The fake answers within a second or so, and the uptime is truncated to one.
	if n.BootSpread < 2 || n.BootSpread > 5 {
		t.Fatalf("node-1's boot spreads over %ds, want its round trip up to the second and a second, 2s or a few more", n.BootSpread)
	}

	shorten(t, time.Second, time.Second)

	for what, tc := range map[string]struct {
		journal func(r *http.Request) (int, any)
		id      string
	}{
		"gives an entry": {func(r *http.Request) (int, any) {
			if r.URL.RawQuery != "boot=0&entries=1" {
				return http.StatusBadRequest, r.URL.RawQuery
			}

			return http.StatusOK, []map[string]any{{"_BOOT_ID": "aaaa", "MESSAGE": "started", "_PID": nil}}
		}, "aaaa"},
		"has no entry":  {func(*http.Request) (int, any) { return http.StatusOK, []map[string]any{} }, ""},
		"can't be read": {func(*http.Request) (int, any) { return http.StatusInternalServerError, "boom" }, ""},
		"never answers": {func(r *http.Request) (int, any) {
			<-r.Context().Done()

			return http.StatusOK, nil
		}, ""},
	} {
		node.HandleFunc("/os/1.0/debug/log", tc.journal)

		n := incusos.From(observed(t, target, node.Addr())).Nodes["node-1"]
		if n.BootID != tc.id || n.Unread != "" || n.Route != incusos.RouteDirect || n.Release != release || len(n.Fallback.Trusted) != 1 {
			t.Fatalf("with a journal that %s node-1 is %+v, want it read with the boot id %q", what, n, tc.id)
		}
	}
}

func TestObserveKeeps(t *testing.T) {
	target := newTarget(t, true)
	c := model.New()
	c.Nodes["node-1"] = model.Node{Address: installedNode(t, target).Addr()}

	part, err := incusos.Module{}.Observe(t.Context(), target, c, json.RawMessage(`{"pools":[{"node":"node-1","drive":"data","pool":"data"}]}`))
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	c.SetPart("incusos", part)

	want := incusos.Kept{Pools: []incusos.KeptPool{{Node: "node-1", Drive: "data", Pool: "data"}}}
	if !reflect.DeepEqual(incusos.From(c).Kept, want) {
		t.Fatalf("the part keeps %+v, want %+v", incusos.From(c).Kept, want)
	}

	_, err = incusos.Module{}.Observe(t.Context(), target, c, json.RawMessage("{"))
	if err == nil || !strings.Contains(err.Error(), "kept") {
		t.Fatalf("Observe with a kept document that doesn't parse = %v, want an error about what incusos kept", err)
	}
}

func TestObserveUnreadNode(t *testing.T) {
	shorten(t, 200*time.Millisecond, time.Second)

	target := newTarget(t, true)
	addresses := map[string]string{"node-2": fake.Stalled(t)}

	// Incus forwarding a request to a paused member never answers either.
	for _, name := range []string{"node-1", "node-3"} {
		n := installedNode(t, target)
		n.HandleFunc("/os/1.0", func(r *http.Request) (int, any) {
			if r.URL.Query().Has("target") {
				<-r.Context().Done()

				return http.StatusGatewayTimeout, "timed out"
			}

			return http.StatusOK, installedRoot
		})

		addresses[name] = n.Addr()
	}

	c := model.New()
	for name, address := range addresses {
		c.Nodes[name] = model.Node{Address: address}
		c.Members[name] = model.Member{Address: address, Status: model.Online}
	}

	start := time.Now()
	s := observe(t, target, c)
	took := time.Since(start)

	if took > 5*time.Second {
		t.Fatalf("Observe took %s, want under 5 s", took)
	}

	reason := s.Nodes["node-2"].Unread
	if !strings.Contains(reason, "direct") || !strings.Contains(reason, "the read took over 1s") || strings.Contains(reason, "\n") {
		t.Fatalf("node-2 is unread %q, want the direct route's reason and the read's deadline, on one line", reason)
	}

	for _, name := range []string{"node-1", "node-3"} {
		n := s.Nodes[name]
		if n.Unread != "" || !n.Ready {
			t.Fatalf("%s is unread %q and ready %t, want it read and ready", name, n.Unread, n.Ready)
		}
	}
}

func TestObserveThroughMember(t *testing.T) {
	readThroughMember(t, model.Online)
}

func TestObserveThroughABlockedMember(t *testing.T) {
	readThroughMember(t, model.Blocked)
}

// readThroughMember checks that node-1, its own address stalled, is read whole through node-2, a member whose status is status.
func readThroughMember(t *testing.T, status model.MemberStatus) {
	t.Helper()
	shorten(t, 200*time.Millisecond, time.Second)

	target := newTarget(t, true)
	stalled, member := fake.Stalled(t), installedNode(t, target).Addr()

	c := model.New()
	c.Nodes["node-1"] = model.Node{Address: stalled}
	c.Members["node-1"] = model.Member{Address: stalled, Status: model.Online}
	c.Nodes["node-2"] = model.Node{Address: member}
	c.Members["node-2"] = model.Member{Address: member, Status: status}

	s := observe(t, target, c)

	// node-2 answers every request for node-1 with its own state, the two boot times maybe a second apart.
	want := s.Nodes["node-2"]
	want.Route = incusos.RouteMember
	want.Booted, want.BootSpread = s.Nodes["node-1"].Booted, s.Nodes["node-1"].BootSpread

	if !reflect.DeepEqual(s.Nodes["node-1"], want) {
		t.Fatalf("with node-2 %s node-1 is\n%+v\nwant it read whole by the member route\n%+v", status, s.Nodes["node-1"], want)
	}
}

func TestAnEvacuatedMemberIsARoute(t *testing.T) {
	c := model.New()
	for name, status := range map[string]model.MemberStatus{
		"node-1": model.Online,
		"node-2": model.Evacuated,
		"node-3": model.Offline,
		"node-4": model.Online,
		"node-5": model.Restoring,
		"node-6": model.Blocked,
		"node-7": model.Evacuating,
	} {
		c.Nodes[name] = model.Node{Address: name + ":8443"}
		c.Members[name] = model.Member{Address: name + ":8443", Status: status}
	}

	got := incusos.EndpointOf(newTarget(t, true), c, "node-1")
	requireNames(t, "members tried before the fallback listener", got.Via, []string{"node-4:8443", "node-6:8443"})
	requireNames(t, "members tried after it", got.ViaMaintenance, []string{"node-2:8443", "node-5:8443", "node-7:8443"})

	// A reboot of the one member this machine can dial, which is what answers for the others.
	target := newTarget(t, false)
	dialled, gone := installedNode(t, target), fake.NewNode(t)
	dialled.Handle("/os/1.0/system/fallback-listener", osapi.SystemFallbackListener{})
	gone.Stop()

	// live is the cluster as observed with node-2, the member dialled, in status.
	live := func(status model.MemberStatus) *model.Cluster {
		c := recorded(t, "clustered.json")
		for name, address := range map[string]string{"node-1": gone.Addr(), "node-2": dialled.Addr(), "node-3": gone.Addr()} {
			c.Nodes[name] = model.Node{Address: address}
		}

		withStatus(c, "node-2", status)
		observe(t, target, c)

		return c
	}

	wait := waitOf(t, rebootPlan(live(model.Online), "node-2"), "every member but node-2 is still up")
	requireHolds(t, "with node-2 Evacuated, the wait before its reboot", wait.Check(live(model.Evacuated)))
}

func TestAHangingEvacuatedMemberKeepsNoFallbackListenerFromANode(t *testing.T) {
	shorten(t, 200*time.Millisecond, time.Second)

	target := newTarget(t, false)
	hanging, fallback, gone := fake.NewNode(t), installedNode(t, target), fake.NewNode(t)
	hanging.HandleFunc("/os/1.0/system/update", func(r *http.Request) (int, any) {
		<-r.Context().Done()

		return http.StatusOK, nil
	})
	gone.Stop()

	// node-1's Incus is down, its fallback listener answers and node-2 is Evacuated.
	c := withNode(recorded(t, "clustered.json"), "node-1", func(n *incusos.Node) { n.Fallback.Address = fallback.Addr() })
	for name, address := range map[string]string{"node-1": gone.Addr(), "node-2": hanging.Addr(), "node-3": gone.Addr()} {
		c.Nodes[name] = model.Node{Address: address}
	}

	withStatus(c, "node-1", model.Offline)
	withStatus(c, "node-2", model.Evacuated)
	withStatus(c, "node-3", model.Offline)

	n := observe(t, target, c).Nodes["node-1"]
	if n.Unread != "" || n.Route != incusos.RouteFallback {
		t.Fatalf("node-1 is unread %q by route %q, want it read by its fallback listener", n.Unread, n.Route)
	}
}

func TestFallbackFromAnEarlierObservation(t *testing.T) {
	target := newTarget(t, false)
	node, fallback := fake.NewNode(t), installedNode(t, target)
	answer(node, "/os/1.0/system/update", http.StatusServiceUnavailable, "Incus is starting")

	got := incusos.From(observed(t, target, node.Addr())).Nodes["node-1"]
	if got.Unread == "" {
		t.Fatalf("without an earlier observation node-1 is %+v, want it unread", got)
	}

	_, port, err := net.SplitHostPort(fallback.Addr())
	if err != nil {
		t.Fatal(err)
	}

	target.Earlier = model.New()
	target.Earlier.SetPart("incusos", &incusos.State{Nodes: map[string]incusos.Node{
		"node-1": {Fallback: incusos.Fallback{Address: ":" + port}},
	}})

	got = incusos.From(observed(t, target, node.Addr())).Nodes["node-1"]
	if got.Unread != "" || got.Route != incusos.RouteFallback || !slices.Contains(fallback.Requests(), "GET /os/1.0") {
		t.Fatalf("with an earlier observation of its listener on :%s node-1 is %+v and the listener saw %v, want it read by the fallback route", port, got, fallback.Requests())
	}
}

func TestAnUnreadNodeKeepsItsFallbackAddress(t *testing.T) {
	target := newTarget(t, false)
	node1, listener, node2, refusing := installedNode(t, target), installedNode(t, target), installedNode(t, target), fake.NewNode(t)
	refusing.Stop()

	// at is the listen_address of a listener on the port of host:port.
	at := func(address string) string {
		_, port, err := net.SplitHostPort(address)
		if err != nil {
			t.Fatal(err)
		}

		return ":" + port
	}

	listenAt := func(n *fake.Node, address string) {
		n.Handle("/os/1.0/system/fallback-listener", osapi.SystemFallbackListener{Config: osapi.SystemFallbackListenerConfig{ListenAddress: address}})
	}

	address := at(listener.Addr())
	listenAt(node1, address)
	listenAt(listener, address)
	// node-2's listener is on another port, where nothing answers.
	listenAt(node2, at(refusing.Addr()))

	observeAgain := func() incusos.Node {
		c := model.New()
		c.Nodes["node-1"] = model.Node{Address: node1.Addr()}
		c.Nodes["node-2"] = model.Node{Address: node2.Addr()}
		n := observe(t, target, c).Nodes["node-1"]
		target.Earlier = c

		return n
	}

	got := observeAgain()
	if got.Unread != "" || got.Fallback.Address != address {
		t.Fatalf("node-1 is %+v, want it read with its listener at %s", got, address)
	}

	node1.Stop()
	answer(listener, "/os/1.0", http.StatusServiceUnavailable, "Incus is starting")

	got = observeAgain()
	if got.Unread == "" || got.Fallback.Address != address {
		t.Fatalf("with every route down node-1 is %+v, want it unread with its listener still at %s", got, address)
	}

	listener.Handle("/os/1.0", installedRoot)

	got = observeAgain()
	if got.Unread != "" || got.Route != incusos.RouteFallback {
		t.Fatalf("with its listener answering again node-1 is %+v, want it read by the fallback route", got)
	}
}

func TestFallbackUntried(t *testing.T) {
	c := recorded(t, "clustered.json")
	incusos.From(c).Virtual = false

	for _, node := range threeNodes {
		withNode(c, node, func(n *incusos.Node) { n.Fallback.Address = "" })
	}

	withNode(c, "node-1", func(n *incusos.Node) { n.Unread, n.Route = "connection refused", "" })

	if !incusos.FallbackUntried(c, "node-1") {
		t.Fatal("with no listener's port known node-1's listener was tried, want it untried")
	}

	withNode(c, "node-2", func(n *incusos.Node) { n.Fallback.Address = ":8445" })

	if !incusos.FallbackUntried(c, "node-1") {
		t.Fatal("with only node-2's port known node-1's own listener was tried, want it untried")
	}

	withNode(c, "node-1", func(n *incusos.Node) { n.Fallback.Address = ":8445" })

	if incusos.FallbackUntried(c, "node-1") {
		t.Fatal("with node-1's listener kept at :8445 from an earlier observation it went untried, want it tried")
	}
}

func TestObserveTriesTheFallbackPortOthersReport(t *testing.T) {
	// node1 is node-1 observed through target, its Incus address refusing connections and node-2 reporting its listener at listen.
	node1 := func(target *module.Target, listen string) incusos.Node {
		down, other := fake.NewNode(t), installedNode(t, target)
		down.Stop()
		other.Handle("/os/1.0/system/fallback-listener", osapi.SystemFallbackListener{Config: osapi.SystemFallbackListenerConfig{ListenAddress: listen}})

		c := model.New()
		c.Nodes["node-1"] = model.Node{Address: down.Addr()}
		c.Nodes["node-2"] = model.Node{Address: other.Addr()}

		return observe(t, target, c).Nodes["node-1"]
	}

	target := newTarget(t, false)
	fallback := installedNode(t, target)

	got := node1(target, fallback.Addr())
	if got.Unread != "" || got.Route != incusos.RouteFallback || !slices.Contains(fallback.Requests(), "GET /os/1.0") {
		t.Fatalf("with node-2 reporting the port of node-1's listener node-1 is %+v, want it read by the fallback route", got)
	}

	refusing := fake.NewNode(t)
	refusing.Stop()

	got = node1(target, refusing.Addr())
	if !strings.Contains(got.Unread, ", its fallback listener at "+refusing.Addr()+": ") || got.Route != "" {
		t.Fatalf("with node-2 reporting a port where nothing answers node-1 is %+v, want it unread, saying why its listener there didn't answer", got)
	}

	refused := fake.NewNode(t)
	answer(refused, "/os/1.0/system/update", http.StatusForbidden, "not authorized")

	got = node1(target, refused.Addr())
	if !strings.Contains(got.Unread, "not authorized") || got.Route != incusos.RouteFallback {
		t.Fatalf("with node-1's listener refusing the certificate node-1 is %+v, want its answer by the fallback route", got)
	}

	fallback = installedNode(t, target)

	got = node1(target, "")
	if got.Unread == "" || len(fallback.Requests()) != 0 {
		t.Fatalf("with no node reporting its listener's address node-1 is %+v and the listener saw %v, want it unread and nothing asked", got, fallback.Requests())
	}

	virtual := newTarget(t, true)
	fallback = installedNode(t, virtual)

	got = node1(virtual, fallback.Addr())
	if !strings.Contains(got.Unread, "fallback 127.0.0.1:8445") || len(fallback.Requests()) != 0 {
		t.Fatalf("on a virtual target node-1 is %+v and the reported listener saw %v, want it unread at the fixed port and nothing asked", got, fallback.Requests())
	}
}

func TestObserveKeepsThePortsItTriedOnAnUnreadNode(t *testing.T) {
	target := newTarget(t, false)
	down, other, refusing := fake.NewNode(t), installedNode(t, target), fake.NewNode(t)
	down.Stop()
	refusing.Stop()
	reports(other, refusing.Addr())

	c := model.New()
	c.Nodes["node-1"] = model.Node{Address: down.Addr()}
	c.Nodes["node-2"] = model.Node{Address: other.Addr()}

	got := observe(t, target, c)
	want := []int{portOf(t, refusing.Addr())}

	if !slices.Equal(got.Nodes["node-1"].FallbackTried, want) || got.Nodes["node-2"].FallbackTried != nil {
		t.Fatalf("node-1 tried %v and node-2, which was read, %v, want %v and nil", got.Nodes["node-1"].FallbackTried, got.Nodes["node-2"].FallbackTried, want)
	}

	// node-3 is read only by the port node-2 reports, and then reports another of its own.
	listener := installedNode(t, target)
	reports(listener, "127.0.0.1:9443")
	reports(other, listener.Addr())

	_, port, err := net.SplitHostPort(down.Addr())
	if err != nil {
		t.Fatal(err)
	}

	// node-1 has a host of its own, where node-3's listener doesn't answer.
	c.Nodes["node-1"] = model.Node{Address: net.JoinHostPort("127.0.0.2", port)}
	c.Nodes["node-3"] = model.Node{Address: down.Addr()}

	got = observe(t, target, c)
	want = []int{portOf(t, listener.Addr())}

	if got.Nodes["node-3"].Route != incusos.RouteFallback || !slices.Equal(got.Nodes["node-1"].FallbackTried, want) {
		t.Fatalf("with node-3 read by its listener, node-3 is %+v and node-1 tried %v, want it read by the fallback route and %v", got.Nodes["node-3"], got.Nodes["node-1"].FallbackTried, want)
	}
}

// reports makes n report listen as the address of its fallback listener.
func reports(n *fake.Node, listen string) {
	n.Handle("/os/1.0/system/fallback-listener", osapi.SystemFallbackListener{Config: osapi.SystemFallbackListenerConfig{ListenAddress: listen}})
}

func portOf(t *testing.T, address string) int {
	t.Helper()

	_, value, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatal(err)
	}

	port, err := strconv.Atoi(value)
	if err != nil {
		t.Fatal(err)
	}

	return port
}

func TestAnOutsidersFallbackPortIsNoOthers(t *testing.T) {
	for _, outsider := range []bool{true, false} {
		target := newTarget(t, false)
		down, reports, listener := fake.NewNode(t), installedNode(t, target), installedNode(t, target)
		down.Stop()
		reports.Handle("/os/1.0/system/fallback-listener", osapi.SystemFallbackListener{Config: osapi.SystemFallbackListenerConfig{ListenAddress: listener.Addr()}})

		c := model.New()
		c.Nodes["node-1"] = model.Node{Address: down.Addr()}
		c.Nodes["node-4"] = model.Node{Address: reports.Addr()}

		if outsider {
			c.Nodes["node-4"] = model.Node{Address: reports.Addr(), OwnCertificate: reports.Certificate()}
		}

		got := observe(t, target, c)
		if got.Nodes["node-4"].Unread != "" || (len(listener.Requests()) == 0) != outsider || incusos.FallbackUntried(c, "node-1") != outsider {
			t.Fatalf("with node-4 an outsider %t that reports a port, that port on node-1's host saw %q and node-1's listener went untried %t, want it left alone and untried only of an outsider", outsider, listener.Requests(), incusos.FallbackUntried(c, "node-1"))
		}
	}
}

func TestObserveHoldsANodeToWhatItPresented(t *testing.T) {
	target := newTarget(t, false)
	member, joining, swapped, listener, down := installedNode(t, target), installedNode(t, target), installedNode(t, target), installedNode(t, target), fake.NewNode(t)
	down.Stop()

	target.Insecure, target.ServerCertificate = false, member.Certificate()
	member.Handle("/os/1.0/system/fallback-listener", osapi.SystemFallbackListener{Config: osapi.SystemFallbackListenerConfig{ListenAddress: listener.Addr()}})

	c := model.New()
	c.Nodes["node-1"] = model.Node{Address: member.Addr()}
	c.Nodes["node-2"] = model.Node{Address: joining.Addr(), OwnCertificate: joining.Certificate()}
	c.Nodes["node-3"] = model.Node{Address: swapped.Addr(), OwnCertificate: joining.Certificate()}
	c.Nodes["node-4"] = model.Node{Address: down.Addr(), OwnCertificate: listener.Certificate()}

	routes := map[string]incusos.Route{}
	for name, n := range observe(t, target, c).Nodes {
		routes[name] = n.Route
	}

	want := map[string]incusos.Route{"node-1": incusos.RouteDirect, "node-2": incusos.RouteDirect, "node-3": "", "node-4": incusos.RouteFallback}
	if !maps.Equal(routes, want) || len(swapped.Requests()) != 0 {
		t.Fatalf("the nodes were read by the routes %v and node-3 saw %q, want %v and nothing sent to one that presents another certificate", routes, swapped.Requests(), want)
	}

	diagnosis := incusos.Module{}.Diagnose(t.Context(), target, c, "node-2")
	if !strings.Contains(diagnosis.Lines[0], "by the direct route") {
		t.Fatalf("Diagnose(node-2) = %q, want its answer by the direct route", diagnosis.Lines)
	}
}

func TestObserveHalfRead(t *testing.T) {
	target := newTarget(t, true)
	node := installedNode(t, target)
	answer(node, "/os/1.0/system/storage", http.StatusInternalServerError, "boom")

	got := incusos.From(observed(t, target, node.Addr())).Nodes["node-1"]

	if !strings.Contains(got.Unread, "boom") || !reflect.DeepEqual(got, incusos.Node{Unread: got.Unread, Route: incusos.RouteDirect}) {
		t.Fatalf("node-1 is %+v, want it unread with boom by the direct route and nothing else", got)
	}
}

func TestObserveReadsQuotas(t *testing.T) {
	target := newTarget(t, true)
	node := installedNode(t, target)
	node.Handle("/os/1.0/system/storage", osapi.SystemStorage{Config: osapi.SystemStorageConfig{Pools: []osapi.SystemStoragePool{{
		Name:    "local",
		Volumes: []osapi.SystemStoragePoolVolume{{Name: "data", QuotaInBytes: 21474836480}, {Name: "incus"}},
	}}}})

	got := incusos.From(observed(t, target, node.Addr())).Nodes["node-1"].Pools[0]

	want := map[string]int64{"data": 21474836480}
	if !reflect.DeepEqual(got.Quotas, want) || !slices.Equal(got.Volumes, []string{"data", "incus"}) {
		t.Fatalf("the pool has the volumes %v with the quotas %v, want data and incus with %v", got.Volumes, got.Quotas, want)
	}
}

func TestObserveUnreadApplication(t *testing.T) {
	target := newTarget(t, true)
	node := installedNode(t, target)
	answer(node, "/os/1.0/applications/incus", http.StatusInternalServerError, "boom")

	got := incusos.From(observed(t, target, node.Addr())).Nodes["node-1"]

	if got.Unread != "" || got.Route != incusos.RouteDirect || !got.Ready || !strings.Contains(got.Applications["incus"].Unread, "boom") {
		t.Fatalf("node-1 is %+v, want it read by the direct route with incus unread with boom", got)
	}
}

func TestPartRoundTrips(t *testing.T) {
	target := newTarget(t, true)
	node := installedNode(t, target)
	node.Handle("/os/1.0/system/update", map[string]any{
		"config": osapi.SystemUpdateConfig{AutoReboot: true, Channel: "virga-pinned"},
		"state":  map[string]any{"in_progress": false, "os_status": "up_to_date"},
	})

	c := observed(t, target, node.Addr())
	offersRead(t, target, c)

	s := incusos.From(c)

	n := s.Nodes["node-1"]
	if len(s.Offers) == 0 || n.Booted.IsZero() || n.BootSpread == 0 || !n.Update.AutoReboot {
		t.Fatalf("the part has the offers %+v and node-1 booted at %s, %ds earlier at the earliest, with auto_reboot %t, want all set", s.Offers, n.Booted, n.BootSpread, n.Update.AutoReboot)
	}

	if n.Update.InProgress == nil || *n.Update.InProgress || n.Update.OSStatus != "up_to_date" {
		t.Fatalf("node-1's update is %+v, want in_progress false and os_status up_to_date", n.Update)
	}

	first, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}

	part, err := incusos.Module{}.DecodePart(first)
	if err != nil {
		t.Fatalf("DecodePart: %v", err)
	}

	second, err := json.Marshal(part)
	if err != nil || !bytes.Equal(first, second) {
		t.Fatalf("the decoded part marshals to\n%s, %v\nwant\n%s", second, err, first)
	}

	doc := `{"core":{"nodes":{},"members":{}},"incusos":{"nodes":{},"colour":"red"}}`

	_, err = model.Decode([]byte(doc), module.Codec([]module.Module{incusos.Module{}}))
	if err == nil || !strings.Contains(err.Error(), "module incusos") || !strings.Contains(err.Error(), "colour") {
		t.Fatalf("Decode() of a part with a field the binary doesn't know = %v, want an error naming the part and the field", err)
	}
}

func TestStatusColumns(t *testing.T) {
	c := fixture(t)
	columns := incusos.Module{}.StatusColumns()

	row := func(c *model.Cluster) (headers, values []string) {
		for _, column := range columns {
			headers = append(headers, column.Header)
			values = append(values, column.Value(c, "node-1"))
		}

		return headers, values
	}

	headers, values := row(c)
	wantHeaders := []string{"RELEASE", "NEXT", "READY", "ROUTE", "FALLBACK"}
	wantValues := []string{release, "-", "yes", "direct", ":8445"}

	if !slices.Equal(headers, wantHeaders) || !slices.Equal(values, wantValues) {
		t.Fatalf("the columns are %v with node-1's row %v, want %v and %v", headers, values, wantHeaders, wantValues)
	}

	_, values = row(edited(c, func(_ *incusos.State, n *incusos.Node) { n.Unread = "connection refused" }))
	wantValues = []string{"-", "-", "no answer", "-", "-"}

	if !slices.Equal(values, wantValues) {
		t.Fatalf("an unread node's row is %v, want %v", values, wantValues)
	}
}

func TestDiagnose(t *testing.T) {
	target := newTarget(t, true)
	node := installedNode(t, target)
	node.HandleFunc("/os/1.0/debug/log", func(r *http.Request) (int, any) {
		unit := r.URL.Query().Get("unit")

		return http.StatusOK, []map[string]string{{"MESSAGE": unit + " started"}, {"MESSAGE": unit + " is up"}}
	})

	stopped := fake.NewNode(t)
	stopped.Stop()

	d := incusos.Module{}.Diagnose(t.Context(), target, observed(t, target, node.Addr()), "node-1")

	for _, line := range []string{"answers on its IncusOS API by the direct route", "incus-osd journal:", "  incus-osd is up", "incus journal:", "  incus is up"} {
		if !slices.Contains(d.Lines, line) {
			t.Fatalf("the diagnosis is %q, want the line %q", d.Lines, line)
		}
	}

	if !d.Answered || !slices.Contains(node.Requests(), "GET /os/1.0/debug/log?boot=0&entries=20&unit=incus-osd") {
		t.Fatalf("the diagnosis answered %t and the node saw %v, want an answer and the last 20 entries asked", d.Answered, node.Requests())
	}

	c := model.New()
	c.Nodes["node-1"] = model.Node{Address: stopped.Addr()}

	d = incusos.Module{}.Diagnose(t.Context(), newTarget(t, false), c, "node-1")
	if d.Answered || !slices.ContainsFunc(d.Lines, func(line string) bool { return strings.Contains(line, "doesn't answer") }) {
		t.Fatalf("a stopped node's diagnosis is %q, answered %t, want no answer", d.Lines, d.Answered)
	}
}
