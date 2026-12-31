// Package incusos is the module of Virga that owns the operating system of the
// nodes of a cluster. It reads what the IncusOS API of each node says, it
// updates and reboots the members, it creates the local storage pools of a
// node, and it builds the image that installs a node.
//
// A node is a machine, and a member is a node that Incus counts in the cluster.
// Each node has an IncusOS API of its own beside its Incus API. A release is
// one version of IncusOS with its applications. A cluster is a real cluster or
// an environment, which is a virtual cluster that Virga builds for tests.
//
// Virga observes a cluster to build the model, which is the state of the
// cluster as Virga read it at one moment. An observation changes nothing on the
// cluster. Each module owns one part of the model.
//
// To load the module, add a [Module] to the Modules of your
// [hosaka.cc/virga.Setup]. A module of your own then uses this package in four
// ways. It reads the part of this module, it uses the checks of this module, it
// sends requests to the IncusOS API of a node, and it takes part in an update
// or a reboot. Start with [State] and [NodeClient].
//
// # The part
//
// [From] returns the part of this module in a model, which is a [State]. It has
// a [Node] for each node, with the release that runs, the release that is
// staged, the applications, the drives, the pools and the security state. A
// node that didn't answer has the reason in its Unread.
//
// A module that reads the part must name "incusos" in its Reads, so that Virga
// observes this module first. [Staged], [BootsAnother] and [Offered] answer
// common questions about the part.
//
// # The checks
//
// A check is a function that judges a model. [Ready], [Diagnosable] and
// [Trusted] judge every node, and virga status runs them. [NodeReady] and
// [Rebooted] return a check for one node. Give a check to a gate, a wait or a
// postcondition of a plan.
//
// # The IncusOS API of a node
//
// [NodeClient] returns a [Client] for one node. It takes a [module.Target],
// which is the cluster as a module reaches it. [Client.Get] reads from the API,
// and [Client.Do] sends a change. The client knows more than one route to the
// node: the node's own address, another member that passes the request on, and
// the fallback listener. The fallback listener is a second way into the API,
// which IncusOS opens when Incus fails to start.
//
// [PowerOff], [RestartIncus] and [Journal] each send one request from a step of
// a plan. [AnswerLost] and [ErrorAnswer] say what happened to a change that
// failed.
//
// # An update or a reboot
//
// An operation is a command that changes a cluster. It builds a plan from the
// model: gates that must hold before the first step, steps that each change one
// thing, waits, and postconditions that say that the operation worked. This
// module has two operations, [Update] and [Reboot], which are the commands
// virga incusos update and virga incusos reboot.
//
// A module takes part in them with a hook, which is an interface that the
// module implements. When Virga builds the plan, it calls the hooks of every
// loaded module, and each hook adds entries of its own to the plan:
//
//   - [Rebooter] adds entries before and after the reboot of each member.
//   - [Evacuator] decides that the instances on a member stop where they are
//     when Incus evacuates the member. [RollEvacuator] says so ahead for a
//     member that an update reboots later.
//   - [Updater] adds entries to the first part of an update and before its
//     first reboot.
//   - [Orderer] puts the members of an update in an order.
//   - [RebootRequirer] has an update reboot a member that runs the new release
//     already.
//
// Virga saves a record of each operation, and virga operation resume goes on
// with an operation that stopped. Virga then builds the plan again and calls
// the hooks again. [EvacuationBegan], [RebootBegan], [RestoreBegan],
// [RebootOver], [CheckBegan] and [LaterEvacuationBegan] tell a hook how far the
// earlier run got.
//
// # Storage and install media
//
// [StorageGates] and [StorageSteps] add to a plan the entries that create local
// storage pools on a node. Virga's own modules call them when a cluster forms
// and when a node joins. [Media] writes the image that installs IncusOS on a
// real node. Both work from the topology, which is the description of a
// cluster: its nodes and their drives.
package incusos

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
)

// Route names a way to the IncusOS API of a node. The part of this module has
// the route that answered for each node, and virga status prints it in the
// column ROUTE.
type Route string

// The routes to the IncusOS API of a node. A [Client] tries them in this order:
// RouteDirect, then RouteMember through each member that is up, then
// RouteFallback, and then RouteMember through each member that is under
// maintenance.
const (
	// RouteDirect is the node's own address. The Incus of the node passes a
	// request under /os on to IncusOS.
	RouteDirect Route = "direct"

	// RouteMember is the address of another member. Its Incus passes a
	// request under /os with ?target=<node> on to the node.
	RouteMember Route = "member"

	// RouteFallback is the fallback listener of the node, which IncusOS
	// opens when Incus fails to start.
	RouteFallback Route = "fallback"
)

// Endpoint says where the IncusOS API of one node can be reached. [NodeClient]
// builds the Endpoint of a node from a model, so a module usually doesn't fill
// one in. [NewClient] takes an Endpoint that you made yourself.
type Endpoint struct {
	// Name is the name of the node as a member. A request through another
	// member names it in ?target=.
	Name string

	// Address is the host and port of the Incus API of the node. If it is
	// "", the client doesn't try the node's own address.
	Address string

	// Via are the hosts and ports of the other members that can pass a
	// request on, in the order to try them. It is empty for a node that
	// isn't a member.
	Via []string

	// Fallback is the host and port of the fallback listener of the node.
	// If it is "", the client doesn't try the listener.
	Fallback string

	// ViaMaintenance is as Via, for the members that are under maintenance,
	// such as an evacuated member. Such a member can be off, or it can take
	// a request and never answer, so the client tries these after Fallback.
	ViaMaintenance []string
}

// Client sends requests to the IncusOS API of one node. It knows several routes
// to the node and uses the first route that answers, so the same code reaches a
// node whose own Incus is down.
//
// Make a Client with [NodeClient]. A Client is for one goroutine at a time.
// Each request has [module.RequestTimeout], unless the client comes from
// [Client.Within].
//
// The client remembers the route that answered last. [Client.Get] tries that
// route first, and a request that isn't a GET goes by that route alone.
type Client struct {
	endpoint Endpoint
	http     *http.Client
	last     *hop // the hop that answered last, nil before any answer
}

// hop is a route to the node through one host.
type hop struct {
	route  Route
	host   string
	target string // the node's name for ?target=, "" when the host is the node's own
}

// lost is the error of a change that went out whole and got no whole answer.
type lost struct {
	err error
}

// Error is the text of the change's error.
func (l lost) Error() string {
	return l.err.Error()
}

// Unwrap gives the change's error.
func (l lost) Unwrap() error {
	return l.err
}

// AnswerLost reports whether err is the error of a change that left this
// machine whole and got no whole answer. The node may have carried such a
// change out, so look at the node before you send the change again.
//
// A change is a request of [Client.Do] that isn't a GET. AnswerLost reports
// false when the change never left, when an error answer refused it, and for
// the error of a GET.
func AnswerLost(err error) bool {
	_, ok := errors.AsType[lost](err)

	return ok
}

// refused is the error of a change that was answered with an error.
type refused struct {
	err    error
	answer string
}

// Error is the text of the change's error.
func (r refused) Error() string {
	return r.err.Error()
}

// Unwrap gives the change's error.
func (r refused) Unwrap() error {
	return r.err
}

// ErrorAnswer returns the error answer that refused a change, where err is the
// error of that change from [Client.Do]. The text is the status of the answer,
// such as "400 Bad Request", and then the error text of the answer when it has
// one. The node can be the origin of the answer, and so can a host on the way
// to the node.
//
// It returns "" when err is not from a change that an error answer refused, for
// example because the change never left this machine.
func ErrorAnswer(err error) string {
	r, _ := errors.AsType[refused](err)

	return r.answer
}

// withStatus is the error of an error answer and its HTTP status.
type withStatus struct {
	err    error
	status int
}

// Error is the text of the request's error.
func (w withStatus) Error() string {
	return w.err.Error()
}

// Unwrap gives the request's error.
func (w withStatus) Unwrap() error {
	return w.err
}

// noRoute is the error of a GET that no route answered.
type noRoute struct {
	err error
}

// Error is the text of the GET's error.
func (n noRoute) Error() string {
	return n.err.Error()
}

// Unwrap gives the GET's error.
func (n noRoute) Unwrap() error {
	return n.err
}

// unwritten reports whether err is of a write to the connection that failed. net/http traces a request as written before it flushes it.
func unwritten(err error) bool {
	op, ok := errors.AsType[*net.OpError](err)

	return ok && op.Op == "write"
}

// noAnswer is err of a request by method that went out and got no whole answer, lost when it was a change.
func noAnswer(method string, err error) error {
	if method == http.MethodGet {
		return err
	}

	return lost{err}
}

// refusal is err of a request by method that was answered with the error answer, which it keeps when it was a change.
func refusal(method string, err error, answer string) error {
	if method == http.MethodGet {
		return err
	}

	return refused{err: err, answer: answer}
}

// minRequest is fewer bytes than any request takes, and more than what TLS writes on its own takes together: an alert, a close and the reply to a key update.
const minRequest = 100

// NewClient returns a client for the node whose routes e has. The client
// presents the client certificate of the target t and verifies the servers as t
// does. NewClient sends no request, and it returns an error when the
// certificates of t can't be read.
//
// The client follows no redirect. It takes a redirect as an error answer.
//
// Most callers use [NodeClient], which builds the Endpoint from a model.
func NewClient(t *module.Target, e Endpoint) (*Client, error) {
	client, err := t.HTTPClient()
	if err != nil {
		return nil, err
	}

	// IncusOS's API sends none, and the URL of one can have what the node was sent.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	return &Client{endpoint: e, http: client}, nil
}

// NodeClient returns a client for the IncusOS API of node, with every route to
// the node that the model c gives:
//
//   - The node's own address.
//   - Each other member that isn't Offline, when the node is a member.
//   - The fallback listener of the node, when its port is known.
//
// The port of the fallback listener is fixed on the nodes of an environment,
// which is a virtual cluster. On a real cluster, NodeClient takes the port from
// the part of this module in the Earlier of t, and otherwise from the part in
// c. c can be a model that has no part of this module yet.
//
// t must be the target for requests to the node's own address. In an
// observation, get it from [module.Target.To]. In a step of a plan, get it from
// [plan.Action.To]:
//
//	client, err := incusos.NodeClient(a.To(c, node), c, node)
//
// NodeClient sends no request. It returns an error when the certificates of t
// can't be read.
func NodeClient(t *module.Target, c *model.Cluster, node string) (*Client, error) {
	return NewClient(t, endpoint(t, c, node))
}

// Within returns a copy of the client whose requests have d each, in place of
// [module.RequestTimeout]. The copy starts at the route that answered c last.
// Use it for a request that IncusOS answers only when the work is done, such as
// the wipe of a drive.
func (c *Client) Within(d time.Duration) *Client {
	bounded := *c.http
	bounded.Timeout = d

	within := *c
	within.http = &bounded

	return &within
}

// Route returns the route that answered the client last. It returns "" before
// any route answered.
func (c *Client) Route() Route {
	if c.last == nil {
		return ""
	}

	return c.last.route
}

// Get sends a GET for path on the IncusOS API, such as "/1.0/system/update",
// and decodes the metadata of the answer into out, as JSON. path can have a
// query. If out is nil, Get drops the metadata.
//
// Get tries the route that answered last first, and then the other routes in
// order, until one answers. If ctx has a deadline, a route through another
// member gets only a share of the time that is left, because a member can take
// a request and never answer. After that share, Get also asks the next route.
// When no route answers, the error has the reason of each route.
//
// A route doesn't answer when the request fails, when the status is 502 or 503,
// and when another member answers 500. Any other error status is the answer of
// the node. Get then returns an error that is marked with [plan.Final], so a
// step that returns it fails at once.
func (c *Client) Get(ctx context.Context, path string, out any) error {
	return c.Do(ctx, http.MethodGet, path, nil, out)
}

// Do sends a request with method for path on the IncusOS API, and decodes the
// metadata of the answer into out, as JSON. body is the value that Do sends as
// JSON, or nil for a request without a body. out can be nil.
//
// A GET works as [Client.Get] says. Any other method is a change. Do sends a
// change once, by the route that answered last and by no other route. If no
// route answered yet, Do first sends GET /1.0 to find one.
//
// The error of a change says what happened to the change:
//
//   - If an error answer refused the change, [ErrorAnswer] returns that answer.
//     If the answer is the node's own, the error is also marked with
//     [plan.Final].
//   - If the change went out and no whole answer came back, [AnswerLost]
//     reports true. The node may have carried the change out.
//   - With any other error, the change didn't go out whole, or its answer came
//     back and didn't decode into out.
func (c *Client) Do(ctx context.Context, method, path string, body, out any) error {
	ref, err := url.Parse(path)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}

	var payload []byte

	if body != nil {
		payload, err = json.Marshal(body)
		if err != nil {
			return fmt.Errorf("%s %s: %w", method, path, err)
		}
	}

	if method == http.MethodGet {
		return c.first(ctx, ref, payload, out)
	}

	if c.last == nil {
		err := c.Get(ctx, "/1.0", nil)
		if err != nil {
			return err
		}
	}

	metadata, _, err := c.send(ctx, *c.last, method, ref, payload)
	if err != nil {
		return err
	}

	return decode(method, ref, metadata, out)
}

// reply is what a request by one of a node's hops ended with.
type reply struct {
	hop      int // its place among the hops
	metadata json.RawMessage
	answered bool // whether the route answered, with an error too
	err      error
}

// first sends a GET by each hop in turn, until one answers. A hop that fails starts the next, and so does one whose share of the time has passed, which is still asked beside it.
func (c *Client) first(ctx context.Context, ref *url.URL, payload []byte, out any) error {
	var asked sync.WaitGroup
	defer asked.Wait()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel() // ends the hops still asked once one has answered

	var (
		hops    = c.hops()
		replies = make([]*reply, len(hops)) // nil until the hop's request ended
		ended   = make(chan reply, len(hops))
		started int
		share   <-chan time.Time // of the hop started last
	)

	start := func() {
		i := started
		if i == len(hops) {
			return
		}

		started++
		share = hops[i].share(ctx, len(hops)-i)

		asked.Go(func() {
			metadata, answered, err := c.send(ctx, hops[i], http.MethodGet, ref, payload)
			ended <- reply{hop: i, metadata: metadata, answered: answered, err: err}
		})
	}

	start()

	for left := len(hops); left > 0; {
		select {
		case <-share:
			start()
		case r := <-ended:
			left--
			replies[r.hop] = &r

			best := bestOf(replies)
			if best != nil {
				c.last = &hops[best.hop]

				return best.decode(ref, out)
			}

			if !r.answered && r.hop == started-1 {
				start()
			}
		}
	}

	reasons := make([]error, len(hops))
	for i, h := range hops {
		reasons[i] = fmt.Errorf("%s %s: %w", h.route, h.host, replies[i].err)
	}

	return noRoute{fmt.Errorf("GET %s: no route to %s answers: %w", ref, c.endpoint.Name, join(reasons...))}
}

// bestOf is the reply that counts, nil while none does. A hop's error, such as the refusal of a listener that doesn't trust the client, counts only once no hop before it is still asked.
func bestOf(replies []*reply) *reply {
	waiting := false

	for _, r := range replies {
		switch {
		case r == nil:
			waiting = true
		case r.answered && (r.err == nil || !waiting):
			return r
		}
	}

	return nil
}

// decode is the reply's error, or else that of its metadata decoded into out.
func (r *reply) decode(ref *url.URL, out any) error {
	if r.err != nil {
		return r.err
	}

	return decode(http.MethodGet, ref, r.metadata, out)
}

// hops are the node's routes in the order they are tried: the one that answered last, then the others in order.
func (c *Client) hops() []hop {
	var hops []hop

	if c.endpoint.Address != "" {
		hops = append(hops, hop{route: RouteDirect, host: c.endpoint.Address})
	}

	for _, host := range c.endpoint.Via {
		hops = append(hops, hop{route: RouteMember, host: host, target: c.endpoint.Name})
	}

	if c.endpoint.Fallback != "" {
		hops = append(hops, hop{route: RouteFallback, host: c.endpoint.Fallback})
	}

	for _, host := range c.endpoint.ViaMaintenance {
		hops = append(hops, hop{route: RouteMember, host: host, target: c.endpoint.Name})
	}

	if c.last == nil {
		return hops
	}

	last := *c.last

	return append([]hop{last}, slices.DeleteFunc(hops, func(h hop) bool { return h == last })...)
}

// share fires once h, with left hops to go and h among them, has had its share of the time ctx has left. It never does for the node's own address and its listener, which have all of it. A member can take a request and never answer.
func (h hop) share(ctx context.Context, left int) <-chan time.Time {
	deadline, ok := ctx.Deadline()
	if !ok || h.route != RouteMember {
		return nil
	}

	return time.After(time.Until(deadline) / time.Duration(left))
}

// send makes one request by h and gives the metadata of its answer. When answered is false the route didn't answer, and err says why.
func (c *Client) send(ctx context.Context, h hop, method string, ref *url.URL, payload []byte) (metadata json.RawMessage, answered bool, err error) {
	var (
		wentOut atomic.Bool
		conn    net.Conn // the request's connection, nil before it has one
		before  int64    // what conn had taken when the request got it
	)

	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		GotConn:      func(info httptrace.GotConnInfo) { conn, before = info.Conn, module.Written(info.Conn) },
		WroteRequest: func(info httptrace.WroteRequestInfo) { wentOut.Store(info.Err == nil) },
	})

	req, err := http.NewRequestWithContext(ctx, method, h.url(ref), bytes.NewReader(payload))
	if err != nil {
		return nil, false, err
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err // the URL is the hop's, which the caller names
		}

		// A request traced as written may still wait to be flushed when the connection breaks, and err can be of the read beside it.
		if wentOut.Load() && module.Written(conn)-before >= minRequest && !unwritten(err) {
			err = noAnswer(method, err)
		}

		return nil, false, err
	}

	defer resp.Body.Close()

	var envelope api.Response

	decodeErr := json.NewDecoder(resp.Body).Decode(&envelope)

	if resp.StatusCode >= http.StatusMultipleChoices || envelope.Type == api.ErrorResponse {
		status := strings.TrimSpace(resp.Status + " " + envelope.Error)
		if !h.answers(resp.StatusCode) {
			return nil, false, withStatus{err: refusal(method, errors.New(status), status), status: resp.StatusCode}
		}

		return nil, true, plan.Final(withStatus{err: refusal(method, fmt.Errorf("%s %s: %s", method, ref, status), status), status: resp.StatusCode})
	}

	if decodeErr != nil {
		return nil, true, noAnswer(method, fmt.Errorf("%s %s: %w", method, ref, decodeErr))
	}

	return envelope.Metadata, true, nil
}

// decode decodes metadata, of the answer to the request by method for ref, into out. A nil out takes none.
func decode(method string, ref *url.URL, metadata json.RawMessage, out any) error {
	if out == nil {
		return nil
	}

	err := json.Unmarshal(metadata, out)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, ref, err)
	}

	return nil
}

// url is ref on h's host, under /os.
func (h hop) url(ref *url.URL) string {
	u := url.URL{Scheme: "https", Host: h.host, Path: "/os" + ref.Path, RawQuery: ref.RawQuery}

	if h.target != "" {
		query := ref.Query()
		query.Set("target", h.target)
		u.RawQuery = query.Encode()
	}

	return u.String()
}

// answers is whether an error status by h is the node's answer, rather than a route that can't reach the node.
func (h hop) answers(status int) bool {
	switch status {
	case http.StatusBadGateway, http.StatusServiceUnavailable:
		return false
	case http.StatusInternalServerError:
		return h.route != RouteMember
	default:
		return true
	}
}

// Journal returns the messages of the last entries that the journal of the node
// has for unit in the current boot. unit is the name of a service, such as
// "incus" or "incus-osd", and entries is how many entries to ask for. Journal
// leaves out an entry whose message isn't text.
func (c *Client) Journal(ctx context.Context, unit string, entries int) ([]string, error) {
	query := url.Values{"unit": {unit}, "boot": {"0"}, "entries": {strconv.Itoa(entries)}}

	var journal []map[string]any

	err := c.Get(ctx, "/1.0/debug/log?"+query.Encode(), &journal)
	if err != nil {
		return nil, err
	}

	messages := make([]string, 0, len(journal))

	for _, entry := range journal {
		message, ok := entry["MESSAGE"].(string)
		if ok {
			messages = append(messages, message)
		}
	}

	return messages, nil
}

// BootID returns the id that the kernel gave to the current boot of the node.
// Two different ids show that the node booted again.
//
// BootID reads the id from one entry of the node's journal. It returns an error
// when the journal can't be read and when it gives no entry with an id.
func (c *Client) BootID(ctx context.Context) (string, error) {
	const path = "/1.0/debug/log?boot=0&entries=1"

	var journal []struct {
		BootID string `json:"_BOOT_ID"`
	}

	err := c.Get(ctx, path, &journal)
	if err != nil {
		return "", err
	}

	if len(journal) == 0 || journal[0].BootID == "" {
		return "", fmt.Errorf("GET %s: no entry with a boot id", path)
	}

	return journal[0].BootID, nil
}

// join is errors.Join on one line: the errors that aren't nil joined by ", ", one alone as it is, nil when every one is.
func join(errs ...error) error {
	errs = slices.DeleteFunc(errs, func(err error) bool { return err == nil })

	switch len(errs) {
	case 0:
		return nil
	case 1:
		return errs[0]
	}

	return joined(errs)
}

// joined is errors reported on one line, each still found by errors.Is and errors.As.
type joined []error

// Error is the text of each error, joined by ", ".
func (j joined) Error() string {
	texts := make([]string, len(j))
	for i, err := range j {
		texts[i] = err.Error()
	}

	return strings.Join(texts, ", ")
}

// Unwrap is the errors joined.
func (j joined) Unwrap() []error {
	return j
}
