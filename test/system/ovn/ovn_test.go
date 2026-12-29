//go:build system

package ovn

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	osapi "github.com/lxc/incus-os/incus-osd/api"
	incus "github.com/lxc/incus/v7/client"
	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/internal/fault"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/ovn"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/runtime"
	"hosaka.cc/virga/test/suite"
)

// ovnTest is the kept environment with the module ovn in its setup, which a test's steps share, each working on what the ones before it left.
type ovnTest struct {
	suite.OnEnv

	remedy string // the command that removes node-3's old chassis, as the refusal of its join has to name it
}

// start takes the kept environment at clustered and starts it with the module ovn in the setup of o alone, so a change to ovn doesn't build the layer again. OVN isn't on it yet.
func start(t *testing.T) *ovnTest {
	t.Helper()

	suite.KeptAt(t, cluster.Clustered)

	o := &ovnTest{OnEnv: suite.Kept(t)}
	o.Setup.Modules = append(o.Setup.Modules, ovn.Module{})
	o.RequireCode(t, 0, "env", "start")

	return o
}

// TestOVNRebootAndPowerCycle takes OVN, whose centrals stay on their members by a volume alone, through a central that is down, the reboot of a member and a power-off and a power-on, with a network that has no uplink beside one that has.
func TestOVNRebootAndPowerCycle(t *testing.T) {
	o := start(t)

	suite.RunSteps(t, []suite.Step{
		{Name: "bring", Run: o.bring},
		{Name: "refused", Run: o.refused},
		{Name: "reboot", Run: o.reboot},
		{Name: "power", Run: o.power},
	})
}

// TestOVNNodeJoins loses node-3, which runs no central, installs it again and joins it, which has to wait until its old chassis is deleted.
func TestOVNNodeJoins(t *testing.T) {
	o := start(t)

	suite.RunSteps(t, []suite.Step{
		{Name: "bring", Run: o.bringOnTwo},
		{Name: "lose", Run: o.lose},
		{Name: "refused", Run: o.joinRefused},
		{Name: "join", Run: o.join},
		{Name: "reach", Run: o.reach},
	})
}

func (o *ovnTest) bring(t *testing.T) {
	o.bringUp(t, "node-1", "node-2", "node-3")

	e := suite.Open(t, o.Name)
	srv := suite.NodeClient(t, e, "node-1")

	createIsolated(t, srv)
	createRouted(t, e, srv)

	o.registered(t)
	o.requireOVN(t)
}

// refused stops db-3, with which every change that takes a member down is refused.
func (o *ovnTest) refused(t *testing.T) {
	e := suite.Open(t, o.Name)
	srv := suite.NodeClient(t, e, "node-1")

	changeState(t, srv, "db-3", "stop")

	code, stdout, stderr := o.Virga(t, "ovn", "raft")
	if code != 1 || !strings.Contains(stdout, address(e, firstCentral+2)) {
		t.Fatalf("ovn raft with db-3 stopped = %d, %q, %q, want 1 naming its address", code, stdout, stderr)
	}

	code, stdout, stderr = o.Virga(t, "incusos", "reboot", "node-1")
	if code != 2 || !strings.Contains(stdout, "gate OVN is complete: refused") {
		t.Fatalf("incusos reboot node-1 with db-3 stopped = %d, %q, %q, want 2 by the gate OVN is complete", code, stdout, stderr)
	}

	members, err := srv.GetClusterMembers()
	if err != nil || slices.ContainsFunc(members, func(m api.ClusterMember) bool { return m.Status != string(cluster.Online) }) {
		t.Fatalf("the members after the refused reboot are %+v, %v, want each Online", members, err)
	}

	changeState(t, srv, "db-3", "start")
	o.within(t, time.Minute, ovn.RaftComplete)
}

// reboot reboots the member with the southbound database's leader, which another central has to take over.
func (o *ovnTest) reboot(t *testing.T) {
	before := o.centralMembers(t)
	member := southboundLeader(t, o.observe(t))

	code, stdout, stderr := o.Virga(t, "incusos", "reboot", member)
	if code != 0 {
		t.Fatalf("incusos reboot %s = %d, %q, %q, want 0", member, code, stdout, stderr)
	}

	for _, wait := range []string{"OVN is ready for " + member + "'s reboot", "OVN has a leader before " + member + "'s restore", "OVN is ready with " + member + " back"} {
		if !suite.HasLine(stdout, "wait "+wait+": done") {
			t.Fatalf("incusos reboot %s printed %q, want it to wait until %s", member, stdout, wait)
		}
	}

	o.requireOVN(t)

	after := o.centralMembers(t)
	if !slices.Equal(after, before) {
		t.Fatalf("the centrals are on %q after the reboot, want them on %q as before it", after, before)
	}
}

func (o *ovnTest) power(t *testing.T) {
	code, stdout, stderr := o.Virga(t, "env", "stop")
	if code != 0 || !suite.HasLine(stdout, "note the infrastructure it leaves running: lab/db-1, lab/db-2, lab/db-3") {
		t.Fatalf("env stop = %d, %q, %q, want 0 with the three centrals as infrastructure it leaves running", code, stdout, stderr)
	}

	code, stdout, stderr = o.Virga(t, "env", "start")
	if code != 0 {
		t.Fatalf("env start = %d, %q, %q, want 0", code, stdout, stderr)
	}

	log, err := runtime.OpenRecords("").Log(suite.DoneOperation(stdout))
	if err != nil {
		t.Fatalf("the log of the power-on: %v", err)
	}

	waitDone(t, log, "OVN is complete")
	chassis := waitDone(t, log, "every member is a chassis")
	networks := waitDone(t, log, "every OVN network has started")

	t.Logf("SETTLED: the OVN networks had started %s after every member was a chassis", networks.Sub(chassis).Round(time.Second))

	o.requireOVN(t)
}

func (o *ovnTest) bringOnTwo(t *testing.T) {
	o.bringUp(t, "node-1", "node-2", "node-2")
	createIsolated(t, suite.NodeClient(t, suite.Open(t, o.Name), "node-1"))

	o.registered(t)
	o.requireOVN(t)
}

// registered waits until every member is a chassis, since each registers after the PUT that switches its service on has answered.
func (o *ovnTest) registered(t *testing.T) {
	t.Helper()

	o.within(t, time.Minute, ovn.ChassisComplete)
}

// lose kills node-3, removes it and installs it again. OVN still lists its chassis then.
func (o *ovnTest) lose(t *testing.T) {
	c := o.observe(t)
	s := ovn.From(c)

	i := slices.IndexFunc(s.Chassis, func(chassis ovn.Chassis) bool { return chassis.Hostname == s.Nodes["node-3"].Hostname })
	if i < 0 {
		t.Fatalf("OVN lists the chassis %+v, want one of node-3", s.Chassis)
	}

	o.remedy = "ovn-sbctl --no-leader-only chassis-del " + s.Chassis[i].Name

	err := fault.Kill(t.Context(), suite.Open(t, o.Name), "node-3")
	if err != nil {
		t.Fatalf("fault.Kill of node-3: %v", err)
	}

	o.within(t, 5*time.Minute, cluster.MemberIs("node-3", cluster.Offline))
	o.RequireCode(t, 0, "cluster", "remove", "node-3")
	o.RequireCode(t, 0, "env", "reinstall", "node-3")
}

func (o *ovnTest) joinRefused(t *testing.T) {
	code, stdout, stderr := o.Virga(t, "cluster", "join", "node-3", "--wipe", "node-3:data")
	if code != 2 || !strings.Contains(stderr, "Remove it with "+o.remedy+" in a central") {
		t.Fatalf("cluster join node-3 beside its old chassis = %d, %q, %q, want 2 naming %s", code, stdout, stderr, o.remedy)
	}
}

// join runs the refusal's command in a central that doesn't lead the southbound database, since any has to take it, and joins node-3.
func (o *ovnTest) join(t *testing.T) {
	e := suite.Open(t, o.Name)

	all := ovn.From(o.observe(t)).Centrals

	i := slices.IndexFunc(all, func(central ovn.Central) bool {
		return central.Southbound.Unread == "" && central.Southbound.Leader != "self"
	})
	if i < 0 {
		t.Fatalf("each of the centrals %+v leads the southbound database or isn't read", all)
	}

	_, err := execute(t.Context(), suite.NodeClient(t, e, "node-1").UseProject(all[i].Project), all[i].Instance, strings.Fields(o.remedy)...)
	if err != nil {
		t.Fatalf("deleting node-3's old chassis: %v", err)
	}

	o.RequireCode(t, 0, "cluster", "join", "node-3", "--wipe", "node-3:data")

	target := runtime.ForEnv(e)
	joined, member := serviceOf(t, target, "node-3"), serviceOf(t, target, "node-1")

	if !joined.Enabled || joined.Database != member.Database {
		t.Fatalf("node-3's OVN service is on %t with the database %q, want it on with node-1's, %q", joined.Enabled, joined.Database, member.Database)
	}

	o.RequireCode(t, 0, "ovn", "chassis")
}

// reach has a container on node-3 ping one on node-1 over the network isolated.
func (o *ovnTest) reach(t *testing.T) {
	srv := suite.NodeClient(t, suite.Open(t, o.Name), "node-1")

	for _, member := range []string{"node-1", "node-3"} {
		err := launch(t.Context(), srv.UseTarget(member), "app-"+member, "alpine/3.25", nil, map[string]map[string]string{"eth0": {"type": "nic", "network": isolated}})
		if err != nil {
			t.Fatal(err)
		}
	}

	own, other := addressOf(t, srv, "app-node-3"), addressOf(t, srv, "app-node-1")

	out, err := execute(t.Context(), srv, "app-node-3", "ping", "-c", "3", "-W", "2", other)
	if err != nil {
		t.Fatalf("app-node-3 at %s pings app-node-1 at %s: %v", own, other, err)
	}

	t.Logf("app-node-3 at %s pings app-node-1 at %s:\n%s", own, other, out)
}

// requireOVN checks that OVN is whole by the module's three commands.
func (o *ovnTest) requireOVN(t *testing.T) {
	t.Helper()

	for _, check := range []string{"raft", "chassis", "networks"} {
		o.RequireCode(t, 0, "ovn", check)
	}
}

// observe is the cluster as the setup's modules read it now.
func (o *ovnTest) observe(t *testing.T) *model.Cluster {
	t.Helper()

	c, err := module.Observe(t.Context(), runtime.ForEnv(suite.Open(t, o.Name)), o.Setup.Modules)
	if err != nil {
		t.Fatalf("observing the cluster: %v", err)
	}

	return c
}

// within waits on the environment, on a run of its own, until check holds.
func (o *ovnTest) within(t *testing.T, deadline time.Duration, check model.Check) {
	t.Helper()

	e := suite.Open(t, o.Name)

	r, err := runtime.Start(runtime.Options{
		Out:     t.Output(),
		Target:  runtime.ForEnv(e),
		Modules: o.Setup.Modules,
		Machine: func(node string) runtime.Machine { return e.Machine(node) },
	})
	if err != nil {
		t.Fatal(err)
	}

	err = errors.Join(r.Wait(t.Context(), plan.Wait{Name: "eventually", Check: check, Deadline: deadline}), r.Close())
	if err != nil {
		t.Fatalf("waiting on environment %s: %v", o.Name, err)
	}
}

// centralMembers are the members that the centrals are on, in the order of centrals.
func (o *ovnTest) centralMembers(t *testing.T) []string {
	t.Helper()

	srv := suite.NodeClient(t, suite.Open(t, o.Name), "node-1").UseProject(lab)

	var members []string

	for _, name := range centrals {
		i, _, err := srv.GetInstance(name)
		if err != nil {
			t.Fatalf("the central %s: %v", name, err)
		}

		members = append(members, i.Location)
	}

	return members
}

// southboundLeader is the member of c whose central leads the southbound database.
func southboundLeader(t *testing.T, c *model.Cluster) string {
	t.Helper()

	all := ovn.From(c).Centrals

	i := slices.IndexFunc(all, func(central ovn.Central) bool { return central.Southbound.Leader == "self" })
	if i < 0 {
		t.Fatalf("none of the centrals %+v leads the southbound database", all)
	}

	return all[i].Member
}

// changeState has Incus do action to an instance of the project lab.
func changeState(t *testing.T, srv incus.InstanceServer, instance, action string) {
	t.Helper()

	op, err := srv.UseProject(lab).UpdateInstanceState(instance, api.InstanceStatePut{Action: action, Timeout: -1}, "")
	if err == nil {
		err = op.WaitContext(t.Context())
	}

	if err != nil {
		t.Fatalf("%s %s: %v", action, instance, err)
	}
}

// waitDone is when the operation's log has the wait done.
func waitDone(t *testing.T, log []runtime.Outcome, wait string) time.Time {
	t.Helper()

	i := slices.IndexFunc(log, func(o runtime.Outcome) bool { return o.Kind == "wait" && o.Name == wait && o.Outcome == "done" })
	if i < 0 {
		t.Fatalf("the operation's log has no wait %s done", wait)
	}

	return log[i].Time
}

// serviceOf is the config of node's OVN service.
func serviceOf(t *testing.T, target *module.Target, node string) osapi.ServiceOVNConfig {
	t.Helper()

	var service osapi.ServiceOVN

	client, err := nodeClient(target, node)
	if err == nil {
		err = client.Get(t.Context(), servicePath, &service)
	}

	if err != nil {
		t.Fatalf("%s's OVN service: %v", node, err)
	}

	return service.Config
}

// addressOf is the instance's IPv4 address, for which it has 30 seconds.
func addressOf(t *testing.T, srv incus.InstanceServer, instance string) string {
	t.Helper()

	for end := time.Now().Add(30 * time.Second); time.Now().Before(end); time.Sleep(time.Second) {
		state, _, err := srv.GetInstanceState(instance)
		if err != nil {
			t.Fatal(err)
		}

		for _, a := range state.Network["eth0"].Addresses {
			if a.Family == "inet" {
				return a.Address
			}
		}
	}

	t.Fatalf("%s has no IPv4 address after 30 seconds", instance)

	return ""
}
