package incusos

import (
	"testing"
	"time"
)

// ShortenReboot sets how long each of the reboot's steps and waits may take, for the test.
func ShortenReboot(t *testing.T, deadline time.Duration) {
	t.Helper()

	saved := rebootDeadline
	rebootDeadline = deadline

	t.Cleanup(func() {
		rebootDeadline = saved
	})
}

// Target is target, the release the update brings every member to.
var Target = target
