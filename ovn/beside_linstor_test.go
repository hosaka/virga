package ovn_test

import (
	"slices"
	"testing"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/ovn"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/tofu"
)

// withBoth is the model that just test example cluster-linstor recorded of its cluster, with node-3 as the database leader and the OVN of complete on it: the centrals run on the local pool data and the bridge infra.
func withBoth(t *testing.T) *model.Cluster {
	t.Helper()

	codec := module.Codec([]module.Module{incusos.Module{}, cluster.Module{}, linstor.Module{}, tofu.Module{}})
	codec["controller"] = tofu.Module{}.DecodePart // the example's own module, whose part is empty too

	c, err := model.Load("../test/models/linstor.json", codec)
	if err != nil {
		t.Fatal(err)
	}

	ledBy(c, "node-3")

	centrals := powered()
	c.SetPart("ovn", ovn.From(centrals))

	for _, i := range cluster.From(centrals).Instances[1:] {
		i.Pools = []string{"data"}
		cluster.From(c).Instances = append(cluster.From(c).Instances, i)
	}

	return c
}

// ledBy makes leader the database leader of c, and gives every other member the database.
func ledBy(c *model.Cluster, leader string) {
	for name, m := range c.Members {
		m.Roles = []string{"database"}
		if name == leader {
			m.Roles = []string{"database-leader", "database"}
		}

		c.Members[name] = m
	}
}

// instanceOf is c's instance name.
func instanceOf(t *testing.T, c *model.Cluster, name string) *cluster.Instance {
	t.Helper()

	instances := cluster.From(c).Instances

	at := slices.IndexFunc(instances, func(i cluster.Instance) bool { return i.Name == name })
	if at < 0 {
		t.Fatalf("the model has no instance %s, it has %+v", name, instances)
	}

	return &instances[at]
}

// inEitherOrder runs test with the plan of intent built from c by linstor before ovn, then by ovn before linstor.
func inEitherOrder(t *testing.T, c *model.Cluster, intent op.Intent, test func(t *testing.T, p *plan.Plan, first, second string)) {
	t.Helper()

	for _, modules := range [][]module.Module{{linstor.Module{}, ovn.Module{}}, {ovn.Module{}, linstor.Module{}}} {
		first, second := modules[0].Name(), modules[1].Name()

		t.Run(first+" before "+second, func(t *testing.T) {
			test(t, planBy(t, append([]module.Module{incusos.Module{}, cluster.Module{}}, modules...), c, intent, nil), first, second)
		})
	}
}

// ofModules are the names each of first and second has in names, joined in that order.
func ofModules(names map[string][]string, first, second string) []string {
	return slices.Concat(names[first], names[second])
}

func TestPowerOffWithBoth(t *testing.T) {
	const (
		onLinstor = "no infrastructure has a volume on LINSTOR"
		remote    = "default/ovn-central-2 is infrastructure and has a volume in the LINSTOR pool remote. Move it to a local pool first"
		onApps    = "default/ovn-central-2 is on the OVN network apps, which only starts once the centrals answer. Move it to a network that isn't OVN's"
		later     = "default/linstor-controller is infrastructure on the OVN network apps, which comes up after a power-on only once Incus has tried it again, up to a minute after the centrals run"
		vm        = "default/vm runs and shows no address, so it may have 10.0.0.101 or 10.0.0.102 or 10.0.0.103. Stop it, or have Incus see its address, as with the incus-agent in a virtual machine"
		stops     = "the apps it stops: default/app"
		leaves    = "the infrastructure it leaves running: default/linstor-controller, default/ovn-central-1, default/ovn-central-2, default/ovn-central-3"
	)

	gates := map[string][]string{
		"linstor": {
			"LINSTOR's controller is known", onLinstor, "LINSTOR is in sync", "every member starts the controller's satellite",
			"whether each replica is in use is known", "the size of every exact volume was read", "no volume grew since this was planned",
		},
		"ovn": {knownGate, networkGate, completeName},
	}

	change := func(change func(controller, central *cluster.Instance)) *model.Cluster {
		c := withBoth(t)
		change(instanceOf(t, c, "linstor-controller"), instanceOf(t, c, "ovn-central-2"))

		return c
	}

	c := change(func(controller, _ *cluster.Instance) { controller.Networks = []string{"apps"} })

	inEitherOrder(t, c, cluster.PowerOff.With(cluster.PowerOffArgs{}), func(t *testing.T, p *plan.Plan, first, second string) {
		requireNames(t, "gates", gateNames(p), slices.Concat(clusterGates, ofModules(gates, first, second)))
		requireRefusals(t, p, c, map[string]string{})
		requireNames(t, "entries", entryNames(p), []string{
			"note the running apps",
			"stop the apps of priority 0",
			"LINSTOR is in sync", "no replica is in use",
			"power off node-1", "power off node-2", "power off node-3",
			"nothing answers at any member's address",
		})
		requireNames(t, "notes", p.Notes(), []string{later, stops, leaves})
		requireNoStepOn(t, p, "linstor-controller")
		requireNoStepOn(t, p, "ovn-central")

		// Each module gives its own reason against the same central.
		requireRefusals(t, p, change(func(_, central *cluster.Instance) { central.Pools = []string{"remote"} }), map[string]string{onLinstor: remote})
		requireRefusals(t, p, change(func(_, central *cluster.Instance) {
			central.Pools, central.Networks = []string{"remote"}, []string{"apps"}
		}), map[string]string{onLinstor: remote, networkGate: onApps})

		stopped := withBoth(t)
		instanceOf(t, stopped, "ovn-central-2").Pools = []string{"remote"}
		down(ovn.From(stopped), 2)
		requireRefusals(t, p, stopped, map[string]string{onLinstor: remote, completeName: down3})

		// An instance that shows no address may be a central, and is no reason against linstor's gates.
		silent := withBoth(t)
		hideAll(vm)(silent, ovn.From(silent))
		requireRefusals(t, p, silent, map[string]string{
			knownGate:    "Virga can't tell which instances OVN's centrals run in: " + vm,
			networkGate:  waitsOn(knownGate),
			completeName: waitsOn(knownGate),
		})

		out := withBoth(t)
		moveOut(out, ovn.From(out))
		requireRefusals(t, p, out, map[string]string{})
	})
}

// On a resume both modules say how to go on in the same words.
func TestPowerOffResumeWithBoth(t *testing.T) {
	c := withBoth(t)
	p := planBy(t, []module.Module{incusos.Module{}, cluster.Module{}, linstor.Module{}, ovn.Module{}}, c, cluster.PowerOff.With(cluster.PowerOffArgs{}), []string{"note the running apps"})

	central := instanceOf(t, c, "ovn-central-2")
	central.Pools, central.Networks = []string{"remote"}, []string{"apps"}

	requireRefusals(t, p, c, map[string]string{
		"no infrastructure has a volume on LINSTOR": "default/ovn-central-2 is infrastructure and has a volume in the LINSTOR pool remote. Move it to a local pool first" + seeTo,
		networkGate: "default/ovn-central-2 is on the OVN network apps, which only starts once the centrals answer. Move it to a network that isn't OVN's" + seeTo,
	})
}

func TestPowerOnWithBoth(t *testing.T) {
	waits := map[string][]string{
		"linstor": {"every member's satellite is online", "LINSTOR is in sync"},
		"ovn":     {completeName, chassisWait, startedWait},
	}

	c := withBoth(t)
	app := instanceOf(t, c, "app")
	app.Status = "Stopped"
	cluster.From(c).Kept = &cluster.Kept{Stopped: []cluster.StoppedApp{{Project: "default", Name: "app", LastUsed: app.LastUsed}}, ByPowerOff: true}

	inEitherOrder(t, c, cluster.PowerOn.With(cluster.PowerOnArgs{}), func(t *testing.T, p *plan.Plan, first, second string) {
		requireNames(t, "entries", entryNames(p), onEntries(ofModules(waits, first, second)...))

		for _, name := range ofModules(waits, first, second) {
			err := waitOf(t, p, name).Check(c)
			if err != nil {
				t.Errorf("the wait %s returned %v with both up, want it to hold", name, err)
			}
		}
	})
}

func TestRebootWithBoth(t *testing.T) {
	gates := map[string][]string{
		"linstor": {"the sizes of node-1's volumes were read", "LINSTOR is in sync for node-1's reboot", "node-1 starts the controller's satellite"},
		"ovn":     {knownGate, networkGate, completeName, majorityGate("node-1")},
	}

	before := map[string][]string{
		"linstor": {"LINSTOR is in sync before node-1 reboots", "keep the size of node-1's volumes that grew", "note what runs on node-1"},
		"ovn":     {readyWait("node-1")},
	}

	after := map[string][]string{
		"linstor": {"readmit node-1", "start LINSTOR's controller on node-1", "node-1's satellite is back", "node-1 has its storage pools", "node-1 can be restored"},
		"ovn":     {leaderWait("node-1")},
	}

	last := map[string][]string{
		"linstor": {"start what stopped on node-1", "LINSTOR is in sync with node-1 back"},
		"ovn":     {backWait("node-1")},
	}

	// The controller and one of the centrals run on node-1.
	c := withBoth(t)

	inEitherOrder(t, c, reboot("node-1"), func(t *testing.T, p *plan.Plan, first, second string) {
		requireNames(t, "gates", gateNames(p), slices.Concat(
			[]string{"node-1 is a member and answers", "node-1 is online or evacuated", "every member but node-1 is online", "the instances on node-1 were read"},
			ofModules(gates, first, second),
		))
		requireRefusals(t, p, c, map[string]string{})
		requireNames(t, "entries", entryNames(p), slices.Concat(
			ofModules(before, first, second),
			[]string{
				"every member but node-1 is online",
				"evacuate node-1",
				"every member but node-1 is still up",
				"reboot node-1",
				"node-1 is ready and back in the cluster",
				"node-1 and the others reach each other",
			},
			ofModules(after, first, second),
			[]string{"restore node-1"},
			ofModules(last, first, second),
			[]string{"every member reaches the others"},
		))
	})
}

// The controller runs on node-1, so linstor's gates hold for another member that an abandoned reboot left Evacuated.
func TestRebootOfAMemberLeftEvacuatedWithBoth(t *testing.T) {
	c := withBoth(t)
	c.Members["node-2"] = model.Member{Status: model.Evacuated}
	hide(ovn.From(c), 1, "no running instance has the address 10.0.0.102")

	inEitherOrder(t, c, reboot("node-2"), func(t *testing.T, p *plan.Plan, _, _ string) {
		requireRefusals(t, p, c, map[string]string{})
		requireReport(t, p, readyWait("node-2"), c, "")
	})
}

// Each module brings up what the joining node needs of it before the node's storage, and neither needs the other's.
func TestJoinWithBoth(t *testing.T) {
	gates := map[string][]string{
		"linstor": {"the linstor section, for node-3", "node-3's satellite is the controller's version", "LINSTOR lists no old storage pool on node-3", "the pool remote can place on node-3", "drive node-3:linstor"},
		"ovn":     {"OVN has a leader", "a member has OVN's database", "OVN lists no old chassis of node-3"},
	}

	before := map[string][]string{
		"linstor": {
			"create pool linstor on node-3", "create volume linstor/linstor on node-3", "enable node-3's satellite", "pin node-3's incus-linstor",
			"register node-3 in LINSTOR", "node-3's satellite is online", "create LINSTOR's storage pool on node-3",
		},
		"ovn": {"enable node-3's OVN service"},
	}

	// node-3 is no member yet. What its join does before that is done, as when an earlier run failed at the join itself.
	c := withBoth(t)
	delete(c.Members, "node-3")
	cluster.From(c).Nodes["node-3"] = cluster.Node{Answers: true}

	inEitherOrder(t, c, join("node-3"), func(t *testing.T, p *plan.Plan, first, second string) {
		requireNames(t, "gates", gateNames(p), slices.Concat(
			[]string{"topology", "the cluster is formed", "node node-3 can join", "release of node-3", "sources of the pools", "networks of the cluster", "drive node-3:data"},
			ofModules(gates, first, second),
		))
		requireRefusals(t, p, c, map[string]string{})
		requireNames(t, "entries", entryNames(p), slices.Concat(
			[]string{"clear what an earlier join left of node-3"},
			ofModules(before, first, second),
			[]string{
				"create pool data on node-3", "create volume data/incus on node-3",
				"join node-3", "node-3 is online with its pools",
				"node-3 is a chassis", "node-3's OVN networks have started",
				"every member reaches the others",
			},
		))
	})
}
