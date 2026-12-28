package incusos_test

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/lxc/incus-os/incus-osd/api/images"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
)

// withLINSTOR is c with the application incus-linstor on nodes, x86_64 members.
func withLINSTOR(c *model.Cluster, nodes ...string) *model.Cluster {
	for _, node := range nodes {
		withNode(c, node, func(n *incusos.Node) {
			n.Applications = map[string]incusos.Application{"incus-linstor": {Version: "A"}}
		})

		m := c.Members[node]
		m.Architecture = "x86_64"
		c.Members[node] = m
	}

	return c
}

// carrying is an index's entry for B on stable whose incus-linstor has the satellite version, and that component's manifest.
func carrying(t *testing.T, version string) (images.UpdateFull, []byte) {
	t.Helper()

	var manifest bytes.Buffer

	w := gzip.NewWriter(&manifest)
	_, _ = w.Write([]byte(`{"packages":[{"name":"linstor-satellite","version":"` + version + `"}]}`))
	_ = w.Close()

	sum := sha256.Sum256(manifest.Bytes())
	update := releaseOn("B", "stable")
	update.Files = []images.UpdateFile{{
		Filename:     "x86_64/incus-linstor.manifest.json.gz",
		Type:         images.UpdateFileTypeImageManifest,
		Component:    images.UpdateFileComponentIncusLinstor,
		Architecture: images.UpdateFileArchitecture64BitX86,
		Sha256:       hex.EncodeToString(sum[:]),
	}}

	return update, manifest.Bytes()
}

func TestTheOfferHasItsSatellite(t *testing.T) {
	update, manifest := carrying(t, "2:1.36.0-1")
	server := serveIndex(t, update, releaseOn("A", "stable"))
	server.files = map[string][]byte{"B/x86_64/incus-linstor.manifest.json.gz": manifest}

	target := newTarget(t, true)

	got := offersRead(t, target, withLINSTOR(following(t, target, server.serverURL()), "node-2"))
	if len(got) != 1 || got[0].Satellite != "1.36.0" || got[0].SatelliteUnread != "" || server.requests.Load() != 2 {
		t.Fatalf("the offers are %+v after %d requests, want one with the satellite 1.36.0 after two", got, server.requests.Load())
	}

	got = offersRead(t, target, following(t, target, server.serverURL()))
	if len(got) != 1 || got[0].Satellite != "" || got[0].SatelliteUnread != "" || server.requests.Load() != 3 {
		t.Fatalf("without LINSTOR the offers are %+v after %d requests, want no satellite and no request for one", got, server.requests.Load())
	}

	server.files = nil

	got = offersRead(t, target, withLINSTOR(following(t, target, server.serverURL()), threeNodes...))
	if len(got) != 1 || got[0].Release != "B" || got[0].Satellite != "" || !strings.Contains(got[0].SatelliteUnread, "404") {
		t.Fatalf("without the manifest the offers are %+v, want B with the reason its satellite isn't known", got)
	}
}

// titles are the titles of p's sections.
func titles(p *plan.Plan) []string {
	var found []string
	for _, s := range p.Sections() {
		found = append(found, s.Title)
	}

	return found
}

// ofIncusOS are the lines of p's summary that aren't about a member's instances.
func ofIncusOS(p *plan.Plan) []string {
	var lines []string

	for _, l := range p.Summaries() {
		if !strings.Contains(l.Text, "instance") {
			lines = append(lines, l.Text)
		}
	}

	return lines
}

func TestAnUpdateIsPlannedByMember(t *testing.T) {
	p := updatePlan(updatable(t), incusos.UpdateArgs{}, nil)

	requireNames(t, "sections", titles(p), []string{"stage B", "node-2", "node-3", "node-1", "after the last reboot"})
	requireNames(t, "summary", ofIncusOS(p), []string{
		"IncusOS goes from A to B on node-1, node-2, node-3",
		"reboots one member at a time: node-2, node-3, node-1",
	})

	for _, s := range p.Sections()[1:4] {
		if len(s.Entries) != len(rolled(s.Title)) {
			t.Errorf("the section %s has %d entries, want the %d of its reboot", s.Title, len(s.Entries), len(rolled(s.Title)))
		}
	}
}

func TestTheSummaryOfAnUpdate(t *testing.T) {
	mixed := offered(running(running(recorded(t, "clustered.json"), "A"), "A2", "node-2"), "B")

	unknown := updatable(t)
	incusos.From(unknown).Virtual, incusos.From(unknown).Offers = false, nil

	unnamed := updatable(t)
	incusos.From(unnamed).Virtual, incusos.From(unnamed).Offers = false, nil

	for name := range unnamed.Members {
		unnamed = withNode(unnamed, name, func(n *incusos.Node) { n.Update.Channel = "" })
	}

	over := map[string]bool{"evacuate node-2": true, "reboot node-2": true, "restore node-2": true}

	for name, tc := range map[string]struct {
		c        *model.Cluster
		a        incusos.UpdateArgs
		finished map[string]bool
		want     []string
	}{
		"from two releases": {mixed, incusos.UpdateArgs{}, nil, []string{
			"IncusOS goes from A to B on node-1, node-3", "IncusOS goes from A2 to B on node-2", "reboots one member at a time: node-2, node-3, node-1",
		}},
		"of one member": {running(updatable(t), "B", "node-1", "node-3"), incusos.UpdateArgs{}, nil, []string{
			"IncusOS goes from A to B on node-2", "reboots node-2 alone",
		}},
		"of a resume": {updatable(t), incusos.UpdateArgs{}, over, []string{
			"IncusOS goes from A to B on node-1, node-2, node-3", "reboots one member at a time: node-3, node-1. An earlier run did node-2",
		}},
		"with --stage-only": {updatable(t), incusos.UpdateArgs{StageOnly: true}, nil, []string{
			"stages IncusOS B on node-1, node-2, node-3 and reboots no member",
		}},
		"with --stage-only and the release unknown": {unknown, incusos.UpdateArgs{StageOnly: true}, nil, []string{
			"stages the newest IncusOS on channel stable on node-1, node-2, node-3 and reboots no member",
		}},
		"with --stage-only and nothing to stage": {stagedOnAll(updatable(t), "B"), incusos.UpdateArgs{StageOnly: true}, nil, []string{
			"every member has staged IncusOS B already, and no member is rebooted",
		}},
		"with --stage-only, the release unknown and no channel": {unnamed, incusos.UpdateArgs{StageOnly: true}, nil, []string{
			"stages the newest IncusOS its provider has on node-1, node-2, node-3 and reboots no member",
		}},
		"with nothing to do": {running(updatable(t), "B"), incusos.UpdateArgs{}, nil, nil},
	} {
		began := []string{}
		for step := range tc.finished {
			began = append(began, step)
		}

		p := plan.New([]module.Module{incusos.Module{}, cluster.Module{}})
		p.SetResumed(len(began) > 0)
		p.SetBegan(began)
		p.SetFinished(tc.finished)
		incusos.Update.With(tc.a).Plan(p, tc.c)

		if !slices.Equal(ofIncusOS(p), tc.want) {
			t.Errorf("%s the summary is %q, want %q", name, ofIncusOS(p), tc.want)
		}
	}
}

// staying has a member stop its instances in place while others reboot after it.
type staying struct{ incusos.Module }

func (staying) Name() string { return "staying" }

func (staying) EvacuationMode(*model.Cluster, string) (mode, why string) {
	return "stop", "it is a reboot alone"
}

func (staying) RollEvacuationMode(_ *model.Cluster, _ string, later []string) (mode, why string) {
	if len(later) == 0 {
		return "", ""
	}

	return "stop", strings.Join(later, " and ") + " reboot later"
}

func TestAnEvacuationIsPlannedForItsTurn(t *testing.T) {
	c := updatable(t)
	p := updatePlan(c, incusos.UpdateArgs{}, nil, staying{})

	for step, want := range map[string]string{
		"evacuate node-2": "which stops every instance on it where it is: node-3 and node-1 reboot later",
		"evacuate node-3": "which stops every instance on it where it is: node-1 reboot later",
		"evacuate node-1": "each instance moving or stopping as its cluster.evacuate says",
	} {
		if !strings.HasSuffix(stepOf(t, p, step).Say, want) {
			t.Errorf("the step %s says %q, want %q", step, stepOf(t, p, step).Say, want)
		}
	}

	alone := plan.New([]module.Module{incusos.Module{}, cluster.Module{}, staying{}})
	incusos.Reboot.With(incusos.RebootArgs{Member: "node-2"}).Plan(alone, c)

	if !strings.HasSuffix(stepOf(t, alone, "evacuate node-2").Say, "where it is: it is a reboot alone") {
		t.Errorf("in virga incusos reboot the evacuation says %q, want no word of a roll", stepOf(t, alone, "evacuate node-2").Say)
	}

	requireNames(t, "summary of a reboot", ofIncusOS(alone), []string{"reboots node-2"})
}

func TestTheSummaryNamesWhyAMemberReboots(t *testing.T) {
	c := running(updatable(t), "B")
	p := updatePlan(c, incusos.UpdateArgs{}, nil, needing{members: []string{"node-1", "node-3"}, why: map[string]error{"node-3": errors.New("node-3 has another satellite staged")}})

	requireNames(t, "summary", ofIncusOS(p), []string{
		"node-1 runs B already and has to reboot",
		"node-3 runs B already and has to reboot: node-3 has another satellite staged",
		"reboots one member at a time: node-3, node-1",
	})
}
