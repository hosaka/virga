package ovn

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/lxc/incus/v7/shared/api"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/plan"
)

const (
	waitDeadline = 5 * time.Minute  // of each wait for OVN but
	bootDeadline = 15 * time.Minute // of one that a member can still boot in, as incusos has it
	restartTime  = 10 * time.Second // how long a gate rides out a central that restarts
)

// The names of the gate on the centrals' instances and of the gate and the wait on RaftComplete.
const (
	knownGate    = "OVN's centrals are known"
	completeName = "OVN is complete"
)

// seeToReport is how a power-off that began goes on after a refusal. A power-on starts no app before OVN is complete either.
const seeToReport = "See to what the report names and resume the operation. If the apps have to run before that, abandon it and start those that are stopped with incus start"

var (
	_ cluster.PowerOffer = Module{}
	_ cluster.PowerOner  = Module{}
)

// AppsRunning adds to the plan p what OVN needs before virga cluster poweroff
// stops the first app. Virga calls it as a method of [cluster.PowerOffer]. It
// adds nothing when virga operation resume goes on with a power-off that began
// to power off a member.
//
// It adds these gates:
//
//   - "OVN's centrals are known": Virga knows which instance each central runs
//     in, or that no running instance has the address of the central. The gate
//     also fails when the plan stops the instance of a central as an app,
//     because Virga found the instance only after it made the plan.
//   - "no central is on an OVN network": no instance of a central has a network
//     device on an OVN network.
//   - "OVN is complete": [RaftComplete] passes. AppsRunning leaves this gate
//     out when the centrals run in no instance of the cluster.
//
// It also adds notes to the plan: one when the centrals run in no instance of
// the cluster, and one for each other instance that a module names as
// infrastructure and that is on an OVN network.
func (Module) AppsRunning(p *plan.Plan, c *model.Cluster, _ cluster.PowerOffArgs) {
	s := From(c)
	if s.Connection == "" || cluster.PowerOffBegan(p, c) {
		return
	}

	if s.Outside {
		p.Note(outsideNote(s) + ". If one runs in an instance all the same, it is stopped as an app unless a module names it as infrastructure")
	}

	centrals := Module{}.Infrastructure(c)

	for _, i := range cluster.InfrastructureOf(p, c) {
		if slices.ContainsFunc(centrals, named(i)) {
			continue
		}

		for _, network := range s.ovnNetworksOf(i) {
			p.Note(fmt.Sprintf("%s/%s is infrastructure on the OVN network %s, which comes up after a power-on only once Incus has tried it again, up to a minute after the centrals run", i.Project, i.Name, network))
		}
	}

	centralGates(p, c, true)
}

// AppsStopped adds nothing to the plan. It is there because
// [cluster.PowerOffer] has it. The instances of the centrals are
// infrastructure, so each one runs until its member powers off.
func (Module) AppsStopped(*plan.Plan, *model.Cluster, cluster.PowerOffArgs) {}

// InfrastructureRunning adds three waits to the plan p of virga cluster
// poweron, each with a deadline of 5 minutes. Virga calls it as a method of
// [cluster.PowerOner], for the time after the infrastructure instances run and
// before the first app starts.
//
//   - "OVN is complete": [RaftComplete] passes.
//   - "every member is a chassis": [ChassisOn] passes for every member.
//   - "every OVN network has started": [NetworksStarted] passes.
//
// If the centrals run in no instance of the cluster, it adds a note about that
// and the last wait alone.
func (Module) InfrastructureRunning(p *plan.Plan, c *model.Cluster, _ cluster.PowerOnArgs) {
	s := From(c)
	if s.Connection == "" {
		return
	}

	if s.Outside {
		p.Note(outsideNote(s))
	} else {
		p.Wait(plan.Wait{Name: completeName, Check: unlessLeftOutside(RaftComplete), Deadline: waitDeadline, OnFailure: beforeStarts(p)})
		p.Wait(plan.Wait{Name: "every member is a chassis", Check: unlessLeftOutside(everyMemberIsChassis), Deadline: waitDeadline, OnFailure: beforeStarts(p)})
	}

	p.Wait(plan.Wait{Name: "every OVN network has started", Check: NetworksStarted, Deadline: waitDeadline, OnFailure: beforeStarts(p)})
}

// centralGates adds the gates on the centrals to p, planned from c, once however often it is asked. stopsApps says that p is a power-off, which would stop a central it was planned without and has to say how its apps run again. Any other operation finishes one that was abandoned, so it asks less beside a member that is Evacuated or Blocked.
func centralGates(p *plan.Plan, c *model.Cluster, stopsApps bool) {
	if slices.ContainsFunc(p.Gates(), func(gate model.NamedCheck) bool { return gate.Name == knownGate }) {
		return
	}

	known, offOVN, complete := unlessBlocked(centralsKnown), unlessBlocked(centralsOffOVN), unlessBlocked(completeBesideEvacuated)
	if stopsApps {
		known, offOVN, complete = centralsLeftRunning(p, c), resumable(p, centralsOffOVN), resumable(p, databasesComplete)
	}

	p.GateWithin(knownGate, restartTime, known)
	p.Gate("no central is on an OVN network", offOVN)

	if !From(c).Outside {
		p.GateWithin(completeName, restartTime, complete)
	}
}

// resumable is check, whose refusal on a resume says how p, a power-off, goes on. One that waits on another gate leaves that to it.
func resumable(p *plan.Plan, check model.Check) model.Check {
	return func(c *model.Cluster) error {
		err := check(c)
		_, unjudged := model.WaitsOn(err)

		if err == nil || unjudged || !p.Resumed() {
			return err
		}

		return fmt.Errorf("%w. %s", err, seeToReport)
	}
}

// centralsKnown holds when it is known which instance has each address of the key, or that no running one has it.
var centralsKnown = onOVN(func(_ *model.Cluster, s *State) error {
	var reasons []error

	if s.Unread != "" {
		reasons = append(reasons, errors.New(s.Unread))
	}

	for _, central := range s.Centrals {
		reason := central.unknown()

		// An instance that is broken for good never has the state that would tell.
		if strings.HasPrefix(reason, cluster.NoState) {
			reason += ". Delete it if it is broken for good"
		}

		if reason != "" {
			reasons = append(reasons, errors.New(reason))
		}
	}

	err := report(reasons)
	if err != nil {
		return fmt.Errorf("Virga can't tell which instances OVN's centrals run in: %w", err)
	}

	return nil
})

// centralsLeftRunning holds when centralsKnown does and p, a power-off planned from planned, stops none of the centrals as an app.
func centralsLeftRunning(p *plan.Plan, planned *model.Cluster) model.Check {
	known, left := resumable(p, centralsKnown), cluster.InfrastructureOf(p, planned)

	return func(c *model.Cluster) error {
		err := known(c)
		if err != nil {
			return err
		}

		var names []string

		for _, i := range (Module{}).Infrastructure(c) {
			if !slices.ContainsFunc(left, named(i)) {
				names = append(names, i.Project+"/"+i.Name)
			}
		}

		if len(names) == 0 {
			return nil
		}

		fault := "is known as OVN's central only now, and this plan would stop it as an app"
		if len(names) > 1 {
			fault = "are known as OVN's centrals only now, and this plan would stop them as apps"
		}

		again := "Start the power-off again"
		if p.Resumed() {
			again = "Abandon this operation and start the power-off again"
		}

		return model.WontRecover(fmt.Errorf("%s %s. %s", cluster.Enumerated(names), fault, again))
	}
}

// centralsOffOVN holds when no central has a NIC on an OVN network. While the instance of a central isn't known it judges the others, and when those are on none it waits on knownGate.
func centralsOffOVN(c *model.Cluster) error {
	s := From(c)

	var errs []error

	for _, central := range s.Centrals {
		if central.Instance != "" {
			errs = append(errs, central.offOVN(c, s))
		}
	}

	err := report(errs)
	if err != nil {
		return err
	}

	return model.Unjudged(centralsKnown(c), knownGate)
}

// offOVN is why central, whose instance is known, may be on an OVN network, nil when it is on none.
func (central Central) offOVN(c *model.Cluster, s *State) error {
	local := cluster.From(c)
	at := slices.IndexFunc(local.Instances, named(cluster.Instance{Project: central.Project, Name: central.Instance}))

	switch {
	case s.NetworksUnread != "":
		return fmt.Errorf("Virga can't tell which networks are OVN's: %s", s.NetworksUnread)
	case local.Unread != "":
		return fmt.Errorf("Virga can't tell which networks OVN's centrals are on: %s", local.Unread)
	case at < 0:
		return fmt.Errorf("Virga can't tell which networks %s is on: it isn't among the cluster's instances", central.called())
	}

	var errs []error
	for _, network := range s.ovnNetworksOf(local.Instances[at]) {
		errs = append(errs, fmt.Errorf("%s is on the OVN network %s, which only starts once the centrals answer. Move it to a network that isn't OVN's", central.called(), network))
	}

	return report(errs)
}

// databasesComplete is RaftComplete, met where the centrals run outside the cluster. While the instance of a central isn't known it judges the others, and when those are complete it waits on knownGate.
func databasesComplete(c *model.Cluster) error {
	s, unknown := From(c), centralsKnown(c)

	switch {
	case unknown == nil && s.Outside:
		return nil
	case unknown == nil:
		return RaftComplete(c)
	}

	known := slices.DeleteFunc(slices.Clone(s.Centrals), func(central Central) bool { return central.unknown() != "" })

	err := raftsComplete(s, known)
	if err != nil {
		return err
	}

	return model.Unjudged(unknown, knownGate)
}

// unlessOutside is check, met where the centrals run outside the cluster. A plan can be made before a search settles that.
func unlessOutside(check model.Check) model.Check {
	return onOVN(func(c *model.Cluster, s *State) error {
		if s.Outside {
			return nil
		}

		return check(c)
	})
}

// unlessLeftOutside is unlessOutside for a wait of a power-on, which the list of the power-off meets too, since nothing may run yet that would tell.
func unlessLeftOutside(check model.Check) model.Check {
	return onOVN(func(c *model.Cluster, s *State) error {
		if leftNoCentral(c, s) {
			return nil
		}

		return unlessOutside(check)(c)
	})
}

// leftNoCentral reports whether no central's instance is known and the list that a power-off kept has no infrastructure. A power-off keeps every central it leaves running, and passes its gates without one only when they are outside.
func leftNoCentral(c *model.Cluster, s *State) bool {
	kept := cluster.From(c).Kept
	if kept == nil || !kept.ByPowerOff || len(kept.Infrastructure) > 0 || len(s.Centrals) == 0 {
		return false
	}

	return !slices.ContainsFunc(s.Centrals, func(central Central) bool { return central.Instance != "" })
}

// everyMemberIsChassis holds when ChassisOn does for every member of c.
func everyMemberIsChassis(c *model.Cluster) error {
	members, err := c.MemberNames()
	if err != nil {
		return err
	}

	return areChassis(c, members)
}

// areChassis holds when ChassisOn does for each of members.
func areChassis(c *model.Cluster, members []string) error {
	errs := make([]error, len(members))
	for i, member := range members {
		errs[i] = ChassisOn(member)(c)
	}

	return report(errs)
}

// beforeStarts is how p, a power-on, goes on after a wait before its first start.
func beforeStarts(p *plan.Plan) func(report error) string {
	return func(error) string {
		const way = "OVN has to be up first. See to what the report names and resume the operation. incus start starts an app that can't wait"

		if cluster.AppStartsBegan(p) {
			return way
		}

		return "No app was started. " + way
	}
}

// outsideNote is the note on s's centrals, which run outside the cluster.
func outsideNote(s *State) string {
	addresses := make([]string, len(s.Centrals))
	for i, central := range s.Centrals {
		addresses[i] = central.Address
	}

	return fmt.Sprintf("OVN's centrals run in no instance of this cluster, %s, so Virga doesn't judge their databases", cluster.Enumerated(addresses))
}

// ovnNetworksOf are the OVN networks i is on, by name. Incus looks for the network of a NIC in the instance's project, or in the project default when that has no networks of its own.
func (s *State) ovnNetworksOf(i cluster.Instance) []string {
	return slices.DeleteFunc(slices.Clone(i.Networks), func(name string) bool {
		return !slices.ContainsFunc(s.Networks, func(n Network) bool {
			return n.Name == name && (n.Project == i.Project || n.Project == api.ProjectDefaultName)
		})
	})
}
