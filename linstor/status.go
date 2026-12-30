package linstor

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
)

// Status returns the status of the module, which is the command virga linstor
// status. Its table has these columns:
//
//   - SATELLITE is the version of the satellite on the disk of the node, which
//     is the Staged of its [Node].
//   - PINNED is "yes" or "no", and it says whether the node pins the
//     application incus-linstor.
//   - RUNS is the version that the satellite runs now. Virga works it out from
//     the version of the controller and the Connection of the [Satellite]. It
//     is "not" and the version of the controller when the satellite runs
//     another version and Virga can't tell which one.
//   - CONNECTION is the Connection of the [Satellite].
//   - STORAGE has the names of the storage pools that LINSTOR has on the node.
//
// A column has "-" when the model doesn't have its value.
//
// The lines under the table are:
//
//   - controller is the version of the controller and where the controller
//     runs.
//   - reboot is there once for each node whose next reboot starts another
//     satellite than the one that runs.
//   - next update says which version of LINSTOR the coming update brings. If
//     that version is newer than the controller's, the line names the loaded
//     modules that are a [ControllerUpgrader], or says that there is none.
//
// The release in the line next update is the one that has the satellite. It can
// be newer than the release of [incusos.NextUpdate], when a newer release came
// out after every member staged that one.
//
// The status reads what the images servers offer with [incusos.ObserveOffers].
func (Module) Status() module.Status {
	return module.Status{
		Description: `Show the LINSTOR version of every node, and the version that the next update brings.

A satellite is the LINSTOR service on a node. LINSTOR's controller manages them, and it
keeps a connection only to a satellite of its own version. A node starts the satellite
on its disk at its next reboot, so it can run another version until then.

The lines under the table say which version the controller has and where it runs, and
which nodes start another version at their next reboot. They also say which version the
next virga incusos update brings. If that is newer than the controller's, they say
whether a module upgrades the controller.

The images server is where a node with the provider images gets its updates. The cluster
doesn't know what that server offers, so Virga asks the server. It sends one GET request
for the index to each server that the nodes name. If a member has LINSTOR's satellite,
one more GET request for each channel reads the LINSTOR version of the offered release.

These requests go from the machine that runs Virga to the images server. On a real
cluster they go through the proxy that the machine's environment variables name, such as
HTTPS_PROXY. On a virtual cluster they go to the mirror on the host, which Virga runs
only while it installs nodes and while a test offers a release. If the server doesn't
answer, virga incusos status says why.`,
		Columns: []module.Column{
			nodeColumn("SATELLITE", "the version of the satellite on the node's disk, which the node starts at its next reboot. - when the node has none or wasn't read", func(s *State, node string) string { return s.Nodes[node].Staged }),
			nodeColumn("PINNED", "whether the node pins the satellite, so that it stays at its version when IncusOS looks for updates. virga incusos update lifts the pin to stage the new satellite and sets it again", pinned),
			nodeColumn("RUNS", "the version that the satellite runs now. A value such as not 1.36.1 says only that it isn't the controller's version. - when that isn't known either. Virga works it out from the controller's version and the controller's connection to the satellite, and doesn't read it from the node", runs),
			nodeColumn("CONNECTION", "the status of the controller's connection to the satellite, such as ONLINE. - when the controller doesn't list the node or its lists weren't read", func(s *State, node string) string { return s.Satellites[node].Connection }),
			nodeColumn("STORAGE", "the storage pools that LINSTOR has on the node. - for none", func(s *State, node string) string { return strings.Join(s.Satellites[node].StoragePools, ", ") }),
		},
		Lines:   statusLines,
		Observe: incusos.ObserveOffers,
	}
}

// nodeColumn is a column that has "-" where value is "".
func nodeColumn(header, help string, value func(s *State, node string) string) module.Column {
	return module.Column{Header: header, Help: help, Value: func(c *model.Cluster, node string) string {
		return cmp.Or(value(From(c), node), "-")
	}}
}

// pinned is whether node pins its satellite, "" for a node without one.
func pinned(s *State, node string) string {
	n := s.Nodes[node]

	switch {
	case n.Staged == "":
		return ""
	case n.Pinned:
		return "yes"
	default:
		return "no"
	}
}

// runs is the version that node's satellite runs, "not" and the controller's where only that is known, and "" where nothing is.
func runs(s *State, node string) string {
	connection, version := s.Satellites[node].Connection, s.Controller.Version
	staged, other := bootedOther(s, node)

	switch {
	case connection == online:
		return version
	case connection == versionMismatch && other:
		return staged
	case connection == versionMismatch && staged != "" && version != "":
		return "not " + version
	default:
		return ""
	}
}

// statusLines are the controller, the nodes whose next reboot starts another satellite, and what the coming update brings.
func statusLines(c *model.Cluster, loaded []module.Module) []module.Line {
	lines := []module.Line{{Label: "controller", Text: controllerText(c)}}

	for _, node := range slices.Sorted(maps.Keys(c.Nodes)) {
		text := rebootText(From(c), node)
		if text != "" {
			lines = append(lines, module.Line{Label: "reboot", Text: text})
		}
	}

	return append(lines, module.Line{Label: "next update", Text: nextUpdate(c, loaded)})
}

// controllerText is the controller's version and where it runs, or why that isn't known.
func controllerText(c *model.Cluster) string {
	ctl := From(c).Controller

	// Without the cluster's members the module's part is empty, which isn't a key that is unset.
	_, err := c.MemberNames()

	switch {
	case err != nil:
		return "not read: " + err.Error()
	case ctl.Connection == "":
		return "none, " + errUnset.Error()
	case ctl.Unread != "":
		return "not read: " + ctl.Unread
	case ctl.Instance == "":
		return ctl.Version + ", at " + ctl.Connection
	default:
		return fmt.Sprintf("%s, the instance %s of the project %s on %s", ctl.Version, ctl.Instance, ctl.Project, ctl.Member)
	}
}

// rebootText says that node's next reboot starts another satellite than the one that runs, "" where it doesn't or that isn't known.
func rebootText(s *State, node string) string {
	staged, now := s.Nodes[node].Staged, runs(s, node)

	switch {
	case staged == "" || now == "" || now == staged:
		return ""
	case s.Satellites[node].Connection == versionMismatch:
		return fmt.Sprintf("%s runs another satellite than the %s on its disk, which its next reboot starts", node, staged)
	default:
		return fmt.Sprintf("%s runs %s and has %s on its disk, which its next reboot starts", node, now, staged)
	}
}

// nextUpdate is which version of LINSTOR the coming update of c brings, and what that means for the controller.
func nextUpdate(c *model.Cluster, loaded []module.Module) string {
	release, text := incusos.NextUpdate(c)
	if release == "" {
		return text
	}

	coming, ctl := comingOf(c), From(c).Controller
	current := ctl.Version
	brings := fmt.Sprintf("brings LINSTOR %s with IncusOS %s", coming.version, coming.release)

	switch {
	case coming.version == "":
		return versionUnknown(coming)
	case ctl.Connection == "":
		return brings + ". Incus uses no LINSTOR controller"
	case current == "":
		return brings + ". The controller wasn't read"
	case coming.version == current:
		return fmt.Sprintf("leaves LINSTOR at %s, which IncusOS %s has too", current, coming.release)
	case older(coming.version, current):
		return fmt.Sprintf("%s, older than the controller's %s. An update refuses that", brings, current)
	default:
		return fmt.Sprintf("%s. The controller is %s, and %s", brings, current, upgradedBy(loaded))
	}
}

// versionUnknown is why the version of coming isn't known, in the words of a status.
func versionUnknown(coming comingSatellite) string {
	text := fmt.Sprintf("not known, the LINSTOR version of IncusOS %s wasn't read", coming.release)

	switch {
	case coming.notOffered:
		return fmt.Sprintf("not known, no member staged the satellite of IncusOS %s, and the members' provider doesn't offer that release", coming.release)
	case coming.unread != "":
		return text + ": " + coming.unread
	default:
		return text
	}
}

// upgradedBy names the modules of loaded that upgrade the controller, or the wait that an update stops at without one.
func upgradedBy(loaded []module.Module) string {
	var names []string

	for _, m := range loaded {
		_, upgrades := m.(ControllerUpgrader)
		if upgrades {
			names = append(names, m.Name())
		}
	}

	switch len(names) {
	case 0:
		return fmt.Sprintf(`no loaded module upgrades it. The update then stops before the first reboot, at its wait "%s"`, afterUpgrade)
	case 1:
		return "the module " + names[0] + " upgrades it"
	default:
		return "the modules " + cluster.Enumerated(names) + " upgrade it"
	}
}
