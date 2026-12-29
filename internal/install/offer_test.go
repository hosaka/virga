package install

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	osapi "github.com/lxc/incus-os/incus-osd/api"
	"github.com/lxc/incus-os/incus-osd/api/images"
	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/internal/release"
	"hosaka.cc/virga/internal/substrate"
	"hosaka.cc/virga/topology"
)

// offerUpstream serves the index it is set to as upstream's.
type offerUpstream struct {
	*httptest.Server

	mu    sync.Mutex
	index []byte
}

// publish makes upstream's index list releases, "<version> <channel>" each, newest first.
func (u *offerUpstream) publish(t *testing.T, releases ...string) {
	t.Helper()

	idx := images.Index{Format: "1.0"}

	for _, r := range releases {
		version, channel, _ := strings.Cut(r, " ")

		entry := images.UpdateFull{}
		entry.Format = "1.0"
		entry.Version = version
		entry.Channels = []string{channel}

		idx.Updates = append(idx.Updates, entry)
	}

	signed := fake.SignedIndex(t, idx)

	u.mu.Lock()
	defer u.mu.Unlock()

	u.index = signed
}

// offered is what an offer in a test reaches: a store with its upstream, and an environment whose node-1 is a fake node.
type offered struct {
	env      *env.Env
	options  Options
	upstream *offerUpstream
	node     *fakeNode
	asked    int // requests node-1 got
}

// offerTo is an environment that lost no node, with node-1 pinned on http://old/os. Its bridge has this machine's address, so a mirror can listen on it.
func offerTo(t *testing.T) *offered {
	t.Helper()

	f := &offered{upstream: &offerUpstream{}, node: &fakeNode{routes: map[string]any{
		"/os/1.0/system/provider": osapi.SystemProvider{Config: osapi.SystemProviderConfig{Name: "images", Config: map[string]string{"server_url": "http://old/os"}}},
		"/os/1.0/system/update":   osapi.SystemUpdate{Config: osapi.SystemUpdateConfig{Channel: "virga-pinned", CheckFrequency: "never"}},
	}}}

	f.upstream.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		f.upstream.mu.Lock()
		defer f.upstream.mu.Unlock()

		_, _ = w.Write(f.upstream.index)
	}))
	t.Cleanup(f.upstream.Close)

	srv := serve(t, f.node)
	cert, key := clientCert(t)

	f.env = &env.Env{
		Name:              "lab",
		Topology:          topology.Reference(),
		Subnet:            netip.MustParsePrefix("127.0.0.0/24"),
		ClientCertificate: cert,
		ClientKey:         key,
		Project:           fakeProject(t, "lab"),
	}

	f.options = Options{
		Store: &release.Store{Dir: t.TempDir(), Upstream: f.upstream.URL},
		Nodes: []string{"node-1"},
		Wrap: func(next http.RoundTripper) http.RoundTripper {
			return roundTripFunc(func(r *http.Request) (*http.Response, error) {
				f.asked++

				// The fake node answers in place of node-1's address.
				r = r.Clone(r.Context())
				r.URL.Host = srv.Listener.Addr().String()

				return next.RoundTrip(r)
			})
		},
	}

	return f
}

// fakeProject is the project name of a fake host, with Virga's mark and no other key.
func fakeProject(t *testing.T, name string) *substrate.Project {
	t.Helper()

	_, p := fakeHost(t, name)

	return p
}

// fakeHost is a fake host and its project name, which has Virga's mark and no other key.
func fakeHost(t *testing.T, name string) (*fake.Node, *substrate.Project) {
	t.Helper()

	host := fake.NewNode(t)
	host.Handle("/1.0", api.Server{ServerUntrusted: api.ServerUntrusted{APIExtensions: []string{"projects"}, Auth: "trusted"}})
	host.Handle("/1.0/projects/"+name, api.Project{Name: name, ProjectPut: api.ProjectPut{Config: map[string]string{substrate.OwnedKey: "true"}}})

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

	p, err := h.OpenProject(name)
	if err != nil {
		t.Fatalf("OpenProject: %v", err)
	}

	return host, p
}

func TestOfferOfADailyBuildGivesTheNodesItsChannel(t *testing.T) {
	f := offerTo(t)
	f.upstream.publish(t, "300 daily", "200 stable", "100 stable")

	_, err := f.options.Store.Ensure(t.Context(), "300")
	if err != nil {
		t.Fatalf("Ensure(300): %v", err)
	}

	// Upstream has a newer daily build by the time of the offer, so 300's stored index no longer has it as the newest.
	f.upstream.publish(t, "400 daily", "300 daily", "200 stable", "100 stable")

	m, err := Offer(t.Context(), f.env, f.options, "300")
	if err != nil {
		t.Fatalf("Offer(300): %v", err)
	}

	t.Cleanup(func() { _ = m.Close() })

	if m.Channel() != "daily" {
		t.Fatalf("the mirror's channel is %q, want daily", m.Channel())
	}

	puts := f.node.put()
	if len(puts) != 2 || puts[0].path != "/os/1.0/system/provider" || puts[1].path != "/os/1.0/system/update" {
		t.Fatalf("PUTs %v, want the provider's and the update's", puts)
	}

	var provider osapi.SystemProvider

	err = json.Unmarshal(puts[0].body, &provider)
	if err != nil || provider.Config.Config["server_url"] != m.URL() {
		t.Fatalf("PUT provider %s: %v, want the server_url %s", puts[0].body, err, m.URL())
	}

	var update osapi.SystemUpdate

	err = json.Unmarshal(puts[1].body, &update)
	if err != nil || update.Config.Channel != "daily" {
		t.Fatalf("PUT update %s: %v, want the channel daily", puts[1].body, err)
	}

	newest, err := f.options.Store.Newest("300", "daily")
	if err != nil {
		t.Fatalf("Newest(300, daily): %v", err)
	}

	resp, err := http.Get(m.URL() + "/index.sjson")
	if err != nil {
		t.Fatal(err)
	}

	defer resp.Body.Close()

	served, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK || !bytes.Equal(served, newest.Signed) {
		t.Fatalf("the mirror's index.sjson = %d, %v, want the index in which 300 is the newest daily", resp.StatusCode, err)
	}
}

func TestOfferRefusesAReleaseThatWasNeverNewest(t *testing.T) {
	f := offerTo(t)
	f.upstream.publish(t, "300 daily", "200 stable", "100 stable")

	m, err := Offer(t.Context(), f.env, f.options, "100")

	_, want := f.options.Store.OfferChannel("100")
	if want == nil {
		t.Fatalf("OfferChannel(100) gave a channel")
	}

	if m != nil || err == nil || err.Error() != want.Error() {
		t.Fatalf("Offer(100) = %v, %v, want no mirror and %q", m, err, want)
	}

	if f.asked != 0 {
		t.Fatalf("node-1 got %d requests of an offer that was refused", f.asked)
	}
}
