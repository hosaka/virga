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
type volumeRef struct{ pool, project, member, name string }

// networks are the managed networks of the project default, by name, or why they weren't listed.
type networks struct {
	managed       []string
	physical      []string                     // those of managed that have the type physical
	statuses      map[string]string            // of physical, for the cluster
	parents       map[string]map[string]string // of physical, by network and member
	parentsUnread map[string]map[string]string // why a parent wasn't read, by network and member
	unread        string
}

// mayBeManaged reports whether name can be a managed network, which any name can while they are unread.
func (n networks) mayBeManaged(name string) bool {
	return n.unread != "" || slices.Contains(n.managed, name)
}

// fixedBy are the names of the devices that Incus's CanMigrate says can't move, sorted.
func fixedBy(i api.Instance, drivers map[string]Driver, nets networks, custom map[volumeRef]api.StorageVolume, volumeProjects map[string]string) []string {
	var names []string

	for name, d := range i.ExpandedDevices {
		if !canMigrate(i, d, drivers, nets, custom, volumeProjects) {
			names = append(names, name)
		}
	}

	slices.Sort(names)

	return names
}

// canMigrate is the CanMigrate of i's device d, as internal/server/device/ has it at Incus 7.8.0.
func canMigrate(i api.Instance, d map[string]string, drivers map[string]Driver, nets networks, custom map[volumeRef]api.StorageVolume, volumeProjects map[string]string) bool {
	switch d["type"] {
	case "disk":
		return diskMoves(i, d, drivers, custom, volumeProjects)
	case "nic":
		return d["network"] != "" || (d["nictype"] == "bridged" && nets.mayBeManaged(d["parent"]))
	case "none", "tpm":
		return true
	default:
		return false
	}
}

// diskMoves is a disk's CanMigrate: its root, one on a remote pool and one Incus makes up move, and a custom volume on a local pool moves when the device depends on it or it follows its instance, unless it is a stateful virtual machine's filesystem.
func diskMoves(i api.Instance, d map[string]string, drivers map[string]Driver, custom map[volumeRef]api.StorageVolume, volumeProjects map[string]string) bool {
	pool := d["pool"]

	switch {
	case d["path"] == "/", drivers[pool].Remote, slices.Contains(specialSources, d["source"]):
		return true
	case pool == "":
		return false
	}

	v, ok := customVolumeOf(custom, pool, volumeProjects[i.Project], i.Location, d["source"])
	if !ok || (util.IsFalseOrEmpty(d["dependent"]) && util.IsFalseOrEmpty(v.Config["migration.follow_instance"])) {
		return false
	}

	stateful := i.Type == string(api.InstanceTypeVM) && util.IsTrue(i.ExpandedConfig["migration.stateful"])

	return !stateful || v.ContentType != "filesystem"
}

// customVolumeOf is the custom volume that source names up to its first /, of pool in project on member.
func customVolumeOf(custom map[volumeRef]api.StorageVolume, pool, project, member, source string) (api.StorageVolume, bool) {
	name, _, _ := strings.Cut(source, "/")
	v, ok := custom[volumeRef{pool, project, member, name}]

	return v, ok
}
