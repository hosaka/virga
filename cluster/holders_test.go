package cluster_test

import (
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/internal/fake"
)

// instanceAt is an instance that runs on node-1 with address, none when "", as GET /1.0/instances?recursion=2 has it.
func instanceAt(project, name, address string) api.InstanceFull {
	i := api.InstanceFull{
		Instance: api.Instance{Project: project, Name: name, Location: "node-1", Status: "Running"},
		State: &api.InstanceState{Network: map[string]api.InstanceStateNetwork{
			"lo": {Addresses: []api.InstanceStateNetworkAddress{{Address: "127.0.0.1", Scope: "local"}}},
		}},
	}

	if address != "" {
		i.State.Network["eth0"] = api.InstanceStateNetwork{Addresses: []api.InstanceStateNetworkAddress{{Address: address, Scope: "global"}}}
	}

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
			name:      "one without an address",
			hosts:     []string{"10.0.0.1", "10.0.0.2"},
			instances: []api.InstanceFull{instanceAt("default", "a", "10.0.0.1"), instanceAt("default", "starting", "")},
			want:      map[string]string{"10.0.0.1": "default/a", "10.0.0.2": ""},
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
			nodes[0].Handle("/1.0/instances", tc.instances)

			var listed []cluster.Instance
			for _, i := range tc.instances {
				listed = append(listed, cluster.Instance{Project: i.Project, Name: i.Name, Member: i.Location, Status: i.Status})
			}

			cluster.From(c).Instances = listed
			before := len(nodes[0].Requests())

			holders, settled := cluster.HoldersOf(t.Context(), target, c, "a central's", tc.hosts)

			got := map[string]string{}

			for host, h := range holders {
				got[host] = h.Unread
				if h.Instance != nil {
					got[host] += h.Instance.Project + "/" + h.Instance.Name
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

			asked := slices.DeleteFunc(nodes[0].Requests()[before:], func(r string) bool { return !strings.Contains(r, "/1.0/instances") })
			if len(asked) != 1 || !strings.HasPrefix(asked[0], "GET /1.0/instances?") || !strings.Contains(asked[0], "recursion=2") {
				t.Errorf("the requests for instances are %v, want one list with every state", asked)
			}
		})
	}
}

func TestHoldersOfWithoutAnAnswer(t *testing.T) {
	nodes := threeMembers(t)
	target := envTarget(t, nodes)
	c := observe(t, target)
	nodes[0].HandleFunc("/1.0/instances", func(*http.Request) (int, any) { return http.StatusInternalServerError, "boom" })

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
	nodes[0].Handle("/1.0/instances", []api.InstanceFull{instanceAt("default", "starting", "")})

	cluster.From(c).Instances, cluster.From(c).Unread = []cluster.Instance{}, "the instances: boom"

	holders, settled := cluster.HoldersOf(t.Context(), target, c, "a central's", []string{"10.0.0.1"})
	if holders["10.0.0.1"] != (cluster.Holder{}) || settled {
		t.Errorf("the holders are %+v, settled %t, want none and unsettled", holders, settled)
	}
}
