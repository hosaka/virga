package fake

import (
	"net"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

// Listen listens on 127.0.0.1 at a port of the test's own. Once the listener is closed the port refuses connections, and no one else is given it until the test ends.
func Listen(t testing.TB) net.Listener {
	t.Helper()

	config := net.ListenConfig{Control: func(_, _ string, conn syscall.RawConn) error {
		var shared error

		err := conn.Control(func(fd uintptr) { shared = share(int(fd)) })
		if err != nil {
			return err
		}

		return shared
	}}

	l, err := config.Listen(t.Context(), "tcp", held(t))
	if err != nil {
		t.Fatalf("a listener of the test's own: %v", err)
	}

	return l
}

// Refused is a host:port that refuses connections, and that no one else is given until the test ends.
func Refused(t testing.TB) string {
	t.Helper()

	l := Listen(t)
	_ = l.Close()

	return l.Addr().String()
}

// held is a host:port on 127.0.0.1 with a socket bound to it that never listens, until the test ends.
func held(t testing.TB) string {
	t.Helper()

	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatalf("a socket that holds a port: %v", err)
	}

	unix.CloseOnExec(fd)
	t.Cleanup(func() { _ = unix.Close(fd) })

	err = share(fd)
	if err != nil {
		t.Fatalf("a socket that holds a port: %v", err)
	}

	err = unix.Bind(fd, &unix.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}})
	if err != nil {
		t.Fatalf("a socket that holds a port: %v", err)
	}

	bound, err := unix.Getsockname(fd)
	if err != nil {
		t.Fatalf("the port of the socket that holds it: %v", err)
	}

	address, ok := bound.(*unix.SockaddrInet4)
	if !ok {
		t.Fatalf("the socket that holds a port is bound to a %T", bound)
	}

	return (&net.TCPAddr{IP: address.Addr[:], Port: address.Port}).String()
}

// share lets other sockets of this user that ask for the same bind fd's port.
func share(fd int) error {
	return unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_REUSEPORT, 1)
}
