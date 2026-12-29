package linstor_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/module"
)

// marker is in every client key of a test, so what holds it leaks the key.
const marker = "PRIVATE-LINSTOR"

// authority is a CA of a test's own.
type authority struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pem  string
}

// newAuthority is a CA no system trusts.
func newAuthority(t *testing.T) *authority {
	t.Helper()

	a := &authority{}
	a.cert, a.key = certificate(t, &x509.Certificate{IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}, nil)
	a.pem = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: a.cert.Raw}))

	return a
}

// certificate is template as a certificate that by signs, itself when by is nil, and its key.
func certificate(t *testing.T, template *x509.Certificate, by *authority) (*x509.Certificate, *ecdsa.PrivateKey) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	template.SerialNumber, template.Subject = big.NewInt(1), pkix.Name{CommonName: "virga test"}
	template.NotBefore, template.NotAfter = time.Now().Add(-time.Hour), time.Now().Add(time.Hour)

	parent, signer := template, key
	if by != nil {
		parent, signer = by.cert, by.key
	}

	der, err := x509.CreateCertificate(rand.Reader, template, parent, key.Public(), signer)
	if err != nil {
		t.Fatal(err)
	}

	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}

	return cert, key
}

// issue is a certificate of a for 127.0.0.1, for a server as for a client, and its key with the marker before it, PEM.
func (a *authority) issue(t *testing.T) (cert, key string) {
	t.Helper()

	c, k := certificate(t, &x509.Certificate{IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}}, a)

	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}

	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})), marker + "\n" + string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

// serve is the URL of a server that answers with h, on https with config, on http when it is nil.
func serve(t *testing.T, h http.Handler, config *tls.Config) string {
	t.Helper()

	s := httptest.NewUnstartedServer(h)
	_ = s.Listener.Close()
	s.Listener = fake.Listen(t)
	s.Config.ErrorLog = log.New(io.Discard, "", 0)
	t.Cleanup(s.Close)

	if config == nil {
		s.Start()
	} else {
		s.TLS = config
		s.StartTLS()
	}

	return s.URL
}

// serveHTTPS is the URL of a controller on https whose certificate a issued, and which takes only a client with one of a's.
func serveHTTPS(t *testing.T, a *authority) string {
	t.Helper()

	cert, key := a.issue(t)

	pair, err := tls.X509KeyPair([]byte(cert), []byte(key))
	if err != nil {
		t.Fatal(err)
	}

	clients := x509.NewCertPool()
	clients.AddCert(a.cert)

	return serve(t, answering(recorded(t, "app")), &tls.Config{Certificates: []tls.Certificate{pair}, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: clients})
}

func TestControllerOnHTTPS(t *testing.T) {
	ours, others := newAuthority(t), newAuthority(t)
	connection := serveHTTPS(t, ours)
	cert, key := ours.issue(t)

	const (
		ca         = "storage.linstor.ca_cert"
		clientCert = "storage.linstor.client_cert"
		clientKey  = "storage.linstor.client_key"
	)

	for _, tc := range []struct {
		name    string
		virtual bool
		config  map[string]string
		unread  string // "" for a controller that is read
		final   bool   // a step fails at once
	}{
		{"a real cluster", false, map[string]string{ca: ours.pem, clientCert: cert, clientKey: key}, "", false},
		{"another CA", false, map[string]string{ca: others.pem, clientCert: cert, clientKey: key}, "certificate signed by unknown authority", false},
		{"no CA", false, map[string]string{clientCert: cert, clientKey: key}, "certificate signed by unknown authority", false},
		{"no key", false, map[string]string{ca: ours.pem, clientCert: cert}, "storage.linstor.client_key isn't set or isn't shown to this client", true},
		{"a key that is none", false, map[string]string{ca: ours.pem, clientCert: cert, clientKey: "-----BEGIN " + marker + "-----\n\n-----END " + marker + "-----\n"}, "storage.linstor.client_cert and storage.linstor.client_key", true},
		{"a CA that is none", false, map[string]string{ca: "none", clientCert: cert, clientKey: key}, "storage.linstor.ca_cert", true},
		{"an environment without a CA", true, map[string]string{clientCert: cert, clientKey: key}, "", false},
		{"an environment with another CA", true, map[string]string{ca: others.pem, clientCert: cert, clientKey: key}, "certificate signed by unknown authority", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nodes := threeNodes(t)
			nodes[0].Handle("/1.0", server("node-1", tc.config))

			target := newTarget(t)
			if !tc.virtual {
				target.Virtual, target.Insecure = false, false
				target.ServerCertificate, target.Entries = nodes[0].Certificate(), []string{nodes[0].URL()}
			}

			run, err := engine.Start(engine.Options{StateDir: t.TempDir(), Target: target})
			if err != nil {
				t.Fatal(err)
			}

			t.Cleanup(func() { _ = run.Close() })

			c := formed(t, nodes, connection)
			s := observe(t, target, c)

			if tc.unread == "" && (s.Controller.Version != "1.35.3" || s.Controller.Unread != "" || s.Unread != "" || len(s.Resources) != 2) {
				t.Errorf("the controller is %+v, the lists unread %q, want both read", s.Controller, s.Unread)
			}

			if !strings.Contains(s.Controller.Unread, tc.unread) || !strings.Contains(s.Unread, tc.unread) {
				t.Errorf("the controller is %+v, the lists unread %q, want both unread with %q", s.Controller, s.Unread, tc.unread)
			}

			step, a := toDo(t, installed(t, remote), "create LINSTOR's storage pool on node-1", connection)
			target.Earlier = c
			a.Target = target

			failure := ""
			if tc.unread != "" {
				requireNotDone(t, step, a, tc.final, tc.unread)
				failure = step.Do(t.Context(), a).Error()
			}

			encoded, err := json.Marshal(c)
			if err != nil {
				t.Fatal(err)
			}

			written, err := os.ReadFile(filepath.Join(run.Dir, "log"))
			if err != nil {
				t.Fatal(err)
			}

			if !strings.Contains(string(written), "GET "+nodes[0].URL()+"/1.0 200") {
				t.Errorf("the run's log is\n%s\nwant the request for the keys in it", written)
			}

			if strings.Contains(string(encoded)+string(written)+failure, marker) {
				t.Errorf("the client's key is in the model, the run's log or the step's error:\n%s\n%s\n%s", encoded, written, failure)
			}
		})
	}
}

func TestControllerOnHTTPSWithoutItsKeys(t *testing.T) {
	const why = "the certificates for the LINSTOR controller weren't read"

	nodes := threeNodes(t)
	nodes[0].HandleFunc("/1.0", func(*http.Request) (int, any) { return http.StatusInternalServerError, "boom" })

	target := newTarget(t)
	target.Entries = []string{nodes[0].URL()}

	c := formed(t, nodes, "https://127.0.0.1:3371")
	s := observe(t, target, c)

	if !strings.Contains(s.Controller.Unread, why) || !strings.Contains(s.Controller.Unread, "boom") || strings.Contains(s.Controller.Unread, "\n") {
		t.Errorf("the controller is %+v, want it unread since %s, on one line", s.Controller, why)
	}

	// Incus may answer yet, so Done decides.
	step, a := toDo(t, installed(t, remote), "register node-1 in LINSTOR", "")
	a.Target, target.Earlier = target, c
	requireNotDone(t, step, a, false, why, "boom")
}

func TestAControllerOnHTTPNeedsNoKeys(t *testing.T) {
	nodes := threeNodes(t)
	s := observe(t, newTarget(t), formed(t, nodes, serveController(t, recorded(t, "app")).URL))

	if s.Controller.Version != "1.35.3" || len(nodes[0].Requests()) != 1 {
		t.Errorf("the controller is %+v after %v, want it read and nothing asked of Incus", s.Controller, nodes[0].Requests())
	}
}

// ofVersion is the URL of a controller of version that takes delay for each answer.
func ofVersion(t *testing.T, version string, delay time.Duration) string {
	t.Helper()

	answers := recorded(t, "app")
	answers["/v1/controller/version"] = []byte(`{"version": "` + version + `"}`)
	gets := answering(answers)

	return serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(delay)
		gets.ServeHTTP(w, r)
	}), nil)
}

func TestAConnectionOfSeveralControllers(t *testing.T) {
	saved := module.DialTimeout

	t.Cleanup(func() { module.DialTimeout = saved })

	module.DialTimeout = time.Second

	stalled, refused := "http://"+fake.Stalled(t), "http://"+fake.Refused(t)
	slow, quick := ofVersion(t, "1.35.3", 100*time.Millisecond), ofVersion(t, "1.36.0", 0)

	for _, tc := range []struct {
		name        string
		controllers []string
		version     string // "" when none answers
		within      time.Duration
	}{
		{"the third answers", []string{stalled, refused, quick}, "1.36.0", 2 * time.Second},
		{"the first answers", []string{quick, stalled}, "1.36.0", time.Second},
		{"two answer", []string{slow, quick}, "1.35.3", 2 * time.Second},
		{"none answers", []string{stalled, refused}, "", 2 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			connection := strings.Join(tc.controllers, ", ")

			began := time.Now()
			s := observe(t, newTarget(t), formed(t, threeNodes(t), connection))
			took := time.Since(began)

			if took > tc.within {
				t.Errorf("the observation took %s, want %s at most", took, tc.within)
			}

			if s.Controller.Version != tc.version || s.Controller.Connection != connection {
				t.Errorf("the controller is %+v, want version %q", s.Controller, tc.version)
			}

			if tc.version != "" {
				if s.Unread != "" || len(s.Resources) != 2 {
					t.Errorf("the lists are unread %q, want them of the controller that answered", s.Unread)
				}

				return
			}

			for _, unread := range []string{s.Controller.Unread, s.Controller.InstanceUnread, s.Unread} {
				for _, want := range []string{strings.TrimPrefix(stalled, "http://") + ": context deadline exceeded", strings.TrimPrefix(refused, "http://") + ": ", "connection refused"} {
					if !strings.Contains(unread, want) || strings.Contains(unread, "\n") {
						t.Errorf("unread is %q, want %q in it, on one line", unread, want)
					}
				}
			}

			// One of them may answer yet, so Done decides.
			step, a := toDo(t, installed(t, remote), "register node-1 in LINSTOR", connection)
			requireNotDone(t, step, a, false, "connection refused")
		})
	}
}

func TestAConnectionThatIsNone(t *testing.T) {
	const connection = "http://10.171.0.5:port"

	s := observe(t, newTarget(t), formed(t, threeNodes(t), connection))
	if !strings.Contains(s.Controller.Unread, "storage.linstor.controller_connection") {
		t.Errorf("the controller is %+v, want the key whose value is no URL", s.Controller)
	}

	step, a := toDo(t, installed(t, remote), "register node-1 in LINSTOR", connection)
	requireNotDone(t, step, a, true, "storage.linstor.controller_connection")
}

// unreachable is a transport that sends no request to a controller at host, and notes in asked that there was one.
type unreachable struct {
	http.RoundTripper

	host  string
	asked *atomic.Int32
}

// RoundTrip fails a request to the host, and sends any other.
func (u unreachable) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host != u.host {
		return u.RoundTripper.RoundTrip(r)
	}

	u.asked.Add(1)

	return nil, errors.New("no route")
}

func TestAControllerAtAnIPv6Address(t *testing.T) {
	for connection, host := range map[string]string{
		"2001:db8::5":              "[2001:db8::5]:3370",
		"fd42::5":                  "[fd42::5]:3370",
		"[2001:db8::5]":            "[2001:db8::5]:3370",
		"[2001:db8::5]:3371":       "[2001:db8::5]:3371",
		"http://[2001:db8::5]":     "[2001:db8::5]:3370",
		"https://[2001:db8::5]:80": "[2001:db8::5]:80",
	} {
		t.Run(connection, func(t *testing.T) {
			nodes := threeNodes(t)
			address, err := netip.ParseAddrPort(host)
			if err != nil {
				t.Fatal(err)
			}

			var asked atomic.Int32

			target := newTarget(t)
			target.Wrap = func(next http.RoundTripper) http.RoundTripper {
				return unreachable{RoundTripper: next, host: host, asked: &asked}
			}

			got := observe(t, target, with(nodes[0], formed(t, nodes, connection), running("default", "ctl", address.Addr().String()))).Controller
			if asked.Load() != 1 || !strings.Contains(got.Unread, "no route") || got.Instance != "ctl" {
				t.Errorf("the controller is %+v after %d requests to %s, want one and its instance", got, asked.Load(), host)
			}
		})
	}
}
