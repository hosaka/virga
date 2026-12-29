package install

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"encoding/pem"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"sync"
	"testing"

	osapi "github.com/lxc/incus-os/incus-osd/api"
	incustls "github.com/lxc/incus/v7/shared/tls"

	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/topology"
)

// fakeNode answers like a node's IncusOS API behind Incus, enveloped in Incus's response.
type fakeNode struct {
	mu       sync.Mutex
	routes   map[string]any
	status   int
	puts     []request
	peerCert []byte
}

// request is a PUT the node got.
type request struct {
	path string
	body []byte
}

func (f *fakeNode) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if len(r.TLS.PeerCertificates) > 0 {
		f.peerCert = r.TLS.PeerCertificates[0].Raw
	}

	if f.status != 0 {
		w.WriteHeader(f.status)
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "error", "error": "Incus is starting", "error_code": f.status})

		return
	}

	if r.Method == http.MethodPut {
		var b bytes.Buffer
		_, _ = b.ReadFrom(r.Body)
		f.puts = append(f.puts, request{path: r.URL.Path, body: b.Bytes()})
		_ = json.NewEncoder(w).Encode(map[string]any{"type": "sync", "status_code": 200, "metadata": map[string]any{}})

		return
	}

	metadata, ok := f.routes[r.URL.Path]
	if !ok {
		http.NotFound(w, r)

		return
	}

	_ = json.NewEncoder(w).Encode(map[string]any{"type": "sync", "status": "Success", "status_code": 200, "metadata": metadata})
}

func (f *fakeNode) put() []request {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.puts
}

// testAPI is a nodeAPI pointed at a fake node that requires a client certificate.
func testAPI(t *testing.T, node *fakeNode) (*nodeAPI, []byte) {
	t.Helper()

	return wrappedAPI(t, node, nil)
}

// serve starts node behind TLS, requiring a client certificate.
func serve(t *testing.T, node *fakeNode) *httptest.Server {
	t.Helper()

	srv := httptest.NewUnstartedServer(node)
	srv.TLS = &tls.Config{ClientAuth: tls.RequireAnyClientCert}
	srv.StartTLS()
	t.Cleanup(srv.Close)

	return srv
}

// clientCert is a new client certificate and its key, in PEM.
func clientCert(t *testing.T) ([]byte, []byte) {
	t.Helper()

	cert, key, err := incustls.GenerateMemCert(true, false)
	if err != nil {
		t.Fatal(err)
	}

	return cert, key
}

// wrappedAPI is testAPI with its transport given to wrap.
func wrappedAPI(t *testing.T, node *fakeNode, wrap func(http.RoundTripper) http.RoundTripper) (*nodeAPI, []byte) {
	t.Helper()

	srv := serve(t, node)
	cert, key := clientCert(t)

	a, err := newNodeAPI(netip.MustParseAddr("192.0.2.1"), cert, key, wrap)
	if err != nil {
		t.Fatalf("newNodeAPI: %v", err)
	}

	if a.base != "https://192.0.2.1:8443/os" {
		t.Fatalf("base %s", a.base)
	}

	a.base = srv.URL + "/os"

	return a, cert
}

// roundTripFunc is a function as an http.RoundTripper.
type roundTripFunc func(r *http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestRequestsGoThroughWrap(t *testing.T) {
	node := &fakeNode{routes: map[string]any{
		"/os/1.0": map[string]any{"environment": map[string]any{"os_version": "200", "system_is_ready": true}},
	}}

	var seen []string

	a, _ := wrappedAPI(t, node, func(next http.RoundTripper) http.RoundTripper {
		return roundTripFunc(func(r *http.Request) (*http.Response, error) {
			seen = append(seen, r.Method+" "+r.URL.Path)

			return next.RoundTrip(r)
		})
	})

	_, _, err := a.system(context.Background())
	if err != nil || !slices.Equal(seen, []string{"GET /os/1.0"}) {
		t.Fatalf("system() = %v, wrap saw %q, want GET /os/1.0", err, seen)
	}
}

func TestReadyLogsItsRequests(t *testing.T) {
	srv := serve(t, &fakeNode{routes: map[string]any{
		"/os/1.0": map[string]any{"environment": map[string]any{"os_version": "200", "system_is_ready": true}},
	}})
	cert, key := clientCert(t)
	e := &env.Env{Topology: topology.Reference(), Subnet: netip.MustParsePrefix("192.0.2.0/24"), ClientCertificate: cert, ClientKey: key}

	var seen []string

	err := Ready(context.Background(), e, "node-1", func(next http.RoundTripper) http.RoundTripper {
		return roundTripFunc(func(r *http.Request) (*http.Response, error) {
			seen = append(seen, r.Method+" "+r.URL.Path)

			// The fake node answers in place of node-1's address.
			r = r.Clone(r.Context())
			r.URL.Host = srv.Listener.Addr().String()

			return next.RoundTrip(r)
		})
	})
	if err != nil || !slices.Equal(seen, []string{"GET /os/1.0"}) {
		t.Fatalf("Ready = %v, wrap saw %q, want GET /os/1.0", err, seen)
	}
}

func TestSystem(t *testing.T) {
	node := &fakeNode{routes: map[string]any{
		"/os/1.0": map[string]any{"environment": map[string]any{"os_version": "200", "system_is_ready": true}},
	}}
	a, _ := testAPI(t, node)

	version, ready, err := a.system(context.Background())
	if err != nil || version != "200" || !ready {
		t.Fatalf("system() = %q, %v, %v", version, ready, err)
	}
}

func TestSystemNotReady(t *testing.T) {
	node := &fakeNode{routes: map[string]any{
		"/os/1.0": map[string]any{"environment": map[string]any{"os_version": "200", "system_is_ready": false}},
	}}
	a, _ := testAPI(t, node)

	_, ready, err := a.system(context.Background())
	if err != nil || ready {
		t.Fatalf("system() ready %v, %v", ready, err)
	}

	node.mu.Lock()
	node.status = http.StatusServiceUnavailable
	node.mu.Unlock()

	_, ready, err = a.system(context.Background())
	if err == nil || ready {
		t.Fatalf("a 503 gave ready %v, %v", ready, err)
	}
}

func TestApplications(t *testing.T) {
	node := &fakeNode{routes: map[string]any{
		"/os/1.0/applications":       []string{"/1.0/applications/incus"},
		"/os/1.0/applications/incus": osapi.Application{State: osapi.ApplicationState{Version: "200"}},
	}}
	a, _ := testAPI(t, node)

	apps, err := a.applications(context.Background())
	if err != nil || len(apps) != 1 || apps["incus"] != "200" {
		t.Fatalf("applications() = %v, %v", apps, err)
	}
}

func TestFixFallbackPort(t *testing.T) {
	listener := osapi.SystemFallbackListener{Config: osapi.SystemFallbackListenerConfig{
		ListenAddress:             "",
		Persistent:                false,
		TrustedClientCertificates: []string{"PEM"},
	}}
	node := &fakeNode{routes: map[string]any{"/os/1.0/system/fallback-listener": listener}}
	a, _ := testAPI(t, node)

	err := a.fixFallbackPort(context.Background(), ":8445")
	if err != nil {
		t.Fatalf("fixFallbackPort: %v", err)
	}

	puts := node.put()
	if len(puts) != 1 {
		t.Fatalf("%d PUTs, want 1", len(puts))
	}

	var sent osapi.SystemFallbackListener

	err = json.Unmarshal(puts[0].body, &sent)
	if err != nil {
		t.Fatalf("PUT body %s: %v", puts[0].body, err)
	}

	want := osapi.SystemFallbackListenerConfig{ListenAddress: ":8445", Persistent: false, TrustedClientCertificates: []string{"PEM"}}
	if sent.Config.ListenAddress != want.ListenAddress || sent.Config.Persistent || !slices.Equal(sent.Config.TrustedClientCertificates, want.TrustedClientCertificates) {
		t.Fatalf("PUT config %+v, want %+v", sent.Config, want)
	}

	listener.Config.ListenAddress = ":8445"
	node.mu.Lock()
	node.routes["/os/1.0/system/fallback-listener"] = listener
	node.mu.Unlock()

	err = a.fixFallbackPort(context.Background(), ":8445")
	if err != nil || len(node.put()) != 1 {
		t.Fatalf("fixFallbackPort with the port set: %v, %d PUTs", err, len(node.put()))
	}
}

func TestOfferPutsTheProviderAndTheChannel(t *testing.T) {
	node := &fakeNode{routes: map[string]any{
		"/os/1.0/system/provider": osapi.SystemProvider{Config: osapi.SystemProviderConfig{Name: "images", Config: map[string]string{"server_url": "http://old/os"}}},
		"/os/1.0/system/update":   osapi.SystemUpdate{Config: osapi.SystemUpdateConfig{AutoReboot: false, Channel: "virga-pinned", CheckFrequency: "never"}},
	}}
	a, _ := testAPI(t, node)

	err := a.offer(context.Background(), "http://10.0.0.1:4000/os", "stable")
	if err != nil {
		t.Fatalf("offer: %v", err)
	}

	puts := node.put()
	if len(puts) != 2 || puts[0].path != "/os/1.0/system/provider" || puts[1].path != "/os/1.0/system/update" {
		t.Fatalf("PUTs %v, want the provider's and the update's", puts)
	}

	var provider osapi.SystemProvider

	err = json.Unmarshal(puts[0].body, &provider)
	if err != nil || provider.Config.Name != "images" || !maps.Equal(provider.Config.Config, map[string]string{"server_url": "http://10.0.0.1:4000/os"}) {
		t.Fatalf("PUT provider %s: %v", puts[0].body, err)
	}

	var update osapi.SystemUpdate

	err = json.Unmarshal(puts[1].body, &update)
	if err != nil || update.Config.Channel != "stable" || update.Config.CheckFrequency != "never" || update.Config.AutoReboot {
		t.Fatalf("PUT update %s: %v", puts[1].body, err)
	}
}

func TestClientPresentsItsCertificate(t *testing.T) {
	node := &fakeNode{routes: map[string]any{
		"/os/1.0": map[string]any{"environment": map[string]any{"os_version": "200", "system_is_ready": true}},
	}}
	a, cert := testAPI(t, node)

	_, _, err := a.system(context.Background())
	if err != nil {
		t.Fatalf("system: %v", err)
	}

	block, _ := pem.Decode(cert)

	node.mu.Lock()
	defer node.mu.Unlock()

	if block == nil || !bytes.Equal(node.peerCert, block.Bytes) {
		t.Fatalf("the node saw another certificate than the one given")
	}
}
