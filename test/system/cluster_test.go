//go:build system

package system

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	goruntime "runtime"
	"slices"
	"testing"
	"time"

	incus "github.com/lxc/incus/v7/client"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/env"
	"hosaka.cc/virga/harness"
	"hosaka.cc/virga/harness/probe"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/runtime"
)

// nodeClient is a plain Incus client of node's own API with the environment's certificate.
func nodeClient(t *testing.T, e *env.Env, node string) incus.InstanceServer {
	t.Helper()

	srv, err := incus.ConnectIncus("https://"+runtime.ForEnv(e).Addresses[node], &incus.ConnectionArgs{
		TLSClientCert:      string(e.ClientCertificate),
		TLSClientKey:       string(e.ClientKey),
		InsecureSkipVerify: true,
	})
	if err != nil {
		t.Fatalf("connecting to %s's Incus: %v", node, err)
	}

	return srv
}

// databaseLeader is the member with the role database-leader, as the plain client srv reads it.
func databaseLeader(t *testing.T, srv incus.InstanceServer) string {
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

// startProbe starts a probe on node of environment name, checks its marker and says how long its image took to upload.
func startProbe(t *testing.T, name, node string) *probe.Probe {
	t.Helper()

	var upload uploadTimer

	target := runtime.ForEnv(open(t, name))
	target.Wrap = upload.wrap

	m, err := module.Observe(t.Context(), target, modules())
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

// removeNode1 is the removal of node-1, which every test of this file asks for.
var removeNode1 = cluster.Remove.With(cluster.RemoveArgs{Member: "node-1"})

// lose kills node-1 and waits until the cluster has it Offline.
func lose(t *testing.T, c *harness.Cluster) {
	t.Helper()

	c.Kill(t, "node-1")
	c.Eventually(t, cluster.MemberIs("node-1", cluster.Offline))
}

// recorder is a testing.TB that keeps its lines and its failure, for a call that has to fail.
type recorder struct {
	testing.TB

	out    bytes.Buffer
	failed string
}

// Output is where the call's lines go.
func (r *recorder) Output() io.Writer {
	return &r.out
}

// Fatalf keeps the text, then ends the call's goroutine as testing.T's does.
func (r *recorder) Fatalf(format string, args ...any) {
	r.failed = fmt.Sprintf(format, args...)
	goruntime.Goexit()
}

// Fatal keeps the text, then ends the call's goroutine.
func (r *recorder) Fatal(args ...any) {
	r.Fatalf("%s", fmt.Sprint(args...))
}

// recording runs call with a recorder in a goroutine of its own and is the recorder once call ends. The call's lines go to t's output too.
func recording(t *testing.T, call func(tb testing.TB)) *recorder {
	t.Helper()

	r := &recorder{TB: t}
	done := make(chan struct{})

	go func() {
		defer close(done)

		call(r)
	}()

	<-done

	_, _ = t.Output().Write(r.out.Bytes())

	if r.failed != "" {
		t.Logf("the call failed: %s", r.failed)
	}

	return r
}

// printed is what call printed, and fails the test when call failed.
func printed(t *testing.T, call func(tb testing.TB)) string {
	t.Helper()

	r := recording(t, call)
	if r.failed != "" {
		t.Fatal(r.failed)
	}

	return r.out.String()
}
