package module

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// silence is what one observation learns of the hosts that take a request and never answer. A key is a request's host, its ?target= and which API it is for.
type silence struct {
	mu       sync.Mutex
	answered map[silenceKey]bool // for good
	silent   map[silenceKey]bool // none of them answered
}

// silenceKey is whom a request asks.
type silenceKey struct {
	host   string // host:port as the request's URL has it
	target string // the member host passes the request on to, "" for host itself
	os     bool   // for the IncusOS API, which Incus serves under /os and which can hang alone
}

// keyOf is whom r asks.
func keyOf(r *http.Request) silenceKey {
	return silenceKey{host: r.URL.Host, target: r.URL.Query().Get("target"), os: strings.HasPrefix(r.URL.Path, "/os/")}
}

// refusal is the error of a request to k while it is silent.
func (k silenceKey) refusal() error {
	request := "a request"
	if k.target != "" {
		request += " for " + k.target
	}

	return fmt.Errorf("%s took %s and didn't answer in time, and is not asked again in this observation", k.host, request)
}

func newSilence() *silence {
	return &silence{answered: map[silenceKey]bool{}, silent: map[silenceKey]bool{}}
}

// wrap is next, which fails at once for a key that is silent and learns from every other request.
func (s *silence) wrap(next http.RoundTripper) http.RoundTripper {
	return listening{next: next, silence: s}
}

// isSilent reports whether k took a request, didn't answer in time and hasn't answered another.
func (s *silence) isSilent(k silenceKey) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.silent[k]
}

// incusInDoubt reports whether host's own IncusOS API is silent and its Incus hasn't answered.
func (s *silence) incusInDoubt(host string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.silent[silenceKey{host: host, os: true}] && !s.answered[silenceKey{host: host}]
}

// answer notes that k answered.
func (s *silence) answer(k silenceKey) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.answered[k] = true
	delete(s.silent, k)
}

// miss notes that k took a request and didn't answer in time.
func (s *silence) miss(k silenceKey) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.answered[k] {
		s.silent[k] = true
	}
}

// listening is a transport whose requests a silence learns from.
type listening struct {
	next    http.RoundTripper
	silence *silence
}

// RoundTrip sends r unless its key is silent. The answer is passed on as it is, since the body of an upgrade is written to.
func (l listening) RoundTrip(r *http.Request) (*http.Response, error) {
	key := keyOf(r)

	if l.silence.isSilent(key) {
		if r.Body != nil {
			_ = r.Body.Close()
		}

		return nil, key.refusal()
	}

	var connected atomic.Bool

	trace := &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }}

	resp, err := l.next.RoundTrip(r.WithContext(httptrace.WithClientTrace(r.Context(), trace)))

	switch {
	case err == nil:
		l.silence.answer(key)
	case connected.Load() && timeUp(r.Context()):
		l.silence.miss(key)
	}

	return resp, err
}

// timeUp reports whether ctx's deadline passed before anyone cancelled it. An http.Client ends a request by a timer of its own, which can fire before ctx's.
func timeUp(ctx context.Context) bool {
	if ctx.Err() != nil {
		return errors.Is(ctx.Err(), context.DeadlineExceeded)
	}

	deadline, ok := ctx.Deadline()

	return ok && !time.Now().Before(deadline)
}
