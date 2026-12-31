package incusos

import (
	"cmp"
	"slices"
	"strings"

	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

// Status returns the status of the module, which is the command virga incusos
// status. Its table has the columns that [Module.StatusColumns] adds to virga
// status.
//
// The lines under the table are:
//
//   - offer is the newest release on a channel that the nodes follow. There is
//     one line for each channel of each images server that was read.
//   - next update is the text of [NextUpdate].
//   - images server is the URL of the server, and why it wasn't read when that
//     read failed. There is one line for each server, and none when no node has
//     the provider "images".
//   - differs is the line of [Module.Differences], which [module.ReportOf] puts
//     after the others.
//
// The status reads the offers with [ObserveOffers].
func (Module) Status() module.Status {
	return module.Status{
		Description: `Show the IncusOS release of every node, and the release that the next update brings.

The lines under the table say which release the images server offers on the channel that
the nodes follow, and which release the next virga incusos update brings. The images
server is where a node with the provider images gets its updates. A line differs shows
when the topology pins a release that no member runs.

The cluster doesn't know what that server offers, so Virga asks the server. It sends one
GET request for the index to each server that the nodes name. If a member has LINSTOR's
satellite, one more GET request for each channel reads the LINSTOR version of the
offered release.

These requests go from the machine that runs Virga to the images server. On a real
cluster they go through the proxy that the machine's environment variables name, such as
HTTPS_PROXY. On a virtual cluster they go to the mirror on the host, which Virga runs
only while it installs nodes and while a test offers a release. If the server doesn't
answer, the status says why.`,
		Columns: Module{}.StatusColumns(),
		Lines:   statusLines,
		Observe: ObserveOffers,
	}
}

// Differences returns one line when the topology pins a copy to a release, and
// no member runs that release. It returns nil when the topology has no release,
// and when a member wasn't read.
func (Module) Differences(c *model.Cluster) []module.Line {
	members, err := c.MemberNames()
	if err != nil || c.Topology == nil || c.Topology.Release == "" {
		return nil
	}

	var releases []string

	for _, name := range members {
		n, err := readOf(c, name)
		if err != nil || n.Release == c.Topology.Release {
			return nil
		}

		releases = append(releases, n.Release)
	}

	slices.Sort(releases)

	text := "the topology pins a copy to IncusOS " + c.Topology.Release + ", and no member runs it. The members run " + strings.Join(slices.Compact(releases), " and ")

	return []module.Line{{Label: "differs", Text: text}}
}

// NextUpdate returns the release that the coming update brings, and the text of
// the line "next update" of the module's status. The text starts in one of
// three ways:
//
//   - "brings IncusOS", with the release after it. The text also says when
//     every member staged the release already.
//   - "none", when the update has no release to bring. The text says why: every
//     member runs the newest release that the images server offers, the server
//     has no release on the channel, or a member runs a newer release than the
//     offered one.
//   - "not known", when Virga can't tell the release. The text says why.
//
// release is "" when the text starts with "none" or "not known". A member that
// wasn't read counts as a member that didn't stage the release and doesn't run
// it.
//
// NextUpdate and [Target] name the same release, because they judge the model
// in the same way. NextUpdate adds a text in the words of a status. The reasons
// of Target are for the plan of an update, so they keep the advice on how to go
// on. The two differ in one case. When the images server offers the release
// that every member runs, Target returns that release. NextUpdate returns "",
// because every member runs it.
//
// Call [ObserveOffers] on c first. Without the offers, NextUpdate knows a
// release only when the members staged one.
func NextUpdate(c *model.Cluster) (release, text string) {
	t := targetOf(c)
	brings := "brings IncusOS " + t.release

	switch {
	case t.status != "":
		return "", t.status
	case t.why != "":
		return "", "not known, " + t.why
	case everyMember(c, t.release, runs):
		return "", "none, every member runs IncusOS " + t.release + ", the newest that the images server offers"
	case everyMember(c, t.release, stagedOn):
		return t.release, brings + ", which every member staged"
	default:
		return t.release, brings
	}
}

// everyMember reports whether every member was read and holds of release.
func everyMember(c *model.Cluster, release string, holds func(c *model.Cluster, member, release string) error) bool {
	return eachMember(func(c *model.Cluster, name string) error { return holds(c, name, release) })(c) == nil
}

// apart says how the members of read differ in where they get their updates. It has no URL, since the last lines of the status have those.
func apart(c *model.Cluster, read []string) string {
	providers := differ(c, read, func(n Node) string { return n.Provider.Name }, "has", "have", "provider")
	channels := differ(c, read, func(n Node) string { return n.Update.Channel }, "follows", "follow", "channel")

	return cmp.Or(providers, channels, "the members get their updates from different servers")
}

// differ names the members of read whose value isn't the most common one, and then the others, such as "node-3 follows the channel testing and the other members follow stable". It is "" when all have one value.
func differ(c *model.Cluster, read []string, value func(n Node) string, has, have, noun string) string {
	of := func(name string) string { return value(From(c).Nodes[name]) }
	count := map[string]int{}
	common := of(read[0])

	for _, name := range read {
		count[of(name)]++
	}

	for _, name := range read {
		if count[of(name)] > count[common] {
			common = of(name)
		}
	}

	var texts, others []string

	for _, name := range read {
		switch of(name) {
		case common:
			others = append(others, name)
		case "":
			texts = append(texts, name+" "+has+" no "+noun)
		default:
			texts = append(texts, name+" "+has+" the "+noun+" "+of(name))
		}
	}

	if len(texts) == 0 {
		return ""
	}

	rest := strings.Join(others, " and ") + " " + have
	if len(others) == 1 {
		rest = others[0] + " " + has
	} else if len(read) == len(c.Members) {
		rest = "the other members " + have
	}

	return strings.Join(append(texts, rest+" "+cmp.Or(common, "no "+noun)), " and ")
}

// statusLines are what the images servers of the nodes offer, what the coming update brings, and the servers.
func statusLines(c *model.Cluster, _ []module.Module) []module.Line {
	offers := From(c).Offers
	servers := slices.CompactFunc(slices.Clone(offers), func(a, b Offer) bool { return a.ServerURL == b.ServerURL })

	var lines []module.Line

	for _, o := range offers {
		if o.Unread != "" || o.Channel == "" {
			continue
		}

		text := "no release on the channel " + o.Channel
		if o.Release != "" {
			text = o.Release + " on the channel " + o.Channel
		}

		if len(servers) > 1 {
			text += " of " + o.ServerURL
		}

		lines = append(lines, module.Line{Label: "offer", Text: text})
	}

	_, next := NextUpdate(c)
	lines = append(lines, module.Line{Label: "next update", Text: next})

	for _, o := range servers {
		text := o.ServerURL
		if o.Unread != "" {
			// The reason names the file at the server's URL, which the line has already.
			text += ", not read: " + strings.ReplaceAll(o.Unread, o.ServerURL, "")
		}

		lines = append(lines, module.Line{Label: "images server", Text: text})
	}

	return lines
}
