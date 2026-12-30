package incusos

import (
	"slices"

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
//
// The status reads the offers with [ObserveOffers].
func (Module) Status() module.Status {
	return module.Status{
		Description: `Show the IncusOS release of every node, and the release that the next update brings.

The lines under the table say which release the images server offers on the channel that
the nodes follow, and which release the next virga incusos update brings. The images
server is where a node with the provider images gets its updates.

The cluster doesn't know what that server offers, so Virga asks the server. It sends one
GET request for the index to each server that the nodes name. If a member has LINSTOR's
satellite, one more GET request for each channel reads the LINSTOR version of the offered
release. These requests go from the machine that runs Virga to the images server. On a
real cluster they go through the proxy that the machine's environment variables name, such
as HTTPS_PROXY. If the server doesn't answer, the status says why.`,
		Columns: Module{}.StatusColumns(),
		Lines:   statusLines,
		Observe: ObserveOffers,
	}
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
// on. The two differ in one case. When every member runs the release already,
// Target returns it, and NextUpdate returns "" because no update is left.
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
			text += ", not read: " + o.Unread
		}

		lines = append(lines, module.Line{Label: "images server", Text: text})
	}

	return lines
}
