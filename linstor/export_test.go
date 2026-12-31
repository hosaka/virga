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

// SettingsOf is how the module reads and validates the linstor section of a topology.
var SettingsOf = settingsOf

// Reattach is a replica that ReattachRemedy takes down and brings up again.
type Reattach = reattach

// Reattachable and ReattachRemedy are the remedy of a member's reboot and what it picks.
var (
	Reattachable   = reattachable
	ReattachRemedy = reattachRemedy
)

// ShortenStart sets how long the reboot tries what stopped and how long it waits between tries, for the rest of the test.
func ShortenStart(t *testing.T, within, retry time.Duration) {
	t.Helper()

	savedWithin, savedRetry := startWithin, startRetry
	startWithin, startRetry = within, retry

	t.Cleanup(func() { startWithin, startRetry = savedWithin, savedRetry })
}

// AfterUpgrade is the name of the wait that an update stops at while the controller has its old version.
const AfterUpgrade = afterUpgrade
