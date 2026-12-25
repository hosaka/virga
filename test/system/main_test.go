//go:build system

// Package system holds the system tests, which need KVM, swtpm and the virga Incus remote.
package system

import (
	"crypto/rand"
	"encoding/hex"
	"flag"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"testing"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/cliconfig"

	"hosaka.cc/virga"
	"hosaka.cc/virga/cli"
	"hosaka.cc/virga/substrate"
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

// suiteDir is the directory of what the runs of the tests leave on the host.
func suiteDir() string {
	return filepath.Join(os.TempDir(), "virga-system")
}

// host connects to the virga remote.
func host(t *testing.T) *substrate.Host {
	t.Helper()

	h, err := substrate.Connect()
	if err != nil {
		t.Fatal(err)
	}

	return h
}

// raw is a plain Incus client on the virga remote's default project, for checks behind the substrate's back.
func raw(t *testing.T) incus.InstanceServer {
	t.Helper()

	conf, err := cliconfig.LoadConfig("")
	if err != nil {
		t.Fatal(err)
	}

	server, err := conf.GetInstanceServer(substrate.Remote)
	if err != nil {
		t.Fatal(err)
	}

	return server.UseProject("default")
}

// name is a fresh environment name whose project is deleted when the test ends.
func name(t *testing.T) string {
	t.Helper()

	b := make([]byte, 4)
	_, _ = rand.Read(b)
	n := "sys-" + hex.EncodeToString(b)
	h := host(t)

	t.Cleanup(func() {
		err := h.DeleteProject("virga-" + n)
		if err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})

	return n
}

// bridgeIn is a bridge on the subnet's .1 with DHCP from .129 to .254.
func bridgeIn(name string, subnet netip.Prefix) substrate.Bridge {
	b := subnet.Masked().Addr().As4()
	at := func(last byte) netip.Addr { return netip.AddrFrom4([4]byte{b[0], b[1], b[2], last}) }

	return substrate.Bridge{
		Name:     name,
		Gateway:  netip.PrefixFrom(at(1), subnet.Bits()),
		DHCPFrom: at(129),
		DHCPTo:   at(254),
	}
}

func hasDevice(t *testing.T, r incus.InstanceServer, instance, device string) bool {
	t.Helper()

	inst, _, err := r.GetInstance(instance)
	if err != nil {
		t.Fatalf("raw GetInstance %s: %v", instance, err)
	}

	_, ok := inst.Devices[device]

	return ok
}
