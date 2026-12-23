package linstor_test

import (
	"crypto/tls"
	"errors"
	"net/http"
	"slices"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/plan"
)

// atVersion is a controller of version that the cluster's Incus uses.
func atVersion(version string) linstor.Controller {
	return linstor.Controller{Connection: "http://10.171.0.5:3370", Version: version}
}

// joinPlan is the plan of virga cluster join node-3, built from c.
func joinPlan(t *testing.T, c *model.Cluster) *plan.Plan {
	t.Helper()

	return planOf(t, c, cluster.Join.With(cluster.JoinArgs{Node: "node-3"}))
}

// joinGates are the gates of the module's part in the join of node.
func joinGates(node string) []string {
	return []string{"the linstor section, for " + node, node + "'s satellite is the controller's version", "drive " + node + ":linstor"}
}

// joinEntries are the entries of the module's part in the join of node.
func joinEntries(node string) []string {
	return []string{
		"create pool linstor on " + node,
		"create volume linstor/linstor on " + node,
		"enable " + node + "'s satellite",
		"register " + node + " in LINSTOR",
		node + "'s satellite is online",
		"create LINSTOR's storage pool on " + node,
	}
}

// insertAfter is names with more after the entry after.
func insertAfter(names []string, after string, more ...string) []string {
	return slices.Insert(slices.Clone(names), slices.Index(names, after)+1, more...)
}

// requirePart fails the test unless what the module adds to node-3's join on c is gates, and entries between the clear step and the node's local storage.
func requirePart(t *testing.T, c *model.Cluster, gates, entries []string) *plan.Plan {
	t.Helper()

	bare := joinPlan(t, founded(installed(t, nil), atVersion("1.35.3")))
	p := joinPlan(t, c)

	requireNames(t, "gates", checkNames(p.Gates()), append(checkNames(bare.Gates()), gates...))
	requireNames(t, "entries", entryNames(p), insertAfter(entryNames(bare), "clear node-3's certificate", entries...))
	requireNames(t, "postconditions", checkNames(p.Posts()), checkNames(bare.Posts()))

	return p
}

func TestJoinPlan(t *testing.T) {
	c := founded(installed(t, remote), atVersion("1.35.3"))

	for _, gate := range requirePart(t, c, joinGates("node-3"), joinEntries("node-3")).Gates() {
		err := gate.Check(c)
		if err != nil {
			t.Errorf("the gate %s: %v, want it to hold", gate.Name, err)
		}
	}
}

func TestJoinOfADisklessNode(t *testing.T) {
	c := founded(installed(t, withoutStorage("node-3")), atVersion("1.35.3"))

	requirePart(t, c, joinGates("node-3")[:2], []string{"enable node-3's satellite", "register node-3 in LINSTOR", "node-3's satellite is online"})
}

func TestJoinGateRefusesAWrongSection(t *testing.T) {
	c := founded(installed(t, withoutStorage("node-9")), atVersion("1.35.3"))
	p := requirePart(t, c, []string{"the linstor section, for node-3"}, nil)

	requireContains(t, checkOf(t, p.Gates(), "the linstor section, for node-3")(c), "module linstor", "node-9")
}

func TestJoinGateRefusesAnotherVersion(t *testing.T) {
	for _, tc := range []struct {
		ctl  linstor.Controller
		node linstor.Member
		want string
	}{
		{atVersion("1.36.0"), linstor.Member{Staged: "1.35.3"}, "node-3 has satellite 1.35.3 staged, the controller is 1.36.0. The join needs node-3 to have 1.36.0 staged, or a controller of version 1.35.3, which takes no member with another satellite"},
		{linstor.Controller{Connection: "x", Unread: "no route"}, linstor.Member{Staged: "1.35.3"}, "the controller wasn't read: no route"},
		{atVersion("1.35.3"), linstor.Member{Unread: "no route"}, "node-3's satellite wasn't read: no route"},
		{atVersion("1.35.3"), linstor.Member{}, "node-3 has no satellite staged" + getsApplication},
	} {
		c := founded(installed(t, remote), tc.ctl)
		linstor.From(c).Members["node-3"] = tc.node

		requireError(t, checkOf(t, joinPlan(t, c).Gates(), "node-3's satellite is the controller's version")(c), tc.want)
	}
}

func TestJoinGateHoldsWithTheKeyUnset(t *testing.T) {
	c := founded(installed(t, remote), linstor.Controller{})
	p := joinPlan(t, c)

	err := checkOf(t, p.Gates(), "node-3's satellite is the controller's version")(c)
	if err != nil {
		t.Fatalf("the gate without a controller: %v, want it to hold", err)
	}

	target := newTarget(t)
	target.Earlier = c

	requireNotDone(t, entryOf(t, p, "register node-3 in LINSTOR").Step, &plan.Action{Target: target}, true, "storage.linstor.controller_connection is unset", "1.35.3")
}

func TestJoinResumesAfterTheSatelliteCameOnline(t *testing.T) {
	p := joinPlan(t, founded(installed(t, remote), atVersion("1.35.3")))
	live := founded(installed(t, remote), atVersion("1.35.3"))

	node := incusos.From(live).Nodes["node-3"]
	node.Pools = append(node.Pools, incusos.Pool{Name: "linstor", Drives: []string{linstorID}, Volumes: []string{"linstor"}})
	incusos.From(live).Nodes["node-3"] = node

	member := linstor.From(live).Members["node-3"]
	member.Enabled = true
	linstor.From(live).Members["node-3"] = member
	linstor.From(live).Satellites["node-3"] = linstor.Satellite{Address: member.Addresses[0], Connection: "ONLINE"}

	var left []string

	for _, name := range joinEntries("node-3") {
		e := entryOf(t, p, name)

		if e.Step != nil && e.Step.Done(live) != nil || e.Wait != nil && e.Wait.Check(live) != nil {
			left = append(left, name)
		}
	}

	requireNames(t, "entries left", left, []string{"create LINSTOR's storage pool on node-3"})
}

func TestMemberConfig(t *testing.T) {
	source := []api.ClusterMemberConfigKey{{Entity: "storage-pool", Name: "remote", Key: "source", Value: "remote"}}

	for _, tc := range []struct {
		section any
		want    []api.ClusterMemberConfigKey
	}{
		{remote, source},
		{withoutStorage("node-3"), source},
		{withoutStorage("node-9"), nil},
		{nil, nil},
	} {
		got := linstor.Module{}.MemberConfig(installed(t, tc.section), cluster.JoinArgs{Node: "node-3"})
		if !slices.Equal(got, tc.want) {
			t.Fatalf("with the section %+v node-3 joins with %+v, want %+v", tc.section, got, tc.want)
		}
	}
}

func TestEnableAsksTheJoiningNodeByItsOwnCertificate(t *testing.T) {
	for _, swapped := range []bool{false, true} {
		member, joining := fake.NewNode(t), fake.NewNode(t)
		joining.HandleFunc("/os/1.0/services/linstor", func(*http.Request) (int, any) {
			return http.StatusOK, map[string]any{"config": map[string]any{"enabled": false}}
		})

		c := founded(installed(t, remote), atVersion("1.35.3"))
		c.Nodes["node-3"] = model.Node{Address: joining.Addr(), OwnCertificate: joining.Certificate()}
		step := entryOf(t, joinPlan(t, c), "enable node-3's satellite").Step

		if swapped {
			joining.Present(fake.NewNode(t))
		}

		target := newTarget(t)
		target.Virtual, target.Insecure, target.ServerCertificate = false, false, member.Certificate()

		err := step.Do(t.Context(), &plan.Action{Target: target})
		_, unverified := errors.AsType[*tls.CertificateVerificationError](err)

		if swapped != unverified || !swapped && err != nil {
			t.Fatalf("with node-3 presenting another certificate than the plan's model has %t, Do = %v, want the certificate refused then and nil otherwise", swapped, err)
		}

		switched := len(joining.Bodies("/os/1.0/services/linstor")) > 0
		if switched == swapped {
			t.Fatalf("with node-3 presenting another certificate than the plan's model has %t, its service was switched on: %t", swapped, switched)
		}
	}
}
