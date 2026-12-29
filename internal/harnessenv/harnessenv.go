// Package harnessenv gives Virga's own tests the environment behind a cluster of the harness, which the harness doesn't export.
package harnessenv

import (
	"hosaka.cc/virga/internal/env"
)

// Of returns the environment of c, a *harness.Cluster. The harness sets it, so the test must import the harness.
var Of func(c any) *env.Env
