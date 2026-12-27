package linstor_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/linstor"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/runtime"
)

// replay is a cluster that is observed as each of models, one after the other and the last of them from then on.
type replay struct {
	models []*model.Cluster
	looks  int
}

func (r *replay) now() *model.Cluster {
	return r.models[min(r.looks, len(r.models)-1)]
}

// replayedNodes is the incusos module with its part, what the provider offers included, from a replay.
type replayedNodes struct {
	incusos.Module

	from *replay
}

func (r replayedNodes) Observe(context.Context, *module.Target, *model.Cluster, json.RawMessage) (any, error) {
	return incusos.From(r.from.now()), nil
}

// replayedLINSTOR is the module with its part from a replay, which goes on to its next model, as this part is the last to be read.
type replayedLINSTOR struct {
	linstor.Module

	from *replay
}

func (r replayedLINSTOR) Observe(context.Context, *module.Target, *model.Cluster, json.RawMessage) (any, error) {
	part := linstor.From(r.from.now())
	r.from.looks++

	return part, nil
}

// replayedUpdate plans as virga incusos update and reads no provider's index, since the replayed parts have the offers.
var replayedUpdate = op.New(op.Spec[incusos.UpdateArgs]{
	Name:        "update",
	Summary:     "Update the replayed cluster",
	Description: "Update the replayed cluster.",
	TakesPart:   incusos.Update.TakesPart,
	Plan:        func(p *plan.Plan, c *model.Cluster, a incusos.UpdateArgs) { incusos.Update.With(a).Plan(p, c) },
})

// ended is how a run of an update ended.
type ended struct {
	out   string
	err   error
	looks int // how often the cluster was observed
	took  time.Duration
}

// runUpdate runs q as an update with a on a cluster observed as each of models, and ends it once it printed until, unless that is "".
func runUpdate(t *testing.T, q runtime.Request, a incusos.UpdateArgs, until string, models ...*model.Cluster) ended {
	t.Helper()

	nodes, target := threeNodes(t), newTarget(t)
	target.ID, target.Addresses = "env:test:1", map[string]string{}

	var members []api.ClusterMember

	for i, n := range nodes {
		name := fmt.Sprintf("node-%d", i+1)
		target.Addresses[name] = n.Addr()
		members = append(members, api.ClusterMember{ServerName: name, URL: n.URL(), Status: "Online"})
	}

	for i, n := range nodes {
		// A command's client trusts the cluster by its certificate.
		s := server(fmt.Sprintf("node-%d", i+1), nil)
		s.Environment.Certificate = n.Certificate()

		n.Handle("/1.0", s)
		n.Handle("/1.0/cluster/members", members)
		n.Handle("/1.0/instances", []api.Instance{})
		n.Handle("/1.0/certificates", []api.Certificate{})
		n.Handle("/1.0/storage-pools", []api.StoragePool{})
	}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var out bytes.Buffer

	from := &replay{models: models}

	r, err := runtime.Start(runtime.Options{StateDir: t.TempDir(), Out: printed(func(p []byte) {
		out.Write(p)

		if until != "" && strings.Contains(string(p), until) {
			cancel()
		}
	}), Target: target, Modules: []module.Module{replayedNodes{from: from}, cluster.Module{}, replayedLINSTOR{from: from}}})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	q.Name, q.Intent = "incusos.update", replayedUpdate.With(a)
	began := time.Now()
	err = r.Operate(ctx, q)
	took := time.Since(began)

	return ended{out: out.String(), err: errors.Join(err, r.Close()), looks: from.looks, took: took}
}

// printed is a writer that hands on what it is given.
type printed func(p []byte)

func (w printed) Write(p []byte) (int, error) {
	w(p)

	return len(p), nil
}

// linesOf are the lines of out that begin with prefix, without it.
func linesOf(out, prefix string) []string {
	var found []string

	for line := range strings.Lines(out) {
		rest, ok := strings.CutPrefix(strings.TrimSuffix(line, "\n"), prefix)
		if ok {
			found = append(found, rest)
		}
	}

	return found
}

// asRead is c with node-2's satellite as connection, and with the controller's lists unread for "".
func asRead(c *model.Cluster, connection string) *model.Cluster {
	if connection == "" {
		return silent(c)
	}

	setConnection(linstor.From(c), "node-2", connection)

	return c
}

// The refusals of an update planned with node-2's satellite OFFLINE.
const (
	stillAway = "whether node-2 has to reboot for its satellite isn't known, it is OFFLINE. Bring the satellite back"
	nowBehind = "node-2 has to reboot, which this update was planned without: node-2 runs another satellite than the controller until it reboots"
)

// works are what an update has to do beside a member it can't tell of.
var works = map[string]func(c *model.Cluster) *model.Cluster{
	"nothing to do":    func(c *model.Cluster) *model.Cluster { return c },
	"node-1 to reboot": toRoll,
}

func TestAnUpdateLooksAgain(t *testing.T) {
	const notJudged = "not judged, it waits on the gate " + syncName

	for name, tc := range map[string]struct {
		planned, now string              // node-2's satellite as asRead has it
		gate         map[string][]string // the lines of the gate on who reboots, by work
		looks        int                 // how often it looks, 0 where it does for 10 seconds
		refused      bool
	}{
		"ONLINE again": {
			"OFFLINE", "ONLINE",
			map[string][]string{"nothing to do": {"waiting, " + stillAway + runAgain, "ok"}, "node-1 to reboot": {notJudged, "ok"}},
			2, false,
		},
		"at VERSION_MISMATCH": {
			"OFFLINE", "VERSION_MISMATCH",
			map[string][]string{"nothing to do": {"waiting, " + stillAway + runAgain, "refused, " + nowBehind + runAgain}, "node-1 to reboot": {notJudged, "refused, " + nowBehind + runAgain}},
			2, true,
		},
		"OFFLINE for good": {
			"OFFLINE", "OFFLINE",
			map[string][]string{"nothing to do": {"waiting, " + stillAway + runAgain, "refused, " + stillAway + runAgain}, "node-1 to reboot": {notJudged, notJudged}},
			0, true,
		},
		// The order stays unknown for that plan, so the lists that are read by now don't help.
		"planned without the lists": {
			"", "ONLINE",
			map[string][]string{"nothing to do": {"refused, " + untold["the lists unread"].want + runAgain}, "node-1 to reboot": {notJudged}},
			1, true,
		},
	} {
		for work, change := range works {
			t.Run(name+" with "+work, func(t *testing.T) {
				t.Parallel()

				got := runUpdate(t, runtime.Request{DryRun: true}, incusos.UpdateArgs{}, "", asRead(change(updated(t)), tc.planned), asRead(change(updated(t)), tc.now))
				if errors.Is(got.err, runtime.ErrRefused) != tc.refused || !tc.refused && got.err != nil {
					t.Errorf("the update returned %v, want it refused: %t", got.err, tc.refused)
				}

				requireNames(t, "lines of the gate", linesOf(got.out, "gate "+rebootsKnown+": "), tc.gate[work])

				if tc.looks > 0 && got.looks != tc.looks || tc.looks == 0 && got.took < 10*time.Second {
					t.Errorf("the update looked %d times in %s, want %d times, or for 10 seconds at 0:\n%s", got.looks, got.took, tc.looks, got.out)
				}

				// No two gates give a reason that they both have.
				if work == "node-1 to reboot" && tc.looks == 0 {
					requireNames(t, "lines of the gate on node-1's reboot", linesOf(got.out, "gate LINSTOR is in sync for node-1's reboot: "), []string{notJudged, notJudged})
				}

				if tc.planned == "" && !slices.Contains(linesOf(got.out, "gate the order among members holds: "), "not judged, it waits on the gate "+map[string]string{"nothing to do": rebootsKnown, "node-1 to reboot": syncName}[work]) {
					t.Errorf("the update printed\n%s\nwant the order among members not judged", got.out)
				}
			})
		}
	}
}

// No gate is judged for a command, so what it leaves is all that tells.
func TestAnUpdateByACommandLeavesNoMemberToReboot(t *testing.T) {
	const mismatch = "node-2 has to reboot: node-2 runs another satellite than the controller until it reboots" + nextOne

	script := filepath.Join(t.TempDir(), "update.sh")

	err := os.WriteFile(script, []byte("#!/bin/sh\n"), 0o700)
	if err != nil {
		t.Fatalf("writing the script: %v", err)
	}

	// The cluster on the target but for what node-2 has.
	reads := func(connection string) func() *model.Cluster {
		return func() *model.Cluster { return asRead(updated(t), connection) }
	}

	has := func(version, release string) func() *model.Cluster {
		return func() *model.Cluster {
			c := updated(t)
			setSatellite(c, "node-2", version, release)

			return c
		}
	}

	stagedLater := func() *model.Cluster {
		c := updated(t)
		for name := range c.Members {
			changeNode(c, name, func(n *incusos.Node) { n.NextRelease = later })
		}

		return c
	}

	oldSatellites := func() *model.Cluster {
		c := updated(t)
		linstor.From(c).Controller.Version = "1.35.3"

		for name := range c.Members {
			setSatellite(c, name, "1.35.3", before)
		}

		return c
	}

	for name, tc := range map[string]struct {
		planned, left func() *model.Cluster
		want          string // what the postconditions wait for, "" when the update is done
	}{
		"node-2 away at first and ONLINE at the end":           {reads("OFFLINE"), reads("ONLINE"), ""},
		"node-2 away at first and VERSION_MISMATCH at the end": {reads("OFFLINE"), reads("VERSION_MISMATCH"), mismatch},
		"node-2 away": {reads("OFFLINE"), reads("OFFLINE"), stillAway},
		"no lists at first and node-2 VERSION_MISMATCH at the end": {reads(""), reads("VERSION_MISMATCH"), mismatch},
		"nothing to do": {reads("ONLINE"), reads("ONLINE"), ""},
		"nothing done with node-2 on an older release's satellite": {has("1.36.0", before), has("1.36.0", before), "node-2 has to reboot: " + olderStaged + nextOne},
		"nothing done with node-2 on another version's satellite":  {has("1.35.3", target), has("1.35.3", target), "node-2 has to reboot: " + otherStaged + noWayBack + nextOne + withNewerOne},
		"nothing done with node-2 at VERSION_MISMATCH":             {reads("VERSION_MISMATCH"), reads("VERSION_MISMATCH"), mismatch},
		"everything done": {func() *model.Cluster { return outdated(t) }, reads("ONLINE"), ""},
		"everything done and a newer release staged by every member":  {func() *model.Cluster { return outdated(t) }, stagedLater, ""},
		"everything done but the satellites and LINSTOR's controller": {func() *model.Cluster { return outdated(t) }, oldSatellites, "node-2 has to reboot: " + olderStaged},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := runUpdate(t, runtime.Request{Yes: true, By: runtime.Command{Path: script}}, incusos.UpdateArgs{}, "wait postconditions: waiting", tc.planned(), asRun(tc.left()))
			done, waited := linesOf(got.out, "operation incusos.update: "), linesOf(got.out, "wait postconditions: ")

			if tc.want != "" {
				requireContains(t, errors.New(strings.Join(waited, "\n")), tc.want)

				if got.err == nil || len(done) > 0 {
					t.Errorf("the update returned %v, want it to wait on its postconditions:\n%s", got.err, got.out)
				}

				return
			}

			if got.err != nil || !slices.Equal(done, []string{"done"}) || !slices.Contains(linesOf(got.out, "post "), noneLeft+": ok") {
				t.Errorf("the update returned %v, want it done with %s: ok:\n%s", got.err, noneLeft, got.out)
			}
		})
	}
}
