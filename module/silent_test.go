package module_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"syscall"
	"testing"
	"time"

	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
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
		url        = "https://10.0.0.1:8443/1.0"
		osURL      = "https://10.0.0.1:8443/os/1.0"
		refusal    = "10.0.0.1:8443 took a request and didn't answer in time, and is not asked again in this observation"
		refusalFor = "10.0.0.1:8443 took a request for node-2 and didn't answer in time, and is not asked again in this observation"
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
		name    string
		url     string
		before  []ending // of requests to url
		next    string   // the URL asked after them
		refusal string   // "" when it is answered
	}{
		{"a request that ran out of time", url, []ending{ranOut}, url, refusal},
		{"one that a client's timer ended", url, []ending{{ctx: late{t.Context()}, connected: true, err: errors.New("net/http: request canceled")}}, url, refusal},
		{"one to a target", url + "?target=node-2", []ending{ranOut}, url + "/instances?target=node-2", refusalFor},
		{"one to another target", url, []ending{ranOut}, url + "?target=node-2", ""},
		{"one to the IncusOS API", osURL, []ending{ranOut}, osURL + "/system/update", refusal},
		{"one to the IncusOS API before Incus", osURL, []ending{ranOut}, url, ""},
		{"one to Incus before the IncusOS API", url, []ending{ranOut}, osURL, ""},
		{"one after an answer", url, []ending{answered, ranOut}, url, ""},
		{"a dial that was refused", url, []ending{{ctx: t.Context(), err: syscall.ECONNREFUSED}}, url, ""},
		{"a dial that ran out of time", url, []ending{{ctx: expired, err: context.DeadlineExceeded}}, url, ""},
		{"a connection that broke", url, []ending{{ctx: t.Context(), connected: true, err: io.ErrUnexpectedEOF}}, url, ""},
		{"a cancelled request", url, []ending{{ctx: cancelled, connected: true, err: context.Canceled}}, url, ""},
		{"a cancelled request past its deadline", url, []ending{{ctx: abandoned, connected: true, err: context.Canceled}}, url, ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := &scripted{}
			transport := module.Silenced(server)

			for _, end := range tc.before {
				server.ending = end

				err := roundTrip(end.ctx, t, transport, tc.url)
				if !errors.Is(err, end.err) {
					t.Fatalf("the request ended with %v, want %v", err, end.err)
				}
			}

			server.ending = answered
			err := roundTrip(t.Context(), t, transport, tc.next)
			asked := server.trips > len(tc.before)

			if tc.refusal != "" && (asked || err == nil || err.Error() != tc.refusal) {
				t.Errorf("the next request went out %t and ended with %v, want it refused with %q", asked, err, tc.refusal)
			}

			if tc.refusal == "" && (!asked || err != nil) {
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

// reading is a module that reads through the observation's target.
type reading struct {
	testModule

	read func(ctx context.Context, t *module.Target)
}

// Observe reads.
func (m reading) Observe(ctx context.Context, t *module.Target, _ *model.Cluster, _ json.RawMessage) (any, error) {
	m.read(ctx, t)

	return nil, nil
}

func TestAnIncusThatAnsweredKeepsItsTime(t *testing.T) {
	shortenDial(t, time.Second)

	node := fake.NewNode(t)
	node.Handle("/1.0", server("node-1", false, node.Addr()))

	ended := make(chan struct{})
	t.Cleanup(func() { close(ended) })

	node.HandleFunc("/os/1.0", func(*http.Request) (int, any) {
		<-ended

		return http.StatusServiceUnavailable, "the test is over"
	})

	// Its Incus answered the core, its IncusOS hangs, and its Incus is slow from then on.
	m := reading{testModule: testModule{name: "a"}, read: func(ctx context.Context, observed *module.Target) {
		client, err := observed.HTTPClient()
		if err != nil {
			t.Fatalf("HTTPClient: %v", err)
		}

		client.Timeout = time.Second

		_, err = client.Get(node.URL() + "/os/1.0")
		if err == nil {
			t.Error("the IncusOS that hangs answered")
		}

		node.HandleFunc("/1.0", func(*http.Request) (int, any) {
			time.Sleep(2 * time.Second)

			return http.StatusOK, server("node-1", false, node.Addr())
		})

		_, err = observed.Incus(ctx, node.URL())
		if err != nil {
			t.Errorf("Incus() = %v, want the slow answer", err)
		}
	}}

	_, err := module.Observe(t.Context(), envTarget(t, []*fake.Node{node}), []module.Module{m})
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
}
