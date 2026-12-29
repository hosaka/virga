package ovn_test

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/ovn"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/test/hooked"
)

// The module's gates in a power-off and its waits in a power-on, by their names in the plan.
const (
	knownGate    = "OVN's centrals are known"
	networkGate  = "no central is on an OVN network"
	completeName = "OVN is complete"
	chassisWait  = "every member is a chassis"
	startedWait  = "every OVN network has started"
)

// brokenForGood is what a gate says of an instance that Incus gives no state of, by linstor's gate on a resume too.
const brokenForGood = ". Delete it if it is broken for good"

// powered is complete with what a power-off reads beside it: every node answers, default/app runs on the OVN network default/apps, and the centrals run on the bridge infra.
func powered() *model.Cluster {
	c := complete()
	system := &incusos.State{Nodes: map[string]incusos.Node{}}
	s := &cluster.State{
		Nodes:     map[string]cluster.Node{},
		Instances: []cluster.Instance{{Project: "default", Name: "app", Type: "container", Member: "node-1", Status: "Running", Networks: []string{"apps"}}},
	}

	for _, central := range ovn.From(c).Centrals {
		c.Nodes[central.Member] = model.Node{Address: central.Member + ":8443"}
		system.Nodes[central.Member] = incusos.Node{}
		s.Nodes[central.Member] = cluster.Node{Answers: true, Clustered: true}
		s.Instances = append(s.Instances, cluster.Instance{Project: central.Project, Name: central.Instance, Type: "container", Member: central.Member, Status: "Running", Networks: []string{"infra"}})
	}

	c.SetPart("incusos", system)
	c.SetPart("cluster", s)

	return c
}

// changedTo is powered after change.
func changedTo(change func(c *model.Cluster, s *ovn.State)) *model.Cluster {
	c := powered()
	change(c, ovn.From(c))

	return c
}

// hide makes the central at index i one whose instance isn't known, for reason.
func hide(s *ovn.State, i int, reason string) {
	unread := ovn.Raft{Unread: reason}
	s.Centrals[i] = ovn.Central{Address: s.Centrals[i].Address, Unread: reason, Northbound: unread, Southbound: unread}
}

// hideAll hides every central for reason.
func hideAll(reason string) func(c *model.Cluster, s *ovn.State) {
	return func(_ *model.Cluster, s *ovn.State) {
		for i := range s.Centrals {
			hide(s, i, reason)
		}
	}
}

// moveOut makes every central one that runs outside the cluster.
func moveOut(_ *model.Cluster, s *ovn.State) {
	s.Outside, s.Chassis, s.ChassisUnread = true, nil, "no central that was read has a leader of its southbound database"

	for i, central := range s.Centrals {
		hide(s, i, "no running instance has the address "+central.Address)
	}
}

// putOn has the instance at index i of c's, of which the first is the app, on networks alone.
func putOn(c *model.Cluster, i int, networks ...string) {
	cluster.From(c).Instances[i].Networks = networks
}

// planOf is the plan of intent built from c by incusos, cluster, ovn and others, a resume's when an earlier run began the steps began.
func planOf(t *testing.T, c *model.Cluster, intent op.Intent, began []string, others ...module.Module) *plan.Plan {
	t.Helper()

	return planBy(t, append([]module.Module{incusos.Module{}, cluster.Module{}, ovn.Module{}}, others...), c, intent, began)
}

// planBy is planOf by modules alone.
func planBy(t *testing.T, modules []module.Module, c *model.Cluster, intent op.Intent, began []string) *plan.Plan {
	t.Helper()

	p := plan.New(modules)
	p.SetResumed(len(began) > 0)
	p.SetBegan(began)
	intent.Plan(p, c)

	err := p.Validate()
	if err != nil {
		t.Fatalf("the plan: %v", err)
	}

	return p
}

// powerOff is the plan of a power-off built from c, as planOf has it.
func powerOff(t *testing.T, c *model.Cluster, began []string, others ...module.Module) *plan.Plan {
	t.Helper()

	return planOf(t, c, cluster.PowerOff.With(cluster.PowerOffArgs{}), began, others...)
}

// entryNames are the names of p's steps and waits.
func entryNames(p *plan.Plan) []string {
	var names []string
	for _, e := range p.Entries() {
		names = append(names, e.Name())
	}

	return names
}

// gateNames are the names of p's gates.
func gateNames(p *plan.Plan) []string {
	var names []string
	for _, gate := range p.Gates() {
		names = append(names, gate.Name)
	}

	return names
}

// requireNames fails the test unless the names of what is are want.
func requireNames(t *testing.T, what string, got, want []string) {
	t.Helper()

	if !slices.Equal(got, want) {
		t.Fatalf("the %s are\n%q\nwant\n%q", what, got, want)
	}
}

// waitOf is p's wait name.
func waitOf(t *testing.T, p *plan.Plan, name string) *plan.Wait {
	t.Helper()

	i := slices.Index(entryNames(p), name)
	if i < 0 || p.Entries()[i].Wait == nil {
		t.Fatalf("the plan has no wait %s, it has %q", name, entryNames(p))
	}

	return p.Entries()[i].Wait
}

// waitsOn is what refusals has of a gate that isn't judged and waits on gate.
func waitsOn(gate string) string {
	return "waits on the gate " + gate
}

// refusals are why p's gates don't hold on c, by name.
func refusals(p *plan.Plan, c *model.Cluster) map[string]string {
	reasons := map[string]string{}

	for _, gate := range p.Gates() {
		err := gate.Check(c)
		on, unjudged := model.WaitsOn(err)

		switch {
		case unjudged:
			reasons[gate.Name] = waitsOn(on)
		case err != nil:
			reasons[gate.Name] = err.Error()
		}
	}

	return reasons
}

// requireRefusals fails the test unless want is why p's gates don't hold on c, by name.
func requireRefusals(t *testing.T, p *plan.Plan, c *model.Cluster, want map[string]string) {
	t.Helper()

	got := refusals(p, c)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("the gates refuse with\n%q\nwant\n%q", got, want)
	}
}

// requireNoStepOn fails the test when a step of p names an instance.
func requireNoStepOn(t *testing.T, p *plan.Plan, instance string) {
	t.Helper()

	for _, e := range p.Entries() {
		if e.Step != nil && strings.Contains(e.Step.Say, instance) {
			t.Errorf("the step %s says %q, want no step on %s", e.Step.Name, e.Step.Say, instance)
		}
	}
}

// clusterGates are the gates the cluster module has in a power-off.
var clusterGates = []string{"a cluster to power off", "every member is online", "every member answers at its address", "the cluster's instances were read"}

// offEntries are the entries of a power-off of powered with OVN's centrals known.
var offEntries = []string{
	"note the running apps",
	"stop the apps of priority 0",
	"power off node-1", "power off node-2", "power off node-3",
	"nothing answers at any member's address",
}

// leaves are the cluster module's notes of a power-off that stops the app and leaves the centrals running.
var leaves = []string{"the apps it stops: default/app", "the infrastructure it leaves running: default/ovn-central-1, default/ovn-central-2, default/ovn-central-3"}

func TestPowerOffPlan(t *testing.T) {
	c := powered()
	p := powerOff(t, c, nil)

	requireNames(t, "gates", gateNames(p), slices.Concat(clusterGates, []string{knownGate, networkGate, completeName}))
	requireRefusals(t, p, c, map[string]string{})
	requireNames(t, "entries", entryNames(p), offEntries)
	requireNames(t, "notes", p.Notes(), leaves)
	requireNoStepOn(t, p, "ovn-central")

	for gate, want := range map[string]time.Duration{knownGate: 10 * time.Second, networkGate: 0, completeName: 10 * time.Second} {
		if p.Within(gate) != want {
			t.Errorf("the gate %s has %s to hold, want %s", gate, p.Within(gate), want)
		}
	}
}

// An operation can ask for the gates more than once, as an update does for each member it reboots.
func TestTheGatesAreOnceInAPlan(t *testing.T) {
	c := powered()
	p := powerOff(t, c, nil)
	want := gateNames(p)

	ovn.Module{}.AppsRunning(p, c, cluster.PowerOffArgs{})
	requireNames(t, "gates", gateNames(p), want)
}

func TestPowerOffRefusesACentralItWouldStop(t *testing.T) {
	const (
		third = "default/ovn-central-3 is known as OVN's central only now, and this plan would stop it as an app. "
		all   = "default/ovn-central-1, default/ovn-central-2 and default/ovn-central-3 are known as OVN's centrals only now, and this plan would stop them as apps. "
		again = "Start the power-off again"
		anew  = "Abandon this operation and start the power-off again"
	)

	live := powered()
	without := changedTo(func(_ *model.Cluster, s *ovn.State) { hide(s, 2, "no running instance has the address 10.0.0.103") })
	outside := changedTo(moveOut)
	began := []string{"note the running apps"}

	for _, tc := range []struct {
		name    string
		planned *model.Cluster
		began   []string
		want    string
	}{
		{"one", without, nil, third + again},
		{"one, on a resume", without, began, third + anew},
		{"all of them outside when it was planned", outside, nil, all + again},
		{"all of them, on a resume", outside, began, all + anew},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := powerOff(t, tc.planned, tc.began)
			requireRefusals(t, p, live, map[string]string{knownGate: tc.want})

			// The plan can't change any more.
			for _, gate := range p.Gates() {
				if gate.Name == knownGate && !errors.Is(gate.Check(live), model.ErrWontRecover) {
					t.Errorf("the gate %s can recover, want it to refuse at once", gate.Name)
				}
			}
		})
	}

	// A module of the repository names it by itself, so no plan stops it.
	p := powerOff(t, without, nil, hooked.Module{Label: "mine", Infra: []cluster.Instance{{Project: "default", Name: "ovn-central-3"}}})
	requireRefusals(t, p, live, map[string]string{})
}

func TestPowerOffRefuses(t *testing.T) {
	const (
		notKnown = "Virga can't tell which instances OVN's centrals run in: "
		twins    = "several instances have the address 10.0.0.103: default/ovn-central-3 and team/twin"
		noState  = cluster.NoState + "default/broken, which may have a central's address"
		onApps   = " is on the OVN network apps, which only starts once the centrals answer. Move it to a network that isn't OVN's"
		onWeb    = " is on the OVN network web, which only starts once the centrals answer. Move it to a network that isn't OVN's"
		silent   = "default/vm runs and shows no address, so it may have 10.0.0.101 or 10.0.0.102 or 10.0.0.103. Stop it, or have Incus see its address, as with the incus-agent in a virtual machine"
		short    = "default/ovn-central-1's northbound database lists 2 servers, and OVN has 3 centrals"
	)

	// Of a central that isn't known the first gate alone gives the reason.
	unknown := func(reason string) map[string]string {
		return map[string]string{knownGate: notKnown + reason, networkGate: waitsOn(knownGate), completeName: waitsOn(knownGate)}
	}

	shorten := func(s *ovn.State) { s.Centrals[0].Northbound.Servers = s.Centrals[0].Northbound.Servers[:2] }

	p := powerOff(t, powered(), nil)

	for _, tc := range []struct {
		name   string
		change func(c *model.Cluster, s *ovn.State)
		want   map[string]string
	}{
		{"an address that two instances have", func(_ *model.Cluster, s *ovn.State) { hide(s, 2, twins) }, unknown(twins)},
		{"an instance without a state", func(_ *model.Cluster, s *ovn.State) {
			hide(s, 1, noState)
			hide(s, 2, noState)
		}, unknown(noState + brokenForGood)},
		{"two reasons", func(_ *model.Cluster, s *ovn.State) {
			hide(s, 1, noState)
			hide(s, 2, twins)
		}, unknown(noState + brokenForGood + ", " + twins)},
		{"an instance that shows no address", hideAll(silent), unknown(silent)},
		{"a key that doesn't parse any more", func(_ *model.Cluster, s *ovn.State) {
			*s = ovn.State{Connection: "x", Unread: badKey, ChassisUnread: badKey}
		}, unknown(badKey)},
		{
			"a key that was unset since", func(_ *model.Cluster, s *ovn.State) { *s = ovn.State{} },
			map[string]string{knownGate: unset, networkGate: waitsOn(knownGate), completeName: waitsOn(knownGate)},
		},
		{"the others have reasons of their own", func(c *model.Cluster, s *ovn.State) {
			hide(s, 2, twins)
			putOn(c, 2, "apps")
			shorten(s)
		}, map[string]string{knownGate: notKnown + twins, networkGate: "default/ovn-central-2" + onApps, completeName: short}},

		{"a central on an OVN network", func(c *model.Cluster, _ *ovn.State) { putOn(c, 1, "apps", "infra") }, map[string]string{networkGate: "default/ovn-central-1" + onApps}},
		{"two of them, on two", func(c *model.Cluster, s *ovn.State) {
			s.Networks = append(s.Networks, ovn.Network{Project: "default", Name: "web"})
			putOn(c, 1, "apps", "web")
			putOn(c, 3, "web")
		}, map[string]string{networkGate: "default/ovn-central-1" + onApps + ", default/ovn-central-1" + onWeb + ", default/ovn-central-3" + onWeb}},
		{
			"the networks unread", func(_ *model.Cluster, s *ovn.State) { s.Networks, s.NetworksUnread = nil, "boom" },
			map[string]string{networkGate: "Virga can't tell which networks are OVN's: boom"},
		},
		{
			"a central that isn't listed", func(c *model.Cluster, _ *ovn.State) {
				cluster.From(c).Instances = cluster.From(c).Instances[:3]
			},
			map[string]string{networkGate: "Virga can't tell which networks default/ovn-central-3 is on: it isn't among the cluster's instances"},
		},

		{"a database short of a server", func(_ *model.Cluster, s *ovn.State) { shorten(s) }, map[string]string{completeName: short}},
		{"a central that stopped", func(_ *model.Cluster, s *ovn.State) { down(s, 2) }, map[string]string{completeName: down3}},
		{
			"a stopped one that no run saw", func(_ *model.Cluster, s *ovn.State) { hide(s, 2, "no running instance has the address 10.0.0.103") },
			map[string]string{completeName: "OVN's central at 10.0.0.103 wasn't read: no running instance has the address 10.0.0.103"},
		},
		{"all of them outside now", moveOut, map[string]string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requireRefusals(t, p, changedTo(tc.change), tc.want)
		})
	}
}

// A NIC names a network of the instance's project, or of default while that project has none of its own.
func TestPowerOffOfACentralInAProject(t *testing.T) {
	const on = "team/ovn-central-2 is on the OVN network %s, which only starts once the centrals answer. Move it to a network that isn't OVN's"

	for network, want := range map[string]map[string]string{
		"web":   {networkGate: fmt.Sprintf(on, "web")},
		"apps":  {networkGate: fmt.Sprintf(on, "apps")},
		"infra": {},
	} {
		c := changedTo(func(c *model.Cluster, s *ovn.State) {
			s.Networks = append(s.Networks, ovn.Network{Project: "team", Name: "web"})
			s.Centrals[1].Project, cluster.From(c).Instances[2].Project = "team", "team"
			putOn(c, 2, network)
			putOn(c, 3, "web") // of the project default, where web isn't OVN's
		})

		requireRefusals(t, powerOff(t, c, nil), c, want)
	}
}

// Without the cluster's word on its instances or its members the first gate alone says so for the three.
func TestPowerOffRefusesAClusterThatIsntRead(t *testing.T) {
	const instances = "Virga can't tell which instances OVN's centrals run in: the instances weren't read: boom"

	p := powerOff(t, powered(), nil)

	unread := changedTo(func(c *model.Cluster, s *ovn.State) {
		cluster.From(c).Unread, cluster.From(c).Instances = "boom", nil

		for i := range s.Centrals {
			hide(s, i, "the instances weren't read: boom")
		}
	})
	requireRefusals(t, p, unread, map[string]string{
		"the cluster's instances were read": "the cluster's instances weren't read: boom",
		knownGate:                           instances,
		networkGate:                         waitsOn(knownGate),
		completeName:                        waitsOn(knownGate),
	})

	// A model that knows the centrals all the same doesn't tell their networks.
	unread = changedTo(func(c *model.Cluster, _ *ovn.State) { cluster.From(c).Unread = "boom" })
	requireRefusals(t, p, unread, map[string]string{
		"the cluster's instances were read": "the cluster's instances weren't read: boom",
		networkGate:                         "Virga can't tell which networks OVN's centrals are on: boom",
	})

	listless := changedTo(func(c *model.Cluster, s *ovn.State) {
		c.Server, c.Members, c.MembersUnread = nil, map[string]model.Member{}, "no quorum"
		*s = ovn.State{Nodes: s.Nodes}
	})

	for _, gate := range p.Gates()[len(clusterGates):] {
		err := gate.Check(listless)
		on, _ := model.WaitsOn(err)

		if !errors.Is(err, model.ErrMembersUnread) || gate.Name != knownGate && on != knownGate {
			t.Errorf("without the members the gate %s returned %v and waits on %q, want ErrMembersUnread, given by the gate %s", gate.Name, err, on, knownGate)
		}
	}
}

func TestPowerOffNotes(t *testing.T) {
	const (
		out      = "OVN's centrals run in no instance of this cluster, 10.0.0.101, 10.0.0.102 and 10.0.0.103, so Virga doesn't judge their databases. If one runs in an instance all the same, it is stopped as an app unless a module names it as infrastructure"
		stopsAll = "the apps it stops: default/app, default/ovn-central-1, default/ovn-central-2, default/ovn-central-3"
		later    = ", which comes up after a power-on only once Incus has tried it again, up to a minute after the centrals run"
	)

	c := changedTo(moveOut)
	p := powerOff(t, c, nil)
	requireNames(t, "gates with the centrals outside", gateNames(p), slices.Concat(clusterGates, []string{knownGate, networkGate}))
	requireRefusals(t, p, c, map[string]string{})
	requireNames(t, "notes with the centrals outside", p.Notes(), []string{out, stopsAll, "no module names any infrastructure"})

	names := hooked.Module{Label: "mine", Infra: []cluster.Instance{
		{Project: "team", Name: "dns"},
		{Project: "default", Name: "linstor-controller"},
		{Project: "default", Name: "ovn-central-1"},
	}}

	infrastructure := func(networks ...string) *model.Cluster {
		return changedTo(func(c *model.Cluster, s *ovn.State) {
			s.Networks = append(s.Networks, ovn.Network{Project: "team", Name: "web"})
			putOn(c, 1, "apps") // a central, which the gate judges
			cluster.From(c).Instances = append(cluster.From(c).Instances,
				cluster.Instance{Project: "team", Name: "dns", Status: "Running", Networks: []string{"apps", "web"}},
				cluster.Instance{Project: "default", Name: "linstor-controller", Status: "Running", Networks: networks},
			)
		})
	}

	rest := []string{
		"team/dns is infrastructure on the OVN network apps" + later,
		"team/dns is infrastructure on the OVN network web" + later,
		"the apps it stops: default/app", "the infrastructure it leaves running: default/linstor-controller, default/ovn-central-1, default/ovn-central-2, default/ovn-central-3, team/dns",
	}

	requireNames(t, "notes", powerOff(t, infrastructure("apps", "infra"), nil, names).Notes(),
		append([]string{"default/linstor-controller is infrastructure on the OVN network apps" + later}, rest...))
	requireNames(t, "notes with the controller on a bridge", powerOff(t, infrastructure("infra", "web"), nil, names).Notes(), rest)
}

func TestPowerOffAddsNothing(t *testing.T) {
	bare := func(c *model.Cluster, began []string) *plan.Plan {
		return planBy(t, []module.Module{incusos.Module{}, cluster.Module{}}, c, cluster.PowerOff.With(cluster.PowerOffArgs{}), began)
	}

	unset := changedTo(func(c *model.Cluster, s *ovn.State) {
		*s = ovn.State{Nodes: s.Nodes}
		putOn(c, 1, "apps")
	})
	p := powerOff(t, unset, nil)
	requireNames(t, "gates with the key unset", gateNames(p), clusterGates)
	requireNames(t, "entries with the key unset", entryNames(p), entryNames(bare(unset, nil)))
	requireNames(t, "notes with the key unset", p.Notes(), bare(unset, nil).Notes())

	// The centrals go down with the members, so nothing of OVN can be asked any more.
	c := changedTo(func(c *model.Cluster, _ *ovn.State) { putOn(c, 1, "apps") })
	began := []string{"note the running apps", "stop the apps of priority 0", "power off node-1"}
	p = powerOff(t, c, began)
	requireNames(t, "gates once node-1's power-off began", gateNames(p), clusterGates)
	requireNames(t, "entries once node-1's power-off began", entryNames(p), entryNames(bare(c, began)))
	requireNames(t, "notes once node-1's power-off began", p.Notes(), []string{
		"the apps were stopped before the first member went off. One started since goes down with its member, and Incus starts it again with it unless its boot.autostart says otherwise", "the infrastructure it leaves running: default/ovn-central-1, default/ovn-central-2, default/ovn-central-3",
	})
}

// seeTo is what a refusal on a resumed power-off ends in, by linstor's gates too.
const seeTo = ". See to what the report names and resume the operation. If the apps have to run before that, abandon it and start those that are stopped with incus start"

// Until a member's power-off began a resume asks for all of it again. The apps may be stopped by then, so a refusal says how to go on.
func TestPowerOffResume(t *testing.T) {
	const (
		twins   = "several instances have the address 10.0.0.103: default/ovn-central-3 and team/twin"
		noState = cluster.NoState + "default/broken, which may have a central's address"
		onApps  = "default/ovn-central-1 is on the OVN network apps, which only starts once the centrals answer. Move it to a network that isn't OVN's"
	)

	p := powerOff(t, powered(), []string{"note the running apps", "stop the apps of priority 0"})
	requireNames(t, "gates", gateNames(p), slices.Concat(clusterGates, []string{knownGate, networkGate, completeName}))
	requireNames(t, "entries", entryNames(p), offEntries)

	for _, tc := range []struct {
		change func(c *model.Cluster, s *ovn.State)
		want   map[string]string
	}{
		{func(*model.Cluster, *ovn.State) {}, map[string]string{}},
		{func(_ *model.Cluster, s *ovn.State) { down(s, 2) }, map[string]string{completeName: down3 + seeTo}},
		{func(c *model.Cluster, _ *ovn.State) { putOn(c, 1, "apps") }, map[string]string{networkGate: onApps + seeTo}},
		{func(_ *model.Cluster, s *ovn.State) { hide(s, 2, twins) }, map[string]string{
			knownGate:    "Virga can't tell which instances OVN's centrals run in: " + twins + seeTo,
			networkGate:  waitsOn(knownGate),
			completeName: waitsOn(knownGate),
		}},
		{func(_ *model.Cluster, s *ovn.State) { hide(s, 2, noState) }, map[string]string{
			knownGate:    "Virga can't tell which instances OVN's centrals run in: " + noState + brokenForGood + seeTo,
			networkGate:  waitsOn(knownGate),
			completeName: waitsOn(knownGate),
		}},
	} {
		live := changedTo(tc.change)
		cluster.From(live).Instances[0].Status = "Stopped"
		requireRefusals(t, p, live, tc.want)
	}
}

// A reboot stops no app, so its gates say nothing of the apps and pass a central that the plan was made without.
func TestTheGatesWhereNoAppIsStopped(t *testing.T) {
	planned := changedTo(func(_ *model.Cluster, s *ovn.State) { hide(s, 2, "no running instance has the address 10.0.0.103") })

	p := plan.New([]module.Module{incusos.Module{}, cluster.Module{}, ovn.Module{}})
	p.SetResumed(true)
	ovn.CentralGates(p, planned, false)

	requireNames(t, "gates", gateNames(p), []string{knownGate, networkGate, completeName})
	requireRefusals(t, p, powered(), map[string]string{})
	requireRefusals(t, p, changedTo(func(_ *model.Cluster, s *ovn.State) { down(s, 2) }), map[string]string{completeName: down3})
}

// A power-off asks for all of it, whatever a member's status.
func TestPowerOffWithAMemberThatIsntOnline(t *testing.T) {
	for _, status := range []model.MemberStatus{model.Evacuated, model.Blocked} {
		c := changedTo(func(c *model.Cluster, s *ovn.State) {
			c.Members["node-3"] = model.Member{Status: status}
			down(s, 2)
		})
		requireRefusals(t, powerOff(t, powered(), nil), c, map[string]string{"every member is online": fmt.Sprintf("node-3 is %s: ", status), completeName: down3})
	}
}

// afterPowerOff is powered with the app stopped by a power-off that kept it, after change.
func afterPowerOff(change func(c *model.Cluster, s *ovn.State)) *model.Cluster {
	c := changedTo(change)
	s := cluster.From(c)
	s.Instances[0].Status = "Stopped"
	s.Kept = &cluster.Kept{Stopped: []cluster.StoppedApp{{Project: "default", Name: "app"}}, ByPowerOff: true}

	return c
}

// onEntries are the entries of a power-on that starts the app, with waits before the start.
func onEntries(waits ...string) []string {
	return slices.Concat(
		[]string{"every member is online and answers for its pools", "every member reaches the others", "every infrastructure instance is running"},
		waits,
		[]string{"start the apps of priority 0", "clear the list of stopped apps"},
	)
}

func TestPowerOnPlan(t *testing.T) {
	const wontJudge = "OVN's centrals run in no instance of this cluster, 10.0.0.101, 10.0.0.102 and 10.0.0.103, so Virga doesn't judge their databases"

	on := cluster.PowerOn.With(cluster.PowerOnArgs{})
	p := planOf(t, afterPowerOff(func(*model.Cluster, *ovn.State) {}), on, nil)
	requireNames(t, "entries", entryNames(p), onEntries(completeName, chassisWait, startedWait))
	requireNames(t, "notes", p.Notes(), nil)

	for _, name := range []string{completeName, chassisWait, startedWait} {
		w := waitOf(t, p, name)
		if w.Deadline != 5*time.Minute {
			t.Errorf("the wait %s has %s, want 5 minutes", name, w.Deadline)
		}

		err := w.Check(powered())
		if err != nil {
			t.Errorf("the wait %s returned %v with OVN up, want it to hold", name, err)
		}
	}

	outside := afterPowerOff(moveOut)
	p = planOf(t, outside, on, nil)
	requireNames(t, "entries with the centrals outside", entryNames(p), onEntries(startedWait))
	requireNames(t, "notes with the centrals outside", p.Notes()[:1], []string{wontJudge})

	unset := afterPowerOff(func(_ *model.Cluster, s *ovn.State) { *s = ovn.State{Nodes: s.Nodes} })
	p = planOf(t, unset, on, nil)
	bare := planBy(t, []module.Module{incusos.Module{}, cluster.Module{}}, unset, on, nil)
	requireNames(t, "entries with the key unset", entryNames(p), onEntries())
	requireNames(t, "notes with the key unset", p.Notes(), bare.Notes())
}

// Each wait looks at the cluster as it is then, a member that the plan doesn't know included.
func TestPowerOnWaits(t *testing.T) {
	p := planOf(t, afterPowerOff(func(*model.Cluster, *ovn.State) {}), cluster.PowerOn.With(cluster.PowerOnArgs{}), nil)

	for _, tc := range []struct {
		wait   string
		change func(c *model.Cluster, s *ovn.State)
		want   string
	}{
		{completeName, func(_ *model.Cluster, s *ovn.State) { down(s, 2) }, down3},
		{chassisWait, func(c *model.Cluster, s *ovn.State) {
			c.Members["node-2"] = model.Member{Status: model.Offline}
			c.Members["node-4"] = model.Member{Status: model.Online}
			s.Nodes["node-4"] = ovn.Node{Hostname: "node-4.virga.test"}
			s.Chassis = s.Chassis[2:]
		}, "node-1 has no chassis of its host name, node-1.virga.test, node-2 has no chassis of its host name, node-2.virga.test, node-4's OVN service is off"},
		{chassisWait, func(_ *model.Cluster, s *ovn.State) { s.Chassis, s.ChassisUnread = nil, "boom" }, "OVN's chassis weren't read: boom"},
		{
			startedWait, func(_ *model.Cluster, s *ovn.State) {
				setOn(s, "node-2", ovn.NetworkOn{Status: "Created", PortMissing: true})
			},
			"default/apps hasn't started on node-2: its port to the uplink isn't there. Incus tries again every minute",
		},
	} {
		err := waitOf(t, p, tc.wait).Check(changedTo(tc.change))
		if err == nil || err.Error() != tc.want {
			t.Errorf("the wait %s returned %v, want %q", tc.wait, err, tc.want)
		}
	}

	listless := changedTo(func(c *model.Cluster, _ *ovn.State) { c.Server, c.Members, c.MembersUnread = nil, nil, "no quorum" })
	for _, name := range []string{completeName, chassisWait, startedWait} {
		err := waitOf(t, p, name).Check(listless)
		if !errors.Is(err, model.ErrMembersUnread) {
			t.Errorf("without the members the wait %s returned %v, want ErrMembersUnread", name, err)
		}
	}
}

// asleep is the model of a cluster where nothing runs and no central's instance is known, with kept as what cluster kept.
func asleep(kept *cluster.Kept, change func(c *model.Cluster, s *ovn.State)) *model.Cluster {
	return changedTo(func(c *model.Cluster, s *ovn.State) {
		moveOut(c, s)
		s.Outside = false
		cluster.From(c).Kept = kept

		for i := range cluster.From(c).Instances {
			cluster.From(c).Instances[i].Status = "Stopped"
		}

		change(c, s)
	})
}

// A power-on can be planned while nothing runs that would tell that the centrals are outside, and its waits find out.
func TestPowerOnFindsTheCentralsOutside(t *testing.T) {
	const (
		notRead = "OVN's central at 10.0.0.101 wasn't read: no running instance has the address 10.0.0.101, OVN's central at 10.0.0.102 wasn't read: no running instance has the address 10.0.0.102, OVN's central at 10.0.0.103 wasn't read: no running instance has the address 10.0.0.103"
		chassis = "OVN's chassis weren't read: no central that was read has a leader of its southbound database"
		noPort  = "default/apps hasn't started on node-2: its port to the uplink isn't there. Incus tries again every minute"
	)

	app := []cluster.StoppedApp{{Project: "default", Name: "app"}}
	apps := &cluster.Kept{Stopped: app, ByPowerOff: true}
	withCentral := &cluster.Kept{Stopped: app, Infrastructure: []cluster.KeptInstance{{Project: "default", Name: "ovn-central-1"}}, ByPowerOff: true}
	asIs := func(*model.Cluster, *ovn.State) {}

	for _, tc := range []struct {
		name              string
		live              *model.Cluster
		complete, chassis string // what the two waits fail with, "" when they are met
	}{
		{"nothing runs after a power-off that left no infrastructure", asleep(apps, asIs), "", ""},
		{"nothing runs after one that did", asleep(withCentral, asIs), notRead, chassis},
		{"nothing runs and a power-on left the list", asleep(&cluster.Kept{Stopped: app}, asIs), notRead, chassis},
		{"nothing runs and no list is kept", asleep(nil, asIs), notRead, chassis},
		{"the model says so, after a power-off that left infrastructure", asleep(withCentral, moveOut), "", ""},
		{"the model says so, with no list kept", asleep(nil, moveOut), "", ""},
		{"a central's instance is known", asleep(apps, func(_ *model.Cluster, s *ovn.State) {
			s.Centrals[0].Project, s.Centrals[0].Instance = "default", "ovn-central-1"
		}), strings.Replace(notRead, "OVN's central at 10.0.0.101", "default/ovn-central-1", 1), chassis},
		{"the key doesn't parse any more", asleep(apps, func(_ *model.Cluster, s *ovn.State) {
			*s = ovn.State{Connection: "x", Unread: badKey, ChassisUnread: badKey}
		}), badKey, badKey},
		{"the key was unset since", asleep(apps, func(_ *model.Cluster, s *ovn.State) { *s = ovn.State{} }), unset, unset},
	} {
		for _, began := range [][]string{nil, {"start the apps of priority 0"}} {
			t.Run(fmt.Sprintf("%s, begun %q", tc.name, began), func(t *testing.T) {
				p := planOf(t, asleep(apps, asIs), cluster.PowerOn.With(cluster.PowerOnArgs{AllStopped: true}), began)
				requireNames(t, "waits", entryNames(p)[3:6], []string{completeName, chassisWait, startedWait})

				for wait, want := range map[string]string{completeName: tc.complete, chassisWait: tc.chassis} {
					got := ""

					err := waitOf(t, p, wait).Check(tc.live)
					if err != nil {
						got = err.Error()
					}

					if got != want {
						t.Errorf("the wait %s says\n%q\nwant\n%q", wait, got, want)
					}
				}
			})
		}
	}

	// The networks hold the apps back all the same.
	p := planOf(t, asleep(apps, asIs), cluster.PowerOn.With(cluster.PowerOnArgs{}), nil)

	err := waitOf(t, p, startedWait).Check(asleep(apps, func(_ *model.Cluster, s *ovn.State) {
		setOn(s, "node-2", ovn.NetworkOn{Status: "Created", PortMissing: true})
	}))
	if err == nil || err.Error() != noPort {
		t.Errorf("the wait %s returned %v, want %q", startedWait, err, noPort)
	}

	listless := asleep(apps, func(c *model.Cluster, _ *ovn.State) { c.Server, c.Members, c.MembersUnread = nil, nil, "no quorum" })
	for _, name := range []string{completeName, chassisWait} {
		err := waitOf(t, p, name).Check(listless)
		if !errors.Is(err, model.ErrMembersUnread) {
			t.Errorf("without the members the wait %s returned %v, want ErrMembersUnread", name, err)
		}
	}
}

func TestPowerOnWaitsSayHowToGoOn(t *testing.T) {
	const (
		none = "No app was started. "
		up   = "OVN has to be up first. See to what the report names and resume the operation. incus start starts an app that can't wait"
	)

	for _, tc := range []struct {
		began []string // by an earlier run
		want  string
	}{
		{nil, none + up},
		{[]string{"mine infrastructure running"}, none + up},
		{[]string{"mine infrastructure running", "start the apps of priority 0"}, up},
	} {
		for _, change := range []func(*model.Cluster, *ovn.State){func(*model.Cluster, *ovn.State) {}, moveOut} {
			p := planOf(t, afterPowerOff(change), cluster.PowerOn.With(cluster.PowerOnArgs{}), tc.began, hooked.Module{Label: "mine"})

			for _, e := range p.Entries()[3:] {
				if e.Wait == nil {
					break
				}

				got := e.Wait.OnFailure(errors.New("boom"))
				if got != tc.want {
					t.Errorf("after a run that began %q the failure of the wait %s says\n%q\nwant\n%q", tc.began, e.Wait.Name, got, tc.want)
				}
			}
		}
	}
}
