package ovn

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"time"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/plan"
)

// chassisDeadline is how long a node that joined has to become a chassis.
const chassisDeadline = 2 * time.Minute

// leaderGate is the name of the gate on HasLeader, which the one on an old chassis waits on.
const leaderGate = "OVN has a leader"

// takenFields are the fields of its OVN service that a joining node takes from a member's.
var takenFields = []string{databaseField, "tunnel_protocol", "tls_client_certificate", "tls_client_key", "tls_ca_certificate"}

var _ cluster.Joiner = Module{}

// BeforeJoin adds the gates that say the node can become a chassis, and switches its OVN service on, since Incus connects to it as the node joins. One that is on already is sent the settings too, since it may not run.
func (Module) BeforeJoin(p *plan.Plan, c *model.Cluster, a cluster.JoinArgs) {
	s := From(c)
	if s.Connection == "" || cluster.Bootstraps(p) {
		return
	}

	if s.Outside {
		p.Note(outsideNote(s))
	} else {
		p.GateWithin(leaderGate, restartTime, unlessOutside(HasLeader))
	}

	p.Gate("a member has OVN's database", hasSettingsFor(a.Node))

	if !s.Outside {
		p.Gate("OVN lists no old chassis of "+a.Node, noOldChassis(a.Node))
	}

	p.Step(enableStep(p, c, a.Node, "the southbound database, the tunnel protocol and the TLS certificates and key of the first member by name that is online and has its own on", settingsFor(c, a.Node)))
}

// AfterJoin waits until the node is a chassis with its OVN networks started, and of centrals outside the cluster for the networks alone.
func (Module) AfterJoin(p *plan.Plan, c *model.Cluster, a cluster.JoinArgs) {
	s := From(c)
	if s.Connection == "" || cluster.Bootstraps(p) {
		return
	}

	goOn := func(error) string {
		return a.Node + " is a member already. See to what the report names and resume the operation"
	}

	if !s.Outside {
		p.Wait(plan.Wait{Name: a.Node + " is a chassis", Check: unlessOutside(ChassisOn(a.Node)), Deadline: chassisDeadline, OnFailure: goOn})
	}

	p.Wait(plan.Wait{Name: a.Node + "'s OVN networks have started", Check: NetworksStartedOn(a.Node), Deadline: waitDeadline, OnFailure: goOn})
}

// hasSettingsFor holds when a member beside node is online and has its OVN service on.
func hasSettingsFor(node string) model.Check {
	return func(c *model.Cluster) error {
		_, err := c.MemberNames()
		if err != nil {
			return err
		}

		var without []error

		for _, member := range onlineBeside(c, node) {
			n := From(c).Nodes[member]

			switch {
			case n.Unread != "":
				without = append(without, unread(member, errors.New(n.Unread)))
			case !n.Service.Enabled:
				without = append(without, isOff(member))
			default:
				return nil
			}
		}

		return noSettingsFor(node, without)
	}
}

// settingsFor gives node the settings of the first member by name that is online in the run's newest model and has its OVN service on by then. planned is the plan's model.
func settingsFor(planned *model.Cluster, node string) func(ctx context.Context, a *plan.Action) (settings, error) {
	return func(ctx context.Context, a *plan.Action) (settings, error) {
		newest := a.Target.Earlier
		if newest == nil {
			newest = planned
		}

		var without []error

		for _, member := range onlineBeside(newest, node) {
			_, config, err := serviceConfig(ctx, a, planned, member)

			switch {
			case err != nil:
				without = append(without, unread(member, err))
			case !isOn(config):
				without = append(without, isOff(member))
			default:
				return settingsOf(member, config), nil
			}
		}

		return settings{}, noSettingsFor(node, without)
	}
}

// settingsOf are what a joining node takes of config, that of member's OVN service. A field that member lacks is emptied.
func settingsOf(member string, config map[string]any) settings {
	fields := map[string]any{}

	for _, field := range takenFields {
		value, ok := config[field]
		if !ok {
			value = ""
		}

		fields[field] = value
	}

	return settings{fields: fields, says: fmt.Sprintf("switching it on with %s's settings and the southbound database %v", member, fields[databaseField])}
}

// onlineBeside are the members of c but node that are online, by name.
func onlineBeside(c *model.Cluster, node string) []string {
	members, _ := c.MemberNames() // none when they weren't read

	return slices.DeleteFunc(members, func(member string) bool { return member == node || c.Members[member].Status != model.Online })
}

// unread is that member's OVN service wasn't read, for err.
func unread(member string, err error) error {
	return fmt.Errorf("%s wasn't read: %w", member, err)
}

// isOff is that member's OVN service is off.
func isOff(member string) error {
	return fmt.Errorf("%s's OVN service is off", member)
}

// noSettingsFor is that no member gives node its settings, with why each of those online doesn't.
func noSettingsFor(node string, without []error) error {
	err := fmt.Errorf("no member that is Online has its OVN service on, so there is none to take %s's settings from", node)
	if len(without) == 0 {
		return err
	}

	return fmt.Errorf("%w: %w", err, report(without))
}

// noOldChassis holds when OVN lists no chassis with node's host name or tunnel address, once node's own OVN service is on, which can have made the chassis, and where the centrals run outside the cluster.
func noOldChassis(node string) model.Check {
	return func(c *model.Cluster) error {
		s := From(c)
		n, leader := s.Nodes[node], HasLeader(c)
		notKnown := func(why string) error {
			return fmt.Errorf("Virga can't tell whether OVN lists an old chassis of %s: %s", node, why)
		}

		switch {
		case s.Outside, n.Service.Enabled:
			return nil
		case n.Unread != "":
			return notKnown(unread(node, errors.New(n.Unread)).Error())
		case n.Hostname == "":
			return notKnown(node + " reports no host name")
		case s.Connection == "": // the key was unset or the members weren't read since the plan
			return model.Unjudged(leader, leaderGate)
		case s.ChassisUnread != "" && leader != nil:
			return model.Unjudged(notKnown("the chassis weren't read: "+s.ChassisUnread), leaderGate)
		case s.ChassisUnread != "":
			return notKnown("the chassis weren't read: " + s.ChassisUnread)
		}

		address := tunnelAddress(c, node)

		var errs []error

		for _, chassis := range s.Chassis {
			if chassis.Hostname == n.Hostname || slices.Contains(chassis.Addresses, address) {
				errs = append(errs, fmt.Errorf("OVN still lists the chassis %s of %s, from before it was reinstalled, and %s can't become one beside it. Remove it with ovn-sbctl --no-leader-only chassis-del %s in a central and run this again", chassis.Name, node, node, chassis.Name))
			}
		}

		return report(errs)
	}
}

// tunnelAddress is the address of node's tunnels, as its OVN service has it. While that names none it is the node's own, since IncusOS takes the one of its interface with the role cluster.
func tunnelAddress(c *model.Cluster, node string) string {
	address := From(c).Nodes[node].Service.TunnelAddress
	if address != "" {
		return address
	}

	host, _, err := net.SplitHostPort(c.Nodes[node].Address)
	if err != nil {
		return ""
	}

	return host
}
