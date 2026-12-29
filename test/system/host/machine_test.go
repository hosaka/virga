//go:build system

package host

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/internal/substrate"
	"hosaka.cc/virga/test/suite"
)

func TestHostMachineLifecycle(t *testing.T) {
	h := suite.Host(t)
	n := suite.Name(t)
	project := "virga-" + n
	bridge := "vg-" + strings.TrimPrefix(n, "sys-")

	pool, _, err := h.EnsurePool(os.Getenv("VIRGA_POOL"))
	if err != nil {
		t.Fatalf("EnsurePool: %v", err)
	}

	p, err := h.CreateProject(project, nil)
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	err = h.ClaimSubnet(func(subnet netip.Prefix) error {
		return p.CreateBridge(suite.BridgeIn(bridge, subnet))
	})
	if err != nil {
		t.Fatalf("CreateBridge: %v", err)
	}

	secureBoot, _ := strconv.ParseBool(os.Getenv("VIRGA_SECUREBOOT"))

	m, err := p.CreateMachine(substrate.MachineSpec{
		Name:       "node-1",
		CPU:        2,
		Memory:     "4GiB",
		SecureBoot: secureBoot,
		Pool:       pool,
		RootSize:   "50GiB",
		Bridge:     bridge,
		MAC:        "02:76:67:00:00:01",
		Drives:     []substrate.DriveSpec{{Name: "data", Size: "4GiB"}},
	})
	if err != nil {
		t.Fatalf("CreateMachine: %v", err)
	}

	r := suite.Raw(t).UseProject(project)

	inst, _, err := r.GetInstance("node-1")
	if err != nil {
		t.Fatalf("raw GetInstance: %v", err)
	}

	if inst.Type != "virtual-machine" || inst.Status != "Stopped" {
		t.Fatalf("instance type %s, status %s", inst.Type, inst.Status)
	}

	for _, d := range []string{"root", "vtpm", "eth0", "data"} {
		_, ok := inst.Devices[d]
		if !ok {
			t.Fatalf("no device %s in %v", d, inst.Devices)
		}
	}

	for _, d := range []string{"root", "data"} {
		if inst.Devices[d]["io.bus"] != "virtio-scsi" {
			t.Fatalf("device %s has io.bus %q", d, inst.Devices[d]["io.bus"])
		}
	}

	vol, _, err := r.GetStoragePoolVolume(pool, "custom", "node-1-data")
	if err != nil || vol.ContentType != "block" {
		t.Fatalf("volume node-1-data: %v, %v", vol, err)
	}

	err = m.Snapshot("empty")
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}

	snaps, err := r.GetStoragePoolVolumeSnapshotNames(pool, "custom", "node-1-data")
	if err != nil || !slices.ContainsFunc(snaps, func(s string) bool { return strings.HasSuffix(s, "empty") }) {
		t.Fatalf("the data volume's snapshots: %v, %v", snaps, err)
	}

	err = p.ImportISO(pool, "seedtest", bytes.NewReader(make([]byte, 1<<20)))
	if err != nil {
		t.Fatalf("ImportISO: %v", err)
	}

	err = m.AttachISO("seed", pool, "seedtest", 0)
	if err != nil {
		t.Fatalf("AttachISO: %v", err)
	}

	if !hasDevice(t, r, "node-1", "seed") {
		t.Fatalf("AttachISO left no device seed")
	}

	err = m.Restore("empty")
	if err != nil {
		t.Fatalf("Restore: %v", err)
	}

	if hasDevice(t, r, "node-1", "seed") {
		t.Fatalf("the device seed is still there after the restore")
	}

	err = m.Snapshot("empty")
	if err == nil {
		t.Fatalf("a second snapshot named empty succeeded")
	}

	requireStopEndsWithItsContext(t, m)

	running, err := m.Running()
	if err != nil || running {
		t.Fatalf("Running() = %v, %v", running, err)
	}

	err = h.DeleteProject(project)
	if err != nil {
		t.Fatalf("DeleteProject: %v", err)
	}

	left, err := suite.Raw(t).GetStoragePoolVolumeNamesAllProjects(pool)
	if err != nil || len(left[project]) != 0 {
		t.Fatalf("volumes left in %s: %v, %v", project, left[project], err)
	}

	_, _, err = suite.Raw(t).GetNetwork(bridge)
	if !api.StatusErrorCheck(err, http.StatusNotFound) {
		t.Fatalf("the bridge %s is still there: %v", bridge, err)
	}
}

// requireStopEndsWithItsContext starts m and checks that a stop whose context ends returns before m has stopped, then stops it.
func requireStopEndsWithItsContext(t *testing.T, m *substrate.Machine) {
	err := m.Start(t.Context())
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	cancelled, cancel := context.WithCancel(t.Context())
	cancel()

	err = m.Stop(cancelled, 0)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Stop with a cancelled context = %v, want context.Canceled", err)
	}

	// The firmware ignores a shutdown, so the graceful stop waits until its context ends.
	short, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()

	err = m.Stop(short, time.Minute)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Stop whose context ends during the shutdown = %v, want context.DeadlineExceeded", err)
	}

	running, err := m.Running()
	if err != nil || !running {
		t.Fatalf("Running() after the stops cut short = %v, %v, want true", running, err)
	}

	err = m.Stop(t.Context(), 0)
	if err != nil {
		t.Fatalf("Stop: %v", err)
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

// requireNoFirmware fails the test when a project SecureBoot makes stays on the host. One that another process works in goes within seconds.
func requireNoFirmware(t *testing.T, h *substrate.Host) {
	t.Helper()

	var names []string

	for range 20 {
		projects, err := h.Projects()
		if err != nil {
			t.Fatalf("Projects: %v", err)
		}

		names = nil

		for _, p := range projects {
			if strings.HasPrefix(p.Name(), "vg-firmware-") {
				names = append(names, p.Name())
			}
		}

		if len(names) == 0 {
			return
		}

		time.Sleep(time.Second)
	}

	t.Errorf("SecureBoot left %v", names)
}

func TestHostFindsSecureBoot(t *testing.T) {
	h := suite.Host(t)

	pool, _, err := h.EnsurePool(os.Getenv("VIRGA_POOL"))
	if err != nil {
		t.Fatalf("EnsurePool: %v", err)
	}

	// What a killed process left behind.
	const left = "vg-firmware-left"

	_, err = h.CreateProject(left, map[string]string{"user.virga.firmware": time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)})
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	t.Cleanup(func() { _ = h.DeleteProject(left) })

	start := time.Now()

	secureBoot, err := h.SecureBoot(t.Context(), pool)
	if err != nil {
		t.Fatalf("SecureBoot: %v", err)
	}

	took := time.Since(start)
	t.Logf("found %v in %s", secureBoot, took)

	want := suite.Settings(t).SecureBoot
	if secureBoot != want {
		t.Errorf("SecureBoot = %v, want %v, which VIRGA_SECUREBOOT says", secureBoot, want)
	}

	if took > 20*time.Second {
		t.Errorf("SecureBoot took %s, want seconds", took)
	}

	requireNoFirmware(t, h)
}

func TestHostSecureBootInterrupted(t *testing.T) {
	h := suite.Host(t)

	pool, _, err := h.EnsurePool(os.Getenv("VIRGA_POOL"))
	if err != nil {
		t.Fatalf("EnsurePool: %v", err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()

	_, err = h.SecureBoot(ctx, pool)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("SecureBoot = %v, want it interrupted", err)
	}

	requireNoFirmware(t, h)
}
