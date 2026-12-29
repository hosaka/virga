package install

import (
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/internal/substrate"
	"hosaka.cc/virga/topology"
)

// reporting is an environment on a fake host whose nodes are fake nodes.
type reporting struct {
	env     *env.Env
	options Options
	host    *fake.Node
}

// report is an environment with a node per release, node-1 first, that reports it, "" for a node that doesn't answer. Every machine runs and no node is lost.
func report(t *testing.T, releases ...string) *reporting {
	t.Helper()

	host, project := fakeHost(t, "lab")
	cert, key := clientCert(t)

	top := topology.Reference()
	first := top.Nodes[0]
	top.Nodes = nil

	for i := range releases {
		node := first
		node.Name = fmt.Sprintf("node-%d", i+1)
		top.Nodes = append(top.Nodes, node)
	}

	f := &reporting{host: host, env: &env.Env{
		Name:              "lab",
		Topology:          top,
		Subnet:            netip.MustParsePrefix("127.0.0.0/24"),
		ClientCertificate: cert,
		ClientKey:         key,
		Project:           project,
	}}

	servers := map[string]string{}

	for i, version := range releases {
		name := top.Nodes[i].Name
		node := &fakeNode{status: http.StatusServiceUnavailable}

		if version != "" {
			node = &fakeNode{routes: map[string]any{
				"/os/1.0": map[string]any{"environment": map[string]any{"os_version": version, "system_is_ready": true}},
			}}
		}

		servers[f.env.NodeAddress(name).Addr().String()] = serve(t, node).Listener.Addr().String()

		host.Handle("/1.0/instances/"+name+"/state", api.InstanceState{Status: api.Running.String(), StatusCode: api.Running})
	}

	f.options = Options{Wrap: func(next http.RoundTripper) http.RoundTripper {
		return roundTripFunc(func(r *http.Request) (*http.Response, error) {
			// Each fake node answers in place of its node's address.
			r = r.Clone(r.Context())
			r.URL.Host = servers[r.URL.Hostname()]

			return next.RoundTrip(r)
		})
	}}

	return f
}

func TestRunningIsWhatTheOthersReport(t *testing.T) {
	f := report(t, "200", "200", "100")

	got, err := Running(t.Context(), f.env, f.options, "node-3")
	if err != nil || got != "200" {
		t.Fatalf("Running but for node-3 = %q, %v, want 200", got, err)
	}
}

func TestRunningOfNodesThatDiffer(t *testing.T) {
	f := report(t, "100", "200", "200")

	got, err := Running(t.Context(), f.env, f.options, "node-3")

	want := "node-1 runs 100 and node-2 runs 200, finish the update before a reinstall"
	if got != "" || !errors.Is(err, ErrReleasesDiffer) || err.Error() != want {
		t.Fatalf("Running but for node-3 = %q, %v, want ErrReleasesDiffer saying %q", got, err, want)
	}
}

func TestRunningWithNoOtherNode(t *testing.T) {
	f := report(t, "200")

	got, err := Running(t.Context(), f.env, f.options, "node-1")
	if err != nil || got != "" {
		t.Fatalf("Running but for node-1 = %q, %v, want no release and no error", got, err)
	}
}

func TestRunningLeavesOutNodesWithNoSay(t *testing.T) {
	f := report(t, "200", "100", "100", "")

	f.host.Handle("/1.0/projects/lab", api.Project{Name: "lab", ProjectPut: api.ProjectPut{Config: map[string]string{
		substrate.OwnedKey: "true",
		"user.virga.lost":  `["node-2"]`,
	}}})
	f.host.Handle("/1.0/instances/node-3/state", api.InstanceState{Status: api.Stopped.String(), StatusCode: api.Stopped})

	got, err := Running(t.Context(), f.env, f.options, "")
	if err != nil || got != "200" {
		t.Fatalf("Running with node-2 lost, node-3 stopped and node-4 silent = %q, %v, want 200", got, err)
	}
}
