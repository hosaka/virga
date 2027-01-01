package cluster

import (
	"maps"
	"slices"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/model"
)

// uplinkSection is a section that lists the network uplink with the parent br0.
var uplinkSection = Settings{Networks: []NetworkSettings{{Name: "uplink", Parent: "br0"}}}

// withUplink is a cluster of node-1 and node-2, Online, whose network uplink is Created with the parent br0 on both, after change.
func withUplink(change func(c *model.Cluster, s *State)) *model.Cluster {
	c := model.New()
	c.Members["node-1"], c.Members["node-2"] = model.Member{Status: Online}, model.Member{Status: Online}

	s := &State{
		PhysicalNetworks: []string{"uplink"},
		NetworkStatuses:  map[string]string{"uplink": api.NetworkStatusCreated},
		PhysicalParents:  map[string]map[string]string{"uplink": {"node-1": "br0", "node-2": "br0"}},
	}

	c.SetPart(moduleName, s)
	change(c, s)

	return c
}

// addDMZ gives s the network dmz with status, and the parent br1 on both members.
func addDMZ(s *State, status string) {
	s.PhysicalNetworks = []string{"dmz", "uplink"}
	s.NetworkStatuses["dmz"] = status
	s.PhysicalParents["dmz"] = map[string]string{"node-1": "br1", "node-2": "br1"}
}

// requireGate fails the test unless the gate's error on c is want, or it holds when want is "".
func requireGate(t *testing.T, s Settings, byModule []api.ClusterMemberConfigKey, c *model.Cluster, want string) {
	t.Helper()

	got := ""

	err := networksGate(s, byModule)(c)
	if err != nil {
		got = err.Error()
	}

	if got != want {
		t.Errorf("the gate says %q, want %q", got, want)
	}
}

func TestNetworksGate(t *testing.T) {
	const (
		dmzUnlisted = "the cluster has the physical network dmz, and the cluster section of the topology doesn't list it. Add the network to the section, with its parent"
		differs     = "network uplink has the parent bond0 on node-2, and the topology gives it br0. A parent that differs by node can't be described"
	)

	withLAN := Settings{Networks: append(slices.Clone(uplinkSection.Networks), NetworkSettings{Name: "lan", Parent: "br2"})}

	for name, tc := range map[string]struct {
		section  Settings // uplinkSection when it has no networks
		byModule []api.ClusterMemberConfigKey
		change   func(c *model.Cluster, s *State)
		want     string // "" when the gate holds
	}{
		"the parent of the section on every member": {change: func(*model.Cluster, *State) {}},
		"a network that the section lacks": {
			change: func(_ *model.Cluster, s *State) { addDMZ(s, api.NetworkStatusCreated) },
			want:   dmzUnlisted,
		},
		"another parent on an Online member": {
			change: func(_ *model.Cluster, s *State) { s.PhysicalParents["uplink"]["node-2"] = "bond0" },
			want:   differs,
		},
		"no parent on an Online member": {
			change: func(_ *model.Cluster, s *State) { s.PhysicalParents["uplink"]["node-2"] = "" },
			want:   "network uplink has no parent on node-2, and the topology gives it br0. A parent that differs by node can't be described",
		},
		"another parent on an Offline member": {
			change: func(c *model.Cluster, s *State) {
				c.Members["node-2"] = model.Member{Status: Offline}
				s.PhysicalParents["uplink"]["node-2"] = "bond0"
			},
		},
		"an unread parent": {
			change: func(_ *model.Cluster, s *State) {
				delete(s.PhysicalParents["uplink"], "node-2")
				s.ParentsUnread = map[string]map[string]string{"uplink": {"node-2": "no route"}}
			},
		},
		"the networks unread": {
			change: func(_ *model.Cluster, s *State) { *s = State{NetworksUnread: "no route"} },
			want:   "the cluster's networks weren't read: no route",
		},
		"a Pending network that the section lacks": {
			change: func(_ *model.Cluster, s *State) { addDMZ(s, api.NetworkStatusPending) },
		},
		"a network of the section that the cluster lacks": {section: withLAN, change: func(*model.Cluster, *State) {}},
		"a network that a module answers for": {
			byModule: []api.ClusterMemberConfigKey{parentKey("dmz", "br1")},
			change:   func(_ *model.Cluster, s *State) { addDMZ(s, api.NetworkStatusCreated) },
		},
		"a network of the section that a module answers for": {
			byModule: []api.ClusterMemberConfigKey{parentKey("uplink", "br0")},
			change:   func(*model.Cluster, *State) {},
			want:     "network uplink is in the cluster section of the topology, and a module answers the join for it. Take it out of the section",
		},
		"a module's other keys": {
			byModule: []api.ClusterMemberConfigKey{{Entity: "network", Name: "dmz", Key: "vlan", Value: "7"}, {Entity: "storage-pool", Name: "dmz", Key: "parent"}},
			change:   func(_ *model.Cluster, s *State) { addDMZ(s, api.NetworkStatusCreated) },
			want:     dmzUnlisted,
		},
		"two networks refused": {
			change: func(_ *model.Cluster, s *State) {
				addDMZ(s, api.NetworkStatusCreated)
				s.PhysicalParents["uplink"]["node-2"] = "bond0"
			},
			want: dmzUnlisted + ", " + differs,
		},
	} {
		t.Run(name, func(t *testing.T) {
			section := tc.section
			if len(section.Networks) == 0 {
				section = uplinkSection
			}

			requireGate(t, section, tc.byModule, withUplink(tc.change), tc.want)
		})
	}
}

func TestNetworksGateOnAModelWithoutParents(t *testing.T) {
	c := withUplink(func(_ *model.Cluster, s *State) { *s = State{PhysicalNetworks: []string{"uplink"}} })

	requireGate(t, uplinkSection, nil, c, "")
	requireGate(t, Settings{}, nil, c, "the cluster has the physical network uplink, and the cluster section of the topology doesn't list it. Add the network to the section, with its parent")
}

func TestNetworkAnswers(t *testing.T) {
	statuses := map[string]string{"uplink": api.NetworkStatusCreated, "dmz": api.NetworkStatusCreated, "lan": api.NetworkStatusPending, "san": api.NetworkStatusErrored}
	c := withUplink(func(_ *model.Cluster, s *State) {
		s.PhysicalNetworks = append(slices.Sorted(maps.Keys(statuses)), "old")
		s.NetworkStatuses = statuses
	})

	var s Settings
	for _, name := range []string{"uplink", "lan", "san", "absent", "old", "dmz"} {
		s.Networks = append(s.Networks, NetworkSettings{Name: name, Parent: "on-" + name})
	}

	// The model has no status for old.
	got, want := networkAnswers(c, s), []api.ClusterMemberConfigKey{parentKey("uplink", "on-uplink"), parentKey("old", "on-old"), parentKey("dmz", "on-dmz")}
	if !slices.Equal(got, want) {
		t.Fatalf("the answers are\n%+v\nwant\n%+v", got, want)
	}
}
