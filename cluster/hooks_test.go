package cluster_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/test/hooked"
)

// requireInOrder fails the test unless names has every one of want, in that order.
func requireInOrder(t *testing.T, what string, names []string, want ...string) {
	t.Helper()

	last := -1

	for _, name := range want {
		i := slices.Index(names, name)
		if i <= last {
			t.Fatalf("the %s are %q, want %q in that order", what, names, want)
		}

		last = i
	}
}

func TestHooksRunInModuleOrder(t *testing.T) {
	log := &hooked.Log{}

	modules, err := module.Order([]module.Module{
		incusos.Module{},
		cluster.Module{},
		hooked.Module{Label: "b", After: []string{"a"}, Log: log},
		hooked.Module{Label: "a", Log: log},
	})
	if err != nil {
		t.Fatalf("Order: %v", err)
	}

	p := plan.New(modules)
	c := nodes(2)
	cluster.Bootstrap.With(cluster.BootstrapArgs{}).Plan(p, c)

	entries := entryNames(p)
	requireInOrder(t, "entries", entries, "create pool data", "a formed", "b formed", "clear what an earlier join left of node-2",
		"a before node-2", "b before node-2", "create pool data on node-2")
	requireInOrder(t, "entries", entries, "node-2 is online with its pools", "a after node-2", "b after node-2")

	for _, checks := range [][]model.NamedCheck{p.Gates(), p.Posts()} {
		names := namesOf(checks)
		for _, moment := range []string{"formed", "before node-2", "after node-2"} {
			requireInOrder(t, "gates and postconditions", names, "a "+moment, "b "+moment)
		}
	}

	requireHold(t, p.Gates(), c)

	var logged []string

	for _, name := range namesOf(p.Gates()) {
		label, moment, _ := strings.Cut(name, " ")
		if label == "a" || label == "b" {
			logged = append(logged, label+" gate "+moment)
		}
	}

	requireNames(t, "lines the gates logged", log.Lines(), logged)
}

func TestPowerHooks(t *testing.T) {
	log := &hooked.Log{}

	modules, err := module.Order([]module.Module{
		incusos.Module{},
		cluster.Module{},
		hooked.Module{Label: "b", After: []string{"a"}, Log: log},
		hooked.Module{Label: "a", Log: log},
	})
	if err != nil {
		t.Fatalf("Order: %v", err)
	}

	p := plan.New(modules)
	cluster.PowerOff.With(cluster.PowerOffArgs{}).Plan(p, poweredOn())
	requireInOrder(t, "entries", entryNames(p), "a apps running", "b apps running", "note the running apps", "stop the apps of priority 0", "a apps stopped", "b apps stopped", "power off node-1")

	// A module decides itself what it adds without a cluster and once a power-off began.
	p = plan.New(modules)
	p.SetBegan([]string{"power off node-1"})
	cluster.PowerOff.With(cluster.PowerOffArgs{}).Plan(p, nodes(3))
	requireInOrder(t, "entries without a cluster", entryNames(p), "a apps running", "b apps running", "a apps stopped", "b apps stopped")

	c := withInstances(formed(nodes(3), "node-1", "node-2", "node-3"), stoppedApp("a", ""))
	cluster.From(c).Kept = &cluster.Kept{Stopped: []cluster.StoppedApp{entry("a", t0)}}

	p = plan.New(modules)
	cluster.PowerOn.With(cluster.PowerOnArgs{}).Plan(p, c)
	requireInOrder(t, "entries", entryNames(p), "every infrastructure instance is running", "a infrastructure running", "b infrastructure running", "start the apps of priority 0")
}

func TestRemoveHooks(t *testing.T) {
	modules, err := module.Order([]module.Module{
		incusos.Module{},
		cluster.Module{},
		hooked.Module{Label: "b", After: []string{"a"}, Log: &hooked.Log{}},
		hooked.Module{Label: "a", Log: &hooked.Log{}},
	})
	if err != nil {
		t.Fatalf("Order: %v", err)
	}

	p := plan.New(modules)
	cluster.Remove.With(cluster.RemoveArgs{Member: "node-1"}).Plan(p, lost(voters(), "node-1"))
	requireInOrder(t, "entries", entryNames(p), "remove node-1", "a remove node-1", "b remove node-1")
	requireInOrder(t, "gates", namesOf(p.Gates()), "a remove node-1", "b remove node-1")
	requireInOrder(t, "postconditions", namesOf(p.Posts()), "a remove node-1", "b remove node-1")
}

func TestTakesPart(t *testing.T) {
	for _, d := range []op.Definition{cluster.Bootstrap, cluster.Join, cluster.Remove, cluster.PowerOff, cluster.PowerOn} {
		if !d.TakesPart(hooked.Module{Label: "a"}) || d.TakesPart(incusos.Module{}) {
			t.Fatalf("%s takes part: hooked %t, incusos %t, want hooked alone", d.Name(), d.TakesPart(hooked.Module{Label: "a"}), d.TakesPart(incusos.Module{}))
		}
	}

	for _, d := range []op.Definition{cluster.PowerOff, cluster.PowerOn} {
		if !d.TakesPart(namer{}) {
			t.Fatalf("%s takes no part with a module that only names infrastructure, want it to", d.Name())
		}
	}

	for _, d := range []op.Definition{cluster.Bootstrap, cluster.Join} {
		if !d.TakesPart(configurer{}) || !d.TakesPart(owner{}) || !d.TakesPart(refuser{}) {
			t.Fatalf("%s takes part: a module that only answers for a joining member's config %t, one that only names its drives %t, one that only refuses a --wipe %t, want all three", d.Name(), d.TakesPart(configurer{}), d.TakesPart(owner{}), d.TakesPart(refuser{}))
		}
	}
}

func TestAHookTellsABootstrap(t *testing.T) {
	for name, tc := range map[string]struct {
		intent op.Intent
		want   []bool
	}{
		"a bootstrap": {cluster.Bootstrap.With(cluster.BootstrapArgs{}), []bool{true, true, true, true}},
		"a join":      {cluster.Join.With(cluster.JoinArgs{Node: "node-3"}), []bool{false, false}},
	} {
		var told []bool

		// The nodes are members already, as when a bootstrap is resumed or run again.
		tc.intent.Plan(plan.New([]module.Module{incusos.Module{}, cluster.Module{}, asker{told: &told}}), formed(nodes(3), "node-1", "node-2", "node-3"))

		if !slices.Equal(told, tc.want) {
			t.Errorf("Bootstraps told the hooks of %s %t, want %t", name, told, tc.want)
		}
	}
}

// asker notes at each hook of a join what Bootstraps says of its plan.
type asker struct {
	incusos.Module

	told *[]bool
}

func (asker) Name() string { return "asker" }

func (a asker) BeforeJoin(p *plan.Plan, _ *model.Cluster, _ cluster.JoinArgs) {
	*a.told = append(*a.told, cluster.Bootstraps(p))
}

func (a asker) AfterJoin(p *plan.Plan, _ *model.Cluster, _ cluster.JoinArgs) {
	*a.told = append(*a.told, cluster.Bootstraps(p))
}

// namer only names infrastructure, as ovn names its centrals.
type namer struct{ incusos.Module }

func (namer) Infrastructure(*model.Cluster) []cluster.Instance { return nil }

// configurer only answers for a joining member's config, with its source of the pool remote and the key's description.
type configurer struct {
	incusos.Module

	description string
}

func (configurer) Name() string { return "configurer" }

func (m configurer) MemberConfig(_ *model.Cluster, a cluster.JoinArgs) []api.ClusterMemberConfigKey {
	return []api.ClusterMemberConfigKey{{Entity: "storage-pool", Name: "remote", Key: "source", Value: "remote/" + a.Node, Description: m.description}}
}

// answerer only answers for a joining member's source of the pool that has its name.
type answerer struct {
	incusos.Module

	name string
}

func (a answerer) Name() string { return a.name }

func (a answerer) MemberConfig(*model.Cluster, cluster.JoinArgs) []api.ClusterMemberConfigKey {
	return []api.ClusterMemberConfigKey{sourceKey(a.name, a.name)}
}

// owner only names its drives, spare on every node but node-2, whose it can't tell.
type owner struct{ incusos.Module }

func (owner) Name() string { return "owner" }

func (owner) OwnDrives(_ *model.Cluster, node string) ([]string, error) {
	if node == "node-2" {
		return nil, errors.New("the section of module owner is wrong")
	}

	return []string{"spare"}, nil
}

// refusedWipe is the error with which a refuser refuses --wipe node-1:linstor.
const refusedWipe = "another command erases drive linstor of node-1"

// refuser only refuses --wipe node-1:linstor.
type refuser struct{}

func (refuser) Name() string { return "refuser" }

func (refuser) Reads() []string { return nil }

func (refuser) RefuseWipe(_ *model.Cluster, node, drive string) error {
	if node == "node-1" && drive == "linstor" {
		return errors.New(refusedWipe)
	}

	return nil
}
