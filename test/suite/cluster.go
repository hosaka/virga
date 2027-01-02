package suite

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"runtime"
	"slices"
	"testing"
	"time"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/harness"
	"hosaka.cc/virga/harness/probe"
	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/env"
	"hosaka.cc/virga/module"
)

// NodeClient is a plain Incus client of node's own API with the environment's certificate.
func NodeClient(t *testing.T, e *env.Env, node string) incus.InstanceServer {
	t.Helper()

	srv, err := incus.ConnectIncus("https://"+engine.ForEnv(e).Addresses[node], &incus.ConnectionArgs{
		TLSClientCert:      string(e.ClientCertificate),
		TLSClientKey:       string(e.ClientKey),
		InsecureSkipVerify: true,
	})
	if err != nil {
		t.Fatalf("connecting to %s's Incus: %v", node, err)
	}

	return srv
}

// DatabaseLeader is the member with the role database-leader, as the plain client srv reads it.
func DatabaseLeader(t *testing.T, srv incus.InstanceServer) string {
	t.Helper()

	members, err := srv.GetClusterMembers()
	if err != nil {
		t.Fatal(err)
	}

	for _, m := range members {
		if slices.Contains(m.Roles, "database-leader") {
			return m.ServerName
		}
	}

	t.Fatalf("no member of %+v has the role database-leader", members)

	return ""
}

// CreatePhysicalNetwork creates a physical network as the code of a repository does, with parent on each member of srv's cluster and then for the cluster.
func CreatePhysicalNetwork(t *testing.T, srv incus.InstanceServer, name, parent string) {
	t.Helper()

	create := func(srv incus.InstanceServer, config map[string]string) {
		err := srv.CreateNetwork(api.NetworksPost{Name: name, Type: "physical", NetworkPut: api.NetworkPut{Config: config}})
		if err != nil {
			t.Fatalf("creating the network %s: %v", name, err)
		}
	}

	members, err := srv.GetClusterMemberNames()
	if err != nil {
		t.Fatal(err)
	}

	for _, member := range members {
		create(srv.UseTarget(member), map[string]string{"parent": parent})
	}

	create(srv, nil)
}

// StartProbe starts a probe on node of environment name, checks its marker and says how long its image took to upload.
func StartProbe(t *testing.T, name, node string) *probe.Probe {
	t.Helper()

	var upload uploadTimer

	target := engine.ForEnv(Open(t, name))
	target.Wrap = upload.wrap

	m, err := module.Observe(t.Context(), target, Modules())
	if err != nil {
		t.Fatalf("observing the cluster: %v", err)
	}

	p, err := probe.Start(t.Context(), target, m, node)
	if err != nil {
		t.Fatalf("probe.Start on %s: %v", node, err)
	}

	p.Check(t, probe.MarkerIntact)

	t.Logf("SETTLED: the probe's image is %d bytes and took %s to upload", upload.size, upload.took)

	return p
}

// uploadTimer notes the size and the round trip of the request that uploads an image, which Incus answers once it has read the whole image.
type uploadTimer struct {
	size int64
	took time.Duration
}

// wrap times the uploads that pass through next.
func (u *uploadTimer) wrap(next http.RoundTripper) http.RoundTripper {
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {
		begun := time.Now()
		resp, err := next.RoundTrip(req)

		if req.Method == http.MethodPost && req.URL.Path == "/1.0/images" {
			u.size, u.took = req.ContentLength, time.Since(begun)
		}

		return resp, err
	})
}

// roundTripFunc is a function as an http.RoundTripper.
type roundTripFunc func(*http.Request) (*http.Response, error)

// RoundTrip calls f.
func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

// RemoveNode1 is the removal of node-1.
var RemoveNode1 = cluster.Remove.With(cluster.RemoveArgs{Member: "node-1"})

// Lose kills node-1 and waits until the cluster has it Offline.
func Lose(t *testing.T, c *harness.Cluster) {
	t.Helper()

	c.Kill(t, "node-1")
	c.Eventually(t, cluster.MemberIs("node-1", cluster.Offline))
}

// Recorder is a testing.TB that keeps its lines and its failure, for a call that has to fail.
type Recorder struct {
	testing.TB

	Out     bytes.Buffer
	Failure string
}

// Output is where the call's lines go.
func (r *Recorder) Output() io.Writer {
	return &r.Out
}

// Fatalf keeps the text, then ends the call's goroutine as testing.T's does.
func (r *Recorder) Fatalf(format string, args ...any) {
	r.Failure = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

// Fatal keeps the text, then ends the call's goroutine.
func (r *Recorder) Fatal(args ...any) {
	r.Fatalf("%s", fmt.Sprint(args...))
}

// Recording runs call with a Recorder in a goroutine of its own and is the recorder once call ends. The call's lines go to t's output too.
func Recording(t *testing.T, call func(tb testing.TB)) *Recorder {
	t.Helper()

	r := &Recorder{TB: t}
	done := make(chan struct{})

	go func() {
		defer close(done)

		call(r)
	}()

	<-done

	_, _ = t.Output().Write(r.Out.Bytes())

	if r.Failure != "" {
		t.Logf("the call failed: %s", r.Failure)
	}

	return r
}

// Printed is what call printed, and fails the test when call failed.
func Printed(t *testing.T, call func(tb testing.TB)) string {
	t.Helper()

	r := Recording(t, call)
	if r.Failure != "" {
		t.Fatal(r.Failure)
	}

	return r.Out.String()
}
