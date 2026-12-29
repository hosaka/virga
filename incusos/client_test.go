package incusos_test

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	osapi "github.com/lxc/incus-os/incus-osd/api"

	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
)

// root is what GET /1.0 answers, as far as the tests read it.
type root struct {
	Environment struct {
		OSVersion string `json:"os_version"`
	} `json:"environment"`
}

const release = "202612151427"

// answerRoot makes node answer GET /os/1.0 with the release.
func answerRoot(node *fake.Node) {
	node.Handle("/os/1.0", map[string]any{"environment": map[string]any{"os_version": release}})
}

// answer makes node answer path with status and an error text in Incus's envelope.
func answer(node *fake.Node, path string, status int, text string) {
	node.HandleFunc(path, func(*http.Request) (int, any) {
		return status, text
	})
}

// newClient is a client for e with a new client certificate, which verifies no server.
func newClient(t *testing.T, e incusos.Endpoint) *incusos.Client {
	t.Helper()

	cert, key := fake.ClientCertificate(t)
	target := &module.Target{Name: "test", Virtual: true, ClientCertificate: cert, ClientKey: key, Insecure: true}

	c, err := incusos.NewClient(target, e)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	return c
}

// getRoot is c's GET /1.0 and the release it decoded.
func getRoot(t *testing.T, c *incusos.Client) (string, error) {
	t.Helper()

	var r root

	err := c.Get(t.Context(), "/1.0", &r)

	return r.Environment.OSVersion, err
}

func TestDirectRoute(t *testing.T) {
	node := fake.NewNode(t)
	answerRoot(node)

	c := newClient(t, incusos.Endpoint{Name: "node-2", Address: node.Addr()})
	if c.Route() != "" {
		t.Fatalf("Route() = %q before any request, want none", c.Route())
	}

	got, err := getRoot(t, c)
	if err != nil || got != release || c.Route() != incusos.RouteDirect {
		t.Fatalf("Get = %q, %v by the %q route, want %q by the direct route", got, err, c.Route(), release)
	}
}

func TestMemberRoute(t *testing.T) {
	node, member := fake.NewNode(t), fake.NewNode(t)
	answer(node, "/os/1.0", http.StatusServiceUnavailable, "Incus is starting")
	answerRoot(member)

	c := newClient(t, incusos.Endpoint{Name: "node-2", Address: node.Addr(), Via: []string{member.Addr()}})

	got, err := getRoot(t, c)
	if err != nil || got != release || c.Route() != incusos.RouteMember {
		t.Fatalf("Get = %q, %v by the %q route, want %q by the member route", got, err, c.Route(), release)
	}

	want := []string{"GET /os/1.0?target=node-2"}
	if !slices.Equal(member.Requests(), want) {
		t.Fatalf("the member saw %v, want %v", member.Requests(), want)
	}
}

func TestFallbackRoute(t *testing.T) {
	node, fallback := fake.NewNode(t), fake.NewNode(t)
	answerRoot(fallback)
	node.Stop()

	c := newClient(t, incusos.Endpoint{Name: "node-2", Address: node.Addr(), Fallback: fallback.Addr()})

	got, err := getRoot(t, c)
	if err != nil || got != release || c.Route() != incusos.RouteFallback {
		t.Fatalf("Get = %q, %v by the %q route, want %q by the fallback route", got, err, c.Route(), release)
	}

	want := []string{"GET /os/1.0"}
	if !slices.Equal(fallback.Requests(), want) {
		t.Fatalf("the fallback listener saw %v, want %v", fallback.Requests(), want)
	}
}

func TestMemberCannotForward(t *testing.T) {
	node, member, fallback := fake.NewNode(t), fake.NewNode(t), fake.NewNode(t)
	answer(member, "/os/1.0", http.StatusInternalServerError, "failed to connect to target")
	answerRoot(fallback)
	node.Stop()

	e := incusos.Endpoint{Name: "node-2", Address: node.Addr(), Via: []string{member.Addr()}, Fallback: fallback.Addr()}
	c := newClient(t, e)

	got, err := getRoot(t, c)
	if err != nil || got != release || c.Route() != incusos.RouteFallback {
		t.Fatalf("Get = %q, %v by the %q route, want %q by the fallback route", got, err, c.Route(), release)
	}

	e.Fallback = ""
	c = newClient(t, e)

	_, err = getRoot(t, c)
	if err == nil || !strings.Contains(err.Error(), "member") || !strings.Contains(err.Error(), "failed to connect to target") || c.Route() != "" {
		t.Fatalf("without a fallback Get = %v by the %q route, want no route and the member's error", err, c.Route())
	}
}

func TestNoRoute(t *testing.T) {
	node, fallback := fake.NewNode(t), fake.NewNode(t)
	node.Stop()
	fallback.Stop()

	c := newClient(t, incusos.Endpoint{Name: "node-2", Address: node.Addr(), Fallback: fallback.Addr()})

	_, err := getRoot(t, c)
	if err == nil || !strings.Contains(err.Error(), "direct") || !strings.Contains(err.Error(), "fallback") || c.Route() != "" {
		t.Fatalf("Get = %v by the %q route, want no route and the reason of each", err, c.Route())
	}

	if strings.Contains(err.Error(), "\n") || !errors.Is(err, syscall.ECONNREFUSED) {
		t.Fatalf("Get = %q, want the reasons on one line and the refusal among its causes", err)
	}
}

func TestAnErrorIsAnAnswer(t *testing.T) {
	for status, text := range map[int]string{http.StatusNotFound: "not found", http.StatusInternalServerError: "boom"} {
		node, member := fake.NewNode(t), fake.NewNode(t)
		answer(node, "/os/1.0", status, text)
		answerRoot(member)

		c := newClient(t, incusos.Endpoint{Name: "node-2", Address: node.Addr(), Via: []string{member.Addr()}})

		_, err := getRoot(t, c)
		if err == nil || !strings.Contains(err.Error(), text) || c.Route() != incusos.RouteDirect || len(member.Requests()) != 0 {
			t.Fatalf("with the node answering %d Get = %v by the %q route and the member saw %v, want the node's error by the direct route", status, err, c.Route(), member.Requests())
		}
	}
}

func TestWritesStayOnTheRoute(t *testing.T) {
	node, member, fallback := fake.NewNode(t), fake.NewNode(t), fake.NewNode(t)
	answerRoot(node)
	answerRoot(member)
	answerRoot(fallback)

	var sent osapi.SystemFallbackListener

	node.HandleFunc("/os/1.0/system/fallback-listener", func(r *http.Request) (int, any) {
		err := json.NewDecoder(r.Body).Decode(&sent)
		if err != nil {
			return http.StatusBadRequest, err
		}

		return http.StatusOK, nil
	})

	c := newClient(t, incusos.Endpoint{Name: "node-2", Address: node.Addr(), Via: []string{member.Addr()}, Fallback: fallback.Addr()})
	body := osapi.SystemFallbackListener{Config: osapi.SystemFallbackListenerConfig{ListenAddress: ":8445"}}

	err := c.Do(t.Context(), http.MethodPut, "/1.0/system/fallback-listener", body, nil)
	if err != nil || sent.Config.ListenAddress != ":8445" {
		t.Fatalf("Do(PUT) = %v and the node got %+v, want the body sent", err, sent)
	}

	want := []string{"GET /os/1.0", "PUT /os/1.0/system/fallback-listener"}
	if !slices.Equal(node.Requests(), want) {
		t.Fatalf("the node saw %v, want %v", node.Requests(), want)
	}

	node.Stop()

	err = c.Do(t.Context(), http.MethodPost, "/1.0/system/update/:check", nil, nil)
	if err == nil || len(member.Requests()) != 0 || len(fallback.Requests()) != 0 {
		t.Fatalf("with the node stopped Do(POST) = %v, the member saw %v and the fallback listener %v, want an error and nothing sent elsewhere", err, member.Requests(), fallback.Requests())
	}
}

func TestClientMarksWhatANodeAnswered(t *testing.T) {
	node := fake.NewNode(t)
	answerRoot(node)
	answer(node, "/os/1.0/system/update/:check", http.StatusBadRequest, "nope")

	e := incusos.Endpoint{Name: "node-2", Address: node.Addr()}

	err := newClient(t, e).Do(t.Context(), http.MethodPost, "/1.0/system/update/:check", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "nope") || !plan.IsFinal(err) {
		t.Fatalf("with the node answering 400 Do(POST) = %v, want its answer marked final", err)
	}

	answer(node, "/os/1.0/system/update/:check", http.StatusServiceUnavailable, "Incus is starting")

	err = newClient(t, e).Do(t.Context(), http.MethodPost, "/1.0/system/update/:check", nil, nil)
	if err == nil || plan.IsFinal(err) || incusos.AnswerLost(err) {
		t.Fatalf("with Incus answering 503 for the node Do(POST) = %v, want an error that isn't final, no answer lost", err)
	}

	breaks := func(*http.Request) (int, any) { panic(http.ErrAbortHandler) }
	node.HandleFunc("/os/1.0/system/update/:check", breaks)

	err = newClient(t, e).Do(t.Context(), http.MethodPost, "/1.0/system/update/:check", nil, nil)
	if err == nil || plan.IsFinal(err) || !incusos.AnswerLost(err) {
		t.Fatalf("with the connection broken under the change Do(POST) = %v, want its answer lost and not final", err)
	}

	node.HandleFunc("/os/1.0", breaks)

	err = newClient(t, e).Do(t.Context(), http.MethodPost, "/1.0/system/update/:check", nil, nil)
	if err == nil || plan.IsFinal(err) || incusos.AnswerLost(err) {
		t.Fatalf("with the connection broken under the GET before the change Do(POST) = %v, want no answer lost and not final", err)
	}

	answerRoot(node)
	c := newClient(t, e)

	_, err = getRoot(t, c)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	node.Stop()

	// The client goes by the route that answered last, so the change itself finds no listener.
	err = c.Do(t.Context(), http.MethodPost, "/1.0/system/update/:check", nil, nil)
	if err == nil || plan.IsFinal(err) || incusos.AnswerLost(err) {
		t.Fatalf("with no listener Do(POST) = %v, want an error that isn't final, no answer lost", err)
	}
}

// postTraced is the error of a POST traced with trace, to a new node whose GET the client had before. It fails the test when the node saw the POST.
func postTraced(t *testing.T, trace *httptrace.ClientTrace) error {
	t.Helper()

	node := fake.NewNode(t)
	answerRoot(node)

	c := newClient(t, incusos.Endpoint{Name: "node-2", Address: node.Addr()})

	_, err := getRoot(t, c)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	err = c.Do(httptrace.WithClientTrace(t.Context(), trace), http.MethodPost, "/1.0/system/update/:check", nil, nil)
	if !slices.Equal(node.Requests(), []string{"GET /os/1.0"}) {
		t.Fatalf("the node saw %v, want the GET alone", node.Requests())
	}

	return err
}

// minRequest holds for HTTP/1.1 on a connection of its own. HTTP/2 compresses a request's header, and a connection that was used has written its bytes before.
func TestNoConnectionIsUsedTwice(t *testing.T) {
	var (
		connections atomic.Int32
		mu          sync.Mutex
		protocols   []string
	)

	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()

		protocols = append(protocols, r.Proto)
		_, _ = io.WriteString(w, `{"type": "sync", "status_code": 200, "metadata": {}}`)
	}))
	srv.EnableHTTP2 = true // beside HTTP/1.1, whose connections it keeps
	srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			connections.Add(1)
		}
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)

	c := newClient(t, incusos.Endpoint{Name: "node-2", Address: srv.Listener.Addr().String()})

	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPost} {
		err := c.Do(t.Context(), method, "/1.0/system/update/:check", nil, nil)
		if err != nil {
			t.Fatalf("Do(%s): %v", method, err)
		}
	}

	if !slices.Equal(protocols, []string{"HTTP/1.1", "HTTP/1.1", "HTTP/1.1"}) || connections.Load() != 3 {
		t.Fatalf("three requests went as %q over %d connections, want HTTP/1.1 and a connection each", protocols, connections.Load())
	}
}

func TestClientLosesNoAnswerToAChangeItCouldNotWrite(t *testing.T) {
	var shut error

	// The connection takes no more writes once it is up, and net/http still traces the request as written.
	err := postTraced(t, &httptrace.ClientTrace{GotConn: func(i httptrace.GotConnInfo) {
		shut = i.Conn.(*tls.Conn).NetConn().(interface{ CloseWrite() error }).CloseWrite()
	}})
	if err == nil || incusos.AnswerLost(err) || shut != nil {
		t.Fatalf("with a connection that takes no write, closed with %v, Do(POST) = %v, want an error, no answer lost", shut, err)
	}
}

func TestClientLosesNoAnswerToAChangeWhoseConnectionBroke(t *testing.T) {
	var conn net.Conn

	// The trace comes before the flush, and the close still writes a record of TLS.
	err := postTraced(t, &httptrace.ClientTrace{
		GotConn:      func(i httptrace.GotConnInfo) { conn = i.Conn },
		WroteRequest: func(httptrace.WroteRequestInfo) { _ = conn.Close() },
	})
	if err == nil || incusos.AnswerLost(err) {
		t.Fatalf("with a connection that broke before the request left Do(POST) = %v, want an error, no answer lost", err)
	}
}

func TestClientKeepsTheErrorAnswerToAChange(t *testing.T) {
	const change = "/os/1.0/system/:poweroff"

	cases := []struct {
		name   string
		answer func(node *fake.Node)
		want   string
	}{
		{"an error of the node", func(node *fake.Node) { answer(node, change, http.StatusInternalServerError, "boom") }, "500 Internal Server Error boom"},
		{"one that isn't the node's", func(node *fake.Node) { answer(node, change, http.StatusBadGateway, "") }, "502 Bad Gateway"},
		{"a broken connection", func(node *fake.Node) {
			node.HandleFunc(change, func(*http.Request) (int, any) { panic(http.ErrAbortHandler) })
		}, ""},
		{"an error to the GET before the change", func(node *fake.Node) { answer(node, "/os/1.0", http.StatusInternalServerError, "boom") }, ""},
		{"no route by the GET before the change", func(node *fake.Node) { answer(node, "/os/1.0", http.StatusServiceUnavailable, "") }, ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			node := fake.NewNode(t)
			answerRoot(node)
			tc.answer(node)

			err := newClient(t, incusos.Endpoint{Name: "node-2", Address: node.Addr()}).Do(t.Context(), http.MethodPost, "/1.0/system/:poweroff", nil, nil)
			if err == nil || incusos.ErrorAnswer(err) != tc.want {
				t.Fatalf("Do(POST) = %v with the answer %q, want an error with %q", err, incusos.ErrorAnswer(err), tc.want)
			}
		})
	}
}

// The run's log has the URL of each request, and a redirect's can have what the node was sent.
func TestClientFollowsNoRedirect(t *testing.T) {
	const (
		secret = "PRIVATE-ANSWER"
		path   = "/os/1.0/services/ovn"
	)

	for _, method := range []string{http.MethodGet, http.MethodPut} {
		t.Run(method, func(t *testing.T) {
			node := fake.NewNode(t)
			answerRoot(node)
			node.HandleFunc(path, func(*http.Request) (int, any) {
				return 0, fake.Raw("HTTP/1.1 307 Temporary Redirect\r\nLocation: /os/" + secret + "\r\nContent-Length: 0\r\n\r\n")
			})

			cert, key := fake.ClientCertificate(t)
			target := &module.Target{Name: "test", Virtual: true, ClientCertificate: cert, ClientKey: key, Insecure: true}

			r, err := engine.Start(engine.Options{StateDir: t.TempDir(), Out: io.Discard, Target: target})
			if err != nil {
				t.Fatalf("Start: %v", err)
			}

			t.Cleanup(func() { _ = r.Close() })

			c, err := incusos.NewClient(target, incusos.Endpoint{Name: "node-2", Address: node.Addr()})
			if err != nil {
				t.Fatalf("NewClient: %v", err)
			}

			err = c.Do(t.Context(), method, "/1.0/services/ovn", nil, nil)
			if err == nil || !strings.HasSuffix(err.Error(), "/1.0/services/ovn: 307 Temporary Redirect") {
				t.Errorf("Do(%s) = %v, want the redirect as an error answer", method, err)
			}

			requests := node.Requests()
			if requests[len(requests)-1] != method+" "+path {
				t.Errorf("the node saw %q, want nothing after the %s", requests, method)
			}

			lines, err := os.ReadFile(filepath.Join(r.Dir, "log"))
			if err != nil {
				t.Fatalf("the log: %v", err)
			}

			if !strings.Contains(string(lines), path+" 307 ") || strings.Contains(string(lines), secret) {
				t.Errorf("the run's log has\n%s\nwant the %s with 307 alone", lines, method)
			}
		})
	}
}

func TestRoutesAreTriedInOrder(t *testing.T) {
	var addresses []string

	for range 4 {
		n := fake.NewNode(t)
		n.Stop()
		addresses = append(addresses, n.Addr())
	}

	c := newClient(t, incusos.Endpoint{Name: "node-2", Address: addresses[0], Via: addresses[1:2], Fallback: addresses[2], ViaMaintenance: addresses[3:]})

	_, err := getRoot(t, c)
	requireFails(t, err, "no route to node-2 answers")

	rest := err.Error()
	for i, route := range []string{"direct", "member", "fallback", "member"} {
		_, after, found := strings.Cut(rest, route+" "+addresses[i]+":")
		if !found {
			t.Fatalf("the error is %v, want the %s route through %s named after those before it", err, route, addresses[i])
		}

		rest = after
	}
}

func TestAHangingMemberLeavesTimeForTheFallback(t *testing.T) {
	hanging, fallback := fake.NewNode(t), fake.NewNode(t)
	answerRoot(fallback)

	ended := make(chan struct{})
	t.Cleanup(func() { close(ended) })

	hanging.HandleFunc("/os/1.0", func(*http.Request) (int, any) {
		<-ended

		return http.StatusInternalServerError, "gone"
	})

	c := newClient(t, incusos.Endpoint{Name: "node-2", Address: fake.Refused(t), Via: []string{hanging.Addr(), fake.Refused(t)}, Fallback: fallback.Addr()})

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()

	err := c.Get(ctx, "/1.0", nil)
	if err != nil || c.Route() != incusos.RouteFallback {
		t.Fatalf("Get = %v by the %q route, want an answer by the fallback route", err, c.Route())
	}

	if !slices.Equal(hanging.Requests(), []string{"GET /os/1.0?target=node-2"}) {
		t.Fatalf("the member that hangs saw %v, want one request for node-2", hanging.Requests())
	}
}

func TestTheDirectRouteKeepsItsTime(t *testing.T) {
	const limit = 3 * time.Second

	node, member, other := fake.NewNode(t), fake.NewNode(t), fake.NewNode(t)
	answerRoot(member)
	answerRoot(other)

	node.HandleFunc("/os/1.0", func(*http.Request) (int, any) {
		time.Sleep(limit * 2 / 3)

		return http.StatusOK, nil
	})

	c := newClient(t, incusos.Endpoint{Name: "node-2", Address: node.Addr(), Via: []string{member.Addr(), other.Addr()}})

	ctx, cancel := context.WithTimeout(t.Context(), limit)
	defer cancel()

	err := c.Get(ctx, "/1.0", nil)
	if err != nil || c.Route() != incusos.RouteDirect || len(member.Requests())+len(other.Requests()) != 0 {
		t.Fatalf("Get = %v by the %q route, and the members saw %v and %v, want the node's own answer alone", err, c.Route(), member.Requests(), other.Requests())
	}
}

func TestTheRouteThatAnsweredLastKeepsItsTime(t *testing.T) {
	member := fake.NewNode(t)
	answerRoot(member)
	member.HandleFunc("/os/1.0/system/storage", func(*http.Request) (int, any) {
		time.Sleep(2 * time.Second)

		return http.StatusOK, nil
	})

	c := newClient(t, incusos.Endpoint{Name: "node-2", Address: fake.Refused(t), Via: []string{member.Addr()}, Fallback: fake.Refused(t)})

	_, err := getRoot(t, c)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()

	err = c.Get(ctx, "/1.0/system/storage", nil)
	if err != nil || c.Route() != incusos.RouteMember {
		t.Fatalf("Get = %v by the %q route, want the slow answer by the member route", err, c.Route())
	}
}

func TestARefusalWaitsForTheRoutesBeforeIt(t *testing.T) {
	cases := []struct {
		name   string
		status int // what the slow member answers for the node
		route  incusos.Route
	}{
		{"a member that answers late", http.StatusOK, incusos.RouteMember},
		{"a member that can't pass the request on", http.StatusInternalServerError, incusos.RouteFallback},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			member, fallback := fake.NewNode(t), fake.NewNode(t)
			answer(fallback, "/os/1.0", http.StatusForbidden, "not authorized")
			member.HandleFunc("/os/1.0", func(*http.Request) (int, any) {
				time.Sleep(2 * time.Second)

				return tc.status, "late"
			})

			c := newClient(t, incusos.Endpoint{Name: "node-2", Address: fake.Refused(t), Via: []string{member.Addr()}, Fallback: fallback.Addr()})

			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()

			err := c.Get(ctx, "/1.0", nil)
			if c.Route() != tc.route || (err == nil) != (tc.route == incusos.RouteMember) || len(fallback.Requests()) != 1 {
				t.Fatalf("Get = %v by the %q route, and the listener that doesn't trust the client saw %v, want an answer by the %s route", err, c.Route(), fallback.Requests(), tc.route)
			}
		})
	}
}

func TestStalledNode(t *testing.T) {
	dial, request := module.DialTimeout, module.RequestTimeout
	module.DialTimeout, module.RequestTimeout = 200*time.Millisecond, 200*time.Millisecond

	t.Cleanup(func() {
		module.DialTimeout, module.RequestTimeout = dial, request
	})

	c := newClient(t, incusos.Endpoint{Name: "node-2", Address: fake.Stalled(t)})
	start := time.Now()

	_, err := getRoot(t, c)
	if err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("Get on a stalled node = %v after %s, want an error within 2 s", err, time.Since(start))
	}
}

func TestJournal(t *testing.T) {
	node := fake.NewNode(t)
	node.Handle("/os/1.0/debug/log", []map[string]string{{"MESSAGE": "a"}, {"MESSAGE": "b"}})

	c := newClient(t, incusos.Endpoint{Name: "node-2", Address: node.Addr()})

	got, err := c.Journal(t.Context(), "incus-osd", 20)
	if err != nil || !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("Journal = %v, %v, want [a b]", got, err)
	}

	want := []string{"GET /os/1.0/debug/log?boot=0&entries=20&unit=incus-osd"}
	if !slices.Equal(node.Requests(), want) {
		t.Fatalf("the node saw %v, want %v", node.Requests(), want)
	}
}
