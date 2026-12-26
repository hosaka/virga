package module_test

import (
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"net/http/httputil"
	"strings"
	"testing"
	"time"

	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/runtime"
)

func TestRehome(t *testing.T) {
	certificate := fake.NewNode(t).Certificate()
	cluster := fingerprint(t, certificate)
	docs := map[string]string{"incusos": `{"pools":[]}`, "cluster": `{"stopped":["web"]}`}

	cases := []struct {
		id    string
		moved bool
	}{
		{"remote:home", true},
		{"", false},
	}

	for _, tc := range cases {
		k := runtime.FileKeeper(t.TempDir())

		for name, doc := range docs {
			err := k.Save(t.Context(), "remote:home", name, json.RawMessage(doc))
			if err != nil {
				t.Fatalf("Save(%s): %v", name, err)
			}
		}

		target := &module.Target{Name: "home", ID: tc.id, Keeper: k}

		err := target.Rehome(t.Context(), certificate)
		if err != nil {
			t.Fatalf("Rehome() of the ID %q: %v", tc.id, err)
		}

		has, lacks := "remote:home", cluster
		if tc.moved {
			has, lacks = cluster, "remote:home"
		}

		kept, err := k.Load(t.Context(), has)
		if err != nil || len(kept) != 2 || string(kept["incusos"]) != docs["incusos"] || string(kept["cluster"]) != docs["cluster"] {
			t.Fatalf("after Rehome() of the ID %q Load(%s) = %s, %v, want both documents", tc.id, has, kept, err)
		}

		kept, err = k.Load(t.Context(), lacks)
		if err != nil || len(kept) != 0 {
			t.Fatalf("after Rehome() of the ID %q Load(%s) = %s, %v, want nothing", tc.id, lacks, kept, err)
		}
	}
}

func TestHTTPClientOverAConfiguration(t *testing.T) {
	node := fake.NewNode(t)
	node.Handle("/1.0", nil)

	wrapped := 0
	cert, key := fake.ClientCertificate(t)
	target := &module.Target{Name: "test", ClientCertificate: cert, ClientKey: key, Insecure: true, Wrap: func(next http.RoundTripper) http.RoundTripper {
		wrapped++

		return next
	}}

	client, err := target.HTTPClientOver(&tls.Config{})
	if err != nil {
		t.Fatalf("HTTPClientOver: %v", err)
	}

	_, err = client.Get(node.URL() + "/1.0")
	if err == nil || !strings.Contains(err.Error(), "failed to verify certificate") || wrapped != 1 {
		t.Fatalf("Get() of an environment's node over a configuration that verifies = %v through %d of the run's transports, want it refused and 1", err, wrapped)
	}

	if len(node.Requests()) != 0 {
		t.Fatalf("the node saw %v, want nothing", node.Requests())
	}
}

// posted is the error of a POST of body to url once prepare has had its connection, how many bytes the POST takes at least, and by how much Written of the connection has grown since the POST got it.
func posted(t *testing.T, url, body string, prepare func(conn net.Conn) error) (size int64, grown func() int64, err error) {
	t.Helper()

	cert, key := fake.ClientCertificate(t)

	client, err := (&module.Target{Name: "home", ClientCertificate: cert, ClientKey: key, Insecure: true}).HTTPClient()
	if err != nil {
		t.Fatalf("HTTPClient: %v", err)
	}

	var (
		conn     net.Conn
		before   int64
		prepared error
	)

	ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{GotConn: func(i httptrace.GotConnInfo) {
		conn, before = i.Conn, module.Written(i.Conn)
		prepared = prepare(conn)
	}})

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}

	plain, err := httputil.DumpRequestOut(req.WithContext(t.Context()), true)
	if err != nil {
		t.Fatalf("DumpRequestOut: %v", err)
	}

	req.Body = io.NopCloser(strings.NewReader(body))

	resp, err := client.Do(req)
	if err == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}

	if conn == nil || prepared != nil {
		t.Fatalf("the POST got the connection %v, prepared with %v, want one and nil", conn, prepared)
	}

	return int64(len(plain)), func() int64 { return module.Written(conn) - before }, err
}

func TestWrittenCountsWhatTheConnectionTook(t *testing.T) {
	const megabyte = 1 << 20

	encrypted := fake.NewNode(t)
	encrypted.Handle("/1.0", nil)

	plain := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { _, _ = io.Copy(io.Discard, r.Body) }))
	t.Cleanup(plain.Close)

	for name, tc := range map[string]struct {
		url  string
		body int
	}{
		"a request":             {encrypted.URL() + "/1.0", 0},
		"an upload":             {encrypted.URL() + "/1.0", megabyte},
		"an upload without TLS": {plain.URL, megabyte},
	} {
		t.Run(name, func(t *testing.T) {
			size, grown, err := posted(t, tc.url, strings.Repeat("x", tc.body), func(net.Conn) error { return nil })
			if err != nil {
				t.Fatalf("the POST = %v, want nil", err)
			}

			// The answer can arrive before the write that it answers returns.
			for deadline := time.Now().Add(10 * time.Second); grown() < size; time.Sleep(time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("Written grew by %d, want the POST's %d bytes at least", grown(), size)
				}
			}
		})
	}

	_, grown, err := posted(t, encrypted.URL()+"/1.0", "", func(conn net.Conn) error {
		return conn.(*tls.Conn).NetConn().(interface{ CloseWrite() error }).CloseWrite()
	})
	if err == nil || grown() != 0 {
		t.Fatalf("over a connection that takes no write the POST = %v and Written grew by %d, want an error and 0", err, grown())
	}
}

func TestWrittenOfAConnectionItDoesNotKnow(t *testing.T) {
	pipe, _ := net.Pipe()

	for _, conn := range []net.Conn{pipe, tls.Client(pipe, nil), nil} {
		got := module.Written(conn)
		if got != 0 {
			t.Fatalf("Written(%T) = %d, want 0", conn, got)
		}
	}
}
