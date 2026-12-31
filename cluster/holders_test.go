package cluster_test

import (
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/internal/fake"
)

// instanceAt is an instance that runs on node-1 with address, without a NIC when "", as GET /1.0/instances?recursion=2 has it.
func instanceAt(project, name, address string) api.InstanceFull {
	i := api.InstanceFull{
		Instance: api.Instance{Project: project, Name: name, Location: "node-1", Status: "Running"},
		State: &api.InstanceState{Network: map[string]api.InstanceStateNetwork{
			"lo": {Addresses: []api.InstanceStateNetworkAddress{{Address: "127.0.0.1", Scope: "local"}}},
		}},
	}

	if address != "" {
		i = withDevice("nic", i)
		i.State.Network["eth0"] = api.InstanceStateNetwork{Addresses: []api.InstanceStateNetworkAddress{{Address: address, Scope: "global"}}}
	}

	return i
}

// withDevice is i with a device of type kind beside its root disk, and no address yet.
func withDevice(kind string, i api.InstanceFull) api.InstanceFull {
	i.ExpandedDevices = map[string]map[string]string{"root": {"type": "disk", "path": "/"}, "device": {"type": kind}}

	return i
}

func TestHoldersOf(t *testing.T) {
	forget := fake.Names(t)
	forget()

	stopped := api.InstanceFull{Instance: api.Instance{Project: "default", Name: "off", Location: "node-1", Status: "Stopped"}}
	lost := api.InstanceFull{Instance: api.Instance{Project: "team", Name: "lost", Location: "node-2", Status: "Error"}}

	for _, tc := range []struct {
		name      string
		hosts     []string
		instances []api.InstanceFull
		want      map[string]string // the holder of each host as project/name, else why it isn't known, else ""
		silent    []string          // of each host whose want is ""
		settled   bool
	}{
		{
			name:      "one each",
			hosts:     []string{"10.0.0.1", "10.0.0.2", "10.0.0.3"},
			instances: []api.InstanceFull{instanceAt("default", "a", "10.0.0.1"), instanceAt("infra", "b", "10.0.0.2"), instanceAt("default", "c", "10.0.0.3")},
			want:      map[string]string{"10.0.0.1": "default/a", "10.0.0.2": "infra/b", "10.0.0.3": "default/c"},
			settled:   true,
		},
		{
			name:      "of several projects",
			hosts:     []string{"10.0.0.5", "10.0.0.6"},
			instances: []api.InstanceFull{instanceAt("b", "y", "10.0.0.5"), instanceAt("a", "x", "10.0.0.5"), instanceAt("a", "z", "10.0.0.6"), instanceAt("default", "d", "10.0.0.6")},
			want:      map[string]string{"10.0.0.5": "several instances have the address 10.0.0.5: a/x and b/y", "10.0.0.6": "default/d"},
		},
		{
			name:      "a stopped one",
			hosts:     []string{"10.0.0.1"},
			instances: []api.InstanceFull{instanceAt("default", "a", "10.0.0.9"), stopped},
			want:      map[string]string{"10.0.0.1": ""},
			settled:   true,
		},
		{
			name:      "one without a NIC",
			hosts:     []string{"10.0.0.1", "10.0.0.2"},
			instances: []api.InstanceFull{instanceAt("default", "a", "10.0.0.1"), instanceAt("default", "offline", "")},
			want:      map[string]string{"10.0.0.1": "default/a", "10.0.0.2": ""},
			settled:   true,
		},
		{
			name:      "two that show no address",
			hosts:     []string{"10.0.0.1", "10.0.0.2"},
			instances: []api.InstanceFull{instanceAt("default", "a", "10.0.0.1"), withDevice("nic", instanceAt("team", "vm", "")), withDevice("nic", instanceAt("default", "starting", ""))},
			want:      map[string]string{"10.0.0.1": "default/a", "10.0.0.2": ""},
			silent:    []string{"default/starting", "team/vm"},
		},
		{
			name:      "one that shows no address and one without a state",
			hosts:     []string{"10.0.0.1"},
			instances: []api.InstanceFull{withDevice("nic", instanceAt("default", "starting", "")), lost},
			want:      map[string]string{"10.0.0.1": "Incus gives no state of team/lost, which may have a central's address"},
		},
		{
			name:      "one without a state",
			hosts:     []string{"10.0.0.1", "10.0.0.2", "10.0.0.3"},
			instances: []api.InstanceFull{instanceAt("default", "a", "10.0.0.1"), lost},
			want: map[string]string{
				"10.0.0.1": "default/a",
				"10.0.0.2": "Incus gives no state of team/lost, which may have a central's address",
				"10.0.0.3": "Incus gives no state of team/lost, which may have a central's address",
			},
		},
		{
			name:      "a name that doesn't resolve",
			hosts:     []string{"10.0.0.1", "central.test"},
			instances: []api.InstanceFull{instanceAt("default", "a", "10.0.0.1")},
			want:      map[string]string{"10.0.0.1": "default/a", "central.test": "a central's address isn't known: "},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nodes := threeMembers(t)
			target := envTarget(t, nodes)
			c := observe(t, target)

			for _, n := range nodes {
				n.Handle("/1.0/instances", tc.instances)
			}

			var listed []cluster.Instance
			for _, i := range tc.instances {
				listed = append(listed, cluster.Instance{Project: i.Project, Name: i.Name, Member: i.Location, Status: i.Status})
			}

			cluster.From(c).Instances = listed
			before := len(instanceLists(nodes))

			holders, settled := cluster.HoldersOf(t.Context(), target, c, "a central's", tc.hosts)

			got := map[string]string{}

			for host, h := range holders {
				got[host] = h.Unread
				if h.Instance != nil {
					got[host] += h.Instance.Project + "/" + h.Instance.Name
				}

				var silent []string
				if got[host] == "" {
					silent = tc.silent
				}

				if !slices.Equal(h.Silent, silent) {
					t.Errorf("%s: %v show no address, want %v", host, h.Silent, silent)
				}

				// The lookup's own error follows the text.
				if host == "central.test" {
					text, why, _ := strings.Cut(got[host], ": ")
					if !strings.Contains(why, "the name server is gone") {
						t.Errorf("%s: unread because %q, want the lookup's error", host, why)
					}

					got[host] = text + ": "
				}
			}

			if !maps.Equal(got, tc.want) || settled != tc.settled {
				t.Errorf("the holders are %v, settled %t, want %v, %t", got, settled, tc.want, tc.settled)
			}

			// The observation's own list has no state.
			asked := instanceLists(nodes)
			withStates := slices.DeleteFunc(slices.Clone(asked), func(r string) bool { return !strings.Contains(r, "recursion=2") })

			if len(asked) != before+1 || len(withStates) != 1 || !strings.HasPrefix(withStates[0], "GET /1.0/instances?") {
				t.Errorf("the requests for instances are %v, %d of them the observation's, want one list with every state beside those", asked, before)
			}
		})
	}
}

// instanceLists are the requests for instances that nodes saw, since any member can be the one that is asked.
func instanceLists(nodes []*fake.Node) []string {
	var asked []string

	for _, n := range nodes {
		asked = append(asked, slices.DeleteFunc(n.Requests(), func(r string) bool { return !strings.Contains(r, "/1.0/instances") })...)
	}

	return asked
}

// An instance that shows no address may have one all the same when a device of it can carry a network.
func TestHoldersOfByTheDevicesOfASilentInstance(t *testing.T) {
	for kind, silent := range map[string][]string{
		"nic":        {"default/vm"},
		"infiniband": {"default/vm"},
		"pci":        {"default/vm"},
		"usb":        nil,
		"gpu":        nil,
	} {
		t.Run(kind, func(t *testing.T) {
			nodes := threeMembers(t)
			target := envTarget(t, nodes)
			c := observe(t, target)

			for _, n := range nodes {
				n.Handle("/1.0/instances", []api.InstanceFull{withDevice(kind, instanceAt("default", "vm", ""))})
			}

			cluster.From(c).Instances = []cluster.Instance{{Project: "default", Name: "vm", Member: "node-1", Status: "Running"}}

			holders, settled := cluster.HoldersOf(t.Context(), target, c, "a central's", []string{"10.0.0.1"})
			if !reflect.DeepEqual(holders["10.0.0.1"], cluster.Holder{Silent: silent}) || settled != (silent == nil) {
				t.Errorf("the holders are %+v, settled %t, want %q as silent, and settled only without any", holders, settled, silent)
			}
		})
	}
}

func TestHoldersOfWithoutAnAnswer(t *testing.T) {
	nodes := threeMembers(t)
	target := envTarget(t, nodes)
	c := observe(t, target)

	for _, n := range nodes {
		n.HandleFunc("/1.0/instances", func(*http.Request) (int, any) { return http.StatusInternalServerError, "boom" })
	}

	holders, settled := cluster.HoldersOf(t.Context(), target, c, "a central's", []string{"10.0.0.1", "10.0.0.2"})

	for _, host := range []string{"10.0.0.1", "10.0.0.2"} {
		h, ok := holders[host]
		if !ok || h.Instance != nil || !strings.Contains(h.Unread, "boom") {
			t.Errorf("%s: %+v, want why its instance isn't known", host, h)
		}
	}

	if settled {
		t.Error("settled without an answer")
	}
}

func TestHoldersOfWithTheInstancesUnread(t *testing.T) {
	nodes := threeMembers(t)
	target := envTarget(t, nodes)
	c := observe(t, target)

	for _, n := range nodes {
		n.Handle("/1.0/instances", []api.InstanceFull{instanceAt("default", "offline", "")})
	}

	cluster.From(c).Instances, cluster.From(c).Unread = []cluster.Instance{}, "the instances: boom"

	holders, settled := cluster.HoldersOf(t.Context(), target, c, "a central's", []string{"10.0.0.1"})
	if !reflect.DeepEqual(holders["10.0.0.1"], cluster.Holder{}) || settled {
		t.Errorf("the holders are %+v, settled %t, want none and unsettled", holders, settled)
	}
}
