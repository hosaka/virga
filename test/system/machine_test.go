//go:build system

package system

import (
	"bytes"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/substrate"
)

func TestMachineLifecycle(t *testing.T) {
	h := host(t)
	n := name(t)
	project := "virga-" + n
	bridge := "vg-" + strings.TrimPrefix(n, "sys-")

	pool, _, err := h.EnsurePool(os.Getenv("VIRGA_POOL"))
	if err != nil {
		t.Fatalf("EnsurePool: %v", err)
	}

	subnet, err := h.FreeSubnet()
	if err != nil {
		t.Fatalf("FreeSubnet: %v", err)
	}

	p, err := h.CreateProject(project, nil)
	if err != nil {
		t.Fatalf("CreateProject: %v", err)
	}

	err = p.CreateBridge(bridgeIn(bridge, subnet))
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

	r := raw(t).UseProject(project)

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

	running, err := m.Running()
	if err != nil || running {
		t.Fatalf("Running() = %v, %v", running, err)
	}

	err = h.DeleteProject(project)
	if err != nil {
		t.Fatalf("DeleteProject: %v", err)
	}

	left, err := raw(t).GetStoragePoolVolumeNamesAllProjects(pool)
	if err != nil || len(left[project]) != 0 {
		t.Fatalf("volumes left in %s: %v, %v", project, left[project], err)
	}

	_, _, err = raw(t).GetNetwork(bridge)
	if !api.StatusErrorCheck(err, http.StatusNotFound) {
		t.Fatalf("the bridge %s is still there: %v", bridge, err)
	}
}
