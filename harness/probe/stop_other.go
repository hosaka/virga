//go:build !linux

package probe

import (
	"os"
	"syscall"
)

// stops are the signals that tell the container's init to stop.
var stops = []os.Signal{syscall.SIGTERM, syscall.SIGINT}
