package ovn_test

import (
	"bytes"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/engine"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/ovn"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/topology"
)

// The module's entries in the join of node-4, by their names in the plan.
const (
	leaderGate  = "OVN has a leader"
	giverGate   = "a member has OVN's database"
	oldGate     = "OVN lists no old chassis of node-4"
	enable4     = "enable node-4's OVN service"
	chassis4    = "node-4 is a chassis"
	networks4   = "node-4's OVN networks have started"
	joinedWell  = "node-4 is a member already. See to what the report names and resume the operation"
	editNode4   = "incus admin os service edit <remote>:ovn with a remote of node-4's own"
	oldChassis4 = "OVN still lists the chassis old-4 of node-4, from before it was reinstalled, and node-4 can't become one beside it. Remove it with ovn-sbctl --no-leader-only chassis-del old-4 in a central and run this again"
)

// joining is powered with node-4 beside it, installed and not a member yet, after change.
func joining(change func(c *model.Cluster, s *ovn.State)) *model.Cluster {
	c := powered()

	c.Topology = topology.Reference()
	fourth := c.Topology.Nodes[0]
	fourth.Name = "node-4"
	c.Topology.Nodes = append(c.Topology.Nodes, fourth)

	data := incusos.DriveID(true, topology.Drive{Name: "data"})
	system := incusos.From(c)
	system.Virtual = true

	for name := range system.Nodes {
		system.Nodes[name] = incusos.Node{Release: runs, Ready: true, Drives: []incusos.Drive{{ID: data, MemberPool: "data"}}, Pools: []incusos.Pool{{Name: "data", Drives: []string{data}, Volumes: []string{incusos.IncusVolume}}}}
	}

	c.Nodes["node-4"] = model.Node{Address: "10.0.0.14:8443"}
	system.Nodes["node-4"] = incusos.Node{Release: runs, Ready: true, Drives: []incusos.Drive{{ID: data}}}
	cluster.From(c).Nodes["node-4"] = cluster.Node{Answers: true}
	cluster.From(c).OwnPools = map[string][]cluster.OwnPool{"node-4": {}}

	s := ovn.From(c)
	s.Nodes["node-4"] = ovn.Node{Hostname: "node-4.virga.test"}

	change(c, s)

	return c
}

// enabled is what node-4's OVN service being on changes, with the chassis that it then makes itself.
func enabled(_ *model.Cluster, s *ovn.State) {
	s.Nodes["node-4"] = ovn.Node{Hostname: "node-4.virga.test", Service: ovn.Service{Enabled: true}}
	s.Chassis = append(s.Chassis, ovn.Chassis{Name: "chassis-4", Hostname: "node-4.virga.test", Addresses: []string{"10.0.0.14"}})
}

// joined is enabled with node-4 a member on which the network has started.
func joined(c *model.Cluster, s *ovn.State) {
	enabled(c, s)

	c.Members["node-4"] = model.Member{Status: model.Online}
	cluster.From(c).Nodes["node-4"] = cluster.Node{Answers: true, Clustered: true}
	setOn(s, "node-4", ovn.NetworkOn{Status: "Unknown"})
}

// setNode sets what the module has of node.
func setNode(node string, n ovn.Node) func(c *model.Cluster, s *ovn.State) {
	return func(_ *model.Cluster, s *ovn.State) { s.Nodes[node] = n }
}

// list adds a chassis named old-4 with hostname and address.
func list(hostname, address string) func(c *model.Cluster, s *ovn.State) {
	return func(_ *model.Cluster, s *ovn.State) {
		s.Chassis = append(s.Chassis, ovn.Chassis{Name: "old-4", Hostname: hostname, Addresses: []string{address}})
	}
}

// after is each of changes in turn.
func after(changes ...func(c *model.Cluster, s *ovn.State)) func(c *model.Cluster, s *ovn.State) {
	return func(c *model.Cluster, s *ovn.State) {
		for _, change := range changes {
			change(c, s)
		}
	}
}

// join is the intent to join node.
func join(node string) op.Intent {
	return cluster.Join.With(cluster.JoinArgs{Node: node})
}

func TestJoinPlan(t *testing.T) {
	c := joining(asIs)
	p := planOf(t, c, join("node-4"), nil)

	requireNames(t, "gates", gateNames(p), []string{
		"topology", "the cluster is formed", "node node-4 can join", "release of node-4", "sources of the pools", "networks of the cluster", "drive node-4:data",
		leaderGate, giverGate, oldGate,
	})
	requireRefusals(t, p, c, map[string]string{})
	requireNames(t, "entries", entryNames(p), []string{
		"clear what an earlier join left of node-4",
		enable4,
		"create pool data on node-4",
		"create volume data/incus on node-4",
		"join node-4",
		"node-4 is online with its pools",
		chassis4,
		networks4,
		"every member reaches the others",
	})

	bare := withoutOVN(t, c, join("node-4"), nil)
	requireNames(t, "notes", p.Notes(), bare.Notes())

	if len(p.Posts()) != len(bare.Posts()) {
		t.Errorf("the plan has %d postconditions, want the %d it has without OVN", len(p.Posts()), len(bare.Posts()))
	}

	for gate, want := range map[string]time.Duration{leaderGate: 10 * time.Second, giverGate: 0, oldGate: 0} {
		if p.Within(gate) != want {
			t.Errorf("the gate %s has %s to hold, want %s", gate, p.Within(gate), want)
		}
	}

	const says = "switch on node-4's OVN service with the southbound database, the tunnel protocol and the TLS certificates and key of the first member by name that is online and has its own on, with PUT /1.0/services/ovn on its IncusOS API"
	if stepOf(t, p, enable4).Say != says {
		t.Errorf("the step says %q, want %q", stepOf(t, p, enable4).Say, says)
	}
}

func TestJoinAddsNothing(t *testing.T) {
	unused := joining(func(_ *model.Cluster, s *ovn.State) { *s = ovn.State{Nodes: s.Nodes} })
	requirePart(t, unused, join("node-4"), nil, nil, nil)

	// A bootstrap that is resumed or run again once OVN was set up plans its joins with the key set.
	bootstrap := cluster.Bootstrap.With(cluster.BootstrapArgs{})
	for _, c := range []*model.Cluster{unused, joining(asIs), joining(joined), joining(moveOut)} {
		for _, began := range [][]string{nil, {"form the cluster on node-1", "join node-2"}} {
			p := requirePart(t, c, bootstrap, began, nil, nil)
			requireNames(t, "notes", p.Notes(), withoutOVN(t, c, bootstrap, began).Notes())
		}
	}
}

func TestJoinRefuses(t *testing.T) {
	const (
		noLeader = " database has no leader: default/ovn-central-1 wasn't read: boom, default/ovn-central-2 wasn't read: boom, default/ovn-central-3 wasn't read: boom"
		noGiver  = "no member that is Online has its OVN service on, so there is none to take node-4's settings from"
		isOld    = "Virga can't tell whether OVN lists an old chassis of node-4: "
	)

	unreadRafts := func(_ *model.Cluster, s *ovn.State) {
		for i := range s.Centrals {
			s.Centrals[i].Northbound, s.Centrals[i].Southbound = ovn.Raft{Unread: "boom"}, ovn.Raft{Unread: "boom"}
		}
	}
	unreadChassis := func(_ *model.Cluster, s *ovn.State) { s.Chassis, s.ChassisUnread = nil, "boom" }
	off := ovn.Node{Hostname: "x"}

	p := planOf(t, joining(asIs), join("node-4"), nil)

	for _, tc := range []struct {
		name   string
		change func(c *model.Cluster, s *ovn.State)
		want   map[string]string
	}{
		{"no leader", after(unreadRafts, unreadChassis), map[string]string{
			leaderGate: "OVN's northbound" + noLeader + ", OVN's southbound" + noLeader, oldGate: waitsOn(leaderGate),
		}},
		{"no leader once the service is on", after(unreadRafts, unreadChassis, enabled), map[string]string{
			leaderGate: "OVN's northbound" + noLeader + ", OVN's southbound" + noLeader,
		}},
		{"chassis that weren't read", unreadChassis, map[string]string{oldGate: isOld + "the chassis weren't read: boom"}},
		{"no service on", after(setNode("node-1", off), setNode("node-2", off), setNode("node-3", off)), map[string]string{
			giverGate: noGiver + ": node-1's OVN service is off, node-2's OVN service is off, node-3's OVN service is off",
		}},
		{"one that isn't Online, one that isn't read and one that is off", after(func(c *model.Cluster, _ *ovn.State) {
			c.Members["node-1"] = model.Member{Status: model.Offline}
		}, setNode("node-2", ovn.Node{Unread: "no route"}), setNode("node-3", off)), map[string]string{
			giverGate: noGiver + ": node-2 wasn't read: no route, node-3's OVN service is off",
		}},
		{"a service on the node alone", after(joined, setNode("node-1", off), setNode("node-2", off), setNode("node-3", off)), map[string]string{
			giverGate: noGiver + ": node-1's OVN service is off, node-2's OVN service is off, node-3's OVN service is off",
		}},
		{"no member Online", func(c *model.Cluster, _ *ovn.State) {
			for name := range c.Members {
				c.Members[name] = model.Member{Status: model.Offline}
			}
		}, map[string]string{giverGate: noGiver}},
		{"an old chassis of its host name", list("node-4.virga.test", "10.0.0.99"), map[string]string{oldGate: oldChassis4}},
		{"one at its address", list("once.virga.test", "10.0.0.14"), map[string]string{oldGate: oldChassis4}},
		{"one at the tunnel address it is given", after(
			setNode("node-4", ovn.Node{Hostname: "node-4.virga.test", Service: ovn.Service{TunnelAddress: "10.9.0.14"}}), list("once.virga.test", "10.9.0.14"),
		), map[string]string{oldGate: oldChassis4}},
		{"one at another address than the tunnel address it is given", after(
			setNode("node-4", ovn.Node{Hostname: "node-4.virga.test", Service: ovn.Service{TunnelAddress: "10.9.0.14"}}), list("once.virga.test", "10.0.0.14"),
		), map[string]string{}},
		{"two of them", after(list("node-4.virga.test", "10.0.0.99"), func(_ *model.Cluster, s *ovn.State) {
			s.Chassis = append(s.Chassis, ovn.Chassis{Name: "older-4", Hostname: "once.virga.test", Addresses: []string{"10.0.0.14"}})
		}), map[string]string{oldGate: oldChassis4 + ", " + strings.ReplaceAll(oldChassis4, "old-4", "older-4")}},
		{"the node's own chassis once its service is on", enabled, map[string]string{}},
		{"an old one once its service is on", after(enabled, list("node-4.virga.test", "10.0.0.14")), map[string]string{}},
		{"a node that isn't read", setNode("node-4", ovn.Node{Hostname: "node-4.virga.test", Unread: "no route"}), map[string]string{oldGate: isOld + "node-4 wasn't read: no route"}},
		{"a node without a host name", setNode("node-4", ovn.Node{}), map[string]string{oldGate: isOld + "node-4 reports no host name"}},
		{"a key that was unset since", func(_ *model.Cluster, s *ovn.State) { *s = ovn.State{Nodes: s.Nodes} }, map[string]string{leaderGate: unset, oldGate: waitsOn(leaderGate)}},
		{"a key that doesn't parse any more", func(_ *model.Cluster, s *ovn.State) {
			*s = ovn.State{Connection: "x", Unread: badKey, ChassisUnread: badKey, Nodes: s.Nodes}
		}, map[string]string{leaderGate: badKey, oldGate: waitsOn(leaderGate)}},
		{"centrals outside now, with an old chassis unseen", moveOut, map[string]string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requireRefusals(t, p, joining(tc.change), tc.want)
		})
	}
}

// Without the list of the members the gates say so, and none refuses the node for what it can't know.
func TestJoinRefusesWithoutTheMembers(t *testing.T) {
	p := planOf(t, joining(asIs), join("node-4"), nil)
	listless := joining(func(c *model.Cluster, s *ovn.State) {
		c.Server, c.Members, c.MembersUnread = nil, map[string]model.Member{}, "no quorum"
		*s = ovn.State{Nodes: s.Nodes}
	})

	unread := model.ErrMembersUnread.Error() + ": no quorum"
	got := refusals(p, listless)

	for gate, want := range map[string]string{leaderGate: unread, giverGate: unread, oldGate: waitsOn(leaderGate)} {
		if got[gate] != want {
			t.Errorf("the gate %s says %q, want %q", gate, got[gate], want)
		}
	}
}

func TestJoinWaits(t *testing.T) {
	p := planOf(t, joining(asIs), join("node-4"), nil)

	for name, want := range map[string]time.Duration{chassis4: 2 * time.Minute, networks4: 5 * time.Minute} {
		wait := waitOf(t, p, name)
		if wait.Deadline != want || wait.OnFailure(nil) != joinedWell {
			t.Errorf("the wait %s has %s and then says %q, want %s and %q", name, wait.Deadline, wait.OnFailure(nil), want, joinedWell)
		}
	}

	for _, tc := range []struct {
		name              string
		change            func(c *model.Cluster, s *ovn.State)
		chassis, networks string
	}{
		{"all of it up", joined, "", ""},
		{"no chassis yet", after(joined, func(_ *model.Cluster, s *ovn.State) { s.Chassis = s.Chassis[:3] }), "node-4 has no chassis of its host name, node-4.virga.test", ""},
		{"the network not started", after(joined, func(_ *model.Cluster, s *ovn.State) {
			setOn(s, "node-4", ovn.NetworkOn{Status: "Created", PortMissing: true})
		}), "", "default/apps hasn't started on node-4: its port to the uplink isn't there. Incus tries again every minute"},
		{"the network not started on another member", after(joined, func(_ *model.Cluster, s *ovn.State) {
			setOn(s, "node-1", ovn.NetworkOn{Status: "Unavailable"})
		}), "", ""},
		{"the centrals outside now", after(joined, moveOut), "", ""},
	} {
		c := joining(tc.change)
		requireReport(t, p, chassis4, c, tc.chassis)
		requireReport(t, p, networks4, c, tc.networks)
	}
}

func TestJoinWithTheCentralsOutside(t *testing.T) {
	c := joining(moveOut)
	p := requirePart(t, c, join("node-4"), nil, []string{giverGate}, []string{enable4, networks4})

	requireRefusals(t, p, c, map[string]string{})
	requireNames(t, "notes", p.Notes(), []string{"OVN's centrals run in no instance of this cluster, 10.0.0.101, 10.0.0.102 and 10.0.0.103, so Virga doesn't judge their databases"})
	requireReport(t, p, networks4, joining(after(joined, moveOut)), "")
}

// Wherever a join stopped, the gates let its resume go on, and its plan is the same.
func TestAResumedJoin(t *testing.T) {
	planned := joining(asIs)
	whole := entryNames(planOf(t, planned, join("node-4"), nil))

	for name, tc := range map[string]struct {
		began             []string
		live              func(c *model.Cluster, s *ovn.State)
		chassis, networks string
	}{
		"before the step":           {[]string{"clear what an earlier join left of node-4"}, asIs, "node-4's OVN service is off", "node-4 isn't a member"},
		"after it":                  {[]string{enable4}, enabled, "", "node-4 isn't a member"},
		"joined and no chassis yet": {[]string{enable4, "join node-4"}, after(joined, func(_ *model.Cluster, s *ovn.State) { s.Chassis = s.Chassis[:3] }), "node-4 has no chassis of its host name, node-4.virga.test", ""},
		"networks not started": {[]string{enable4, "join node-4"}, after(joined, func(_ *model.Cluster, s *ovn.State) {
			setOn(s, "node-4", ovn.NetworkOn{Status: "Unavailable"})
		}), "", "default/apps hasn't started on node-4: Incus has it as Unavailable. Incus tries again every minute"},
	} {
		t.Run(name, func(t *testing.T) {
			p, c := planOf(t, planned, join("node-4"), tc.began), joining(tc.live)

			requireNames(t, "entries", entryNames(p), whole)
			requireRefusals(t, p, c, map[string]string{})
			requireReport(t, p, chassis4, c, tc.chassis)
			requireReport(t, p, networks4, c, tc.networks)
		})
	}
}

// lab is a cluster of three fake members and node-4 beside them, each with its OVN service, and the model of it.
type lab struct {
	nodes    []*fake.Node
	services []*service // node-1's first
	c        *model.Cluster
}

// newLab is a lab whose members have their own services on, node-1's and node-2's with settings of their own, and node-4's off.
func newLab(t *testing.T) *lab {
	t.Helper()

	l := &lab{nodes: append(fake.NewCluster(t, 3), fake.NewNode(t))}
	for i, c := range []config{
		{"enabled": true, "ic_chassis": true, "database": database, "tunnel_address": "10.171.3.11", "tunnel_protocol": "geneve", "tls_client_certificate": "certificate", "tls_client_key": clientKey, "tls_ca_certificate": "ca", "added_later": "node-1's"},
		{"enabled": true, "database": "tcp:10.171.3.50:6642", "tunnel_address": "10.171.3.12", "tunnel_protocol": "vxlan"},
		{"enabled": true, "database": "tcp:10.171.3.51:6642", "tunnel_address": "", "tunnel_protocol": ""},
		switchedOff.changed(config{"tunnel_address": "10.171.3.14"}),
	} {
		l.services = append(l.services, serve(l.nodes[i], c))
	}

	l.c = at(joining(asIs), l.nodes...)

	return l
}

func TestAJoiningNodeTakesTheMembersSettings(t *testing.T) {
	const second = "tcp:10.171.3.50:6642"

	own := switchedOff.changed(config{"enabled": true, "tunnel_address": "10.171.3.14"})
	ofNode1 := own.changed(config{"database": database, "tunnel_protocol": "geneve", "tls_client_certificate": "certificate", "tls_client_key": clientKey, "tls_ca_certificate": "ca"})
	ofNode2 := own.changed(config{"database": second, "tunnel_protocol": "vxlan", "tls_client_certificate": "", "tls_client_key": "", "tls_ca_certificate": ""})
	saysNode1 := []string{"switching it on with node-1's settings and the southbound database " + database}
	saysNode2 := []string{"switching it on with node-2's settings and the southbound database " + second}

	for _, tc := range []struct {
		name   string
		change func(l *lab, newest *model.Cluster) // of the nodes and the run's newest model, once the plan is made
		want   []config
		said   []string
	}{
		{"every member online", func(*lab, *model.Cluster) {}, []config{ofNode1}, saysNode1},
		{"node-1 Offline by then", func(_ *lab, newest *model.Cluster) {
			newest.Members["node-1"] = model.Member{Status: model.Offline}
		}, []config{ofNode2}, saysNode2},
		{"node-1's service off by then", func(l *lab, _ *model.Cluster) { serve(l.nodes[0], switchedOff) }, []config{ofNode2}, saysNode2},
		{"node-1 not answering by then", func(l *lab, _ *model.Cluster) {
			l.nodes[0].HandleFunc(servicePath, func(*http.Request) (int, any) { return http.StatusNotFound, "boom" })
		}, []config{ofNode2}, saysNode2},
		{"node-4 on with node-1's settings", func(l *lab, _ *model.Cluster) { serve(l.nodes[3], ofNode1) }, []config{ofNode1}, saysNode1},
		{"node-4 on with another database and TLS", func(l *lab, _ *model.Cluster) {
			serve(l.nodes[3], own.changed(config{"database": "ssl:10.0.0.9:6642", "tls_client_certificate": "old", "tls_client_key": "old", "tls_ca_certificate": "old"}))
		}, []config{ofNode1}, saysNode1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLab(t)
			p, newest := planOf(t, l.c, join("node-4"), nil), at(joining(asIs), l.nodes...)
			tc.change(l, newest)

			said, err := do(t, p, enable4, newest)
			requireText(t, err, "")
			requireNames(t, "lines of the step", said, tc.said)
			l.services[3].requirePuts(t, tc.want...)

			for _, s := range l.services[:3] {
				s.requirePuts(t)
			}
		})
	}
}

// A PUT that failed leaves the service on with the settings, and nothing in them says that it doesn't run.
func TestAJoinSendsTheSettingsEachTime(t *testing.T) {
	l := newLab(t)
	l.services[3].failing(http.StatusInternalServerError)

	_, err := do(t, planOf(t, l.c, join("node-4"), nil), enable4, l.c)
	requireText(t, err, refusal("node-4", editNode4))

	sent := switchedOff.changed(config{"enabled": true, "tunnel_address": "10.171.3.14", "database": database, "tunnel_protocol": "geneve", "tls_client_certificate": "certificate", "tls_client_key": clientKey, "tls_ca_certificate": "ca"})
	puts := []config{sent}
	l.services[3].requirePuts(t, puts...)
	l.services[3].failing(0)

	for _, tc := range []struct {
		name  string
		live  func(c *model.Cluster, s *ovn.State)
		began []string
	}{
		{"a resume", enabled, []string{enable4}},
		{"a new join, once the first was abandoned", enabled, nil},
		{"a resume once node-4 is a member and a chassis", joined, []string{enable4, "join node-4"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := at(joining(tc.live), l.nodes...)

			_, err := do(t, planOf(t, c, join("node-4"), tc.began), enable4, c)
			requireText(t, err, "")

			puts = append(puts, sent)
			l.services[3].requirePuts(t, puts...)
		})
	}

	// Once it is a member the others pass a request on to it.
	l.services[3].failing(http.StatusInternalServerError)

	c := at(joining(joined), l.nodes...)
	_, err = do(t, planOf(t, c, join("node-4"), []string{enable4, "join node-4"}), enable4, c)
	requireText(t, err, refusal("node-4", "incus admin os service edit <remote>:ovn --target node-4"))
}

func TestAJoiningNodeWithNoneToTakeSettingsFrom(t *testing.T) {
	const none = "no member that is Online has its OVN service on, so there is none to take node-4's settings from"

	l := newLab(t)
	for _, n := range l.nodes[:3] {
		serve(n, switchedOff)
	}

	// Its own settings are none to take, as in a second run once it is a member.
	alone := at(joining(asIs), l.nodes...)
	alone.Members = map[string]model.Member{"node-4": {Status: model.Online}}
	on := serve(l.nodes[3], switchedOff.changed(config{"enabled": true, "database": database}))

	for want, newest := range map[string]*model.Cluster{
		none + ": node-1's OVN service is off, node-2's OVN service is off, node-3's OVN service is off": l.c,
		none: alone,
	} {
		_, err := do(t, planOf(t, l.c, join("node-4"), nil), enable4, newest)
		requireText(t, err, want)

		if !plan.IsUnsent(err) {
			t.Errorf("the error %v isn't marked as of a step that changed nothing", err)
		}
	}

	on.requirePuts(t)
}

// filesUnder are the files under dir, by their path in it.
func filesUnder(t *testing.T, dir string) map[string]string {
	t.Helper()

	files := map[string]string{}

	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}

		data, err := os.ReadFile(path)
		files[strings.TrimPrefix(path, dir)] = string(data)

		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	return files
}

func TestTheKeyOfAJoinStaysOut(t *testing.T) {
	l := newLab(t)
	l.services[3].failing(http.StatusInternalServerError)
	ovn.From(l.c).Nodes["node-1"] = ovn.Node{Hostname: "node-1.virga.test", Service: ovn.Service{Enabled: true, Database: database, TLS: true}}

	failure := refusal("node-4", editNode4)

	var (
		state  = t.TempDir()
		out    bytes.Buffer
		record string
	)

	// The resume prints the plan too, and sends the settings again.
	for run := range 2 {
		id, err := l.join(t, state, record, &out)
		if err == nil || !strings.HasPrefix(err.Error(), "step "+enable4+": "+failure+". Operation ") || strings.Contains(err.Error(), clientKey) {
			t.Fatalf("run %d: Operate() = %v, want the step's failure without the key:\n%s", run+1, err, out.String())
		}

		if run == 0 {
			record = id
		}
	}

	sent := l.nodes[3].Bodies(servicePath)
	if len(sent) != 2 || !strings.Contains(sent[0], clientKey) || sent[1] != sent[0] {
		t.Fatalf("node-4 was sent %q, want the settings with the key by each of the two runs", sent)
	}

	for _, line := range []string{
		"step " + enable4 + ": to do",
		"step " + enable4 + ": switching it on with node-1's settings and the southbound database " + database,
		"step " + enable4 + ": failed, " + failure,
	} {
		if !slices.Contains(strings.Split(out.String(), "\n"), line) {
			t.Errorf("the runs printed\n%s\nwant the line %q", out.String(), line)
		}
	}

	requireNoKey(t, state, record, out.String())

	p := planOf(t, l.c, join("node-4"), nil)

	text := strings.Join(slices.Concat(gateNames(p), entryNames(p), p.Notes(), []string{stepOf(t, p, enable4).Say}), "\n")
	if strings.Contains(text, clientKey) {
		t.Errorf("the key is in the plan's text:\n%s", text)
	}
}

// join runs node-4's join, or its resume with a record, with its files under state, and is the run's id and error.
func (l *lab) join(t *testing.T, state, record string, out *bytes.Buffer) (id string, err error) {
	t.Helper()

	target := newTarget(t)
	target.ID, target.Keeper, target.Addresses = "env:test:1", engine.FileKeeper(state), map[string]string{}

	for name, n := range l.c.Nodes {
		target.Addresses[name] = n.Address
	}

	r, err := engine.Start(engine.Options{StateDir: state, Out: out, Target: target, Modules: []module.Module{incusos.Module{}, cluster.Module{}, ovn.Module{}}})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	err = r.Operate(t.Context(), engine.Request{Name: "cluster.join", Observed: l.c, Resume: record, Intent: join("node-4"), Yes: true})

	closed := r.Close()
	if closed != nil {
		t.Fatalf("Close: %v", closed)
	}

	return r.ID, err
}

// requireNoKey fails the test when the key is in what the runs printed or in a file under state, which has to have those of the operation record and of its first run.
func requireNoKey(t *testing.T, state, record, printed string) {
	t.Helper()

	files := filesUnder(t, state)

	for _, name := range []string{"/operations/" + record + "/model.json", "/operations/" + record + "/log.jsonl", "/operations/" + record + "/record.json", "/runs/" + record + "/log"} {
		if files[name] == "" {
			t.Errorf("there is no file %s to look for the key in", name)
		}
	}

	files["what the runs printed"] = printed

	for name, text := range files {
		if strings.Contains(text, clientKey) {
			t.Errorf("the key is in %s:\n%s", name, text)
		}
	}
}

// garbling has every PUT answered with what answer makes of the body it was sent.
func (s *service) garbling(answer func(body string) fake.Raw) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.fails = func(body string) (int, any) { return 0, answer(body) }
}

func TestTheKeyInAnAnswerThatIsNoHTTPStaysOut(t *testing.T) {
	forms := map[string]string{
		"no HTTP at all":           "%s\r\n\r\n",
		"no status":                "HTTP/1.1 %s\r\n\r\n",
		"a header without a colon": "HTTP/1.1 500 no\r\n%s\r\n\r\n",
	}

	// With their colons the settings would be a header.
	raw := func(form, settings string) fake.Raw {
		return fake.Raw(fmt.Sprintf(forms[form], strings.ReplaceAll(settings, ":", ".")))
	}

	for form := range forms {
		t.Run("a PUT, "+form, func(t *testing.T) {
			l := newLab(t)
			l.services[3].garbling(func(body string) fake.Raw { return raw(form, body) })

			l.requireFailureWithoutKey(t, "PUT /1.0/services/ovn on node-4's IncusOS API: ")
		})

		t.Run("a GET, "+form, func(t *testing.T) {
			l := newLab(t)
			for _, member := range l.nodes[:3] {
				member.HandleFunc(servicePath, func(*http.Request) (int, any) { return 0, raw(form, clientKey) })
			}

			l.requireFailureWithoutKey(t, "node-1")
		})
	}
}

// requireFailureWithoutKey fails the test unless node-4's join fails with an error that has want and that the answer isn't HTTP, and the key is nowhere.
func (l *lab) requireFailureWithoutKey(t *testing.T, want string) {
	t.Helper()

	var (
		state = t.TempDir()
		out   bytes.Buffer
	)

	record, err := l.join(t, state, "", &out)
	if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "the answer isn't HTTP or broke off (") || strings.Contains(err.Error(), clientKey) {
		t.Errorf("Operate() = %v, want an error with %q and without the key", err, want)
	}

	log := filesUnder(t, state)["/runs/"+record+"/log"]
	if !strings.Contains(log, servicePath+" the answer isn't HTTP or broke off (") {
		t.Errorf("the run's log has no request with an answer that isn't HTTP:\n%s", log)
	}

	requireNoKey(t, state, record, out.String())
}
