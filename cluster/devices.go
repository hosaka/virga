package cluster

import (
	"slices"
	"strings"

	"github.com/lxc/incus/v7/shared/api"
	"github.com/lxc/incus/v7/shared/util"
)

// specialSources are the sources of the disks Incus makes up for an instance, which move with it.
var specialSources = []string{"cloud-init:config", "agent:config", "tmpfs:", "tmpfs-overlay:"}

// volumeRef names a custom volume of a pool that isn't remote.
type volumeRef struct{ pool, project, name string }

// fixedBy are the names of the devices that Incus's CanMigrate says can't move, sorted.
func fixedBy(i api.Instance, drivers map[string]Driver, custom map[volumeRef]api.StorageVolume) []string {
	var names []string

	for name, d := range i.ExpandedDevices {
		if !canMigrate(i, d, drivers, custom) {
			names = append(names, name)
		}
	}

	slices.Sort(names)

	return names
}

// canMigrate is the CanMigrate of i's device d, as internal/server/device/ has it at Incus 7.8.0.
func canMigrate(i api.Instance, d map[string]string, drivers map[string]Driver, custom map[volumeRef]api.StorageVolume) bool {
	switch d["type"] {
	case "disk":
		return diskMoves(i, d, drivers, custom)
	case "nic":
		return d["network"] != ""
	case "none", "tpm":
		return true
	default:
		return false
	}
}

// diskMoves is a disk's CanMigrate: its root, one on a remote pool and one Incus makes up move, and a custom volume on a local pool moves when the device depends on it or it follows its instance, unless it is a stateful virtual machine's filesystem.
func diskMoves(i api.Instance, d map[string]string, drivers map[string]Driver, custom map[volumeRef]api.StorageVolume) bool {
	pool := d["pool"]

	switch {
	case d["path"] == "/", drivers[pool].Remote, slices.Contains(specialSources, d["source"]):
		return true
	case pool == "":
		return false
	}

	v, ok := customVolumeOf(custom, pool, i.Project, d["source"])
	if !ok || (util.IsFalseOrEmpty(d["dependent"]) && util.IsFalseOrEmpty(v.Config["migration.follow_instance"])) {
		return false
	}

	stateful := i.Type == string(api.InstanceTypeVM) && util.IsTrue(i.ExpandedConfig["migration.stateful"])

	return !stateful || v.ContentType != "filesystem"
}

// customVolumeOf is the custom volume of pool that source names up to its first /, in project or else in default, as Incus's StorageVolumeProject has it.
func customVolumeOf(custom map[volumeRef]api.StorageVolume, pool, project, source string) (api.StorageVolume, bool) {
	name, _, _ := strings.Cut(source, "/")

	for _, p := range []string{project, api.ProjectDefaultName} {
		v, ok := custom[volumeRef{pool, p, name}]
		if ok {
			return v, true
		}
	}

	return api.StorageVolume{}, false
}
