package linstor_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/runtime"
)

// The gates and the waits of the module's part in a power-off, by their names in the plan.
const (
	controllerGate     = "LINSTOR's controller is known"
	infrastructureGate = "no infrastructure has a volume on LINSTOR"
	syncName           = "LINSTOR is in sync"
	satelliteGate      = "every member starts the controller's satellite"
	useGate            = "whether each replica is in use is known"
	sizeGate           = "the size of every exact volume was read"
	grownGate          = "no volume grew since this was planned"
	clearApp           = "clear the exact size of containers/incus-volume-app"
	idleWait           = "no replica is in use"
)

// The app's volume with its exact size as its device has it, and 8 KiB past it.
var (
	exact = linstor.VolumeDefinition{Exact: true, Devices: map[string]int64{"node-1": 10485760, "node-2": 10485760}, DevicesUnread: map[string]string{"node-3": noContainer}}
	drift = linstor.VolumeDefinition{Exact: true, Devices: map[string]int64{"node-1": 10485768, "node-2": 10485768}, DevicesUnread: map[string]string{"node-3": noContainer}}
)

// powerOffPlan is the plan of a power-off built from c, a resume's when an earlier run began the steps began.
func powerOffPlan(t *testing.T, c *model.Cluster, began ...string) *plan.Plan {
	t.Helper()

	p := plan.New([]module.Module{incusos.Module{}, cluster.Module{}, linstor.Module{}})
	p.SetResumed(len(began) > 0)
	p.SetBegan(began)
	cluster.PowerOff.With(cluster.PowerOffArgs{}).Plan(p, c)

	err := p.Validate()
	if err != nil {
		t.Fatalf("the plan: %v", err)
	}

	return p
}

// powerOffOf is the plan of a power-off built from c without the linstor module.
func powerOffOf(c *model.Cluster) *plan.Plan {
	p := plan.New([]module.Module{incusos.Module{}, cluster.Module{}})
	cluster.PowerOff.With(cluster.PowerOffArgs{}).Plan(p, c)

	return p
}

// requireNoStepOnController fails the test when a step of p names the controller's instance.
func requireNoStepOnController(t *testing.T, p *plan.Plan) {
	t.Helper()

	for _, e := range p.Entries() {
		if e.Step != nil && strings.Contains(e.Step.Say, "linstor-controller") {
			t.Fatalf("the step %s says %q, want no step on linstor-controller", e.Step.Name, e.Step.Say)
		}
	}
}

func TestPowerOffPlan(t *testing.T) {
	c := withVolume(t, drift)
	p := powerOffPlan(t, c)

	requireNames(t, "gates", checkNames(p.Gates()), append(checkNames(powerOffOf(c).Gates()), controllerGate, infrastructureGate, syncName, satelliteGate, useGate, sizeGate, grownGate))
	requireHold(t, p.Gates(), c)
	requireNames(t, "entries", entryNames(p), []string{
		clearApp,
		"note the running apps",
		"stop the apps of priority 0",
		syncName, idleWait,
		"power off node-2", "power off node-3", "power off node-1",
		"nothing answers at any member's address",
	})
	requireNames(t, "postconditions", checkNames(p.Posts()), []string{"no member answers"})
	requireNames(t, "notes", p.Notes(), []string{"the apps it stops: default/app. The infrastructure it leaves running: default/linstor-controller"})
	requireNoStepOnController(t, p)

	for gate, want := range map[string]time.Duration{controllerGate: 10 * time.Second, syncName: 10 * time.Second, useGate: 10 * time.Second} {
		if p.Within(gate) != want {
			t.Errorf("the gate %s has %s to hold, want %s", gate, p.Within(gate), want)
		}
	}

	for _, gate := range []string{infrastructureGate, satelliteGate, sizeGate, grownGate} {
		if p.Within(gate) != 0 {
			t.Errorf("the gate %s has %s to hold, want it to refuse at once", gate, p.Within(gate))
		}
	}

	for wait, want := range map[string]time.Duration{syncName: 5 * time.Minute, idleWait: 2 * time.Minute} {
		if entryOf(t, p, wait).Wait.Deadline != want {
			t.Errorf("the wait %s has %s, want %s", wait, entryOf(t, p, wait).Wait.Deadline, want)
		}
	}

	const say = "clear DrbdOptions/ExactSize on the definition of containers/incus-volume-app, whose device is 8 KiB larger, so the device keeps its size. It isn't set again, since LINSTOR takes it only before a replica is deployed. Incus drops it too when it resizes a volume"
	if entryOf(t, p, clearApp).Step.Say != say {
		t.Errorf("the step says %q, want %q", entryOf(t, p, clearApp).Step.Say, say)
	}

	// With no volume grown there is nothing to clear.
	requireNames(t, "entries with the volume at its exact size", entryNames(powerOffPlan(t, withVolume(t, exact))), entryNames(p)[1:])
}

func TestPowerOffClearsEachVolumeOnce(t *testing.T) {
	c := withVolume(t, drift)
	s := linstor.From(c)
	app := s.Volumes[0]

	// A virtual machine's volumes share a definition, and here LINSTOR's names are in another order than Incus's.
	vm := s.Resources[1]
	vm.Name, vm.IncusType, vm.IncusName = "a-vm", "virtual-machines", "incus-volume-vm"
	root := linstor.VolumeDefinition{Resource: "a-vm", SizeKiB: 1024, Exact: true, Devices: map[string]int64{"node-1": 1028}}
	config := linstor.VolumeDefinition{Resource: "a-vm", Number: 1, SizeKiB: 512, Exact: true, Devices: map[string]int64{"node-1": 524}}

	s.Resources = append(s.Resources, vm)
	s.Volumes = []linstor.VolumeDefinition{root, config, app}

	p := powerOffPlan(t, c)
	requireNames(t, "first entries", entryNames(p)[:3], []string{clearApp, "clear the exact size of virtual-machines/incus-volume-vm", "note the running apps"})

	say := entryOf(t, p, "clear the exact size of virtual-machines/incus-volume-vm").Step.Say
	if !strings.Contains(say, "whose device is 12 KiB larger") {
		t.Fatalf("the step says %q, want the larger of the two", say)
	}
}

func TestPowerOffGates(t *testing.T) {
	p := powerOffPlan(t, withVolume(t, exact))

	for _, tc := range []struct {
		gate   string
		change func(s *linstor.State)
		want   string // "" when it holds
	}{
		{controllerGate, func(s *linstor.State) { s.Controller.InstanceUnread = "no route" }, "the instance it runs in isn't known and could be stopped as an app: no route"},
		{controllerGate, func(s *linstor.State) { s.Controller.Project, s.Controller.Instance = "", "" }, ""},
		{syncName, func(s *linstor.State) { setConnection(s, "node-2", "OFFLINE") }, offline},
		{satelliteGate, func(s *linstor.State) { s.Members["node-2"] = linstor.Member{Staged: "1.34.0"} }, "node-2 has satellite 1.34.0 staged while the controller is " + linstor.From(inSync(t)).Controller.Version},
		{useGate, func(s *linstor.State) { s.Resources[0].Replicas[1].InUse = nil }, "whether 1 replica on node-2 is in use is unknown while its satellite is ONLINE"},
		{sizeGate, func(s *linstor.State) {
			s.Volumes[0].Devices, s.Volumes[0].DevicesUnread = nil, map[string]string{"node-1": noContainer}
		}, ""},
		{grownGate, func(s *linstor.State) { s.Volumes[0].Devices = drift.Devices }, "containers/incus-volume-app grew since this was planned. Start the power-off again"},
	} {
		live := withVolume(t, exact)
		tc.change(linstor.From(live))

		err := checkOf(t, p.Gates(), tc.gate)(live)
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || err.Error() != tc.want) {
			t.Errorf("the gate %s returned %v, want %q", tc.gate, err, tc.want)
		}
	}

	// Several are one finding, in the order of their names.
	live := withVolume(t, drift)
	s := linstor.From(live)
	s.Volumes = append([]linstor.VolumeDefinition{{Resource: "z-db", SizeKiB: 1024, Exact: true, Devices: map[string]int64{"node-1": 1028}}}, s.Volumes...)
	requireError(t, checkOf(t, p.Gates(), grownGate)(live), "containers/incus-volume-app and z-db grew since this was planned. Start the power-off again")
}

// The plan's steps stay those of the first model, so one that didn't know the instance would stop it with the apps.
func TestPowerOffOfAControllerFoundLater(t *testing.T) {
	const again = "it runs in default/linstor-controller, which wasn't known when this was planned and would be stopped as an app. "

	first := withVolume(t, exact)
	ctl := &linstor.From(first).Controller
	ctl.Project, ctl.Instance, ctl.InstanceUnread = "", "", "no route"

	live := withVolume(t, exact)

	err := checkOf(t, powerOffPlan(t, first).Gates(), controllerGate)(live)
	requireError(t, err, again+"Start the power-off again")
	requireWontRecover(t, err, true)

	err = checkOf(t, powerOffPlan(t, first, "note the running apps").Gates(), controllerGate)(live)
	requireError(t, err, again+"Abandon this operation and start the power-off again")

	// A module of the repository names it by itself, so no plan stops it.
	p := planOf(t, first, cluster.PowerOff.With(cluster.PowerOffArgs{}), namer{instance: "linstor-controller"})

	err = checkOf(t, p.Gates(), controllerGate)(live)
	if err != nil {
		t.Fatalf("with the instance named by another module the gate returned %v, want it to hold", err)
	}
}

// namer is a repository's module that names instance as infrastructure.
type namer struct {
	incusos.Module

	instance string
}

func (namer) Name() string { return "namer" }

func (n namer) Infrastructure(*model.Cluster) []cluster.Instance {
	return []cluster.Instance{{Project: "default", Name: n.instance}}
}

// Infrastructure keeps its volume in use when the apps have stopped, so the wait for no replica in use could never hold.
func TestPowerOffOfInfrastructureOnLINSTOR(t *testing.T) {
	const onLinstor = " is infrastructure and has a volume in the LINSTOR pool remote. Move it to a local pool first"

	// The central is added to the app on remote and the controller on data.
	on := func(pools ...string) *model.Cluster {
		c := withVolume(t, exact)
		s := cluster.From(c)
		s.Instances = append(s.Instances, cluster.Instance{Project: "default", Name: "ovn-central", Type: "container", Member: "node-2", Status: "Running", Pools: pools})

		return c
	}

	planned := on("data")
	p := planOf(t, planned, cluster.PowerOff.With(cluster.PowerOffArgs{}), namer{instance: "ovn-central"})
	requireHold(t, p.Gates(), planned)

	gate := checkOf(t, p.Gates(), infrastructureGate)
	requireError(t, gate(on("data", "remote")), "default/ovn-central"+onLinstor)

	// What the module names itself is infrastructure too.
	both := on("remote")
	cluster.From(both).Instances[1].Pools = []string{"remote"}
	requireError(t, gate(both), "default/linstor-controller"+onLinstor+", default/ovn-central"+onLinstor)

	unread := on("data")
	cluster.From(unread).PoolsUnread, cluster.From(unread).Drivers = "no route", nil
	requireError(t, gate(unread), "which pools are on LINSTOR isn't known: no route")

	// No module names it here, so it is an app and is stopped.
	err := checkOf(t, powerOffPlan(t, planned).Gates(), infrastructureGate)(on("remote"))
	if err != nil {
		t.Fatalf("with an app on LINSTOR the gate returned %v, want it to hold", err)
	}
}

func TestPowerOffNotesAControllerInNoInstance(t *testing.T) {
	const shown = "no instance of this cluster shows the address of LINSTOR's controller, "
	const stopped = ". If one runs it all the same, it is stopped as an app"

	for _, tc := range []struct {
		connection string
		unsettled  bool
		unread     string
		want       string // "" for none
	}{
		{"http://10.171.0.101:3370", false, "", shown + "10.171.0.101" + stopped},
		{"http://10.171.0.101:3370", true, "", shown + "10.171.0.101" + stopped},
		{"ctl-1.home,https://ctl-2.home:3371", false, "", shown + "ctl-1.home or ctl-2.home" + stopped},
		{"http://10.171.0.101:3370", false, "no route", ""},
	} {
		c := withVolume(t, exact)
		linstor.From(c).Controller = linstor.Controller{Connection: tc.connection, Version: "1.35.3", InstanceUnread: tc.unread, InstanceUnsettled: tc.unsettled}

		notes := slices.DeleteFunc(powerOffPlan(t, c).Notes(), func(n string) bool { return strings.HasPrefix(n, "the apps it stops") })

		var want []string
		if tc.want != "" {
			want = []string{tc.want}
		}

		requireNames(t, "notes on the controller", notes, want)
	}
}

func TestPowerOffRefusesWhatItCouldNotFinish(t *testing.T) {
	c := stateless(t, "node-2", "VERSION_MISMATCH")
	s := linstor.From(c)
	s.Controller.Instance, s.Controller.InstanceUnread = "", "several instances have the address 10.171.0.101: a/x and b/y"
	s.Volumes = []linstor.VolumeDefinition{{Resource: "app", SizeKiB: 1024, Exact: true, DevicesUnread: map[string]string{"node-2": noContainer, "node-3": noContainer}}}

	p := powerOffPlan(t, c)
	refused := map[string]string{}

	for _, gate := range p.Gates() {
		err := gate.Check(c)
		if err != nil {
			refused[gate.Name] = err.Error()
		}
	}

	want := map[string]string{
		controllerGate: "the instance it runs in isn't known and could be stopped as an app: several instances have the address 10.171.0.101: a/x and b/y",
		useGate:        rebootFirst("2 replicas"),
		sizeGate:       "the size of containers/incus-volume-app wasn't read, no container runs on node-2 or node-3. Start any container on one of them",
	}

	if !reflect.DeepEqual(refused, want) {
		t.Fatalf("the gates refuse with %q, want %q", refused, want)
	}

	// The plan was made without the size, so a later model that has it doesn't help.
	requireError(t, checkOf(t, p.Gates(), sizeGate)(withVolume(t, exact)), want[sizeGate])
}

// replaying is the module with parts as its observations, one after the other and the last of them from then on.
type replaying struct {
	linstor.Module

	parts *[]*linstor.State
}

func (r replaying) Observe(context.Context, *module.Target, *model.Cluster, json.RawMessage) (any, error) {
	part := (*r.parts)[0]
	if len(*r.parts) > 1 {
		*r.parts = (*r.parts)[1:]
	}

	return part, nil
}

// dryPowerOff is what a dry run of a power-off prints and its error, on three members whose LINSTOR is read as parts.
func dryPowerOff(t *testing.T, parts ...*linstor.State) (string, error) {
	t.Helper()

	nodes, target := threeNodes(t), newTarget(t)
	target.ID, target.Addresses = "env:test:1", map[string]string{}

	var members []api.ClusterMember

	for i, n := range nodes {
		name := fmt.Sprintf("node-%d", i+1)
		target.Addresses[name] = n.Addr()
		members = append(members, api.ClusterMember{ServerName: name, URL: n.URL(), Status: "Online"})
	}

	for _, n := range nodes {
		n.Handle("/1.0/cluster/members", members)
		n.Handle("/1.0/instances", []api.Instance{})
		n.Handle("/1.0/certificates", []api.Certificate{})
		n.Handle("/1.0/storage-pools", []api.StoragePool{})
	}

	var out bytes.Buffer

	r, err := runtime.Start(runtime.Options{StateDir: t.TempDir(), Out: &out, Target: target, Modules: []module.Module{incusos.Module{}, cluster.Module{}, replaying{parts: &parts}}})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	err = r.Operate(t.Context(), runtime.Request{Name: "cluster.poweroff", Intent: cluster.PowerOff.With(cluster.PowerOffArgs{}), DryRun: true})

	return out.String(), errors.Join(err, r.Close())
}

func TestPowerOffRidesOutASatellite(t *testing.T) {
	reconnecting := withVolume(t, exact)
	setConnection(linstor.From(reconnecting), "node-3", "OFFLINE")

	waiting := "gate " + syncName + ": waiting, node-3 is OFFLINE"

	out, err := dryPowerOff(t, linstor.From(reconnecting), linstor.From(withVolume(t, exact)))
	if err != nil || !strings.Contains(out, waiting) || !strings.Contains(out, "gate "+syncName+": ok") {
		t.Fatalf("with node-3 back ONLINE the power-off returned %v, want it to go on after %q:\n%s", err, waiting, out)
	}

	// The plan is the first model's, so it has no step for a volume that grew since.
	out, err = dryPowerOff(t, linstor.From(reconnecting), linstor.From(withVolume(t, drift)))
	requireContains(t, err, "gate "+grownGate+": containers/incus-volume-app grew since this was planned. Start the power-off again")

	if !errors.Is(err, runtime.ErrRefused) || !strings.Contains(out, waiting) {
		t.Fatalf("with a volume grown meanwhile the power-off returned %v, want a refusal after %q:\n%s", err, waiting, out)
	}
}

func TestPowerOffResume(t *testing.T) {
	p := powerOffPlan(t, withVolume(t, exact), "note the running apps")

	// The apps have stopped, so no container is left to read a size through.
	live := withVolume(t, linstor.VolumeDefinition{Exact: true, DevicesUnread: map[string]string{"node-1": noContainer, "node-2": noContainer, "node-3": noContainer}})
	requireHold(t, p.Gates(), live)
	requireNames(t, "last entries before the members", entryNames(p)[2:4], []string{syncName, idleWait})

	requireError(t, checkOf(t, p.Gates(), grownGate)(withVolume(t, drift)), "containers/incus-volume-app grew since this was planned. Abandon this operation and start the power-off again")

	// The plan clears the volume, whether an earlier run did or not.
	p = powerOffPlan(t, withVolume(t, drift), "note the running apps")
	requireHold(t, p.Gates(), withVolume(t, drift))
	entryOf(t, p, clearApp)

	c := withVolume(t, drift)
	bare := powerOffOf(c)

	p = powerOffPlan(t, c, "note the running apps", "power off node-2")
	requireNames(t, "gates once node-2's power-off began", checkNames(p.Gates()), checkNames(bare.Gates()))
	requireNames(t, "entries once node-2's power-off began", entryNames(p), []string{"note the running apps", "power off node-2", "power off node-3", "power off node-1", "nothing answers at any member's address"})
}

// The record is what the gate goes by, so no container started since gives it a size. One of v0.1.0 has no reason either.
func TestPowerOffResumeWithoutTheSizes(t *testing.T) {
	const again = ". Abandon this operation and start the power-off again"

	for want, volume := range map[string]linstor.VolumeDefinition{
		"the size of containers/incus-volume-app wasn't read":                    {Exact: true},
		"the size of containers/incus-volume-app wasn't read (node-1: no route)": {Exact: true, DevicesUnread: map[string]string{"node-1": "no route"}},
	} {
		c := withVolume(t, volume)

		requireError(t, checkOf(t, powerOffPlan(t, c, "note the running apps").Gates(), sizeGate)(withVolume(t, exact)), want+again)
		requireError(t, checkOf(t, powerOffPlan(t, c).Gates(), sizeGate)(c), want)
	}
}

func TestPowerOffWithoutAController(t *testing.T) {
	for _, section := range []string{"", "{pool: remote, drives: [linstor]}"} {
		c := changed(t, func(s *linstor.State) { *s = linstor.State{} })
		c.Topology = withSection(t, "data", section)

		p, bare := powerOffPlan(t, c), powerOffOf(c)
		requireNames(t, "gates", checkNames(p.Gates()), checkNames(bare.Gates()))
		requireNames(t, "entries", entryNames(p), entryNames(bare))
		requireNames(t, "notes", p.Notes(), bare.Notes())
	}
}

func TestPowerOffWaitsSayHowToGoOn(t *testing.T) {
	inUse := withVolume(t, exact)
	linstor.From(inUse).Resources[0].Replicas[2] = replica("node-3", "Diskless", true)

	r, err := runtime.Start(runtime.Options{StateDir: t.TempDir(), Out: &bytes.Buffer{}, Target: &module.Target{Name: "test"}})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	p := powerOffPlan(t, withVolume(t, exact))

	for _, tc := range []struct {
		wait string
		live *model.Cluster
		want string
	}{
		{syncName, memberDown(t), "4 connections to node-2 are down. The apps are stopped. LINSTOR has to be in sync before a member goes off and before an app starts again. See to what the report names and resume the operation"},
		{idleWait, inUse, "app is in use on node-3. Stop what still uses them and resume the operation. Once it is abandoned, virga cluster poweron starts the apps again"},
	} {
		w := *entryOf(t, p, tc.wait).Wait
		check := w.Check
		w.Check = func(*model.Cluster) error { return check(tc.live) }
		w.Deadline = 100 * time.Millisecond

		err = r.Wait(t.Context(), w)
		if !errors.Is(err, runtime.ErrTimeout) || !strings.HasSuffix(err.Error(), tc.want) {
			t.Errorf("Wait() = %v, want ErrTimeout that ends in %q", err, tc.want)
		}
	}

	err = r.Close()
	if err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// toClear is the clear step of the app's volume, 8 KiB past its exact size, and an action on the cluster whose controller is ctl.
func toClear(t *testing.T, ctl *controller) (*plan.Step, *plan.Action) {
	t.Helper()

	c := observed(t, ctl.URL)
	s := linstor.From(c)

	i := slices.IndexFunc(s.Volumes, func(v linstor.VolumeDefinition) bool { return v.Resource == appResource })
	s.Volumes[i].Devices = map[string]int64{"node-1": s.Volumes[i].SizeKiB + 8}

	target := newTarget(t)
	target.Earlier = c

	return entryOf(t, powerOffPlan(t, c), clearApp).Step, &plan.Action{Target: target, Say: func(string) {}}
}

func TestClearTheExactSize(t *testing.T) {
	ctl := serveController(t, recorded(t, "app"))
	step, a := toClear(t, ctl)

	requireError(t, step.Done(observed(t, ctl.URL)), "containers/incus-volume-app still has its exact size")

	err := step.Do(t.Context(), a)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}

	requireNames(t, "changes", ctl.asked(), []string{"PUT /v1/resource-definitions/" + appResource + ` {"delete_props":["DrbdOptions/ExactSize"]}`})

	live := observed(t, ctl.URL)

	err = step.Done(live)
	if err != nil {
		t.Fatalf("Done with the exact size cleared: %v", err)
	}

	// The image's stays.
	i := slices.IndexFunc(linstor.From(live).Volumes, func(v linstor.VolumeDefinition) bool { return v.Resource == imageResource })
	if !linstor.From(live).Volumes[i].Exact {
		t.Fatal("the image's volume lost its exact size too")
	}

	ctl.refusal = "Not authorized"
	requireNotDone(t, step, a, true, ctl.refusal)

	delete(a.Target.Earlier.Server.Config, connectionKey)
	requireNotDone(t, step, a, true, "storage.linstor.controller_connection is unset", "controller of version 1.35.3")
}

func TestClearTheExactSizeOfAVolumeThatIsGone(t *testing.T) {
	answers := recorded(t, "app")
	step, a := toClear(t, serveController(t, answers))

	answers["/v1/resource-definitions?with_volume_definitions=true"] = []byte("[]")

	err := step.Do(t.Context(), a)
	if err != nil {
		t.Fatalf("Do with the definition gone: %v", err)
	}

	gone := withVolume(t, exact)
	linstor.From(gone).Volumes = nil

	err = step.Done(gone)
	if err != nil {
		t.Fatalf("Done with the definition gone: %v", err)
	}

	// Lists that weren't read have no definition either.
	linstor.From(gone).Unread = "no route"
	requireError(t, step.Done(gone), "the controller's lists weren't read: no route")

	*linstor.From(gone) = linstor.State{}
	gone.Topology = withSection(t, "data", "")
	requireError(t, step.Done(gone), "storage.linstor.controller_connection is unset")

	gone.Server, gone.Members, gone.MembersUnread = nil, map[string]model.Member{}, "no quorum"

	err = step.Done(gone)
	if !errors.Is(err, model.ErrMembersUnread) {
		t.Fatalf("Done without the member list returned %v, want ErrMembersUnread", err)
	}
}

func TestPowerOnPlan(t *testing.T) {
	c := withVolume(t, exact)
	s := cluster.From(c)
	s.Instances[0].Status = "Stopped"
	s.Kept = &cluster.Kept{Stopped: []cluster.StoppedApp{{Project: "default", Name: "app", LastUsed: s.Instances[0].LastUsed}}}

	p := planOf(t, c, cluster.PowerOn.With(cluster.PowerOnArgs{}))
	requireNames(t, "entries", entryNames(p), []string{
		"every member is online and answers for its pools",
		"every member reaches the others",
		"every infrastructure instance is running",
		"every member's satellite is online", syncName,
		"start the apps of priority 0",
		"clear the list of stopped apps",
	})

	online, synced := entryOf(t, p, "every member's satellite is online").Wait, entryOf(t, p, syncName).Wait
	if online.Deadline != 5*time.Minute || synced.Deadline != 15*time.Minute {
		t.Fatalf("the waits have %s and %s, want 5 and 15 minutes", online.Deadline, synced.Deadline)
	}

	down := memberDown(t)
	requireError(t, online.Check(down), offline)
	requireError(t, synced.Check(down), offline+", 4 connections to node-2 are down")

	stopped := withVolume(t, exact)
	cluster.From(stopped).Instances[1].Status = "Stopped"
	requireError(t, entryOf(t, p, "every infrastructure instance is running").Wait.Check(stopped), "default/linstor-controller is Stopped")

	*linstor.From(c) = linstor.State{}
	requireNames(t, "entries without a connection", added(entryNames(p), entryNames(planOf(t, c, cluster.PowerOn.With(cluster.PowerOnArgs{})))), []string{"every member's satellite is online", syncName})
}

// startController is what both of a power-on's waits say while the controller isn't read.
const startController = "If LINSTOR's controller runs in an instance that is stopped, start it with incus start and resume the operation"

func TestPowerOnWaitsSayHowToGoOn(t *testing.T) {
	c := withVolume(t, exact)
	p := planOf(t, c, cluster.PowerOn.With(cluster.PowerOnArgs{}))

	silent := changed(t, func(s *linstor.State) {
		*s = linstor.State{Controller: linstor.Controller{Connection: s.Controller.Connection, Unread: "no route"}, Unread: "no route"}
	})

	for _, name := range []string{"every member's satellite is online", syncName} {
		w := entryOf(t, p, name).Wait

		for want, live := range map[string]*model.Cluster{startController: silent, "": memberDown(t)} {
			report := w.Check(live)
			if report == nil || w.OnFailure(report) != want {
				t.Errorf("after %v the failure of the wait %s says %q, want %q", report, name, w.OnFailure(report), want)
			}
		}
	}
}

// A power-off that stopped the controller as an app kept it with the apps, and no start step runs before linstor's waits.
func TestPowerOnOfAControllerKeptAsAnApp(t *testing.T) {
	const controllerPath = "/1.0/instances/linstor-controller"

	used := time.Date(2026, 12, 23, 22, 0, 0, 0, time.UTC)

	var ctlRuns, appRuns atomic.Bool

	instance := func(name string, runs *atomic.Bool) api.Instance {
		i := api.Instance{Name: name, Project: "default", Type: "container", Location: "node-1", Status: api.Stopped.String(), LastUsedAt: used}
		if runs.Load() {
			i.Status, i.LastUsedAt = api.Running.String(), used.Add(time.Hour)
		}

		return i
	}

	node, target := fake.NewNode(t), newTarget(t)
	target.ID, target.Addresses, target.Keeper = "env:test:1", map[string]string{"node-1": node.Addr()}, runtime.FileKeeper(t.TempDir())

	node.Handle("/1.0", server("node-1", nil))
	node.Handle("/1.0/cluster/members", []api.ClusterMember{{ServerName: "node-1", URL: node.URL(), Status: "Online"}})
	node.Handle("/1.0/certificates", []api.Certificate{})
	node.Handle("/1.0/storage-pools", []api.StoragePool{})
	node.HandleFunc("/1.0/instances", func(*http.Request) (int, any) {
		return http.StatusOK, []api.Instance{instance("app", &appRuns), instance("linstor-controller", &ctlRuns)}
	})
	node.HandleFunc("/1.0/instances/app", func(*http.Request) (int, any) { return http.StatusOK, instance("app", &appRuns) })
	node.HandleFunc(controllerPath, func(*http.Request) (int, any) { return http.StatusOK, instance("linstor-controller", &ctlRuns) })
	node.Operation("/1.0/instances/app/state", nil)
	node.HandleFunc("/1.0/operations/state/wait", func(*http.Request) (int, any) {
		appRuns.Store(true)

		return http.StatusOK, api.Operation{ID: "state", Status: api.Success.String(), StatusCode: api.Success}
	})

	connection := linstor.Controller{Connection: "http://10.171.0.101:3370"}
	silent, answering := connection, connection
	silent.Unread = "no route"
	answering.Version, answering.Project, answering.Instance, answering.Member = "1.35.3", "default", "linstor-controller", "node-1"

	parts := []*linstor.State{{Controller: silent, Unread: silent.Unread}}
	modules := []module.Module{incusos.Module{}, cluster.Module{}, replaying{parts: &parts}}

	c, err := module.Observe(t.Context(), target, modules)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}

	err = target.Keeper.Save(t.Context(), target.Identity(c), "cluster", []byte(`{"stopped":[{"project":"default","name":"app","last_used":"2026-12-23T22:00:00Z"},{"project":"default","name":"linstor-controller","last_used":"2026-12-23T22:00:00Z","autostart_priority":"100"}]}`))
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	state := t.TempDir()

	powerOn := func(resume string) (string, string, error) {
		var out bytes.Buffer

		r, err := runtime.Start(runtime.Options{StateDir: state, Out: &out, Target: target, Modules: modules})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}

		err = r.Operate(t.Context(), runtime.Request{Name: "cluster.poweron", Resume: resume, Intent: cluster.PowerOn.With(cluster.PowerOnArgs{}), Yes: true})

		return r.ID, out.String(), errors.Join(err, r.Close())
	}

	// Enough for a whole observation.
	linstor.SetSatellitesDeadline(t, 3*time.Second)

	id, out, err := powerOn("")
	requireContains(t, err, "wait every member's satellite is online: ", "the controller's lists weren't read: no route. "+startController+". Operation "+id+" is unfinished")

	if !errors.Is(err, runtime.ErrTimeout) || appRuns.Load() {
		t.Fatalf("Operate() = %v with app started: %t, want ErrTimeout before any start:\n%s", err, appRuns.Load(), out)
	}

	// As after incus start linstor-controller.
	ctlRuns.Store(true)

	parts[0] = &linstor.State{Controller: answering, Satellites: map[string]linstor.Satellite{"node-1": {Connection: "ONLINE"}}}

	linstor.SetSatellitesDeadline(t, time.Minute)

	_, out, err = powerOn(id)
	if err != nil || !appRuns.Load() || !strings.Contains(out, "operation "+id+": done") {
		t.Fatalf("the resume = %v with app started: %t, want it done:\n%s", err, appRuns.Load(), out)
	}

	if slices.ContainsFunc(node.Requests(), func(r string) bool { return strings.HasPrefix(r, "PUT "+controllerPath) }) {
		t.Fatalf("the resume started linstor-controller, which runs: %q", node.Requests())
	}

	docs, err := target.Keeper.Load(t.Context(), target.Identity(c))
	if err != nil || len(docs["cluster"]) != 0 {
		t.Fatalf("after the resume Load() = %s, %v, want no list kept", docs["cluster"], err)
	}
}
