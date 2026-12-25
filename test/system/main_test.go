//go:build system

// Package system holds the system tests, which need KVM, swtpm and the virga Incus remote.
package system

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"hosaka.cc/virga"
	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/test/hooked"
	"hosaka.cc/virga/topology"
)

// TestMain prepares what the tests of a run share, their state directory and the kept environment, or is Virga itself in a process --detach started.
func TestMain(m *testing.M) {
	err := os.Setenv("XDG_STATE_HOME", filepath.Join(suiteDir(), "state"))
	if err != nil {
		panic(err)
	}

	// Before the flags are read, since this process has none and would pass for a run of the whole suite.
	if cli.Detached() {
		virga.Run(updateSetup(topology.Reference(), &hooked.Log{}))
	}

	flag.Parse()

	if wholeSuite() {
		deleted, err := deleteKept()
		if err != nil {
			fmt.Fprintf(os.Stderr, "deleting environment %s: %v\n", keptName, err)
			os.Exit(1)
		}

		if deleted {
			fmt.Fprintf(os.Stderr, "deleted the kept environment %s, a full run starts from nothing\n", keptName)
		}
	}

	code := m.Run()

	if code == 0 && keptUsed && !given("test.list") {
		err = stopKept()
		if err != nil {
			fmt.Fprintf(os.Stderr, "stopping environment %s: %v\n", keptName, err)
		}
	}

	os.Exit(code)
}
