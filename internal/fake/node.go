// Package fake is a fake Incus node for unit tests: a TLS server that answers in Incus's response envelope.
package fake

import (
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/lxc/incus/v7/shared/api"
	incustls "github.com/lxc/incus/v7/shared/tls"
)

// Node is a fake node's Incus API on 127.0.0.1.
type Node struct {
	server      *httptest.Server
	certificate string

	mu       sync.Mutex
	routes   map[string]func(r *http.Request) (int, any)
	requests []string
	peer     string
}

// NewNode starts a fake node with its own server certificate, closed with the test.
func NewNode(t testing.TB) *Node {
	t.Helper()

	cert, pair := serverCertificate(t)

	return newNode(t, cert, pair)
}

// NewCluster starts n fake nodes that share one server certificate, as a cluster's members do.
func NewCluster(t testing.TB, n int) []*Node {
	t.Helper()

	cert, pair := serverCertificate(t)
	nodes := make([]*Node, n)

	for i := range nodes {
		nodes[i] = newNode(t, cert, pair)
	}

	return nodes
}

func newNode(t testing.TB, cert string, pair tls.Certificate) *Node {
	n := &Node{certificate: cert, routes: map[string]func(r *http.Request) (int, any){}}

	n.server = httptest.NewUnstartedServer(http.HandlerFunc(n.serve))
	n.server.TLS = &tls.Config{Certificates: []tls.Certificate{pair}, ClientAuth: tls.RequireAnyClientCert}
	n.server.Config.ErrorLog = log.New(io.Discard, "", 0)
	n.server.StartTLS()
	t.Cleanup(n.server.Close)

	return n
}

// serverCertificate is a server certificate as PEM and as the pair a TLS server presents.
func serverCertificate(t testing.TB) (string, tls.Certificate) {
	t.Helper()

	cert, key, err := incustls.GenerateMemCert(false, false)
	if err != nil {
		t.Fatalf("a server certificate: %v", err)
	}

	pair, err := tls.X509KeyPair(cert, key)
	if err != nil {
		t.Fatalf("a server certificate: %v", err)
	}

	return string(cert), pair
}

// Addr is the node's host:port.
func (n *Node) Addr() string {
	return n.server.Listener.Addr().String()
}

// URL is the node's https://host:port.
func (n *Node) URL() string {
	return n.server.URL
}

// Certificate is the node's server certificate, PEM.
func (n *Node) Certificate() string {
	return n.certificate
}

// Handle makes GET path answer 200 with metadata, and every other method on it 405.
func (n *Node) Handle(path string, metadata any) {
	n.HandleFunc(path, func(r *http.Request) (int, any) {
		if r.Method != http.MethodGet {
			return http.StatusMethodNotAllowed, "method not allowed"
		}

		return http.StatusOK, metadata
	})
}

// HandleFunc makes path answer what fn returns, for any method. From 400 up, metadata is the error text.
func (n *Node) HandleFunc(path string, fn func(r *http.Request) (status int, metadata any)) {
	n.mu.Lock()
	defer n.mu.Unlock()

	n.routes[path] = fn
}

// Requests are the requests the node saw in order, each as "GET /os/1.0?target=node-2".
func (n *Node) Requests() []string {
	n.mu.Lock()
	defer n.mu.Unlock()

	return append([]string(nil), n.requests...)
}

// Peer is the fingerprint of the last client certificate the node saw.
func (n *Node) Peer() string {
	n.mu.Lock()
	defer n.mu.Unlock()

	return n.peer
}

// Stop makes the node refuse connections from now on.
func (n *Node) Stop() {
	n.server.Close()
}

func (n *Node) serve(w http.ResponseWriter, r *http.Request) {
	n.mu.Lock()
	n.requests = append(n.requests, r.Method+" "+r.RequestURI)
	n.peer = incustls.CertFingerprint(r.TLS.PeerCertificates[0])
	fn := n.routes[r.URL.Path]
	n.mu.Unlock()

	status, metadata := http.StatusNotFound, any("not found")
	if fn != nil {
		status, metadata = fn(r)
	}

	resp := api.ResponseRaw{Type: api.SyncResponse, Status: api.Success.String(), StatusCode: int(api.Success), Metadata: metadata}
	if status >= http.StatusBadRequest {
		resp = api.ResponseRaw{Type: api.ErrorResponse, Code: status, Error: fmt.Sprint(metadata)}
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(resp)
}

// ClientCertificate is a new client certificate and its key, PEM.
func ClientCertificate(t testing.TB) (cert, key string) {
	t.Helper()

	c, k, err := incustls.GenerateMemCert(true, false)
	if err != nil {
		t.Fatalf("a client certificate: %v", err)
	}

	return string(c), string(k)
}

// Stalled is the host:port of a listener that accepts connections and never answers, as a paused machine does.
func Stalled(t testing.TB) string {
	t.Helper()

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("a stalled listener: %v", err)
	}

	var (
		mu     sync.Mutex
		conns  []net.Conn
		closed bool
	)

	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}

			mu.Lock()
			if closed {
				_ = conn.Close()
			} else {
				conns = append(conns, conn)
			}

			mu.Unlock()
		}
	}()

	t.Cleanup(func() {
		_ = l.Close()

		mu.Lock()
		defer mu.Unlock()

		closed = true
		for _, conn := range conns {
			_ = conn.Close()
		}
	})

	return l.Addr().String()
}
