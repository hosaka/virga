package cluster

import (
	"slices"
	"testing"

	"github.com/lxc/incus/v7/shared/api"
)

func TestFixedBy(t *testing.T) {
	drivers := map[string]Driver{"local": {Name: "zfs"}, "linstor": {Name: "linstor", Remote: true}}

	vol := volumeRef{"local", "default", "node-1", "vol"}
	plain := map[volumeRef]api.StorageVolume{vol: {Name: "vol", ContentType: "filesystem"}}
	follows := map[volumeRef]api.StorageVolume{vol: {Name: "vol", ContentType: "filesystem", StorageVolumePut: api.StorageVolumePut{Config: map[string]string{"migration.follow_instance": "true"}}}}

	volumeProjects := map[string]string{"default": "default", "other": "default", "apps": "apps"}

	// instance is a container of project default on node-1 with its expanded devices.
	instance := func(devices map[string]map[string]string) api.Instance {
		return api.Instance{Name: "c", Project: "default", Location: "node-1", Type: "container", ExpandedDevices: devices}
	}

	managed := networks{managed: []string{"incusbr0"}}
	bridged := instance(map[string]map[string]string{"eth0": {"type": "nic", "nictype": "bridged", "parent": "incusbr0"}})

	stateful := instance(map[string]map[string]string{"data": {"type": "disk", "path": "/data", "pool": "local", "source": "vol"}})
	stateful.Type, stateful.ExpandedConfig = "virtual-machine", map[string]string{"migration.stateful": "true"}

	inProject := instance(map[string]map[string]string{"data": {"type": "disk", "path": "/data", "pool": "local", "source": "vol/sub"}})
	inProject.Project = "other"

	elsewhere := instance(map[string]map[string]string{"data": {"type": "disk", "path": "/data", "pool": "local", "source": "vol"}})
	elsewhere.Location = "node-2"

	ownVolumes := instance(map[string]map[string]string{"data": {"type": "disk", "path": "/data", "pool": "local", "source": "vol"}})
	ownVolumes.Project = "apps"

	cases := []struct {
		what     string
		instance api.Instance
		custom   map[volumeRef]api.StorageVolume
		want     []string
	}{
		{"a root disk", instance(map[string]map[string]string{"root": {"type": "disk", "path": "/", "pool": "local"}}), plain, nil},
		{"a volume on a remote pool", instance(map[string]map[string]string{"data": {"type": "disk", "path": "/data", "pool": "linstor", "source": "vol"}}), plain, nil},
		{"a volume on a local pool", instance(map[string]map[string]string{"data": {"type": "disk", "path": "/data", "pool": "local", "source": "vol"}}), plain, []string{"data"}},
		{"a dependent volume", instance(map[string]map[string]string{"data": {"type": "disk", "path": "/data", "pool": "local", "source": "vol", "dependent": "true"}}), plain, nil},
		{"a volume that follows its instance", instance(map[string]map[string]string{"data": {"type": "disk", "path": "/data", "pool": "local", "source": "vol"}}), follows, nil},
		{"a filesystem volume of a stateful virtual machine", stateful, follows, []string{"data"}},
		{"a volume of project default", inProject, plain, []string{"data"}},
		{"a volume of project default that follows its instance", inProject, follows, nil},
		{"a volume the lists lack", instance(map[string]map[string]string{"data": {"type": "disk", "pool": "local", "source": "missing"}}), follows, []string{"data"}},
		{"a volume of the same name on another member", elsewhere, follows, []string{"data"}},
		{"a project with its own volumes whose volume is only in default", ownVolumes, follows, []string{"data"}},
		{"a host path", instance(map[string]map[string]string{"share": {"type": "disk", "path": "/mnt", "source": "/srv/share"}}), plain, []string{"share"}},
		{"a block device", instance(map[string]map[string]string{"blk": {"type": "disk", "source": "/dev/sdb"}}), plain, []string{"blk"}},
		{"special disks", instance(map[string]map[string]string{"ci": {"type": "disk", "source": "cloud-init:config"}, "tmp": {"type": "disk", "source": "tmpfs:", "path": "/tmp"}}), plain, nil},
		{"a managed nic", instance(map[string]map[string]string{"eth0": {"type": "nic", "network": "br0"}}), plain, nil},
		{"an unmanaged nic", instance(map[string]map[string]string{"eth0": {"type": "nic", "nictype": "bridged", "parent": "br0"}}), plain, []string{"eth0"}},
		{"a bridged nic on a managed network", bridged, plain, nil},
		{"a macvlan nic on a managed network", instance(map[string]map[string]string{"eth0": {"type": "nic", "nictype": "macvlan", "parent": "incusbr0"}}), plain, []string{"eth0"}},
		{"other devices", instance(map[string]map[string]string{"gpu0": {"type": "gpu"}, "key": {"type": "usb"}, "web": {"type": "proxy"}, "t": {"type": "tpm"}, "off": {"type": "none"}}), plain, []string{"gpu0", "key", "web"}},
	}

	for _, tc := range cases {
		got := fixedBy(tc.instance, drivers, managed, tc.custom, volumeProjects)
		if !slices.Equal(got, tc.want) {
			t.Fatalf("with %s fixedBy = %q, want %q", tc.what, got, tc.want)
		}
	}

	got := fixedBy(bridged, drivers, networks{unread: "boom"}, plain, volumeProjects)
	if got != nil {
		t.Fatalf("with the networks unread fixedBy of a bridged nic = %q, want none", got)
	}
}
