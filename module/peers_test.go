package module_test

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"hosaka.cc/virga/internal/fake"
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

// askUnformed is the error of AskPeers when node-1 can't list the members and node-2 isn't clustered, after their addresses.
func askUnformed(t *testing.T) ([]string, error) {
	t.Helper()

	nodes := formed(t, 2)
	nodes[0].HandleFunc("/1.0/cluster/members", func(*http.Request) (int, any) { return http.StatusServiceUnavailable, "boom" })
	nodes[1].Handle("/1.0", server("node-2", false, ""))

	return []string{nodes[0].Addr(), nodes[1].Addr()}, envTarget(t, nodes).AskPeers(t.Context())
}

func TestAskPeersSaysWhatEachNodeAnswered(t *testing.T) {
	addresses, err := askUnformed(t)
	if !errors.Is(err, module.ErrNoCluster) {
		t.Fatalf("AskPeers() without a member that answers = %v, want ErrNoCluster", err)
	}

	for _, want := range append(addresses, "boom", "isn't clustered") {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("AskPeers() without a member that answers = %v, want it to have %q", err, want)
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
