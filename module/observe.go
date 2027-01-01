package module

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/lxc/incus/v7/shared/api"
	incustls "github.com/lxc/incus/v7/shared/tls"

	"hosaka.cc/virga/model"
)

// Observe reads the cluster behind t and returns its model. It reads the core
// first, which is the nodes, the server and the members. Then it calls
// [Observer.Observe] of each module that has it, in the order of [Order], with
// the document that the module kept, and it puts each part into the model.
//
// Observe reads through a copy of t. In the copy it notes each server that took
// a request and didn't answer in time, and a later request of this observation
// to that server fails at once.
//
// When a real cluster behind a remote doesn't list its members, Observe takes
// the nodes from the Earlier of t, and [Target.FromEarlier] reports true for
// the model. Without an Earlier it returns an error. It also returns an error
// when the modules can't be ordered, when the kept documents can't be loaded,
// and when the Observe of a module fails. That last error starts with the name
// of the module.
//
// Virga calls Observe for each command that reads a cluster. A module gets the
// model from Virga and doesn't call it.
func Observe(ctx context.Context, t *Target, modules []Module) (*model.Cluster, error) {
	ordered, err := Order(modules)
	if err != nil {
		return nil, err
	}

	if t.answered == nil {
		t.answered = &answered{}
	}

	observed := *t
	observed.silent = newSilence()

	c, err := observeCore(ctx, &observed)
	if err != nil {
		return nil, err
	}

	if observed.FromEarlier(c) {
		t.fromEarlier = c
	}

	// Over t, since the handshake it makes asks a host nothing.
	t.holdOutsiders(ctx, c)

	var kept map[string]json.RawMessage

	if t.Keeper != nil {
		kept, err = t.Keeper.Load(ctx, t.Identity(c))
		if err != nil {
			return nil, fmt.Errorf("what the modules kept: %w", err)
		}
	}

	for _, m := range ordered {
		o, ok := m.(Observer)
		if !ok {
			continue
		}

		part, err := o.Observe(ctx, &observed, c, kept[m.Name()])
		if err != nil {
			return nil, fmt.Errorf("module %s: %w", m.Name(), err)
		}

		c.SetPart(m.Name(), part)
	}

	return c, nil
}

// Known returns a model with only what the target knows before it reads
// anything. It has the topology, and each node whose address is in Addresses or
// in the topology. For a cluster behind a remote, it also has each of Entries
// as a node whose name is its host and port. It has no server, no member and no
// part of any module.
//
// Virga diagnoses the nodes of this model when no observation worked.
func (t *Target) Known() *model.Cluster {
	c := t.given()

	for _, entry := range t.Entries {
		address := hostPort(entry)
		c.Nodes[address] = model.Node{Address: address}
	}

	return c
}

// given is the core the target was given: its topology, and each node with an address in Addresses or else in the topology.
func (t *Target) given() *model.Cluster {
	c := model.New()
	c.Topology = t.Topology

	if t.Topology != nil {
		for _, n := range t.Topology.Nodes {
			if n.Address != "" {
				c.Nodes[n.Name] = model.Node{Address: n.Endpoint()}
			}
		}
	}

	for name, address := range t.Addresses {
		c.Nodes[name] = model.Node{Address: address}
	}

	return c
}

// observeCore is the core of the first candidate that answers as a cluster member. Without one it decides from every read, as unclustered has it.
func observeCore(ctx context.Context, t *Target) (*model.Cluster, error) {
	c, _, reads := t.readCore(ctx)
	if c.Server != nil {
		return c, nil
	}

	return t.unclustered(c, reads)
}

// readCore reads every candidate at once and takes the core from the first that answers as a cluster member, with the name that member gives, cancelling the others. Without one it is what the target was given, with why the list of the members wasn't read, and every candidate's read once all have ended.
func (t *Target) readCore(ctx context.Context) (c *model.Cluster, member string, reads []read) {
	c = t.given()
	candidates := t.candidates()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	ended := make(chan read, len(candidates))

	for i, candidate := range candidates {
		go func() {
			server, members, err := readCandidate(ctx, t, candidate)
			ended <- read{i: i, candidate: candidate, server: server, members: members, err: err}
		}()
	}

	reads = make([]read, len(candidates))

	for range candidates {
		r := <-ended
		if r.err == nil && r.server.Environment.ServerClustered {
			t.setCluster(c, r.candidate, r.server, r.members)
			t.answered.note(r.candidate)

			return c, r.server.Environment.ServerName, nil
		}

		reads[r.i] = r
	}

	c.MembersUnread = membersUnread(reads)

	return c, "", reads
}

// read is what the candidate at i answered.
type read struct {
	i         int
	candidate string
	server    *api.Server // nil when GET /1.0 failed
	members   []api.ClusterMember
	err       error
}

// membersUnread is why the first of reads that answered as clustered gave no list of the members, "" when none answered so.
func membersUnread(reads []read) string {
	for _, r := range reads {
		if r.err != nil && r.server != nil {
			return oneLine(fmt.Errorf("%s: %w", r.candidate, r.err))
		}
	}

	return ""
}

// unclustered decides the core from the reads of the candidates when none gave its cluster's list of members. Without entries it is what the target was given. With them the first that isn't clustered is a node beside those. A real cluster from none of whose entries an answer came back is FromEarlier, with the earlier model's nodes, and so is one that gave no list when the earlier model is of the same cluster. Both fail before there is such a model.
func (t *Target) unclustered(c *model.Cluster, reads []read) (*model.Cluster, error) {
	// The candidates start with the entries.
	for i, entry := range t.Entries {
		if reads[i].err == nil && c.MembersUnread == "" {
			c.Nodes[reads[i].server.Environment.ServerName] = model.Node{Address: hostPort(entry)}

			return c, nil
		}
	}

	if len(t.Entries) == 0 {
		return c, nil
	}

	var reasons []error

	for _, r := range reads {
		if r.err != nil {
			reasons = append(reasons, fmt.Errorf("%s: %w", r.candidate, r.err))
		}
	}

	known := t.Earlier != nil && !slices.ContainsFunc(reasons, afterAnswer)

	if t.Earlier != nil && t.Earlier.Server != nil && c.MembersUnread != "" {
		err := t.sameCluster(reads, t.Earlier.Server.Fingerprint)
		if err != nil {
			return nil, err
		}

		known = true
	}

	if known {
		maps.Copy(c.Nodes, t.Earlier.Nodes)
		t.fromEarlier = c

		return c, nil
	}

	what := "answers at none of its addresses"
	if c.MembersUnread != "" {
		what = "didn't list its members"
	}

	return nil, fmt.Errorf("the remote %s %s: %w", t.Name, what, errors.Join(reasons...))
}

// sameCluster fails when one of reads answered as a member of another cluster than the one whose certificate has fingerprint.
func (t *Target) sameCluster(reads []read, fingerprint string) error {
	for _, r := range reads {
		if r.server == nil || !r.server.Environment.ServerClustered {
			continue
		}

		other := r.server.Environment.CertificateFingerprint
		if other != fingerprint {
			return fmt.Errorf("the remote %s: %s answers as the cluster %s and not as %s, which it was before", t.Name, r.candidate, other, fingerprint)
		}
	}

	return nil
}

// unanswered is a candidate's error when no answer came back from it: its name didn't resolve, its dial failed, or it timed out first.
type unanswered struct {
	err error
}

// Error is the text of the candidate's error.
func (u unanswered) Error() string {
	return u.err.Error()
}

// Unwrap gives the candidate's error.
func (u unanswered) Unwrap() error {
	return u.err
}

// afterAnswer reports whether err, a candidate's, came after an answer from it.
func afterAnswer(err error) bool {
	_, ok := errors.AsType[unanswered](err)

	return !ok
}

// WhyUnread returns why a read failed, as one line of text to put into a part
// of the model. err is the error of the read, and its line breaks become
// commas.
//
// ctx is the context that the read ran under, and read is a few words that name
// the read, such as "the pools' read". If the deadline of ctx passed, the text
// is read, then "took over" with [RequestTimeout], then the error, as in "the
// pools' read took over 30s: context deadline exceeded". It names
// RequestTimeout whatever the deadline of ctx was, so give the read that limit.
func WhyUnread(ctx context.Context, read string, err error) string {
	text := oneLine(err)

	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Sprintf("%s took over %s: %s", read, RequestTimeout, text)
	}

	return text
}

// oneLine is err's text on one line.
func oneLine(err error) string {
	return strings.ReplaceAll(err.Error(), "\n", ", ")
}

// Unresolved reports whether err is from a host name that didn't resolve. If
// err wraps a [net.DNSError], it returns the name that was looked up and true.
// For any other error it returns "" and false.
func Unresolved(err error) (name string, ok bool) {
	lookup, ok := errors.AsType[*net.DNSError](err)
	if !ok {
		return "", false
	}

	return lookup.Name, true
}

// undialed reports whether err, of a connection, is from its dial or from the lookup of its name.
func undialed(err error) bool {
	_, unresolved := Unresolved(err)

	return unresolved || incustls.IsConnectionError(err)
}

// candidates are the entries, then the nodes of Addresses by name.
func (t *Target) candidates() []string {
	urls := slices.Clone(t.Entries)

	for _, name := range slices.Sorted(maps.Keys(t.Addresses)) {
		urls = append(urls, "https://"+t.Addresses[name])
	}

	return urls
}

// readCandidate asks one candidate for GET /1.0, then for its members when it is clustered, all within RequestTimeout. ctx ends once a candidate answers as a member. Its error is unanswered when, while ctx went on, no answer to GET /1.0 came back: a name didn't resolve, the dial failed or RequestTimeout passed. It has the server beside the error when, while ctx went on, the list of the members failed or was empty.
func readCandidate(ctx context.Context, t *Target, candidate string) (*api.Server, []api.ClusterMember, error) {
	probe, cancel := context.WithTimeout(ctx, RequestTimeout)
	defer cancel()

	srv, server, err := t.connect(probe, candidate)
	if err != nil && ctx.Err() == nil && (undialed(err) || errors.Is(err, context.DeadlineExceeded)) {
		return nil, nil, unanswered{err}
	}

	if err != nil {
		return nil, nil, err
	}

	if !server.Environment.ServerClustered {
		return server, nil, nil
	}

	members, err := srv.GetClusterMembers()
	if err == nil && len(members) == 0 {
		err = errors.New("its list of members is empty")
	}

	if err != nil && ctx.Err() == nil {
		return server, nil, err
	}

	if err != nil {
		return nil, nil, err
	}

	return server, members, nil
}

// setCluster fills the core from the answers of the member at candidate. A member is a node at the address the cluster lists for it, unless Addresses has one.
func (t *Target) setCluster(c *model.Cluster, candidate string, server *api.Server, members []api.ClusterMember) {
	c.Server = &model.Server{
		Version:     server.Environment.ServerVersion,
		Config:      map[string]string{},
		Address:     hostPort(candidate),
		Fingerprint: server.Environment.CertificateFingerprint,
	}

	for key, value := range server.Config {
		if !model.Secret(key) {
			c.Server.Config[key] = value
		}
	}

	for _, m := range members {
		address := hostPort(m.URL)

		c.Members[m.ServerName] = model.Member{
			Address:       address,
			Roles:         m.Roles,
			Status:        model.MemberStatus(m.Status),
			Message:       m.Message,
			Architecture:  m.Architecture,
			FailureDomain: m.FailureDomain,
			Groups:        m.Groups,
		}

		_, given := t.Addresses[m.ServerName]
		if !given {
			c.Nodes[m.ServerName] = model.Node{Address: address}
		}
	}
}

// holdOutsiders holds each node of c that is no member of its formed real cluster to a certificate of its own: its pin, or without Pins the one it presents now. A node without either is held to the cluster's.
func (t *Target) holdOutsiders(ctx context.Context, c *model.Cluster) {
	if t.Insecure || c.Server == nil {
		return
	}

	names := outsiders(c)

	certificates := t.Pins
	if certificates == nil {
		certificates = t.readPresented(ctx, c, names)
	}

	for _, name := range names {
		node := c.Nodes[name]
		node.OwnCertificate = certificates[name]
		c.Nodes[name] = node
	}
}

// outsiders are the nodes of c that aren't members, by name. One at a member's address isn't among them, whatever its name.
func outsiders(c *model.Cluster) []string {
	members := map[string]bool{}
	for _, m := range c.Members {
		members[m.Address] = true
	}

	var names []string

	for _, name := range slices.Sorted(maps.Keys(c.Nodes)) {
		_, member := c.Members[name]
		if !member && !members[c.Nodes[name].Address] {
			names = append(names, name)
		}
	}

	return names
}

// readPresented is the certificate each of the nodes names of c presents, all asked at once. One that presents none is left out.
func (t *Target) readPresented(ctx context.Context, c *model.Cluster, names []string) map[string]string {
	var (
		mu        sync.Mutex
		wg        sync.WaitGroup
		presented = map[string]string{}
	)

	for _, name := range names {
		wg.Go(func() {
			certificate, err := t.presentedAt(ctx, c.Nodes[name].Address)
			if err != nil {
				return // the modules' own reads say why it doesn't answer
			}

			mu.Lock()
			defer mu.Unlock()

			presented[name] = certificate
		})
	}

	wg.Wait()

	return presented
}

// errCertificateRead ends the request presentedAt makes once it has what it was made for.
var errCertificateRead = errors.New("its certificate was read at the handshake")

// presentedAt is the PEM certificate the server at address presents, taken at the TLS handshake without verifying it, within DialTimeout twice. The server is asked nothing.
func (t *Target) presentedAt(ctx context.Context, address string) (string, error) {
	unverified := *t
	unverified.ServerCertificate, unverified.Insecure = "", true

	client, err := unverified.HTTPClient()
	if err != nil {
		return "", err
	}

	defer client.CloseIdleConnections() // it ends a dial that outlived its request

	bounded, stop := context.WithTimeout(ctx, 2*DialTimeout)
	defer stop()

	cancellable, cancel := context.WithCancelCause(bounded)
	defer cancel(nil)

	req, err := http.NewRequestWithContext(cancellable, http.MethodGet, "https://"+address+"/1.0", nil)
	if err != nil {
		return "", err
	}

	via, err := nodeProxy(req)
	if err != nil {
		return "", err
	}

	// A proxy reached over TLS has its handshake first.
	proxies := 0
	if via != nil && via.Scheme == "https" {
		proxies = 1
	}

	presented := make(chan []byte, 1)
	trace := &httptrace.ClientTrace{TLSHandshakeDone: func(state tls.ConnectionState, err error) {
		switch {
		case err != nil:
		case proxies > 0:
			proxies--
		default:
			presented <- state.PeerCertificates[0].Raw

			cancel(errCertificateRead)
		}
	}}

	resp, err := client.Do(req.WithContext(httptrace.WithClientTrace(cancellable, trace)))
	if err == nil {
		_ = resp.Body.Close()
		err = errors.New("it presents no certificate")
	}

	select {
	case raw := <-presented:
		return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw})), nil
	default:
		return "", err
	}
}

// hostPort is the host and port of a URL, "" when it doesn't parse.
func hostPort(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}

	return u.Host
}
