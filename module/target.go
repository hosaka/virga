package module

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"
	"github.com/lxc/incus/v7/shared/proxy"
	incustls "github.com/lxc/incus/v7/shared/tls"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/topology"
)

// The bounds on reaching a server, which tests shorten.
var (
	// DialTimeout bounds HTTPClient's dial and its TLS handshake, each.
	DialTimeout = 5 * time.Second

	// RequestTimeout bounds an HTTPClient request, and a connection's GET /1.0.
	RequestTimeout = 30 * time.Second
)

// nodeProxy picks the proxy an HTTPClient's request goes through, which tests replace.
var nodeProxy = proxy.FromEnvironment

// ErrNoCluster is model.ErrNoCluster, for a model that has no cluster to connect to.
var ErrNoCluster = model.ErrNoCluster

// remoteID starts the identity of a real cluster known by its remote's name alone.
const remoteID = "remote:"

// RemoteID is the identity of the real cluster remote while it is known by that name alone, not by its certificate.
func RemoteID(remote string) string {
	return remoteID + remote
}

// Target is the cluster a module reaches: an environment's nodes, a real cluster behind an Incus remote, or the nodes of one that has no remote yet.
type Target struct {
	Name              string             // the environment's name or the remote's
	Virtual           bool               // the nodes are virtual machines
	Topology          *topology.Topology // nil for a real cluster whose nodes no topology addresses
	Addresses         map[string]string  // node to host:port. An environment's nodes and a real cluster's before its remote exists, empty for a remote.
	Entries           []string           // a remote's URLs, tried in order. Empty without one.
	Config            string             // the Incus client configuration a real cluster's remote is in, "" for an environment
	ClientCertificate string             // PEM
	ClientKey         string             // PEM
	ClientKeyFile     string             // the file that holds ClientKey as it is, "" when none does
	ServerCertificate string             // PEM every server is pinned to. "" verifies with the system's roots.
	Pins              map[string]string  // node to the PEM it is held to while it is no member of a real cluster. nil reads what such a node presents.
	Insecure          bool               // skips verification: an environment, and a real cluster before its remote exists
	ID                string             // an environment's "env:<name>:<id>", RemoteID for a real cluster before its remote exists, "" for a remote
	Keeper            Keeper             // nil keeps nothing
	Earlier           *model.Cluster     // the run's last whole observation that isn't FromEarlier, or an operation's recorded model. nil before any.

	// Wrap is the run's request log. nil leaves transports alone.
	Wrap func(http.RoundTripper) http.RoundTripper

	fromEarlier *model.Cluster // the last core that took its nodes from Earlier
	silent      *silence       // what one observation learns, shared by every copy of its target. nil outside one.
}

// FromEarlier reports whether c is the core of a real cluster that took its nodes from Earlier, as no entry answered or none gave the list of the members.
func (t *Target) FromEarlier(c *model.Cluster) bool {
	return c != nil && c == t.fromEarlier
}

// Identity names the cluster in records and kept state. One FromEarlier keeps the name of the earlier model.
func (t *Target) Identity(c *model.Cluster) string {
	switch {
	case t.ID != "":
		return t.ID
	case c.Server != nil:
		return c.Server.Fingerprint
	case t.FromEarlier(c) && t.Earlier != nil && t.Earlier.Server != nil:
		return t.Earlier.Server.Fingerprint
	default:
		return RemoteID(t.Name)
	}
}

// Rehome moves what the modules kept under a RemoteID to the fingerprint of the cluster's PEM certificate, the identity it has through its remote. A target with another ID or none has nothing to move.
func (t *Target) Rehome(ctx context.Context, certificate string) error {
	if t.Keeper == nil || !strings.HasPrefix(t.ID, remoteID) {
		return nil
	}

	fingerprint, err := incustls.CertFingerprintStr(certificate)
	if err != nil {
		return fmt.Errorf("the certificate of %s: %w", t.Name, err)
	}

	kept, err := t.Keeper.Load(ctx, t.ID)
	if err != nil {
		return fmt.Errorf("what the modules kept: %w", err)
	}

	for _, name := range slices.Sorted(maps.Keys(kept)) {
		err = t.Keeper.Save(ctx, fingerprint, name, kept[name])
		if err != nil {
			return fmt.Errorf("keeping the document of module %s: %w", name, err)
		}

		// An empty document removes the one that was kept.
		err = t.Keeper.Save(ctx, t.ID, name, nil)
		if err != nil {
			return fmt.Errorf("removing the document of module %s: %w", name, err)
		}
	}

	return nil
}

// Pin holds each node of c with an own certificate to that one from now on. No other node's is read unverified after it.
func (t *Target) Pin(c *model.Cluster) {
	t.Pins = map[string]string{}

	for name, node := range c.Nodes {
		if node.OwnCertificate != "" {
			t.Pins[name] = node.OwnCertificate
		}
	}
}

// To is t for the requests to node's own address: held to the certificate c has as node's own, else t itself.
func (t *Target) To(c *model.Cluster, node string) *Target {
	own := c.Nodes[node].OwnCertificate
	if own == "" {
		return t
	}

	to := *t
	to.ServerCertificate = own

	return &to
}

// Incus connects to one server's own Incus API once it answers GET /1.0 within RequestTimeout, or within answerTime in an observation. ctx bounds every request after.
func (t *Target) Incus(ctx context.Context, url string) (incus.InstanceServer, error) {
	srv, _, err := t.connect(ctx, url)

	return srv, err
}

// Cluster connects to the cluster's API: the first of Entries that answers, or without any the first member online by name.
func (t *Target) Cluster(ctx context.Context, c *model.Cluster) (incus.InstanceServer, error) {
	_, err := c.MemberNames()
	if err != nil {
		return nil, err
	}

	urls := t.Entries
	if len(urls) == 0 {
		urls = onlineMembers(c)
	}

	if len(urls) == 0 {
		return nil, fmt.Errorf("no member of %s is online", t.Name)
	}

	var reasons []error

	for _, url := range urls {
		srv, err := t.Incus(ctx, url)
		if err == nil {
			return srv, nil
		}

		reasons = append(reasons, fmt.Errorf("%s: %w", url, err))
	}

	return nil, fmt.Errorf("no member of %s answers: %w", t.Name, errors.Join(reasons...))
}

// onlineMembers are the URLs of the members online, by name.
func onlineMembers(c *model.Cluster) []string {
	var urls []string

	for _, name := range slices.Sorted(maps.Keys(c.Members)) {
		if c.Members[name].Status == model.Online {
			urls = append(urls, "https://"+c.Nodes[name].Address)
		}
	}

	return urls
}

// answerTime is how long url's Incus has to answer GET /1.0. It answers that from memory, so one whose IncusOS API hangs has DialTimeout alone until it answered once.
func (t *Target) answerTime(url string) time.Duration {
	if t.silent != nil && t.silent.incusInDoubt(hostPort(url)) {
		return DialTimeout
	}

	return RequestTimeout
}

// connect reaches url, and returns what it answered on GET /1.0 within answerTime with a client bound to ctx.
func (t *Target) connect(ctx context.Context, url string) (incus.InstanceServer, *api.Server, error) {
	probe, cancel := context.WithTimeout(ctx, t.answerTime(url))
	defer cancel()

	args := &incus.ConnectionArgs{
		TLSClientCert:      t.ClientCertificate,
		TLSClientKey:       t.ClientKey,
		TLSServerCert:      t.ServerCertificate,
		InsecureSkipVerify: t.Insecure,
		SkipGetServer:      true, // asked below, within the probe's deadline
		SkipGetEvents:      true, // an operation is waited for by its own request, which fails when the server restarts
	}

	if t.wraps() {
		args.TransportWrapper = t.wrap
	}

	srv, err := incus.ConnectIncusWithContext(probe, url, args)
	if err != nil {
		return nil, nil, err
	}

	server, _, err := srv.GetServer()
	if err != nil {
		return nil, nil, err
	}

	if server.Auth == "untrusted" {
		return nil, nil, errors.New("the server doesn't trust the client certificate")
	}

	protocol, ok := srv.(*incus.ProtocolIncus)
	if !ok {
		return nil, nil, fmt.Errorf("the Incus client for %s is a %T", url, srv)
	}

	return protocol.WithContext(ctx), server, nil
}

// wraps reports whether the target's requests go through more than their transport.
func (t *Target) wraps() bool {
	return t.Wrap != nil || t.silent != nil
}

// wrap is transport with the run's request log around it and the observation's silence around both, so the log has no request that a silent host was spared.
func (t *Target) wrap(transport *http.Transport) incus.HTTPTransporter {
	w := wrapped{RoundTripper: transport, transport: transport}

	if t.Wrap != nil {
		w.RoundTripper = t.Wrap(w.RoundTripper)
	}

	if t.silent != nil {
		w.RoundTripper = t.silent.wrap(w.RoundTripper)
	}

	return w
}

// wrapped is a wrapped transport in the shape the Incus client takes it, which still closes what the transport holds.
type wrapped struct {
	http.RoundTripper
	transport *http.Transport
}

// Transport is the transport that was wrapped.
func (w wrapped) Transport() *http.Transport {
	return w.transport
}

// CloseIdleConnections closes the idle connections of the transport that was wrapped, and ends the dials no request waits for.
func (w wrapped) CloseIdleConnections() {
	w.transport.CloseIdleConnections()
}

// HTTPClient is a client for raw requests to the target's servers, pinned as Incus pins them.
func (t *Target) HTTPClient() (*http.Client, error) {
	config, err := incustls.GetTLSConfigMem(t.ClientCertificate, t.ClientKey, "", t.ServerCertificate, t.Insecure)
	if err != nil {
		return nil, fmt.Errorf("the TLS configuration of %s: %w", t.Name, err)
	}

	return t.HTTPClientOver(config), nil
}

// HTTPClientOver is HTTPClient with config for its TLS in place of the target's own, for a server that isn't one of the cluster's.
func (t *Target) HTTPClientOver(config *tls.Config) *http.Client {
	base := &http.Transport{
		TLSClientConfig:     config,
		Proxy:               nodeProxy,
		DialContext:         counting(&net.Dialer{Timeout: DialTimeout}),
		TLSHandshakeTimeout: DialTimeout,
		DisableKeepAlives:   true, // as in the Incus client, so a client per observation leaves no connection open
	}

	var transport http.RoundTripper = base
	if t.wraps() {
		transport = t.wrap(base)
	}

	return &http.Client{Transport: transport, Timeout: RequestTimeout}
}

// Written is how many bytes conn, a connection of an HTTPClient, has taken, what TLS writes on its own included. It is 0 for any other connection, which nothing counts.
func Written(conn net.Conn) int64 {
	for {
		switch c := conn.(type) {
		case *counted:
			return c.taken.Load()
		case *tls.Conn:
			conn = c.NetConn()
		default:
			return 0
		}
	}
}

// counting dials by d and counts what each connection takes.
func counting(d *net.Dialer) func(ctx context.Context, network, address string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := d.DialContext(ctx, network, address)

		tcp, ok := conn.(*net.TCPConn)
		if !ok {
			return conn, err
		}

		return &counted{TCPConn: tcp}, nil
	}
}

// counted is a TCP connection, with every interface one has, that counts the bytes it takes.
type counted struct {
	*net.TCPConn

	taken atomic.Int64
}

// Write counts what the connection took of p.
func (c *counted) Write(p []byte) (int, error) {
	n, err := c.TCPConn.Write(p)
	c.taken.Add(int64(n))

	return n, err
}

// ReadFrom counts what the connection took of r, which net/http copies an upload without TLS from.
func (c *counted) ReadFrom(r io.Reader) (int64, error) {
	n, err := c.TCPConn.ReadFrom(r)
	c.taken.Add(n)

	return n, err
}

// Fingerprint is the hex SHA-256 of the client certificate's DER.
func (t *Target) Fingerprint() (string, error) {
	fingerprint, err := incustls.CertFingerprintStr(t.ClientCertificate)
	if err != nil {
		return "", fmt.Errorf("the client certificate of %s: %w", t.Name, err)
	}

	return fingerprint, nil
}
