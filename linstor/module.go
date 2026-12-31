// Package linstor is the module of Virga for the LINSTOR storage of a cluster.
// It reads and judges that storage. It brings LINSTOR to the members of a
// cluster in an operation of its own, and to a node that joins a cluster with
// LINSTOR. It takes LINSTOR through an update, a reboot and a power-off.
//
// LINSTOR keeps a volume as replicas on more than one node, and DRBD keeps the
// replicas in sync. LINSTOR has one controller, which keeps the lists of the
// nodes, the storage pools and the volumes. Each node runs a satellite, which
// is the LINSTOR service of the node. On IncusOS the satellite comes with the
// application incus-linstor. When IncusOS downloads another version of the
// application, the node runs that satellite after its next start. The comments
// of this package call it the staged satellite.
//
// To use the module, add a [Module] to the Modules of your
// [hosaka.cc/virga.Setup], beside [incusos.Module] and [cluster.Module], whose
// parts it reads. Give the topology a section for linstor, which [Settings]
// describes. Read [Module] and [Settings] first.
//
// A module of your own then meets three things of this package: the part of the
// model, the checks, and what it uses to bring and upgrade the controller.
//
// # The part of the model
//
// The model is the state of one cluster as Virga read it at one moment, and
// each module owns one part of it. The part of this module is a [State], and
// [From] returns it from a model. It has the controller, the satellites, the
// resources with their replicas, the volumes, and what Incus has in its pools
// on LINSTOR. A module that reads the part names "linstor" in its Reads.
//
// When Virga can't read something, the part has the reason in a field, such as
// the Unread of [State], and the checks report it.
//
// # The checks
//
// A check is a function that judges a model. It returns nil when the model
// passes. Use the checks of this package in the plans and in the tests of your
// repository:
//
//   - [Synced], [Agrees] and [Described] are the three checks that virga status
//     runs. [Described] compares the section for linstor in the topology with
//     the cluster.
//   - [SatelliteOnline], [StagedMatchesController], [ControllerAnswers] and
//     [ControllerUpgraded] judge the satellites and the controller.
//   - [Idle] and [UseKnown] judge whether the replicas are in use.
//   - [SizesRead] and [NoDrift] judge the sizes of the DRBD devices.
//
// Every check needs the part of this module in the model, and it fails when the
// model has no list of the members. On a cluster whose Incus uses no
// controller, [Synced], [Agrees], [Described], [Idle], [UseKnown], [SizesRead]
// and [NoDrift] pass, unless the topology has a section for linstor. The other
// four checks fail there.
//
// A section for linstor in the topology means that the cluster must have
// LINSTOR on every member. Bring the controller first, and then run virga
// linstor setup, which brings LINSTOR to the members. Until then these checks
// fail, and their errors name that command:
//
//   - While Incus uses no controller, [Synced], [Agrees], [Described], [Idle],
//     [UseKnown], [SizesRead] and [NoDrift] fail.
//   - While Incus uses a controller and LINSTOR doesn't list a member as a
//     node, [Synced] and [Described] fail, and so does [SatelliteOnline] for
//     that member.
//
// # The controller
//
// The module doesn't make the controller, because the repository decides where
// the controller runs. A module of your repository makes it:
//
//   - Bring the controller in the steps of an operation of your own, on a
//     cluster that is formed. Then call [Entries], which brings LINSTOR to the
//     members.
//   - Call [StagedVersion] for the version that the controller must run, which
//     is the version of the satellites.
//   - Implement [ControllerUpgrader] to install a new version of the controller
//     in virga incusos update. Use [ControllerUpgraded] as the check that an
//     upgrade worked.
//
// Without an operation of your own, bring the controller by hand and run virga
// linstor setup. Without a [ControllerUpgrader], an update that changes the
// version of LINSTOR stops at its wait for the controller. Its report says what
// to do by hand, and virga operation resume goes on from there.
//
// # The operations
//
// An operation is a command that changes a cluster, such as virga cluster join.
// It reads the cluster, decides a plan, and only then acts. A plan has gates,
// steps, waits and postconditions. A gate is a condition that must hold before
// the first step. A step is one change. A wait is a check that must hold within
// a deadline. A postcondition is a check that says the operation worked.
//
// The module has one operation of its own, [Setup], which is the command virga
// linstor setup. It brings LINSTOR to every member of a cluster that is formed
// and whose Incus uses a controller. When an operation of your own brings the
// controller, call [Entries] in its plan function. It adds the same work to
// that plan, after your steps.
//
// A bootstrap and a join go by the key storage.linstor.controller_connection of
// Incus, which is the address of the controller:
//
//   - While the key is unset, virga cluster bootstrap forms the cluster without
//     LINSTOR, and virga cluster join adds a node without it. The plan has a
//     note that the satellites wait for virga linstor setup. Both commands
//     refuse --wipe for a drive of LINSTOR, which virga linstor setup takes.
//   - While the key is set, a node that joins becomes a satellite and gets its
//     LINSTOR storage before it joins. This is so in virga cluster join, and in
//     a bootstrap that somebody runs again to add a node. Both commands refuse
//     that join while the topology has no section for linstor.
//
// [Module] also takes part in the operations of the modules cluster and
// incusos. Virga calls the methods for that, and a module author doesn't. Their
// comments say what the module adds to each plan:
//
//   - virga cluster bootstrap: [Module.ClusterFormed].
//   - virga cluster join, and each join of a bootstrap: [Module.BeforeJoin],
//     [Module.MemberConfig], [Module.OwnDrives] and [Module.RefuseWipe].
//   - virga cluster poweroff and virga cluster poweron:
//     [Module.Infrastructure], [Module.AppsRunning], [Module.AppsStopped] and
//     [Module.InfrastructureRunning].
//   - virga incusos reboot: [Module.EvacuationMode], [Module.BeforeReboot],
//     [Module.AfterReboot] and [Module.AfterRestore].
//   - virga incusos update: [Module.BeforeStaging], [Module.BeforeFirstReboot],
//     [Module.MemberOrder], [Module.NeedsReboot] and
//     [Module.RollEvacuationMode], and the methods of the reboot for each
//     member.
//
// On a cluster whose Incus uses no controller, the methods for the power-off,
// the power-on, the reboot and the update add nothing.
package linstor

import (
	"hosaka.cc/virga/model"
	"hosaka.cc/virga/module"
	"hosaka.cc/virga/op"
	"hosaka.cc/virga/topology"
)

// moduleName is the key of the module's part in the model and of its section in the topology.
const moduleName = "linstor"

// application is the IncusOS application that brings the LINSTOR satellite.
const application = "incus-linstor"

// Module is the linstor module. It has no fields, so add Module{} to the
// Modules of your [hosaka.cc/virga.Setup].
//
// Module implements [module.Module], [module.Observer], [module.Checker],
// [module.Seeder], [module.StatusOwner] and [op.Owner]. It also implements the
// interfaces of the packages [cluster] and [incusos] through which a module
// takes part in their operations.
type Module struct{}

var (
	_ module.Module      = Module{}
	_ module.Observer    = Module{}
	_ module.Checker     = Module{}
	_ module.Seeder      = Module{}
	_ module.StatusOwner = Module{}
	_ op.Owner           = Module{}
)

// Name returns "linstor". This is the key of the module's part in the model,
// the word after virga in the module's commands, and the key of the module's
// section in a topology.
func (Module) Name() string {
	return moduleName
}

// Reads returns "incusos" and "cluster", the modules whose parts this module
// reads. Virga observes them before this module, and it refuses to start when
// one of them isn't loaded.
func (Module) Reads() []string {
	return []string{"incusos", "cluster"}
}

// DecodePart reads the module's part from data, which is the JSON that a saved
// model has under "linstor". It returns the part as a *[State]. It returns an
// error when data has a field that [State] doesn't have.
func (Module) DecodePart(data []byte) (any, error) {
	var s State

	err := model.UnmarshalStrict(data, &s)
	if err != nil {
		return nil, err
	}

	return &s, nil
}

// Checks returns the three checks that virga status runs and that are commands
// of their own: linstor.synced, which is [Synced], linstor.agrees, which is
// [Agrees], and linstor.described, which is [Described].
func (Module) Checks() []model.NamedCheck {
	return []model.NamedCheck{
		{
			Name:    "linstor.synced",
			Check:   Synced,
			Summary: "Check that every LINSTOR satellite is online and every replica is in sync",
			Covers: `A satellite is the LINSTOR service on a node. The check passes when every satellite is
online, every disk and every connection that the satellites report is in sync, and no
replica is being deleted.

A satellite of another version than LINSTOR's controller reports nothing about its
replicas. If it is on a member, the check accepts it, so the state of those replicas isn't
known.

On a cluster without LINSTOR the check passes, unless the topology has a section for
linstor. With the section it fails while Incus uses no controller, and while LINSTOR
doesn't list every member as a node. Bring the controller, then run virga linstor setup,
which brings LINSTOR to every member.`,
		},
		{
			Name:    "linstor.agrees",
			Check:   Agrees,
			Summary: "Check that Incus and LINSTOR list the same volumes and snapshots",
			Covers: `The check passes when every volume and snapshot that Incus has on LINSTOR exists in
LINSTOR, and the other way around. It ignores a resource that Incus didn't create.

It only compares the two lists. virga linstor synced checks the replicas.

On a cluster without LINSTOR the check passes, unless the topology has a section for
linstor. With the section it fails while Incus uses no controller. Bring the controller,
then run virga linstor setup, which brings LINSTOR to every member.`,
		},
		{
			Name:    "linstor.described",
			Check:   Described,
			Summary: "Check that the linstor section of the topology describes LINSTOR on the cluster",
			Covers: `The check compares the section for linstor in the topology with the cluster. It passes
when Incus has the pool of the section on LINSTOR, with the place count of the section.
Each member must also have the storage that the section gives it. That is a storage pool
in LINSTOR, on an IncusOS pool with the right drives and type. A member that the section
lists as diskless must have no storage pool in LINSTOR.

It passes over what Virga can't read. When the topology has no section for linstor, it has
nothing to compare and passes. With the section it fails while Incus uses no controller,
and while LINSTOR doesn't list every member as a node. Bring the controller, then run
virga linstor setup, which brings LINSTOR to every member.`,
		},
	}
}

// Operations returns the one operation of the module, [Setup]. It is the
// command virga linstor setup.
func (Module) Operations() []op.Definition {
	return []op.Definition{Setup}
}

// Seeds returns the IncusOS application incus-linstor, which brings the
// satellite, when the topology t has a section for linstor. Every node gets it,
// also a node that the section lists as diskless. Without the section, Seeds
// returns the zero [module.Seeds].
func (Module) Seeds(t *topology.Topology, _ string) module.Seeds {
	_, found := t.Modules[moduleName]
	if !found {
		return module.Seeds{}
	}

	return module.Seeds{Applications: []string{application}}
}
