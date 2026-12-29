package ovn

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/model"
)

// clusterMember is the status of a raft's server that takes part in it.
const clusterMember = "cluster member"

var (
	errUnset     = errors.New(connectionKey + " is unset, so this cluster has no OVN")
	errOutside   = errors.New("OVN's centrals run in no instance of this cluster, so their databases can't be read")
	errNoCentral = errors.New("no central of OVN was read")
)

// RaftComplete is the check ovn.raft. It passes when OVN's databases have a
// leader and all of their servers. On every central, the northbound and the
// southbound database must be part of their cluster, name a leader, and list as
// many servers as OVN has centrals.
//
// RaftComplete fails in these cases too, and so do [HasLeader],
// [ChassisComplete] and [ChassisOn]:
//
//   - The model has no list of the members. The error then wraps
//     [model.ErrNoCluster] or [model.ErrMembersUnread].
//   - The cluster has no OVN, which means that the key
//     network.ovn.northbound_connection of Incus is unset.
//   - The key doesn't give the addresses of the centrals.
//   - No central runs in an instance of this cluster, so Virga can't read the
//     databases.
//
// The check reads the part of this module with [From], so it panics on a model
// without that part. This is true for every check of this package.
var RaftComplete = onDatabases(checkRaftComplete)

func checkRaftComplete(_ *model.Cluster, s *State) error {
	return raftsComplete(s, s.Centrals)
}

// HasLeader is a check that passes when each of OVN's two databases has a
// leader. For each database, one central is enough: that central must be part
// of the cluster of the database and name a leader. So HasLeader can pass while
// a central is down, when [RaftComplete] fails.
//
// It also fails in the cases that RaftComplete lists.
var HasLeader = onDatabases(checkHasLeader)

func checkHasLeader(_ *model.Cluster, s *State) error {
	byDatabase := map[string][]error{}

	for _, central := range s.Centrals {
		for _, db := range central.databases() {
			byDatabase[db.name] = append(byDatabase[db.name], central.vouches(db))
		}
	}

	var errs []error

	for _, name := range []string{northboundName, southboundName} {
		if slices.Contains(byDatabase[name], nil) {
			continue
		}

		errs = append(errs, fmt.Errorf("OVN's %s database has no leader: %w", name, report(byDatabase[name])))
	}

	return report(errs)
}

// ChassisComplete is the check ovn.chassis. It passes when every member takes
// part in OVN and no other host does. A chassis is a host that OVN runs
// networks on. Every member must have its OVN service on, and OVN must list a
// chassis with the host name of the member. OVN must list no chassis whose host
// name is not the host name of a member, such as the chassis of a node that was
// removed.
//
// It also fails in the cases that [RaftComplete] lists, and when Virga couldn't
// read the chassis.
var ChassisComplete = onChassis(checkChassisComplete)

func checkChassisComplete(c *model.Cluster, s *State) error {
	var (
		errs  []error
		hosts = map[string]bool{}
		known = true
	)

	members, _ := c.MemberNames() // onChassis has read them

	for _, member := range members {
		errs = append(errs, isChassis(s, member))
		host := s.Nodes[member].Hostname
		hosts[host], known = true, known && host != ""
	}

	// Without every member's host name a member's chassis would pass for one of no member.
	if !known {
		return report(errs)
	}

	for _, chassis := range s.Chassis {
		if !hosts[chassis.Hostname] {
			errs = append(errs, ofNoMember(s, chassis))
		}
	}

	return report(errs)
}

// ofNoMember says how to be rid of chassis, whose host is no member. A node whose OVN service is on, as a join that failed leaves it, would register a deleted one again.
func ofNoMember(s *State, chassis Chassis) error {
	remove := "ovn-sbctl --no-leader-only chassis-del " + chassis.Name + " in a central"

	for _, node := range s.Nodes {
		if node.Hostname == chassis.Hostname && node.Service.Enabled {
			return fmt.Errorf("OVN lists the chassis %s of %s, which is no member yet and has its OVN service on. Finish its join, or switch the service off and remove the chassis with %s", chassis.Name, chassis.Hostname, remove)
		}
	}

	return fmt.Errorf("OVN lists the chassis %s of %s, which is no member. Remove it with %s", chassis.Name, chassis.Hostname, remove)
}

// ChassisOn returns a check that passes when member has its OVN service on and
// OVN lists a chassis with the host name of member. It is the part of
// [ChassisComplete] for one member, and it fails in the same other cases.
// [Module.AfterJoin] waits on it for the node that joined.
func ChassisOn(member string) model.Check {
	return onChassis(func(_ *model.Cluster, s *State) error {
		return isChassis(s, member)
	})
}

// NetworksStarted is the check ovn.networks. It passes when Incus started every
// OVN network on every member that is online. On each such member, no OVN
// network has the status Unavailable, and each network has its port to the
// uplink.
//
// The check leaves out a network whose creation failed or isn't finished, and a
// member that isn't online. It judges what Incus reports, and it sends no
// traffic through a network.
//
// It fails when the model has no list of the members, with an error that wraps
// [model.ErrNoCluster] or [model.ErrMembersUnread]. It fails on a cluster
// without OVN, and when Virga couldn't read the networks. It doesn't need the
// centrals in an instance of this cluster, as the checks on the databases do.
var NetworksStarted = onOVN(checkNetworksStarted)

func checkNetworksStarted(c *model.Cluster, s *State) error {
	members, _ := c.MemberNames() // onOVN has read them

	return networksStarted(c, s, members)
}

// NetworksStartedOn returns a check that is [NetworksStarted] for member alone.
// The check also fails when member is not a member that is online.
func NetworksStartedOn(member string) model.Check {
	return onOVN(func(c *model.Cluster, s *State) error {
		err := cluster.MemberIs(member, model.Online)(c)
		if err != nil {
			return err
		}

		return networksStarted(c, s, []string{member})
	})
}

// onOVN is check on a model of a cluster whose members were read and that uses OVN.
func onOVN(check func(c *model.Cluster, s *State) error) model.Check {
	return func(c *model.Cluster) error {
		_, err := c.MemberNames()
		if err != nil {
			return err
		}

		s := From(c)
		if s.Connection == "" {
			return errUnset
		}

		return check(c, s)
	}
}

// onDatabases is check once the key tells the centrals and they can be in the cluster's instances.
func onDatabases(check func(c *model.Cluster, s *State) error) model.Check {
	return onOVN(func(c *model.Cluster, s *State) error {
		switch {
		case s.Unread != "":
			return errors.New(s.Unread)
		case s.Outside:
			return errOutside
		case len(s.Centrals) == 0:
			return errNoCentral
		}

		return check(c, s)
	})
}

// onChassis is check once the chassis were read.
func onChassis(check func(c *model.Cluster, s *State) error) model.Check {
	return onDatabases(func(c *model.Cluster, s *State) error {
		if s.ChassisUnread != "" {
			return fmt.Errorf("OVN's chassis weren't read: %s", s.ChassisUnread)
		}

		return check(c, s)
	})
}

// The names of a central's databases.
const (
	northboundName = "northbound"
	southboundName = "southbound"
)

// database is one of a central's databases by name.
type database struct {
	name string
	raft Raft
}

func (central Central) databases() []database {
	return []database{{northboundName, central.Northbound}, {southboundName, central.Southbound}}
}

// raftsComplete is why the databases of centrals, some of s's, aren't complete, nil when they are.
func raftsComplete(s *State, centrals []Central) error {
	var errs []error

	for _, central := range centrals {
		for _, db := range central.databases() {
			errs = append(errs, central.vouches(db), central.listsServers(db, len(s.Centrals)))
		}
	}

	return report(errs)
}

// called is what a failure names central by.
func (central Central) called() string {
	if central.Instance == "" {
		return "OVN's central at " + central.Address
	}

	return central.Project + "/" + central.Instance
}

// vouches is why central doesn't say that db has a leader, nil when it does.
func (central Central) vouches(db database) error {
	switch {
	case db.raft.Unread != "" && central.Northbound.Unread == central.Southbound.Unread:
		return fmt.Errorf("%s wasn't read: %s", central.called(), db.raft.Unread)
	case db.raft.Unread != "":
		return fmt.Errorf("%s's %s database wasn't read: %s", central.called(), db.name, db.raft.Unread)
	case db.raft.Status != clusterMember:
		return fmt.Errorf("%s's %s database has no leader, %s", central.called(), db.name, db.raft.Status)
	case !db.raft.led():
		return fmt.Errorf("%s's %s database has no leader", central.called(), db.name)
	}

	return nil
}

// listsServers is why central's server of db doesn't list one server for each of the centrals, nil when it does or wasn't read.
func (central Central) listsServers(db database, centrals int) error {
	if db.raft.Unread != "" || len(db.raft.Servers) == centrals {
		return nil
	}

	return fmt.Errorf("%s's %s database lists %s, and OVN has %s", central.called(), db.name, counted(len(db.raft.Servers), "server"), counted(centrals, "central"))
}

// counted is n of noun, "1 server" and "3 servers".
func counted(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}

	return fmt.Sprintf("%d %s", n, noun)
}

// isChassis is why member isn't a chassis, nil when it is one.
func isChassis(s *State, member string) error {
	node := s.Nodes[member]

	switch {
	case node.Unread != "":
		return fmt.Errorf("%s wasn't read: %s", member, node.Unread)
	case node.Hostname == "":
		return fmt.Errorf("%s reports no host name, so Virga can't tell whether it has a chassis", member)
	case !node.Service.Enabled:
		return fmt.Errorf("%s's OVN service is off", member)
	case !slices.ContainsFunc(s.Chassis, func(chassis Chassis) bool { return chassis.Hostname == node.Hostname }):
		return fmt.Errorf("%s has no chassis of its host name, %s", member, node.Hostname)
	}

	return nil
}

// networksStarted is why OVN networks haven't started on those of members that are online, nil when all have.
func networksStarted(c *model.Cluster, s *State, members []string) error {
	if s.NetworksUnread != "" {
		return fmt.Errorf("the OVN networks weren't read: %s", s.NetworksUnread)
	}

	var errs []error

	for _, n := range s.Networks {
		if !n.starts() {
			continue
		}

		for _, member := range members {
			if c.Members[member].Status == model.Online {
				errs = append(errs, startedOn(n, member))
			}
		}
	}

	return report(errs)
}

// startedOn is why n hasn't started on member, nil when it has.
func startedOn(n Network, member string) error {
	on, read := n.Members[member]
	notStarted := func(why string) error {
		return fmt.Errorf("%s/%s hasn't started on %s: %s. Incus tries again every minute", n.Project, n.Name, member, why)
	}

	switch {
	case !read:
		return fmt.Errorf("%s/%s on %s wasn't read", n.Project, n.Name, member)
	case on.Unread != "":
		return fmt.Errorf("%s/%s on %s wasn't read: %s", n.Project, n.Name, member, on.Unread)
	case on.Status == api.NetworkStatusUnavailable:
		return notStarted("Incus has it as " + on.Status)
	case on.PortMissing:
		return notStarted("its port to the uplink isn't there")
	}

	return nil
}

// report is the errors that aren't nil on one line, each text once, nil when there are none.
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

	return errors.New(strings.Join(texts, ", "))
}
