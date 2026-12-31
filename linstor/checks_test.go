package linstor_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/tofu"
)

// bootstrapped is the model that just test example cluster-linstor recorded of its cluster: LINSTOR up on three members and the app on it, running on node-3.
func bootstrapped(t *testing.T) *model.Cluster {
	t.Helper()

	codec := module.Codec([]module.Module{incusos.Module{}, cluster.Module{}, linstor.Module{}, tofu.Module{}})
	codec["controller"] = tofu.Module{}.DecodePart // the example's own module, whose part is empty too

	c, err := model.Load("../test/models/linstor.json", codec)
	if err != nil {
		t.Fatal(err)
	}

	return c
}

// inSync is bootstrapped with node-1 as the database leader, a snapshot s1 of the app, its resources named app and image, and one named linstor-db that isn't Incus's, each with its disks on node-1 and node-2, its tie breaker on node-3 and no replica in use.
func inSync(t *testing.T) *model.Cluster {
	t.Helper()

	c := bootstrapped(t)
	s := linstor.From(c)

	for name, m := range c.Members {
		m.Roles = []string{"database"}
		if name == "node-1" {
			m.Roles = []string{"database-leader", "database"}
		}

		c.Members[name] = m
	}

	byType := map[string]linstor.Resource{}

	for _, r := range s.Resources {
		byType[r.IncusType] = r
	}

	app, hasApp := byType["containers"]
	image, hasImage := byType["images"]

	if !hasApp || !hasImage {
		t.Fatalf("the model has no resource of a container or none of an image, it has %+v", s.Resources)
	}

	app.Name, image.Name = "app", "image"
	app.Snapshots = []string{"s1"}

	s.Resources = []linstor.Resource{app, image, {Name: "linstor-db"}}
	for i := range s.Resources {
		s.Resources[i].Replicas = []linstor.Replica{replica("node-1", "UpToDate", false), replica("node-2", "UpToDate", false), replica("node-3", "Diskless", false)}
	}

	s.Incus = append(s.Incus, "containers/incus-volume-app/s1")
	slices.Sort(s.Incus)

	return c
}

// changed is inSync after change.
func changed(t *testing.T, change func(s *linstor.State)) *model.Cluster {
	t.Helper()

	c := inSync(t)
	change(linstor.From(c))

	return c
}

func setConnection(s *linstor.State, node, connection string) {
	s.Satellites[node] = linstor.Satellite{Connection: connection}
}

// requireWontRecover fails the test unless err's mark that waiting won't help is as want.
func requireWontRecover(t *testing.T, err error, want bool) {
	t.Helper()

	if errors.Is(err, model.ErrWontRecover) != want {
		t.Fatalf("%v is marked as won't recover: %t, want %t", err, !want, want)
	}
}

const offline = "node-2 is OFFLINE (one of another version than the controller's reads so for up to 10 seconds at a time)"

// memberDown is inSync with two resources and node-2 OFFLINE, its replicas without state and every peer's link to it down.
func memberDown(t *testing.T) *model.Cluster {
	t.Helper()

	return changed(t, func(s *linstor.State) {
		setConnection(s, "node-2", "OFFLINE")
		s.Resources = s.Resources[:2]

		for _, r := range s.Resources {
			for _, i := range []int{0, 2} {
				r.Replicas[i].Connections["node-2"] = "Connecting"
				r.Replicas[i].Replication["node-2"] = "Off"
			}

			r.Replicas[1] = linstor.Replica{Node: "node-2", Disks: []string{""}}
		}
	})
}

// memberDownAndGivenUp is memberDown with one of node-2's peers no longer trying to reach it.
func memberDownAndGivenUp(t *testing.T) *model.Cluster {
	t.Helper()

	c := memberDown(t)
	r := linstor.From(c).Resources[0].Replicas[0]
	r.Connections["node-2"] = "StandAlone"
	r.Replication["node-2"] = "Established"

	return c
}

// stateless is inSync with two resources, whose replicas on node are of unknown use while its satellite is connection.
func stateless(t *testing.T, node, connection string) *model.Cluster {
	t.Helper()

	return changed(t, func(s *linstor.State) {
		setConnection(s, node, connection)
		s.Resources = s.Resources[:2]

		for _, r := range s.Resources {
			for i := range r.Replicas {
				if r.Replicas[i].Node == node {
					r.Replicas[i].InUse = nil
				}
			}
		}
	})
}

// TestHealthyOnTheRecordedModel has the cluster's health check hold on a cluster with LINSTOR's own storage pool, which the cluster section lacks.
func TestHealthyOnTheRecordedModel(t *testing.T) {
	c := bootstrapped(t)

	err := cluster.Healthy(c)
	if err != nil {
		t.Fatalf("Healthy: %v, want it to hold", err)
	}

	// Without a source to compare, the check would hold for nothing.
	data := cluster.From(c).Pools["data"]["node-1"]
	if c.Topology == nil || data.Source != "data/incus" {
		t.Fatalf("the model has the topology %v and data on node-1 as %+v, want both read", c.Topology, data)
	}
}

func TestChecksWithoutACluster(t *testing.T) {
	c := model.New()
	c.SetPart("linstor", &linstor.State{})

	unread := bootstrapped(t)
	unread.Server, unread.Members, unread.MembersUnread = nil, map[string]model.Member{}, "no quorum"

	for name, check := range map[string]model.Check{
		"Synced": linstor.Synced, "Idle": linstor.Idle, "Agrees": linstor.Agrees, "ControllerAnswers": linstor.ControllerAnswers,
		"UseKnown": linstor.UseKnown, "SizesRead": linstor.SizesRead, "NoDrift": linstor.NoDrift, "Described": linstor.Described,
		"SatelliteOnline": linstor.SatelliteOnline("node-1"), "StagedMatchesController": linstor.StagedMatchesController("node-1"),
	} {
		err := check(c)
		if !errors.Is(err, model.ErrNoCluster) {
			t.Errorf("%s with no member answering returned %v, want ErrNoCluster", name, err)
		}

		err = check(unread)
		if !errors.Is(err, model.ErrMembersUnread) {
			t.Errorf("%s with the member list unread returned %v, want ErrMembersUnread", name, err)
		}
	}
}

func TestChecksOnTheRecordedModel(t *testing.T) {
	c := bootstrapped(t)

	checks := map[string]model.Check{
		"Synced": linstor.Synced, "Agrees": linstor.Agrees, "ControllerAnswers": linstor.ControllerAnswers,
		"Described": linstor.Described, "Described of the cluster": cluster.Described,
	}

	for member := range c.Members {
		checks["SatelliteOnline of "+member] = linstor.SatelliteOnline(member)
		checks["StagedMatchesController of "+member] = linstor.StagedMatchesController(member)
	}

	for name, check := range checks {
		err := check(c)
		if err != nil {
			t.Errorf("%s: %v, want it to hold", name, err)
		}
	}

	requireContains(t, linstor.Idle(c), "is in use on node-3")
}

func TestSynced(t *testing.T) {
	err := linstor.Synced(inSync(t))
	if err != nil {
		t.Fatalf("Synced on replicas in sync, the tie breaker's disk Diskless: %v", err)
	}

	for want, change := range map[string]func(s *linstor.State){
		offline:             func(s *linstor.State) { setConnection(s, "node-2", "OFFLINE") },
		"node-2 is UNKNOWN": func(s *linstor.State) { setConnection(s, "node-2", "UNKNOWN") },
		"app on node-1 is being deleted": func(s *linstor.State) {
			s.Resources[0].Replicas[0].Deleting = true
		},
		"app on node-2 has a disk Inconsistent": func(s *linstor.State) {
			s.Resources[0].Replicas[1].Disks = []string{"UpToDate", "Inconsistent"}
		},
		"app on node-2 has a disk with no state": func(s *linstor.State) {
			s.Resources[0].Replicas[1].Disks = []string{""}
		},
		"app's connection from node-1 to node-2 is Connecting": func(s *linstor.State) {
			s.Resources[0].Replicas[0].Connections["node-2"] = "Connecting"
		},
		"app's replication from node-1 to node-2 is SyncTarget": func(s *linstor.State) {
			s.Resources[0].Replicas[0].Replication["node-2"] = "SyncTarget"
		},
	} {
		err = linstor.Synced(changed(t, change))
		requireError(t, err, want)
		requireWontRecover(t, err, false)
	}

	err = linstor.Synced(changed(t, func(s *linstor.State) {
		s.Resources[0].Replicas[0].Connections["node-2"] = "StandAlone"
		s.Resources[1].Replicas[1].Disks = []string{"Outdated"}
	}))
	requireError(t, err, "app's connection from node-1 to node-2 is StandAlone, image on node-2 has a disk Outdated")
	requireWontRecover(t, err, true)
}

func TestSyncedOfALostDisk(t *testing.T) {
	lost := func(flagged bool) error {
		return linstor.Synced(changed(t, func(s *linstor.State) {
			s.Resources[0].Name = "app-res"
			s.Resources[0].Replicas[1].Disks = []string{"Diskless"}
			s.Resources[0].Replicas[1].Diskless = flagged
		}))
	}

	err := lost(false)
	requireError(t, err, "app-res on node-2 has lost its disk")
	requireWontRecover(t, err, false)

	err = lost(true)
	if err != nil {
		t.Fatalf("Synced on a replica that is diskless: %v", err)
	}
}

func TestSyncedOfADeletionThatWaits(t *testing.T) {
	err := linstor.Synced(changed(t, func(s *linstor.State) {
		setConnection(s, "node-2", "VERSION_MISMATCH")
		s.Resources[0].Name = "app-res"
		s.Resources[0].Replicas[1] = linstor.Replica{Node: "node-2", Disks: []string{""}, Deleting: true}
	}))
	requireError(t, err, "app-res on node-2 is being deleted")
	requireWontRecover(t, err, false)
}

func TestSyncedOfAMemberThatIsDown(t *testing.T) {
	err := linstor.Synced(memberDown(t))
	requireError(t, err, offline+", 4 connections to node-2 are down")
	requireWontRecover(t, err, false)

	err = linstor.Synced(memberDownAndGivenUp(t))
	requireError(t, err, offline+", app's connection from node-1 to node-2 is StandAlone, 3 connections to node-2 are down")
	requireWontRecover(t, err, true)

	c := memberDown(t)
	linstor.From(c).Resources = linstor.From(c).Resources[:1]
	linstor.From(c).Resources[0].Replicas = linstor.From(c).Resources[0].Replicas[:2]
	requireError(t, linstor.Synced(c), offline+", 1 connection to node-2 is down")
}

// A lost node stays in LINSTOR after its removal from the cluster. One that was never a member may only be rebooting, so a wait goes on.
func TestSyncedOfANodeThatIsNoMember(t *testing.T) {
	lost := func(connection string) *model.Cluster {
		c := memberDown(t)
		setConnection(linstor.From(c), "node-2", connection)
		delete(c.Members, "node-2")

		return c
	}

	err := linstor.Synced(lost("OFFLINE"))
	requireError(t, err, "node-2 is OFFLINE and no member of the cluster. If that is a node that is gone remove it with linstor node lost node-2, 4 connections to node-2 are down")
	requireWontRecover(t, err, false)

	for _, connection := range []string{"VERSION_MISMATCH", "UNKNOWN"} {
		err = linstor.Synced(lost(connection))
		requireContains(t, err, "node-2 is "+connection+" and no member of the cluster. If that is a node that is gone remove it with linstor node lost node-2")
		requireWontRecover(t, err, false)
	}

	// A node may be a satellite and no member, as one that joins is.
	c := inSync(t)
	delete(c.Members, "node-2")

	err = linstor.Synced(c)
	if err != nil {
		t.Fatalf("Synced with an online satellite that is no member: %v", err)
	}

	// A join waits for the satellite before the node is a member.
	err = linstor.SatelliteOnline("node-2")(lost("OFFLINE"))
	requireError(t, err, offline)
	requireWontRecover(t, err, false)
}

// LINSTOR says nothing of the satellite of a peer it doesn't list, so the link to it isn't summed up.
func TestSyncedOfAPeerThatIsNotListed(t *testing.T) {
	requireError(t, linstor.Synced(changed(t, func(s *linstor.State) {
		delete(s.Satellites, "node-3")
		s.Resources[0].Replicas[0].Connections["node-3"] = "Connecting"
	})), "LINSTOR doesn't list node-3. Run virga linstor setup, app's connection from node-1 to node-3 is Connecting")
}

// Observed from the recorded answers: node-3 booted a satellite of another version, and its peers have its copies at Connecting.
func TestSyncedWithASatelliteThatBootedAnotherVersion(t *testing.T) {
	ctl := serveController(t, recorded(t, "node-3-version-mismatch", "app"))
	c := formed(t, threeNodes(t), ctl.URL)
	observe(t, newTarget(t), c)

	requireError(t, linstor.Synced(c), strings.Join([]string{
		appResource + "'s connection from node-1 to node-3 is Connecting",
		appResource + "'s connection from node-2 to node-3 is Connecting",
		imageResource + "'s connection from node-1 to node-3 is Connecting",
		imageResource + "'s connection from node-2 to node-3 is Connecting",
	}, ", "))
}

// A satellite that still has to reboot: its DRBD runs on, and it gives no state of its own replicas.
func TestSyncedWithASatelliteStillToReboot(t *testing.T) {
	toReboot := func(change func(s *linstor.State)) *model.Cluster {
		return changed(t, func(s *linstor.State) {
			setConnection(s, "node-3", "VERSION_MISMATCH")

			for i := range s.Resources {
				s.Resources[i].Replicas[2] = linstor.Replica{Node: "node-3", Disks: []string{""}}
			}

			change(s)
		})
	}

	err := linstor.Synced(toReboot(func(*linstor.State) {}))
	if err != nil {
		t.Fatalf("Synced with node-3's peers connected to it: %v", err)
	}

	err = linstor.Synced(toReboot(func(s *linstor.State) {
		s.Resources[0].Replicas[0].Connections["node-3"] = "StandAlone"
		s.Resources[0].Replicas[1].Replication["node-3"] = "SyncSource"
	}))
	requireError(t, err, "app's connection from node-1 to node-3 is StandAlone, app's replication from node-2 to node-3 is SyncSource")
	requireWontRecover(t, err, true)
}

// The key being unset matters on a cluster that should have a controller.
func TestChecksNameTheSetupWhileTheKeyIsUnset(t *testing.T) {
	const notSetUp = "storage.linstor.controller_connection is unset, so LINSTOR isn't set up on this cluster. Bring the controller and run virga linstor setup"

	checks := map[string]model.Check{
		"Synced": linstor.Synced, "Idle": linstor.Idle, "UseKnown": linstor.UseKnown, "Agrees": linstor.Agrees,
		"SizesRead": linstor.SizesRead, "NoDrift": linstor.NoDrift,
	}

	// A section SettingsOf refuses is a section all the same.
	for section, want := range map[string]string{"": "", "{pool: remote, drives: [linstor]}": notSetUp, "{drives: [linstor]}": notSetUp} {
		c := changed(t, func(s *linstor.State) { *s = linstor.State{} })
		c.Topology = withSection(t, "data", section)

		for name, check := range checks {
			err := check(c)
			if want == "" && err != nil || want != "" && (err == nil || err.Error() != want) {
				t.Errorf("%s with the section %q returned %v, want %q", name, section, err, want)
			}
		}
	}
}

func TestSyncedNamesAMemberThatLINSTORDoesNotList(t *testing.T) {
	unlisted := func(s *linstor.State) { s.Satellites = map[string]linstor.Satellite{} }

	for _, tc := range []struct {
		listed []string
		names  string
	}{
		{nil, "node-1, node-2 and node-3"},
		{[]string{"node-3"}, "node-1 and node-2"},
		{[]string{"node-1", "node-3"}, "node-2"},
	} {
		err := linstor.Synced(changed(t, func(s *linstor.State) {
			unlisted(s)

			for _, node := range tc.listed {
				setConnection(s, node, "ONLINE")
			}
		}))
		requireError(t, err, "LINSTOR doesn't list "+tc.names+". Run virga linstor setup")
		requireWontRecover(t, err, true)
	}

	withDiskless := changed(t, func(s *linstor.State) { setConnection(s, "node-3", "ONLINE") })
	withDiskless.Topology = withSection(t, "data", "{pool: remote, drives: [linstor], diskless: [node-3]}")
	requireNoError(t, "with a diskless member that LINSTOR lists without a storage pool", linstor.Synced(withDiskless))

	requireError(t, linstor.Synced(unreadLists(t)), "the controller's lists weren't read: no route")

	withoutSection := changed(t, unlisted)
	withoutSection.Topology = withSection(t, "data", "")
	requireNoError(t, "without the section and with no node listed", linstor.Synced(withoutSection))
}

func TestSyncedWhenUnread(t *testing.T) {
	c := changed(t, func(s *linstor.State) { *s = linstor.State{Unread: "no route"} })

	for _, check := range []model.Check{linstor.Synced, linstor.Idle, linstor.UseKnown, linstor.Agrees, linstor.SizesRead, linstor.NoDrift, linstor.SatelliteOnline("node-1")} {
		requireError(t, check(c), "the controller's lists weren't read: no route")
	}
}

// booted is stateless for node-2 at VERSION_MISMATCH, which has the satellite staged and booted while the controller is another.
func booted(t *testing.T, staged, controller string) *model.Cluster {
	t.Helper()

	c := stateless(t, "node-2", "VERSION_MISMATCH")
	linstor.From(c).Controller.Version = controller
	linstor.From(c).Nodes["node-2"] = linstor.Node{Staged: staged}

	return c
}

func TestSatelliteOnline(t *testing.T) {
	check := linstor.SatelliteOnline("node-2")

	err := check(inSync(t))
	if err != nil {
		t.Fatalf("SatelliteOnline on an online satellite: %v", err)
	}

	for connection, want := range map[string]string{
		"VERSION_MISMATCH": "node-2 runs another satellite than the controller until it reboots",
		"OFFLINE":          offline,
		"CONNECTED":        "node-2 is CONNECTED",
	} {
		requireError(t, check(changed(t, func(s *linstor.State) { setConnection(s, "node-2", connection) })), want)
	}

	// After a power cut a member runs what it had staged, and another reboot changes nothing.
	for versions, want := range map[[2]string]string{
		{"1.36.0", "1.35.3"}: "node-2's satellite is 1.36.0 and the controller 1.35.3. Bring the controller to 1.36.0",
		{"1.9.3", "1.10.0"}:  "node-2's satellite is 1.9.3 and the controller 1.10.0. Bring node-2's satellite to 1.10.0",
		{"", "1.35.3"}:       "node-2 runs another satellite than the controller until it reboots",
	} {
		requireError(t, check(booted(t, versions[0], versions[1])), want)
	}

	requireError(t, check(changed(t, func(s *linstor.State) { s.Controller = linstor.Controller{} })), "storage.linstor.controller_connection is unset")
}

// A controller that still starts gives its lists later, so waiting helps.
func TestUnreadListsNameNoSetup(t *testing.T) {
	onlyLists := changed(t, func(s *linstor.State) { *s = linstor.State{Controller: s.Controller, Unread: "no route"} })
	everySatellite := checkOf(t, setupPlan(t, toSetUp(t, remote)).Posts(), satellitesName)

	for _, c := range []*model.Cluster{unreadLists(t), onlyLists} {
		for _, check := range []model.Check{linstor.Synced, linstor.SatelliteOnline("node-2"), everySatellite} {
			err := check(c)
			requireError(t, err, "the controller's lists weren't read: no route")
			requireWontRecover(t, err, false)
		}
	}
}

func TestSatelliteOnlineNamesTheSetup(t *testing.T) {
	check := linstor.SatelliteOnline("node-2")
	unlisted := func() *model.Cluster {
		return changed(t, func(s *linstor.State) { delete(s.Satellites, "node-2") })
	}

	err := check(unlisted())
	requireError(t, err, "LINSTOR doesn't list node-2. Run virga linstor setup")
	requireWontRecover(t, err, true)

	// The setup is for the members, and a join registers its node itself.
	joining := unlisted()
	delete(joining.Members, "node-2")

	withoutSection := unlisted()
	withoutSection.Topology = withSection(t, "data", "")

	for _, c := range []*model.Cluster{joining, withoutSection} {
		err = check(c)
		requireError(t, err, "LINSTOR has no node node-2")
		requireWontRecover(t, err, false)
	}
}

func TestIdle(t *testing.T) {
	err := linstor.Idle(inSync(t))
	if err != nil {
		t.Fatalf("Idle with no resource in use: %v", err)
	}

	err = linstor.Idle(changed(t, func(s *linstor.State) {
		s.Resources[0].Replicas[1] = replica("node-2", "UpToDate", true)
		s.Resources[1].Replicas[2].InUse = nil
		setConnection(s, "node-3", "VERSION_MISMATCH")
	}))
	requireError(t, err, "app is in use on node-2, Virga can't tell whether 1 replica on node-3 is in use while its satellite is VERSION_MISMATCH")
}

func TestIdleOfASatelliteWithoutState(t *testing.T) {
	err := linstor.Idle(stateless(t, "node-2", "VERSION_MISMATCH"))
	requireError(t, err, "Virga can't tell whether 2 replicas on node-2 are in use while its satellite is VERSION_MISMATCH")
	requireWontRecover(t, err, false)

	c := stateless(t, "node-3", "ONLINE")
	s := linstor.From(c)
	s.Resources = s.Resources[:1]
	delete(s.Satellites, "node-3")
	requireError(t, linstor.Idle(c), "Virga can't tell whether 1 replica on node-3 is in use while its satellite is not listed")
}

// rebootFirst is the refusal of the replicas on node-2, of which a satellite of another version gives no state.
func rebootFirst(replicas string) string {
	return "node-2's satellite is VERSION_MISMATCH and gives no state of its " + replicas + ". Reboot node-2 first with virga incusos reboot node-2 so it runs the controller's version"
}

func TestUseKnown(t *testing.T) {
	err := linstor.UseKnown(changed(t, func(s *linstor.State) { s.Resources[0].Replicas[1] = replica("node-2", "UpToDate", true) }))
	if err != nil {
		t.Fatalf("UseKnown with a replica known to be in use: %v", err)
	}

	err = linstor.UseKnown(stateless(t, "node-2", "VERSION_MISMATCH"))
	requireError(t, err, rebootFirst("2 replicas"))
	requireWontRecover(t, err, true)

	c := stateless(t, "node-2", "VERSION_MISMATCH")
	linstor.From(c).Resources = linstor.From(c).Resources[:1]
	requireError(t, linstor.UseKnown(c), rebootFirst("1 replica"))

	err = linstor.UseKnown(booted(t, "1.36.0", "1.35.3"))
	requireError(t, err, "node-2's satellite is VERSION_MISMATCH and gives no state of its 2 replicas. It is 1.36.0 and the controller 1.35.3. Bring the controller to 1.36.0")
	requireWontRecover(t, err, true)

	err = linstor.UseKnown(stateless(t, "node-2", "OFFLINE"))
	requireError(t, err, "Virga can't tell whether 2 replicas on node-2 are in use while its satellite is OFFLINE")
	requireWontRecover(t, err, false)
}

func TestAgrees(t *testing.T) {
	image := "images/" + linstor.From(inSync(t)).Resources[1].IncusName

	err := linstor.Agrees(inSync(t))
	if err != nil {
		t.Fatalf("Agrees on the same volumes and snapshot: %v", err)
	}

	err = linstor.Agrees(changed(t, func(s *linstor.State) { s.Incus = []string{} }))
	requireError(t, err, "Incus lacks containers/incus-volume-app, Incus lacks containers/incus-volume-app/s1, Incus lacks "+image)

	err = linstor.Agrees(changed(t, func(s *linstor.State) { s.Resources = s.Resources[2:] }))
	requireError(t, err, "LINSTOR lacks containers/incus-volume-app, LINSTOR lacks containers/incus-volume-app/s1, LINSTOR lacks "+image)

	err = linstor.Agrees(changed(t, func(s *linstor.State) { s.IncusUnread = "no route" }))
	requireError(t, err, "what Incus has in the LINSTOR pool wasn't read: no route")
}

func TestStagedMatchesController(t *testing.T) {
	check := linstor.StagedMatchesController("node-2")
	version := linstor.From(inSync(t)).Controller.Version

	// The satellite's service not being read says nothing of what is staged.
	err := check(changed(t, func(s *linstor.State) { s.Nodes["node-2"] = linstor.Node{Staged: version, Unread: "boom"} }))
	if err != nil {
		t.Fatalf("StagedMatchesController on the controller's version: %v", err)
	}

	for want, change := range map[string]func(s *linstor.State){
		"node-2 has satellite 1.34.0 staged while the controller is " + version: func(s *linstor.State) { s.Nodes["node-2"] = linstor.Node{Staged: "1.34.0"} },
		"node-2 has no satellite staged":                                        func(s *linstor.State) { s.Nodes["node-2"] = linstor.Node{} },
		"node-2's satellite wasn't read: no route":                              func(s *linstor.State) { s.Nodes["node-2"] = linstor.Node{Unread: "no route"} },
		"node-2 isn't in the model":                                             func(s *linstor.State) { delete(s.Nodes, "node-2") },
		"the controller wasn't read: no route":                                  func(s *linstor.State) { s.Controller = linstor.Controller{Connection: "x", Unread: "no route"} },
		"storage.linstor.controller_connection is unset":                        func(s *linstor.State) { s.Controller = linstor.Controller{} },
	} {
		err = check(changed(t, change))
		requireError(t, err, want)
		requireWontRecover(t, err, false)
	}
}

func TestControllerAnswers(t *testing.T) {
	// A node that is no member yet has no say.
	err := linstor.ControllerAnswers(changed(t, func(s *linstor.State) { s.Nodes["node-4"] = linstor.Node{Staged: "1.34.0"} }))
	if err != nil {
		t.Fatalf("ControllerAnswers on the members' version: %v", err)
	}

	// A wait's report names the member it waits for.
	err = linstor.ControllerAnswers(changed(t, func(s *linstor.State) { s.Nodes["node-2"] = linstor.Node{Unread: "no route"} }))
	requireError(t, err, "node-2's satellite wasn't read: no route")
	requireWontRecover(t, err, false)

	err = linstor.ControllerAnswers(changed(t, func(s *linstor.State) { s.Controller.Version = "1.34.0" }))
	requireError(t, err, strings.ReplaceAll("node-1 has satellite <v> staged while the controller is 1.34.0, node-2 has satellite <v> staged while the controller is 1.34.0, node-3 has satellite <v> staged while the controller is 1.34.0", "<v>", linstor.From(inSync(t)).Controller.Version))
	requireWontRecover(t, err, true)

	err = linstor.ControllerAnswers(changed(t, func(s *linstor.State) { s.Controller = linstor.Controller{Connection: "x", Unread: "no route"} }))
	requireError(t, err, "the controller wasn't read: no route")
	requireWontRecover(t, err, false)

	err = linstor.ControllerAnswers(changed(t, func(s *linstor.State) { s.Controller = linstor.Controller{} }))
	requireError(t, err, "storage.linstor.controller_connection is unset")
}

func TestReportsHaveNoCommaOfTheirOwn(t *testing.T) {
	lostDisk := changed(t, func(s *linstor.State) { s.Resources[0].Replicas[1].Disks = []string{"Diskless"} })
	deletion := changed(t, func(s *linstor.State) {
		setConnection(s, "node-2", "VERSION_MISMATCH")
		s.Resources[0].Replicas[1].Deleting = true
	})
	unread := changed(t, func(s *linstor.State) { s.Nodes["node-2"] = linstor.Node{Unread: "no route"} })
	older := changed(t, func(s *linstor.State) { s.Controller.Version = "1.34.0" })
	down := withVolume(t, linstor.VolumeDefinition{Exact: true, DevicesUnread: map[string]string{"node-1": "/sys/block/drbd1001/size is 0 because the device isn't up", "node-2": noContainer}})
	lost := memberDown(t)
	delete(lost.Members, "node-2")

	alone := withVolume(t, linstor.VolumeDefinition{Exact: true, Devices: map[string]int64{"node-1": 10485760}})
	connect(alone, "node-1", "node-2", "StandAlone")
	connect(alone, "node-1", "node-3", "Connecting")

	for _, tc := range []struct {
		check    model.Check
		c        *model.Cluster
		findings int
	}{
		{linstor.Synced, lostDisk, 1},
		{linstor.Synced, deletion, 1},
		{linstor.Synced, memberDown(t), 2},
		{linstor.Synced, memberDownAndGivenUp(t), 3},
		{linstor.Synced, lost, 2},
		{linstor.Idle, stateless(t, "node-2", "VERSION_MISMATCH"), 1},
		{linstor.UseKnown, stateless(t, "node-2", "VERSION_MISMATCH"), 1},
		{linstor.UseKnown, stateless(t, "node-2", "OFFLINE"), 1},
		{linstor.UseKnown, booted(t, "1.36.0", "1.35.3"), 1},
		{linstor.SatelliteOnline("node-2"), booted(t, "1.36.0", "1.35.3"), 1},
		{linstor.ControllerAnswers, unread, 1},
		{linstor.ControllerAnswers, older, 3},
		{linstor.SizesRead, down, 1},
		{linstor.SizesRead, alone, 1},
	} {
		err := tc.check(tc.c)
		if err == nil || len(strings.Split(err.Error(), ", ")) != tc.findings {
			t.Errorf("the check returned %v, want %d findings separated by commas", err, tc.findings)
		}
	}
}

// requireError fails the test unless err's text is want.
func requireError(t *testing.T, err error, want string) {
	t.Helper()

	if err == nil || err.Error() != want {
		t.Fatalf("the check returned %v, want %q", err, want)
	}
}
