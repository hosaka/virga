// Package incusos is the module that owns a node's operating system, through the node's IncusOS API.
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

// Route is a way to a node's IncusOS API.
type Route string

// The routes, in the order a client tries them, but for the members under maintenance, which it tries by RouteMember after RouteFallback.
const (
	RouteDirect   Route = "direct"   // the node's own address, /os
	RouteMember   Route = "member"   // another member, /os with ?target=
	RouteFallback Route = "fallback" // the node's fallback listener
)

// Endpoint is where a node's IncusOS API can be reached.
type Endpoint struct {
	Name           string   // the node's member name, for ?target=
	Address        string   // host:port of its Incus API, "" when the node is reached by its other routes alone
	Via            []string // other members' host:port, tried in order. Empty when the node isn't a member.
	Fallback       string   // host:port of its fallback listener, "" when unknown
	ViaMaintenance []string // like Via, of the members under maintenance, which can be off or hang, so tried after Fallback
}

// Client reaches one node's IncusOS API by the first route that answers, starting at the one that answered last. It is for one goroutine at a time. Each request gets module.RequestTimeout, unless the client is from Within.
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

// AnswerLost reports whether err is of a change that went out and got no whole answer, so the node may have carried it out. It isn't when the change never left, nor when an answer refused it.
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

// ErrorAnswer is the error answer to the change err is of, its status and what it says, whether the node gave it or a host on the way. "" when the change got none, as one that never left.
func ErrorAnswer(err error) string {
	r, _ := errors.AsType[refused](err)

	return r.answer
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

// NewClient is a client for the node at e, presenting the target's client certificate. A redirect is an error answer to it.
func NewClient(t *module.Target, e Endpoint) (*Client, error) {
	client, err := t.HTTPClient()
	if err != nil {
		return nil, err
	}

	// IncusOS's API sends none, and the URL of one can have what the node was sent.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	return &Client{endpoint: e, http: client}, nil
}

// NodeClient is a client for node's IncusOS API by every route c and t's earlier model give it. t is the target for node's own address, from Target.To or Action.To.
func NodeClient(t *module.Target, c *model.Cluster, node string) (*Client, error) {
	return NewClient(t, endpoint(t, c, node))
}

// Within is a copy of the client that gives each request d, and starts at the route that answered last.
func (c *Client) Within(d time.Duration) *Client {
	bounded := *c.http
	bounded.Timeout = d

	within := *c
	within.http = &bounded

	return &within
}

// Route is the route that answered last, "" before any answer.
func (c *Client) Route() Route {
	if c.last == nil {
		return ""
	}

	return c.last.route
}

// Get decodes the metadata of path, such as "/1.0/system/update", into out. It tries the route that answered last first, then the others in order.
func (c *Client) Get(ctx context.Context, path string, out any) error {
	return c.Do(ctx, http.MethodGet, path, nil, out)
}

// Do sends a request and decodes its metadata into out. A GET goes as Get says, any other method by the route that answered last and no other. An error status the node answered with is marked with plan.Final.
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

	return fmt.Errorf("GET %s: no route to %s answers: %w", ref, c.endpoint.Name, join(reasons...))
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
			return nil, false, refusal(method, errors.New(status), status)
		}

		return nil, true, plan.Final(refusal(method, fmt.Errorf("%s %s: %s", method, ref, status), status))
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

// Journal is the message of each entry of unit's journal in the current boot, the last entries of them.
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

// BootID is the kernel's id of the node's current boot, which its journal gives each entry.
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
