package incusos_test

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lxc/incus-os/incus-osd/api/images"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/plan"
	"hosaka.cc/virga/test/hooked"
)

// mirror is the server URL of the images provider the update tests offer a release from.
const mirror = "http://10.171.0.1:41234/os"

// upstream is the server incus-osd's images provider reads when it names no server_url, internal/providers/provider_images.go at f64ffc4.
const upstream = "https://images.linuxcontainers.org/os"

// checked is when the nodes of the update tests last began a check, as the plan's model has it.
var checked = time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)

// offered is c with every node on the images provider at mirror on stable, and the model that one offer of release.
func offered(c *model.Cluster, release string) *model.Cluster {
	s := incusos.From(c)

	for name := range s.Nodes {
		withNode(c, name, func(n *incusos.Node) {
			n.Provider = incusos.Provider{Name: "images", Config: map[string]string{"server_url": mirror}}
			n.Update.Channel = "stable"
		})
	}

	s.Offers = []incusos.Offer{{ServerURL: mirror, Channel: "stable", Release: release}}

	return c
}

// running is c with nodes running release and staging none, every node when none is named.
func running(c *model.Cluster, release string, nodes ...string) *model.Cluster {
	if len(nodes) == 0 {
		nodes = threeNodes
	}

	for _, name := range nodes {
		withNode(c, name, func(n *incusos.Node) { n.Release, n.NextRelease = release, "" })
	}

	return c
}

// ledBy is c with leader as the database leader, every other member with the database.
func ledBy(c *model.Cluster, leader string) *model.Cluster {
	for name, m := range c.Members {
		m.Roles = []string{"database"}
		if name == leader {
			m.Roles = []string{"database-leader", "database"}
		}

		c.Members[name] = m
	}

	return c
}

// updatable is the recorded model of three nodes that run A, with B offered and node-1 as the database leader.
func updatable(t *testing.T) *model.Cluster {
	t.Helper()

	return offered(running(ledBy(recorded(t, "clustered.json"), "node-1"), "A"), "B")
}

// updatePlan is the plan of an update built from c, with the modules incusos, cluster and extra, after an earlier run began the steps began.
func updatePlan(c *model.Cluster, a incusos.UpdateArgs, began []string, extra ...module.Module) *plan.Plan {
	p := plan.New(append([]module.Module{incusos.Module{}, cluster.Module{}}, extra...))
	p.SetResumed(len(began) > 0)
	p.SetBegan(began)
	incusos.Update.With(a).Plan(p, c)

	return p
}

// waitOf is p's wait name.
func waitOf(t *testing.T, p *plan.Plan, name string) *plan.Wait {
	t.Helper()

	for _, e := range p.Entries() {
		if e.Wait != nil && e.Wait.Name == name {
			return e.Wait
		}
	}

	t.Fatalf("the plan has no wait %s, it has %q", name, entryKinds(p))

	return nil
}

// stepsNamed are the names of p's steps that start with prefix.
func stepsNamed(p *plan.Plan, prefix string) []string {
	var names []string

	for _, e := range p.Entries() {
		if e.Step != nil && strings.HasPrefix(e.Step.Name, prefix) {
			names = append(names, e.Step.Name)
		}
	}

	return names
}

// requireHolds fails the test unless err is nil.
func requireHolds(t *testing.T, what string, err error) {
	t.Helper()

	if err != nil {
		t.Fatalf("%s: %v, want it to hold", what, err)
	}
}

// onDefaultServer is c a real cluster whose nodes' images provider names no server_url, as a node installed from upstream has it, with B offered on stable there.
func onDefaultServer(c *model.Cluster) {
	s := incusos.From(c)
	s.Virtual, s.Offers = false, []incusos.Offer{{ServerURL: upstream, Channel: "stable", Release: "B"}}

	for _, node := range threeNodes {
		withNode(c, node, func(n *incusos.Node) { n.Provider.Config = map[string]string{} })
	}
}

func TestTarget(t *testing.T) {
	const (
		stageOnly = ". With --stage-only the update stages what it offers, and a new virga incusos update rolls it"
		pinned    = ". A virtual cluster stays on its release until a test offers it another one with c.Offer. virga incusos update --help shows such a test"
	)

	cases := []struct {
		name    string
		change  func(c *model.Cluster)
		release string
		unknown bool
		has     []string
		suffix  string
	}{
		{name: "all run A, offer B", change: func(*model.Cluster) {}, release: "B"},
		{name: "all staged B, node-1 runs it, offer C", change: func(c *model.Cluster) {
			offered(c, "C")
			running(c, "B", "node-1")

			for _, node := range []string{"node-2", "node-3"} {
				withNode(c, node, func(n *incusos.Node) { n.NextRelease = "B" })
			}
		}, release: "B"},
		{name: "all run B, offer B", change: func(c *model.Cluster) { running(c, "B") }, release: "B"},
		{name: "a channel no release carries", change: func(c *model.Cluster) {
			for _, node := range threeNodes {
				withNode(c, node, func(n *incusos.Node) { n.Update.Channel = "virga-pinned" })
			}

			incusos.From(c).Offers = []incusos.Offer{{ServerURL: mirror, Channel: "virga-pinned"}}
		}, has: []string{"has no release on the members' channel", "virga-pinned", mirror}, suffix: pinned},
		{name: "node-2 and node-3 run C, offer B", change: func(c *model.Cluster) {
			running(c, "C", "node-2", "node-3")
		}, has: []string{"the provider offers B on channel stable, older than what runs on node-2 (C), node-3 (C), and IncusOS installs no older release"}},
		{name: "node-1 staged C, offer B", change: func(c *model.Cluster) {
			withNode(c, "node-1", func(n *incusos.Node) { n.NextRelease = "C" })
		}, release: "B"},
		{name: "no channel", change: func(c *model.Cluster) {
			for _, node := range threeNodes {
				withNode(c, node, func(n *incusos.Node) { n.Update.Channel = "" })
			}

			incusos.From(c).Offers = []incusos.Offer{{ServerURL: mirror}}
		}, unknown: true, has: []string{"the members name no channel", "IncusOS takes a release of any", stageOnly}, suffix: pinned},
		{name: "another provider", change: func(c *model.Cluster) {
			for _, node := range threeNodes {
				withNode(c, node, func(n *incusos.Node) { n.Provider.Name = "operations-center" })
			}
		}, unknown: true, has: []string{"provider operations-center doesn't say what it offers", stageOnly}, suffix: pinned},
		{name: "a real cluster", change: func(c *model.Cluster) { incusos.From(c).Virtual = false }, release: "B"},
		{name: "an index that couldn't be read", change: func(c *model.Cluster) {
			incusos.From(c).Offers[0] = incusos.Offer{ServerURL: mirror, Channel: "stable", Unread: "connection refused"}
		}, unknown: true, has: []string{"connection refused", mirror, stageOnly}, suffix: pinned},
		{name: "two channels", change: func(c *model.Cluster) {
			withNode(c, "node-2", func(n *incusos.Node) { n.Update.Channel = "daily" })
		}, has: []string{"node-1", "node-2", "daily"}},
		{name: "a real cluster on the default server", change: onDefaultServer, release: "B"},
		{name: "two channels on the default server", change: func(c *model.Cluster) {
			onDefaultServer(c)
			withNode(c, "node-2", func(n *incusos.Node) { n.Update.Channel = "daily" })
		}, has: []string{"node-1 follows channel stable of provider images at " + upstream + " and node-2 follows channel daily"}},
	}

	for _, tc := range cases {
		c := updatable(t)
		tc.change(c)

		release, unknown, err := incusos.Target(c)
		if tc.release != "" {
			if release != tc.release || unknown || err != nil {
				t.Fatalf("%s: the target is %q, unknown %t, %v, want %s", tc.name, release, unknown, err, tc.release)
			}

			continue
		}

		if err == nil || unknown != tc.unknown || release != "" {
			t.Fatalf("%s: the target is %q, unknown %t, %v, want an error, unknown %t", tc.name, release, unknown, err, tc.unknown)
		}

		for _, want := range tc.has {
			requireFails(t, err, want)
		}

		if !strings.HasSuffix(err.Error(), tc.suffix) {
			t.Fatalf("%s: the target's error is %q, want it to end with %q", tc.name, err, tc.suffix)
		}
	}
}

// following is the model of target's three nodes that run A, their images providers on stable at url, no offer read.
func following(t *testing.T, target *module.Target, url string) *model.Cluster {
	t.Helper()

	c := updatable(t)
	s := incusos.From(c)
	s.Virtual, s.Offers = target.Virtual, nil

	for _, node := range threeNodes {
		withNode(c, node, func(n *incusos.Node) { n.Provider.Config = map[string]string{"server_url": url} })
	}

	return c
}

func TestUpdateObservesTheOfferOnce(t *testing.T) {
	server := serveIndex(t, releaseOn("C", "testing"), releaseOn("B", "stable", "testing"), releaseOn("A", "stable"))
	url := server.serverURL()
	target := newTarget(t, true)
	c := following(t, target, url)
	withNode(c, "node-2", func(n *incusos.Node) { n.Update.Channel = "virga-pinned" })
	withNode(c, "node-3", func(n *incusos.Node) { n.Provider.Name, n.Update.Channel = "operations-center", "testing" })

	got := offersRead(t, target, c)

	want := []incusos.Offer{{ServerURL: url, Channel: "stable", Release: "B"}, {ServerURL: url, Channel: "virga-pinned"}}
	if !slices.Equal(got, want) || server.requests.Load() != 1 {
		t.Fatalf("the offers are %+v after %d requests, want %+v after one", got, server.requests.Load(), want)
	}

	server.Close()

	got = offersRead(t, target, c)
	if len(got) != 2 || got[0].Unread == "" || got[1].Unread == "" || got[0].Release != "" {
		t.Fatalf("with the index server closed the offers are %+v, want one per channel, each unread with the reason", got)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	err := incusos.Update.With(incusos.UpdateArgs{}).Observe(ctx, target, c)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("the update's Observe with its context cancelled = %v, want the cancel", err)
	}
}

// signedOffer is an index that offers B on stable, and the root it is signed under.
func signedOffer(t *testing.T) ([]byte, *x509.Certificate) {
	t.Helper()

	return fake.SignedIndexBy(t, images.Index{Format: "1.0", Updates: []images.UpdateFull{releaseOn("B", "stable")}})
}

func TestOfferOfARealCluster(t *testing.T) {
	signed, root := signedOffer(t)
	incusos.SetRoot(t, root)

	target := newTarget(t, false)
	c := following(t, target, serveSigned(t, signed).serverURL())
	offers := offersRead(t, target, c)

	release, _, err := incusos.Target(c)
	if len(offers) != 1 || offers[0].Release != "B" || release != "B" || err != nil {
		t.Fatalf("with an index signed under the root the offers are %+v and the target is %q, %v, want B", offers, release, err)
	}

	c = following(t, target, serveIndex(t, releaseOn("B", "stable")).serverURL())
	offers = offersRead(t, target, c)

	if len(offers) != 1 || offers[0].Release != "" || !strings.Contains(offers[0].Unread, "signature") {
		t.Fatalf("with an index that isn't signed the offers are %+v, want one unread for its signature", offers)
	}

	release, unknown, err := incusos.Target(c)
	if release != "" || !unknown {
		t.Fatalf("with an index that isn't signed the target is %q, unknown %t, want it unknown", release, unknown)
	}

	requireFails(t, err, "signature")
}

func TestOfferOfAnOutsider(t *testing.T) {
	signed, root := signedOffer(t)
	incusos.SetRoot(t, root)

	// A node that isn't held to a certificate of its own is one of a cluster that isn't formed, or of a virtual one.
	for certificate, requests := range map[string]int32{"own": 0, "": 1} {
		members, named := serveSigned(t, signed), serveSigned(t, signed)
		target := newTarget(t, false)
		c := withOutsider(following(t, target, members.serverURL()), certificate, func(n *incusos.Node) {
			n.Provider.Config = map[string]string{"server_url": named.serverURL()}
		})

		offers := offersRead(t, target, c)
		if named.requests.Load() != requests || members.requests.Load() != 1 || len(offers) != 1+int(requests) {
			t.Fatalf("with node-4's own certificate %q the server it names saw %d requests, the members' %d, and the offers are %+v, want %d, 1 and one for each", certificate, named.requests.Load(), members.requests.Load(), offers, requests)
		}
	}
}

// roundTrip is a transport that is a function.
type roundTrip func(r *http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

// refuseDials has the default transport, which an index is read through a copy of, dial nothing for the test.
func refuseDials(t *testing.T) {
	t.Helper()

	saved := http.DefaultTransport
	http.DefaultTransport = &http.Transport{DialContext: func(_ context.Context, _, address string) (net.Conn, error) {
		return nil, fmt.Errorf("the test dialed %s", address)
	}}

	t.Cleanup(func() {
		http.DefaultTransport = saved
	})
}

func TestOfferOnTheDefaultServer(t *testing.T) {
	refuseDials(t)

	signed, root := signedOffer(t)
	incusos.SetRoot(t, root)

	var asked []string

	target := newTarget(t, false)
	target.Wrap = func(http.RoundTripper) http.RoundTripper {
		return roundTrip(func(r *http.Request) (*http.Response, error) {
			asked = append(asked, r.URL.String())
			w := httptest.NewRecorder()
			_, err := w.Write(signed)

			return w.Result(), err
		})
	}

	c := updatable(t)
	onDefaultServer(c)
	incusos.From(c).Offers = nil

	got := offersRead(t, target, c)

	want := []incusos.Offer{{ServerURL: upstream, Channel: "stable", Release: "B"}}
	if !slices.Equal(got, want) || !slices.Equal(asked, []string{upstream + "/index.sjson"}) {
		t.Fatalf("the offers are %+v from %q, want %+v from upstream's index", got, asked, want)
	}
}

func TestOfferProxies(t *testing.T) {
	signed, root := signedOffer(t)
	incusos.SetRoot(t, root)

	for _, virtual := range []bool{true, false} {
		server, proxy := serveSigned(t, signed), serveSigned(t, signed)
		incusos.SetUpstreamProxy(t, proxy.URL)

		target := newTarget(t, virtual)

		got := offersRead(t, target, following(t, target, server.serverURL()))
		if len(got) != 1 || got[0].Release != "B" {
			t.Fatalf("on a target that is virtual %t the offers are %+v, want B", virtual, got)
		}

		direct, proxied := server.requests.Load() == 1, proxy.requests.Load() == 1
		if direct != virtual || proxied == virtual {
			t.Fatalf("on a target that is virtual %t the server got %d requests and the proxy %d, want one to the server alone when virtual and to the proxy alone when real", virtual, server.requests.Load(), proxy.requests.Load())
		}
	}
}

// rolled are the entries of one member's reboot in an update to B.
func rolled(member string) []string {
	return []string{
		"wait every member but " + member + " is online",
		"step evacuate " + member,
		"wait every member but " + member + " is still up",
		"step reboot " + member,
		"wait " + member + " is ready and back in the cluster",
		"wait " + member + " and the others reach each other",
		"step restore " + member,
		"wait " + member + " runs B",
	}
}

func TestUpdatePlan(t *testing.T) {
	c := updatable(t)
	p := updatePlan(c, incusos.UpdateArgs{}, nil)

	requireNames(t, "gates", checkNames(p.Gates())[:7], []string{
		"every member is online, answers on its IncusOS API and is ready",
		"the members agree on provider and channel",
		"no member is evacuated",
		"the provider offers a release",
		"the order among members holds",
		"no node runs incus-linstor",
		"no member reboots by itself after an update",
	})
	requireNames(t, "entries", entryKinds(p), slices.Concat([]string{
		"step check node-1", "wait node-1 staged B",
		"step check node-2", "wait node-2 staged B",
		"step check node-3", "wait node-3 staged B",
		"wait every member is online",
	}, rolled("node-2"), rolled("node-3"), rolled("node-1"), []string{"wait every member reaches the others"}))

	posts := checkNames(p.Posts())
	for _, want := range []string{"every member runs B", "every member is online", "what ran on node-1 runs again", "what ran on node-2 runs again", "what ran on node-3 runs again"} {
		if !slices.Contains(posts, want) {
			t.Fatalf("the postconditions are %q, want %q among them", posts, want)
		}
	}

	requireGatesHold(t, p, c)
	requireHolds(t, "Validate", p.Validate())

	say := stepOf(t, p, "check node-2").Say
	if say != "check node-2 for updates with POST /1.0/system/update/:check on its IncusOS API, which updates its applications at once and stages the OS" {
		t.Fatalf("the step check node-2 says %q", say)
	}

	if waitOf(t, p, "node-2 staged B").Deadline != 30*time.Minute {
		t.Fatalf("the wait node-2 staged B has the deadline %s, want 30m", waitOf(t, p, "node-2 staged B").Deadline)
	}

	if !slices.ContainsFunc(p.Notes(), func(note string) bool { return strings.Contains(note, "Blocked until the last one is staged") }) {
		t.Fatalf("the notes are %q, want the one on the members a stage blocks", p.Notes())
	}
}

func TestUpdateStageOnly(t *testing.T) {
	p := updatePlan(updatable(t), incusos.UpdateArgs{StageOnly: true}, nil)

	entries := entryKinds(p)
	if entries[len(entries)-1] != "wait every member is online" {
		t.Fatalf("the entries are %q, want them to end with the wait that every member is online", entries)
	}

	for _, prefix := range []string{"evacuate", "reboot", "restore"} {
		if len(stepsNamed(p, prefix)) > 0 {
			t.Fatalf("the entries are %q, want no step named %s", entries, prefix)
		}
	}

	requireNames(t, "postconditions", checkNames(p.Posts()), []string{"every member staged B", "every member is online"})

	onReal := updatable(t)
	s := incusos.From(onReal)
	s.Virtual, s.Offers = false, nil

	p = updatePlan(onReal, incusos.UpdateArgs{StageOnly: true}, nil)
	requireNames(t, "entries with the target unknown", entryKinds(p), []string{
		"step check node-1", "wait node-1 finished its check",
		"step check node-2", "wait node-2 finished its check",
		"step check node-3", "wait node-3 finished its check",
		"wait every member is online",
	})
	requireNames(t, "postconditions with the target unknown", checkNames(p.Posts()), []string{"the members staged one release", "every member is online"})
	requireGatesHold(t, p, onReal)
}

func TestUpdateRollsOnlyWhatIsBehind(t *testing.T) {
	c := updatable(t)
	running(c, "B", "node-1")
	withNode(c, "node-2", func(n *incusos.Node) { n.NextRelease = "B" })

	p := updatePlan(c, incusos.UpdateArgs{}, nil)
	requireNames(t, "checks", stepsNamed(p, "check "), []string{"check node-3"})
	requireNames(t, "reboots", stepsNamed(p, "reboot "), []string{"reboot node-2", "reboot node-3"})

	done := running(updatable(t), "B")
	p = updatePlan(done, incusos.UpdateArgs{}, nil)

	if len(p.Entries()) > 0 {
		t.Fatalf("with every member on B the entries are %q, want none", entryKinds(p))
	}

	for _, post := range p.Posts() {
		requireHolds(t, "the postcondition "+post.Name, post.Check(done))
	}
}

func TestUpdateOfAnUpToDateRealCluster(t *testing.T) {
	const note = "every member runs B, the newest on stable, nothing to update"

	for _, a := range []incusos.UpdateArgs{{}, {StageOnly: true}} {
		c := running(updatable(t), "B")
		incusos.From(c).Virtual = false

		p := updatePlan(c, a, nil, hooked.Module{Label: "a"})
		requireGatesHold(t, p, c)

		if len(p.Entries()) > 0 || !slices.Equal(p.Notes(), []string{note}) {
			t.Fatalf("with %+v and every member on B the entries are %q and the notes %q, want no entry and %q", a, entryKinds(p), p.Notes(), note)
		}

		for what, behind := range map[string]*model.Cluster{
			"node-2 on A having staged B": withNode(running(updatable(t), "B"), "node-2", func(n *incusos.Node) { n.Release, n.NextRelease = "A", "B" }),
			"node-2 on B having staged C": withNode(running(updatable(t), "B"), "node-2", func(n *incusos.Node) { n.NextRelease = "C" }),
			"node-2 unread":               withNode(running(updatable(t), "B"), "node-2", func(n *incusos.Node) { n.Unread = "connection refused" }),
		} {
			notes := updatePlan(behind, a, nil).Notes()
			if slices.Contains(notes, note) {
				t.Fatalf("with %+v and %s the notes are %q, want none that says there is nothing to update", a, what, notes)
			}
		}
	}
}

// stagedOnAll is c with every node having staged release.
func stagedOnAll(c *model.Cluster, release string) *model.Cluster {
	for _, name := range threeNodes {
		withNode(c, name, func(n *incusos.Node) { n.NextRelease = release })
	}

	return c
}

// rebootedOnto is c with nodes booted onto release an hour after c has them boot, each in a boot of a new id.
func rebootedOnto(c *model.Cluster, release string, nodes ...string) *model.Cluster {
	for _, name := range nodes {
		withNode(c, name, func(n *incusos.Node) {
			n.Release, n.NextRelease = release, ""
			n.Booted, n.BootID = n.Booted.Add(time.Hour), "after "+n.BootID
		})
	}

	return c
}

// roll are the steps of each member's reboot, in turn.
func roll(members ...string) []string {
	var steps []string
	for _, m := range members {
		steps = append(steps, "evacuate "+m, "reboot "+m, "restore "+m)
	}

	return steps
}

// act is what a step that runs does to live: a check stages B, and an evacuation, a reboot and a restore do what they say.
func act(t *testing.T, live *model.Cluster, step string) {
	t.Helper()

	verb, member, _ := strings.Cut(step, " ")

	switch verb {
	case "check":
		withNode(live, member, func(n *incusos.Node) { n.NextRelease = "B" })
	case "evacuate":
		withStatus(live, member, model.Evacuated)
	case "reboot":
		withNode(live, member, func(n *incusos.Node) { n.Unread = "" })
		rebootedOnto(live, incusos.Staged(live, member), member)
	case "restore":
		withStatus(live, member, model.Online)
	default:
		t.Fatalf("the walk doesn't know what the step %s does", step)
	}
}

// toDo are the names of p's steps whose Done doesn't hold on c, the ones a listing shows to do.
func toDo(p *plan.Plan, c *model.Cluster) []string {
	var names []string

	for _, e := range p.Entries() {
		if e.Step != nil && e.Step.Done(c) != nil {
			names = append(names, e.Step.Name)
		}
	}

	return names
}

// resumed carries p out on live as the runtime does, each wait's check holding at once and each step run unless its Done holds, and returns the steps that ran. No probe is asked, since live is no cluster that answers.
func resumed(t *testing.T, p *plan.Plan, live *model.Cluster) []string {
	t.Helper()

	var ran []string

	for _, e := range p.Entries() {
		if e.Wait != nil && e.Wait.Probe != nil {
			continue
		}

		if e.Wait != nil {
			err := e.Wait.Check(live)
			if err != nil {
				t.Fatalf("the wait %s blocks for %s: %v", e.Wait.Name, e.Wait.Deadline, err)
			}

			continue
		}

		if e.Step.Done(live) == nil {
			continue
		}

		act(t, live, e.Step.Name)
		ran = append(ran, e.Step.Name)

		err := e.Step.Done(live)
		if err != nil {
			t.Fatalf("the step %s ran and isn't done: %v", e.Step.Name, err)
		}
	}

	return ran
}

// needing is a module that needs members rebooted, has why for some members or why it can't tell of them, and adds nothing else.
type needing struct {
	incusos.Module

	members []string
	why     map[string]error
	asked   map[string]bool // each release it was asked for, unless nil
}

func (needing) Name() string { return "needing" }

func (n needing) NeedsReboot(_ *model.Cluster, member, release string) (needed bool, why error) {
	if n.asked != nil {
		n.asked[release] = true
	}

	return slices.Contains(n.members, member), n.why[member]
}

func TestResumeOfTheRoll(t *testing.T) {
	checks := []string{"check node-1", "check node-2", "check node-3"}

	cases := []struct {
		name          string
		planned, live *model.Cluster
		needs         []string // a module needs these rebooted
		began, ran    []string
	}{
		{
			name:    "a reboot for a module alone",
			planned: running(updatable(t), "B"),
			live:    running(updatable(t), "B"),
			needs:   []string{"node-1"},
			ran:     roll("node-1"),
		},
		{
			name:    "a reboot for a module alone that left the member Evacuated",
			planned: running(updatable(t), "B"),
			live:    withStatus(running(updatable(t), "B"), "node-1", model.Evacuated),
			needs:   []string{"node-1"},
			began:   []string{"evacuate node-1"},
			ran:     []string{"reboot node-1", "restore node-1"},
		},
		{
			name:    "a first run",
			planned: updatable(t),
			live:    updatable(t),
			ran:     slices.Concat(checks, roll("node-2", "node-3", "node-1")),
		},
		{
			name:    "an update whose first member was left Evacuated",
			planned: updatable(t),
			live:    withStatus(rebootedOnto(stagedOnAll(updatable(t), "B"), "B", "node-2"), "node-2", model.Evacuated),
			began:   slices.Concat(checks, roll("node-2")),
			ran:     slices.Concat([]string{"restore node-2"}, roll("node-3", "node-1")),
		},
		{
			name:    "an update whose first member is still Evacuating",
			planned: updatable(t),
			live:    withStatus(stagedOnAll(updatable(t), "B"), "node-2", model.Evacuating),
			began:   slices.Concat(checks, []string{"evacuate node-2"}),
			ran:     roll("node-2", "node-3", "node-1"),
		},
		{
			name:    "an update whose first member is Evacuated and not rebooted yet",
			planned: updatable(t),
			live:    withStatus(stagedOnAll(updatable(t), "B"), "node-2", model.Evacuated),
			began:   slices.Concat(checks, []string{"evacuate node-2"}),
			ran:     slices.Concat([]string{"reboot node-2", "restore node-2"}, roll("node-3", "node-1")),
		},
		{
			name:    "a staged update whose first member is rebooting",
			planned: stagedOnAll(updatable(t), "B"),
			live:    withStatus(withNode(stagedOnAll(updatable(t), "B"), "node-2", func(n *incusos.Node) { n.Unread = "connection refused" }), "node-2", model.Evacuated),
			began:   []string{"evacuate node-2", "reboot node-2"},
			ran:     slices.Concat([]string{"reboot node-2", "restore node-2"}, roll("node-3", "node-1")),
		},
		{
			name:    "a staged update whose second member was left Evacuated",
			planned: stagedOnAll(updatable(t), "B"),
			live:    withStatus(rebootedOnto(stagedOnAll(updatable(t), "B"), "B", "node-2", "node-3"), "node-3", model.Evacuated),
			began:   roll("node-2", "node-3"),
			ran:     slices.Concat([]string{"restore node-3"}, roll("node-1")),
		},
		{
			name:    "a staged update rolled whose postconditions timed out",
			planned: stagedOnAll(updatable(t), "B"),
			live:    rebootedOnto(stagedOnAll(updatable(t), "B"), "B", threeNodes...),
			began:   roll(threeNodes...),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hook := &needing{members: tc.needs}
			p := updatePlan(tc.planned, incusos.UpdateArgs{}, tc.began, hook)
			requireGatesHold(t, p, tc.live)

			listed := toDo(p, tc.live)
			requireNames(t, "steps run", resumed(t, p, tc.live), tc.ran)
			requireNames(t, "steps listed to do", listed, tc.ran)

			hook.members = nil // each of them has rebooted
			for _, post := range p.Posts() {
				requireHolds(t, "the postcondition "+post.Name, post.Check(tc.live))
			}
		})
	}
}

func TestRollStopsAtAMemberThatBootsAnotherRelease(t *testing.T) {
	const first, second = "node-2", "node-3"

	p := updatePlan(updatable(t), incusos.UpdateArgs{}, nil)
	wait := waitOf(t, p, first+" runs B")

	for _, booted := range []string{"A", "C"} {
		err := wait.Check(rebootedOnto(updatable(t), booted, first))
		if !errors.Is(err, model.ErrWontRecover) {
			t.Fatalf("with %s booted onto %s the wait says %v, want one waiting won't fix", first, booted, err)
		}

		requireFails(t, err, first+" booted "+booted+", not B")
	}

	err := wait.Check(withNode(updatable(t), first, func(n *incusos.Node) { n.Unread = "connection refused" }))
	if err == nil || errors.Is(err, model.ErrWontRecover) {
		t.Fatalf("with %s unread the wait says %v, want one that goes on", first, err)
	}

	entries := entryKinds(p)
	restored, checked := slices.Index(entries, "step restore "+first), slices.Index(entries, "wait "+first+" runs B")
	next := slices.Index(entries, "step evacuate "+second)

	if checked < restored || checked > next {
		t.Fatalf("the entries are %q, want the wait %s runs B between its restore and the evacuation of %s", entries, first, second)
	}
}

func TestTheWayToTheNextUpdate(t *testing.T) {
	// The nodes' provider never says what it offers.
	mute := func(c *model.Cluster) *model.Cluster {
		for _, name := range threeNodes {
			withNode(c, name, func(n *incusos.Node) { n.Provider.Name = "operations-center" })
		}

		return c
	}

	// planned has node-2's last check at checked, so that one an hour later is a new one.
	planned := func() *model.Cluster {
		return lastChecked(updatable(t), "node-2", checked, "OS update check completed")
	}

	// A resume finds that node-2, which was rolled, has checked for updates by itself, and node-3 as change leaves it.
	left := func(change func(c *model.Cluster)) *model.Cluster {
		c := rebootedOnto(stagedOnAll(offered(updatable(t), "C"), "B"), "B", "node-2")
		withNode(lastChecked(c, "node-2", checked.Add(time.Hour), "OS update check completed"), "node-2", func(n *incusos.Node) { n.NextRelease = "C" })
		change(c)

		return withStatus(c, "node-3", model.Evacuated)
	}

	began := slices.Concat([]string{"check node-1", "check node-2", "check node-3"}, roll("node-2"), []string{"evacuate node-3"})

	for name, tc := range map[string]struct {
		planned, live *model.Cluster
		began         []string
		wait, gate    string // where the update stops, and which of the next one's gates refuses at once
		first         string // what comes before the next update
		run           func(live *model.Cluster)
	}{
		"with a member Evacuated that hasn't rebooted": {
			planned: planned(),
			live:    left(func(*model.Cluster) {}),
			began:   began,
			wait:    "node-2 staged B",
			gate:    "no member is evacuated",
			first:   "virga incusos reboot node-3 once every other member is Online",
			run:     func(live *model.Cluster) { act(t, live, "reboot node-3"); act(t, live, "restore node-3") },
		},
		"with a member Evacuated that has": {
			planned: planned(),
			live:    left(func(c *model.Cluster) { rebootedOnto(c, "B", "node-3") }),
			began:   append(began, "reboot node-3"),
			wait:    "node-2 staged B",
			gate:    "no member is evacuated",
			first:   "incus cluster restore <remote>:node-3",
			run:     func(live *model.Cluster) { act(t, live, "restore node-3") },
		},
		"with a provider that doesn't say what it offers": {
			planned: mute(stagedOnAll(updatable(t), "B")),
			live:    mute(rebootedOnto(stagedOnAll(updatable(t), "B"), "C", "node-2")),
			wait:    "node-2 runs B",
			gate:    "the provider offers a release",
			first:   "virga incusos update --stage-only",
			run:     func(live *model.Cluster) { stagedOnAll(live, "C") },
		},
	} {
		t.Run(name, func(t *testing.T) {
			next := func() *plan.Plan { return updatePlan(tc.live, incusos.UpdateArgs{}, nil) }

			w := waitOf(t, updatePlan(tc.planned, incusos.UpdateArgs{}, tc.began), tc.wait)
			if w.OnFailure == nil {
				t.Fatalf("the wait %s says nothing when it fails with %v", w.Name, w.Check(tc.live))
			}

			got, want := w.OnFailure(w.Check(tc.live)), "Run virga operation abandon, then "+tc.first+", then the update again, which brings every member to the newest release"
			if got != want {
				t.Errorf("the way on is %q, want %q", got, want)
			}

			err := gateOf(t, next(), tc.gate)(tc.live)
			if err == nil {
				t.Errorf("the next update's gate %s holds at once, want it to need %s", tc.gate, tc.first)
			}

			tc.run(tc.live)
			requireGatesHold(t, next(), tc.live)

			again := incusos.StartOverAdvice(tc.live)
			if again != "Run virga operation abandon and the update again" {
				t.Errorf("once that is done the way on is %q, want the update alone", again)
			}
		})
	}
}

// orderer constrains the order an update reboots the members in.
type orderer struct {
	incusos.Module

	before []plan.Before
	err    error
}

func (o orderer) MemberOrder(*model.Cluster) ([]plan.Before, error) {
	return o.before, o.err
}

func TestRollOrder(t *testing.T) {
	c := updatable(t)
	roles := map[string][]string{"node-1": {"database-leader"}, "node-2": {"database"}, "node-3": nil}

	for name, r := range roles {
		m := c.Members[name]
		m.Roles = r
		c.Members[name] = m
	}

	requireNames(t, "reboots", stepsNamed(updatePlan(c, incusos.UpdateArgs{}, nil), "reboot "), []string{"reboot node-3", "reboot node-2", "reboot node-1"})

	c = ledBy(updatable(t), "node-2")
	requireNames(t, "reboots", stepsNamed(updatePlan(c, incusos.UpdateArgs{}, nil), "reboot "), []string{"reboot node-1", "reboot node-3", "reboot node-2"})

	c = updatable(t)
	first := orderer{before: []plan.Before{{First: "node-1", Then: "node-2", Why: "node-1 runs the controller"}, {First: "node-9", Then: "node-3", Why: "gone"}}}
	p := updatePlan(c, incusos.UpdateArgs{}, nil, first)
	requireNames(t, "reboots", stepsNamed(p, "reboot "), []string{"reboot node-3", "reboot node-1", "reboot node-2"})
	requireGatesHold(t, p, c)

	loop := orderer{before: []plan.Before{{First: "node-2", Then: "node-1", Why: "x"}}}
	p = updatePlan(c, incusos.UpdateArgs{}, nil, first, loop)
	requireFails(t, gateOf(t, p, "the order among members holds")(c), "node-1 before node-2 (node-1 runs the controller), node-2 before node-1 (x)")
	requireNames(t, "reboots", stepsNamed(p, "reboot "), []string{"reboot node-2", "reboot node-3", "reboot node-1"})
}

func TestAnOrderNotKnownFailsItsGate(t *testing.T) {
	const gate = "the order among members holds"

	c := updatable(t)
	known := []plan.Before{{First: "node-1", Then: "node-2", Why: "x"}}
	unknown := orderer{before: known, err: model.Unjudged(errors.New("no lists"), "the lists are read")}

	p := updatePlan(c, incusos.UpdateArgs{}, nil, unknown)
	err := gateOf(t, p, gate)(c)
	requireFails(t, err, "no lists")

	on, _ := model.WaitsOn(err)
	if on != "the lists are read" {
		t.Errorf("the gate waits on %q, want the gate its module names", on)
	}

	requireNames(t, "reboots", stepsNamed(p, "reboot "), []string{"reboot node-3", "reboot node-1", "reboot node-2"})

	// An order that can't hold and a module that only fails are refusals of their own.
	for want, other := range map[string]orderer{
		"the order among members can't hold: node-1 before node-2 (x), node-2 before node-1 (y)": {before: []plan.Before{{First: "node-2", Then: "node-1", Why: "y"}}},
		"no lists, no route" + runAgain: {err: errors.New("no route")},
	} {
		err := gateOf(t, updatePlan(c, incusos.UpdateArgs{}, nil, unknown, other), gate)(c)

		_, unjudged := model.WaitsOn(err)
		if err == nil || err.Error() != want || unjudged {
			t.Errorf("the gate returned %v, not judged: %t, want it judged and failed with %q", err, unjudged, want)
		}
	}
}

// The gate of an update with a module that can't tell whether a member has to reboot, and the postcondition.
const (
	rebootsKnown = "whether each member has to reboot is known"
	noneLeft     = "no member is left to reboot"

	runAgain = ". Run the update again" // the way on of the gate
	nextOne  = ". The next update does that"
)

func TestAnUpdateThatCannotTellIsRefused(t *testing.T) {
	const reported = "the satellites are up"

	away := func(member string) error { return model.Unjudged(errors.New(member+" is away"), reported) }
	unread := model.Unjudged(errors.New("no lists"), reported)

	current := running(updatable(t), "B")
	behind := withNode(running(updatable(t), "B"), "node-1", func(n *incusos.Node) { n.Release, n.NextRelease = "A", "B" })
	staging := withNode(running(updatable(t), "B"), "node-1", func(n *incusos.Node) { n.NextRelease = "C" })

	for name, tc := range map[string]struct {
		c       *model.Cluster
		needs   []string
		unknown map[string]error
		want    string // the gate's reason, "" without the gate
		waitsOn string
		reboots []string
	}{
		"one unknown":                             {c: current, unknown: map[string]error{"node-2": away("node-2")}, want: "node-2 is away", waitsOn: reported},
		"one reason for every member":             {c: current, unknown: map[string]error{"node-1": unread, "node-2": unread, "node-3": unread}, want: "no lists", waitsOn: reported},
		"two reasons that one gate reports":       {c: current, unknown: map[string]error{"node-2": away("node-2"), "node-3": away("node-3")}, want: "node-2 is away, node-3 is away", waitsOn: reported},
		"two reasons, one that no gate reports":   {c: current, unknown: map[string]error{"node-2": away("node-2"), "node-3": errors.New("not listed")}, want: "node-2 is away, not listed"},
		"one unknown beside a member to reboot":   {c: behind, unknown: map[string]error{"node-2": away("node-2")}, want: "node-2 is away", waitsOn: reported, reboots: []string{"reboot node-1"}},
		"one unknown beside a member to stage":    {c: staging, unknown: map[string]error{"node-2": away("node-2")}, want: "node-2 is away", waitsOn: reported},
		"unknown of a member on another release":  {c: behind, unknown: map[string]error{"node-1": away("node-1")}, reboots: []string{"reboot node-1"}},
		"unknown of a member that is needed also": {c: current, needs: []string{"node-1"}, unknown: map[string]error{"node-1": away("node-1")}, reboots: []string{"reboot node-1"}},
	} {
		t.Run(name, func(t *testing.T) {
			for _, a := range []incusos.UpdateArgs{{}, {StageOnly: true}} {
				p, known := updatePlan(tc.c, a, nil, needing{members: tc.needs, why: tc.unknown}), updatePlan(tc.c, a, nil, needing{members: tc.needs})
				requireNames(t, "entries", entryKinds(p), entryKinds(known))

				requireNames(t, "postconditions", checkNames(p.Posts()), checkNames(known.Posts()))

				if !a.StageOnly {
					requireNames(t, "reboots", stepsNamed(p, "reboot "), tc.reboots)
				}

				// --stage-only reboots no one, and says nothing of it where it has work.
				if tc.want == "" || a.StageOnly && tc.c != current {
					requireNames(t, "gates", checkNames(p.Gates()), checkNames(known.Gates()))

					continue
				}

				err := gateOf(t, p, rebootsKnown)(tc.c)

				on, _ := model.WaitsOn(err)
				if err == nil || err.Error() != tc.want+runAgain || on != tc.waitsOn {
					t.Errorf("with %+v the gate returned %v and waits on %q, want %q and %q", a, err, on, tc.want+runAgain, tc.waitsOn)
				}

				if p.Within(rebootsKnown) != 10*time.Second {
					t.Errorf("with %+v the gate has %s to hold, want 10 seconds", a, p.Within(rebootsKnown))
				}
			}
		})
	}
}

func TestAnUpdateAsksAgainWhoReboots(t *testing.T) {
	const planned = "node-2 has to reboot, which this update was planned without"

	c := running(updatable(t), "B")
	away := errors.New("node-3 is away")
	old := map[string]error{"node-2": errors.New("it is old")}

	const later = " once a newer release is out"

	waits := map[string]error{"node-2": incusos.WaitsFor(errors.New("it is old"), "a newer release is out")}

	for name, tc := range map[string]struct {
		now        needing
		gate, post string // "" when it holds
		final      bool   // the gate refuses at once
	}{
		"known":                             {needing{}, "", "", false},
		"known, and another unknown by now": {needing{why: map[string]error{"node-3": away}}, "", "node-3 is away", false},
		"known, and another to reboot":      {needing{members: []string{"node-3"}}, "", "node-3 has to reboot" + nextOne, false},
		"still unknown":                     {needing{why: map[string]error{"node-2": errors.New("no lists")}}, "no lists" + runAgain, "no lists", false},
		"to reboot":                         {needing{members: []string{"node-2"}}, planned + runAgain, "node-2 has to reboot" + nextOne, true},
		"to reboot, and why":                {needing{members: []string{"node-2"}, why: old}, planned + ": it is old" + runAgain, "node-2 has to reboot: it is old" + nextOne, true},
		"to reboot, and not yet":            {needing{members: []string{"node-2"}, why: waits}, planned + ": it is old" + runAgain + later, "node-2 has to reboot: it is old" + nextOne + later, true},
		"to reboot, and another not yet": {
			needing{members: []string{"node-2", "node-3"}, why: waits},
			planned + ": it is old" + runAgain + later,
			"node-2 has to reboot: it is old, node-3 has to reboot" + nextOne + later,
			true,
		},
		"to reboot, and another too": {needing{members: []string{"node-2", "node-3"}}, planned + runAgain, "node-2 has to reboot, node-3 has to reboot" + nextOne, true},
	} {
		t.Run(name, func(t *testing.T) {
			hook := &needing{why: map[string]error{"node-2": errors.New("node-2 is away")}}
			first, resumed := updatePlan(c, incusos.UpdateArgs{}, nil, hook), updatePlan(c, incusos.UpdateArgs{}, []string{"check node-1"}, hook)

			// What a first run's gate let pass is no refusal of its resume.
			if slices.Contains(checkNames(resumed.Gates()), rebootsKnown) {
				t.Errorf("a resume has the gates %q, want none named %s", checkNames(resumed.Gates()), rebootsKnown)
			}

			*hook = tc.now

			requireSays(t, "the gate", gateOf(t, first, rebootsKnown)(c), tc.gate, tc.final)

			// A member can still be on its way into a reboot when a postcondition is asked.
			requireSays(t, "the postcondition", postOf(t, first, noneLeft)(c), tc.post, false)
			requireSays(t, "a resume's postcondition", postOf(t, resumed, noneLeft)(c), tc.post, false)

			unread := running(updatable(t), "B")
			unread.MembersUnread = "no route"

			if postOf(t, first, noneLeft)(unread) == nil {
				t.Error("the postcondition holds without the member list, want it to fail")
			}
		})
	}
}

// requireSays fails the test unless err, of what, has the text want, or is nil for "", and is marked as final or not.
func requireSays(t *testing.T, what string, err error, want string, final bool) {
	t.Helper()

	got := ""
	if err != nil {
		got = err.Error()
	}

	if got != want || errors.Is(err, model.ErrWontRecover) != final {
		t.Errorf("%s returned %q, for good: %t, want %q, for good: %t", what, got, errors.Is(err, model.ErrWontRecover), want, final)
	}
}

// What isn't known of node-3 may take 10 seconds, and the reboot of node-2 is missing whatever comes of it.
func TestAMemberToRebootBesideOneUnknown(t *testing.T) {
	c := running(updatable(t), "B")
	node3 := errors.New("node-3 is away")
	hook := &needing{why: map[string]error{"node-2": errors.New("node-2 is away"), "node-3": node3}}
	p := updatePlan(c, incusos.UpdateArgs{}, nil, hook)

	*hook = needing{members: []string{"node-2"}, why: map[string]error{"node-3": node3}}

	requireSays(t, "the gate", gateOf(t, p, rebootsKnown)(c), "node-2 has to reboot, which this update was planned without"+runAgain, true)
	requireSays(t, "the postcondition", postOf(t, p, noneLeft)(c), "node-2 has to reboot"+nextOne+", node-3 is away", false)
}

func TestAnUpdateLeavesNoMemberToReboot(t *testing.T) {
	for what, c := range map[string]*model.Cluster{"nothing to do": running(updatable(t), "B"), "every member to update": updatable(t)} {
		bare := checkNames(updatePlan(c, incusos.UpdateArgs{}, nil).Posts())
		requireNames(t, "postconditions with "+what, checkNames(updatePlan(c, incusos.UpdateArgs{}, nil, needing{}).Posts()), append(bare, noneLeft))

		if slices.Contains(bare, noneLeft) {
			t.Errorf("with %s and no module that can need a reboot the postconditions are %q, want none named %s", what, bare, noneLeft)
		}

		staged := checkNames(updatePlan(c, incusos.UpdateArgs{StageOnly: true}, nil, needing{}).Posts())
		if slices.Contains(staged, noneLeft) {
			t.Errorf("with %s and --stage-only the postconditions are %q, want none named %s", what, staged, noneLeft)
		}
	}
}

// Where the members have staged a newer release by themselves, the target is still the one that was planned.
func TestTheModulesAreAskedForThePlannedRelease(t *testing.T) {
	c, now := running(updatable(t), "B"), stagedOnAll(running(updatable(t), "B"), "C")
	incusos.From(now).Offers = nil

	hook := &needing{why: map[string]error{"node-2": errors.New("node-2 is away")}, asked: map[string]bool{}}
	p := updatePlan(c, incusos.UpdateArgs{}, nil, hook)

	for what, ask := range map[string]func(){
		"the plan":          func() { updatePlan(c, incusos.UpdateArgs{}, nil, hook) },
		"the gate":          func() { _ = gateOf(t, p, rebootsKnown)(now) },
		"the postcondition": func() { _ = postOf(t, p, noneLeft)(now) },
	} {
		clear(hook.asked)
		ask()

		if !maps.Equal(hook.asked, map[string]bool{"B": true}) {
			t.Errorf("%s asked for the releases %v, want B", what, hook.asked)
		}
	}
}

func TestAnOrderNotKnownForTheSameReason(t *testing.T) {
	const order = "the order among members holds"

	unread := model.Unjudged(errors.New("no lists"), "the lists are read")
	loop := []plan.Before{{First: "node-1", Then: "node-2", Why: "x"}, {First: "node-2", Then: "node-1", Why: "y"}}

	current := running(updatable(t), "B")

	for name, tc := range map[string]struct {
		c       *model.Cluster
		orderer orderer
		want    string
		waitsOn string
	}{
		"the same reason":          {current, orderer{err: unread}, "no lists" + runAgain, rebootsKnown},
		"another reason":           {current, orderer{err: errors.New("no route")}, "no route" + runAgain, ""},
		"an order that can't hold": {current, orderer{before: loop, err: unread}, "the order among members can't hold: node-1 before node-2 (x), node-2 before node-1 (y)", ""},
		"every member behind":      {updatable(t), orderer{err: unread}, "no lists" + runAgain, "the lists are read"},
	} {
		p := updatePlan(tc.c, incusos.UpdateArgs{}, nil, needing{why: map[string]error{"node-2": unread}}, tc.orderer)
		err := gateOf(t, p, order)(tc.c)

		on, _ := model.WaitsOn(err)
		// The plan can't pass later, so the other gate doesn't wait either.
		if p.Within(rebootsKnown) != 0 {
			t.Errorf("with %s the gate %s has %s to hold, want none", name, rebootsKnown, p.Within(rebootsKnown))
		}

		if err == nil || err.Error() != tc.want || on != tc.waitsOn {
			t.Errorf("with %s the gate returned %v and waits on %q, want %q and %q", name, err, on, tc.want, tc.waitsOn)
		}
	}
}

func TestUpdateGates(t *testing.T) {
	const first = "every member is online, answers on its IncusOS API and is ready"

	offline := withStatus(updatable(t), "node-2", model.Offline)
	requireFails(t, gateOf(t, updatePlan(offline, incusos.UpdateArgs{}, nil), first)(offline), "node-2")

	blocked := withStatus(updatable(t), "node-2", model.Blocked)
	requireFails(t, gateOf(t, updatePlan(blocked, incusos.UpdateArgs{}, nil), first)(blocked), "node-2 is Blocked")
	requireHolds(t, "with a check begun, the first gate", gateOf(t, updatePlan(blocked, incusos.UpdateArgs{}, []string{"check node-1"}), first)(blocked))

	withNode(blocked, "node-1", func(n *incusos.Node) { n.NextRelease = "B" })
	requireHolds(t, "with node-1's B staged, the first gate", gateOf(t, updatePlan(blocked, incusos.UpdateArgs{}, nil), first)(blocked))

	for what, change := range map[string]func(n *incusos.Node){
		"unread":    func(n *incusos.Node) { n.Unread = "connection refused" },
		"not ready": func(n *incusos.Node) { n.Ready = false },
	} {
		down := withNode(updatable(t), "node-2", change)
		requireFails(t, gateOf(t, updatePlan(down, incusos.UpdateArgs{}, nil), first)(down), "node-2")
		requireHolds(t, "with node-2 "+what+" once its reboot began, the first gate", gateOf(t, updatePlan(down, incusos.UpdateArgs{}, []string{"reboot node-2"}), first)(down))
	}

	evacuated := withStatus(updatable(t), "node-2", model.Evacuated)
	requireHolds(t, "with node-2 Evacuated, the first gate", gateOf(t, updatePlan(evacuated, incusos.UpdateArgs{}, nil), first)(evacuated))
	requireFails(t, gateOf(t, updatePlan(evacuated, incusos.UpdateArgs{}, nil), "no member is evacuated")(evacuated), "virga incusos reboot node-2")
	requireHolds(t, "with node-2's evacuation begun, no member is evacuated", gateOf(t, updatePlan(evacuated, incusos.UpdateArgs{}, []string{"evacuate node-2"}), "no member is evacuated")(evacuated))

	// What an earlier run began may still be under way.
	for status, step := range map[model.MemberStatus]string{model.Evacuating: "evacuate node-2", model.Restoring: "reboot node-2"} {
		busy := withStatus(updatable(t), "node-2", status)
		requireFails(t, gateOf(t, updatePlan(busy, incusos.UpdateArgs{}, nil), first)(busy), fmt.Sprintf("node-2 is %s", status))
		requireGatesHold(t, updatePlan(busy, incusos.UpdateArgs{}, []string{step}), busy)
	}

	unknown := updatable(t)
	withNode(unknown, "node-1", func(n *incusos.Node) { n.Provider.Name = "operations-center" })
	withNode(unknown, "node-2", func(n *incusos.Node) { n.Provider.Name = "operations-center" })
	withNode(unknown, "node-3", func(n *incusos.Node) { n.Provider.Name = "operations-center" })

	p := updatePlan(unknown, incusos.UpdateArgs{}, nil)
	requireFails(t, gateOf(t, p, "the provider offers a release")(unknown), "provider operations-center doesn't say what it offers")

	if len(p.Entries()) > 0 {
		t.Fatalf("with the target unknown the entries are %q, want none", entryKinds(p))
	}

	requireHolds(t, "with --stage-only, the provider offers a release", gateOf(t, updatePlan(unknown, incusos.UpdateArgs{StageOnly: true}, nil), "the provider offers a release")(unknown))

	newer := running(updatable(t), "C", "node-2")
	for _, a := range []incusos.UpdateArgs{{}, {StageOnly: true}} {
		p := updatePlan(newer, a, nil)
		requireFails(t, gateOf(t, p, "the provider offers a release")(newer), "older than what runs on node-2 (C)")

		if len(p.Entries()) > 0 {
			t.Fatalf("with %+v and node-2 on a release newer than the offer the entries are %q, want none", a, entryKinds(p))
		}
	}

	linstor := withNode(updatable(t), "node-1", func(n *incusos.Node) { n.Applications["incus-linstor"] = incusos.Application{Version: "1.0"} })
	for _, a := range []incusos.UpdateArgs{{}, {StageOnly: true}} {
		requireFails(t, gateOf(t, updatePlan(linstor, a, nil), "no node runs incus-linstor")(linstor), "node-1 runs incus-linstor")
	}

	covered := plan.New([]module.Module{incusos.Module{}, cluster.Module{}, hooked.Module{Label: "linstor"}})
	incusos.Update.With(incusos.UpdateArgs{}).Plan(covered, linstor)
	incusos.Reboot.With(incusos.RebootArgs{Member: "node-2"}).Plan(covered, linstor)

	if slices.Contains(checkNames(covered.Gates()), "no node runs incus-linstor") {
		t.Errorf("with a module linstor the gates of an update and a reboot are %q, want none on incus-linstor", checkNames(covered.Gates()))
	}

	runsLinstor := func(n *incusos.Node) { n.Applications["incus-linstor"] = incusos.Application{Version: "1.0"} }
	outsider := withOutsider(updatable(t), "own", runsLinstor)
	requireHolds(t, "with node-4 an outsider that runs it, no node runs incus-linstor", gateOf(t, updatePlan(outsider, incusos.UpdateArgs{}, nil), "no node runs incus-linstor")(outsider))
	requireHolds(t, "in a reboot, no node runs incus-linstor", gateOf(t, rebootPlan(outsider, "node-2"), "no node runs incus-linstor")(outsider))

	unjoined := withOutsider(updatable(t), "", runsLinstor)
	requireFails(t, gateOf(t, updatePlan(unjoined, incusos.UpdateArgs{}, nil), "no node runs incus-linstor")(unjoined), "node-4 runs incus-linstor")

	rebooting := updatable(t)
	for _, node := range []string{"node-1", "node-3"} {
		withNode(rebooting, node, func(n *incusos.Node) { n.Update.AutoReboot = true })
	}

	for _, a := range []incusos.UpdateArgs{{}, {StageOnly: true}} {
		err := gateOf(t, updatePlan(rebooting, a, nil), "no member reboots by itself after an update")(rebooting)
		requireFails(t, err, "IncusOS on node-1, node-3 reboots by itself once it has staged an update, with no evacuation")
		requireFails(t, err, "Virga doesn't change a node's update settings (auto_reboot in PUT /1.0/system/update)")
	}
}

func TestGatesWithoutTheMemberList(t *testing.T) {
	const ready, notEvacuated = "every member is online, answers on its IncusOS API and is ready", "no member is evacuated"

	update := func(began ...string) *plan.Plan { return updatePlan(updatable(t), incusos.UpdateArgs{}, began) }
	reboot := func(began ...string) *plan.Plan { return rebootPlan(updatable(t), "node-2", began...) }

	cases := []struct {
		name string
		p    *plan.Plan
		fail []string // the gates that do, none when nothing left takes a member down before a wait reads the list
	}{
		{"a reboot", reboot(), []string{"node-2 is a member and answers", "node-2 is online or evacuated", "every member but node-2 is online"}},
		{"a reboot that evacuated", reboot("evacuate node-2"), []string{"node-2 is a member and answers", "node-2 is online or evacuated", "every member but node-2 is online"}},
		{"a reboot under way", reboot("evacuate node-2", "reboot node-2"), nil},
		{"an update", update(), []string{ready, notEvacuated}},
		{"an update that stages", update("check node-1"), []string{ready, notEvacuated}},
		{"an update whose first member is Evacuated", update("evacuate node-2"), []string{ready, notEvacuated}},
		{"an update whose first member reboots", update("evacuate node-2", "reboot node-2"), nil},
		{"an update whose second member is Evacuated", update(append(roll("node-2"), "evacuate node-3")...), []string{ready, notEvacuated}},
		{"an update whose second member reboots", update(append(roll("node-2"), "evacuate node-3", "reboot node-3")...), nil},
	}

	for _, tc := range cases {
		for want, live := range map[error]*model.Cluster{model.ErrMembersUnread: listless(updatable(t)), model.ErrNoCluster: silent(updatable(t))} {
			var failed []string

			for _, g := range tc.p.Gates() {
				err := g.Check(live)
				if err != nil {
					failed = append(failed, g.Name)
				}

				if err != nil && !errors.Is(err, want) {
					t.Errorf("%s: the gate %s says %v, want %v", tc.name, g.Name, err, want)
				}
			}

			requireNames(t, fmt.Sprintf("gates that fail for %s with %v", tc.name, want), failed, tc.fail)
		}
	}
}

func TestWaitsAndPostconditionsWithoutTheMemberList(t *testing.T) {
	unknown := offered(updatable(t), "")
	incusos.From(unknown).Offers = nil

	update := updatePlan(updatable(t), incusos.UpdateArgs{}, nil)
	for name, p := range map[string]*plan.Plan{
		"an update":                       update,
		"one that stages":                 updatePlan(updatable(t), incusos.UpdateArgs{StageOnly: true}, nil),
		"one that stages what is offered": updatePlan(unknown, incusos.UpdateArgs{StageOnly: true}, nil),
	} {
		own := slices.DeleteFunc(p.Posts(), func(post model.NamedCheck) bool { return strings.HasPrefix(post.Name, "what ran on ") })
		if len(own) != 2 {
			t.Fatalf("the module's postconditions of %s are %q, want two", name, checkNames(own))
		}

		for _, post := range own {
			err := post.Check(listless(updatable(t)))
			if !errors.Is(err, model.ErrMembersUnread) {
				t.Errorf("the postcondition %s of %s = %v, want ErrMembersUnread", post.Name, name, err)
			}
		}
	}

	for _, wait := range []string{"every member is online", "every member but node-2 is online", "every member but node-2 is still up", "node-2 is ready and back in the cluster"} {
		err := waitOf(t, update, wait).Check(listless(updatable(t)))
		if !errors.Is(err, model.ErrMembersUnread) {
			t.Errorf("the wait %s = %v, want ErrMembersUnread", wait, err)
		}
	}
}

func TestAnUpdateWithoutTheMemberListIsNotUpToDate(t *testing.T) {
	c := listless(running(updatable(t), "B"))
	p := updatePlan(c, incusos.UpdateArgs{}, nil)

	requireFails(t, gateOf(t, p, "the provider offers a release")(c), "Virga couldn't read the IncusOS API of any member")

	if len(p.Notes()) > 0 || len(p.Entries()) > 0 || len(p.Posts()) > 0 {
		t.Errorf("the plan has the notes %q, the entries %q and the postconditions %q, want none", p.Notes(), entryKinds(p), checkNames(p.Posts()))
	}

	if incusos.UpToDate(c, "B") || !incusos.UpToDate(running(updatable(t), "B"), "B") {
		t.Errorf("upToDate() is %t without the list and %t with every member on B, want false and true", incusos.UpToDate(c, "B"), incusos.UpToDate(running(updatable(t), "B"), "B"))
	}
}

func TestAnUpdateSaysHowAnEvacuatedMemberGoesOn(t *testing.T) {
	live := withStatus(withStatus(stagedOnAll(updatable(t), "B"), "node-2", model.Evacuated), "node-3", model.Offline)
	err := gateOf(t, updatePlan(updatable(t), incusos.UpdateArgs{}, []string{"evacuate node-2"}), "every member is online, answers on its IncusOS API and is ready")(live)

	requireFails(t, err, "node-3 is Offline")
	requireFails(t, err, "node-2 is still Evacuated. Once the other members are back, go on with virga operation resume. When one of them is lost for good, run virga operation abandon, then incus cluster restore <remote>:node-2, then virga cluster remove <lost member>")

	p := updatePlan(updatable(t), incusos.UpdateArgs{}, []string{"evacuate node-2", "reboot node-2", "evacuate node-1"})
	requireFails(t, gateOf(t, p, "every member is online, answers on its IncusOS API and is ready")(listless(updatable(t))), "node-1 may still be Evacuated. Once")
}

func TestARebootNamesNoWayOnBeforeAnEvacuation(t *testing.T) {
	const others = "every member but node-2 is online"

	for name, p := range map[string]*plan.Plan{
		"a first run":                 rebootPlan(updatable(t), "node-2"),
		"a resume of an earlier wait": rebootPlan(updatable(t), "node-2", "a hook's step"),
	} {
		err := gateOf(t, p, others)(listless(updatable(t)))
		if err == nil || strings.Contains(err.Error(), "Evacuated") || waitOf(t, p, others).OnFailure != nil {
			t.Errorf("%s: the gate %s = %v, want it and the wait of that name without a word on an evacuation", name, others, err)
		}
	}
}

// postOf is the check of p's postcondition name.
func postOf(t *testing.T, p *plan.Plan, name string) model.Check {
	t.Helper()

	for _, post := range p.Posts() {
		if post.Name == name {
			return post.Check
		}
	}

	t.Fatalf("the plan has no postcondition %s, it has %q", name, checkNames(p.Posts()))

	return nil
}

func TestStageWithTheTargetUnknown(t *testing.T) {
	// onReal is a real cluster's model without an offer, with node-1's last check begun at when, its status status.
	onReal := func(when time.Time, status string) *model.Cluster {
		c := updatable(t)
		s := incusos.From(c)
		s.Virtual, s.Offers = false, nil

		return lastChecked(c, "node-1", when, status)
	}

	p := updatePlan(onReal(checked, "OS update check completed"), incusos.UpdateArgs{StageOnly: true}, nil)
	finished := waitOf(t, p, "node-1 finished its check").Check
	later := checked.Add(time.Minute)

	for _, status := range []string{"OS update check completed", "IncusOS has been updated to version B"} {
		requireHolds(t, "with a check since that ended "+status+", the wait", finished(onReal(later, status)))
	}

	requireGivesUp(t, finished(onReal(later, "Failed to check for OS updates")), "node-1's check ended on: Failed to check for OS updates")

	done := stepOf(t, p, "check node-1").Done
	requireHolds(t, "with a check since that finished, the check's Done", done(onReal(later, "OS update check completed")))
	requireFails(t, done(onReal(later, "Failed to check for OS updates")), "node-1's check ended on: Failed to check for OS updates")

	for what, c := range map[string]*model.Cluster{
		"a check under way":               onReal(later, "Checking for OS updates"),
		"the check the plan saw finished": onReal(checked, "OS update check completed"),
		"an older check finished":         onReal(checked.Add(-time.Hour), "OS update check completed"),
		"node-1 unread":                   withNode(onReal(later, "OS update check completed"), "node-1", func(n *incusos.Node) { n.Unread = "connection refused" }),
	} {
		requireGoesOn(t, what, finished(c))
	}

	staged := postOf(t, p, "the members staged one release")
	requireHolds(t, "with B staged on every member, the postcondition", staged(stagedOnAll(onReal(later, "OS update check completed"), "B")))

	two := withNode(stagedOnAll(onReal(later, "OS update check completed"), "B"), "node-2", func(n *incusos.Node) { n.NextRelease = "C" })
	requireFails(t, staged(two), "node-1 has staged B, node-2 has staged C, node-3 has staged B")

	unread := withNode(stagedOnAll(onReal(later, "OS update check completed"), "B"), "node-3", func(n *incusos.Node) { n.Unread = "connection refused" })
	requireFails(t, staged(unread), "node-3 doesn't answer: connection refused")
}

// lastChecked is c with node's last check begun at when, its status status and no in_progress, so that the status says whether it ended.
func lastChecked(c *model.Cluster, node string, when time.Time, status string) *model.Cluster {
	return withNode(c, node, func(n *incusos.Node) {
		n.Update.LastCheck, n.Update.Status, n.Update.InProgress = when, status, nil
	})
}

func TestResumeOfAnUpdateWithTheTargetUnknown(t *testing.T) {
	const gate = "the provider offers a release"

	first := updatable(t)
	incusos.From(first).Offers[0] = incusos.Offer{ServerURL: mirror, Channel: "stable", Unread: "connection refused"}

	began := []string{"check node-1"}

	err := gateOf(t, updatePlan(first, incusos.UpdateArgs{}, began), gate)(updatable(t))
	requireFails(t, err, "the index at "+mirror+" couldn't be read when the update began: connection refused. With --stage-only")

	p := updatePlan(first, incusos.UpdateArgs{StageOnly: true}, began)
	requireHolds(t, "with --stage-only and no release on the channel since, the gate", gateOf(t, p, gate)(offered(updatable(t), "")))
}

func TestCheckStepDone(t *testing.T) {
	planned := lastChecked(updatable(t), "node-1", checked, "OS update check completed")
	done := stepOf(t, updatePlan(planned, incusos.UpdateArgs{}, nil), "check node-1").Done
	later := checked.Add(time.Minute)

	requireHolds(t, "with B staged, the check's Done", done(withNode(lastChecked(updatable(t), "node-1", checked, "OS update check completed"), "node-1", func(n *incusos.Node) { n.NextRelease = "B" })))
	requireFails(t, done(lastChecked(updatable(t), "node-1", checked, "OS update check completed")), "node-1")
	requireHolds(t, "with a check begun since, the check's Done", done(lastChecked(updatable(t), "node-1", later, "Checking for OS updates")))
	requireFails(t, done(lastChecked(updatable(t), "node-1", later, "Failed to check for OS updates")), "node-1's check ended on: Failed to check for OS updates")
	requireFails(t, done(lastChecked(updatable(t), "node-1", later, "OS update check completed")), "node-1's check ended on: OS update check completed")
	for _, status := range []string{"Failed to reload application 'incus'", "Failed to reload application", "Failed to load application", "Failed to start application"} {
		requireHolds(t, "with "+status+" since, the check's Done", done(lastChecked(updatable(t), "node-1", later, status)))
	}
}

// stageWaitOfB is the wait for node-1 to stage B, planned on a model whose node-1 finished its check at checked.
func stageWaitOfB(t *testing.T) model.Check {
	t.Helper()

	planned := lastChecked(updatable(t), "node-1", checked, "OS update check completed")

	return waitOf(t, updatePlan(planned, incusos.UpdateArgs{}, nil), "node-1 staged B").Check
}

// checkedSince is a live model whose node-1 began a check after checked, its status status and its in_progress as given.
func checkedSince(t *testing.T, status string, inProgress *bool) *model.Cluster {
	t.Helper()

	c := lastChecked(updatable(t), "node-1", checked.Add(time.Minute), status)

	return withNode(c, "node-1", func(n *incusos.Node) { n.Update.InProgress = inProgress })
}

// requireGoesOn fails unless err is one that waiting may fix.
func requireGoesOn(t *testing.T, what string, err error) {
	t.Helper()

	if err == nil || errors.Is(err, model.ErrWontRecover) {
		t.Fatalf("%s: the wait returned %v, want an error that waiting may fix", what, err)
	}
}

// requireGivesUp fails unless err is one that waiting won't fix and contains want.
func requireGivesUp(t *testing.T, err error, want string) {
	t.Helper()

	if !errors.Is(err, model.ErrWontRecover) {
		t.Fatalf("the wait returned %v, want it to give up", err)
	}

	requireFails(t, err, want)
}

func TestStageWaitOnEachStatus(t *testing.T) {
	check := stageWaitOfB(t)

	for _, status := range []string{
		"Checking for Secure Boot updates",
		"Secure Boot update check completed",
		"Checking for application updates",
		"Application update check completed",
		"Checking for OS updates",
		"Failed to check for update for application 'incus'",
		"Failed to reload application incus",
		"Failed to reload application",
		"Failed to load application",
		"Failed to start application",
		"Skipping update check outside of maintenance window(s), will check at the beginning of the next maintenance window in 1h0m0s",
	} {
		requireGoesOn(t, status, check(checkedSince(t, status, nil)))
	}

	requireGivesUp(t, check(checkedSince(t, "OS update check completed", nil)), "node-1 finished its check and staged A, not B")

	for _, status := range []string{"Failed to check for OS updates", "Failed to clear provider cache", "unable to reach provider: boom"} {
		requireGivesUp(t, check(checkedSince(t, status, nil)), "node-1's check ended on: "+status)
	}

	requireGivesUp(t, check(checkedSince(t, "", nil)), "node-1's check ended with an empty status")

	staged := withNode(checkedSince(t, "IncusOS has been updated to version B", nil), "node-1", func(n *incusos.Node) { n.NextRelease = "B" })
	requireHolds(t, "with B staged, the wait", check(staged))
}

func TestStageWaitOnANodeThatReportsInProgress(t *testing.T) {
	check := stageWaitOfB(t)

	requireGivesUp(t, check(checkedSince(t, "Checking for OS updates", new(false))), "node-1's check ended on: Checking for OS updates")
	requireGoesOn(t, "a check in progress", check(checkedSince(t, "OS update check completed", new(true))))
}

func TestStageWaitWhenGPUSupportIsNotOffered(t *testing.T) {
	const status = "Failed to check for update for application 'gpu-support'"

	check := stageWaitOfB(t)

	requireGivesUp(t, check(checkedSince(t, status, new(false))), "node-1's check ended on: "+status)
	requireGoesOn(t, "without in_progress", check(checkedSince(t, status, nil)))
}

func TestResumeChecksAgainAfterACheckThatStagedNothing(t *testing.T) {
	planned := lastChecked(updatable(t), "node-1", checked, "OS update check completed")
	live := checkedSince(t, "OS update check completed", nil)

	p := updatePlan(planned, incusos.UpdateArgs{}, []string{"check node-1"})

	ran := toDo(p, live)
	if !slices.Contains(ran, "check node-1") {
		t.Fatalf("the resume would run %q, want check node-1 among them", ran)
	}

	w := waitOf(t, p, "node-1 staged B")

	way := w.OnFailure(w.Check(live))
	if way != "" {
		t.Errorf("the wait goes on with %q, want nothing beside the resume", way)
	}
}

func TestUpdateHelpNamesTheTest(t *testing.T) {
	help := incusos.Update.Description()

	for _, want := range []string{"func TestUpdate(t *testing.T) {", "c.Offer(t, ", "c.Do(t, incusos.Update.With(incusos.UpdateArgs{}))", "virga test -- -run TestUpdate"} {
		if !strings.Contains(help, want) {
			t.Errorf("the update's help lacks %q:\n%s", want, help)
		}
	}

	for _, example := range incusos.Update.Examples() {
		if !strings.Contains(example, "--cluster ") {
			t.Errorf("the example %q is refused, since only a test updates an environment", example)
		}
	}
}
