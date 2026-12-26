package fake_test

import (
	"errors"
	"net"
	"syscall"
	"testing"
	"time"

	"hosaka.cc/virga/internal/fake"
)

func TestAStoppedNodeKeepsItsPort(t *testing.T) {
	n := fake.NewNode(t)

	conn, err := net.DialTimeout("tcp", n.Addr(), time.Second)
	if err != nil {
		t.Fatalf("a dial of the running node: %v", err)
	}

	_ = conn.Close()

	n.Stop()
	requireKept(t, n.Addr())
}

func TestRefused(t *testing.T) {
	requireKept(t, fake.Refused(t))
}

// requireKept fails the test unless addr refuses connections and no one else can listen there.
func requireKept(t *testing.T, addr string) {
	t.Helper()

	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err == nil {
		_ = conn.Close()
	}

	if !errors.Is(err, syscall.ECONNREFUSED) {
		t.Errorf("a dial of %s = %v, want it refused", addr, err)
	}

	l, err := net.Listen("tcp", addr)
	if err == nil {
		_ = l.Close()
	}

	if !errors.Is(err, syscall.EADDRINUSE) {
		t.Errorf("another listener on %s = %v, want the port in use", addr, err)
	}
}
