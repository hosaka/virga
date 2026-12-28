// Package fake has fakes for unit tests: an Incus node, a TLS server that answers in Incus's response envelope, a name server, and IncusOS's signed index.
package fake

import (
	"bytes"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/lxc/incus/v7/shared/api"
	incustls "github.com/lxc/incus/v7/shared/tls"
)

// Node is a fake node's Incus API on 127.0.0.1.
type Node struct {
	server *httptest.Server

	mu       sync.Mutex
	cert     string          // PEM of what pair presents
	pair     tls.Certificate // what a connection from now on is presented
	routes   map[string]func(r *http.Request) (int, any)
	requests []string
	bodies   map[string][]string          // by path
	files    map[string]map[string]string // what Files has, by the request it answers
	hangUps  map[string]int               // how many connections HangUp still ends, by the same
	execs    map[string]execFunc          // by project/instance
	upgrades map[string]http.HandlerFunc  // by path, for a request that takes the connection over
	started  int                          // how many commands Exec has started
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
	n := &Node{cert: cert, pair: pair, routes: map[string]func(r *http.Request) (int, any){}, bodies: map[string][]string{}, files: map[string]map[string]string{}, hangUps: map[string]int{}, execs: map[string]execFunc{}, upgrades: map[string]http.HandlerFunc{}}

	n.server = httptest.NewUnstartedServer(http.HandlerFunc(n.serve))
	_ = n.server.Listener.Close()
	n.server.Listener = Listen(t)
	n.server.TLS = &tls.Config{GetConfigForClient: n.presenting}
	n.server.Config.ErrorLog = log.New(io.Discard, "", 0)
	n.server.StartTLS()
	t.Cleanup(n.server.Close)

	return n
}

// presenting is the TLS configuration of a new connection, with the certificate the node presents now.
func (n *Node) presenting(*tls.ClientHelloInfo) (*tls.Config, error) {
	n.mu.Lock()
	defer n.mu.Unlock()

	return &tls.Config{Certificates: []tls.Certificate{n.pair}, ClientAuth: tls.RequireAnyClientCert}, nil
}

// Present makes the node present other's certificate to every connection from now on, as a node that joins other's cluster does.
func (n *Node) Present(other *Node) {
	other.mu.Lock()
	cert, pair := other.cert, other.pair
	other.mu.Unlock()

	n.mu.Lock()
	defer n.mu.Unlock()

	n.cert, n.pair = cert, pair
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

// Certificate is the server certificate the node presents, PEM.
func (n *Node) Certificate() string {
	n.mu.Lock()
	defer n.mu.Unlock()

	return n.cert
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

// Raw is metadata that the node writes to the connection as it is, in place of an answer, before it ends the connection.
type Raw string

// HandleFunc makes path answer what fn returns, for any method. From 400 up, metadata is the error text, and 202 with an api.Operation is that operation's creation. With a Raw the status counts for nothing.
func (n *Node) HandleFunc(path string, fn func(r *http.Request) (status int, metadata any)) {
	n.mu.Lock()
	defer n.mu.Unlock()

	n.routes[path] = fn
}

// Operation answers path with an operation that has ended in success with metadata, as Incus answers a change. Its id is path's last element.
func (n *Node) Operation(path string, metadata map[string]any) {
	n.operation(path, api.Operation{Status: api.Success.String(), StatusCode: api.Success, Metadata: metadata})
}

// FailedOperation answers path with an operation that has ended in failure with reason.
func (n *Node) FailedOperation(path string, reason string) {
	n.operation(path, api.Operation{Status: api.Failure.String(), StatusCode: api.Failure, Err: reason})
}

// operation answers path with an operation that is running, and its GET /1.0/operations/<id>/wait with it as ended.
func (n *Node) operation(path string, ended api.Operation) {
	ended.ID, ended.Class = path[strings.LastIndexByte(path, '/')+1:], api.OperationClassTask

	running := ended
	running.Status, running.StatusCode, running.Err = api.Running.String(), api.Running, ""

	n.Handle("/1.0/operations/"+ended.ID+"/wait", ended)
	n.HandleFunc(path, func(*http.Request) (int, any) { return http.StatusAccepted, running })
}

// Bodies are the bodies of the requests to path that had one, in order.
func (n *Node) Bodies(path string) []string {
	n.mu.Lock()
	defer n.mu.Unlock()

	return append([]string(nil), n.bodies[path]...)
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

// Stop makes the node refuse connections from now on. Its port stays its own until the test ends.
func (n *Node) Stop() {
	n.server.Close()
}

func (n *Node) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	r.Body = io.NopCloser(bytes.NewReader(body))

	n.mu.Lock()
	n.requests = append(n.requests, r.Method+" "+r.RequestURI)
	n.peer = incustls.CertFingerprint(r.TLS.PeerCertificates[0])

	if len(body) > 0 {
		n.bodies[r.URL.Path] = append(n.bodies[r.URL.Path], string(body))
	}

	fn := n.routes[r.URL.Path]
	upgrade := n.upgrades[r.URL.Path]
	files, overSFTP := n.files[r.RequestURI]

	hangUp := overSFTP && n.hangUps[r.RequestURI] > 0
	if hangUp {
		n.hangUps[r.RequestURI]--
	}

	n.mu.Unlock()

	if upgrade != nil {
		upgrade(w, r)

		return
	}

	if overSFTP && r.Header.Get("Upgrade") == "sftp" {
		serveFiles(w, files, hangUp)

		return
	}

	status, metadata := http.StatusNotFound, any("not found")
	if fn != nil {
		status, metadata = fn(r)
	}

	raw, isRaw := metadata.(Raw)
	if isRaw {
		writeRaw(w, raw)

		return
	}

	resp := api.ResponseRaw{Type: api.SyncResponse, Status: api.Success.String(), StatusCode: int(api.Success), Metadata: metadata}

	op, async := metadata.(api.Operation)

	switch {
	case status >= http.StatusBadRequest:
		resp = api.ResponseRaw{Type: api.ErrorResponse, Code: status, Error: fmt.Sprint(metadata)}
	case status == http.StatusAccepted && async:
		resp = api.ResponseRaw{Type: api.AsyncResponse, Status: api.OperationCreated.String(), StatusCode: int(api.OperationCreated), Operation: "/1.0/operations/" + op.ID, Metadata: op}
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(resp)
}

// writeRaw takes the request's connection over, writes raw to it and closes it.
func writeRaw(w http.ResponseWriter, raw Raw) {
	conn, _, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}

	_, _ = io.WriteString(conn, string(raw))
	_ = conn.Close()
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

// PasswordKey is key encrypted with password, PEM.
func PasswordKey(t testing.TB, key, password string) string {
	t.Helper()

	plain, _ := pem.Decode([]byte(key))

	locked, err := x509.EncryptPEMBlock(rand.Reader, plain.Type, plain.Bytes, []byte(password), x509.PEMCipherAES256) //nolint:staticcheck // the key file cliconfig asks a password for
	if err != nil {
		t.Fatalf("a key with a password: %v", err)
	}

	return string(pem.EncodeToMemory(locked))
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
