package substrate

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/internal/fake"
)

func TestConnectRefusesWithoutTheVirgaRemote(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yml")
	config := "default-remote: prod\nremotes:\n  prod:\n    addr: https://192.0.2.1:8443\n    protocol: incus\n"

	err := os.WriteFile(path, []byte(config), 0o600)
	if err != nil {
		t.Fatal(err)
	}

	start := time.Now()

	_, err = connect(path)
	if !errors.Is(err, ErrNoRemote) {
		t.Fatalf("connect = %v, want ErrNoRemote", err)
	}

	if !strings.Contains(err.Error(), "incus remote add virga unix://") {
		t.Fatalf("the error doesn't say how to add the remote: %v", err)
	}

	if time.Since(start) > time.Second {
		t.Fatalf("connect took %s, it must not dial", time.Since(start))
	}
}

// hostOf is a host connected to node as its virga remote.
func hostOf(t *testing.T, node *fake.Node) *Host {
	t.Helper()

	node.Handle("/1.0", api.Server{ServerUntrusted: api.ServerUntrusted{APIExtensions: []string{"storage"}, Auth: "trusted"}})

	dir := t.TempDir()
	cert, key := fake.ClientCertificate(t)

	for name, content := range map[string]string{
		"config.yml":            "remotes:\n  virga:\n    addr: " + node.URL() + "\n",
		"client.crt":            cert,
		"client.key":            key,
		"servercerts/virga.crt": node.Certificate(),
	} {
		path := filepath.Join(dir, name)

		err := os.MkdirAll(filepath.Dir(path), 0o700)
		if err != nil {
			t.Fatal(err)
		}

		err = os.WriteFile(path, []byte(content), 0o600)
		if err != nil {
			t.Fatal(err)
		}
	}

	t.Setenv("INCUS_CONF", dir)
	t.Setenv("INCUS_GLOBAL_CONF", t.TempDir())

	h, err := Connect()
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}

	return h
}

// poolHost is a host whose Virga's own pool is missing until a create, Pending at the two reads after it, then Created.
type poolHost struct {
	*Host

	mu       sync.Mutex
	posted   bool
	pending  int
	answered bool // a read was answered Created
}

// newPoolHost serves a poolHost. missed runs before a read is answered 404, made before a create is answered and found before a read of the pool is.
func newPoolHost(t *testing.T, missed, made, found func()) *poolHost {
	t.Helper()

	p := &poolHost{pending: 2}
	node := fake.NewNode(t)
	node.HandleFunc("/1.0/storage-pools", func(*http.Request) (int, any) {
		p.mu.Lock()
		first := !p.posted
		p.posted = true
		p.mu.Unlock()

		if !first {
			return http.StatusConflict, "The storage pool already exists"
		}

		made()

		return http.StatusOK, nil
	})
	node.HandleFunc("/1.0/storage-pools/virga", func(*http.Request) (int, any) {
		p.mu.Lock()
		if !p.posted {
			p.mu.Unlock()
			missed()

			return http.StatusNotFound, "Storage pool not found"
		}

		pool := api.StoragePool{Name: DefaultPool, Driver: "btrfs", Status: api.StoragePoolStatusCreated}
		if p.pending > 0 {
			p.pending--
			pool.Status = api.StoragePoolStatusPending
		} else {
			p.answered = true
		}

		p.mu.Unlock()
		found()

		return http.StatusOK, pool
	})

	p.Host = hostOf(t, node)

	return p
}

// ensure calls EnsurePool with no pool given and sends what came of it.
func (p *poolHost) ensure(results chan<- ensured) {
	name, created, err := p.EnsurePool("")

	p.mu.Lock()
	defer p.mu.Unlock()

	results <- ensured{name: name, created: created, err: err, early: !p.answered}
}

type ensured struct {
	name    string
	created bool
	err     error
	early   bool // returned before the pool was Created
}

func TestEnsurePoolOfTwoFirstCreates(t *testing.T) {
	poll := poolPoll
	poolPoll = time.Millisecond

	t.Cleanup(func() { poolPoll = poll })

	check := func(t *testing.T, results <-chan ensured) {
		t.Helper()

		created := 0

		for range 2 {
			r := <-results
			if r.err != nil || r.name != DefaultPool || r.early {
				t.Fatalf("EnsurePool = %q, %v, returned early %v, want %q once it is Created", r.name, r.err, r.early, DefaultPool)
			}

			if r.created {
				created++
			}
		}

		if created != 1 {
			t.Fatalf("%d calls created the pool, want 1", created)
		}
	}

	t.Run("both find no pool", func(t *testing.T) {
		var reads sync.WaitGroup
		reads.Add(2)

		p := newPoolHost(t, func() {
			reads.Done()
			reads.Wait()
		}, func() {}, func() {})
		results := make(chan ensured, 2)

		go p.ensure(results)
		go p.ensure(results)

		check(t, results)
	})

	t.Run("the second finds it pending", func(t *testing.T) {
		made, found := make(chan struct{}), make(chan struct{})
		release := sync.OnceFunc(func() { close(found) })

		p := newPoolHost(t, func() {}, func() {
			close(made)
			<-found
		}, release)
		results := make(chan ensured, 2)

		go p.ensure(results)

		<-made

		go p.ensure(results)

		check(t, results)
	})
}

func TestEnsurePoolKeepsTheCreateError(t *testing.T) {
	node := fake.NewNode(t)
	node.HandleFunc("/1.0/storage-pools", func(*http.Request) (int, any) { return http.StatusInternalServerError, "no space left" })

	h := hostOf(t, node)

	_, _, err := h.EnsurePool("")
	if err == nil || !strings.Contains(err.Error(), "creating storage pool virga: no space left") {
		t.Fatalf("EnsurePool = %v, want the create's error", err)
	}
}
