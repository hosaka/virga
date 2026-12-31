package ovn_test

import (
	"slices"
	"testing"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/statustest"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/ovn"
	"hosaka.cc/virga/tofu"
)

// reported is what the status of the module says of c.
func reported(c *model.Cluster) module.Report {
	return module.ReportOf(ovn.Module{}.Status(), c, []module.Module{incusos.Module{}, cluster.Module{}, ovn.Module{}})
}

// requireTexts fails the test unless the lines of c's status with label have the texts want.
func requireTexts(t *testing.T, name string, c *model.Cluster, label string, want ...string) {
	t.Helper()

	got := reported(c).Text(label)
	if !slices.Equal(got, want) {
		t.Errorf("%s: the lines %s are\n%q\nwant\n%q", name, label, got, want)
	}
}

// recordedModel is the model that just test example cluster-ovn recorded.
func recordedModel(t *testing.T) *model.Cluster {
	t.Helper()

	codec := module.Codec([]module.Module{incusos.Module{}, cluster.Module{}, ovn.Module{}, tofu.Module{}})
	codec["centrals"] = tofu.Module{}.DecodePart // the example's own module, whose part is empty too

	c, err := model.Load("../test/models/ovn.json", codec)
	if err != nil {
		t.Fatal(err)
	}

	return c
}

func TestStatusOnTheRecordedModel(t *testing.T) {
	statustest.Golden(t, "testdata/status-ovn.txt", statustest.Draw(reported(recordedModel(t))))
}

func TestColumns(t *testing.T) {
	on := ovn.Service{Enabled: true, TunnelAddress: "10.0.0.11", TunnelProtocol: "geneve"}

	for name, tc := range map[string]struct {
		change func(s *ovn.State)
		want   []string
	}{
		"a service that is on": {func(s *ovn.State) {
			s.Nodes["node-1"] = ovn.Node{Hostname: "node-1.virga.test", Service: on}
		}, []string{"node-1", "on", "10.0.0.11 geneve", "yes"}},
		"a service that is off, without a chassis": {func(s *ovn.State) {
			s.Nodes["node-1"] = ovn.Node{Hostname: "other.virga.test"}
		}, []string{"node-1", "off", "-", "no"}},
		"chassis that weren't read": {func(s *ovn.State) {
			s.Chassis, s.ChassisUnread = []ovn.Chassis{}, "no route"
		}, []string{"node-1", "on", "-", "-"}},
		"a node that wasn't read": {func(s *ovn.State) {
			s.Nodes["node-1"] = ovn.Node{Unread: "no route"}
		}, []string{"node-1", "-", "-", "-"}},
		"a service that wasn't read": {func(s *ovn.State) {
			s.Nodes["node-1"] = ovn.Node{Hostname: "node-1.virga.test", Unread: "refused"}
		}, []string{"node-1", "-", "-", "yes"}},
		"a cluster without OVN": {func(s *ovn.State) {
			*s = ovn.State{Nodes: s.Nodes}
		}, []string{"node-1", "on", "-", "-"}},
	} {
		c := complete()
		c.Nodes = map[string]model.Node{"node-1": {}}
		tc.change(ovn.From(c))

		r := reported(c)
		if !slices.EqualFunc(r.Rows, [][]string{tc.want}, slices.Equal) {
			t.Errorf("%s: the rows are %q, want %q", name, r.Rows, tc.want)
		}
	}
}

func TestConnectionLine(t *testing.T) {
	const value = "tcp:10.0.0.101:6641,tcp:10.0.0.102:6641,tcp:10.0.0.103:6641"

	connected := func() *model.Cluster {
		c := complete()
		c.Server.Config["network.ovn.northbound_connection"] = value

		return c
	}

	outside := connected()
	ovn.From(outside).Outside = true

	unset := complete()
	ovn.From(unset).Connection = ""

	unanswered := complete()
	*ovn.From(unanswered), unanswered.Server = ovn.State{}, nil

	requireTexts(t, "the key", connected(), "connection", value)
	requireTexts(t, "outside", outside, "connection", value+", outside the cluster")
	requireTexts(t, "unset", unset, "connection", "none, network.ovn.northbound_connection is unset")
	requireTexts(t, "no answer", unanswered, "connection", "not read: no cluster is formed")
}

func TestCentralLines(t *testing.T) {
	const where = "10.0.0.101, the instance ovn-central-1 of the project default on node-1: "

	for name, tc := range map[string]struct {
		change func(central *ovn.Central)
		want   string
	}{
		"a leader and a follower": {func(central *ovn.Central) { central.Southbound.Leader = "a559" }, where + "northbound leader, southbound follower"},
		"no leader":               {func(central *ovn.Central) { central.Northbound.Leader = "unknown" }, where + "northbound no leader, southbound leader"},
		"a database not read": {func(central *ovn.Central) {
			central.Southbound = ovn.Raft{Unread: "refused"}
		}, where + "northbound leader, southbound not read"},
		"a central not read": {func(central *ovn.Central) {
			central.Unread = "no running instance has the address 10.0.0.101"
			central.Northbound, central.Southbound = ovn.Raft{Unread: central.Unread}, ovn.Raft{Unread: central.Unread}
		}, "10.0.0.101: no running instance has the address 10.0.0.101"},
	} {
		c := complete()
		s := ovn.From(c)
		s.Centrals = s.Centrals[:1]
		tc.change(&s.Centrals[0])

		requireTexts(t, name, c, "central", tc.want)
	}

	got := reported(complete()).Text("central")
	if len(got) != 3 {
		t.Errorf("the lines central are %q, want one for each of the three centrals", got)
	}
}

func TestChassisLine(t *testing.T) {
	strays := func(hosts ...string) *model.Cluster {
		c := complete()
		c.Nodes = map[string]model.Node{"node-1": {}, "node-2": {}, "node-3": {}}
		s := ovn.From(c)

		for _, host := range hosts {
			s.Chassis = append(s.Chassis, ovn.Chassis{Hostname: host})
		}

		return c
	}

	unread := strays()
	ovn.From(unread).Chassis, ovn.From(unread).ChassisUnread = []ovn.Chassis{}, "no route"

	// The chassis of a node without a host name can't be told from a stray one.
	nameless := strays("host-a")
	ovn.From(nameless).Nodes["node-1"] = ovn.Node{Unread: "no route"}

	requireTexts(t, "none astray", strays(), "chassis")
	requireTexts(t, "one", strays("host-a"), "chassis", "OVN lists 1 that belongs to no node: host-a")
	requireTexts(t, "two", strays("host-a", "host-b"), "chassis", "OVN lists 2 that belong to no node: host-a, host-b")
	requireTexts(t, "not read", unread, "chassis", "not read: no route")
	requireTexts(t, "a node without a host name", nameless, "chassis")
}

func TestNetworksLine(t *testing.T) {
	two := complete()
	ovn.From(two).Networks = []ovn.Network{{Project: "default", Name: "ovn0", Status: "Created"}, {Project: "default", Name: "ovn1", Status: "Created"}}

	none := complete()
	ovn.From(none).Networks = []ovn.Network{}

	unread := complete()
	ovn.From(unread).Networks, ovn.From(unread).NetworksUnread = []ovn.Network{}, "no route"

	unlisted := complete()
	*ovn.From(unlisted), unlisted.Server, unlisted.MembersUnread = ovn.State{}, nil, "no quorum"

	requireTexts(t, "two", two, "networks", "default/ovn0 Created, default/ovn1 Created")
	requireTexts(t, "none", none, "networks", "none")
	requireTexts(t, "not read", unread, "networks", "not read: no route")
	requireTexts(t, "no members", unlisted, "networks", "not read: the cluster didn't list its members: no quorum")
}

func TestStatusWithoutOVN(t *testing.T) {
	c, err := model.Load("../test/models/clustered.json", module.Codec([]module.Module{incusos.Module{}, cluster.Module{}, ovn.Module{}}))
	if err != nil {
		t.Fatal(err)
	}

	c.SetPart("ovn", &ovn.State{Nodes: map[string]ovn.Node{}})

	requireTexts(t, "without OVN", c, "connection", "none, network.ovn.northbound_connection is unset")
	requireTexts(t, "without OVN", c, "central")
	requireTexts(t, "without OVN", c, "chassis")
	requireTexts(t, "without OVN", c, "networks", "none")
}
