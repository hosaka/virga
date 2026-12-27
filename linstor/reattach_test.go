package linstor_test

import (
	"context"
	"io"
	"net/http"
	"reflect"
	"strings"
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

			got := linstor.Reattachable(s)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("Reattachable() = %+v, want %+v", got, tc.want)
			}
		})
	}
}

// toReattach is a model of the cluster whose controller is ctl with the replicas of both its volumes on node-2 behind and unused, and an action on it.
func toReattach(t *testing.T, ctl *controller) (*model.Cluster, *plan.Action) {
	t.Helper()

	c := observed(t, ctl.URL)
	for _, r := range linstor.From(c).Resources {
		r.Replicas[1].Disks, r.Replicas[1].InUse = []string{"Outdated"}, new(bool)
	}

	target := newTarget(t)
	target.Earlier = c

	return c, &plan.Action{Target: target, Say: func(string) {}}
}

// reattached are the requests that re-attach the replicas of resources on node-2.
func reattached(resources ...string) []string {
	var requests []string

	for _, r := range resources {
		path := "POST /v1/resource-definitions/" + r + "/resources/node-2/"
		requests = append(requests, path+"deactivate ", path+"activate ")
	}

	return requests
}

func TestReattach(t *testing.T) {
	ctl := serveController(t, recorded(t, "app"))
	c, a := toReattach(t, ctl)

	var said []string

	a.Say = func(text string) { said = append(said, text) }

	fixed, err := linstor.ReattachRemedy.Do(t.Context(), a, c)
	if !fixed || err != nil {
		t.Fatalf("Do = %t, %v, want both replicas re-attached", fixed, err)
	}

	requireNames(t, "changes", ctl.asked(), reattached(appResource, imageResource))
	requireNames(t, "lines said", said, []string{"re-attach containers/incus-volume-app on node-2", "re-attach images/incus-volume-" + fingerprint + " on node-2"})

	for name, live := range map[string]*model.Cluster{"with nothing behind": observed(t, ctl.URL), "without a model": nil} {
		fixed, err := linstor.ReattachRemedy.Do(t.Context(), a, live)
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

			fixed, err := linstor.ReattachRemedy.Do(t.Context(), a, c)
			requireNames(t, "changes", ctl.asked(), reattached(appResource))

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

func TestReattachWithoutAnAnswer(t *testing.T) {
	for name, tc := range map[string]struct {
		lost  string // what the paths whose answer is lost end in
		final bool
		start string // of the failure
	}{
		"to the deactivation":       {"/deactivate", false, appResource + " on node-2 may not have been re-attached: "},
		"to the activation as well": {"activate", true, appResource + " on node-2 may be down: "},
	} {
		t.Run(name, func(t *testing.T) {
			ctl := serveController(t, recorded(t, "app"))
			c, a := toReattach(t, ctl)
			a.Target.Wrap = func(next http.RoundTripper) http.RoundTripper { return losing{RoundTripper: next, suffix: tc.lost} }

			fixed, err := linstor.ReattachRemedy.Do(t.Context(), a, c)
			requireNames(t, "changes", ctl.asked(), reattached(appResource))

			if !fixed || err == nil || plan.IsFinal(err) != tc.final || !strings.HasPrefix(err.Error(), tc.start) {
				t.Fatalf("Do = %t, %v, want the request that was sent to count as a fix and a failure from %q, final: %t", fixed, err, tc.start, tc.final)
			}
		})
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

	_, err := linstor.ReattachRemedy.Do(ctx, a, c)
	if err == nil || plan.IsFinal(err) {
		t.Fatalf("Do = %v, want the interrupt", err)
	}

	requireNames(t, "changes", ctl.asked(), reattached(appResource))
}
