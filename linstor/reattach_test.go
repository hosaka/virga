package linstor_test

import (
	"context"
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
		"syncing": {func(_ *linstor.State, replicas []linstor.Replica) {
			replicas[1].Disks, replicas[1].Replication["node-1"] = []string{"Inconsistent"}, "SyncTarget"
		}, nil},
		"on another version": {func(s *linstor.State, _ []linstor.Replica) { setConnection(s, "node-2", "VERSION_MISMATCH") }, nil},
		"one peer alone": {func(s *linstor.State, _ []linstor.Replica) {
			s.Resources[0].Replicas = s.Resources[0].Replicas[:2]
		}, nil},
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

func TestReattachThatFails(t *testing.T) {
	const down = "Run linstor resource activate node-2 " + appResource + " where the controller runs"

	for refused, want := range map[string]struct {
		asked []string
		parts []string
	}{
		"/activate":   {reattached(appResource), []string{"Not authorized", down}},
		"/deactivate": {reattached(appResource)[:1], []string{"wasn't deactivated", "Not authorized"}},
	} {
		ctl := serveController(t, recorded(t, "app"))
		ctl.refusal, ctl.refused = "Not authorized", refused
		c, a := toReattach(t, ctl)

		fixed, err := linstor.ReattachRemedy.Do(t.Context(), a, c)
		requireContains(t, err, want.parts...)
		requireNames(t, "changes", ctl.asked(), want.asked)

		if fixed || !plan.IsFinal(err) || refused == "/deactivate" && strings.Contains(err.Error(), down) {
			t.Fatalf("Do with %s refused = %t, %v, want a final failure that says to activate only what is down", refused, fixed, err)
		}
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
