package cluster

import (
	"testing"
	"time"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/plan"
)

// Apps are c's instances that no module of p names as infrastructure, by project and name.
func Apps(p *plan.Plan, c *model.Cluster) []Instance {
	return apps(p, c)
}

// Counts reports whether the entry still stands for an app a power-off stopped, i its app or nil.
func (e StoppedApp) Counts(i *Instance) bool {
	return e.counts(i)
}

// ShortenStart sets how long a start step tries a group and how long it waits between tries, for the test.
func ShortenStart(t *testing.T, deadline, retry time.Duration) {
	t.Helper()

	savedDeadline, savedRetry := startDeadline, startRetry
	startDeadline, startRetry = deadline, retry

	t.Cleanup(func() {
		startDeadline, startRetry = savedDeadline, savedRetry
	})
}
