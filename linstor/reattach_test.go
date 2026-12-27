package linstor_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"iter"
	"net"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"

	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/plan"
)

// behind is inSync with the app's replica on node-2 Outdated, which its peers node-1 and node-3 have the data and the majority for.
func behind(t *testing.T) *model.Cluster {
	t.Helper()

	return changed(t, func(s *linstor.State) { s.Resources[0].Replicas[1].Disks = []string{"Outdated"} })
}

// fourth gives the app a fourth copy, up to date on node-4 and connected to each of the three.
func fourth(s *linstor.State) {
	app := &s.Resources[0]
	copied := replica("node-4", "UpToDate", false)

	for _, r := range app.Replicas {
		r.Connections["node-4"], r.Replication["node-4"] = "Connected", "Established"
	}

	app.Replicas = append(app.Replicas, copied)
}

func TestReattachable(t *testing.T) {
	picked := []linstor.Reattach{{Resource: "app", Node: "node-2"}}

	for name, tc := range map[string]struct {
		change func(s *linstor.State, replicas []linstor.Replica) // replicas are the app's
		want   []linstor.Reattach
	}{
		"behind": {func(*linstor.State, []linstor.Replica) {}, picked},
		"behind with the peers' link given by one end": {func(s *linstor.State, replicas []linstor.Replica) {
			setConnection(s, "node-3", "VERSION_MISMATCH")
			replicas[2] = linstor.Replica{Node: "node-3", Diskless: true, Disks: []string{""}}
		}, picked},
		"up to date":   {func(_ *linstor.State, replicas []linstor.Replica) { replicas[1].Disks = []string{"UpToDate"} }, nil},
		"without disk": {func(_ *linstor.State, replicas []linstor.Replica) { replicas[1].Disks = []string{"Diskless"} }, nil},
		"in use":       {func(_ *linstor.State, replicas []linstor.Replica) { *replicas[1].InUse = true }, nil},
		"use unknown":  {func(_ *linstor.State, replicas []linstor.Replica) { replicas[1].InUse = nil }, nil},
		"being deleted": {func(_ *linstor.State, replicas []linstor.Replica) {
			replicas[1].Deleting = true
		}, nil},
		"syncing without a percentage": {func(_ *linstor.State, replicas []linstor.Replica) {
			replicas[1].Disks, replicas[1].Replication["node-1"] = []string{"Inconsistent"}, "SyncTarget"
		}, nil},
		"syncing with one of two percentages": {func(_ *linstor.State, replicas []linstor.Replica) {
			replicas[1].Disks, replicas[1].Replication["node-1"] = []string{"SyncTarget(0.04%)", "Inconsistent"}, "SyncTarget"
		}, nil},
		"syncing with a percentage": {func(_ *linstor.State, replicas []linstor.Replica) {
			replicas[1].Disks, replicas[1].Replication["node-1"] = []string{"UpToDate", "SyncTarget(0.04%)"}, "SyncTarget"
		}, picked},
		"syncing, paused with one peer and silent with the other": {func(_ *linstor.State, replicas []linstor.Replica) {
			replicas[1].Disks = []string{"SyncTarget(0.04%)"}
			replicas[1].Replication = map[string]string{"node-1": "PausedSyncT"}
			replicas[2].Diskless, replicas[2].Disks = false, []string{"UpToDate"}
		}, picked},
		"paused": {func(_ *linstor.State, replicas []linstor.Replica) {
			replicas[1].Disks, replicas[1].Replication["node-1"] = []string{"Inconsistent"}, "PausedSyncT"
		}, picked},
		"syncing on three copies without its replication": {func(s *linstor.State, replicas []linstor.Replica) {
			setConnection(s, "node-1", "VERSION_MISMATCH")
			replicas[0].Disks = []string{""}
			replicas[1].Disks, replicas[1].Replication = []string{"SyncTarget(75.23%)"}, nil
			replicas[2].Diskless, replicas[2].Disks = false, []string{"UpToDate"}
		}, picked},
		"syncing and in use": {func(_ *linstor.State, replicas []linstor.Replica) {
			replicas[1].Disks, *replicas[1].InUse = []string{"SyncTarget(0.04%)"}, true
		}, nil},
		"on another version": {func(s *linstor.State, _ []linstor.Replica) { setConnection(s, "node-2", "VERSION_MISMATCH") }, nil},
		"of two copies without a tie breaker": {func(s *linstor.State, _ []linstor.Replica) {
			s.Resources[0].Replicas = s.Resources[0].Replicas[:2]
		}, nil},
		"of four copies": {func(s *linstor.State, _ []linstor.Replica) { fourth(s) }, picked},
		"of four copies with a link down": {func(s *linstor.State, replicas []linstor.Replica) {
			fourth(s)
			replicas[2].Connections["node-4"] = "Connecting"
		}, nil},
		"two behind of three": {func(_ *linstor.State, replicas []linstor.Replica) {
			replicas[2].Diskless, replicas[2].Disks = false, []string{"Outdated"}
		}, picked},
		"peers without a link": {func(_ *linstor.State, replicas []linstor.Replica) {
			replicas[0].Connections["node-3"] = "Connecting"
		}, nil},
		"no peer up to date": {func(_ *linstor.State, replicas []linstor.Replica) { replicas[0].Disks = []string{"Outdated"} }, nil},
	} {
		t.Run(name, func(t *testing.T) {
			s := linstor.From(behind(t))
			tc.change(s, s.Resources[0].Replicas)

			got := linstor.Reattachable(s, "")
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("Reattachable() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// orders yields every order of replicas.
func orders(replicas []linstor.Replica) iter.Seq[[]linstor.Replica] {
	return func(yield func([]linstor.Replica) bool) {
		if len(replicas) == 0 {
			yield(nil)

			return
		}

		for i, first := range replicas {
			for rest := range orders(slices.Delete(slices.Clone(replicas), i, i+1)) {
				if !yield(append([]linstor.Replica{first}, rest...)) {
					return
				}
			}
		}
	}
}

// linkedReplica is an unused replica on node with disk that is connected to peers.
func linkedReplica(node, disk string, peers ...string) linstor.Replica {
	r := replica(node, disk, false)
	r.Connections = map[string]string{}

	for _, peer := range peers {
		r.Connections[peer] = "Connected"
	}

	return r
}

// appOf is what the controller lists with the app's replicas alone, every node's satellite online.
func appOf(replicas []linstor.Replica) *linstor.State {
	s := &linstor.State{Satellites: map[string]linstor.Satellite{}, Resources: []linstor.Resource{{Name: "app", Replicas: replicas}}}
	for _, r := range replicas {
		setConnection(s, r.Node, "ONLINE")
	}

	return s
}

// Of the five peers of node-1's replica node-2 is up to date and linked to each, node-3 to node-2 alone, and the last three to each other.
func TestSparedByTheLargestGroup(t *testing.T) {
	picked := []linstor.Reattach{{Resource: "app", Node: "node-1"}}

	for name, tc := range map[string]struct {
		change func(peers []linstor.Replica)
		want   []linstor.Reattach
	}{
		"four of six":  {func([]linstor.Replica) {}, picked},
		"three of six": {func(peers []linstor.Replica) { peers[4].Connections["node-5"] = "Connecting" }, nil},
		"four of six, the data on the other": {func(peers []linstor.Replica) {
			peers[0].Disks = []string{""}
			peers[1].Diskless, peers[1].Disks = false, []string{"UpToDate"}
			peers[2].Diskless, peers[2].Disks = false, []string{""}
		}, nil},
		"four of six, the data on one without a disk": {func(peers []linstor.Replica) {
			peers[0].Diskless = true
			peers[2].Diskless, peers[2].Disks = false, []string{""}
		}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			peers := []linstor.Replica{
				linkedReplica("node-2", "UpToDate"),
				linkedReplica("node-3", "Diskless", "node-2"),
				linkedReplica("node-4", "Diskless", "node-2"),
				linkedReplica("node-5", "Diskless", "node-2", "node-4"),
				linkedReplica("node-6", "Diskless", "node-2", "node-4", "node-5"),
			}

			tc.change(peers)

			for order := range orders(peers) {
				got := linstor.Reattachable(appOf(append(order, linkedReplica("node-1", "Outdated"))), "")
				if !reflect.DeepEqual(got, tc.want) {
					t.Fatalf("Reattachable() = %+v, want %+v, with the peers in the order %+v", got, tc.want, order)
				}
			}
		})
	}
}

// DRBD counts the replicas with a disk, and those without one only when exactly half of the others are reached.
func TestReattachableKeepsTheQuorum(t *testing.T) {
	// Three copies with node-3's cut off, and the app on node-4.
	cutOff := func(change func(third *linstor.Replica)) []linstor.Replica {
		replicas := []linstor.Replica{
			linkedReplica("node-1", "Outdated", "node-2", "node-4", "node-5"),
			linkedReplica("node-2", "UpToDate", "node-4", "node-5"),
			linkedReplica("node-3", "UpToDate"),
			linkedReplica("node-4", "Diskless", "node-5"),
			linkedReplica("node-5", "Diskless"),
		}

		*replicas[3].InUse = true

		change(&replicas[2])

		return replicas
	}

	// Four copies and a tie breaker, with node-2 linked to node-1 and node-3 alone.
	aside := func(inUse *bool) []linstor.Replica {
		replicas := []linstor.Replica{
			linkedReplica("node-1", "Outdated", "node-2", "node-3", "node-4", "node-5"),
			linkedReplica("node-2", "UpToDate", "node-3"),
			linkedReplica("node-3", "UpToDate", "node-4", "node-5"),
			linkedReplica("node-4", "Outdated", "node-5"),
			linkedReplica("node-5", "Diskless"),
		}

		replicas[1].InUse = inUse

		return replicas
	}

	deleting := []linstor.Replica{
		linkedReplica("node-1", "Outdated", "node-2", "node-3", "node-4"),
		linkedReplica("node-2", "UpToDate", "node-3", "node-4"),
		linkedReplica("node-3", "UpToDate", "node-4"),
		linkedReplica("node-4", "UpToDate"),
	}

	deleting[3].Deleting = true

	for name, tc := range map[string]struct {
		replicas []linstor.Replica
		want     string // the node whose replica is picked
	}{
		"one of three disks, the third lost": {cutOff(func(third *linstor.Replica) { third.InUse, third.Disks = nil, []string{""} }), ""},
		"one of three disks":                 {cutOff(func(*linstor.Replica) {}), ""},
		"two of three disks but not half of all": {[]linstor.Replica{
			linkedReplica("node-1", "Outdated", "node-2", "node-3"),
			linkedReplica("node-2", "UpToDate", "node-3"),
			linkedReplica("node-3", "UpToDate"),
			linkedReplica("node-4", "Diskless"),
			linkedReplica("node-5", "Diskless"),
			linkedReplica("node-6", "Diskless"),
		}, ""},
		"the peer in use outside the group":       {aside(new(true)), "node-4"},
		"a peer of unknown use outside the group": {aside(nil), "node-4"},
		"an unused peer outside the group":        {aside(new(bool)), "node-1"},
		"two of four, the third being deleted":    {deleting, ""},
	} {
		t.Run(name, func(t *testing.T) {
			var want []linstor.Reattach
			if tc.want != "" {
				want = []linstor.Reattach{{Resource: "app", Node: tc.want}}
			}

			got := linstor.Reattachable(appOf(tc.replicas), "")
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("Reattachable() = %+v, want %+v", got, want)
			}
		})
	}
}

// recordedBehind are the recorded answers with the replicas on node-2 behind and unused.
func recordedBehind(t *testing.T) map[string][]byte {
	t.Helper()

	const list = "/v1/view/resources"

	var views []json.RawMessage

	answers := recorded(t, "app")

	err := json.Unmarshal(answers[list], &views)
	if err != nil {
		t.Fatal(err)
	}

	for i, v := range views {
		if bytes.Contains(v, []byte(`"node_name": "node-2"`)) {
			v = bytes.ReplaceAll(v, []byte(`"disk_state": "UpToDate"`), []byte(`"disk_state": "Outdated"`))
			views[i] = bytes.ReplaceAll(v, []byte(`"in_use": true`), []byte(`"in_use": false`))
		}
	}

	answers[list], err = json.Marshal(views)
	if err != nil {
		t.Fatal(err)
	}

	return answers
}

// toReattach is a model of the cluster whose controller is ctl with the replicas of both its volumes on node-2 behind and unused, and an action on it.
func toReattach(t *testing.T, ctl *controller) (*model.Cluster, *plan.Action) {
	t.Helper()

	c := observed(t, ctl.URL)
	for _, r := range linstor.From(c).Resources {
		r.Replicas[1].Disks, r.Replicas[1].InUse = []string{"Outdated"}, new(bool)
	}

	return c, actionOn(t, c)
}

// actionOn is an action whose run observed c last.
func actionOn(t *testing.T, c *model.Cluster) *plan.Action {
	t.Helper()

	target := newTarget(t)
	target.Earlier = c

	return &plan.Action{Target: target, Say: func(string) {}}
}

// reattached are the requests that re-attach the replicas of resources on node.
func reattached(node string, resources ...string) []string {
	var requests []string

	for _, r := range resources {
		path := "POST /v1/resource-definitions/" + r + "/resources/" + node + "/"
		requests = append(requests, path+"deactivate ", path+"activate ")
	}

	return requests
}

func TestReattach(t *testing.T) {
	ctl := serveController(t, recorded(t, "app"))
	c, a := toReattach(t, ctl)

	var said []string

	a.Say = func(text string) { said = append(said, text) }

	fixed, err := linstor.ReattachRemedy("").Do(t.Context(), a, c)
	if !fixed || err != nil {
		t.Fatalf("Do = %t, %v, want both replicas re-attached", fixed, err)
	}

	requireNames(t, "changes", ctl.asked(), reattached("node-2", appResource, imageResource))
	requireNames(t, "lines said", said, []string{"re-attach containers/incus-volume-app on node-2", "re-attach images/incus-volume-" + fingerprint + " on node-2"})

	for name, live := range map[string]*model.Cluster{"with nothing behind": observed(t, ctl.URL), "without a model": nil} {
		fixed, err := linstor.ReattachRemedy("").Do(t.Context(), a, live)
		if fixed || err != nil || len(ctl.asked()) != 4 {
			t.Fatalf("Do %s = %t, %v after %q, want nothing done", name, fixed, err, ctl.asked())
		}
	}
}

// LINSTOR takes a replica for inactive before its satellite acts, so a deactivation that fails can leave it down.
func TestReattachThatFails(t *testing.T) {
	const (
		down     = appResource + " on node-2 may be down: "
		activate = ". Run linstor resource activate node-2 " + appResource + " where the controller runs"
		stays    = appResource + " on node-2 may not have been re-attached: "
	)

	for name, tc := range map[string]struct {
		refused       string // what the path of a refused request ends in
		fixed         bool
		start, end    string // of the failure
		withoutVolume bool   // LINSTOR has the volume no more
	}{
		"the activation":   {refused: "/activate", fixed: true, start: down, end: activate},
		"the deactivation": {refused: "/deactivate", start: stays, end: "'Not authorized'"},
		"both":             {refused: "activate", start: down, end: activate},
		"a volume gone":    {refused: "/none", start: stays, end: "404 Not Found", withoutVolume: true},
	} {
		t.Run(name, func(t *testing.T) {
			answers := recorded(t, "app")
			ctl := serveController(t, answers)
			ctl.refusal, ctl.refused = "Not authorized", tc.refused
			c, a := toReattach(t, ctl)

			if tc.withoutVolume {
				answers["/v1/resource-definitions?with_volume_definitions=true"] = []byte("[]")
			}

			fixed, err := linstor.ReattachRemedy("").Do(t.Context(), a, c)
			requireNames(t, "changes", ctl.asked(), reattached("node-2", appResource))

			if fixed != tc.fixed || !plan.IsFinal(err) || !strings.HasPrefix(err.Error(), tc.start) || !strings.HasSuffix(err.Error(), tc.end) || strings.Contains(err.Error(), "\n") {
				t.Fatalf("Do = %t, %v, want %t and a final failure on one line from %q to %q", fixed, err, tc.fixed, tc.start, tc.end)
			}
		})
	}
}

// losing sends every request, and loses the answer to one whose path ends in suffix.
type losing struct {
	http.RoundTripper

	suffix string
}

func (l losing) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := l.RoundTripper.RoundTrip(r)
	if err != nil || !strings.HasSuffix(r.URL.Path, l.suffix) {
		return resp, err
	}

	resp.Body.Close()

	return nil, io.ErrUnexpectedEOF
}

// undialed makes no connection for a request whose path ends in suffix.
type undialed struct {
	http.RoundTripper

	suffix string
}

func (u undialed) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.HasSuffix(r.URL.Path, u.suffix) {
		return nil, &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
	}

	return u.RoundTripper.RoundTrip(r)
}

func TestReattachWithoutAnAnswer(t *testing.T) {
	for name, tc := range map[string]struct {
		lost  string // what the paths whose answer is lost end in
		asked []string
		final bool
		start string // of the failure
	}{
		"to the deactivations":      {"/deactivate", reattached("node-2", appResource, imageResource), false, appResource + " on node-2 may not have been re-attached: "},
		"to the activation as well": {"activate", reattached("node-2", appResource), true, appResource + " on node-2 may be down: "},
	} {
		t.Run(name, func(t *testing.T) {
			ctl := serveController(t, recordedBehind(t))
			c, a := toReattach(t, ctl)
			a.Target.Wrap = func(next http.RoundTripper) http.RoundTripper { return losing{RoundTripper: next, suffix: tc.lost} }

			fixed, err := linstor.ReattachRemedy("").Do(t.Context(), a, c)
			requireNames(t, "changes", ctl.asked(), tc.asked)

			if !fixed || err == nil || plan.IsFinal(err) != tc.final || !strings.HasPrefix(err.Error(), tc.start) {
				t.Fatalf("Do = %t, %v, want the request that was sent to count as a fix and a failure from %q, final: %t", fixed, err, tc.start, tc.final)
			}
		})
	}
}

// The lists can be out of date after a request without an answer, so the next replica is looked at again before it is touched.
func TestAReattachGoesOnAfterNoAnswer(t *testing.T) {
	const (
		deactivation = appResource + "/resources/node-2/deactivate"
		lists        = "/v1/view/resources"
		first        = appResource + " on node-2 may not have been re-attached: "
	)

	for name, tc := range map[string]struct {
		answers  map[string][]byte
		lost     string // what the path of the request without an answer ends in
		undialed string // and of the one without a connection
		asked    []string
		parts    []string // of the failure, none for no failure
	}{
		"the next still behind":        {recordedBehind(t), deactivation, "/none", reattached("node-2", appResource, imageResource), []string{first}},
		"the next in sync by then":     {recorded(t, "app"), deactivation, "/none", reattached("node-2", appResource), []string{first}},
		"the lists not read":           {recordedBehind(t), deactivation, lists, reattached("node-2", appResource), []string{first, imageResource + " on node-2 wasn't re-attached: the controller's lists weren't read: ", "connection refused"}},
		"no answer lost, nothing read": {recorded(t, "app"), "/none", lists, reattached("node-2", appResource, imageResource), nil},
	} {
		t.Run(name, func(t *testing.T) {
			ctl := serveController(t, tc.answers)
			c, a := toReattach(t, ctl)
			a.Target.Wrap = func(next http.RoundTripper) http.RoundTripper {
				return losing{RoundTripper: undialed{RoundTripper: next, suffix: tc.undialed}, suffix: tc.lost}
			}

			fixed, err := linstor.ReattachRemedy("").Do(t.Context(), a, c)
			requireNames(t, "changes", ctl.asked(), tc.asked)

			if !fixed || (err == nil) != (tc.parts == nil) || plan.IsFinal(err) {
				t.Fatalf("Do = %t, %v, want a fix and a failure with %q that isn't final", fixed, err, tc.parts)
			}

			requireContains(t, err, tc.parts...)

			if len(tc.parts) == 1 && strings.Contains(err.Error(), imageResource) {
				t.Fatalf("Do = %v, want the first replica's failure alone", err)
			}
		})
	}
}

func TestAReattachThatLeavesAReplicaDownStops(t *testing.T) {
	const (
		app   = appResource + "/resources/node-2/"
		image = imageResource + "/resources/node-2/"
		down  = " on node-2 may be down: "
	)

	for name, tc := range map[string]struct {
		lost, undialed string // what the path of a request without an answer and of one without a connection end in
		asked          []string
		start          string // of the failure
		left           string // the resource whose replica may be down
	}{
		"no answer to the activation":             {app + "activate", "/none", reattached("node-2", appResource), appResource + down, appResource},
		"the activation not dialed":               {"/none", app + "activate", reattached("node-2", appResource)[:1], appResource + down, appResource},
		"the second after no answer to the first": {app + "deactivate", image + "activate", reattached("node-2", appResource, imageResource)[:3], appResource + " on node-2 may not have been re-attached: ", imageResource},
	} {
		t.Run(name, func(t *testing.T) {
			ctl := serveController(t, recordedBehind(t))
			c, a := toReattach(t, ctl)
			a.Target.Wrap = func(next http.RoundTripper) http.RoundTripper {
				return losing{RoundTripper: undialed{RoundTripper: next, suffix: tc.undialed}, suffix: tc.lost}
			}

			fixed, err := linstor.ReattachRemedy("").Do(t.Context(), a, c)
			requireNames(t, "changes", ctl.asked(), tc.asked)

			end := ". Run linstor resource activate node-2 " + tc.left + " where the controller runs"
			if !fixed || !plan.IsFinal(err) || !strings.HasPrefix(err.Error(), tc.start) || !strings.Contains(err.Error(), tc.left+down) || !strings.HasSuffix(err.Error(), end) || strings.Contains(err.Error(), "\n") {
				t.Fatalf("Do = %t, %v, want a fix and a final failure on one line from %q to %q", fixed, err, tc.start, end)
			}
		})
	}
}

func TestNothingWasSent(t *testing.T) {
	ctl := serveController(t, recorded(t, "app"))
	c, a := toReattach(t, ctl)
	ctl.Close()

	var said []string

	a.Say = func(text string) { said = append(said, text) }

	fixed, err := linstor.ReattachRemedy("").Do(t.Context(), a, c)
	requireNames(t, "lines said", said, []string{"re-attach containers/incus-volume-app on node-2"})

	if fixed || err == nil || plan.IsFinal(err) || !strings.HasSuffix(err.Error(), ", so nothing was sent to it") || strings.Contains(err.Error(), "linstor resource activate") || strings.Contains(err.Error(), "\n") {
		t.Fatalf("Do = %t, %v, want no fix and a failure on one line that says so and isn't final", fixed, err)
	}
}

// Nothing was taken down, so the remedy ends as no fix and gets another turn.
func TestReattachWhoseDeactivationIsNotDialed(t *testing.T) {
	ctl := serveController(t, recorded(t, "app"))
	c, a := toReattach(t, ctl)
	a.Target.Wrap = func(next http.RoundTripper) http.RoundTripper {
		return undialed{RoundTripper: next, suffix: "/deactivate"}
	}

	fixed, err := linstor.ReattachRemedy("").Do(t.Context(), a, c)
	requireNames(t, "changes", ctl.asked(), reattached("node-2", appResource)[1:])

	if fixed || err == nil || plan.IsFinal(err) || !strings.HasPrefix(err.Error(), appResource+" on node-2 may not have been re-attached: ") {
		t.Fatalf("Do = %t, %v, want no fix and a failure that isn't final", fixed, err)
	}
}

// interrupting cancels the run as the first deactivation goes out, which then gets no answer.
type interrupting struct {
	http.RoundTripper

	cancel context.CancelFunc
}

func (i interrupting) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := i.RoundTripper.RoundTrip(r)
	if err != nil || !strings.HasSuffix(r.URL.Path, "/deactivate") {
		return resp, err
	}

	resp.Body.Close()
	i.cancel()

	return nil, context.Canceled
}

func TestReattachThatIsInterrupted(t *testing.T) {
	ctl := serveController(t, recorded(t, "app"))
	c, a := toReattach(t, ctl)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	a.Target.Wrap = func(next http.RoundTripper) http.RoundTripper {
		return interrupting{RoundTripper: next, cancel: cancel}
	}

	_, err := linstor.ReattachRemedy("").Do(ctx, a, c)
	if err == nil || plan.IsFinal(err) {
		t.Fatalf("Do = %v, want the interrupt", err)
	}

	requireNames(t, "changes", ctl.asked(), reattached("node-2", appResource))
}
