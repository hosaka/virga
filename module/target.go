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

// The time limits for reaching a server. They are variables so that a test can
// set shorter ones.
var (
	// DialTimeout is how long a client of Target.HTTPClient waits for a
	// connection, and then again for the TLS handshake.
	DialTimeout = 5 * time.Second

	// RequestTimeout is how long one request of a client of
	// Target.HTTPClient can take, from the dial to the end of the answer's
	// body. A server also has this long to answer the first GET /1.0 of
	// Target.Incus. Virga's own modules give each of their reads the same
	// limit.
	RequestTimeout = 30 * time.Second
)

// nodeProxy picks the proxy an HTTPClient's request goes through, which tests replace.
var nodeProxy = proxy.FromEnvironment

// remoteID starts the identity of a real cluster known by its remote's name alone.
const remoteID = "remote:"

// RemoteID returns the identity of a real cluster that is known only by the
// name of its remote, which is "remote:" and that name. A cluster has this
// identity while it forms, because it has no certificate yet whose fingerprint
// can name it. The ID of its [Target] has this value then.
func RemoteID(remote string) string {
	return remoteID + remote
}

// Target is one cluster as a module reaches it. It knows where the nodes are,
// which certificates the connections use, and where the modules keep their
// documents.
//
// Virga makes the target and gives it to the module. A module usually calls its
// methods and leaves its fields alone: [Target.Cluster], [Target.Incus],
// [Target.HTTPClient] and [Target.To].
//
// A target is for one of three kinds of cluster, and the fields say which:
//
//   - An environment, which is a virtual cluster. Virtual and Insecure are
//     true, and Addresses has every node.
//   - A real cluster behind a remote of the Incus client. Entries has the URLs
//     of the remote.
//   - A real cluster that forms and has no remote yet. Insecure is true, and
//     Addresses has every node at its address in the topology.
type Target struct {
	// Name is the name of the environment, or the name of the real
	// cluster's remote.
	Name string

	// Virtual is true when the nodes are virtual machines, which is the
	// case for an environment.
	Virtual bool

	// Topology is the description of the cluster. It is nil for a real
	// cluster when no topology has the addresses of its nodes.
	Topology *topology.Topology

	// Addresses has the host and port of the Incus API of each node, by the
	// name of the node. It has every node of an environment, and every node
	// of a real cluster that has no remote yet. It is empty for a cluster
	// behind a remote.
	Addresses map[string]string

	// Entries are the URLs of the remote of a real cluster, in the order to
	// try them. It is empty for a target without a remote.
	Entries []string

	// Config is the path of the Incus client's configuration file that has
	// the remote of a real cluster. It is "" for an environment.
	Config string

	// ClientCertificate is the certificate that Virga presents to every
	// server, as PEM.
	ClientCertificate string

	// ClientKey is the private key of ClientCertificate, as PEM.
	ClientKey string

	// ClientKeyFile is the path of the file whose content is exactly
	// ClientKey. It is "" when there is no such file.
	ClientKeyFile string

	// ServerCertificate is the certificate that every server must present,
	// as PEM. If it is "", the certificate authorities of the system verify
	// the servers.
	ServerCertificate string

	// Pins has the certificate, as PEM, that a node must present while it
	// is not a member of a real cluster, by the name of the node. If Pins
	// is nil, an observation reads the certificate that such a node
	// presents and doesn't verify it. Target.Pin sets Pins.
	Pins map[string]string

	// Insecure turns off the verification of the servers' certificates. It
	// is true for an environment, and for a real cluster that has no remote
	// yet.
	Insecure bool

	// ID is the identity of the cluster where the target sets one:
	// "env:<name>:<id>" for an environment, and the result of RemoteID for
	// a real cluster that has no remote yet. It is "" for a cluster behind
	// a remote, which is known by the fingerprint of its certificate.
	// Target.Identity returns the identity in each case.
	ID string

	// Keeper stores the documents that the modules keep. If it is nil, the
	// target keeps nothing.
	Keeper Keeper

	// Earlier is an earlier model of the same cluster, or nil before there
	// is one. It is the last complete observation of this run, or the model
	// that an operation recorded when it started. Observe takes the nodes
	// from it when a real cluster doesn't list its members.
	Earlier *model.Cluster

	// Wrap wraps the transport of every connection of the target. Virga
	// sets it to write each request into the log of the run. If it is nil,
	// the transports stay as they are.
	Wrap func(http.RoundTripper) http.RoundTripper

	fromEarlier *model.Cluster // the last core that took its nodes from Earlier
	silent      *silence       // what one observation learns, shared by every copy of its target. nil outside one.
	answered    *answered      // the server that answered last, shared by every copy of the target. nil until an observation used it.
}

// FromEarlier reports whether c is a model that [Observe] built with the nodes
// of Earlier, because the real cluster didn't list its members: none of Entries
// answered, or none gave the list. Such a model has the nodes as they were and
// no member.
//
// c must be the pointer that Observe returned or gave to a module. FromEarlier
// reports false for a copy of that model, and after a later observation that
// took its nodes from Earlier again.
func (t *Target) FromEarlier(c *model.Cluster) bool {
	return c != nil && c == t.fromEarlier
}

// Identity returns the name that Virga stores the records and the kept
// documents of the cluster under. c is a model of the cluster.
//
// The identity is ID when the target has one. Otherwise it is the fingerprint
// of the cluster's certificate, from c, or from Earlier when c is
// [Target.FromEarlier]. If no fingerprint is known, it is the [RemoteID] of
// Name.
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

// Rehome moves the documents that the modules kept from the target's [RemoteID]
// to the fingerprint of certificate, which is the certificate of the cluster as
// PEM. A new cluster has the first identity while it forms and the second one
// behind its remote, so the bootstrap calls Rehome when the cluster has its
// certificate.
//
// Rehome does nothing when the target has no Keeper, and when its ID is not a
// RemoteID. If it returns an error, some documents can be under the new
// identity already.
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

// Pin sets Pins from the model c: each node that c has a certificate of its own
// for must present that certificate from now on. After Pin, an observation
// through t reads no certificate without verification. A node that c has no own
// certificate for must present the certificate of the cluster.
//
// Virga calls Pin when an operation starts, so that a node can't present
// another certificate in the middle of the operation.
func (t *Target) Pin(c *model.Cluster) {
	t.Pins = map[string]string{}

	for name, node := range c.Nodes {
		if node.OwnCertificate != "" {
			t.Pins[name] = node.OwnCertificate
		}
	}
}

// To returns the target for requests to the address of one node. Call it before
// [Target.Incus] or [Target.HTTPClient] whenever a request goes to the address
// of a node and not to the cluster:
//
//	srv, err := t.To(c, node).Incus(ctx, "https://"+c.Nodes[node].Address)
//
// A node that is not a member of a real cluster presents a certificate of its
// own, and the model c has it as the OwnCertificate of the node. For such a
// node, To returns a copy of t that accepts only that certificate. For every
// other node it returns t itself.
func (t *Target) To(c *model.Cluster, node string) *Target {
	own := c.Nodes[node].OwnCertificate
	if own == "" {
		return t
	}

	to := *t
	to.ServerCertificate = own

	return &to
}

// Incus connects to the Incus API of the server at url, such as
// "https://10.0.0.11:8443", and returns a client for that server. The
// connection uses the certificates of the target.
//
// Before Incus returns, the server must answer GET /1.0 within [RequestTimeout]
// and must trust the client certificate. In an observation, a server has only
// [DialTimeout] while its IncusOS API took a request without an answer and its
// Incus didn't answer yet.
//
// ctx bounds the connection and every later request through the client, so
// don't give a context that ends when Incus returns. The client doesn't listen
// to the events of the server. It waits for an Incus operation with a request
// of its own, and that request fails when the server restarts.
func (t *Target) Incus(ctx context.Context, url string) (incus.InstanceServer, error) {
	srv, _, err := t.connect(ctx, url)

	return srv, err
}

// Cluster connects to the Incus API of the cluster and returns a client for it,
// as [Target.Incus] does for one server. c is a model of the cluster.
//
// Cluster tries each of Entries in order and returns the first that answers.
// Without Entries, as in an environment, it tries the members that c has as
// online, in the order of their names. In both cases it tries the server that
// answered the target last first, while that server is among those that the
// call tries, and then the others in order. [Observe] and Cluster note which
// server answered. A target that Observe never used has no such server.
//
// It returns an error that wraps [model.ErrNoCluster] or
// [model.ErrMembersUnread] when c has no list of the members. When no server
// answers, the error has the reason of each one.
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

	for _, url := range t.answered.first(urls) {
		srv, err := t.Incus(ctx, url)
		if err == nil {
			t.answered.note(url)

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

// HTTPClient returns a client for HTTP requests to the servers of the target,
// for an API that the Incus client doesn't cover. It presents and verifies the
// same certificates as [Target.Incus]. It returns an error when the
// certificates of the target can't be read.
//
// The dial and the TLS handshake have [DialTimeout] each, and a whole request
// has [RequestTimeout]. The client keeps no connection open after a request,
// and it uses the proxy that the environment variables name.
func (t *Target) HTTPClient() (*http.Client, error) {
	config, err := incustls.GetTLSConfigMem(t.ClientCertificate, t.ClientKey, "", t.ServerCertificate, t.Insecure)
	if err != nil {
		return nil, fmt.Errorf("the TLS configuration of %s: %w", t.Name, err)
	}

	return t.HTTPClientOver(config), nil
}

// HTTPClientOver returns the client of [Target.HTTPClient] with config as its
// TLS configuration, in place of the certificates of the target. Use it for a
// server that isn't one of the cluster's own, such as a service that runs on
// the cluster with certificates of its own. The time limits, the proxy and the
// log of the requests are the same.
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

// Written returns how many bytes were written to conn so far, with the bytes
// that TLS writes for itself. conn must be a connection of a client of
// [Target.HTTPClient] or [Target.HTTPClientOver], which [net/http/httptrace]
// gives to a caller. For any other connection Written returns 0, because
// nothing counts its bytes.
//
// A caller compares two results to find out whether a request left this
// machine.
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

// Fingerprint returns the SHA-256 fingerprint of the target's client
// certificate, in hexadecimal. This is the fingerprint that Incus lists for the
// certificate among the certificates that it trusts. It returns an error when
// ClientCertificate is not a certificate in PEM.
func (t *Target) Fingerprint() (string, error) {
	fingerprint, err := incustls.CertFingerprintStr(t.ClientCertificate)
	if err != nil {
		return "", fmt.Errorf("the client certificate of %s: %w", t.Name, err)
	}

	return fingerprint, nil
}
