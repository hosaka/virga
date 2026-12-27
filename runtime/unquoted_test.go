package runtime_test

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/runtime"
)

// logOf is what r's log has.
func logOf(t *testing.T, r *runtime.Run) string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(r.Dir, "log"))
	if err != nil {
		t.Fatalf("the log: %v", err)
	}

	return string(data)
}

// ask is the status and the body of the answer to a GET of address by client, with the first error of the request and of the body.
func ask(ctx context.Context, client *http.Client, address string) (status int, body string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return 0, "", err
	}

	resp, err := client.Do(req)
	if err != nil {
		return 0, "", err
	}

	defer resp.Body.Close()

	data, err := io.ReadAll(resp.Body)

	return resp.StatusCode, string(data), err
}

func TestAnErrorQuotesNoAnswer(t *testing.T) {
	const secret = "PRIVATE-ANSWER"

	cert, key := fake.ClientCertificate(t)
	r, _ := start(t, runtime.Options{Target: &module.Target{Name: "test", ClientCertificate: cert, ClientKey: key, Insecure: true}})

	client, err := r.Target().HTTPClient()
	if err != nil {
		t.Fatalf("HTTPClient: %v", err)
	}

	node := fake.NewNode(t)

	for _, tc := range []struct {
		name   string
		answer fake.Raw
		want   string // the error's end
		logged string // what the log has for the request
	}{
		{"no HTTP at all", secret + "\r\n\r\n", "the answer isn't HTTP or broke off (*errors.errorString)", "the answer isn't HTTP or broke off (*errors.errorString)"},
		{"no status", "HTTP/1.1 " + secret + "\r\n\r\n", "the answer isn't HTTP or broke off (*errors.errorString)", "the answer isn't HTTP or broke off (*errors.errorString)"},
		{"another version", secret + " 200 OK\r\n\r\n", "the answer isn't HTTP or broke off (*errors.errorString)", "the answer isn't HTTP or broke off (*errors.errorString)"},
		{"a header without a colon", "HTTP/1.1 500 no\r\n" + secret + "\r\n\r\n", "the answer isn't HTTP or broke off (textproto.ProtocolError)", "the answer isn't HTTP or broke off (textproto.ProtocolError)"},
		{"a length that is no number", "HTTP/1.1 200 OK\r\nContent-Length: " + secret + "\r\n\r\n", "the answer isn't HTTP or broke off (*errors.errorString)", "the answer isn't HTTP or broke off (*errors.errorString)"},
		{"a trailer without a colon", "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n1\r\n{\r\n0\r\n" + secret + "\r\n\r\n", "the answer isn't HTTP or broke off (textproto.ProtocolError)", "200"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node.HandleFunc("/1.0", func(*http.Request) (int, any) { return 0, tc.answer })

			before := len(logOf(t, r))

			_, _, err := ask(t.Context(), client, node.URL()+"/1.0")
			if err == nil || !strings.HasSuffix(err.Error(), tc.want) || strings.Contains(err.Error(), secret) {
				t.Errorf("GET = %v, want an error that ends in %q", err, tc.want)
			}

			_, isProtocol := errors.AsType[textproto.ProtocolError](err)
			if isProtocol != strings.Contains(tc.want, "ProtocolError") {
				t.Errorf("GET = %v, which is a textproto.ProtocolError: %t", err, isProtocol)
			}

			lines := logOf(t, r)[before:]
			if !strings.Contains(lines, " GET "+node.URL()+"/1.0 "+tc.logged+" ") || strings.Contains(lines, secret) {
				t.Errorf("the log has\n%s\nwant the request with %q", lines, tc.logged)
			}
		})
	}

	t.Run("a redirect to no URL", func(t *testing.T) {
		node.HandleFunc("/1.0", func(*http.Request) (int, any) {
			return 0, fake.Raw("HTTP/1.1 307 Temporary Redirect\r\nLocation: %zz" + secret + "\r\nContent-Length: 0\r\n\r\n")
		})

		status, _, err := ask(t.Context(), client, node.URL()+"/1.0")
		if err != nil || status != http.StatusTemporaryRedirect {
			t.Errorf("GET = %d, %v, want 307 and no error", status, err)
		}
	})
}

// roundTripFunc is a transport that is a function.
type roundTripFunc func(req *http.Request) (*http.Response, error)

// RoundTrip is the function's answer.
func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestAnErrorKeepsItsText(t *testing.T) {
	hangUp := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}

		if r.URL.Path == "/body" {
			_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Length: 10\r\n\r\n{")
		}

		if r.URL.Path == "/silent" {
			_, _ = conn.Read(make([]byte, 1)) // until the client ends the connection
		}

		_ = conn.Close()
	})

	plain := httptest.NewServer(hangUp)
	t.Cleanup(plain.Close)

	secure := httptest.NewUnstartedServer(hangUp)
	secure.Config.ErrorLog = log.New(io.Discard, "", 0)
	secure.TLS = &tls.Config{ClientAuth: tls.RequireAnyClientCert, MinVersion: tls.VersionTLS13}
	secure.StartTLS()
	t.Cleanup(secure.Close)

	stopped := httptest.NewServer(hangUp)
	stopped.Close()

	brief := func(t *testing.T) context.Context {
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		t.Cleanup(cancel)

		return ctx
	}

	givenUp := func(t *testing.T) context.Context {
		ctx, cancel := context.WithCancelCause(t.Context())
		time.AfterFunc(100*time.Millisecond, func() { cancel(errors.New("the test gave up")) })

		return ctx
	}

	network := func(insecure bool) http.RoundTripper {
		return &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{InsecureSkipVerify: insecure}}
	}

	for _, tc := range []struct {
		name string
		ctx  func(t *testing.T) context.Context
		next http.RoundTripper
		url  string
		want string
	}{
		{"a refused connection", (*testing.T).Context, network(false), stopped.URL, "connection refused"},
		{"no answer", (*testing.T).Context, network(false), plain.URL, "EOF"},
		{"an answer cut short", (*testing.T).Context, network(false), plain.URL + "/body", "unexpected EOF"},
		{"a deadline", brief, network(false), plain.URL + "/silent", "context deadline exceeded"},
		{"a request that was given up", givenUp, network(false), plain.URL + "/silent", "the test gave up"},
		{"no TLS", (*testing.T).Context, network(false), strings.Replace(plain.URL, "http:", "https:", 1), "http: server gave HTTP response to HTTPS client"},
		{"an unknown certificate", (*testing.T).Context, network(false), secure.URL, "tls: failed to verify certificate: x509: "},
		{"a certificate the server wants", (*testing.T).Context, network(true), secure.URL, "remote error: tls: certificate required"},
		{"a transport's own", (*testing.T).Context, roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New("no route") }), plain.URL, "no route"},
		{"a host that isn't there", (*testing.T).Context, network(false), "http://127.0.0.1:0", "dial tcp 127.0.0.1:0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := start(t, runtime.Options{})

			_, _, err := ask(tc.ctx(t), &http.Client{Transport: r.Transport(tc.next)}, tc.url)
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "isn't HTTP") {
				t.Errorf("GET = %v, want an error with %q", err, tc.want)
			}

			lines := logOf(t, r)
			if strings.Contains(lines, "isn't HTTP") {
				t.Errorf("the log has\n%s\nwant the error as it is", lines)
			}
		})
	}
}

// connectedThen is a transport that has a connection for each request and then fails with err.
func connectedThen(err error) http.RoundTripper {
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {
		httptrace.ContextClientTrace(req.Context()).GotConn(httptrace.GotConnInfo{})

		return nil, err
	})
}

func TestAnErrorAfterTheConnection(t *testing.T) {
	refused := &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}
	quoting := errors.New("bad PRIVATE-ANSWER")
	canceled := errors.New("net/http: request canceled")

	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"one that quotes", quoting, "the answer isn't HTTP or broke off (*errors.errorString)"},
		{"a wrapped one that quotes", fmt.Errorf("broken: %w", quoting), "the answer isn't HTTP or broke off (*errors.errorString)"},
		{"a request's that quotes", &url.Error{Op: "Get", URL: "http://node", Err: quoting}, "the answer isn't HTTP or broke off (*errors.errorString)"},
		{"a request's of the network", &url.Error{Op: "Get", URL: "http://node", Err: refused}, `Get "http://node": read tcp: connection reset by peer`},
		{"the network's", fmt.Errorf("broken: %w", refused), "broken: read tcp: connection reset by peer"},
		{"a deadline's", context.DeadlineExceeded, "context deadline exceeded"},
		{"a cancelled request's", context.Canceled, "context canceled"},
		{"of TLS", tls.RecordHeaderError{Msg: "oversized record"}, "tls: oversized record"},
		{"a constant of net/http's", canceled, "net/http: request canceled"},
		{"the one of a retry that waits for a connection", errors.New("net/http: request canceled while waiting for connection"), "net/http: request canceled while waiting for connection"},
		{"the one of a connection that the server closed", errors.New("http: server closed idle connection"), "http: server closed idle connection"},
		{"a constant and something quoted", errors.New(`net/http: request canceled "PRIVATE-ANSWER"`), "the answer isn't HTTP or broke off (*errors.errorString)"},
		{"something quoted around a constant", fmt.Errorf("bad PRIVATE-ANSWER: %w", canceled), "the answer isn't HTTP or broke off (*errors.errorString)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := start(t, runtime.Options{})

			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://node/1.0", nil)
			if err != nil {
				t.Fatalf("NewRequest: %v", err)
			}

			resp, err := r.Transport(connectedThen(tc.err)).RoundTrip(req)
			if err == nil {
				_ = resp.Body.Close()
			}

			if err == nil || err.Error() != tc.want || !errors.Is(err, tc.err) {
				t.Errorf("RoundTrip() = %v, want %q, and that it is %v", err, tc.want, tc.err)
			}

			lines := logOf(t, r)
			if !strings.Contains(lines, " GET http://node/1.0 "+tc.want+" ") {
				t.Errorf("the log has\n%s\nwant the request with %q", lines, tc.want)
			}
		})
	}
}

func TestTheLogSaysThatTheTimeWasUp(t *testing.T) {
	late, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	t.Cleanup(cancel)

	early, cancel := context.WithTimeout(t.Context(), time.Hour)
	t.Cleanup(cancel)

	for _, tc := range []struct {
		name   string
		ctx    context.Context
		err    string
		logged string
	}{
		{"cancelled as the time was up", late, "net/http: request canceled", "net/http: request canceled (timeout)"},
		{"cancelled so while it waited for a connection", late, "net/http: request canceled while waiting for connection", "net/http: request canceled while waiting for connection (timeout)"},
		{"cancelled before that", early, "net/http: request canceled", "net/http: request canceled"},
		{"cancelled without a limit", t.Context(), "net/http: request canceled", "net/http: request canceled"},
		{"something else as the time was up", late, "http: server closed idle connection", "http: server closed idle connection"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := start(t, runtime.Options{})

			req, err := http.NewRequestWithContext(tc.ctx, http.MethodGet, "http://node/1.0", nil)
			if err != nil {
				t.Fatalf("NewRequest: %v", err)
			}

			resp, err := r.Transport(connectedThen(errors.New(tc.err))).RoundTrip(req)
			if err == nil {
				_ = resp.Body.Close()
			}

			if err == nil || err.Error() != tc.err {
				t.Errorf("RoundTrip() = %v, want %q as it is", err, tc.err)
			}

			// The line ends in the time the request took, "0s" or "1ms".
			lines, want := logOf(t, r), regexp.MustCompile(" GET http://node/1.0 "+regexp.QuoteMeta(tc.logged)+` [\d.]+m?s\n`)
			if !want.MatchString(lines) {
				t.Errorf("the log has\n%s\nwant the request with %q", lines, tc.logged)
			}
		})
	}
}

// An http.Client's Timeout ends a request by its context and by a channel at once, and either can win. So each request is made often enough to meet both.
func TestASlowNodeIsNotTakenForOneWithoutHTTP(t *testing.T) {
	const (
		timeout = 40 * time.Millisecond
		askers  = 10
		times   = 10 // by each asker
	)

	cert, key := fake.ClientCertificate(t)
	r, _ := start(t, runtime.Options{Target: &module.Target{Name: "test", ClientCertificate: cert, ClientKey: key, Insecure: true}})

	// An answer after the timeout can still get to a client that is closing its connection.
	silent := func(req *http.Request) (int, any) {
		<-req.Context().Done()
		panic(http.ErrAbortHandler)
	}

	node := fake.NewNode(t)
	node.HandleFunc("/1.0", silent)
	node.HandleFunc("/os/1.0", silent)

	stalling := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.WriteString(w, "{")
		_ = http.NewResponseController(w).Flush()

		<-req.Context().Done()
	}))
	t.Cleanup(stalling.Close)

	client, err := r.Target().HTTPClient()
	if err != nil {
		t.Fatalf("HTTPClient: %v", err)
	}

	client.Timeout = timeout

	// A client of a node is for one asker at a time.
	slow := make(chan *incusos.Client, askers)

	for range askers {
		c, err := incusos.NewClient(r.Target(), incusos.Endpoint{Name: "node-1", Address: node.Addr()})
		if err != nil {
			t.Fatalf("NewClient: %v", err)
		}

		slow <- c.Within(timeout)
	}

	for name, request := range map[string]func() error{
		"a request": func() error {
			_, _, err := ask(t.Context(), client, node.URL()+"/1.0")

			return err
		},
		"a GET of a node's client": func() error {
			c := <-slow
			defer func() { slow <- c }()

			return c.Get(t.Context(), "/1.0", nil)
		},
		"a body that stalls": func() error {
			_, _, err := ask(t.Context(), client, stalling.URL)

			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			before := len(logOf(t, r))
			errs := make(chan error, askers*times)

			var asking sync.WaitGroup
			for range askers {
				asking.Go(func() {
					for range times {
						errs <- request()
					}
				})
			}

			asking.Wait()
			close(errs)

			others := map[string]int{}

			for err := range errs {
				text := fmt.Sprint(err)
				if strings.Contains(text, "isn't HTTP") || !strings.Contains(text, "Client.Timeout") && !strings.Contains(text, "deadline exceeded") {
					others[text]++
				}
			}

			for text, count := range others {
				t.Errorf("%d of %d requests ended with %q, want a timeout", count, askers*times, text)
			}

			for line := range strings.Lines(logOf(t, r)[before:]) {
				if !strings.Contains(line, " context deadline exceeded ") && !strings.Contains(line, " (timeout) ") && !strings.Contains(line, " "+stalling.URL+" 200 ") {
					t.Errorf("the log has the line %q, want a timeout", line)

					break
				}
			}
		})
	}
}

func TestAnUpgradeIsWrittenTo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}

		_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: echo\r\nConnection: Upgrade\r\n\r\n")
		_, _ = io.CopyN(conn, conn, 5)
		_ = conn.Close()
	}))
	t.Cleanup(srv.Close)

	r, _ := start(t, runtime.Options{})

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}

	req.Header.Set("Upgrade", "echo")
	req.Header.Set("Connection", "Upgrade")

	resp, err := r.Transport(&http.Transport{}).RoundTrip(req)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}

	defer resp.Body.Close()

	conn, writable := resp.Body.(io.ReadWriteCloser)
	if !writable {
		t.Fatalf("the body of the upgrade is a %T, want one to write to", resp.Body)
	}

	_, err = io.WriteString(conn, "hello")
	if err != nil {
		t.Fatalf("Write: %v", err)
	}

	got, err := io.ReadAll(conn)
	if err != nil || string(got) != "hello" {
		t.Fatalf("the upgrade answered %q, %v, want hello", got, err)
	}
}
