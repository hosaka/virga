package linstor

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"hosaka.cc/virga/cluster"
	"hosaka.cc/virga/incusos"
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/plan"
)

// SetupArgs are the arguments of [Setup], which is the command virga linstor
// setup, and of [Entries].
type SetupArgs struct {
	// Wipe names the drives that the setup erases before it creates their
	// pool, from --wipe. Each value is <node>:<drive>, with the names of
	// the topology. The node must be a member of the cluster that isn't
	// diskless, and the drive must be one of the Drives of the [Settings].
	Wipe []string `flag:"wipe" help:"Erase this drive before its pool is created, given as <node>:<drive>. Can be given more than once"`
}

// Setup is the operation behind virga linstor setup. It brings LINSTOR to every
// member of a cluster that is formed and whose Incus uses a controller.
//
// Its plan is the gate "the controller answers", which holds when
// [ControllerAnswers] passes, and then what [Entries] adds. While Incus uses no
// controller, the gate refuses the plan, and its error names the version that
// the controller must run.
//
// Setup.With(SetupArgs{}) returns the intent to run the operation, for a layer
// or a test. An operation of your own that brings the controller in its steps
// calls [Entries], because that gate refuses its plan before the first step.
var Setup = op.New(setupSpec)

// setupSpec is what declares Setup: its help and its plan.
var setupSpec = op.Spec[SetupArgs]{
	Name:    "setup",
	Summary: "Bring LINSTOR to every member of the cluster",
	Description: `Bring LINSTOR to every member of the cluster, as the linstor section of the topology
says. The command changes every member, so it is refused unless every member is Online.
No drive is erased unless you name it with --wipe.

Each member gets an IncusOS pool on its drives for LINSTOR. Virga then switches on the
member's satellite, which is its LINSTOR service, and pins the version of the satellite.
It registers the satellite in LINSTOR and creates LINSTOR's storage pool on the member. A
member that the section lists as diskless gets a satellite and no pool.

After the last member, Virga creates the Incus pool on LINSTOR. If the section has
created_by: code, Virga leaves that to the code of your repository.

You can run the command again. It passes over what is there already and sends nothing
for it.

Virga doesn't bring LINSTOR's controller. On a real cluster, take these steps in this
order:
  1. Run virga cluster bootstrap.
  2. Install the controller by your own means, and set the key
     storage.linstor.controller_connection of Incus to its address. The controller must
     have the version of the satellites. While the key is unset, the command
     virga linstor setup --dry-run is refused, and the refusal names that version.
  3. Run virga linstor setup.
  4. Apply the whole code of your infrastructure.

--wipe takes a drive of the linstor section, on a member that isn't diskless. The command
is refused for any other value. A drive that is in its pool already isn't erased.`,
	Examples: []string{
		"virga linstor setup --dry-run",
		"virga linstor setup",
		"virga linstor setup --wipe node-2:linstor",
	},
	Plan: planSetup,
}

// planSetup brings LINSTOR to every member of c, whose Incus must use a controller already.
func planSetup(p *plan.Plan, c *model.Cluster, a SetupArgs) {
	p.Gate(controllerAnswers, func(c *model.Cluster) error {
		version, _ := StagedVersion(c) // the gates on the satellites say why there is none

		return withWay(ControllerAnswers(c), version, "run virga linstor setup again")
	})

	members, _ := c.MemberNames() // a gate of Entries refuses the plan without one
	if len(members) > 0 {
		p.Summary("brings LINSTOR to " + strings.Join(members, ", "))
	}

	Entries(p, c, a)
}

// Entries adds to the plan p what brings LINSTOR to every member of the model
// c. Call it in the plan of an operation of your own, after the steps that
// bring the controller:
//
//	linstor.Entries(p, c, linstor.SetupArgs{})
//
// Before these entries run, the key storage.linstor.controller_connection of
// Incus must name a controller that runs the version of the satellites, which
// [StagedVersion] returns. c is the model that the plan is made from, and the
// key can be unset in it.
//
// The gates refuse the plan in these cases:
//
//   - The topology has no valid section for linstor, or it lacks a member of
//     the cluster. The section is described at [Settings].
//   - A value of a.Wipe names no drive that the setup creates a pool on.
//   - A member isn't Online.
//   - The members don't all have the application incus-linstor with one version
//     of the satellite staged.
//   - A drive for LINSTOR boots its member or is in another pool.
//   - LINSTOR still lists a storage pool on a member that lost it.
//   - The Incus pool on LINSTOR is there, and it never places a volume on the
//     storage pool that a member gets.
//
// The last two need the lists of the controller. Virga judges every gate before
// the first step, so these two hold while the key is unset.
//
// The steps and the waits come in this order:
//
//   - Wait up to 5 minutes until [ControllerAnswers] passes. The wait fails at
//     once when the controller has another version than the satellites.
//   - For each member, by name, create the IncusOS pool on its drives for
//     LINSTOR. A drive that a.Wipe names is erased first. Then switch on the
//     LINSTOR service, pin the application incus-linstor, register the
//     satellite, wait up to 2 minutes until it is ONLINE, and create the
//     storage pool of LINSTOR.
//   - Define the Incus pool on LINSTOR on each member, and then create it for
//     the cluster. When CreatedBy of the [Settings] is [CreatedByCode], these
//     steps are left out.
//
// A diskless member gets no IncusOS pool and no storage pool. Virga passes over
// each step whose result is there already, so the entries send nothing on a
// cluster that has LINSTOR.
//
// The postconditions are that the satellite of every member is ONLINE and,
// unless CreatedBy is [CreatedByCode], that every member has the Incus pool
// with the status Created.
func Entries(p *plan.Plan, c *model.Cluster, a SetupArgs) {
	s := setupGate(p, c, a.Wipe)
	if s == nil {
		return
	}

	members, _ := c.MemberNames() // the next gate says why there are none
	p.Gate("every member is online", everyMemberOnline(members))

	if len(members) == 0 {
		return
	}

	setupGates(p, c, s, members)
	p.Wait(controllerWait(c))

	for _, member := range members {
		p.Section(member)
		incusos.StorageSteps(p, c, member, storageOf(c, s, member), wipedOn(member, a.Wipe))
		p.Step(enableStep(c, member))
		p.Step(pinStep(c, member))
		satelliteEntries(p, c, s, member)
	}

	p.Section("on the cluster")
	p.Post("every member's satellite is online", everySatelliteOnline)

	if s.CreatedBy == CreatedByCode {
		return
	}

	for _, member := range members {
		p.Step(definePoolStep(c, member, s))
	}

	p.Step(createPoolStep(c, members[0], s))
	p.Post(fmt.Sprintf("the pool %s is created on every member", s.Pool), poolOnEveryMember(s.Pool))
}

// setupGate adds the gate of a setup on the linstor section and on wipe, the values of --wipe. It is c's section, nil when the gate fails on c.
func setupGate(p *plan.Plan, c *model.Cluster, wipe []string) *Settings {
	p.Gate("the linstor section", func(c *model.Cluster) error {
		_, err := setupSection(c, wipe)

		return err
	})

	s, _ := setupSection(c, wipe)

	return s
}

// setupSection is the linstor section of c's topology, which a setup needs to have the storage of each member and each drive that wipe names.
func setupSection(c *model.Cluster, wipe []string) (*Settings, error) {
	s, err := SettingsOf(c.Topology)

	switch {
	case err != nil:
		return nil, err
	case c.Topology == nil:
		return nil, errors.New("the setup needs the cluster's topology, which a real cluster gets from an adapter whose nodes have addresses")
	case s == nil:
		return nil, fmt.Errorf("topology %s has no section for %s. Add one with the pool and the drives of LINSTOR, and run this again", c.Topology.Name, moduleName)
	}

	members, err := c.MemberNames()
	if err != nil {
		return s, nil // the gate on the members says why
	}

	var errs []error

	for _, member := range members {
		if !hasNode(c.Topology, member) {
			errs = append(errs, fmt.Errorf("%s is a member of the cluster and no node of the topology, so the linstor section doesn't say what storage it has. Add %s to the topology, or remove the member", member, member))
		}
	}

	for _, value := range wipe {
		errs = append(errs, s.checkWipe(c.Topology.Name, members, value))
	}

	err = report(errs)
	if err != nil {
		return nil, err
	}

	return s, nil
}

// checkWipe refuses value of --wipe unless it names a drive that a setup of members creates a pool on. topology is the name of the section's topology.
func (s Settings) checkWipe(topology string, members []string, value string) error {
	node, drive, ok := strings.Cut(value, ":")

	switch {
	case !ok:
		return fmt.Errorf("--wipe %s isn't <node>:<drive>", value)
	case !slices.Contains(members, node):
		return fmt.Errorf("--wipe %s names node %s, which is no member of the cluster", value, node)
	case s.isDiskless(node) || !slices.Contains(s.Drives, drive):
		return fmt.Errorf("--wipe %s names drive %s, which the linstor section of topology %s doesn't have on %s", value, drive, topology, node)
	}

	return nil
}

// setupGates adds the gates of a setup on the satellites and the storage of members, at least one. While the controller gives no answer or no lists, one gate of the plan reports why and the others wait on it.
func setupGates(p *plan.Plan, c *model.Cluster, s *Settings, members []string) {
	p.Gate("every member runs "+application, func(c *model.Cluster) error { return withApplication(unstaged(c, members)...) })
	p.Gate("one satellite version", func(c *model.Cluster) error {
		_, err := versionOn(c, members)

		return err
	})

	for _, member := range members {
		incusos.StorageGates(p, c, member, storageOf(c, s, member))
	}

	for _, member := range members {
		p.Gate("LINSTOR lists no old storage pool on "+member, unjudgedAfter(p.Gates(), noOldStoragePool(s, member)))
	}

	places := ""

	for _, member := range members {
		if s.isDiskless(member) {
			continue
		}

		name := fmt.Sprintf("the pool %s can place on %s", s.Pool, member)
		p.Gate(name, unjudgedAfter(p.Gates(), placesOnStoragePool(s, member, "the setup", groupKnownIfAny(s.Pool, places))))

		if places == "" {
			places = name
		}
	}
}

// unjudgedAfter is check for a gate after gates. While the controller gives no answer or no lists it waits on the first of gates that fails for that.
func unjudgedAfter(gates []model.NamedCheck, check model.Check) model.Check {
	return func(c *model.Cluster) error {
		err := check(c)
		if !gaveNothing(err) {
			return err
		}

		first := slices.IndexFunc(gates, func(g model.NamedCheck) bool { return gaveNothing(g.Check(c)) })
		if first < 0 {
			return err
		}

		return unjudgedWithout(gates[first].Name, check)(c)
	}
}

// groupKnownIfAny is groupKnown for pool, and holds while the cluster's Incus uses no controller. It waits on the gate first unless that is "".
func groupKnownIfAny(pool, first string) model.Check {
	return func(c *model.Cluster) error {
		s := From(c)
		if s.Controller.Connection == "" {
			return nil
		}

		err := groupKnown(s, pool)
		if first == "" {
			return err
		}

		return model.Unjudged(err, first)
	}
}

// everyMemberOnline holds when the cluster listed its members and each of members is one that is Online.
func everyMemberOnline(members []string) model.Check {
	return func(c *model.Cluster) error {
		_, err := c.MemberNames()
		if err != nil {
			return err
		}

		var errs []error
		for _, member := range members {
			errs = append(errs, cluster.MemberIs(member, cluster.Online)(c))
		}

		return report(errs)
	}
}

// poolOnEveryMember holds when the Incus pool named pool is Created on every member.
func poolOnEveryMember(pool string) model.Check {
	return func(c *model.Cluster) error {
		members, err := c.MemberNames()
		if err != nil {
			return err
		}

		var errs []error
		for _, member := range members {
			errs = append(errs, cluster.PoolCreated(pool, member)(c))
		}

		return report(errs)
	}
}
