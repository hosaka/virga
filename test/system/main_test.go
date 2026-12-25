//go:build system

// Package system holds the system tests, which need KVM, swtpm and the virga Incus remote.
package system

import (
	"testing"

	"hosaka.cc/virga/test/hooked"
	"hosaka.cc/virga/test/suite"
	"hosaka.cc/virga/topology"
)

// TestMain runs the tests, or the update that TestUpdateFromThePreviousStable detaches.
func TestMain(m *testing.M) {
	detached := updateSetup(topology.Reference(), &hooked.Log{})
	suite.Main(m, &detached)
}
