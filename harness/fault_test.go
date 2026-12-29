package harness

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/internal/substrate"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/topology"
)

// losing is an environment of the four nodes, members of one cluster when clustered, with node-1 and those of still recorded as lost, on a fake host that starts node-1's machine. No member passes a request to those of still.
func losing(t *testing.T, clustered bool, still []string) (c *Cluster, nodes []*fake.Node) {
	t.Helper()

	recorded, err := json.Marshal(append([]string{"node-1"}, still...))
	if err != nil {
		t.Fatal(err)
	}

	config := api.ConfigMap{substrate.OwnedKey: "true", "user.virga.lost": string(recorded)}
	host := fake.NewNode(t)

	host.Handle("/1.0", api.Server{ServerUntrusted: api.ServerUntrusted{APIExtensions: []string{"projects", "instances"}, Auth: "trusted"}})
	host.HandleFunc("/1.0/instances/node-1/state", func(*http.Request) (int, any) {
		return http.StatusAccepted, api.Operation{ID: "start", Class: api.OperationClassTask, Status: api.Success.String(), StatusCode: api.Success}
	})
	host.HandleFunc("/1.0/projects/virga-lab", func(r *http.Request) (int, any) {
		if r.Method == http.MethodPut {
			var put api.ProjectPut

			err := json.NewDecoder(r.Body).Decode(&put)
			if err != nil {
				return http.StatusBadRequest, err
			}

			config = put.Config
		}

		return http.StatusOK, api.Project{Name: "virga-lab", ProjectPut: api.ProjectPut{Config: config}}
	})

	cert, key := fake.ClientCertificate(t)
	project := projectOn(t, host, cert, key)

	top := topology.Reference()
	top.Nodes = append(top.Nodes, topology.Node{Name: "node-4"})

	target := &module.Target{Name: "lab", Virtual: true, Addresses: map[string]string{}, ClientCertificate: cert, ClientKey: key, Insecure: true}
	nodes = fake.NewCluster(t, len(top.Nodes))

	var listed []api.ClusterMember

	for i, n := range nodes {
		name := top.Nodes[i].Name
		target.Addresses[name] = n.Addr()
		listed = append(listed, api.ClusterMember{ServerName: name, URL: n.URL(), Status: "Online"})
	}

	server := api.Server{ServerUntrusted: api.ServerUntrusted{APIExtensions: []string{"clustering"}, Auth: "trusted"}}
	server.Environment.ServerClustered, server.Environment.Certificate = clustered, nodes[0].Certificate()

	for _, n := range nodes {
		n.Handle("/1.0/cluster/members", listed)
		n.HandleFunc("/1.0", func(r *http.Request) (int, any) {
			if slices.Contains(still, r.URL.Query().Get("target")) {
				return http.StatusInternalServerError, "Target cluster member is unavailable"
			}

			return http.StatusOK, server
		})
	}

	out := &output{w: t.Output()}

	r, err := engine.Start(engine.Options{StateDir: t.TempDir(), Out: out, Target: target})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	t.Cleanup(func() { _ = r.Close() })

	return &Cluster{env: &env.Env{Name: "lab", Topology: top, Project: project}, run: r, out: out}, nodes
}

// projectOn is the project virga-lab of host, which it makes the virga remote of the test, reached with the client certificate cert and its key.
func projectOn(t *testing.T, host *fake.Node, cert, key string) *substrate.Project {
	t.Helper()

	dir := t.TempDir()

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

	project, err := h.OpenProject("virga-lab")
	if err != nil {
		t.Fatalf("OpenProject: %v", err)
	}

	return project
}

// printedTB is a testing.TB that keeps what the calls it is given to print.
type printedTB struct {
	testing.TB

	out bytes.Buffer
}

func (p *printedTB) Output() io.Writer {
	return &p.out
}

func TestStartOfANodeWaitsForTheMembers(t *testing.T) {
	const (
		started = "fault start node-1: done\n"
		said    = "wait the nodes say whether they are a cluster: done\n"
		reached = "wait every member reaches the others: done\n"
	)

	cases := []struct {
		name      string
		clustered bool
		still     []string // the nodes lost beside node-1
		want      string   // what the start prints
		asked     []string // the peers node-1 is asked for
	}{
		{"none still lost", true, nil, started + said + reached, []string{"node-2", "node-3", "node-4"}},
		{"node-2 still lost", true, []string{"node-2"}, started + said + reached, []string{"node-3", "node-4"}},
		{"half still lost", true, []string{"node-2", "node-3"}, started, nil},
		{"no cluster", false, nil, started + said, nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := &printedTB{TB: t}
			c, nodes := losing(t, tc.clustered, tc.still)

			c.Start(p, "node-1")

			if p.out.String() != tc.want {
				t.Errorf("the start printed %q, want %q", p.out.String(), tc.want)
			}

			for i, n := range nodes {
				if !tc.clustered && !slices.Contains(n.Requests(), "GET /1.0") {
					t.Errorf("the start returned before node-%d said that it isn't clustered", i+1)
				}
			}

			var asked []string

			for _, request := range nodes[0].Requests() {
				peer, passed := strings.CutPrefix(request, "GET /1.0?target=")
				if passed {
					asked = append(asked, peer)
				}
			}

			slices.Sort(asked)

			if !slices.Equal(asked, tc.asked) {
				t.Errorf("node-1 was asked for %q, want %q", asked, tc.asked)
			}
		})
	}
}
