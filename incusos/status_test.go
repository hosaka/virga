package incusos_test

import (
	"slices"
	"strings"
	"testing"

	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/internal/statustest"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

const (
	// recordedServer and recordedChannel are what the nodes of clustered.json follow, and recordedRelease is what they run.
	recordedServer  = "http://10.171.0.1:35531/os"
	recordedChannel = "virga-pinned"
	recordedRelease = "202612240411"

	newerRelease = "202612300210"
	olderRelease = "202612192303"
)

// offering is c with one offer, of release on the server and channel that its first read node follows.
func offering(c *model.Cluster, release string) *model.Cluster {
	s := incusos.From(c)

	for _, name := range threeNodes {
		n := s.Nodes[name]
		if n.Unread == "" {
			s.Offers = []incusos.Offer{{ServerURL: n.Provider.Config["server_url"], Channel: n.Update.Channel, Release: release}}

			return c
		}
	}

	return c
}

// withNodes is c with change made to each of its three nodes.
func withNodes(c *model.Cluster, change func(n *incusos.Node)) *model.Cluster {
	for _, name := range threeNodes {
		withNode(c, name, change)
	}

	return c
}

// reported is what the status of the module says of c.
func reported(c *model.Cluster) module.Report {
	return module.ReportOf(incusos.Module{}, c, nil)
}

func TestStatusOnRecordedModels(t *testing.T) {
	for file, release := range map[string]string{"clustered": newerRelease, "three-staged": recordedRelease} {
		c := offering(recorded(t, file+".json"), release)
		statustest.Golden(t, "testdata/status-"+file+".txt", statustest.Draw(reported(c)))
	}
}

func TestStatusColumnsAreThoseOfVirgaStatus(t *testing.T) {
	c := recorded(t, "lost.json")
	r := reported(c)
	columns := incusos.Module{}.StatusColumns()

	header := []string{"NODE"}
	for _, column := range columns {
		header = append(header, column.Header)
	}

	if !slices.Equal(r.Header, header) {
		t.Fatalf("the status has the columns %q, want those of virga status, %q", r.Header, header)
	}

	if len(r.Rows) != len(threeNodes) {
		t.Fatalf("the status has %d rows, want one for each of %q", len(r.Rows), threeNodes)
	}

	for i, node := range threeNodes {
		want := []string{node}
		for _, column := range columns {
			want = append(want, column.Value(c, node))
		}

		if !slices.Equal(r.Rows[i], want) {
			t.Errorf("the row of %s is %q, want %q as in virga status", node, r.Rows[i], want)
		}
	}
}

func TestNextUpdate(t *testing.T) {
	cases := []struct {
		name    string
		change  func(c *model.Cluster)
		release string
		text    string
	}{
		{name: "a newer offer", change: func(c *model.Cluster) { offering(c, newerRelease) }, release: newerRelease, text: "brings IncusOS " + newerRelease},
		{name: "every member staged the offer", change: func(c *model.Cluster) {
			offering(withNodes(c, func(n *incusos.Node) { n.NextRelease = newerRelease }), newerRelease)
		}, release: newerRelease, text: "brings IncusOS " + newerRelease + ", which every member staged"},
		{name: "every member staged a release, and the index wasn't read", change: func(c *model.Cluster) {
			offering(withNodes(c, func(n *incusos.Node) { n.NextRelease = newerRelease }), "")
			incusos.From(c).Offers[0].Unread = "connection refused"
		}, release: newerRelease, text: "brings IncusOS " + newerRelease + ", which every member staged"},
		{name: "one member staged the offer", change: func(c *model.Cluster) {
			offering(withNode(c, "node-1", func(n *incusos.Node) { n.NextRelease = newerRelease }), newerRelease)
		}, release: newerRelease, text: "brings IncusOS " + newerRelease},
		{name: "one member runs the newer offer", change: func(c *model.Cluster) {
			offering(withNode(c, "node-1", func(n *incusos.Node) { n.Release = newerRelease }), newerRelease)
		}, release: newerRelease, text: "brings IncusOS " + newerRelease},
		{name: "every member runs the offer", change: func(c *model.Cluster) { offering(c, recordedRelease) }, text: "none, every member runs IncusOS " + recordedRelease + ", the newest that the images server offers"},
		{name: "a member that wasn't read, the others run the offer", change: func(c *model.Cluster) {
			offering(withNode(c, "node-1", func(n *incusos.Node) { *n = incusos.Node{Unread: "no route"} }), recordedRelease)
		}, release: recordedRelease, text: "brings IncusOS " + recordedRelease},
		{name: "a member that wasn't read, the others staged the offer", change: func(c *model.Cluster) {
			withNodes(c, func(n *incusos.Node) { n.NextRelease = newerRelease })
			offering(withNode(c, "node-1", func(n *incusos.Node) { *n = incusos.Node{Unread: "no route"} }), newerRelease)
		}, release: newerRelease, text: "brings IncusOS " + newerRelease},
		{name: "no release on the channel", change: func(c *model.Cluster) { offering(c, "") }, text: "none, the images server has no release on the channel " + recordedChannel},
		{name: "a member ahead", change: func(c *model.Cluster) {
			offering(withNode(c, "node-2", func(n *incusos.Node) { n.Release = newerRelease }), recordedRelease)
		}, text: "none, node-2 runs " + newerRelease + ", newer than the offered " + recordedRelease},
		{name: "every member ahead", change: func(c *model.Cluster) { offering(c, olderRelease) }, text: "none, node-1 runs " + recordedRelease + " and node-2 runs " + recordedRelease + " and node-3 runs " + recordedRelease + ", newer than the offered " + olderRelease},
		{name: "an index that wasn't read", change: func(c *model.Cluster) {
			offering(c, "")
			incusos.From(c).Offers[0].Unread = "connection refused"
		}, text: "not known, the images server wasn't read"},
		{name: "no offers", change: func(*model.Cluster) {}, text: "not known, Virga didn't read what the images server offers on the channel " + recordedChannel},
		{name: "two channels", change: func(c *model.Cluster) {
			offering(withNode(c, "node-2", func(n *incusos.Node) { n.Update.Channel = "daily" }), newerRelease)
		}, text: "not known, node-2 follows the channel daily and the other members follow " + recordedChannel},
		{name: "two channels, the first member's is the rarer one", change: func(c *model.Cluster) {
			offering(withNode(c, "node-1", func(n *incusos.Node) { n.Update.Channel = "daily" }), newerRelease)
		}, text: "not known, node-1 follows the channel daily and the other members follow " + recordedChannel},
		{name: "one member names a channel", change: func(c *model.Cluster) {
			withNode(c, "node-1", func(n *incusos.Node) { n.Update.Channel = "" })
			withNode(c, "node-3", func(n *incusos.Node) { n.Update.Channel = "" })
			offering(withNode(c, "node-2", func(n *incusos.Node) { n.Update.Channel = "daily" }), newerRelease)
		}, text: "not known, node-2 follows the channel daily and the other members follow no channel"},
		{name: "a channel for each member", change: func(c *model.Cluster) {
			withNode(c, "node-2", func(n *incusos.Node) { n.Update.Channel = "daily" })
			offering(withNode(c, "node-3", func(n *incusos.Node) { n.Update.Channel = "" }), newerRelease)
		}, text: "not known, node-2 follows the channel daily and node-3 follows no channel and node-1 follows " + recordedChannel},
		{name: "two channels, and a member that wasn't read", change: func(c *model.Cluster) {
			withNode(c, "node-3", func(n *incusos.Node) { *n = incusos.Node{Unread: "no route"} })
			offering(withNode(c, "node-2", func(n *incusos.Node) { n.Update.Channel = "daily" }), newerRelease)
		}, text: "not known, node-2 follows the channel daily and node-1 follows " + recordedChannel},
		{name: "two providers", change: func(c *model.Cluster) {
			offering(withNode(c, "node-3", func(n *incusos.Node) { n.Provider.Name = "operations-center" }), newerRelease)
		}, text: "not known, node-3 has the provider operations-center and the other members have images"},
		{name: "two servers", change: func(c *model.Cluster) {
			offering(withNode(c, "node-3", func(n *incusos.Node) {
				n.Provider.Config = map[string]string{"server_url": "https://images.example.org/os"}
			}), newerRelease)
		}, text: "not known, the members get their updates from different servers"},
		{name: "another provider", change: func(c *model.Cluster) {
			withNodes(c, func(n *incusos.Node) { n.Provider.Name = "operations-center" })
		}, text: "not known, provider operations-center doesn't say what it offers"},
		{name: "no channel", change: func(c *model.Cluster) {
			offering(withNodes(c, func(n *incusos.Node) { n.Update.Channel = "" }), "")
		}, text: "not known, the members name no channel, and IncusOS takes a release of any, so Virga can't tell what the provider offers"},
		{name: "no member read", change: func(c *model.Cluster) {
			withNodes(c, func(n *incusos.Node) { *n = incusos.Node{Unread: "no route"} })
		}, text: "not known, Virga couldn't read the IncusOS API of any member"},
		{name: "no cluster formed", change: func(c *model.Cluster) { c.Server, c.Members = nil, nil }, text: "not known, no cluster is formed"},
	}

	for _, tc := range cases {
		c := recorded(t, "clustered.json")
		tc.change(c)

		release, text := incusos.NextUpdate(c)
		if release != tc.release || text != tc.text {
			t.Errorf("%s: the next update is %q, %q, want %q, %q", tc.name, release, text, tc.release, tc.text)
		}

		// Neither a plan's advice nor the server's URL, which has a line of its own.
		for _, not := range []string{"--stage-only", "when the update began", "VIRGA_RELEASE", "c.Offer", "virga incusos update", recordedServer} {
			if strings.Contains(text, not) {
				t.Errorf("%s: the text is %q, want it without %q", tc.name, text, not)
			}
		}

		target, _, _ := incusos.Target(c)
		if release != "" && release != target {
			t.Errorf("%s: the release is %q, want the target of an update, %q", tc.name, release, target)
		}
	}
}

func TestStatusLines(t *testing.T) {
	const second = "https://images.example.org/os"

	next := module.Line{Label: "next update", Text: "brings IncusOS " + newerRelease}

	cases := []struct {
		name   string
		change func(c *model.Cluster)
		want   []module.Line
	}{
		{name: "one server", change: func(*model.Cluster) {}, want: []module.Line{
			{Label: "offer", Text: newerRelease + " on the channel " + recordedChannel},
			next,
			{Label: "images server", Text: recordedServer},
		}},
		{name: "a channel without a release", change: func(c *model.Cluster) { offering(c, "") }, want: []module.Line{
			{Label: "offer", Text: "no release on the channel " + recordedChannel},
			{Label: "next update", Text: "none, the images server has no release on the channel " + recordedChannel},
			{Label: "images server", Text: recordedServer},
		}},
		{name: "a server that wasn't read", change: func(c *model.Cluster) {
			incusos.From(c).Offers = []incusos.Offer{
				{ServerURL: recordedServer, Channel: "daily", Unread: recordedServer + "/index.sjson: 404 Not Found"},
				{ServerURL: recordedServer, Channel: recordedChannel, Unread: recordedServer + "/index.sjson: 404 Not Found"},
			}
		}, want: []module.Line{
			{Label: "next update", Text: "not known, the images server wasn't read"},
			{Label: "images server", Text: recordedServer + ", not read: /index.sjson: 404 Not Found"},
		}},
		{name: "two channels of one server", change: func(c *model.Cluster) {
			s := incusos.From(c)
			s.Offers = append([]incusos.Offer{{ServerURL: recordedServer, Channel: "daily", Release: newerRelease}}, s.Offers...)
		}, want: []module.Line{
			{Label: "offer", Text: newerRelease + " on the channel daily"},
			{Label: "offer", Text: newerRelease + " on the channel " + recordedChannel},
			next,
			{Label: "images server", Text: recordedServer},
		}},
		{name: "two servers", change: func(c *model.Cluster) {
			s := incusos.From(c)
			s.Offers = append(s.Offers, incusos.Offer{ServerURL: second, Channel: "stable"})
		}, want: []module.Line{
			{Label: "offer", Text: newerRelease + " on the channel " + recordedChannel + " of " + recordedServer},
			{Label: "offer", Text: "no release on the channel stable of " + second},
			next,
			{Label: "images server", Text: recordedServer},
			{Label: "images server", Text: second},
		}},
		{name: "two servers, one that wasn't read", change: func(c *model.Cluster) {
			s := incusos.From(c)
			s.Offers = append(s.Offers, incusos.Offer{ServerURL: second, Channel: "stable", Unread: `Get "` + second + `/index.sjson": connection refused`})
		}, want: []module.Line{
			{Label: "offer", Text: newerRelease + " on the channel " + recordedChannel + " of " + recordedServer},
			next,
			{Label: "images server", Text: recordedServer},
			{Label: "images server", Text: second + `, not read: Get "/index.sjson": connection refused`},
		}},
		{name: "nodes that name no channel", change: func(c *model.Cluster) {
			offering(withNodes(c, func(n *incusos.Node) { n.Update.Channel = "" }), "")
		}, want: []module.Line{
			{Label: "next update", Text: "not known, the members name no channel, and IncusOS takes a release of any, so Virga can't tell what the provider offers"},
			{Label: "images server", Text: recordedServer},
		}},
		{name: "another provider", change: func(c *model.Cluster) {
			withNodes(c, func(n *incusos.Node) { n.Provider = incusos.Provider{Name: "operations-center"} })
			incusos.From(c).Offers = nil
		}, want: []module.Line{
			{Label: "next update", Text: "not known, provider operations-center doesn't say what it offers"},
		}},
	}

	for _, tc := range cases {
		c := offering(recorded(t, "clustered.json"), newerRelease)
		tc.change(c)

		got := reported(c).Lines
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: the lines are\n%q\nwant\n%q", tc.name, got, tc.want)
		}
	}
}

func TestStatusReadsTheOffers(t *testing.T) {
	server := serveIndex(t, releaseOn("B", "stable"))
	target := newTarget(t, true)
	c := following(t, target, server.serverURL())

	err := incusos.Module{}.Status().Observe(t.Context(), target, c)
	if err != nil {
		t.Fatalf("the status's Observe: %v", err)
	}

	got := reported(c).Text("next update")
	if !slices.Equal(got, []string{"brings IncusOS B"}) || server.requests.Load() != 1 {
		t.Fatalf("the next update is %q after %d requests, want B after one", got, server.requests.Load())
	}
}

func TestDifferences(t *testing.T) {
	const pinned = "202612151427"

	line := func(run string) []module.Line {
		return []module.Line{{Label: "differs", Text: "the topology pins a copy to IncusOS " + pinned + ", and no member runs it. The members run " + run}}
	}

	release := func(name, release string) func(c *model.Cluster) {
		return func(c *model.Cluster) { withNode(c, name, func(n *incusos.Node) { n.Release = release }) }
	}

	for name, tc := range map[string]struct {
		pin    string
		change func(c *model.Cluster)
		want   []module.Line
	}{
		"no member runs it":       {pin: pinned, want: line(recordedRelease)},
		"members on two others":   {pin: pinned, change: release("node-2", newerRelease), want: line(recordedRelease + " and " + newerRelease)},
		"one member runs it":      {pin: pinned, change: release("node-3", pinned)},
		"every member runs it":    {pin: recordedRelease},
		"no release":              {},
		"a member wasn't read":    {pin: pinned, change: func(c *model.Cluster) { withNode(c, "node-2", func(n *incusos.Node) { n.Unread = "no answer" }) }},
		"the members unread":      {pin: pinned, change: func(c *model.Cluster) { c.MembersUnread = "no answer" }},
		"no cluster":              {pin: pinned, change: func(c *model.Cluster) { c.Server, c.Members = nil, nil }},
		"a model has no topology": {pin: pinned, change: func(c *model.Cluster) { c.Topology = nil }},
	} {
		t.Run(name, func(t *testing.T) {
			c := recorded(t, "clustered.json")
			c.Topology.Release = tc.pin

			if tc.change != nil {
				tc.change(c)
			}

			got := incusos.Module{}.Differences(c)
			if !slices.Equal(got, tc.want) {
				t.Errorf("Differences = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestStatusHasTheReleaseLineAfterTheImagesServer(t *testing.T) {
	c := offering(recorded(t, "clustered.json"), newerRelease)
	c.Topology.Release = "202612151427"

	lines := reported(c).Lines
	if len(lines) < 2 || lines[len(lines)-2].Label != "images server" || lines[len(lines)-1].Label != "differs" {
		t.Errorf("the lines are %q, want images server and then differs at the end", lines)
	}
}
