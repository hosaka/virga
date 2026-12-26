package linstor

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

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
	connected  = "Connected"
	standAlone = "StandAlone" // DRBD has given the peer up, and doesn't try it again
)

// Synced holds when every satellite is ONLINE or VERSION_MISMATCH, no replica is being deleted, and those of the online ones are in sync.
var Synced = onCluster(func(c *model.Cluster, s *State) error {
	err := listsRead(c, s)
	if err != nil {
		return err
	}

	var errs []error

	for _, node := range slices.Sorted(maps.Keys(s.Satellites)) {
		if s.Satellites[node].Connection != versionMismatch {
			errs = append(errs, satelliteOnline(s, node))
		}
	}

	for _, r := range s.Resources {
		for _, replica := range r.Replicas {
			if replica.Deleting {
				errs = append(errs, fmt.Errorf("%s on %s is being deleted", r.Name, replica.Node))
			}

			satellite, listed := s.Satellites[replica.Node]
			if !listed || satellite.Connection == online {
				errs = append(errs, inSync(r.Name, replica)...)
			}
		}
	}

	return report(errs)
})

// SatelliteOnline holds when member's satellite is ONLINE.
func SatelliteOnline(member string) model.Check {
	return onCluster(func(_ *model.Cluster, s *State) error {
		if s.Unread == "" && s.Controller.Connection == "" {
			return errUnset
		}

		return satelliteOnline(s, member)
	})
}

// Idle holds when every replica is known not to be in use.
var Idle = onCluster(func(c *model.Cluster, s *State) error {
	err := listsRead(c, s)
	if err != nil {
		return err
	}

	var errs []error

	for _, r := range s.Resources {
		for _, replica := range r.Replicas {
			switch {
			case replica.InUse == nil:
				status := cmp.Or(s.Satellites[replica.Node].Connection, "not listed")
				errs = append(errs, fmt.Errorf("whether %s is in use on %s is unknown, its satellite is %s", r.Name, replica.Node, status))
			case *replica.InUse:
				errs = append(errs, fmt.Errorf("%s is in use on %s", r.Name, replica.Node))
			}
		}
	}

	return report(errs)
})

// Agrees holds when Incus and LINSTOR know the same volumes and snapshots. A resource Incus didn't make is left out.
var Agrees = onCluster(func(c *model.Cluster, s *State) error {
	err := listsRead(c, s)

	switch {
	case err != nil:
		return err
	case s.IncusUnread != "":
		return fmt.Errorf("what Incus has in the LINSTOR pool wasn't read: %s", s.IncusUnread)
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
})

// StagedMatchesController holds when the satellite member starts at its next boot is the controller's version.
func StagedMatchesController(member string) model.Check {
	return onCluster(func(_ *model.Cluster, s *State) error {
		err := controllerRead(s)
		if err != nil {
			return err
		}

		return stagedMatches(s, member)
	})
}

// ControllerAnswers holds when the controller is read and every member has its version staged.
var ControllerAnswers = onCluster(func(c *model.Cluster, s *State) error {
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
		err := stagedMatches(s, member)
		// The controller refuses a satellite of another version until one of the two is changed.
		staged := s.Members[member].Staged
		if staged != "" && staged != s.Controller.Version {
			err = model.WontRecover(err)
		}

		errs = append(errs, err)
	}

	return report(errs)
})

var (
	errUnset      = errors.New(connectionKey + " is unset")
	errNoneStaged = errors.New("has no satellite staged")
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

// listsUnread is the failure of a check on lists that weren't read.
func listsUnread(s *State) error {
	return fmt.Errorf("the controller's lists weren't read: %s", s.Unread)
}

// listsRead holds when the lists were read, or the cluster has no controller and its topology asks for none.
func listsRead(c *model.Cluster, s *State) error {
	if s.Unread != "" {
		return listsUnread(s)
	}

	if s.Controller.Connection != "" || c.Topology == nil {
		return nil
	}

	_, section := c.Topology.Modules[moduleName]
	if section {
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

// satelliteOnline holds when node's satellite is ONLINE.
func satelliteOnline(s *State, node string) error {
	satellite, err := satelliteOf(s, node)

	switch {
	case err != nil:
		return err
	case satellite.Connection == online:
		return nil
	case satellite.Connection == versionMismatch:
		return fmt.Errorf("%s runs another satellite than the controller until it reboots", node)
	case satellite.Connection == offline:
		return fmt.Errorf("%s is OFFLINE, which a satellite of another version than the controller's reads for a moment too", node)
	}

	return fmt.Errorf("%s is %s", node, satellite.Connection)
}

// inSync are what keeps replica of resource's disks and links from being in sync.
func inSync(resource string, replica Replica) []error {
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
		if state == connected {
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
		if state != established {
			errs = append(errs, fmt.Errorf("%s's replication from %s to %s is %s", resource, replica.Node, peer, cmp.Or(state, "unknown")))
		}
	}

	return errs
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
		return fmt.Errorf("the controller wasn't read: %s", s.Controller.Unread)
	case s.Controller.Connection == "":
		return errUnset
	}

	return nil
}

// staged is the satellite member starts at its next boot, or why it isn't known.
func staged(s *State, member string) (string, error) {
	m, ok := s.Members[member]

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
		return fmt.Errorf("%s has satellite %s staged, the controller is %s", member, version, s.Controller.Version)
	}

	return nil
}

// report is the errors that aren't nil on one line, marked as one that waiting won't fix when one of them is, nil when there are none.
func report(errs []error) error {
	var texts []string

	for _, err := range errs {
		if err != nil {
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
