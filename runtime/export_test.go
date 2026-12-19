package runtime

import (
	"testing"
	"time"
)

// SetInterval sets the wait's interval for the rest of the test.
func SetInterval(t *testing.T, d time.Duration) {
	before := interval
	interval = d

	t.Cleanup(func() {
		interval = before
	})
}

// HolderOf is the holder that process pid of this host is.
func HolderOf(pid int) (Holder, error) {
	return holderOf(pid)
}

// SetPostDeadline sets the postconditions' deadline for the rest of the test.
func SetPostDeadline(t *testing.T, d time.Duration) {
	before := postDeadline
	postDeadline = d

	t.Cleanup(func() {
		postDeadline = before
	})
}
