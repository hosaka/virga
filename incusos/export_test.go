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

// ShortenMemberRetry sets how long a change of a member's state waits before it asks again, for the test.
func ShortenMemberRetry(t *testing.T, retry time.Duration) {
	t.Helper()

	saved := memberRetry
	memberRetry = retry

	t.Cleanup(func() {
		memberRetry = saved
	})
}

// ShortenWipe sets how long the wipe of a drive may take, for the test.
func ShortenWipe(t *testing.T, timeout time.Duration) {
	t.Helper()

	saved := wipeTimeout
	wipeTimeout = timeout

	t.Cleanup(func() {
		wipeTimeout = saved
	})
}
