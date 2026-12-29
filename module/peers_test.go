package module_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/internal/fake"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

// refuses makes node, one of formed's, refuse to pass a request to any of peers, as a member without an event connection to them does.
func refuses(node *fake.Node, peers ...string) {
	node.HandleFunc("/1.0", func(r *http.Request) (int, any) {
		if slices.Contains(peers, r.URL.Query().Get("target")) {
			return http.StatusInternalServerError, "Target cluster member is unavailable"
		}

		return http.StatusOK, server("", true, "")
	})
}

// passedOn are the requests any of nodes got to pass on to a peer.
func passedOn(nodes ...*fake.Node) []string {
	var requests []string

	for _, n := range nodes {
		for _, r := range n.Requests() {
			if strings.Contains(r, "target=") {
				requests = append(requests, r)
			}
		}
	}

	return requests
}

func TestAskPeers(t *testing.T) {
	nodes := formed(t, 3)

	err := envTarget(t, nodes).AskPeers(t.Context())
	if err != nil || len(passedOn(nodes...)) != 6 {
		t.Errorf("AskPeers() of three members that pass everything on = %v after %q, want nil after each was asked for the two others", err, passedOn(nodes...))
	}

	refuses(nodes[1], "node-1")

	err = envTarget(t, nodes).AskPeers(t.Context())
	if err == nil || err.Error() != "node-2 to node-1: Target cluster member is unavailable" {
		t.Errorf("AskPeers() with node-2 refusing node-1 = %v, want that alone", err)
	}

	err = envTarget(t, nodes).AskPeers(t.Context(), "node-1")
	if err != nil {
		t.Errorf("AskPeers(node-1 left out) with node-2 refusing node-1 = %v, want nil", err)
	}

	nodes = formed(t, 3)
	refuses(nodes[0], "node-2", "node-3")
	refuses(nodes[1], "node-1")

	err = envTarget(t, nodes).AskPeers(t.Context(), "node-1")
	if err != nil || len(passedOn(nodes[0])) != 0 || slices.Contains(passedOn(nodes...), "GET /1.0?target=node-1") {
		t.Errorf("AskPeers(node-1 left out) with node-1 refusing both = %v after %q, want nil and nothing asked of node-1 or for it", err, passedOn(nodes...))
	}
}

func TestAskPeer(t *testing.T) {
	nodes := formed(t, 3)
	refuses(nodes[0], "node-2")

	target := envTarget(t, nodes)

	err := target.AskPeer(t.Context(), "node-2")
	if err == nil || err.Error() != "node-1 to node-2: Target cluster member is unavailable" {
		t.Errorf("AskPeer(node-2) with node-1 refusing node-2 = %v, want that alone", err)
	}

	err = target.AskPeer(t.Context(), "node-3")
	if err != nil {
		t.Errorf("AskPeer(node-3) with node-1 refusing node-2 = %v, want nil", err)
	}

	nodes = formed(t, 3)
	nodes[0].Handle("/1.0/cluster/members", []api.ClusterMember{
		member("node-1", nodes[0], "Online", "Fully operational"),
		member("node-2", nodes[1], "Evacuated", "Unavailable due to maintenance"),
		member("node-3", nodes[2], "Offline", "no heartbeat"),
	})

	target = envTarget(t, nodes[:1])

	err = target.AskPeer(t.Context(), "node-2")
	got := slices.Sorted(slices.Values(passedOn(nodes...)))

	if err != nil || !slices.Equal(got, []string{"GET /1.0?target=node-1", "GET /1.0?target=node-2"}) {
		t.Errorf("AskPeer(node-2) Evacuated with node-3 Offline = %v after %q, want nil after node-1 and node-2 were asked for each other alone", err, got)
	}
}

func TestAskPeerThroughAForwardedAddressOfTheMember(t *testing.T) {
	target, entry, _ := forwarded(t)
	entry.HandleFunc("/1.0", func(r *http.Request) (int, any) {
		if slices.Contains([]string{"node-1", "node-3"}, r.URL.Query().Get("target")) {
			return http.StatusInternalServerError, "Target cluster member is unavailable"
		}

		return http.StatusOK, server("node-2", true, "")
	})

	err := target.AskPeer(t.Context(), "node-2")
	if err == nil || !slices.Equal(module.Unreached(err), []string{"node-1", "node-3"}) {
		t.Errorf("AskPeer(node-2) through node-2 refusing the others = %v, want both refusals", err)
	}
}

func TestAskPeerThroughALaterMemberThatIsEvacuated(t *testing.T) {
	cases := map[string]func(t *testing.T) (*module.Target, *fake.Node, []*fake.Node){
		"a forwarded address": forwarded,
		"its own address": func(t *testing.T) (*module.Target, *fake.Node, []*fake.Node) {
			t.Helper()

			nodes := formed(t, 3)
			nodes[0].Stop()
			nodes[2].Stop()

			return realTarget(t, nodes[1]), nodes[1], nodes
		},
	}

	for name, one := range cases {
		t.Run(name, func(t *testing.T) {
			target, entry, members := one(t)
			entry.Handle("/1.0", server("node-2", true, ""))
			entry.Handle("/1.0/cluster/members", []api.ClusterMember{
				member("node-1", members[0], "Online", "Fully operational"),
				member("node-2", members[1], "Evacuated", "Unavailable due to maintenance"),
				member("node-3", members[2], "Online", "Fully operational"),
			})

			err := target.AskPeer(t.Context(), "node-1")
			got := slices.Sorted(slices.Values(passedOn(entry)))

			if err != nil || !slices.Equal(got, []string{"GET /1.0?target=node-1", "GET /1.0?target=node-3"}) {
				t.Errorf("AskPeer(node-1) through node-2 Evacuated = %v after %q, want nil after it passed to node-1 and node-3", err, got)
			}
		})
	}
}

func TestAskPeersOfOneMember(t *testing.T) {
	err := envTarget(t, formed(t, 1)).AskPeers(t.Context())
	if err != nil {
		t.Errorf("AskPeers() of a cluster of one = %v, want nil", err)
	}

	nodes := formed(t, 3)
	refuses(nodes[2], "node-1", "node-2")

	err = envTarget(t, nodes).AskPeers(t.Context(), "node-1", "node-2")
	if err != nil || len(passedOn(nodes...)) != 0 {
		t.Errorf("AskPeers(all but node-3 left out) = %v after %q, want nil and nothing asked", err, passedOn(nodes...))
	}
}

func TestAskPeersPassesOverAMemberOnlyTheOthersReach(t *testing.T) {
	fake.Names(t)() // no name resolves

	refused := func(target *module.Target) { delete(target.Addresses, "node-3") }
	unresolved := func(target *module.Target) { target.Addresses["node-3"] = "node-3.home:8443" }

	for name, list := range map[string]func(*module.Target){"refused": refused, "unresolved": unresolved} {
		t.Run(name, func(t *testing.T) {
			nodes := formed(t, 3)
			nodes[2].Stop()

			target := envTarget(t, nodes)
			list(target)
			refuses(nodes[1], "node-3")

			err := target.AskPeers(t.Context())
			if err == nil || err.Error() != "node-2 to node-3: Target cluster member is unavailable" {
				t.Errorf("AskPeers() with node-1 alone passing to node-3 = %v, want node-2's refusal alone", err)
			}

			refuses(nodes[1])

			err = target.AskPeers(t.Context())
			if err != nil {
				t.Errorf("AskPeers() with both passing to node-3 = %v, want nil", err)
			}

			refuses(nodes[0], "node-3")
			refuses(nodes[1], "node-3")

			err = target.AskPeers(t.Context())
			if err == nil || !strings.Contains(err.Error(), "\nnode-3: ") || strings.Count(err.Error(), "\n") != 2 {
				t.Errorf("AskPeers() with neither passing to node-3 = %v, want both refusals and node-3's own failure", err)
			}
		})
	}
}

func TestAskPeersOfARealClusterWithOneAddressReachable(t *testing.T) {
	nodes := formed(t, 3)
	nodes[1].Stop()
	nodes[2].Stop()

	err := realTarget(t, nodes[0]).AskPeers(t.Context())
	if err != nil {
		t.Errorf("AskPeers() with node-1's address alone reachable and node-1 passing to both others = %v, want nil", err)
	}
}

// forwarded is a real cluster's target whose one entry isn't an address of its three members, none of which can be dialed.
func forwarded(t *testing.T) (target *module.Target, entry *fake.Node, members []*fake.Node) {
	t.Helper()

	nodes := fake.NewCluster(t, 4)
	members, entry = nodes[:3], nodes[3]

	var listed []api.ClusterMember

	for i, n := range members {
		listed = append(listed, member(fmt.Sprintf("node-%d", i+1), n, "Online", "Fully operational"))
		n.Stop()
	}

	entry.Handle("/1.0/cluster/members", listed)
	refuses(entry)

	return realTarget(t, entry), entry, members
}

func TestAskPeersThroughAnEntryThatIsNoMember(t *testing.T) {
	target, entry, _ := forwarded(t)

	err := target.AskPeers(t.Context())
	got := slices.Sorted(slices.Values(passedOn(entry)))
	want := []string{"GET /1.0?target=node-1", "GET /1.0?target=node-2", "GET /1.0?target=node-3"}

	if err != nil || !slices.Equal(got, want) {
		t.Errorf("AskPeers() with the entry passing to every member = %v after %q, want nil after %q", err, got, want)
	}

	refuses(entry, "node-2")

	err = target.AskPeers(t.Context())
	if err == nil || err.Error() != entry.Addr()+" to node-2: Target cluster member is unavailable" || !slices.Equal(module.Unreached(err), []string{"node-2"}) {
		t.Errorf("AskPeers() with the entry refusing node-2 = %v, which has %q unreached, want that refusal alone and node-2", err, module.Unreached(err))
	}

	seen := len(passedOn(entry))

	err = target.AskPeers(t.Context(), "node-2")
	if err != nil || slices.Contains(passedOn(entry)[seen:], "GET /1.0?target=node-2") {
		t.Errorf("AskPeers(node-2 left out) with the entry refusing node-2 = %v after %q, want nil and nothing asked for node-2", err, passedOn(entry)[seen:])
	}

	seen = len(passedOn(entry))

	err = target.AskPeers(t.Context(), "node-1", "node-3")
	if err != nil || len(passedOn(entry)) != seen {
		t.Errorf("AskPeers(all but node-2 left out) = %v after %q, want nil and nothing asked", err, passedOn(entry)[seen:])
	}
}

func TestAskPeersAsksNoEntryOfAMemberLeftOut(t *testing.T) {
	target, entry, _ := forwarded(t)
	entry.Handle("/1.0", server("node-2", true, ""))

	err := target.AskPeers(t.Context(), "node-2")
	if err == nil || len(passedOn(entry)) != 0 {
		t.Fatalf("AskPeers(node-2 left out) with the entry node-2's = %v after %q, want an error and nothing asked of node-2", err, passedOn(entry))
	}

	node1, node3, ok := strings.Cut(err.Error(), "\n")
	if !ok || !strings.HasPrefix(node1, "node-1: ") || !strings.HasPrefix(node3, "node-3: ") || strings.Count(err.Error(), "Unable to connect to") != 2 {
		t.Errorf("AskPeers(node-2 left out) with the entry node-2's = %v, want the failed dials of node-1 and node-3", err)
	}
}

func TestAskPeersThroughAnEntryThatStopsAnswering(t *testing.T) {
	target, entry, _ := forwarded(t)

	var asked atomic.Int32

	entry.HandleFunc("/1.0", func(*http.Request) (int, any) {
		if asked.Add(1) == 1 {
			return http.StatusOK, server("", true, "")
		}

		return http.StatusServiceUnavailable, "shutting down"
	})

	err := target.AskPeers(t.Context())
	if err == nil || err.Error() != entry.Addr()+": shutting down" || len(module.Unreached(err)) != 0 {
		t.Errorf("AskPeers() with an entry that answers once = %v, which has %q unreached, want the entry's failure and no member", err, module.Unreached(err))
	}
}

func TestAskPeersAsksNoEntryOnceAMemberIsDialed(t *testing.T) {
	up := fake.NewNode(t)
	target, entry, members := forwarded(t)

	up.Present(entry)
	refuses(up, "node-3")

	entry.Handle("/1.0/cluster/members", []api.ClusterMember{
		member("node-1", up, "Online", "Fully operational"),
		member("node-2", members[1], "Online", "Fully operational"),
		member("node-3", members[2], "Online", "Fully operational"),
	})

	err := target.AskPeers(t.Context())
	if err == nil || !slices.Equal(module.Unreached(err), []string{"node-3"}) || len(passedOn(entry)) != 0 {
		t.Errorf("AskPeers() with node-1 dialed and refusing node-3 = %v after the entry got %q, want node-3 unreached and nothing asked of the entry", err, passedOn(entry))
	}
}

func TestAskPeersCountsAMemberThatAnswersWrong(t *testing.T) {
	cases := []struct {
		name  string
		makes func(t *testing.T, target *module.Target, node *fake.Node)
		want  string
	}{
		{"it answers with an error of a dial of its own", func(_ *testing.T, _ *module.Target, node *fake.Node) {
			node.HandleFunc("/1.0", func(*http.Request) (int, any) {
				return http.StatusInternalServerError, "Unable to connect to: 10.0.0.1:8443"
			})
		}, "node-2: Unable to connect to: 10.0.0.1:8443"},
		{"it takes the connection and says nothing", func(t *testing.T, target *module.Target, _ *fake.Node) {
			shorten(t, time.Second)

			target.Addresses = map[string]string{"node-2": fake.Stalled(t)}
		}, "context deadline exceeded"},
		{"it presents another certificate than the cluster's", func(t *testing.T, _ *module.Target, node *fake.Node) {
			node.Present(fake.NewNode(t))
		}, "certificate"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			nodes := formed(t, 2)
			target := realTarget(t, nodes[0])
			tc.makes(t, target, nodes[1])

			err := target.AskPeers(t.Context())
			if err == nil || !strings.HasPrefix(err.Error(), "node-2: ") || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "\n") {
				t.Errorf("AskPeers() with node-1 passing to node-2 = %v, want node-2's own failure alone, with %q", err, tc.want)
			}
		})
	}
}

func TestAskPeersAsksAStalledMemberAgain(t *testing.T) {
	shorten(t, time.Second)

	var asked atomic.Int32

	nodes := formed(t, 2)
	nodes[1].HandleFunc("/1.0", func(r *http.Request) (int, any) {
		if r.URL.Query().Get("target") == "node-1" && asked.Add(1) == 1 {
			<-r.Context().Done()
		}

		return http.StatusOK, server("node-2", true, "")
	})

	target := envTarget(t, nodes)

	// The caller's own deadline ends an ask that outlasts RequestTimeout.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	start := time.Now()
	err := target.AskPeers(ctx)
	took := time.Since(start)

	if err == nil || !strings.HasPrefix(err.Error(), "node-2 to node-1: ") || !errors.Is(err, context.DeadlineExceeded) || took > 5*time.Second {
		t.Errorf("AskPeers() with node-2 stalled on a request for node-1 = %v after %s, want that request's deadline soon after 1s", err, took)
	}

	err = target.AskPeers(t.Context())
	if err != nil || asked.Load() != 2 {
		t.Errorf("AskPeers() again = %v after %d requests for node-1, want nil after 2", err, asked.Load())
	}
}

// askUnformed is the error of AskPeers when node-1 answers with an error and node-2 isn't clustered, after their addresses.
func askUnformed(t *testing.T) ([]string, error) {
	t.Helper()

	nodes := formed(t, 2)
	nodes[0].HandleFunc("/1.0", func(*http.Request) (int, any) { return http.StatusServiceUnavailable, "boom" })
	nodes[1].Handle("/1.0", server("node-2", false, ""))

	return []string{nodes[0].Addr(), nodes[1].Addr()}, envTarget(t, nodes).AskPeers(t.Context())
}

func TestAskPeersSaysWhatEachNodeAnswered(t *testing.T) {
	addresses, err := askUnformed(t)
	if !errors.Is(err, model.ErrNoCluster) {
		t.Fatalf("AskPeers() without a member that answers = %v, want model.ErrNoCluster", err)
	}

	for _, want := range append(addresses, "boom", "isn't clustered") {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("AskPeers() without a member that answers = %v, want it to have %q", err, want)
		}
	}
}

func TestAskPeersWhenOneMemberGivesNoList(t *testing.T) {
	nodes := formed(t, 3)
	listless(nodes[0])

	target := envTarget(t, nodes)
	target.Wrap = func(next http.RoundTripper) http.RoundTripper {
		return roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host != nodes[0].Addr() && r.URL.Path == "/1.0/cluster/members" {
				time.Sleep(100 * time.Millisecond) // node-1's answer comes first
			}

			return next.RoundTrip(r)
		})
	}

	err := target.AskPeers(t.Context())
	if err != nil || len(passedOn(nodes...)) != 6 {
		t.Errorf("AskPeers() with a list from node-2 and node-3 alone = %v after %q, want nil after each was asked for the two others", err, passedOn(nodes...))
	}
}

func TestAskPeersOfAClusterThatGivesNoList(t *testing.T) {
	nodes := formed(t, 3)
	listless(nodes[:2]...)
	nodes[2].Stop()

	remote := realTarget(t, nodes...)
	remote.Earlier = model.New()

	for name, target := range map[string]*module.Target{"an environment": envTarget(t, nodes), "a remote": remote} {
		err := target.AskPeers(t.Context())
		if err == nil || errors.Is(err, model.ErrNoCluster) || len(passedOn(nodes...)) != 0 || module.Unreached(err) != nil {
			t.Fatalf("%s: AskPeers() without a member list = %v after %q, want an error that isn't model.ErrNoCluster and names no member, and nothing asked", name, err, passedOn(nodes...))
		}

		lines := strings.Split(err.Error(), "\n")
		if len(lines) != 4 || lines[0] != "the cluster didn't list its members" || strings.Count(err.Error(), "no quorum") != 2 || !strings.Contains(lines[3], nodes[2].Addr()) {
			t.Errorf("%s: AskPeers() without a member list = %v, want that no list is given, then what each address answered", name, err)
		}
	}
}

func TestAskPeersReadsNothingKept(t *testing.T) {
	k := &keeper{err: errors.New("unreadable")}
	target := envTarget(t, formed(t, 2))
	target.Keeper = k

	err := target.AskPeers(t.Context())
	if err != nil || len(k.asked) != 0 {
		t.Errorf("AskPeers() with a keeper that fails = %v after it was asked for %q, want nil and nothing asked", err, k.asked)
	}
}

func TestUnreached(t *testing.T) {
	off := formed(t, 3)
	off[1].Stop()
	refuses(off[0], "node-2")
	refuses(off[2], "node-2")

	twoOff := formed(t, 5)
	twoOff[3].Stop()
	twoOff[4].Stop()

	for _, n := range twoOff[:3] {
		refuses(n, "node-4", "node-5")
	}

	pair := formed(t, 3)
	refuses(pair[0], "node-3")
	refuses(pair[2], "node-1")

	pairs := formed(t, 4)
	refuses(pairs[0], "node-2")
	refuses(pairs[2], "node-4")

	_, noMember := askUnformed(t)

	cases := []struct {
		name string
		err  error
		want []string
	}{
		{"node-2 off", envTarget(t, off).AskPeers(t.Context()), []string{"node-2"}},
		{"node-4 and node-5 off", envTarget(t, twoOff).AskPeers(t.Context()), []string{"node-4", "node-5"}},
		{"node-1 and node-3 refusing each other", envTarget(t, pair).AskPeers(t.Context()), []string{"node-1", "node-3"}},
		{"node-1 refusing node-2 and node-3 refusing node-4", envTarget(t, pairs).AskPeers(t.Context()), []string{"node-1", "node-2", "node-3", "node-4"}},
		{"no member answering", noMember, nil},
		{"another error", errors.New("node-2 to node-1: boom"), nil},
	}

	for _, tc := range cases {
		if tc.err == nil {
			t.Errorf("%s: AskPeers() = nil, want an error", tc.name)

			continue
		}

		wrapped := fmt.Errorf("wait: %w", errors.Join(errors.New("timed out"), tc.err))

		if !slices.Equal(module.Unreached(tc.err), tc.want) || !slices.Equal(module.Unreached(wrapped), tc.want) {
			t.Errorf("%s: Unreached() = %q and wrapped %q, want %q", tc.name, module.Unreached(tc.err), module.Unreached(wrapped), tc.want)
		}
	}

	if module.Unreached(nil) != nil {
		t.Errorf("Unreached(nil) = %q, want none", module.Unreached(nil))
	}
}
