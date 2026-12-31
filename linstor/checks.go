package linstor

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/model"
)

// The connection statuses of a satellite that a check tells apart.
const (
	online          = "ONLINE"
	offline         = "OFFLINE"
	versionMismatch = "VERSION_MISMATCH" // its satellite is another version than the controller's, so it gives no state of its replicas
)

// The states of a DRBD disk and connection that a check tells apart.
const (
	upToDate   = "UpToDate"
	diskless   = "Diskless"
	syncTarget = "SyncTarget" // for a disk LINSTOR adds how far its sync is, as in SyncTarget(75.23%)
	connected  = "Connected"
	standAlone = "StandAlone" // DRBD has given the peer up, and doesn't try it again
)

// Synced is the check linstor.synced, which virga linstor synced runs. It
// passes when every satellite is ONLINE, every disk and every connection that
// the satellites report is in sync, and no replica is being deleted.
//
// A satellite at VERSION_MISMATCH runs another version than the controller and
// reports nothing about its replicas. If it is on a member of the cluster,
// Synced accepts it, so the state of those replicas isn't known.
//
// Synced fails when the lists of the controller weren't read. Its error names
// everything that isn't in sync, on one line. The error wraps
// [model.ErrWontRecover] when DRBD gave a connection up as StandAlone, because
// DRBD doesn't try that connection again.
//
// When the topology has a section for linstor, Synced also fails when LINSTOR
// doesn't list every member of the cluster as a node. This is so for a diskless
// member too, and Synced doesn't look at the storage pools. The error names the
// members that LINSTOR doesn't list, and says to run virga linstor setup, which
// registers every member. It wraps [model.ErrWontRecover], because nothing else
// registers a member.
//
// On a cluster whose Incus uses no controller, Synced passes when the topology
// has no section for linstor. When the topology has one, Synced fails, and the
// error says to bring the controller and to run virga linstor setup.
var Synced = onCluster(checkSynced)

func checkSynced(c *model.Cluster, s *State) error {
	err := listsRead(c, s)
	if err != nil {
		return err
	}

	errs := []error{membersListed(c, s, slices.Sorted(maps.Keys(c.Members)))}

	down := map[string]int{} // by node, the links to it that its satellite's status explains

	for _, node := range slices.Sorted(maps.Keys(s.Satellites)) {
		errs = append(errs, satelliteSynced(c, s, node))
	}

	for _, r := range s.Resources {
		for _, replica := range r.Replicas {
			if replica.Deleting {
				errs = append(errs, fmt.Errorf("%s on %s is being deleted", r.Name, replica.Node))
			}

			satellite, listed := s.Satellites[replica.Node]
			if listed && satellite.Connection != online {
				continue
			}

			errs = append(errs, inSync(s, r.Name, replica)...)

			for peer := range replica.Connections {
				if downWithPeer(s, replica, peer) {
					down[peer]++
				}
			}
		}
	}

	for _, node := range slices.Sorted(maps.Keys(down)) {
		links, verb := count(down[node], "connection")
		errs = append(errs, fmt.Errorf("%s to %s %s down", links, node, verb))
	}

	return report(errs)
}

// SatelliteOnline returns a check that passes when the satellite of member is
// ONLINE in the lists of the controller. member is the name of a node, which
// can also be a node that isn't a member of the cluster yet.
//
// The check fails when LINSTOR doesn't list the node, when the lists of the
// controller weren't read, and when Incus uses no controller.
//
// When LINSTOR doesn't list a member of the cluster and the topology has a
// section for linstor, the error says to run virga linstor setup. It then wraps
// [model.ErrWontRecover], because waiting doesn't register the member.
func SatelliteOnline(member string) model.Check {
	return onCluster(func(c *model.Cluster, s *State) error {
		if s.Unread == "" && s.Controller.Connection == "" {
			return errUnset
		}

		return satelliteOnline(c, s, member)
	})
}

// Idle is a check that passes when every replica is known to be out of use. It
// fails for a replica that is in use, and for a replica whose satellite doesn't
// say whether it is in use. It also fails when the lists of the controller
// weren't read.
//
// On a cluster whose Incus uses no controller, Idle passes when the topology
// has no section for linstor. When the topology has one, Idle fails, and the
// error says to bring the controller and to run virga linstor setup.
var Idle = onCluster(checkIdle)

func checkIdle(c *model.Cluster, s *State) error {
	err := listsRead(c, s)
	if err != nil {
		return err
	}

	var errs []error

	for _, r := range s.Resources {
		for _, replica := range r.Replicas {
			if replica.InUse != nil && *replica.InUse {
				errs = append(errs, fmt.Errorf("%s is in use on %s", r.Name, replica.Node))
			}
		}
	}

	unknown := unknownUse(s)
	for _, node := range slices.Sorted(maps.Keys(unknown)) {
		errs = append(errs, useUnknown(s, node, unknown[node]))
	}

	return report(errs)
}

// UseKnown is a check that passes when the satellites say of every replica
// whether it is in use. A replica that is in use doesn't fail it. It fails when
// the lists of the controller weren't read.
//
// A satellite at VERSION_MISMATCH gives no state of its replicas until it runs
// the version of the controller. For such a satellite the error wraps
// [model.ErrWontRecover] and says how to bring the two to one version.
//
// On a cluster whose Incus uses no controller, UseKnown passes when the
// topology has no section for linstor. When the topology has one, UseKnown
// fails, and the error says to bring the controller and to run virga linstor
// setup.
var UseKnown = onCluster(checkUseKnown)

func checkUseKnown(c *model.Cluster, s *State) error {
	err := listsRead(c, s)
	if err != nil {
		return err
	}

	var errs []error

	unknown := unknownUse(s)
	for _, node := range slices.Sorted(maps.Keys(unknown)) {
		if s.Satellites[node].Connection != versionMismatch {
			errs = append(errs, useUnknown(s, node, unknown[node]))

			continue
		}

		replicas, _ := count(unknown[node], "replica")
		way := fmt.Sprintf("Reboot %s first with virga incusos reboot %s so it runs the controller's version", node, node)

		version, other := bootedOther(s, node)
		if other {
			way = fmt.Sprintf("It is %s and the controller %s. %s", version, s.Controller.Version, toOneVersion(node, version, s.Controller.Version))
		}

		errs = append(errs, model.WontRecover(fmt.Errorf("%s's satellite is %s and gives no state of its %s. %s", node, versionMismatch, replicas, way)))
	}

	return report(errs)
}

// Agrees is the check linstor.agrees, which virga linstor agrees runs. It
// passes when every volume and every snapshot that Incus has on LINSTOR exists
// in LINSTOR, and the other way around. It ignores a resource that Incus didn't
// make.
//
// Agrees compares the two lists only, and [Synced] judges the replicas. It
// fails when the lists of the controller weren't read, and when Virga didn't
// read what Incus has in its pools on LINSTOR.
//
// On a cluster whose Incus uses no controller, Agrees passes when the topology
// has no section for linstor. When the topology has one, Agrees fails, and the
// error says to bring the controller and to run virga linstor setup.
var Agrees = onCluster(checkAgrees)

func checkAgrees(c *model.Cluster, s *State) error {
	err := listsRead(c, s)

	switch {
	case err != nil:
		return err
	case s.IncusUnread != "":
		return incusUnread(s)
	}

	inLinstor := incusNames(s.Resources)

	var errs []error

	for _, name := range inLinstor {
		if !slices.Contains(s.Incus, name) {
			errs = append(errs, fmt.Errorf("Incus lacks %s", name))
		}
	}

	for _, name := range s.Incus {
		if !slices.Contains(inLinstor, name) {
			errs = append(errs, fmt.Errorf("LINSTOR lacks %s", name))
		}
	}

	return report(errs)
}

// SizesRead is a check that passes when Virga read the size of the DRBD device
// of every volume with an exact size, on at least one node where the size
// counts. A volume has an exact size when its [VolumeDefinition] has Exact set.
// A volume without a replica needs no size. [NoDrift] needs these sizes.
//
// A size counts when it is larger than the exact size. Any other size can be
// from before the device grew. So it counts only from a replica that is
// connected to every peer with a disk, or when Virga read the device on every
// node that has a replica.
//
// Virga reads a device through a container that runs on the node. The error
// says which connection to bring back or on which node to start a container.
// SizesRead fails when the lists of the controller weren't read.
//
// On a cluster whose Incus uses no controller, SizesRead passes when the
// topology has no section for linstor. When the topology has one, SizesRead
// fails, and the error says to bring the controller and to run virga linstor
// setup.
var SizesRead = onCluster(checkSizesRead)

func checkSizesRead(c *model.Cluster, s *State) error {
	err := listsRead(c, s)
	if err != nil {
		return err
	}

	return report(sizesUnread(s, s.Volumes))
}

// NoDrift is a check that passes when [SizesRead] passes and no volume with an
// exact size has a DRBD device that is larger than that size. Of the sizes that
// Virga read, it looks only at those that count for [SizesRead].
//
// For each volume whose device grew, the error says by how many KiB the device
// is larger.
//
// On a cluster whose Incus uses no controller, NoDrift passes when the topology
// has no section for linstor. When the topology has one, NoDrift fails, and the
// error says to bring the controller and to run virga linstor setup.
var NoDrift = onCluster(checkNoDrift)

func checkNoDrift(c *model.Cluster, s *State) error {
	err := listsRead(c, s)
	if err != nil {
		return err
	}

	errs := sizesUnread(s, s.Volumes)

	for _, v := range grown(s) {
		errs = append(errs, fmt.Errorf("the device of %s is %d KiB larger than its exact size", s.volumeName(v.Resource), s.largest(v)-v.SizeKiB))
	}

	return report(errs)
}

// StagedMatchesController returns a check that passes when the satellite that
// member has staged is the version of the controller. The staged satellite is
// the one that the member runs after its next start.
//
// The check fails when the controller wasn't read, when Incus uses no
// controller, and when the staged satellite of member isn't known.
func StagedMatchesController(member string) model.Check {
	return onCluster(func(_ *model.Cluster, s *State) error {
		err := controllerRead(s)
		if err != nil {
			return err
		}

		return stagedMatches(s, member)
	})
}

// ControllerAnswers is a check that passes when the controller answered with
// its version and every member of the cluster has that version of the satellite
// staged.
//
// It fails when Incus uses no controller. When a member has another version
// staged, the error wraps [model.ErrWontRecover], because the controller
// refuses that satellite until one of the two versions changes.
var ControllerAnswers = onCluster(checkControllerAnswers)

func checkControllerAnswers(c *model.Cluster, s *State) error {
	err := controllerRead(s)
	if err != nil {
		return err
	}

	members, err := c.MemberNames()
	if err != nil {
		return err
	}

	var errs []error

	for _, member := range members {
		errs = append(errs, stagedForGood(s, member))
	}

	return report(errs)
}

var (
	errUnset            = errors.New(connectionKey + " is unset")
	errNotSetUp         = fmt.Errorf("%w, so LINSTOR isn't set up on this cluster. Bring the controller and run virga linstor setup", errUnset)
	errNoneStaged       = errors.New("has no satellite staged")
	errVersionsDiffer   = errors.New("the nodes have different satellites staged")
	errControllerUnread = errors.New("the controller wasn't read")
	errListsUnread      = errors.New("the controller's lists weren't read")
	errOffline          = errors.New("is OFFLINE")
	errNewerController  = errors.New("it can't go back")
)

// onCluster is check on a model with a cluster whose members were read, since without them the module's part is empty and would pass.
func onCluster(check func(c *model.Cluster, s *State) error) model.Check {
	return func(c *model.Cluster) error {
		_, err := c.MemberNames()
		if err != nil {
			return err
		}

		return check(c, From(c))
	}
}

// syncedWithin is how long a gate on Synced waits in a plan made from planned. One made without the controller's lists can't pass once they are read, so it doesn't wait for them.
func syncedWithin(planned *model.Cluster) time.Duration {
	if From(planned).Unread != "" {
		return 0
	}

	return reconnectTime
}

// unjudgedWithout is check for a gate that needs the controller. While that gives no answer or no lists it waits on the plan's gate waitsOn, which reports why.
func unjudgedWithout(waitsOn string, check model.Check) model.Check {
	return func(c *model.Cluster) error {
		err := check(c)

		// A check on the plan's model fails so on a live one with the lists too, where no other gate says why.
		if !gaveNothing(err) || From(c).Unread == "" {
			return err
		}

		return model.Unjudged(err, waitsOn)
	}
}

// listsUnread is the failure of a check on lists that weren't read.
func listsUnread(s *State) error {
	return fmt.Errorf("%w: %s", errListsUnread, s.Unread)
}

// incusUnread is the failure of a check on what Incus has in its pools on LINSTOR, which wasn't read.
func incusUnread(s *State) error {
	return fmt.Errorf("what Incus has in the LINSTOR pool wasn't read: %s", s.IncusUnread)
}

// listsRead holds when the lists were read, or the cluster has no controller and its topology asks for none.
func listsRead(c *model.Cluster, s *State) error {
	switch {
	case s.Unread != "":
		return listsUnread(s)
	case s.Controller.Connection == "" && hasSection(c):
		return errNotSetUp
	}

	return nil
}

// hasSection reports whether c's topology has a section for linstor, valid or not.
func hasSection(c *model.Cluster) bool {
	if c.Topology == nil {
		return false
	}

	_, found := c.Topology.Modules[moduleName]

	return found
}

// controllerLists holds when there is a controller and its lists were read.
func controllerLists(s *State) error {
	switch {
	case s.Unread != "":
		return listsUnread(s)
	case s.Controller.Connection == "":
		return errUnset
	}

	return nil
}

// satelliteOf is node as LINSTOR lists it, or why it doesn't.
func satelliteOf(s *State, node string) (Satellite, error) {
	satellite, ok := s.Satellites[node]

	switch {
	case s.Unread != "":
		return Satellite{}, listsUnread(s)
	case !ok:
		return Satellite{}, fmt.Errorf("LINSTOR has no node %s", node)
	}

	return satellite, nil
}

// membersListed fails when the lists were read and lack one of nodes that is a member of a cluster with the section. The setup or a join registers every member there.
func membersListed(c *model.Cluster, s *State, nodes []string) error {
	if controllerLists(s) != nil || !hasSection(c) {
		return nil
	}

	return unlisted(c, s, nodes)
}

// unlisted fails for the members among nodes that the lists don't have, whatever the topology says.
func unlisted(c *model.Cluster, s *State, nodes []string) error {
	var missing []string

	for _, node := range nodes {
		_, member := c.Members[node]
		_, listed := s.Satellites[node]

		if member && !listed {
			missing = append(missing, node)
		}
	}

	if len(missing) == 0 {
		return nil
	}

	return model.WontRecover(fmt.Errorf("LINSTOR doesn't list %s. Run virga linstor setup", cluster.Enumerated(missing)))
}

// satelliteOnline holds when node's satellite is ONLINE.
func satelliteOnline(c *model.Cluster, s *State, node string) error {
	satellite, err := satelliteOf(s, node)
	version, other := bootedOther(s, node)

	switch {
	case err != nil:
		return cmp.Or(membersListed(c, s, []string{node}), err)
	case satellite.Connection == online:
		return nil
	case satellite.Connection == versionMismatch && other:
		return fmt.Errorf("%s's satellite is %s and the controller %s. %s", node, version, s.Controller.Version, toOneVersion(node, version, s.Controller.Version))
	case satellite.Connection == versionMismatch:
		return fmt.Errorf("%s runs another satellite than the controller until it reboots", node)
	case satellite.Connection == offline:
		return fmt.Errorf("%s %w (one of another version than the controller's reads so for up to 10 seconds at a time)", node, errOffline)
	}

	return fmt.Errorf("%s is %s", node, satellite.Connection)
}

// bootedOther is the version node has staged, and whether that is known and another than the controller's. A satellite at VERSION_MISMATCH then runs it, as after a power cut, and a reboot doesn't help.
func bootedOther(s *State, node string) (version string, other bool) {
	version = s.Nodes[node].Staged

	return version, version != "" && s.Controller.Version != "" && version != s.Controller.Version
}

// toOneVersion says which of node's satellite and the controller to change, the older one.
func toOneVersion(node, satellite, controller string) string {
	if older(satellite, controller) {
		return fmt.Sprintf("Bring %s's satellite to %s", node, controller)
	}

	return "Bring the controller to " + satellite
}

// older reports whether version is older than other.
func older(version, other string) bool {
	return slices.Compare(numbers(version), numbers(other)) < 0
}

// numbers are the numbers in version, 1, 35 and 3 in "1.35.3".
func numbers(version string) []int {
	var found []int

	for _, digits := range strings.FieldsFunc(version, func(r rune) bool { return r < '0' || r > '9' }) {
		n, _ := strconv.Atoi(digits)
		found = append(found, n)
	}

	return found
}

// satelliteSynced holds when node's satellite is ONLINE, or a member's VERSION_MISMATCH, since DRBD replicates without its satellite. Of a node that is no member it can't tell one that is gone, which LINSTOR lists until it is told, from one that only reboots.
func satelliteSynced(c *model.Cluster, s *State, node string) error {
	_, member := c.Members[node]
	connection := s.Satellites[node].Connection

	switch {
	case !member && connection != online:
		return fmt.Errorf("%s is %s and no member of the cluster. If that is a node that is gone remove it with linstor node lost %s", node, connection, node)
	case connection == versionMismatch:
		return nil
	}

	return satelliteOnline(c, s, node)
}

// downWithPeer holds for a link that is down because the peer's satellite is, which the satellite's report covers. One that DRBD gave up as StandAlone stays down when the satellite is back.
func downWithPeer(s *State, replica Replica, peer string) bool {
	satellite, listed := s.Satellites[peer]
	state, linked := replica.Connections[peer]

	return listed && satellite.Connection != online && satellite.Connection != versionMismatch &&
		linked && state != connected && state != standAlone
}

// inSync are what keeps replica of resource's disks and links from being in sync, but the links that are down with their peer.
func inSync(s *State, resource string, replica Replica) []error {
	var errs []error

	for _, disk := range replica.Disks {
		switch disk {
		case upToDate:
		case diskless:
			// A replica that isn't meant to be diskless reads so when its disk failed, and while it is being made.
			if !replica.Diskless {
				errs = append(errs, fmt.Errorf("%s on %s has lost its disk", resource, replica.Node))
			}

		case "":
			errs = append(errs, fmt.Errorf("%s on %s has a disk with no state", resource, replica.Node))
		default:
			errs = append(errs, fmt.Errorf("%s on %s has a disk %s", resource, replica.Node, disk))
		}
	}

	for _, peer := range slices.Sorted(maps.Keys(replica.Connections)) {
		state := replica.Connections[peer]
		if state == connected || downWithPeer(s, replica, peer) {
			continue
		}

		err := fmt.Errorf("%s's connection from %s to %s is %s", resource, replica.Node, peer, cmp.Or(state, "unknown"))
		if state == standAlone {
			err = model.WontRecover(err)
		}

		errs = append(errs, err)
	}

	for _, peer := range slices.Sorted(maps.Keys(replica.Replication)) {
		state := replica.Replication[peer]
		if state != established && !downWithPeer(s, replica, peer) {
			errs = append(errs, fmt.Errorf("%s's replication from %s to %s is %s", resource, replica.Node, peer, cmp.Or(state, "unknown")))
		}
	}

	return errs
}

// unknownUse counts by node the replicas of which it isn't known whether they are in use.
func unknownUse(s *State) map[string]int {
	unknown := map[string]int{}

	for _, r := range s.Resources {
		for _, replica := range r.Replicas {
			if replica.InUse == nil {
				unknown[replica.Node]++
			}
		}
	}

	return unknown
}

// useUnknown is the failure of a check on n replicas on node of unknown use.
func useUnknown(s *State, node string, n int) error {
	replicas, verb := count(n, "replica")
	status := cmp.Or(s.Satellites[node].Connection, "not listed")

	return fmt.Errorf("Virga can't tell whether %s on %s %s in use while its satellite is %s", replicas, node, verb, status)
}

// sizesUnread are the failures of those of volumes with an exact size and a replica that no node has a size of that counts.
func sizesUnread(s *State, volumes []VolumeDefinition) []error {
	var errs []error

	for _, v := range volumes {
		if !v.Exact || len(s.resource(v.Resource).Replicas) == 0 {
			continue
		}

		sizes, reasons := s.readings(v)
		if len(sizes) == 0 {
			errs = append(errs, s.sizeUnread(v, reasons))
		}
	}

	return errs
}

// The reasons of a node whose replica has links that no satellite gives.
const (
	noLinks             = "no satellite gives its links" // the device was read
	noContainerNorLinks = noContainer + " and " + noLinks
)

// readings are the sizes of v's devices that count, by node, and why each other node has none. A larger size than the exact one always counts. An equal one can be from before v grew, so it counts from a replica connected to every peer with a disk, or when every replica's device was read.
func (s *State) readings(v VolumeDefinition) (sizes map[string]int64, reasons map[string]string) {
	return readingsWith(v, s.resource(v.Resource).Replicas)
}

// readingsWith is readings with v's replicas as given.
func readingsWith(v VolumeDefinition, replicas []Replica) (sizes map[string]int64, reasons map[string]string) {
	if !slices.ContainsFunc(replicas, func(r Replica) bool { return v.Devices[r.Node] == 0 }) {
		return v.Devices, nil
	}

	sizes, reasons = maps.Clone(v.Devices), maps.Clone(v.DevicesUnread)
	if reasons == nil {
		reasons = map[string]string{}
	}

	for _, r := range replicas {
		size, read := sizes[r.Node]
		if size > v.SizeKiB || !read && reasons[r.Node] != noContainer {
			continue
		}

		lost, unknown := linksOf(r, replicas)

		switch {
		case len(lost) > 0:
			reasons[r.Node] = "its replica isn't connected to " + strings.Join(lost, " or ")
		case unknown && read:
			reasons[r.Node] = noLinks
		case unknown:
			reasons[r.Node] = noContainerNorLinks
		default:
			continue
		}

		delete(sizes, r.Node)
	}

	return sizes, reasons
}

// linksOf are the peers with a disk among replicas that r isn't connected to by either end's word, and whether neither end gives the link to another one.
func linksOf(r Replica, replicas []Replica) (lost []string, unknown bool) {
	for _, peer := range replicas {
		if peer.Node == r.Node || peer.Diskless {
			continue
		}

		_, given := r.Connections[peer.Node]
		_, givenByPeer := peer.Connections[r.Node]

		switch {
		case !given && !givenByPeer:
			unknown = true
		case !linked(r, peer):
			lost = append(lost, peer.Node)
		}
	}

	return lost, unknown
}

// lostLinks are the links that linksOf has as lost between any of replicas, each as between its two nodes.
func lostLinks(replicas []Replica) []string {
	var links []string

	for _, r := range replicas {
		lost, _ := linksOf(r, replicas)
		for _, peer := range lost {
			links = append(links, fmt.Sprintf("between %s and %s", min(r.Node, peer), max(r.Node, peer)))
		}
	}

	slices.Sort(links)

	return slices.Compact(links)
}

// relinked is replicas with each link that an end gives connected.
func relinked(replicas []Replica) []Replica {
	back := slices.Clone(replicas)
	for i := range back {
		back[i].Connections = maps.Clone(back[i].Connections)
		for peer := range back[i].Connections {
			back[i].Connections[peer] = connected
		}
	}

	return back
}

// linked reports whether an end of the link between a and b gives it as connected, and neither gives another state.
func linked(a, b Replica) bool {
	near, given := a.Connections[b.Node]
	far, givenByPeer := b.Connections[a.Node]

	return (given || givenByPeer) && (!given || near == connected) && (!givenByPeer || far == connected)
}

// isMajority reports whether n of all are more than half of them.
func isMajority(n, all int) bool {
	return 2*n > all
}

// haveTheVotes reports whether some of all replicas of a resource are more than half of those with a disk, the ones DRBD counts for its quorum. With tie, exactly half of them and more than half of those without a disk are enough too.
func haveTheVotes(some, all []Replica, tie bool) bool {
	disks, allDisks := tally(some, hasDisk), tally(all, hasDisk)
	tied := 2*disks == allDisks && isMajority(len(some)-disks, len(all)-allDisks)

	return isMajority(disks, allDisks) || tie && tied
}

// hasDisk reports whether r is meant to have a disk, also when it lost it.
func hasDisk(r Replica) bool {
	return !r.Diskless
}

// tally is how many of replicas are as is has it.
func tally(replicas []Replica, is func(Replica) bool) int {
	n := 0

	for _, r := range replicas {
		if is(r) {
			n++
		}
	}

	return n
}

// sizeUnread is the failure of a check on v, which no node has a size of for reasons. It names the links to bring back, or without a lost one the nodes to start a container on: any one whose links are up, or else each whose links aren't known.
func (s *State) sizeUnread(v VolumeDefinition, reasons map[string]string) error {
	var (
		failed, linked, unlinked []string
		unknown                  bool
	)

	for _, node := range slices.Sorted(maps.Keys(reasons)) {
		switch reasons[node] {
		case noContainer:
			linked = append(linked, node)
		case noContainerNorLinks:
			unlinked = append(unlinked, node)
		case noLinks:
			unknown = true
		default:
			failed = append(failed, node+": "+reasons[node])
		}
	}

	text, no := fmt.Sprintf("the size of %s wasn't read", s.volumeName(v.Resource)), ", no"
	if len(failed) > 0 {
		text, no = fmt.Sprintf("%s (%s)", text, strings.Join(failed, " and ")), ". No"
	}

	back := s.bringLinksBack(v)

	switch {
	case back != "":
		return fmt.Errorf("%s. %s", text, back)
	case len(linked) > 0:
		return fmt.Errorf("%s%s container runs on %s. %s", text, no, strings.Join(linked, " or "), s.startOnOne(linked))
	case s.readWouldDo(v):
		return errors.New(text)
	case len(unlinked) > 0:
		return fmt.Errorf("%s%s satellite gives its links and no container runs on %s. Start a container on %s whose disks aren't on LINSTOR", text, no, strings.Join(unlinked, " and "), itOr(unlinked, "each of them"))
	case unknown:
		return fmt.Errorf("%s%s satellite gives its links", text, no)
	}

	return errors.New(text)
}

// readWouldDo reports whether v's device wasn't read on a node whose replica has every link up, so a size counts once that read works and no container elsewhere is needed.
func (s *State) readWouldDo(v VolumeDefinition) bool {
	replicas := s.resource(v.Resource).Replicas

	return slices.ContainsFunc(replicas, func(r Replica) bool {
		lost, unknown := linksOf(r, replicas)

		return v.DevicesUnread[r.Node] != "" && len(lost) == 0 && !unknown
	})
}

// bringLinksBack says to bring back v's lost links, which nothing goes on without since LINSTOR isn't in sync either, and to start a container where no size counts with them alone. "" when none is lost.
func (s *State) bringLinksBack(v VolumeDefinition) string {
	replicas := s.resource(v.Resource).Replicas
	lost := lostLinks(replicas)

	var text string

	switch len(lost) {
	case 0:
		return ""
	case 1:
		text = "Bring back the link " + lost[0]
	default:
		text = "Bring back the links " + strings.Join(lost, " and ")
	}

	sizes, reasons := readingsWith(v, relinked(replicas))
	if len(sizes) > 0 {
		return text
	}

	nodes := slices.DeleteFunc(slices.Sorted(maps.Keys(reasons)), func(node string) bool { return reasons[node] != noContainer })
	if len(nodes) == 0 {
		return text
	}

	text += ", and start a container on " + strings.Join(nodes, " or ")
	if s.anyMismatched(nodes) {
		text += " whose disks aren't on LINSTOR"
	}

	return text
}

// anyMismatched reports whether the satellite of one of nodes is another version than the controller's, where no container with a disk on LINSTOR starts.
func (s *State) anyMismatched(nodes []string) bool {
	return slices.ContainsFunc(nodes, func(node string) bool { return s.Satellites[node].Connection == versionMismatch })
}

// startOnOne says to start a container on one of nodes.
func (s *State) startOnOne(nodes []string) string {
	if s.anyMismatched(nodes) {
		return fmt.Sprintf("Start a container on %s whose disks aren't on LINSTOR", itOr(nodes, "one of them"))
	}

	if len(nodes) == 1 {
		return "Start any container there"
	}

	return "Start any container on one of them"
}

// itOr is "it" for a single one of nodes, and several for more.
func itOr(nodes []string, several string) string {
	if len(nodes) == 1 {
		return "it"
	}

	return several
}

// grown are the volumes with an exact size and a device larger than it, of the devices whose size counts.
func grown(s *State) []VolumeDefinition {
	return slices.DeleteFunc(slices.Clone(s.Volumes), func(v VolumeDefinition) bool { return !v.Exact || s.largest(v) <= v.SizeKiB })
}

// largest is the largest size in KiB of v's devices that counts, 0 when none does.
func (s *State) largest(v VolumeDefinition) int64 {
	var largest int64

	sizes, _ := s.readings(v)
	for _, size := range sizes {
		largest = max(largest, size)
	}

	return largest
}

// count is n of noun, and the verb that goes with them.
func count(n int, noun string) (counted, verb string) {
	if n == 1 {
		return "1 " + noun, "is"
	}

	return fmt.Sprintf("%d %ss", n, noun), "are"
}

// incusNames are the volumes and snapshots of resources that Incus made, by the names State.Incus has.
func incusNames(resources []Resource) []string {
	var names []string

	for _, r := range resources {
		if r.IncusType == "" {
			continue
		}

		name := r.IncusType + "/" + r.IncusName
		names = append(names, name)

		for _, snapshot := range r.Snapshots {
			names = append(names, name+"/"+snapshot)
		}
	}

	return names
}

// controllerRead holds when there is a controller and it was read.
func controllerRead(s *State) error {
	switch {
	case s.Controller.Unread != "":
		return fmt.Errorf("%w: %s", errControllerUnread, s.Controller.Unread)
	case s.Controller.Connection == "":
		return errUnset
	}

	return nil
}

// staged is the satellite member starts at its next boot, or why it isn't known.
func staged(s *State, member string) (string, error) {
	m, ok := s.Nodes[member]

	switch {
	case !ok:
		return "", fmt.Errorf("%s isn't in the model", member)
	case m.Staged == "" && m.Unread != "":
		return "", fmt.Errorf("%s's satellite wasn't read: %s", member, m.Unread)
	case m.Staged == "":
		return "", fmt.Errorf("%s %w", member, errNoneStaged)
	}

	return m.Staged, nil
}

// stagedMatches holds when member has the controller's version staged.
func stagedMatches(s *State, member string) error {
	version, err := staged(s, member)
	if err != nil {
		return err
	}

	if version != s.Controller.Version {
		return fmt.Errorf("%s has satellite %s staged while the controller is %s", member, version, s.Controller.Version)
	}

	return nil
}

// stagedForGood is stagedMatches, whose failure waiting won't help when member has another version staged, since the controller refuses that satellite until one of the two is changed.
func stagedForGood(s *State, member string) error {
	err := stagedMatches(s, member)

	staged := s.Nodes[member].Staged
	if staged != "" && staged != s.Controller.Version {
		return model.WontRecover(err)
	}

	return err
}

// report is the errors that aren't nil on one line, each text once, marked as one that waiting won't fix when one of them is, nil when there are none.
func report(errs []error) error {
	var texts []string

	for _, err := range errs {
		if err != nil && !slices.Contains(texts, err.Error()) {
			texts = append(texts, err.Error())
		}
	}

	if len(texts) == 0 {
		return nil
	}

	line := errors.New(strings.Join(texts, ", "))
	if errors.Is(errors.Join(errs...), model.ErrWontRecover) {
		return model.WontRecover(line)
	}

	return line
}
