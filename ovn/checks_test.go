package ovn_test

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/ovn"
	"hosaka.cc/virga/tofu"
)

// complete is a model of three members whose OVN is complete, with a central on each and the network default/apps started everywhere.
func complete() *model.Cluster {
	c := model.New()
	c.Server = &model.Server{Config: map[string]string{}}

	s := &ovn.State{Connection: "tcp:10.0.0.101:6641,tcp:10.0.0.102:6641,tcp:10.0.0.103:6641", Nodes: map[string]ovn.Node{}}
	apps := ovn.Network{Project: "default", Name: "apps", Status: "Created", Uplink: "lan", Members: map[string]ovn.NetworkOn{}}

	for i := 1; i <= 3; i++ {
		node := fmt.Sprintf("node-%d", i)
		c.Members[node] = model.Member{Status: model.Online}

		raft := ovn.Raft{Status: "cluster member", Leader: "self", Servers: []string{"tcp:10.0.0.101:6643", "tcp:10.0.0.102:6643", "tcp:10.0.0.103:6643"}}
		s.Centrals = append(s.Centrals, ovn.Central{
			Address: fmt.Sprintf("10.0.0.10%d", i), Project: "default", Instance: fmt.Sprintf("ovn-central-%d", i), Member: node,
			Northbound: raft, Southbound: raft,
		})
		s.Chassis = append(s.Chassis, ovn.Chassis{Name: fmt.Sprintf("chassis-%d", i), Hostname: node + ".virga.test"})
		s.Nodes[node] = ovn.Node{Hostname: node + ".virga.test", Service: ovn.Service{Enabled: true}}
		apps.Members[node] = ovn.NetworkOn{Status: "Created"}
	}

	s.Networks = []ovn.Network{apps}
	c.SetPart("ovn", s)

	return c
}

// down makes the central at index i one that no running instance has.
func down(s *ovn.State, i int) {
	central := &s.Centrals[i]
	central.Unread = "no running instance has the address " + central.Address
	central.Northbound, central.Southbound = ovn.Raft{Unread: central.Unread}, ovn.Raft{Unread: central.Unread}
}

// setOn sets default/apps on member.
func setOn(s *ovn.State, member string, on ovn.NetworkOn) {
	s.Networks[0].Members[member] = on
}

// checkCase is one change to a complete model and the whole text of the check's failure then, "" when it holds.
type checkCase struct {
	name   string
	change func(c *model.Cluster, s *ovn.State)
	want   string
}

func run(t *testing.T, check model.Check, cases []checkCase) {
	t.Helper()

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := complete()
			if tc.change != nil {
				tc.change(c, ovn.From(c))
			}

			got := ""
			err := check(c)
			if err != nil {
				got = err.Error()
			}

			if got != tc.want {
				t.Errorf("the check says\n%q\nwant\n%q", got, tc.want)
			}
		})
	}
}

const (
	unset        = "network.ovn.northbound_connection is unset, so this cluster has no OVN"
	outside      = "OVN's centrals run in no instance of this cluster, so their databases can't be read"
	badKey       = `network.ovn.northbound_connection: "x" isn't an address like tcp:10.0.0.101:6641`
	down3        = "default/ovn-central-3 wasn't read: no running instance has the address 10.0.0.103"
	disconnected = "disconnected from the cluster (election timeout)"
)

// databaseCases are what every check on the databases and the chassis fails with.
func databaseCases() []checkCase {
	return []checkCase{
		{"holds", nil, ""},
		{"the key unset", func(_ *model.Cluster, s *ovn.State) { *s = ovn.State{} }, unset},
		{"the key doesn't parse", func(_ *model.Cluster, s *ovn.State) {
			*s = ovn.State{Connection: "x", Unread: badKey, ChassisUnread: badKey}
		}, badKey},
		{"no centrals", func(_ *model.Cluster, s *ovn.State) { s.Centrals = nil }, "no central of OVN was read"},
		{"outside", func(_ *model.Cluster, s *ovn.State) {
			s.Outside = true

			for i := range s.Centrals {
				down(s, i)
				s.Centrals[i].Project, s.Centrals[i].Instance = "", ""
			}
		}, outside},
	}
}

func TestChecksWithoutACluster(t *testing.T) {
	c := complete()
	c.Server, c.Members = nil, map[string]model.Member{}

	unread := complete()
	unread.MembersUnread = "no quorum"

	for name, check := range map[string]model.Check{
		"RaftComplete": ovn.RaftComplete, "HasLeader": ovn.HasLeader, "ChassisComplete": ovn.ChassisComplete,
		"NetworksStarted": ovn.NetworksStarted, "ChassisOn": ovn.ChassisOn("node-1"), "NetworksStartedOn": ovn.NetworksStartedOn("node-1"),
	} {
		err := check(c)
		if !errors.Is(err, model.ErrNoCluster) {
			t.Errorf("%s with no member answering returned %v, want ErrNoCluster", name, err)
		}

		err = check(unread)
		if !errors.Is(err, model.ErrMembersUnread) {
			t.Errorf("%s with the member list unread returned %v, want ErrMembersUnread", name, err)
		}
	}
}

func TestRaftComplete(t *testing.T) {
	run(t, ovn.RaftComplete, append(databaseCases(),
		checkCase{"a central down", func(_ *model.Cluster, s *ovn.State) { down(s, 2) }, down3},
		checkCase{"one whose instance isn't known", func(_ *model.Cluster, s *ovn.State) {
			down(s, 2)
			s.Centrals[2].Project, s.Centrals[2].Instance = "", ""
		}, "OVN's central at 10.0.0.103 wasn't read: no running instance has the address 10.0.0.103"},
		checkCase{"two down", func(_ *model.Cluster, s *ovn.State) {
			down(s, 1)
			down(s, 2)
		}, "default/ovn-central-2 wasn't read: no running instance has the address 10.0.0.102, " + down3},
		checkCase{"one database unread", func(_ *model.Cluster, s *ovn.State) {
			s.Centrals[1].Southbound = ovn.Raft{Unread: "boom"}
		}, "default/ovn-central-2's southbound database wasn't read: boom"},
		checkCase{
			"no leader", func(_ *model.Cluster, s *ovn.State) { s.Centrals[0].Southbound.Leader = "unknown" },
			"default/ovn-central-1's southbound database has no leader",
		},
		checkCase{"disconnected", func(_ *model.Cluster, s *ovn.State) {
			s.Centrals[0].Southbound.Status, s.Centrals[0].Southbound.Leader = disconnected, "unknown"
		}, "default/ovn-central-1's southbound database has no leader, " + disconnected},
		checkCase{
			"no cluster member that names a leader", func(_ *model.Cluster, s *ovn.State) { s.Centrals[0].Northbound.Status = "joining cluster" },
			"default/ovn-central-1's northbound database has no leader, joining cluster",
		},
		checkCase{"a server short", func(_ *model.Cluster, s *ovn.State) {
			s.Centrals[1].Northbound.Servers = s.Centrals[1].Northbound.Servers[:2]
		}, "default/ovn-central-2's northbound database lists 2 servers, and OVN has 3 centrals"},
		checkCase{"one server", func(_ *model.Cluster, s *ovn.State) {
			s.Centrals[1].Northbound.Servers = s.Centrals[1].Northbound.Servers[:1]
		}, "default/ovn-central-2's northbound database lists 1 server, and OVN has 3 centrals"},
		checkCase{
			"one central", func(_ *model.Cluster, s *ovn.State) { s.Centrals = s.Centrals[:1] },
			"default/ovn-central-1's northbound database lists 3 servers, and OVN has 1 central, default/ovn-central-1's southbound database lists 3 servers, and OVN has 1 central",
		},
	))
}

func TestHasLeader(t *testing.T) {
	alone := func(s *ovn.State) {
		down(s, 1)
		down(s, 2)

		for _, raft := range []*ovn.Raft{&s.Centrals[0].Northbound, &s.Centrals[0].Southbound} {
			raft.Status, raft.Leader = disconnected, "unknown"
		}
	}
	others := ", default/ovn-central-2 wasn't read: no running instance has the address 10.0.0.102, " + down3

	run(t, ovn.HasLeader, append(databaseCases(),
		checkCase{"one central of three down", func(_ *model.Cluster, s *ovn.State) { down(s, 2) }, ""},
		checkCase{"a server short", func(_ *model.Cluster, s *ovn.State) { s.Centrals[0].Northbound.Servers = nil }, ""},
		checkCase{
			"two down", func(_ *model.Cluster, s *ovn.State) { alone(s) },
			"OVN's northbound database has no leader: default/ovn-central-1's northbound database has no leader, " + disconnected + others +
				", OVN's southbound database has no leader: default/ovn-central-1's southbound database has no leader, " + disconnected + others,
		},
		checkCase{"one database", func(_ *model.Cluster, s *ovn.State) {
			for i := range s.Centrals {
				s.Centrals[i].Southbound.Leader = "unknown"
			}
		}, "OVN's southbound database has no leader: default/ovn-central-1's southbound database has no leader, " +
			"default/ovn-central-2's southbound database has no leader, default/ovn-central-3's southbound database has no leader"},
	))
}

// chassisCases are about one member, node-3.
func chassisCases() []checkCase {
	return append(databaseCases(),
		checkCase{"the chassis unread", func(_ *model.Cluster, s *ovn.State) { s.Chassis, s.ChassisUnread = nil, "boom" }, "OVN's chassis weren't read: boom"},
		checkCase{
			"no chassis", func(_ *model.Cluster, s *ovn.State) { s.Chassis = s.Chassis[:2] },
			"node-3 has no chassis of its host name, node-3.virga.test",
		},
		checkCase{"the service off", func(_ *model.Cluster, s *ovn.State) {
			s.Nodes["node-3"] = ovn.Node{Hostname: "node-3.virga.test"}
		}, "node-3's OVN service is off"},
		checkCase{"the node unread", func(_ *model.Cluster, s *ovn.State) { s.Nodes["node-3"] = ovn.Node{Unread: "boom"} }, "node-3 wasn't read: boom"},
		checkCase{"no host name", func(_ *model.Cluster, s *ovn.State) {
			s.Nodes["node-3"] = ovn.Node{Service: ovn.Service{Enabled: true}}
		}, "node-3 reports no host name, so Virga can't tell whether it has a chassis"},
	)
}

func TestChassisOn(t *testing.T) {
	run(t, ovn.ChassisOn("node-3"), append(chassisCases(),
		checkCase{"another member's", func(_ *model.Cluster, s *ovn.State) { s.Chassis = s.Chassis[1:] }, ""},
	))
}

func TestChassisComplete(t *testing.T) {
	const (
		old     = "OVN lists the chassis 3fb7e1d5-7b09-4920-b7c6-8d1cd12c7289 of node-4.virga.test, which is no member. Remove it with ovn-sbctl --no-leader-only chassis-del 3fb7e1d5-7b09-4920-b7c6-8d1cd12c7289 in a central"
		joining = "OVN lists the chassis 3fb7e1d5-7b09-4920-b7c6-8d1cd12c7289 of node-4.virga.test, which is no member yet and has its OVN service on. Finish its join, or switch the service off and remove the chassis with ovn-sbctl --no-leader-only chassis-del 3fb7e1d5-7b09-4920-b7c6-8d1cd12c7289 in a central"
	)

	stray := ovn.Chassis{Name: "3fb7e1d5-7b09-4920-b7c6-8d1cd12c7289", Hostname: "node-4.virga.test"}

	// beside is stray beside node-4 as n, which is no member.
	beside := func(n ovn.Node) func(*model.Cluster, *ovn.State) {
		return func(_ *model.Cluster, s *ovn.State) {
			s.Chassis = append(s.Chassis, stray)
			s.Nodes["node-4"] = n
		}
	}

	run(t, ovn.ChassisComplete, append(chassisCases(),
		checkCase{"a member that is offline", func(c *model.Cluster, s *ovn.State) {
			c.Members["node-3"] = model.Member{Status: model.Offline}
			s.Chassis = s.Chassis[:2]
		}, "node-3 has no chassis of its host name, node-3.virga.test"},
		checkCase{"a chassis of no member", func(_ *model.Cluster, s *ovn.State) { s.Chassis = append(s.Chassis, stray) }, old},
		// Its ovn-controller would register a deleted one again.
		checkCase{"a chassis of a node whose join isn't done", beside(ovn.Node{Hostname: "node-4.virga.test", Service: ovn.Service{Enabled: true}}), joining},
		checkCase{"a chassis of a node whose service is off", beside(ovn.Node{Hostname: "node-4.virga.test"}), old},
		checkCase{"a chassis beside another node whose service is on", beside(ovn.Node{Hostname: "node-5.virga.test", Service: ovn.Service{Enabled: true}}), old},
		checkCase{"all at once", func(_ *model.Cluster, s *ovn.State) {
			s.Nodes["node-1"] = ovn.Node{Hostname: "node-1.virga.test"}
			s.Chassis = append(s.Chassis[:1], s.Chassis[2], stray)
		}, "node-1's OVN service is off, node-2 has no chassis of its host name, node-2.virga.test, " + old},
		// Its chassis can't be told from one of no member.
		checkCase{"a chassis while a host name isn't known", func(_ *model.Cluster, s *ovn.State) { s.Nodes["node-3"] = ovn.Node{Unread: "boom"} }, "node-3 wasn't read: boom"},
	))
}

// networkCases are about default/apps on node-2.
func networkCases() []checkCase {
	const (
		unavailable = "default/apps hasn't started on node-2: Incus has it as Unavailable. Incus tries again every minute"
		noPort      = "default/apps hasn't started on node-2: its port to the uplink isn't there. Incus tries again every minute"
	)

	on := func(n ovn.NetworkOn) func(*model.Cluster, *ovn.State) {
		return func(_ *model.Cluster, s *ovn.State) { setOn(s, "node-2", n) }
	}

	return []checkCase{
		{"holds", nil, ""},
		{"the key unset", func(_ *model.Cluster, s *ovn.State) { *s = ovn.State{} }, unset},
		{"the networks unread", func(_ *model.Cluster, s *ovn.State) { s.Networks, s.NetworksUnread = nil, "boom" }, "the OVN networks weren't read: boom"},
		{"unavailable", on(ovn.NetworkOn{Status: "Unavailable"}), unavailable},
		{"no port", on(ovn.NetworkOn{Status: "Created", PortMissing: true}), noPort},
		{"unread", on(ovn.NetworkOn{Status: "Created", Unread: "boom"}), "default/apps on node-2 wasn't read: boom"},
		{"unknown", on(ovn.NetworkOn{Status: "Unknown"}), ""},
		{"without an uplink", func(_ *model.Cluster, s *ovn.State) { s.Networks[0].Uplink = "none" }, ""},
		{"never created", func(_ *model.Cluster, s *ovn.State) {
			s.Networks[0].Status = "Errored"
			setOn(s, "node-2", ovn.NetworkOn{Status: "Unavailable"})
		}, ""},
		{"not created yet", func(_ *model.Cluster, s *ovn.State) {
			s.Networks[0].Status = "Pending"
			setOn(s, "node-2", ovn.NetworkOn{Status: "Unavailable"})
		}, ""},
		{"centrals outside", func(_ *model.Cluster, s *ovn.State) {
			s.Outside = true
			setOn(s, "node-2", ovn.NetworkOn{Status: "Unavailable"})
		}, unavailable},
	}
}

func TestNetworksStarted(t *testing.T) {
	run(t, ovn.NetworksStarted, append(networkCases(),
		checkCase{"evacuated", evacuated, ""},
		checkCase{"a member without the network", func(_ *model.Cluster, s *ovn.State) { delete(s.Networks[0].Members, "node-2") }, "default/apps on node-2 wasn't read"},
		checkCase{"every member and network", func(_ *model.Cluster, s *ovn.State) {
			web := ovn.Network{Project: "team", Name: "web", Status: "Created", Members: map[string]ovn.NetworkOn{"node-1": {Status: "Created"}, "node-2": {Status: "Created"}, "node-3": {Status: "Unavailable"}}}
			s.Networks = append(s.Networks, web)
			setOn(s, "node-1", ovn.NetworkOn{Status: "Unavailable"})
			setOn(s, "node-3", ovn.NetworkOn{Status: "Created", PortMissing: true})
		}, "default/apps hasn't started on node-1: Incus has it as Unavailable. Incus tries again every minute, " +
			"default/apps hasn't started on node-3: its port to the uplink isn't there. Incus tries again every minute, " +
			"team/web hasn't started on node-3: Incus has it as Unavailable. Incus tries again every minute"},
	))
}

func TestNetworksStartedOn(t *testing.T) {
	run(t, ovn.NetworksStartedOn("node-2"), append(networkCases(),
		checkCase{"another member's", func(_ *model.Cluster, s *ovn.State) { setOn(s, "node-1", ovn.NetworkOn{Status: "Unavailable"}) }, ""},
		checkCase{"evacuated", evacuated, "node-2 is Evacuated, not Online"},
		checkCase{"a member without the network", func(_ *model.Cluster, s *ovn.State) { delete(s.Networks[0].Members, "node-2") }, "default/apps on node-2 wasn't read"},
	))

	run(t, ovn.NetworksStartedOn("node-9"), []checkCase{{"no member", nil, "node-9 isn't a member"}})
}

// evacuated makes node-2 an evacuated member on which default/apps is Unavailable.
func evacuated(c *model.Cluster, s *ovn.State) {
	c.Members["node-2"] = model.Member{Status: model.Evacuated}
	setOn(s, "node-2", ovn.NetworkOn{Status: "Unavailable"})
}

// TestChecksOnTheRecordedModel has the checks hold on the model that just test example cluster-ovn recorded of its cluster: a central on each of three members and the OVN network apps.
func TestChecksOnTheRecordedModel(t *testing.T) {
	codec := module.Codec([]module.Module{incusos.Module{}, cluster.Module{}, ovn.Module{}, tofu.Module{}})
	codec["centrals"] = tofu.Module{}.DecodePart // the example's own module, whose part is empty too

	c, err := model.Load("../test/models/ovn.json", codec)
	if err != nil {
		t.Fatal(err)
	}

	for name, check := range map[string]model.Check{
		"Healthy":         cluster.Healthy,
		"Described":       cluster.Described,
		"RaftComplete":    ovn.RaftComplete,
		"HasLeader":       ovn.HasLeader,
		"ChassisComplete": ovn.ChassisComplete,
		"NetworksStarted": ovn.NetworksStarted,
	} {
		err := check(c)
		if err != nil {
			t.Errorf("%s: %v, want it to hold", name, err)
		}
	}

	// NetworksStarted holds without any network too.
	if len(ovn.From(c).Networks) == 0 {
		t.Error("the model has no OVN network")
	}
}

func TestChecksListed(t *testing.T) {
	var names []string
	for _, check := range (ovn.Module{}).Checks() {
		names = append(names, check.Name)

		err := check.Check(complete())
		if err != nil {
			t.Errorf("%s: %v, want it to hold", check.Name, err)
		}
	}

	want := []string{"ovn.raft", "ovn.chassis", "ovn.networks"}
	if !slices.Equal(names, want) {
		t.Errorf("the checks are %v, want %v", names, want)
	}
}

func TestInfrastructure(t *testing.T) {
	named := func(i int) cluster.Instance {
		return cluster.Instance{Project: "default", Name: fmt.Sprintf("ovn-central-%d", i)}
	}

	for _, tc := range []struct {
		name   string
		change func(s *ovn.State)
		want   []cluster.Instance
	}{
		{"the three centrals", func(*ovn.State) {}, []cluster.Instance{named(1), named(2), named(3)}},
		{"in the key's order", func(s *ovn.State) { slices.Reverse(s.Centrals) }, []cluster.Instance{named(3), named(2), named(1)}},
		{"a stopped one that is known", func(s *ovn.State) { down(s, 1) }, []cluster.Instance{named(1), named(2), named(3)}},
		{"one isn't known", func(s *ovn.State) {
			down(s, 1)
			s.Centrals[1].Project, s.Centrals[1].Instance = "", ""
		}, []cluster.Instance{named(1), named(3)}},
		{"two addresses of one instance", func(s *ovn.State) { s.Centrals[1].Instance = "ovn-central-1" }, []cluster.Instance{named(1), named(3)}},
		{"the key unset", func(s *ovn.State) { *s = ovn.State{} }, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := complete()
			tc.change(ovn.From(c))

			got := ovn.Module{}.Infrastructure(c)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Infrastructure is %+v, want %+v", got, tc.want)
			}
		})
	}
}
