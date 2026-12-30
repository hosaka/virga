# LINSTOR After the Cluster Is Formed Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Bootstrap forms the whole cluster without LINSTOR, and `virga linstor setup` brings LINSTOR to its members afterwards, on a real cluster and on a virtual one.

**Architecture:** `linstor` exports its entries, `linstor.Entries`, and an operation of its own, `linstor.Setup`, which is a gate on the controller and those entries. A repository's module puts `linstor.Entries` between its own applies in an operation that builds the layer `platform`, as `examples/cluster-ovn` does with `ovn.ServiceEntries`. linstor's part in a bootstrap and a join goes by `storage.linstor.controller_connection` in the model that the plan is made from. A module's `Observe` with `DecodePart`, and its `Checks`, become optional interfaces.

**Tech Stack:** Go, the Incus client `github.com/lxc/incus/v7`, OpenTofu with the provider `lxc/incus` in the examples, `just` for checks and tests.

**Spec:** `docs/superpowers/specs/2026-12-29-phase-12-a-running-cluster-design.md`, section "Phase 12b: LINSTOR comes after the cluster is formed". Every gate name, step name and refusal text that the section quotes is used as it is written there.

## Global Constraints

- `AGENTS.md` and `CONTRIBUTING.md` hold for every task. One commit for each package where it can be, `<package>: Change XYZ`, `docs:`, `tests:`, `examples:`. Every commit passes `just check && just test` by itself.
- Code comments are one line. A doc comment of an exported name in a package that module authors import is documentation: as long as its reader needs, wrapped at 80 columns with a tab counted as 8, in plain simple English. No comment tells history.
- Documents under `docs/` and the examples' READMEs are plain simple English with no semicolons.
- Test first for every change of behaviour: the failing case, then the code.
- No implementer runs a system test, an example's scenario, an `incus` command or anything with `--cluster`. `just check`, `just test` and `go test` are theirs. The runs on a virtual cluster are in Task 9 and are the controller's.
- Nothing under `test/models/` changes before Task 9.
- No new dependency. Contributions stay compatible with Apache 2.0.
- The names `module.Observer`, `module.Checker`, `linstor.SetupArgs`, `cluster.DefinePool` and `cluster.WipeRefuser` are this plan's. A task may pick a better one and then says so in its report, so that the later tasks' briefs follow.

## Review Focus

1. **A bootstrap that an earlier Virga began in the old order, resumed by this one.** Its recorded model has the key unset and the live cluster has it set. A person expects a refusal that says what to do, and no join of a node that is no satellite. Task 6 pins the gate `LINSTOR has no controller yet, for <node>`.
2. **`virga linstor setup` on a cluster that has LINSTOR already.** A person expects that nothing is sent and nothing is erased. Task 4 pins it on `test/models/linstor.json`: every step is done.
3. **The controller's lists unread while the key is set.** `Synced` must say that the lists weren't read, and must not say `LINSTOR doesn't list node-1. Run virga linstor setup` for every member. Task 3 pins it.
4. **A member that is `Offline`, or one that the topology lacks, at the setup.** A person expects a refusal before any member is changed. Task 4 pins both gates.
5. **A controller of another version than the satellites'.** `virga linstor setup` refuses with both versions, and in a plan that brings its controller the wait ends at once and doesn't run for 5 minutes. Task 4 pins both.

---

### Task 1: A module without a part and without checks

**Files:**
- Modify: `module/module.go`, `module/observe.go`, `model/json.go`, `internal/engine/operate.go`, `cli/cli.go`, `cli/status.go`, `cli/operation.go`, and each further caller of `Observe`, `DecodePart` or `Checks` on a `module.Module` that the compiler names
- Test: the `_test.go` beside each

**Interfaces:**
- Produces:

```go
// package module
type Module interface {
	Name() string
	Reads() []string
}

type Observer interface {
	Observe(ctx context.Context, t *Target, c *model.Cluster, kept json.RawMessage) (part any, err error)
	DecodePart(data []byte) (any, error)
}

type Checker interface {
	Checks() []model.NamedCheck
}

// ChecksOf returns the checks of m, and nil when m isn't a Checker.
func ChecksOf(m Module) []model.NamedCheck
```

- `module.Codec(modules)` has an entry for every module, and the entry of a module without `Observer` is nil. `model.Decode` passes over a part whose entry in the codec is nil, and still refuses a part whose name the codec lacks.

- [ ] **Step 1: Write the failing tests.** `plain` is a test module with `Name` and `Reads` alone.
  - `module`: `TestObserveLeavesOutAModuleWithoutAPart`. After `module.Observe` with `plain` loaded, `c.HasPart("plain")` is false and the JSON of the model has no key `"plain"`.
  - `model`: `TestDecodePassesOverAPartWithoutADecoder`. A saved model with `"plain": {}` decodes with `Codec{"plain": nil}`, and `HasPart("plain")` is false. With a codec that lacks the name, `Decode` fails as today.
  - `engine`: `TestResumeWithAModuleThatObservesNothing`. A record whose model has `"plain": {}` resumes, and so does one whose model has no such key. A record that lacks the part of a module with `Observer` is refused with today's text.
  - `cli`: a module without `Checker` adds no row to `virga status`. When it also has no operation and no local command, it gets no command group.
- [ ] **Step 2: Run them.** `go test ./module ./model ./internal/engine ./cli`. Expected: the new tests fail, or don't compile because `plain` isn't a `module.Module`.
- [ ] **Step 3: Implement.** Add the two interfaces and `ChecksOf`, make every caller ask for the ability, and take the three methods out of `Module` last. The order of the commits is the implementer's, under the rule that each one passes by itself.
- [ ] **Step 4: Doc comments.** `Observer` and `Checker` get the text that `Module` has for these methods today. The comment of each optional interface of the package, `Observer`, `Checker`, `Diagnoser`, `StatusColumns`, `ExecDescriber` and `Seeder`, shows its assertion line, `var _ module.Observer = Module{}` for one, and says why: a method with a wrong signature compiles without it, and the module then counts as one without the ability. The comment of `Module` names the optional interfaces.
- [ ] **Step 5: Check.** `just check && just test`. Expected: exit 0. Every module of Virga and both examples still compile unchanged.
- [ ] **Step 6: Commit,** one commit for each package.

### Task 2: What the setup needs from `cluster`, and two leftovers

**Files:**
- Modify: `cluster/bootstrap.go` (beside `CreatePool`), `cluster/join.go` (`addWipe`, beside `DriveOwner`), `cluster/module.go` (the list of hooks in the package comment), `cluster/settings.go`, `cluster/state.go`
- Test: `cluster/bootstrap_test.go`, `cluster/join_test.go`, `cluster/settings_test.go`

**Interfaces:**
- Produces:

```go
// package cluster

// DefinePool defines the pool of post on member: POST /1.0/storage-pools with
// the target member, the name and the driver of post, and its config, which
// has the keys of the member alone, such as source.
func DefinePool(ctx context.Context, t *module.Target, c *model.Cluster, member string, post api.StoragePoolsPost) error

// WipeRefuser is a module that refuses a value of --wipe in a join or a
// bootstrap, for a drive that another command erases.
type WipeRefuser interface {
	// RefuseWipe returns an error when the operation must not take
	// --wipe <node>:<drive>, and nil for every other drive.
	RefuseWipe(c *model.Cluster, node, drive string) error
}
```

- `CreatePool` is unchanged. With the pool `Pending` it creates it for the cluster, and with it `Errored` it sends no config.

- [ ] **Step 1: Write the failing tests.**
  - `TestDefinePool`: the request has `?target=node-2`, the name, the driver and the config `{"source": "remote"}`. It reaches the cluster at the member's own address. An answer with an error comes back through `answered`, as `CreatePool`'s does.
  - `TestWipeRefusedByAModule`: with a `WipeRefuser` loaded that refuses `node-1:linstor`, the first gate of a join and of a bootstrap fails with the module's error, for that value alone. `--wipe node-1:data` passes as before.
  - `TestSettingsOf`: the case `pools:\n  -\n`, which passes today, is refused with the error of a pool without a name.
- [ ] **Step 2: Run them.** `go test ./cluster`. Expected: FAIL.
- [ ] **Step 3: Implement.** `addWipe` asks each `WipeRefuser` of the plan before it judges whether a pool has the drive.
- [ ] **Step 4: The doc comment of `Pool.Status`.** It names the statuses that a pool has on a member and no longer `Errored`. Read `LocalStatus` in `internal/server/storage/backend.go` of Incus v7.8.0 in the module cache for the values.
- [ ] **Step 5: Check and commit.** `just check && just test`, exit 0. `cluster: Add DefinePool and WipeRefuser, and refuse an empty pool entry`.

### Task 3: linstor's checks between bootstrap and the setup

**Files:**
- Modify: `linstor/settings.go`, `linstor/checks.go`, `linstor/module.go` (the package comment and the `Covers` texts)
- Test: `linstor/settings_test.go`, `linstor/checks_test.go`

**Interfaces:**
- Produces: `Settings.CreatedBy string` with the tags `json:"created_by,omitempty" yaml:"created_by,omitempty"`, and the constant `CreatedByCode = cluster.CreatedByCode`.

- [ ] **Step 1: Write the failing tests.**
  - `TestCreatedByInTheSection`: `created_by: code` is read. Another value is refused by the section's check with `the linstor section has created_by "tofu", and the only value is code`.
  - `TestChecksNameTheSetupWhileTheKeyIsUnset`: on a model with the section and the key unset, `Synced`, `Idle`, `UseKnown`, `Agrees`, `SizesRead` and `NoDrift` each fail with `storage.linstor.controller_connection is unset, so LINSTOR isn't set up on this cluster. Bring the controller and run virga linstor setup`. On a topology without the section each passes, as today.
  - `TestSyncedNamesAMemberThatLINSTORDoesNotList`, on a model with the section and the key set:
    - LINSTOR lists no node: `Synced` fails and its text has `LINSTOR doesn't list node-1. Run virga linstor setup` for each member.
    - LINSTOR lists every member, one of them diskless with no storage pool: `Synced` passes.
    - The controller's lists weren't read: `Synced` fails with today's text for unread lists, and the words `doesn't list` aren't in it.
    - A topology without the section and a member that LINSTOR doesn't list: as today.
  - `TestSatelliteOnlineNamesTheSetup`: for a member that LINSTOR doesn't list, on a topology with the section, `SatelliteOnline("node-2")` fails with `LINSTOR doesn't list node-2. Run virga linstor setup`.
- [ ] **Step 2: Run them.** `go test ./linstor -run 'TestCreatedBy|TestChecksName|TestSyncedNames|TestSatelliteOnlineNames'`. Expected: FAIL.
- [ ] **Step 3: Implement.** The rule reads LINSTOR's list of nodes and never its storage pools.
- [ ] **Step 4: The texts.** The package comment of `linstor`, the doc comments of the six checks and the `Covers` of `linstor.synced` and `linstor.agrees` say what the checks do on a cluster that isn't set up, and name `virga linstor setup`.
- [ ] **Step 5: Check and commit.** `just check && just test`, exit 0. `linstor: Name the setup in the checks of a cluster without LINSTOR`.

### Task 4: The setup

**Files:**
- Create: `linstor/setup.go`, `linstor/setup_test.go`
- Modify: `linstor/steps.go` (the pool's two steps), `linstor/module.go` (`Operations`), `linstor/bootstrap.go` only where a helper moves

**Interfaces:**
- Consumes: `cluster.DefinePool`, `cluster.CreatePool`, `Settings.CreatedBy`, and the steps, waits and checks that bootstrap and a join use today: `storageEntries`, `enableStep`, `pinStep`, `satelliteEntries`, `controllerWait`, `noOldStoragePool`, `placesOnStoragePool`, `everySatelliteOnline`.
- Produces:

```go
// package linstor
type SetupArgs struct {
	Wipe []string `flag:"wipe" help:"Erase this drive before its pool is created, given as <node>:<drive>. Can be given more than once"`
}

// Entries adds what brings LINSTOR to every member of c to p.
func Entries(p *plan.Plan, c *model.Cluster, a SetupArgs)

// Setup is the operation behind virga linstor setup.
var Setup = op.New(setupSpec)

func (Module) Operations() []op.Definition
```

- The plan of `Entries`, in this order, with the names of the spec:
  - Gates: `the linstor section`, `every member is online`, `every member runs incus-linstor`, `one satellite version`, the drive rule for each drive of the section on each member that isn't diskless, `LINSTOR lists no old storage pool on <member>` for each member, `the pool <pool> can place on <member>` for each member that isn't diskless.
  - The wait `the controller answers`.
  - For each member by name, in a section of the plan with the member's name: the storage steps, `enable <member>'s satellite`, `pin <member>'s incus-linstor`, `register <member> in LINSTOR`, the wait `<member>'s satellite is online`, `create LINSTOR's storage pool on <member>`. A diskless member has no storage steps and no storage pool.
  - Unless `created_by: code`: `define the Incus pool <pool> on <member>` for each member, then `create the Incus pool <pool>`.
  - Postconditions: `every member's satellite is online`, and unless `created_by: code`, `the pool <pool> is created on every member`.
- `Setup`'s plan is the gate `the controller answers`, for `ControllerAnswers`, before `Entries`.

- [ ] **Step 1: Write the failing tests** in `linstor/setup_test.go`. `withoutLINSTOR(c)` is a test helper that takes a recorded model to the state after a bootstrap of the new order: the key unset, no controller, no satellite listed, no storage pool, no Incus pool on LINSTOR, and no IncusOS pool `linstor` on a node.
  - `TestSetupPlan`: on `withoutLINSTOR` of `linstor.json` with the key set and a controller that answers, the names of the gates, steps, waits and postconditions are the list above, for three members.
  - `TestSetupOnAClusterWithLINSTOR`: on `linstor.json` as recorded, every gate holds and every step is done.
  - `TestSetupLeavesThePoolToTheCode`: with `created_by: code` the plan has no step whose name has `the Incus pool`, and its postconditions are `every member's satellite is online` alone.
  - `TestSetupOfADisklessMember`: no storage step, no storage pool step and no gate `can place on` for it. It has the satellite's steps and a step `define the Incus pool`.
  - `TestSetupGates`: each refuses its case. A topology without the section. A member that the topology lacks, with `node-9 is a member of the cluster and no node of the topology, so the linstor section doesn't say what storage it has. Add node-9 to the topology, or remove the member`. A member that is `Offline`. A member without the application. Two satellite versions.
  - `TestSetupRefusesWithoutAController`: the gate `the controller answers` of `Setup` refuses while the key is unset with `storage.linstor.controller_connection is unset. Set it to the address of a controller of version 1.35.3, incus config set <remote>: storage.linstor.controller_connection=http://<address>:3370, and run virga linstor setup again`. A controller of another version than the staged one refuses with both versions.
  - `TestEntriesWaitForAControllerThatComes`: the plan of `Entries` alone, on a model with the key unset, has no gate `the controller answers`, its gates hold, and its first entry is the wait of that name. A controller of another version ends that wait at once.
  - `TestSetupWipe`: `--wipe node-1:linstor` erases the drive before `create pool linstor on node-1`. A value for a drive that the section lacks, for a diskless member, and for a node that is no member is refused by the first gate.
  - `TestDefineTheIncusPool`: the step sends `source` with the pool's name through `cluster.DefinePool`. It is done for a member whose entry of the pool is `Pending`, `Created` or `Errored`, and not done for `Unknown` and for no entry.
  - `TestCreateTheIncusPoolForTheCluster`: the step sends `linstor.resource_group.storage_pool` and `linstor.resource_group.place_count`, and it is done once `cluster.From(c).PoolStatuses[pool]` is `Created`.
- [ ] **Step 2: Run them.** `go test ./linstor -run 'TestSetup|TestEntries|TestDefineTheIncusPool|TestCreateTheIncusPoolForTheCluster'`. Expected: FAIL to compile.
- [ ] **Step 3: Implement `Entries`, `Setup` and `Operations`.** The help of `virga linstor setup` says what the command does, that it changes every member, that a second run sends nothing that is there, what `--wipe` takes, and the four steps of a real cluster in their order. `incusPoolStep` stays for bootstrap until Task 6.
- [ ] **Step 4: Check and commit.** `just check && just test`, exit 0. `linstor: Add the setup that brings LINSTOR to the members of a cluster`.

### Task 5: The examples' modules

**Files:**
- Modify: `examples/cluster-linstor/virga/controller/module.go`, `install.go`, `module_test.go`, `examples/cluster-linstor/virga/main.go`, `examples/cluster-linstor/main.tf`, `examples/cluster-linstor/README.md`
- Modify: `examples/cluster-ovn/virga/centrals/module.go`, `module_test.go`

**Interfaces:**
- Consumes: `linstor.Entries`, `linstor.SetupArgs`, `cluster.Exec`, `module.Observer` and `module.Checker` as optional.
- Produces, in `examples/cluster-linstor/virga/controller`: `SetupArgs struct{}`, `var Setup = op.New(...)` with the name `setup`, and `planSetup` as the spec has it. `main.go` declares `platform` as `layer.New("platform", cluster.Clustered, controller.Setup.With(controller.SetupArgs{}))`.

Between this task and Task 6 the example's scenarios can't pass, since bootstrap still waits for a controller that no hook brings. Its unit tests pass. Nobody runs the scenarios before Task 6 is done.

- [ ] **Step 1: Write the failing tests** in `examples/cluster-linstor/virga/controller/module_test.go`.
  - `TestSetupEntries` in the place of `TestControllerEntries`: the plan's entries are, in order, tofu's for the target `incus_instance.linstor_controller`, `install linstor-controller <version>`, tofu's for `incus_server.linstor`, linstor's entries, and tofu's for the whole root.
  - `TestPlacementMustNameTheFounder` goes, with the step it tests.
  - The tests of the install and of the upgrade keep their assertions and set the exec through the seam that the new code has.
- [ ] **Step 2: Run them.** `cd examples/cluster-linstor/virga && go test ./...`. Expected: FAIL.
- [ ] **Step 3: The LINSTOR example's module.** It has `Name`, `Reads`, `Operations`, `StagedCopy` and `UpgradeController`, and no `Observe`, `DecodePart`, `Checks` and `Controller`. `cluster.Exec` runs `install.sh`, and `inInstance` is gone. The step `the controller's placement names the founder` is gone with `placedOn`. The file has an assertion line for each interface that the module implements, `op.Provider` or what the package calls a module with operations among them.
- [ ] **Step 4: `main.tf`.** The device `eth0` of the profile `infrastructure` takes `network = incus_network.uplink.name` in the place of `nictype` and `parent`. Run `tofu fmt` and `tofu validate` as `just check` does.
- [ ] **Step 5: The README.** A section "On a real cluster", in the form of that section in `examples/cluster-ovn/README.md`, with six steps: `virga cluster bootstrap`, the apply of `incus_instance.linstor_controller`, `install.sh` by hand in the instance, the apply of `incus_server.linstor`, `virga linstor setup`, the whole apply. It says to run `virga linstor setup --dry-run` before the install and to read the satellites' version from its refusal. Change the rest only where the new order makes it false, the sentence that the controller comes in the middle of `virga cluster bootstrap` for one.
- [ ] **Step 6: The OVN example's module.** Take out `Observe`, `DecodePart` and `Checks`, and add the assertion line for each interface that it implements.
- [ ] **Step 7: Check and commit.** `just check && just test`, exit 0. Two commits: `examples: Bring LINSTOR's controller in an operation of the repository`, `examples: Leave out the methods that do nothing in the centrals module`.

### Task 6: linstor's part in a bootstrap and a join

**Files:**
- Modify: `linstor/bootstrap.go`, `linstor/join.go`, `linstor/steps.go`, `linstor/module.go`
- Test: `linstor/bootstrap_test.go`, `linstor/join_test.go`

**Interfaces:**
- Consumes: `cluster.WipeRefuser`.
- Removes: `linstor.ControllerHost`, `Module.TakesPartThrough`, `incusPoolStep`, bootstrap's postcondition `every member's satellite is online`.

"The key" below is `storage.linstor.controller_connection` in the model that the plan is made from.

- [ ] **Step 1: Rewrite the tests to the new order.**
  - `TestBootstrapPlan`: with the section and the key unset, linstor adds the gate `the linstor section` and, for each node that joins, `the linstor section, for <node>` and `LINSTOR has no controller yet, for <node>`. It adds no step, no wait and no postcondition. The plan has one note that the satellites wait for `virga linstor setup`.
  - `TestJoinWithoutAController`: the plan of `virga cluster join node-3` with the key unset has the two gates, no step of linstor's, and the note for `node-3`.
  - `TestJoinPlan` and the tests of a join's gates keep their assertions for a model with the key set.
  - `TestABootstrapRunAgainOnAClusterWithLINSTOR`: with the key set and a node of the topology that is no member, the bootstrap's join of that node has what `virga cluster join` has for it.
  - `TestAPlanFromBeforeTheKeyWasSet`: the gate `LINSTOR has no controller yet, for node-3` holds on a live model with the key unset. With the key set it refuses with `the plan joins node-3 without LINSTOR's steps, since storage.linstor.controller_connection was unset when it was made, and the key is set now. Abandon the operation and run it again. The new plan makes node-3 a satellite first`.
  - `TestWipeOfALINSTORDriveWithoutAController`: with the key unset, `--wipe node-1:linstor` is refused in a bootstrap and in a join with `node-1:linstor is a drive of the linstor section, and virga linstor setup creates its pool. Give --wipe node-1:linstor to that command`. With the key set a join takes the value and erases the drive, as today.
  - `TestJoinWhileTheCodeHasNotCreatedThePool`: `created_by: code`, the key set, no Incus pool on LINSTOR. The join has the node's storage, satellite, registration and storage pool, and `MemberConfig` answers the source with the pool's name.
  - `TestMemberConfig` holds with the key unset too.
  - The tests of the hook and of `TakesPartThrough` go. Those of the single steps, `TestEnableTheSatellite` and its neighbours, stay.
- [ ] **Step 2: Run them.** `go test ./linstor`. Expected: FAIL.
- [ ] **Step 3: Implement.** `ClusterFormed` adds the section's gate alone while the key is unset. `BeforeJoin` goes by the key. `OwnDrives` returns no drive while the key is unset, and `RefuseWipe` refuses a drive of the section on a node that isn't diskless then. The doc comment of `OwnDrives` says what it returns while the key is unset and why, and the doc comment of `cluster.DriveOwner` says that a module can also refuse a value of `--wipe` through `cluster.WipeRefuser`. The texts of the wait `the controller answers` and of `register <node> in LINSTOR` that tell a person to set the key keep their words on a resume where a resume is the way on.
- [ ] **Step 4: The help and the package comments.** The package comment of `linstor` and the texts that `virga cluster bootstrap --help` and `virga cluster join --help` get from the module say what happens with the key unset and set. Nothing says any more that bootstrap brings LINSTOR.
- [ ] **Step 5: Check and commit.** `just check && just test`, exit 0. `linstor: Leave LINSTOR to the setup while a cluster has no controller`.
- [ ] **Step 6, the controller's:** with free memory checked, `VIRGA_RECORD=/var/tmp/virga-12b/models-recorded just test example cluster-linstor` in one environment. Expected: the three scenarios pass on members that joined without LINSTOR, and `linstor.json` is recorded outside the tree. The committed `linstor.json` is on 10.171.2.0/24, and an environment takes the lowest free subnet. So the run needs 10.171.0.0/24 and 10.171.1.0/24 held: `sys-kept` holds the first, and the spike's environment `spike12b`, stopped, holds the second until both examples ran. Note the commit that the run was on. A failure here goes back to the task that owns the code.

### Task 7: The unit tests hold on any recording

**Files:**
- Modify: the `_test.go` files of `incusos`, `linstor` and `ovn` that hold these tests: `TestRebooted`, `TestReadmissionIsNoRestore`, `TestResumeOfTheRoll`, `TestTheWayToTheNextUpdate`, `TestStageWithTheTargetUnknown`, `TestCheckStepDone` in `incusos`. `TestSizesReadOfAReplicaWithoutItsPeers`, `TestASizeBehindALostLinkGoesOn`, `TestAnOldSizeWithoutLinks`, `TestReattachable`, `TestRestoreWithoutTheResync`, `TestRestoreNeedsMoreThanHalfOfTheDisks` in `linstor`. `TestPowerOffWithBoth` in `ovn`.

Each of these 13 tests reads a recorded model and rests on something that the recording run happened to leave: a volume's name, a release, which member leads, a counter. `/var/tmp/virga-12a/models-recorded` has a second full recording of every model, made by another run.

- [ ] **Step 1: See them fail.** Copy the models of `/var/tmp/virga-12a/models-recorded` over `test/models/` in the working tree, run `go test ./incusos ./linstor ./ovn`, and note for each failing test what it rests on. Then `git checkout test/models`. Expected: these 13 fail, and a test that fails beside them joins the list.
- [ ] **Step 2: Change each test** so that it sets up the state that it needs on the model, or finds it there by its kind and not by a value of one run. No assertion gets weaker: a test that asserted a text still asserts it, with the names taken from the model.
- [ ] **Step 3: Check on both recordings.** `go test ./incusos ./linstor ./ovn` passes with the committed models and with the copied ones. `git status` shows no change under `test/models/` at the end.
- [ ] **Step 4: Commit,** one commit for each package, `incusos: Set up in each test the state that it reads from a recorded model` for one.

### Task 8: The documents

**Files:**
- Modify: `docs/superpowers/specs/2026-12-29-module-linstor-design.md`, `2026-12-29-layers-design.md`, `2026-12-29-module-interface-design.md`, `2026-12-29-module-ovn-design.md` where it describes the example's module, `2026-12-29-phase-12-a-running-cluster-design.md`, `docs/UPSTREAM.md`, `docs/ROADMAP.md`, `docs/TESTING.md` only where a sentence is false after this stage

Write with the `/simple-english` skill. Every sentence about behaviour is true of the code at HEAD.

- [ ] **Step 1: The linstor design.** The section's key `created_by`, with the rule on `source` and that nothing notices a member without it. The checks' text and the rule in `Synced`. "Its part in bootstrap and join" as built: the setup with its gates, steps and postconditions, the real cluster's four steps, bootstrap's one gate, a join by the key, the gate for a plan from before the key was set, and `--wipe`. The hook's part goes. Every statement that the stage made false goes with it, "The gate can't see a controller that comes later" and "The Incus pool is made while the founder is the only member" among them.
- [ ] **Step 2: The other designs.** Layers: what `clustered` holds and whose code its key has. The module interface: the optional interfaces, the assertion line, and what a saved model and a resume do with a module without a part. The phase's design: the section of 12b says that the stage is built and points to the designs that have it, as 12a's does.
- [ ] **Step 3: `docs/UPSTREAM.md`.** A row for each: a pool defined on each member and then created, tried on IncusOS 202612240411 with Incus 7.8. A member without a `source` in its definition has none afterwards, and the member that took the create request has it, tried. The key set on a formed cluster, tried. An instance on a `physical` network whose parent is a bridge, which every member's host reaches, tried. A member's key for a pool that the cluster lacks is never used, `clusterInitMember` in `cmd/incusd/api_cluster.go`, read. `incus config unset storage.linstor.controller_connection` fails at the other members with `Failed to connect to Linstor`, tried. The count in the introduction is right afterwards.
- [ ] **Step 4: `docs/ROADMAP.md`.** The stage is done. Under Further work, the example whose code creates the Incus pool on LINSTOR stands beside the one of 12a, and both wait for the provider release with the member in the import ID. The row under "What was tested" comes in Task 9.
- [ ] **Step 5: Check and commit.** `just check`, exit 0. `docs: Describe LINSTOR's setup after the cluster is formed as built`.

### Task 9: The models recorded again, and the proof

The controller runs this task itself. One environment, `TMPDIR=/var/tmp`, free memory checked before each run, a guard beside each run, and no Go edit while a run goes.

- [ ] **Step 1: `cluster-ovn`, recording,** into `/var/tmp/virga-12b/models-recorded`, while `sys-kept` and `spike12b` still hold the first two subnets. Expected: its scenarios pass, and `ovn.json` is on 10.171.2.0/24 and has no part `centrals`.
- [ ] **Step 2: `linstor.json`.** `git diff --stat <the commit of Task 6's run>..HEAD -- '*.go' ':!*_test.go'` shows whether a Go file outside the tests changed after that run. If none did, Task 6's recording is the one. If one did, run `cluster-linstor` again as in Task 6. Expected: `linstor.json` is on 10.171.2.0/24 and has no part `controller`.
- [ ] **Step 3: The whole suite, recording.** Delete `spike12b` first, so that no environment but the tests' own is on the host. Then `VIRGA_RECORD=/var/tmp/virga-12b/models-recorded VIRGA_SYSTEM_ENVS=1 just test system`. Expected: every area passes, and the models of the system tests are recorded again as a whole, on 10.171.0.0/24. Copy all the recorded models into `test/models/`.
- [ ] **Step 4: The unit tests on the new models.** `just check && just test`. Expected: exit 0. A test that fails goes back to Task 7's rule: it sets up what it needs.
- [ ] **Step 5: Commit the models,** `tests: Record the models again as a whole`.
- [ ] **Step 6: The documents' last lines.** The row under "What was tested" in `docs/ROADMAP.md`, and the minutes in `docs/TESTING.md` of an area or an example whose time changed by more than a minute. `docs: Give what the stage proved`.
