package module_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"syscall"
	"testing"
	"time"

	"hosaka.cc/virga/module"
)

// ending is how a request ends.
type ending struct {
	ctx       context.Context
	connected bool
	err       error  // nil for an answer
	during    func() // what happens before it ends, nil for nothing
}

// scripted is a RoundTripper that ends each request as the test says, and counts them.
type scripted struct {
	ending

	trips int
}

// RoundTrip ends r as s has it.
func (s *scripted) RoundTrip(r *http.Request) (*http.Response, error) {
	s.trips++
	end := s.ending

	if end.connected {
		httptrace.ContextClientTrace(r.Context()).GotConn(httptrace.GotConnInfo{})
	}

	if end.during != nil {
		end.during()
	}

	if end.err != nil {
		return nil, end.err
	}

	return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: http.NoBody}, nil
}

// late is a context past its deadline that hasn't ended yet, as when the timer of an http.Client fires before the context's.
type late struct {
	context.Context
}

// Deadline is a time that has passed.
func (late) Deadline() (time.Time, bool) {
	return time.Now().Add(-time.Second), true
}

func TestSilence(t *testing.T) {
	const (
		url     = "https://10.0.0.1:8443/1.0"
		refusal = "10.0.0.1:8443 took a request and didn't answer in time, and is not asked again in this observation"
	)

	expired, cancel := context.WithDeadline(t.Context(), time.Now())
	defer cancel()

	cancelled, cancel := context.WithCancel(t.Context())
	cancel()

	// Its own deadline has passed too, after its parent was cancelled.
	abandoned, cancel := context.WithDeadline(cancelled, time.Now())
	defer cancel()

	answered := ending{ctx: t.Context(), connected: true}
	ranOut := ending{ctx: expired, connected: true, err: context.DeadlineExceeded}

	cases := []struct {
		name   string
		before []ending
		url    string
		silent bool
	}{
		{"a request that ran out of time", []ending{ranOut}, url, true},
		{"one that a client's timer ended", []ending{{ctx: late{t.Context()}, connected: true, err: errors.New("net/http: request canceled")}}, url, true},
		{"one to another target", []ending{ranOut}, url + "?target=node-2", false},
		{"one after an answer", []ending{answered, ranOut}, url, false},
		{"a dial that was refused", []ending{{ctx: t.Context(), err: syscall.ECONNREFUSED}}, url, false},
		{"a dial that ran out of time", []ending{{ctx: expired, err: context.DeadlineExceeded}}, url, false},
		{"a connection that broke", []ending{{ctx: t.Context(), connected: true, err: io.ErrUnexpectedEOF}}, url, false},
		{"a cancelled request", []ending{{ctx: cancelled, connected: true, err: context.Canceled}}, url, false},
		{"a cancelled request past its deadline", []ending{{ctx: abandoned, connected: true, err: context.Canceled}}, url, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := &scripted{}
			transport := module.Silenced(server)

			for _, end := range tc.before {
				server.ending = end

				err := roundTrip(end.ctx, t, transport, url)
				if !errors.Is(err, end.err) {
					t.Fatalf("the request ended with %v, want %v", err, end.err)
				}
			}

			server.ending = answered
			err := roundTrip(t.Context(), t, transport, tc.url)
			asked := server.trips > len(tc.before)

			if tc.silent && (asked || err == nil || err.Error() != refusal) {
				t.Errorf("the next request went out %t and ended with %v, want it refused with %q", asked, err, refusal)
			}

			if !tc.silent && (!asked || err != nil) {
				t.Errorf("the next request went out %t and ended with %v, want it answered", asked, err)
			}
		})
	}
}

func TestSilenceEndsWithAnAnswer(t *testing.T) {
	const url = "https://10.0.0.1:8443/1.0"

	expired, cancel := context.WithDeadline(t.Context(), time.Now())
	defer cancel()

	server := &scripted{}
	transport := module.Silenced(server)

	// While the first request waits for its answer, a second one runs out of time and a third is refused.
	server.ending = ending{connected: true, during: func() {
		server.ending = ending{connected: true, err: context.DeadlineExceeded}

		for range 2 {
			err := roundTrip(expired, t, transport, url)
			if err == nil {
				t.Error("a request past its deadline was answered")
			}
		}
	}}

	err := roundTrip(t.Context(), t, transport, url)
	if err != nil || server.trips != 2 {
		t.Fatalf("after %d requests that went out the first ended with %v, want 2 and its answer", server.trips, err)
	}

	server.ending = ending{connected: true}

	err = roundTrip(t.Context(), t, transport, url)
	if err != nil {
		t.Errorf("the request after the answer ended with %v, want it answered", err)
	}
}

// roundTrip is the error of a GET of url through transport within ctx.
func roundTrip(ctx context.Context, t *testing.T, transport http.RoundTripper, url string) error {
	t.Helper()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}

	resp, err := transport.RoundTrip(req)
	if err != nil {
		return err
	}

	return resp.Body.Close()
}
