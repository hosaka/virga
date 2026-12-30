package linstor_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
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
)

// rolled is the module's part alone in the reboots of members one after the other, planned from c, a resume's when an earlier run began the steps began.
func rolled(t *testing.T, c *model.Cluster, began []string, members ...string) *plan.Plan {
	t.Helper()

	return resumed(t, c, began, nil, members...)
}

// resumed is rolled for a resume whose earlier run carried out the steps finished to their end.
func resumed(t *testing.T, c *model.Cluster, began, finished []string, members ...string) *plan.Plan {
	t.Helper()

	p := plan.New([]module.Module{incusos.Module{}, cluster.Module{}, linstor.Module{}})
	p.SetResumed(len(began) > 0)
	p.SetBegan(began)

	ended := map[string]bool{}
	for _, step := range finished {
		ended[step] = true
	}

	p.SetFinished(ended)

	for _, member := range members {
		a := incusos.RebootArgs{Member: member}
		linstor.Module{}.BeforeReboot(p, c, a)
		linstor.Module{}.AfterReboot(p, c, a)
		linstor.Module{}.AfterRestore(p, c, a)
	}

	err := p.Validate()
	if err != nil {
		t.Fatalf("the plan: %v", err)
	}

	return p
}

// rebooting is the whole plan of virga incusos reboot member, planned from c.
func rebooting(t *testing.T, c *model.Cluster, member string) *plan.Plan {
	t.Helper()

	return planOf(t, c, incusos.Reboot.With(incusos.RebootArgs{Member: member}))
}

// partOf are the names of member's entries before its reboot, after it and after its restore.
func partOf(member string) (before, after, last []string) {
	before = []string{"LINSTOR is in sync before " + member + " reboots", "keep the size of " + member + "'s volumes that grew"}
	after = []string{member + "'s satellite is back", member + " has its storage pools", member + " can be restored"}
	last = []string{"LINSTOR is in sync with " + member + " back"}

	return before, after, last
}

// partWithTheController is partOf for the member that LINSTOR's controller runs on.
func partWithTheController(member string) (before, after, last []string) {
	before, after, last = partOf(member)

	return append(before, "note what runs on "+member),
		append([]string{"readmit " + member, "start LINSTOR's controller on " + member}, after...),
		append([]string{"start what stopped on " + member}, last...)
}

// setInstance changes the instance name in c, and fails the test when c has none of that name.
func setInstance(t *testing.T, c *model.Cluster, name string, change func(i *cluster.Instance)) {
	t.Helper()

	instances := cluster.From(c).Instances

	at := slices.IndexFunc(instances, func(i cluster.Instance) bool { return i.Name == name })
	if at < 0 {
		var names []string
		for _, i := range instances {
			names = append(names, i.Name)
		}

		t.Fatalf("the model has no instance %s, it has %q", name, names)
	}

	change(&instances[at])
}

// appOn is c with the app on member in status.
func appOn(t *testing.T, c *model.Cluster, member, status string) *model.Cluster {
	t.Helper()

	setInstance(t, c, "app", func(i *cluster.Instance) { i.Member, i.Status = member, status })

	return c
}

// evacuated is c with member Evacuated.
func evacuated(c *model.Cluster, member string) *model.Cluster {
	m := c.Members[member]
	m.Status = model.Evacuated
	c.Members[member] = m

	return c
}

// rebooted is c with member in another boot, an hour after the one that c has it in.
func rebooted(c *model.Cluster, member string) *model.Cluster {
	changeNode(c, member, func(n *incusos.Node) { n.Booted, n.BootID = n.Booted.Add(time.Hour), "another" })

	return c
}

// syncing is c with the image's replica on member behind and syncing from node-1.
func syncing(c *model.Cluster, member string) *model.Cluster {
	for i, r := range linstor.From(c).Resources[1].Replicas {
		if r.Node == member {
			linstor.From(c).Resources[1].Replicas[i].Disks = []string{"Inconsistent"}
			r.Replication["node-1"] = "SyncTarget"
		}
	}

	return c
}

// percented is c with the percentage LINSTOR gives the image's disk on node-2 while it syncs.
func percented(c *model.Cluster) *model.Cluster {
	linstor.From(c).Resources[1].Replicas[1].Disks = []string{"SyncTarget(75.23%)"}

	return c
}

// requireHolds fails the test unless check on c holds as want.
func requireHolds(t *testing.T, what string, check model.Check, c *model.Cluster, want bool) {
	t.Helper()

	err := check(c)
	if (err == nil) != want {
		t.Fatalf("%s returned %v, want it to hold: %t", what, err, want)
	}
}

func TestRebootPart(t *testing.T) {
	c := inSync(t)

	for member, part := range map[string]func(string) ([]string, []string, []string){
		"node-2": partOf,
		"node-1": partWithTheController,
	} {
		p := rebooting(t, c, member)
		before, after, last := part(member)

		requireNames(t, "entries", entryNames(p), slices.Concat(before,
			[]string{"every member but " + member + " is online", "evacuate " + member, "every member but " + member + " is still up", "reboot " + member, member + " is ready and back in the cluster", member + " and the others reach each other"},
			after, []string{"restore " + member}, last, []string{"every member reaches the others"}))

		gates := []string{"the sizes of " + member + "'s volumes were read", "LINSTOR is in sync for " + member + "'s reboot", member + " starts the controller's satellite"}
		requireNames(t, "last gates", checkNames(p.Gates())[len(p.Gates())-3:], gates)
		requireNames(t, "gates", checkNames(p.Gates()), without(checkNames(p.Gates()), noModule))

		for _, gate := range gates {
			requireHolds(t, "the gate "+gate, checkOf(t, p.Gates(), gate), c, true)
		}

		if p.Within(gates[0]) != 0 || p.Within(gates[1]) != 10*time.Second || p.Within(gates[2]) != 0 {
			t.Errorf("the gates have %s, %s and %s to hold, want 10 seconds for the second alone", p.Within(gates[0]), p.Within(gates[1]), p.Within(gates[2]))
		}

		deadlines := map[string]time.Duration{before[0]: 15 * time.Minute, member + "'s satellite is back": 5 * time.Minute, member + " has its storage pools": 5 * time.Minute, member + " can be restored": 15 * time.Minute, "LINSTOR is in sync with " + member + " back": 15 * time.Minute}
		for name, want := range deadlines {
			got := entryOf(t, p, name).Wait.Deadline
			if got != want {
				t.Errorf("the wait %s has %s, want %s", name, got, want)
			}
		}
	}
}

func TestRebootWithoutAController(t *testing.T) {
	c := changed(t, func(s *linstor.State) { *s = linstor.State{} })

	bare := plan.New([]module.Module{incusos.Module{}, cluster.Module{}})
	incusos.Reboot.With(incusos.RebootArgs{Member: "node-1"}).Plan(bare, c)

	p := rebooting(t, c, "node-1")
	requireNames(t, "gates", checkNames(p.Gates()), without(checkNames(bare.Gates()), noModule))
	requireNames(t, "entries", entryNames(p), entryNames(bare))
	requireNames(t, "notes", p.Notes(), bare.Notes())
}

func TestRebootWithAControllerElsewhere(t *testing.T) {
	for _, unread := range []string{"", "no route"} {
		c := changed(t, func(s *linstor.State) {
			s.Controller = linstor.Controller{Connection: s.Controller.Connection, Version: s.Controller.Version, InstanceUnread: unread}
		})

		before, after, last := partOf("node-1")
		requireNames(t, "entries", entryNames(rolled(t, c, nil, "node-1")), slices.Concat(before, after, last))
	}
}

func TestSizesBeforeAReboot(t *testing.T) {
	// unread is the app's volume with replicas on node-2 and node-3 alone, whose size no container there gives.
	unread := func() *model.Cluster {
		c := withVolume(t, linstor.VolumeDefinition{Exact: true, DevicesUnread: map[string]string{"node-2": noContainer, "node-3": noContainer}})
		app := &linstor.From(c).Resources[0]
		app.Replicas = app.Replicas[1:]

		return c
	}

	for member, want := range map[string]string{
		"node-1": "",
		"node-2": "the size of containers/incus-volume-app wasn't read, no container runs on node-2 or node-3. Start any container on one of them",
		"node-3": "the size of containers/incus-volume-app wasn't read, no container runs on node-2 or node-3. Start any container on one of them",
	} {
		c := unread()
		gate := checkOf(t, rolled(t, c, nil, member).Gates(), "the sizes of "+member+"'s volumes were read")

		if want == "" {
			requireHolds(t, "the gate of "+member, gate, c, true)

			continue
		}

		requireError(t, gate(c), want)

		// The plan was made without the size, so a later model that has it doesn't help.
		requireError(t, gate(withVolume(t, exact)), want)
	}

	p := rolled(t, withVolume(t, exact), []string{"evacuate node-2"}, "node-2")
	requireHolds(t, "the resume's gate", checkOf(t, p.Gates(), "the sizes of node-2's volumes were read"), unread(), true)

	before, after, last := partOf("node-2")
	requireNames(t, "entries once the evacuation began", entryNames(p), slices.Concat(before[:1], after, last))
}

// changing is a transport that notes the requests that change something, in the order they go out.
type changing struct {
	http.RoundTripper

	mu   *sync.Mutex // the test's, which several transports share
	sent *[]string   // "PUT /v1/nodes"
}

// RoundTrip notes r unless it only reads, and sends it.
func (n changing) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != http.MethodGet {
		n.mu.Lock()
		*n.sent = append(*n.sent, r.Method+" "+r.URL.Path)
		n.mu.Unlock()
	}

	return n.RoundTripper.RoundTrip(r)
}

func TestADriftedVolumeOnTheEvacuatedMember(t *testing.T) {
	ctl, nodes := serveController(t, recorded(t, "app")), threeNodes(t)
	for _, n := range nodes {
		n.Operation("/1.0/cluster/members/node-2/state", nil)
		n.Handle("/1.0/cluster/members/node-2", api.ClusterMember{ServerName: "node-2", Status: "Online"})
	}

	// ofSize is the cluster with the app's volume larger by grown, as only node-2's containers show.
	ofSize := func(grown int64) *model.Cluster {
		c := formed(t, nodes, ctl.URL)
		s := observe(t, newTarget(t), c)
		s.Volumes = s.Volumes[:1]
		s.Volumes[0].Devices, s.Volumes[0].DevicesUnread = map[string]int64{"node-2": s.Volumes[0].SizeKiB + grown}, map[string]string{"node-1": noContainer, "node-3": noContainer}

		return c
	}

	const keep = "keep the size of node-2's volumes that grew"

	p := rebooting(t, ofSize(0), "node-2")
	requireHolds(t, "Done with the size it was planned with", entryOf(t, p, keep).Step.Done, ofSize(0), true)
	requireError(t, entryOf(t, p, keep).Step.Done(ofSize(8)), "containers/incus-volume-app is larger than its exact size")

	var (
		mu         sync.Mutex
		sent, said []string
	)

	target := newTarget(t)
	target.Earlier = ofSize(8)
	target.Wrap = func(next http.RoundTripper) http.RoundTripper {
		return changing{RoundTripper: next, mu: &mu, sent: &sent}
	}

	a := &plan.Action{Target: target, Say: func(text string) { said = append(said, text) }}

	for _, e := range p.Entries() {
		if e.Step == nil {
			continue
		}

		err := e.Step.Do(t.Context(), a)
		if err != nil {
			t.Fatalf("step %s: %v", e.Name(), err)
		}

		if e.Name() == "evacuate node-2" {
			break
		}
	}

	requireNames(t, "changes", sent, []string{"PUT /v1/resource-definitions/" + appResource, "POST /1.0/cluster/members/node-2/state"})
	requireNames(t, "lines said", said[:1], []string{"clear the exact size of containers/incus-volume-app, which keeps its 10485768 KiB"})
	requireHolds(t, "Done once it is cleared", entryOf(t, p, keep).Step.Done, ofSize(8), true)

	// Evacuated, node-2 has no container left to read a size through.
	live := evacuated(withVolume(t, linstor.VolumeDefinition{DevicesUnread: map[string]string{"node-1": noContainer, "node-2": noContainer, "node-3": noContainer}}), "node-2")
	p = rolled(t, withVolume(t, exact), []string{keep, "evacuate node-2"}, "node-2")

	requireHold(t, p.Gates(), live)
	requireHolds(t, "the wait before the reboot", entryOf(t, p, "LINSTOR is in sync before node-2 reboots").Wait.Check, live, true)
}

func TestAVolumeThatGrewWithItsSizesUnreadLater(t *testing.T) {
	const keep = "keep the size of node-2's volumes that grew"

	unread := map[string]string{"node-1": noContainer, "node-2": "default/app: the read took over 10s", "node-3": noContainer}

	p := rolled(t, withVolume(t, linstor.VolumeDefinition{Exact: true, Devices: map[string]int64{"node-2": 10485768}, DevicesUnread: map[string]string{"node-1": noContainer, "node-3": noContainer}}), nil, "node-3", "node-2")
	done := entryOf(t, p, keep).Step.Done

	requireError(t, done(withVolume(t, linstor.VolumeDefinition{Exact: true, DevicesUnread: unread})), "containers/incus-volume-app is larger than its exact size")
	requireHolds(t, "Done once node-3's step cleared it", done, withVolume(t, linstor.VolumeDefinition{}), true)

	for name, tc := range map[string]struct {
		exact   bool // the newest model's, which has no size
		cleared []string
		said    []string
	}{
		"still exact": {true, []string{"PUT /v1/resource-definitions/" + appResource}, []string{"clear the exact size of containers/incus-volume-app, which keeps its 10485768 KiB"}},
		"cleared by the step of the member before": {false, nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			ctl := serveController(t, recorded(t, "app"))

			// sized is the cluster with the app's volume alone, on every member.
			sized := func(v linstor.VolumeDefinition) *model.Cluster {
				c := observed(t, ctl.URL)
				s := linstor.From(c)
				v.Resource, v.SizeKiB = appResource, 10485760
				s.Volumes = []linstor.VolumeDefinition{v}

				return c
			}

			step := entryOf(t, rolled(t, sized(linstor.VolumeDefinition{Exact: true, Devices: map[string]int64{"node-2": 10485768}}), nil, "node-2"), keep).Step

			target := newTarget(t)
			target.Earlier = sized(linstor.VolumeDefinition{Exact: tc.exact, DevicesUnread: unread})

			var said []string

			err := step.Do(t.Context(), &plan.Action{Target: target, Say: func(text string) { said = append(said, text) }})
			if err != nil {
				t.Fatalf("Do: %v", err)
			}

			requireNames(t, "lines said", said, tc.said)

			var cleared []string
			for _, change := range ctl.asked() {
				cleared = append(cleared, strings.Join(strings.Fields(change)[:2], " "))
			}

			requireNames(t, "changes", cleared, tc.cleared)
		})
	}
}

func TestRestoreWithoutTheResync(t *testing.T) {
	restorable := func(status string) model.Check {
		return entryOf(t, rolled(t, appOn(t, inSync(t), "node-2", status), nil, "node-2"), "node-2 can be restored").Wait.Check
	}

	check := restorable("Running")

	// back is the cluster after node-2's boot, with the app in status on member and node-2 still syncing the image.
	back := func(member, status string) *model.Cluster {
		return syncing(rebooted(evacuated(appOn(t, inSync(t), member, status), "node-2"), "node-2"), "node-2")
	}

	requireHolds(t, "with the app down", check, back("node-2", "Stopped"), true)
	requireHolds(t, "with an app that was ready down", restorable("Ready"), back("node-2", "Stopped"), true)

	// The first member of an update is back while the others still run the satellite of before.
	mismatched := back("node-2", "Stopped")

	for _, node := range []string{"node-1", "node-3"} {
		setConnection(linstor.From(mismatched), node, "VERSION_MISMATCH")

		for _, r := range linstor.From(mismatched).Resources {
			i := slices.IndexFunc(r.Replicas, func(r linstor.Replica) bool { return r.Node == node })
			r.Replicas[i] = linstor.Replica{Node: node, Diskless: r.Replicas[i].Diskless, Disks: []string{""}}
		}
	}

	requireHolds(t, "with the others on another version", check, mismatched, true)

	requireError(t, check(back("node-1", "Running")), "image on node-2 has a disk Inconsistent, image's replication from node-2 to node-1 is SyncTarget")
	requireHolds(t, "with the app elsewhere and in sync", check, appOn(t, inSync(t), "node-1", "Running"), true)

	alone := back("node-2", "Stopped")
	connect(alone, "node-2", "node-1", "Connecting")
	connect(alone, "node-2", "node-3", "Connecting")
	requireError(t, check(alone), "containers/incus-volume-app on node-2 reaches 0 of its 2 peers")

	// The remedy runs once the report stands still, so a sync that advances has to change it.
	alone = percented(alone)
	requireError(t, check(alone), "containers/incus-volume-app on node-2 reaches 0 of its 2 peers, images/"+linstor.From(alone).Resources[1].IncusName+" on node-2 has a disk SyncTarget(75.23%)")
	requireHolds(t, "with the app down and a percentage", check, percented(back("node-2", "Stopped")), true)

	// node-3 has no disk, so with node-1 behind too no one has the data.
	behind := back("node-2", "Stopped")
	app := linstor.From(behind).Resources[0]
	app.Replicas[0].Disks, app.Replicas[1].Disks = []string{"Outdated"}, []string{"Outdated"}
	requireError(t, check(behind), "containers/incus-volume-app on node-2 isn't up to date and reaches no peer that is")

	away := back("node-2", "Stopped")
	setConnection(linstor.From(away), "node-2", "OFFLINE")
	requireError(t, check(away), offline)
}

// A tie breaker keeps a quorum and gives none, so a member that has just booted needs more than half of the disks.
func TestRestoreNeedsMoreThanHalfOfTheDisks(t *testing.T) {
	const missing = "containers/incus-volume-app on %s needs more than half of its 2 replicas with a disk and doesn't reach node-1"

	for name, tc := range map[string]struct {
		member string
		lost   string // the peer that member isn't connected to
		want   string // of the failure
	}{
		"one of two":                            {"node-2", "node-1", fmt.Sprintf(missing, "node-2")},
		"one of two on a member without a disk": {"node-3", "node-1", fmt.Sprintf(missing, "node-3")},
		"both":                                  {"node-2", "node-3", ""},
		"both on a member without a disk":       {"node-3", "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			check := entryOf(t, rolled(t, appOn(t, inSync(t), tc.member, "Running"), nil, tc.member), tc.member+" can be restored").Wait.Check

			// The image still syncs, so the wait goes by the member's own replicas.
			c := syncing(appOn(t, inSync(t), tc.member, "Stopped"), "node-2")
			if tc.lost != "" {
				connect(c, tc.member, tc.lost, "Connecting")
			}

			if tc.want == "" {
				requireHolds(t, "the wait", check, c, true)
			} else {
				requireError(t, check(c), tc.want)
			}
		})
	}
}

func TestSyncedAfterTheRestore(t *testing.T) {
	p := rebooting(t, inSync(t), "node-2")
	names := entryNames(p)

	if slices.Index(names, "LINSTOR is in sync with node-2 back") != slices.Index(names, "restore node-2")+1 {
		t.Fatalf("the entries are %q, want the wait right after the restore", names)
	}

	for _, name := range []string{"node-2 can be restored", "LINSTOR is in sync with node-2 back"} {
		w := entryOf(t, p, name).Wait
		if w.Remedy == nil || w.Remedy.Name != "re-attach the replicas that are behind" || w.Stall != 5*time.Minute {
			t.Errorf("the wait %s has the remedy %+v after %s, want the replicas re-attached after 5 minutes", name, w.Remedy, w.Stall)
		}
	}

	w := entryOf(t, p, "LINSTOR is in sync with node-2 back").Wait
	requireHolds(t, "the wait in sync", w.Check, inSync(t), true)
	requireHolds(t, "the wait out of sync", w.Check, syncing(inSync(t), "node-2"), false)
}

func TestTheMembersOwnReplicaComesFirst(t *testing.T) {
	const before, after = "node-3 can be restored", "LINSTOR is in sync with node-3 back"

	p := rolled(t, inSync(t), nil, "node-3")

	for name, tc := range map[string]struct {
		wait string
		link string // between node-1 and node-2, which node-3's replica can be spared with alone
		want string // the node whose replica is re-attached
	}{
		"before the restore":                 {before, "Connected", "node-3"},
		"before it, when it can't be spared": {before, "Connecting", "node-1"},
		"after the restore":                  {after, "Connected", "node-1"},
	} {
		t.Run(name, func(t *testing.T) {
			ctl := serveController(t, recorded(t, "app"))
			c := observed(t, ctl.URL)
			connect(c, "node-1", "node-2", tc.link)

			app := linstor.From(c).Resources[0].Replicas
			app[0].Disks = []string{"Outdated"}
			app[2].Diskless, app[2].Disks = false, []string{"Outdated"}

			fixed, err := entryOf(t, p, tc.wait).Wait.Remedy.Do(t.Context(), actionOn(t, c), c)
			if !fixed || err != nil {
				t.Fatalf("Do = %t, %v, want a replica re-attached", fixed, err)
			}

			requireNames(t, "changes", ctl.asked(), reattached(tc.want, appResource))
		})
	}
}

func TestResumeLeavesOutWhatIsOver(t *testing.T) {
	const (
		before2, back2 = "LINSTOR is in sync before node-2 reboots", "LINSTOR is in sync with node-2 back"
		before3, back3 = "LINSTOR is in sync before node-3 reboots", "LINSTOR is in sync with node-3 back"
	)

	// The controller's member is still to come.
	before1, after1, back1 := partWithTheController("node-1")
	toCome := slices.Concat(before1, after1, back1)

	_, after3, _ := partOf("node-3")

	for name, tc := range map[string]struct {
		began []string
		want  []string // before node-1's
	}{
		"node-3 down": {[]string{"evacuate node-2", "restore node-2", "evacuate node-3"}, slices.Concat([]string{before2, before3}, after3, []string{back3})},
		"node-3 down and node-2 restored by hand":  {[]string{"evacuate node-2", "evacuate node-3"}, slices.Concat([]string{before2, before3}, after3, []string{back3})},
		"both restores begun, node-3's sync to go": {[]string{"evacuate node-2", "restore node-2", "evacuate node-3", "restore node-3"}, []string{before2, back2, before3, back3}},
	} {
		p := rolled(t, inSync(t), tc.began, "node-2", "node-3", "node-1")
		requireNames(t, "entries with "+name, entryNames(p), slices.Concat(tc.want, toCome))
	}
}

func TestAMemberWithoutTheControllerHasNoSuchSteps(t *testing.T) {
	requireNames(t, "steps of node-2's reboot", ownSteps(rebooting(t, inSync(t), "node-2")), nil)
	requireNames(t, "steps of a roll", ownSteps(rolled(t, inSync(t), nil, "node-2", "node-1", "node-3")), []string{noteRan, startStopped})
}

// ownSteps are the names of p's steps on what runs on the controller's member.
func ownSteps(p *plan.Plan) []string {
	return slices.DeleteFunc(entryNames(p), func(name string) bool {
		return !strings.HasPrefix(name, "note what runs on ") && !strings.HasPrefix(name, "start what stopped on ")
	})
}

func TestAResumeHasTheStepsThatAreLeft(t *testing.T) {
	const evacuate, restore, evacuateNext = "evacuate node-1", "restore node-1", "evacuate node-2"

	for name, tc := range map[string]struct {
		began, finished []string
		want            []string
	}{
		"before the evacuation":                    {[]string{noteRan}, []string{noteRan}, []string{noteRan, startStopped}},
		"once the evacuation began":                {[]string{noteRan, evacuate}, []string{noteRan}, []string{startStopped}},
		"once the restore began":                   {[]string{noteRan, evacuate, restore}, []string{noteRan, evacuate}, []string{startStopped}},
		"after the restore":                        {[]string{noteRan, evacuate, restore}, []string{noteRan, evacuate, restore}, []string{startStopped}},
		"after a start that failed":                {[]string{noteRan, evacuate, restore, startStopped}, []string{noteRan, evacuate, restore}, []string{startStopped}},
		"after the start":                          {[]string{noteRan, evacuate, restore, startStopped}, []string{noteRan, evacuate, restore, startStopped}, nil},
		"with the next member of a roll evacuated": {[]string{noteRan, evacuate, restore, startStopped, evacuateNext}, []string{noteRan, evacuate, restore, startStopped, evacuateNext}, nil},
	} {
		requireNames(t, "steps "+name, ownSteps(resumed(t, inSync(t), tc.began, tc.finished, "node-1", "node-2")), tc.want)
	}
}

func TestRebootGateOnTheStagedSatellite(t *testing.T) {
	const (
		gate = "node-2 starts the controller's satellite"
		wait = "LINSTOR is in sync before node-2 reboots"
	)

	// staged is the cluster with satellite staged on node-2 and the controller of version.
	staged := func(satellite, version string) *model.Cluster {
		return changed(t, func(s *linstor.State) {
			s.Controller.Version = version
			s.Nodes["node-2"] = linstor.Node{Staged: satellite}
		})
	}

	for want, live := range map[string]*model.Cluster{
		"node-2 has satellite 1.36.0 staged while the controller is 1.35.3. Bring the controller to 1.36.0":     staged("1.36.0", "1.35.3"),
		"node-2 has satellite 1.35.3 staged while the controller is 1.36.0. Bring node-2's satellite to 1.36.0": staged("1.35.3", "1.36.0"),
	} {
		requireJudged(t, rebooting(t, live, "node-2"), live, gate, want)

		// Of a resume the wait judges it, and ends at once.
		resume := rolled(t, live, []string{"evacuate node-2"}, "node-2")
		if slices.Contains(checkNames(resume.Gates()), gate) {
			t.Errorf("a resume has the gates %q, want none named %s", checkNames(resume.Gates()), gate)
		}

		err := entryOf(t, resume, wait).Wait.Check(live)
		requireError(t, err, want)
		requireWontRecover(t, err, true)
	}

	// What node-2 has staged is no matter of node-3's reboot.
	live := staged("1.35.3", "1.36.0")
	linstor.From(live).Nodes["node-3"] = linstor.Node{Staged: "1.36.0"}
	requireHolds(t, "node-3's gate", checkOf(t, rebooting(t, live, "node-3").Gates(), "node-3 starts the controller's satellite"), live, true)
}

func TestResumeWithTheControllersMemberDown(t *testing.T) {
	p := rolled(t, inSync(t), []string{"evacuate node-1"}, "node-1")
	before, restored := entryOf(t, p, "LINSTOR is in sync before node-1 reboots").Wait, entryOf(t, p, "node-1 can be restored").Wait

	down := evacuated(unreadLists(t), "node-1")
	setInstance(t, down, "linstor-controller", func(i *cluster.Instance) { i.Status = "Stopped" })

	requireHold(t, p.Gates(), down)
	requireHolds(t, "the wait before the reboot", before.Check, down, true)

	report := restored.Check(down)
	requireError(t, report, "the controller's lists weren't read: no route")

	if !strings.HasPrefix(restored.OnFailure(report), "If LINSTOR's controller runs in an instance that is stopped, start it") {
		t.Fatalf("the wait before the restore says %q, want how the controller is started", restored.OnFailure(report))
	}

	// While node-1 isn't Evacuated its controller has to answer, and so has one that runs elsewhere.
	requireHolds(t, "the wait with node-1 Online", before.Check, unreadLists(t), false)

	elsewhere := rolled(t, inSync(t), []string{"evacuate node-2"}, "node-2")
	requireHolds(t, "the wait of node-2", entryOf(t, elsewhere, "LINSTOR is in sync before node-2 reboots").Wait.Check, evacuated(unreadLists(t), "node-2"), false)
}

// The waits of each member judge what a resume finds, and the record has the sizes.
func TestAResumeHasNoGateOnSynced(t *testing.T) {
	for name, p := range map[string]*plan.Plan{
		"a reboot":  rolled(t, inSync(t), []string{"keep the volume sizes"}, "node-2"),
		"an update": updating(t, outdated(t), incusos.UpdateArgs{}, []string{"check node-1"}, linstor.Module{}, upgrader{}),
	} {
		names := checkNames(p.Gates())
		if !slices.Contains(names, "the sizes of node-2's volumes were read") || slices.ContainsFunc(names, func(gate string) bool { return strings.HasPrefix(gate, syncName) }) {
			t.Errorf("the resume of %s has the gates %q, want one on node-2's sizes and none on Synced", name, names)
		}

		requireHold(t, p.Gates(), silent(outdated(t)))
	}
}

func TestResumeWhileAnotherMemberComesBack(t *testing.T) {
	p := rolled(t, inSync(t), []string{"evacuate node-2", "reboot node-2"}, "node-2", "node-3", "node-1")
	live := syncing(rebooted(evacuated(inSync(t), "node-2"), "node-2"), "node-2")

	requireHold(t, p.Gates(), live)
	requireHolds(t, "node-2's wait", entryOf(t, p, "LINSTOR is in sync before node-2 reboots").Wait.Check, live, true)
	requireHolds(t, "node-3's wait", entryOf(t, p, "LINSTOR is in sync before node-3 reboots").Wait.Check, live, false)

	// A first run refuses what a resume waits for.
	requireHolds(t, "a first run's gate", checkOf(t, rolled(t, inSync(t), nil, "node-3").Gates(), "LINSTOR is in sync for node-3's reboot"), live, false)
}

func TestEvacuationModeOfLINSTOR(t *testing.T) {
	const (
		moves = "LINSTOR's controller default/linstor-controller would move with the others"
		other = "node-3's satellite is VERSION_MISMATCH, and no app on LINSTOR can start there"
	)

	// diskless is c with node-4, which has no storage and whose satellite is connection.
	diskless := func(c *model.Cluster, connection string) *model.Cluster {
		c.Members["node-4"] = model.Member{Status: model.Online}
		setConnection(linstor.From(c), "node-4", connection)

		return c
	}

	movable := inSync(t)
	setInstance(t, movable, "linstor-controller", func(i *cluster.Instance) { i.Evacuate, i.FixedBy = "", nil })

	unlisted := inSync(t)
	delete(linstor.From(unlisted).Satellites, "node-3")

	for name, tc := range map[string]struct {
		c      *model.Cluster
		member string
		why    string // "" for no mode
	}{
		"every satellite ONLINE":                          {inSync(t), "node-2", ""},
		"another on the old version":                      {stateless(t, "node-3", "VERSION_MISMATCH"), "node-2", other},
		"its own on the old version":                      {stateless(t, "node-2", "VERSION_MISMATCH"), "node-2", ""},
		"another that isn't Online":                       {evacuated(stateless(t, "node-3", "OFFLINE"), "node-3"), "node-2", ""},
		"another that LINSTOR doesn't list":               {unlisted, "node-2", "node-3's satellite is not listed, and no app on LINSTOR can start there"},
		"two others on the old version":                   {diskless(stateless(t, "node-3", "VERSION_MISMATCH"), "VERSION_MISMATCH"), "node-2", "node-3's satellite is VERSION_MISMATCH and node-4's satellite is VERSION_MISMATCH, and no app on LINSTOR can start there"},
		"the controller's, a diskless one left":           {diskless(inSync(t), "VERSION_MISMATCH"), "node-1", "node-4's satellite is VERSION_MISMATCH, and no app on LINSTOR can start there"},
		"the controller's, all ONLINE":                    {diskless(inSync(t), "ONLINE"), "node-1", ""},
		"the lists unread":                                {unreadLists(t), "node-2", "whether an app on LINSTOR can start on another member isn't known, the controller's lists weren't read: no route"},
		"a controller that would move":                    {movable, "node-1", moves},
		"a controller that would move, on another member": {movable, "node-2", ""},
		"no controller":                                   {changed(t, func(s *linstor.State) { *s = linstor.State{} }), "node-2", ""},
	} {
		want := ""
		if tc.why != "" {
			want = "stop"
		}

		mode, why := linstor.Module{}.EvacuationMode(tc.c, tc.member)
		if mode != want || why != tc.why {
			t.Errorf("%s: EvacuationMode() = %q, %q, want %q, %q", name, mode, why, want, tc.why)
		}
	}
}

func TestStartTheController(t *testing.T) {
	const path = "/1.0/instances/linstor-controller"

	nodes := threeNodes(t)
	for _, n := range nodes {
		n.Handle(path, api.Instance{Name: "linstor-controller", Status: "Stopped"})
		n.Operation(path+"/state", nil)
	}

	c := inSync(t)
	for i, name := range []string{"node-1", "node-2", "node-3"} {
		c.Nodes[name] = model.Node{Address: nodes[i].Addr()}
	}

	step := entryOf(t, rolled(t, c, nil, "node-1"), "start LINSTOR's controller on node-1").Step

	err := step.Do(t.Context(), &plan.Action{Target: newTarget(t), Say: func(string) {}})
	if err != nil {
		t.Fatalf("Do: %v", err)
	}

	bodies := nodes[0].Bodies(path + "/state")
	if len(bodies) != 1 || !strings.Contains(bodies[0], `"action":"start"`) {
		t.Fatalf("the instance got %q, want one start", bodies)
	}

	requireHolds(t, "Done with it Running", step.Done, c, true)

	setInstance(t, c, "linstor-controller", func(i *cluster.Instance) { i.Status = "Ready" })
	requireHolds(t, "Done with it Ready", step.Done, c, true)

	setInstance(t, c, "linstor-controller", func(i *cluster.Instance) { i.Status = "Stopped" })
	requireError(t, step.Done(c), "default/linstor-controller isn't running")
}

// on is c with its nodes and LINSTOR's controller at the fakes, node-1 first, so that nothing asked by it leaves them.
func on(nodes []*fake.Node, c *model.Cluster) *model.Cluster {
	for i, node := range []string{"node-1", "node-2", "node-3"} {
		c.Nodes[node] = model.Node{Address: nodes[i].Addr()}
	}

	linstor.From(c).Controller.Connection = "http://" + nodes[0].Addr()

	return c
}

func TestNoteWhatRuns(t *testing.T) {
	const kept = `{"ran":{"node-1":[{"project":"default","name":"app"}]}}`

	now := func(member string, status api.StatusCode) func() (int, any) {
		return func() (int, any) {
			return http.StatusOK, api.Instance{Name: "app", Project: "default", Location: member, Status: status.String()}
		}
	}

	for name, tc := range map[string]struct {
		live       *model.Cluster    // the run's newest model
		read       func() (int, any) // the answer to a read of the app alone, nil for one that isn't read
		kept, said string
		err        string // "" for none
	}{
		"an app that came later":       {appOn(t, inSync(t), "node-1", "Running"), nil, kept, "running on node-1: default/app", ""},
		"an app that is ready":         {appOn(t, inSync(t), "node-1", "Ready"), nil, kept, "running on node-1: default/app", ""},
		"an app that is stopped":       {appOn(t, inSync(t), "node-1", "Stopped"), nil, "null", "running on node-1: none", ""},
		"an app on another":            {appOn(t, inSync(t), "node-2", "Running"), nil, "null", "running on node-1: none", ""},
		"an app in Error on another":   {appOn(t, inSync(t), "node-2", "Error"), nil, "null", "running on node-1: none", ""},
		"the instances weren't read":   {unreadInstances(t), nil, "", "", "the instances weren't read: no route"},
		"in Error, and it runs":        {appOn(t, inSync(t), "node-1", "Error"), now("node-1", api.Running), kept, "running on node-1: default/app", ""},
		"in Error, and it is ready":    {appOn(t, inSync(t), "node-1", "Error"), now("node-1", api.Ready), kept, "running on node-1: default/app", ""},
		"in Error, and it is stopped":  {appOn(t, inSync(t), "node-1", "Error"), now("node-1", api.Stopped), "null", "running on node-1: none", ""},
		"in Error, and it has moved":   {appOn(t, inSync(t), "node-1", "Error"), now("node-2", api.Running), "null", "running on node-1: none", ""},
		"in Error, and it is gone":     {appOn(t, inSync(t), "node-1", "Error"), func() (int, any) { return http.StatusNotFound, "Instance not found" }, "null", "running on node-1: none", ""},
		"in Error, as its member says": {appOn(t, inSync(t), "node-1", "Error"), now("node-1", api.Error), "null", "running on node-1: none, not known whether they run: default/app", ""},
		"in Error, and it isn't read": {
			appOn(t, inSync(t), "node-1", "Error"),
			func() (int, any) { return http.StatusServiceUnavailable, "no connection to node-1" },
			"", "", "what Incus lists in Error on node-1 wasn't read: default/app: no connection to node-1",
		},
	} {
		t.Run(name, func(t *testing.T) {
			nodes := threeNodes(t)

			read := 0
			nodes[0].HandleFunc("/1.0/instances/app", func(*http.Request) (int, any) {
				read++

				return tc.read()
			})

			var kept, said string

			target := newTarget(t)
			target.Earlier = on(nodes, tc.live)

			step := entryOf(t, rolled(t, on(nodes, appOn(t, inSync(t), "node-3", "Running")), nil, "node-1"), noteRan).Step
			err := step.Do(t.Context(), &plan.Action{Target: target, Say: func(text string) { said = text }, Keep: func(_ string, doc any) error {
				data, err := json.Marshal(doc)
				kept = string(data)

				return err
			}})
			if tc.err != "" {
				requireError(t, err, tc.err)
			} else if err != nil {
				t.Fatalf("Do: %v", err)
			}

			if kept != tc.kept || said != tc.said {
				t.Errorf("Do kept %s and said %q, want %s and %q", kept, said, tc.kept, tc.said)
			}

			if read > 0 != (tc.read != nil) {
				t.Errorf("the app was read %d times alone, want it read: %t", read, tc.read != nil)
			}
		})
	}
}

// unreadInstances is inSync with a list of the instances that wasn't read.
func unreadInstances(t *testing.T) *model.Cluster {
	t.Helper()

	c := inSync(t)
	cluster.From(c).Instances, cluster.From(c).Unread = nil, "no route"

	return c
}

func TestStartWhatStopped(t *testing.T) {
	const startedApp = "started: default/app, it didn't run"

	// An instance reads as each of its statuses, one after the other and the last from then on, "" for one that is gone.
	type instance struct {
		reads   []string
		refused string   // why Incus ends its start in failure, "" for one that works
		trace   []string // what it read as and each start, in turn, nil for one that is tried until the time is up
	}

	for name, tc := range map[string]struct {
		instances map[string]instance
		silent    bool // whether LINSTOR's controller gives no answer
		over      bool // whether the time is over after the first look
		said      []string
		err       string // "" for none, and the list goes
	}{
		"one that runs": {map[string]instance{"app": {[]string{"Running"}, "", []string{"Running", "Running"}}}, false, false, nil, ""},
		"one that Incus starts meanwhile": {
			map[string]instance{"app": {
				[]string{"Stopped", "Stopped", "Stopped", "Running"},
				"forkstart",
				[]string{"Stopped", "start", "Stopped", "Stopped", "Running", "Running"},
			}},
			false, false, nil, "",
		},
		"one that Incus still cleans up after": {
			map[string]instance{"app": {[]string{"Running", "Stopped", "Running"}, "", []string{"Running", "Stopped", "start", "Running", "Running"}}},
			false, false,
			[]string{startedApp},
			"",
		},
		"one that ends after its first start": {
			map[string]instance{"app": {[]string{"Stopped", "Stopped", "Running"}, "", []string{"Stopped", "start", "Stopped", "start", "Running", "Running"}}},
			false, false,
			[]string{startedApp},
			"",
		},
		"one that Incus cleans up after its first start": {
			map[string]instance{"app": {
				[]string{"Stopped", "Running", "Stopped", "Running"},
				"",
				[]string{"Stopped", "start", "Running", "Stopped", "start", "Running", "Running"},
			}},
			false, false,
			[]string{startedApp},
			"",
		},
		"one that ends after each start": {
			map[string]instance{"app": {[]string{"Stopped"}, "", nil}},
			false, false,
			[]string{startedApp},
			"default/app: it was started and stopped again",
		},
		"one that is gone": {
			map[string]instance{"app": {[]string{""}, "", nil}, "db": {[]string{"Stopped", "Running"}, "", []string{"Stopped", "start", "Running", "Running"}}},
			false, false,
			[]string{"left alone: default/app, it is gone", "started: default/db, it didn't run"},
			"",
		},
		"one that fails beside others": {
			map[string]instance{
				"app": {[]string{"Stopped"}, "forkstart", nil},
				"db":  {[]string{"Stopped", "Running"}, "", []string{"Stopped", "start", "Running", "Running"}},
				"web": {[]string{"Stopped"}, "no space left", nil},
			},
			false, false,
			[]string{"started: default/db, it didn't run"},
			"default/app: forkstart, default/web: no space left",
		},
		"one that fails without the controller": {
			map[string]instance{"app": {[]string{"Stopped"}, "forkstart", nil}},
			true, false, nil,
			"default/app: forkstart. If LINSTOR's controller runs in an instance that is stopped, start it with incus start, or on a member that is Evacuated with incus cluster restore <remote>:<member>, and resume the operation",
		},
		"one whose last start works": {
			map[string]instance{"app": {[]string{"Stopped", "Running"}, "", []string{"Stopped", "start", "Running", "Running"}}},
			false, true,
			[]string{startedApp},
			"",
		},
		"one whose last start doesn't last": {
			map[string]instance{"app": {[]string{"Stopped", "Running", "Stopped"}, "", []string{"Stopped", "start", "Running", "Stopped"}}},
			false, true,
			[]string{startedApp},
			"default/app: it was started and stopped again",
		},
		"one that ends after its last start": {
			map[string]instance{"app": {[]string{"Stopped"}, "", []string{"Stopped", "start", "Stopped"}}},
			false, true,
			[]string{startedApp},
			"default/app: it was started and stopped again",
		},
		"one that Incus starts after the last start failed": {
			map[string]instance{"app": {
				[]string{"Stopped", "Stopped", "Stopped", "Running"},
				"forkstart",
				[]string{"Stopped", "start", "Stopped", "Stopped", "Running", "Running"},
			}},
			false, true, nil, "",
		},
		"one that is gone after its last start": {
			map[string]instance{"app": {[]string{"Stopped", ""}, "", []string{"Stopped", "start"}}},
			false, true,
			[]string{"left alone: default/app, it is gone", startedApp},
			"",
		},
		"one that stops by itself after its time": {
			map[string]instance{"app": {[]string{"Running", "Stopped"}, "", []string{"Running", "Stopped"}}},
			false, true, nil,
			"default/app: it stopped again",
		},
	} {
		t.Run(name, func(t *testing.T) {
			within := time.Minute

			switch {
			case tc.over:
				within = time.Nanosecond
			case tc.err != "":
				within = 50 * time.Millisecond
			}

			linstor.ShortenStart(t, within, 10*time.Millisecond)

			nodes := threeNodes(t)

			live := on(nodes, inSync(t))
			if tc.silent {
				live = silent(live)
			}

			var (
				mu      sync.Mutex
				ran     []cluster.KeptInstance
				said    []string
				removed bool
				traces  = map[string][]string{}
			)

			for _, name := range slices.Sorted(maps.Keys(tc.instances)) {
				i, reads := tc.instances[name], 0
				ran = append(ran, cluster.KeptInstance{Project: "default", Name: name})

				nodes[0].HandleFunc("/1.0/instances/"+name, func(*http.Request) (int, any) {
					mu.Lock()
					defer mu.Unlock()

					status := i.reads[min(reads, len(i.reads)-1)]
					reads++

					if status == "" {
						return http.StatusNotFound, "Instance not found"
					}

					traces[name] = append(traces[name], status)

					return http.StatusOK, api.Instance{Name: name, Status: status}
				})

				if i.reads[0] != "" {
					nodes[0].HandleFunc("/1.0/instances/"+name+"/state", func(*http.Request) (int, any) {
						mu.Lock()
						defer mu.Unlock()

						traces[name] = append(traces[name], "start")

						return goesOn(name)
					})
					nodes[0].Handle("/1.0/operations/"+name+"/wait", endedFor(i.refused))
				}
			}

			linstor.From(live).Kept.Ran = map[string][]cluster.KeptInstance{"node-1": ran}

			target := newTarget(t)
			target.Earlier = live

			step := entryOf(t, rolled(t, on(nodes, inSync(t)), nil, "node-1"), startStopped).Step
			err := step.Do(t.Context(), &plan.Action{
				Target: target,
				Say: func(text string) {
					mu.Lock()
					defer mu.Unlock()

					said = append(said, text)
				},
				Keep: func(_ string, doc any) error {
					removed = doc == nil

					return nil
				},
			})

			if tc.err != "" {
				requireError(t, err, tc.err)
			} else if err != nil {
				t.Errorf("Do: %v", err)
			}

			if removed != (tc.err == "") {
				t.Errorf("the list was removed: %t, want %t", removed, tc.err == "")
			}

			for name, i := range tc.instances {
				if i.trace != nil {
					requireNames(t, "reads and starts of "+name, traces[name], i.trace)
				}
			}

			slices.Sort(said)
			requireNames(t, "lines said", said, tc.said)
		})
	}
}

func TestRebootWaitsSayHowToGoOn(t *testing.T) {
	const (
		controller = "If LINSTOR's controller runs in an instance that is stopped, start it with incus start, or on a member that is Evacuated with incus cluster restore <remote>:<member>, and "
		restore    = "See to what the report names and resume the operation, which restores node-2. incus cluster restore <remote>:node-2 brings back what can't wait"
		journal    = "The satellite may not run. GET /1.0/debug/log?unit=linstor-satellite on node-2's IncusOS API has its journal. "
	)

	p := rolled(t, inSync(t), nil, "node-2")

	for _, tc := range []struct {
		wait string
		live *model.Cluster
		want string
	}{
		{"LINSTOR is in sync before node-2 reboots", unreadLists(t), controller + "resume the operation"},
		{"LINSTOR is in sync before node-2 reboots", memberDown(t), ""},
		{"node-2's satellite is back", unreadLists(t), controller + "resume the operation"},
		{"node-2's satellite is back", memberDown(t), journal + restore},
		{"node-2 can be restored", syncing(inSync(t), "node-2"), restore},
		{"LINSTOR is in sync with node-2 back", unreadLists(t), controller + "resume the operation"},
		{"LINSTOR is in sync with node-2 back", memberDown(t), "node-2 is restored, and LINSTOR has to be in sync before a member goes down again. See to what the report names and resume the operation"},
	} {
		w := entryOf(t, p, tc.wait).Wait

		report := w.Check(tc.live)
		if report == nil || w.OnFailure(report) != tc.want {
			t.Errorf("after %v the failure of the wait %s says %q, want %q", report, tc.wait, w.OnFailure(report), tc.want)
		}
	}

	requireError(t, checkOf(t, p.Gates(), "LINSTOR is in sync for node-2's reboot")(unreadLists(t)), "the controller's lists weren't read: no route. "+controller+"start this again")
}

func TestRebootNamesTheControllerOnce(t *testing.T) {
	const (
		sizes  = "the sizes of node-2's volumes were read"
		ready  = "LINSTOR is in sync for node-2's reboot"
		staged = "node-2 starts the controller's satellite"
		lists  = "the controller's lists weren't read: no route. "
	)

	c := silent(inSync(t))
	requireUnjudged(t, rebooting(t, c, "node-2"), c, ready, lists+"If LINSTOR's controller runs in an instance that is stopped, start it with incus start, or on a member that is Evacuated with incus cluster restore <remote>:<member>, and start this again", sizes, staged)
}

// What was planned without the lists can't pass once they are read.
func TestSyncedHasNoTimeWithoutTheLists(t *testing.T) {
	const rebootGate = "LINSTOR is in sync for node-2's reboot"

	powerOff := func(c *model.Cluster) *plan.Plan { return powerOffPlan(t, c) }
	reboot := func(c *model.Cluster) *plan.Plan { return rebooting(t, c, "node-2") }
	update := func(c *model.Cluster) *plan.Plan {
		return updating(t, c, incusos.UpdateArgs{}, nil, linstor.Module{}, upgrader{})
	}

	for name, tc := range map[string]struct {
		plan func(c *model.Cluster) *plan.Plan
		gate string
	}{
		"a power-off":       {powerOff, syncName},
		"a reboot":          {reboot, rebootGate},
		"an update":         {update, syncName},
		"a reboot it plans": {update, rebootGate},
	} {
		with, without := tc.plan(outdated(t)).Within(tc.gate), tc.plan(silent(outdated(t))).Within(tc.gate)
		if with != 10*time.Second || without != 0 {
			t.Errorf("the gate %s of %s has %s to hold and %s without the lists, want 10 seconds and none", tc.gate, name, with, without)
		}
	}
}
