package incusos_test

import (
	"errors"
	"maps"
	"strings"
	"testing"

	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
)

// edited is a copy of c whose incusos part change edits, node-1 with it. c is left as it was.
func edited(c *model.Cluster, change func(s *incusos.State, n *incusos.Node)) *model.Cluster {
	s := *incusos.From(c)
	s.Nodes = maps.Clone(s.Nodes)

	n := s.Nodes["node-1"]
	change(&s, &n)
	s.Nodes["node-1"] = n

	copied := model.New()
	copied.Nodes = c.Nodes
	copied.SetPart("incusos", &s)

	return copied
}

// requireFails fails the test unless err is an error that contains want.
func requireFails(t *testing.T, err error, want string) {
	t.Helper()

	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("the check returned %v, want an error that contains %q", err, want)
	}
}

// withOutsider is c with node-4 beside its nodes, one that change made of node-1's part, held to certificate as its own.
func withOutsider(c *model.Cluster, certificate string, change func(n *incusos.Node)) *model.Cluster {
	n := incusos.From(c).Nodes["node-1"]
	n.Applications, n.Provider.Config = maps.Clone(n.Applications), maps.Clone(n.Provider.Config)
	change(&n)

	incusos.From(c).Nodes["node-4"] = n
	c.Nodes["node-4"] = model.Node{Address: "10.0.0.14:8443", OwnCertificate: certificate}

	return c
}

func TestNoCheckTakesAnOutsidersWord(t *testing.T) {
	good := func(n *incusos.Node) { n.Security.Trusted = true }

	for name, check := range map[string]model.Check{"Ready": incusos.Ready, "Diagnosable": incusos.Diagnosable, "Trusted": incusos.Trusted} {
		err := check(withOutsider(fixture(t), "", good))
		if err != nil {
			t.Fatalf("%s with node-4 a node as any other: %v", name, err)
		}

		requireFails(t, check(withOutsider(fixture(t), "own", good)), "node-4 isn't a member, and nothing has verified the certificate it answers with")
		requireFails(t, check(withOutsider(fixture(t), "own", func(n *incusos.Node) { n.Unread = "connection refused" })), "node-4 doesn't answer: connection refused")
	}
}

func unread(_ *incusos.State, n *incusos.Node) {
	n.Unread = "connection refused"
}

func TestReady(t *testing.T) {
	c := fixture(t)

	err := incusos.Ready(c)
	if err != nil {
		t.Fatalf("Ready on the fixture: %v", err)
	}

	requireFails(t, incusos.Ready(edited(c, func(_ *incusos.State, n *incusos.Node) { n.Ready = false })), "node-1 isn't ready yet")
	requireFails(t, incusos.Ready(edited(c, unread)), "node-1 doesn't answer: connection refused")

	err = incusos.Ready(edited(c, func(s *incusos.State, n *incusos.Node) {
		n.Ready = false
		s.Nodes["node-2"] = incusos.Node{Unread: "connection refused"}
	}))

	want := "node-1 isn't ready yet, node-2 doesn't answer: connection refused"
	if err == nil || err.Error() != want {
		t.Fatalf("Ready with two nodes failing = %v, want %q", err, want)
	}
}

func TestNodeReady(t *testing.T) {
	c := fixture(t)

	err := incusos.NodeReady("node-1")(c)
	if err != nil {
		t.Fatalf("NodeReady(node-1) on the fixture: %v", err)
	}

	requireFails(t, incusos.NodeReady("node-9")(c), "node-9")
}

func TestDiagnosable(t *testing.T) {
	c := fixture(t)

	err := incusos.Diagnosable(c)
	if err != nil {
		t.Fatalf("Diagnosable on the fixture: %v", err)
	}

	requireFails(t, incusos.Diagnosable(edited(c, func(_ *incusos.State, n *incusos.Node) { n.Fallback.Address = "" })), "random port")
	requireFails(t, incusos.Diagnosable(edited(c, func(_ *incusos.State, n *incusos.Node) { n.Fallback.Trusted = []string{"other"} })), "doesn't trust")
	requireFails(t, incusos.Diagnosable(edited(c, unread)), "node-1 doesn't answer")
}

func TestTrusted(t *testing.T) {
	c := fixture(t)

	cases := []struct {
		virtual bool
		trusted bool
		status  string
		want    string // "" when the check holds
	}{
		{true, false, "using swtpm, incus-agent is/was fully enabled", ""},
		{true, false, "using swtpm, Secure Boot is disabled", "Secure Boot is disabled"},
		{false, true, "system state is fully trusted", ""},
		{false, false, "using swtpm", "using swtpm"},
		{false, false, "", "node-1's security state is degraded, and its status doesn't say why"},
	}

	for _, tc := range cases {
		err := incusos.Trusted(edited(c, func(s *incusos.State, n *incusos.Node) {
			s.Virtual = tc.virtual
			n.Security.Trusted, n.Security.Status = tc.trusted, tc.status
		}))

		if tc.want == "" && err != nil {
			t.Fatalf("Trusted with virtual %t and %q: %v, want it to hold", tc.virtual, tc.status, err)
		}

		if tc.want != "" {
			requireFails(t, err, tc.want)
		}
	}

	requireFails(t, incusos.Trusted(edited(c, unread)), "node-1 doesn't answer")
}

// listless is c when a cluster answers without the list of its members, as without a quorum.
func listless(c *model.Cluster) *model.Cluster {
	c = silent(c)
	c.MembersUnread = "https://10.171.0.11:8443: no quorum"

	return c
}

// silent is c when no cluster answers.
func silent(c *model.Cluster) *model.Cluster {
	c.Server, c.Members = nil, map[string]model.Member{}

	return c
}

func TestEachMemberOfAnUnreadList(t *testing.T) {
	refuse := errors.New("asked")
	asks := func(*model.Cluster, string) error { return refuse }

	err := incusos.EachMember(asks)(listless(recorded(t, "clustered.json")))
	if !errors.Is(err, model.ErrMembersUnread) || errors.Is(err, refuse) {
		t.Errorf("eachMember of a cluster that gave no list of its members = %v, want ErrMembersUnread and no member asked", err)
	}

	err = incusos.EachMember(asks)(silent(recorded(t, "clustered.json")))
	if !errors.Is(err, model.ErrNoCluster) || errors.Is(err, refuse) {
		t.Errorf("eachMember without a cluster = %v, want ErrNoCluster and no member asked", err)
	}

	err = incusos.EachMember(asks)(recorded(t, "clustered.json"))
	if !errors.Is(err, refuse) {
		t.Errorf("eachMember of three members = %v, want what the check says of each", err)
	}
}
