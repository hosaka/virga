package linstor

import (
	"testing"
	"time"
)

// SetSatellitesDeadline sets how long a power-on waits for every member's satellite, for the rest of the test.
func SetSatellitesDeadline(t *testing.T, d time.Duration) {
	t.Helper()

	before := satellitesDeadline
	satellitesDeadline = d

	t.Cleanup(func() { satellitesDeadline = before })
}
