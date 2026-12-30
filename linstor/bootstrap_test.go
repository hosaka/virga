package linstor_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/topology"
)

// linstorID is the id IncusOS reports for a virtual node's drive linstor.
var linstorID = incusos.DriveID(true, topology.Drive{Name: "linstor"})

// installed is the model a system test recorded of the reference topology's three installed nodes, each with a drive linstor and satellite 1.35.3 staged besides, and section as the topology's linstor section, nil for none.
func installed(t *testing.T, section any) *model.Cluster {
	t.Helper()

	c, err := model.Load("../test/models/three-installed.json", module.Codec([]module.Module{incusos.Module{}, cluster.Module{}}))
	if err != nil {
		t.Fatal(err)
	}

	s := &linstor.State{Nodes: map[string]linstor.Node{}, Satellites: map[string]linstor.Satellite{}}

	for i, n := range c.Topology.Nodes {
		c.Topology.Nodes[i].Drives = append(n.Drives, topology.Drive{Name: "linstor"})
		s.Nodes[n.Name] = linstor.Node{Staged: "1.35.3", Addresses: []string{strings.TrimSuffix(c.Nodes[n.Name].Address, ":8443")}}

		node := incusos.From(c).Nodes[n.Name]
		node.Drives = append(node.Drives, incusos.Drive{ID: linstorID})
		incusos.From(c).Nodes[n.Name] = node
	}

	if section != nil {
		c.Topology.Modules["linstor"] = section
	}

	c.SetPart("linstor", s)

	return c
}

// remote is the linstor section of a pool remote on every node's drive linstor.
var remote = linstor.Settings{Pool: "remote", Drives: []string{"linstor"}}

// withoutStorage is remote with nodes diskless.
func withoutStorage(nodes ...string) linstor.Settings {
	s := remote
	s.Diskless = nodes

	return s
}

// founded is c with node-1 the one member of its cluster, whose Incus uses the controller ctl.
func founded(c *model.Cluster, ctl linstor.Controller) *model.Cluster {
	c.Server = &model.Server{Config: map[string]string{connectionKey: ctl.Connection}}
	c.Members = map[string]model.Member{"node-1": {Status: model.Online}}
	linstor.From(c).Controller = ctl

	return c
}

// bootstrapPlan is the plan of a bootstrap with a, built from c, with others after Virga's modules.
func bootstrapPlan(t *testing.T, c *model.Cluster, a cluster.BootstrapArgs, others ...module.Module) *plan.Plan {
	t.Helper()

	return planOf(t, c, cluster.Bootstrap.With(a), others...)
}

// planOf is the plan of intent, built from c by Virga's modules and others.
func planOf(t *testing.T, c *model.Cluster, intent op.Intent, others ...module.Module) *plan.Plan {
	t.Helper()

	p := plan.New(append([]module.Module{incusos.Module{}, cluster.Module{}, linstor.Module{}}, others...))
	intent.Plan(p, c)

	err := p.Validate()
	if err != nil {
		t.Fatalf("the plan: %v", err)
	}

	return p
}

func entryNames(p *plan.Plan) []string {
	var names []string
	for _, e := range p.Entries() {
		names = append(names, e.Name())
	}

	return names
}

func checkNames(checks []model.NamedCheck) []string {
	var names []string
	for _, c := range checks {
		names = append(names, c.Name)
	}

	return names
}

// added are the names of with that without lacks, in their order.
func added(with, without []string) []string {
	return slices.DeleteFunc(slices.Clone(with), func(name string) bool { return slices.Contains(without, name) })
}

// noModule is the gate that refuses a cluster on LINSTOR for want of this module.
const noModule = "no node runs incus-linstor"

// without are names but for name.
func without(names []string, name string) []string {
	return added(names, []string{name})
}

// requireNames fails the test unless the names of what is are want.
func requireNames(t *testing.T, what string, got, want []string) {
	t.Helper()

	if !slices.Equal(got, want) {
		t.Fatalf("the %s are\n%q\nwant\n%q", what, got, want)
	}
}

// entryOf is p's entry name.
func entryOf(t *testing.T, p *plan.Plan, name string) plan.Entry {
	t.Helper()

	i := slices.Index(entryNames(p), name)
	if i < 0 {
		t.Fatalf("the plan has no entry %s, it has %q", name, entryNames(p))
	}

	return p.Entries()[i]
}

// checkOf is the check of checks named name.
func checkOf(t *testing.T, checks []model.NamedCheck, name string) model.Check {
	t.Helper()

	i := slices.Index(checkNames(checks), name)
	if i < 0 {
		t.Fatalf("the plan has no %s, it has %q", name, checkNames(checks))
	}

	return checks[i].Check
}

// requireContains fails the test unless err's text has every one of parts.
func requireContains(t *testing.T, err error, parts ...string) {
	t.Helper()

	for _, part := range parts {
		if err == nil || !strings.Contains(err.Error(), part) {
			t.Fatalf("the error is %v, want one with %q", err, part)
		}
	}
}

func TestBootstrapPlan(t *testing.T) {
	for _, tc := range []struct {
		section linstor.Settings
		founder string // --founder
		joiners []string
		gates   []string
		entries []string
	}{
		{remote, "", []string{"node-2", "node-3"}, []string{"the linstor section", "every node runs incus-linstor", "one satellite version", "LINSTOR lists no old storage pool on node-1", "drive node-1:linstor"}, []string{
			"create pool linstor on node-1",
			"create volume linstor/linstor on node-1",
			"enable node-1's satellite",
			"pin node-1's incus-linstor",
			"the controller answers",
			"register node-1 in LINSTOR",
			"node-1's satellite is online",
			"create LINSTOR's storage pool on node-1",
			"create the Incus pool remote",
		}},
		{withoutStorage("node-2"), "node-2", []string{"node-1", "node-3"}, []string{"the linstor section", "every node runs incus-linstor", "one satellite version", "LINSTOR lists no old storage pool on node-2"}, []string{
			"enable node-2's satellite",
			"pin node-2's incus-linstor",
			"the controller answers",
			"register node-2 in LINSTOR",
			"node-2's satellite is online",
			"create the Incus pool remote",
		}},
	} {
		args := cluster.BootstrapArgs{Founder: tc.founder}
		bare := bootstrapPlan(t, installed(t, nil), args)
		p := bootstrapPlan(t, installed(t, tc.section), args)

		gates := append(checkNames(bare.Gates()), tc.gates...)

		// The cluster module's pool is the last of its own entries before the first join's.
		entries := insertAfter(entryNames(bare), "create pool data", tc.entries...)

		for _, node := range tc.joiners {
			gates = append(gates, joinGates(node)...)
			entries = insertAfter(entries, fmt.Sprintf("clear %s's certificate", node), joinEntries(node)...)
		}

		requireNames(t, "gates", checkNames(p.Gates()), gates)
		requireNames(t, "entries", entryNames(p), entries)
		requireNames(t, "postconditions", added(checkNames(p.Posts()), checkNames(bare.Posts())), []string{"every member's satellite is online"})
	}
}

func TestWipesADriveOfTheNode(t *testing.T) {
	founding := bootstrapPlan(t, installed(t, remote), cluster.BootstrapArgs{Wipe: []string{"node-1:linstor", "node-2:linstor"}})
	joining := planOf(t, founded(installed(t, remote), atVersion("1.35.3")), cluster.Join.With(cluster.JoinArgs{Node: "node-3", Wipe: []string{"node-3:linstor"}}))

	for _, tc := range []struct {
		p     *plan.Plan
		nodes []string
	}{{founding, []string{"node-1", "node-2"}}, {joining, []string{"node-3"}}} {
		names := entryNames(tc.p)

		var wipes, want []string

		for i, name := range names {
			if strings.HasPrefix(name, "wipe ") {
				wipes = append(wipes, name, names[i+1])
			}
		}

		for _, node := range tc.nodes {
			want = append(want, "wipe "+node+":linstor", "create pool linstor on "+node)
		}

		requireNames(t, "wipes, each with the entry after it,", wipes, want)
	}
}

func TestWipeOfADriveLINSTORIsNotOn(t *testing.T) {
	for _, tc := range []struct {
		section linstor.Settings
		wipe    string
		want    string
	}{
		{remote, "node-3:spare", "--wipe node-3:spare names drive spare, which no pool of topology %s has on node-3"},
		{withoutStorage("node-3"), "node-3:linstor", "--wipe node-3:linstor names drive linstor, which no pool of topology %s has on node-3"},
		{withoutStorage("node-9"), "node-3:linstor", "topology %s: the section of module linstor: diskless names node-9, which is no node"},
		{linstor.Settings{Pool: "remote", Drives: []string{"data"}}, "node-3:data", "topology %s: the section of module linstor: drive data is in pool data of module cluster"},
	} {
		c := founded(installed(t, tc.section), atVersion("1.35.3"))
		wipe := []string{tc.wipe}

		for _, intent := range []op.Intent{cluster.Join.With(cluster.JoinArgs{Node: "node-3", Wipe: wipe}), cluster.Bootstrap.With(cluster.BootstrapArgs{Wipe: wipe})} {
			p := planOf(t, c, intent)

			requireNames(t, "gates", checkNames(p.Gates()), []string{"topology"})
			requireNames(t, "entries", entryNames(p), nil)
			requireError(t, p.Gates()[0].Check(c), fmt.Sprintf(tc.want, c.Topology.Name))
		}
	}
}

func TestBootstrapWithoutTheSection(t *testing.T) {
	p := plan.New(nil)
	linstor.Module{}.ClusterFormed(p, installed(t, nil), cluster.BootstrapArgs{})

	if len(p.Gates())+len(p.Entries())+len(p.Posts())+len(p.Notes()) != 0 {
		t.Fatalf("the plan has the gates %q, the entries %q and the postconditions %q, want nothing", checkNames(p.Gates()), entryNames(p), checkNames(p.Posts()))
	}
}

// getsApplication is what follows a gate's report of a node with no satellite staged.
const getsApplication = ". A node without the application incus-linstor gets it with POST /1.0/applications on its IncusOS API, or from an image virga incusos media builds for this topology"

func TestBootstrapGates(t *testing.T) {
	for _, tc := range []struct {
		gate   string
		change func(s *linstor.State)
		want   string
	}{
		{"every node runs incus-linstor", func(s *linstor.State) { s.Nodes["node-2"] = linstor.Node{} }, "node-2 has no satellite staged" + getsApplication},
		{"every node runs incus-linstor", func(s *linstor.State) { s.Nodes["node-3"] = linstor.Node{Unread: "no route"} }, "node-3's satellite wasn't read: no route"},
		{"every node runs incus-linstor", func(s *linstor.State) { delete(s.Nodes, "node-3") }, "node-3 isn't in the model"},
		{"every node runs incus-linstor", func(s *linstor.State) {
			s.Nodes["node-2"], s.Nodes["node-3"] = linstor.Node{}, linstor.Node{Unread: "no route"}
		}, "node-2 has no satellite staged, node-3's satellite wasn't read: no route" + getsApplication},
		{"one satellite version", func(s *linstor.State) { s.Nodes["node-2"] = linstor.Node{Staged: "1.36.0"} }, "the nodes have different satellites staged: node-1 1.35.3, node-2 1.36.0, node-3 1.35.3"},
		{"one satellite version", func(s *linstor.State) { s.Nodes["node-2"] = linstor.Node{Unread: "no route"} }, "node-2's satellite wasn't read: no route"},
	} {
		c := installed(t, remote)
		tc.change(linstor.From(c))

		p := bootstrapPlan(t, c, cluster.BootstrapArgs{})
		requireError(t, checkOf(t, p.Gates(), tc.gate)(c), tc.want)
	}

	bare := bootstrapPlan(t, installed(t, nil), cluster.BootstrapArgs{})

	wrong := installed(t, withoutStorage("node-9"))
	p := bootstrapPlan(t, wrong, cluster.BootstrapArgs{})
	requireNames(t, "gates of a wrong section", added(checkNames(p.Gates()), checkNames(bare.Gates())), []string{"the linstor section", "the linstor section, for node-2", "the linstor section, for node-3"})
	requireNames(t, "entries of a wrong section", entryNames(p), entryNames(bare))
	requireNames(t, "postconditions of a wrong section", checkNames(p.Posts()), checkNames(bare.Posts()))
	requireContains(t, checkOf(t, p.Gates(), "the linstor section")(wrong), "module linstor", "node-9")
}

func TestBootstrapGatesHoldBeforeAController(t *testing.T) {
	c := installed(t, remote)

	for _, live := range []*model.Cluster{c, founded(installed(t, remote), linstor.Controller{})} {
		// The cluster's own part knows a formed cluster's founder as clustered.
		if live.Server != nil {
			cluster.From(live).Nodes["node-1"] = cluster.Node{Answers: true, Clustered: true}
		}

		requireHold(t, bootstrapPlan(t, c, cluster.BootstrapArgs{}).Gates(), live)
	}
}

func TestBootstrapGateOnAStoragePoolLINSTORStillLists(t *testing.T) {
	c := withoutPools(bootstrapped(t), "node-1", "linstor")
	gates := bootstrapPlan(t, c, cluster.BootstrapArgs{Wipe: []string{"node-1:linstor"}}).Gates()

	var refusals []string

	for _, gate := range gates {
		err := gate.Check(c)
		if err != nil {
			refusals = append(refusals, gate.Name+": "+err.Error())
		}
	}

	requireNames(t, "refusals", refusals, []string{"LINSTOR lists no old storage pool on node-1: " + stillLists("node-1") + offersWipe("node-1")})

	// As before a first bootstrap has brought the controller.
	linstor.From(c).Controller = linstor.Controller{}
	requireHold(t, gates, c)

	// As a bootstrap resumed after it created the pool finds the controller's lists unread. Only what the pool places on isn't known then.
	resumed := bootstrapped(t)
	linstor.From(resumed).Unread = "no route"

	requireHold(t, slices.DeleteFunc(slices.Clone(gates), func(g model.NamedCheck) bool { return strings.HasPrefix(g.Name, "the pool remote can place on ") }), resumed)
}

func TestVersion(t *testing.T) {
	got, err := linstor.StagedVersion(installed(t, remote))
	if err != nil || got != "1.35.3" {
		t.Fatalf("Version() = %q, %v, want 1.35.3", got, err)
	}

	// Once there are members, a node of the topology that is none yet has no say.
	c := founded(installed(t, remote), linstor.Controller{})
	linstor.From(c).Nodes["node-2"] = linstor.Node{Unread: "no route"}

	got, err = linstor.StagedVersion(c)
	if err != nil || got != "1.35.3" {
		t.Fatalf("Version() with node-2 no member = %q, %v, want 1.35.3", got, err)
	}

	requireError(t, checkOf(t, bootstrapPlan(t, c, cluster.BootstrapArgs{}).Gates(), "one satellite version")(c), "node-2's satellite wasn't read: no route")
}

// host is a repository's module that brings the controller.
type host struct{ incusos.Module }

func (host) Name() string { return "host" }

func (host) Controller(p *plan.Plan, _ *model.Cluster, _ cluster.BootstrapArgs) {
	p.Wait(plan.Wait{Name: "the repository's controller", Check: linstor.ControllerAnswers, Deadline: 1})
}

func TestBootstrapCallsTheControllerHook(t *testing.T) {
	names := entryNames(bootstrapPlan(t, installed(t, remote), cluster.BootstrapArgs{}, host{}))
	i := slices.Index(names, "pin node-1's incus-linstor")

	requireNames(t, "entries after the satellite's", names[i+1:i+3], []string{"the repository's controller", "the controller answers"})
}

func TestBootstrapWithNoHook(t *testing.T) {
	p := bootstrapPlan(t, installed(t, remote), cluster.BootstrapArgs{})

	err := entryOf(t, p, "the controller answers").Wait.Check(founded(installed(t, remote), linstor.Controller{}))
	requireContains(t, err, "storage.linstor.controller_connection is unset", "1.35.3", "incus config set", "resume")
	requireWontRecover(t, err, false)
}

func TestControllerAtAnotherVersionFailsAtOnce(t *testing.T) {
	p := bootstrapPlan(t, installed(t, remote), cluster.BootstrapArgs{})
	check := entryOf(t, p, "the controller answers").Wait.Check

	err := check(founded(installed(t, remote), linstor.Controller{Connection: "x", Version: "1.36.0"}))
	requireError(t, err, "node-1 has satellite 1.35.3 staged while the controller is 1.36.0")
	requireWontRecover(t, err, true)

	err = check(founded(installed(t, remote), linstor.Controller{Connection: "x", Version: "1.35.3"}))
	if err != nil {
		t.Fatalf("a controller at the satellites' version: %v", err)
	}
}

func TestTakesPartThrough(t *testing.T) {
	for _, tc := range []struct {
		d    op.Definition
		m    module.Module
		want []string
	}{
		{cluster.Bootstrap, host{}, []string{"linstor", "host"}},
		{cluster.Join, host{}, []string{"linstor"}},
		{incusos.Update, host{}, []string{"cluster", "linstor"}},
		{incusos.Update, upgrader{}, []string{"cluster", "linstor", "host"}},
		{incusos.Reboot, upgrader{}, []string{"cluster", "linstor"}},
	} {
		var names []string
		for _, m := range op.TakingPart([]module.Module{incusos.Module{}, cluster.Module{}, linstor.Module{}, tc.m}, tc.d) {
			names = append(names, m.Name())
		}

		requireNames(t, "modules in "+tc.d.Name(), names, tc.want)
	}

	if (linstor.Module{}).TakesPartThrough(cluster.Join, host{}) || (linstor.Module{}).TakesPartThrough(cluster.Bootstrap, incusos.Module{}) {
		t.Fatal("a ControllerHost takes part in a join, or another module in a bootstrap, want neither")
	}
}

func TestBootstrapIsDoneOnTheRecordedModel(t *testing.T) {
	p := bootstrapPlan(t, installed(t, remote), cluster.BootstrapArgs{})
	c := pinned(bootstrapped(t))

	for _, e := range p.Entries() {
		var err error

		switch {
		case e.Wait != nil && e.Wait.Probe != nil: // asks the nodes, which a recorded model has none of
		case e.Wait != nil:
			err = e.Wait.Check(c)
		case e.Step.Done != nil:
			err = e.Step.Done(c)
		}

		if err != nil {
			t.Errorf("%s %s: %v, want it done", e.Kind(), e.Name(), err)
		}
	}

	for _, post := range p.Posts() {
		err := post.Check(c)
		if err != nil {
			t.Errorf("the postcondition %s: %v, want it to hold", post.Name, err)
		}
	}
}

func TestEverySatelliteOnline(t *testing.T) {
	check := checkOf(t, bootstrapPlan(t, installed(t, remote), cluster.BootstrapArgs{}).Posts(), "every member's satellite is online")

	c := inSync(t)

	err := check(c)
	if err != nil {
		t.Fatalf("the postcondition with every satellite ONLINE: %v", err)
	}

	setConnection(linstor.From(c), "node-2", "OFFLINE")
	delete(linstor.From(c).Satellites, "node-3")

	err = check(c)
	requireError(t, err, offline+", LINSTOR doesn't list node-3. Run virga linstor setup")
	requireWontRecover(t, err, true)
}

// toDo is the step name of a bootstrap's plan on c, with an action whose newest model has c's cluster use the controller at connection, "" for none.
func toDo(t *testing.T, c *model.Cluster, name, connection string) (*plan.Step, *plan.Action) {
	t.Helper()

	target := newTarget(t)
	target.Earlier = founded(installed(t, remote), linstor.Controller{Connection: connection})

	return entryOf(t, bootstrapPlan(t, c, cluster.BootstrapArgs{}), name).Step, &plan.Action{Target: target, Say: func(string) {}}
}

// requireNotDone fails the test unless Do of step returns an error that is final as want, with every one of parts.
func requireNotDone(t *testing.T, step *plan.Step, a *plan.Action, want bool, parts ...string) {
	t.Helper()

	err := step.Do(t.Context(), a)
	requireContains(t, err, parts...)

	if plan.IsFinal(err) != want {
		t.Fatalf("%v is final: %t, want %t", err, !want, want)
	}
}

func TestEnableTheSatellite(t *testing.T) {
	node := threeNodes(t)[0]
	service := map[string]any{"enabled": false, "listen_address": "10.171.0.11:3366", "of_a_newer_release": 1.0}

	node.HandleFunc("/os/1.0/services/linstor", func(r *http.Request) (int, any) {
		if r.Method == http.MethodPut {
			var put map[string]map[string]any

			err := json.NewDecoder(r.Body).Decode(&put)
			if err != nil {
				return http.StatusInternalServerError, err.Error()
			}

			service = put["config"]
		}

		return http.StatusOK, map[string]any{"state": map[string]any{}, "config": service}
	})

	c := installed(t, remote)
	c.Nodes["node-1"] = model.Node{Address: node.Addr()}
	step, a := toDo(t, c, "enable node-1's satellite", "")

	// A satellite that runs is left alone, since a second PUT would take its DRBD devices down.
	for range 2 {
		err := step.Do(t.Context(), a)
		if err != nil {
			t.Fatalf("Do: %v", err)
		}
	}

	want := map[string]any{"enabled": true, "listen_address": "10.171.0.11:3366", "of_a_newer_release": 1.0}
	if !reflect.DeepEqual(service, want) || len(node.Bodies("/os/1.0/services/linstor")) != 1 {
		t.Fatalf("the service is %v after %v, want %v after one PUT", service, node.Requests(), want)
	}

	for want, m := range map[string]linstor.Node{"switched off": {Staged: "1.35.3"}, "no route": {Unread: "no route"}} {
		linstor.From(c).Nodes["node-1"] = m
		requireContains(t, step.Done(c), "node-1", want)
	}

	linstor.From(c).Nodes["node-1"] = linstor.Node{Enabled: true}

	err := step.Done(c)
	if err != nil {
		t.Fatalf("Done with the service switched on: %v", err)
	}

	node.HandleFunc("/os/1.0/services/linstor", func(*http.Request) (int, any) { return http.StatusInternalServerError, "boom" })
	requireNotDone(t, step, a, true, "boom")

	a.Target.ClientKey = "no key"
	requireNotDone(t, step, a, true, "TLS configuration")
}

// pinned is c with the satellite of every node pinned.
func pinned(c *model.Cluster) *model.Cluster {
	for name, m := range linstor.From(c).Nodes {
		m.Pinned = true
		linstor.From(c).Nodes[name] = m
	}

	return c
}

func TestPinStep(t *testing.T) {
	const path = "/os/1.0/applications/incus-linstor"

	node := threeNodes(t)[0]
	config := map[string]any{"pin_current_versions": false, "of_a_newer_release": 1.0}

	node.HandleFunc(path, func(r *http.Request) (int, any) {
		if r.Method == http.MethodPut {
			var put map[string]map[string]any

			err := json.NewDecoder(r.Body).Decode(&put)
			if err != nil {
				return http.StatusInternalServerError, err.Error()
			}

			config = put["config"]
		}

		return http.StatusOK, map[string]any{"state": map[string]any{"version": "202612151427"}, "config": config}
	})

	c := installed(t, remote)
	c.Nodes["node-1"] = model.Node{Address: node.Addr()}
	step, a := toDo(t, c, "pin node-1's incus-linstor", "")

	// The second finds it pinned.
	for range 2 {
		err := step.Do(t.Context(), a)
		if err != nil {
			t.Fatalf("Do: %v", err)
		}
	}

	puts := node.Bodies(path)
	if len(puts) != 1 || puts[0] != `{"config":{"of_a_newer_release":1,"pin_current_versions":true}}` {
		t.Fatalf("the PUTs are %q, want one with the config node-1 gave and the pin", puts)
	}

	requireError(t, step.Done(c), "node-1's incus-linstor isn't pinned")

	err := step.Done(pinned(c))
	if err != nil {
		t.Fatalf("Done with the application pinned: %v", err)
	}

	linstor.From(c).Nodes["node-1"] = linstor.Node{Unread: "no route"}
	requireError(t, step.Done(c), "node-1's satellite wasn't read: no route")
}

// withoutNode1 is what the recorded controller answers before node-1 is registered.
func withoutNode1(t *testing.T) map[string][]byte {
	t.Helper()

	answers := recorded(t, "app")

	for uri, key := range map[string]string{"/v1/nodes": "name", "/v1/view/storage-pools": "node_name"} {
		var listed []map[string]json.RawMessage

		err := json.Unmarshal(answers[uri], &listed)
		if err != nil {
			t.Fatal(err)
		}

		answers[uri], err = json.Marshal(slices.DeleteFunc(listed, func(l map[string]json.RawMessage) bool { return string(l[key]) == `"node-1"` }))
		if err != nil {
			t.Fatal(err)
		}
	}

	return answers
}

// setAddresses makes addresses those of node-1 in c, as if a host name resolved to them.
func setAddresses(c *model.Cluster, addresses ...string) *model.Cluster {
	m := linstor.From(c).Nodes["node-1"]
	m.Addresses = addresses
	linstor.From(c).Nodes["node-1"] = m

	return c
}

// observed is the model a run observes of three members with the controller at connection, but for node-1's addresses.
func observed(t *testing.T, connection string, addresses ...string) *model.Cluster {
	t.Helper()

	c := formed(t, threeNodes(t), connection)
	observe(t, newTarget(t), c)

	return setAddresses(c, addresses...)
}

func TestRegister(t *testing.T) {
	for _, addresses := range [][]string{{"10.171.0.11"}, {"10.171.0.11", "10.171.0.21"}} {
		ctl := serveController(t, withoutNode1(t))
		step, a := toDo(t, installed(t, remote), "register node-1 in LINSTOR", ctl.URL)
		setAddresses(a.Target.Earlier, addresses...)

		requireContains(t, step.Done(observed(t, ctl.URL, addresses...)), "LINSTOR has no node node-1")

		// The second finds the node there.
		for range 2 {
			err := step.Do(t.Context(), a)
			if err != nil {
				t.Fatalf("Do: %v", err)
			}
		}

		requireNames(t, "changes", ctl.asked(), []string{`POST /v1/nodes {"name":"node-1","type":"SATELLITE","net_interfaces":[{"name":"default","address":"10.171.0.11","satellite_port":3366,"satellite_encryption_type":"PLAIN"}]}`})

		err := step.Done(observed(t, ctl.URL, addresses...))
		if err != nil {
			t.Fatalf("Done with node-1 registered: %v", err)
		}
	}
}

func TestRegisterTakesANodeAtAnyOfItsAddresses(t *testing.T) {
	ctl := serveController(t, recorded(t, "app"))
	step, a := toDo(t, installed(t, remote), "register node-1 in LINSTOR", ctl.URL)
	setAddresses(a.Target.Earlier, "10.171.0.1", "10.171.0.11")

	err := step.Do(t.Context(), a)
	if err != nil || len(ctl.asked()) != 0 {
		t.Fatalf("Do with LINSTOR listing node-1 at its second address: %v, after %q, want no change", err, ctl.asked())
	}

	err = step.Done(observed(t, ctl.URL, "10.171.0.1", "10.171.0.11"))
	if err != nil {
		t.Fatalf("Done with LINSTOR listing node-1 at its second address: %v", err)
	}
}

func TestRegisterRefusesANodeAtAnotherAddress(t *testing.T) {
	fake.Names(t)

	ctl := serveController(t, recorded(t, "app"))
	nodes := threeNodes(t)

	// The name resolves to 127.0.0.1, and LINSTOR has the node from before.
	named := formed(t, nodes, ctl.URL)
	named.Nodes["node-1"] = model.Node{Address: strings.Replace(nodes[0].Addr(), "127.0.0.1", "node-1.virga.test", 1)}
	observe(t, newTarget(t), named)

	for want, live := range map[string]*model.Cluster{
		"LINSTOR lists node-1 at 10.171.0.11, not at 127.0.0.1.":                  named,
		"LINSTOR lists node-1 at 10.171.0.11, not at 10.171.0.98 or 10.171.0.99.": observed(t, ctl.URL, "10.171.0.98", "10.171.0.99"),
	} {
		step, a := toDo(t, installed(t, remote), "register node-1 in LINSTOR", ctl.URL)
		a.Target.Earlier = live

		requireContains(t, step.Done(live), want)
		requireNotDone(t, step, a, true, want, "If that is a node that is gone, remove it with linstor node lost node-1 and resume the operation")
	}

	requireNames(t, "changes", ctl.asked(), nil)
}

func TestRegisterWithoutAnAddress(t *testing.T) {
	ctl := serveController(t, recorded(t, "app"))
	step, a := toDo(t, installed(t, remote), "register node-1 in LINSTOR", ctl.URL)

	live := observed(t, ctl.URL)
	linstor.From(live).Nodes["node-1"] = linstor.Node{AddressesUnread: "no such host"}
	a.Target.Earlier = live

	requireContains(t, step.Done(live), "node-1", "no such host")
	requireNotDone(t, step, a, true, "node-1", "no such host")
}

func TestRegisterWithoutAnAnswer(t *testing.T) {
	step, a := toDo(t, installed(t, remote), "register node-1 in LINSTOR", "")
	requireNotDone(t, step, a, true, "storage.linstor.controller_connection is unset", "1.35.3", "resume")

	// Its answer may be lost, so Done decides.
	step, a = toDo(t, installed(t, remote), "register node-1 in LINSTOR", "http://"+fake.Refused(t))
	requireNotDone(t, step, a, false, "connection refused")
}

func TestCreateTheStoragePool(t *testing.T) {
	const name = "create LINSTOR's storage pool on node-1"

	answers := withoutNode1(t)
	answers["/v1/nodes"] = recorded(t, "app")["/v1/nodes"]

	ctl := serveController(t, answers)
	step, a := toDo(t, installed(t, remote), name, ctl.URL)

	requireContains(t, step.Done(observed(t, ctl.URL)), "no storage pool linstor on node-1")

	// The second finds the storage pool there.
	for range 2 {
		err := step.Do(t.Context(), a)
		if err != nil {
			t.Fatalf("Do: %v", err)
		}
	}

	requireNames(t, "changes", ctl.asked(), []string{`POST /v1/nodes/node-1/storage-pools {"storage_pool_name":"linstor","provider_kind":"ZFS_THIN","props":{"StorDriver/StorPoolName":"linstor/linstor"}}`})

	err := step.Done(observed(t, ctl.URL))
	if err != nil {
		t.Fatalf("Done with the storage pool there: %v", err)
	}

	// What a controller answers is final.
	ctl = serveController(t, answers)
	ctl.refusal = "The satellite does not support the device provider ZFS"
	answers["/v1/view/storage-pools"] = []byte("[]")
	step, a = toDo(t, installed(t, remote), name, ctl.URL)
	requireNotDone(t, step, a, true, ctl.refusal)
}

func TestStoragePoolUnderOtherNames(t *testing.T) {
	answers := withoutNode1(t)
	answers["/v1/nodes"] = recorded(t, "app")["/v1/nodes"]

	ctl := serveController(t, answers)
	c := underOtherNames(t, otherNames())
	step, a := toDo(t, c, "create LINSTOR's storage pool on node-1", ctl.URL)

	err := step.Do(t.Context(), a)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}

	requireNames(t, "changes", ctl.asked(), []string{`POST /v1/nodes/node-1/storage-pools {"storage_pool_name":"fast","provider_kind":"ZFS_THIN","props":{"StorDriver/StorPoolName":"data/linstor"}}`})

	// LINSTOR compares names without case, so a pool listed as Fast is the section's.
	answers["/v1/view/storage-pools"] = []byte(`[{"storage_pool_name":"Fast","node_name":"node-1"}]`)
	ctl = serveController(t, answers)
	step, a = toDo(t, c, "create LINSTOR's storage pool on node-1", ctl.URL)

	err = step.Do(t.Context(), a)
	if err != nil {
		t.Fatalf("Do with the storage pool there: %v", err)
	}

	requireNames(t, "changes with the storage pool there", ctl.asked(), nil)

	node := threeNodes(t)[0]
	node.HandleFunc("/1.0/storage-pools", func(*http.Request) (int, any) { return http.StatusOK, nil })
	c.Nodes["node-1"] = model.Node{Address: node.Addr()}
	step, a = toDo(t, c, "create the Incus pool remote", "")

	err = step.Do(t.Context(), a)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}

	posted := node.Bodies("/1.0/storage-pools")
	if len(posted) != 2 || !strings.Contains(posted[1], `"linstor.resource_group.storage_pool":"fast"`) {
		t.Errorf("the pools posted are %q, want the second with storage_pool fast", posted)
	}
}

func TestCreateTheIncusPool(t *testing.T) {
	config := api.ConfigMap{"linstor.resource_group.storage_pool": "linstor", "linstor.resource_group.place_count": "2"}
	define := api.StoragePoolsPost{Name: "remote", Driver: "linstor"}
	create := api.StoragePoolsPost{Name: "remote", Driver: "linstor", StoragePoolPut: api.StoragePoolPut{Config: config}}

	for _, tc := range []struct {
		status string // the pool's, "" for none
		posts  []string
		bodies []api.StoragePoolsPost
	}{
		{"", []string{"POST /1.0/storage-pools?target=node-1", "POST /1.0/storage-pools"}, []api.StoragePoolsPost{define, create}},
		{api.StoragePoolStatusPending, []string{"POST /1.0/storage-pools"}, []api.StoragePoolsPost{create}},
		{api.StoragePoolStatusCreated, nil, nil},
	} {
		node := threeNodes(t)[0]
		node.HandleFunc("/1.0/storage-pools", func(*http.Request) (int, any) { return http.StatusOK, nil })

		if tc.status != "" {
			node.Handle("/1.0/storage-pools/remote", api.StoragePool{Name: "remote", Driver: "linstor", Status: tc.status})
		}

		c := installed(t, remote)
		c.Nodes["node-1"] = model.Node{Address: node.Addr()}
		step, a := toDo(t, c, "create the Incus pool remote", "")

		err := step.Do(t.Context(), a)
		if err != nil {
			t.Fatalf("Do with the pool %q: %v", tc.status, err)
		}

		requireNames(t, "POSTs", slices.DeleteFunc(node.Requests(), func(r string) bool { return !strings.HasPrefix(r, "POST ") }), tc.posts)

		var bodies []api.StoragePoolsPost

		for _, body := range node.Bodies("/1.0/storage-pools") {
			var b api.StoragePoolsPost

			err = json.Unmarshal([]byte(body), &b)
			if err != nil {
				t.Fatalf("the body %q: %v", body, err)
			}

			bodies = append(bodies, b)
		}

		if !reflect.DeepEqual(bodies, tc.bodies) {
			t.Fatalf("with the pool %q the POSTs carry %+v, want %+v", tc.status, bodies, tc.bodies)
		}

		requireContains(t, step.Done(c), "remote", "node-1")

		cluster.From(c).Pools = map[string]map[string]cluster.Pool{"remote": {"node-1": {Status: api.StoragePoolStatusCreated}}}

		err = step.Done(c)
		if err != nil {
			t.Fatalf("Done with the pool Created on node-1: %v", err)
		}
	}
}
