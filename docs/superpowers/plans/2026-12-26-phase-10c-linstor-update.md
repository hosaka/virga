# LINSTOR Through an Update Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `virga incusos update` and `virga incusos reboot` take a cluster on LINSTOR through a change of satellite version, with every app running again at the end and no volume behind.

**Architecture:** linstor implements the hooks of the update and the reboot in two new files. The satellites are staged on every member after the operating system, the controller is upgraded once, then the members reboot one by one. `incusos` gets four things for it: a hook before anything is staged, a hook that has a member rebooted although it runs the target, a hook that decides how a member evacuates, and a way to bring a member back `Online` with nothing started on it. How a new controller version is installed stays with the repository's own module, as in a bootstrap.

**Tech Stack:** Go 1.26.12, Incus 7.8.0's client, golinstor v0.66.0.

**Spec:** `docs/SPEC.md` section 14, "Phase 10c: LINSTOR through an update", with 6.2 (update and reboot), 6.3 (its part in the reboot) and 6.4 ("Its part in the OS update").

## Global Constraints

- Code is Apache-2.0 compatible. LINSTOR's server is GPL, so it is read and never copied.
- `just check` and `just test` pass at every commit. Read `docs/TESTING.md` before writing or running a test, and `CONTRIBUTING.md` for the commit subjects: `<package>:`, `<module>:`, `tests:`, `examples:`, `docs:`. A recorded model has a `tests:` commit of its own.
- Commit trailer: `Co-Authored-By: Claude Opus 5.6 <noreply@anthropic.com>`.
- A code comment has one line and says what is, never what was. Docs use commas and full stops, no semicolons.
- `docs/SPEC.md` changes with the task that changes the behaviour, in a `docs:` commit. No separate design doc.
- Every incus command names its remote, `virga:` for test machines.
- Never `go run` or a fresh build with `--cluster`, never `--yes` with it, never `model record --cluster`. Real output stays out of the repo.
- `storage.linstor.client_key` reaches no model, record, log or error.
- Only the user makes a release. No tag is created, moved, deleted or pushed.
- The work is proven on `examples/cluster-linstor`. The user's own infrastructure repository is never read.
- The branch is `linstor-update`, from `main`.

## Review Focus

Each has a test in the task named, and none is on the happy path of section 14.

1. **Ctrl-C while a member's `incus-linstor` is unpinned.** The pin goes back on before the run ends, or the next check of IncusOS moves a running satellite off its controller's version. Task 7, `TestStageSatellitePinsAgain`.
2. **A release that ships mid-update.** One member stages a newer satellite than the others. The update stops before the controller is touched and says how to go on. Task 7, `TestStagedSatellitesDiffer`.
3. **A controller that is newer than the staged satellites,** as after an upgrade by hand. Nothing is installed over it, since LINSTOR's database doesn't go back. Task 7, `TestControllerNewerThanStaged`.
4. **A controller that runs outside the cluster,** or in no instance that is known. No member is treated as the controller's and no step starts an instance. Task 6, `TestRebootWithAControllerElsewhere`.
5. **A cluster with the linstor module listed and no LINSTOR in use.** Its update and reboot have the entries they have today. Task 7, `TestUpdateWithoutLINSTOR`.

## What was tried on a cluster

On `examples/cluster-linstor`, from release 202612192303 with LINSTOR 1.35.3 to 202612240411 with 1.36.0. The second full pass, in the order of Task 6 and 7, had every app running at the end.

| Question | Answer |
|---|---|
| Does staging one application touch the running satellite? | No. Unpin, `POST /1.0/applications/incus-linstor/:check-update` and pin took about 7 seconds. The call returns once the application is staged. It moves the node's `last_check` too. |
| Does the pin hold through a whole check? | Yes. The operating system and Incus were staged on three nodes in 37 to 46 seconds and `incus-linstor` stayed. |
| What happens once the controller is upgraded? | Every satellite reads `VERSION_MISMATCH`. Running apps keep their disks, and `virga linstor synced` passes. |
| Can an app start on a member whose satellite is on another version? | **No.** The controller gives no device path there, and Incus gives up after a minute: `Timed out waiting for device ""`. An ordinary evacuation of the first member failed that way and left the app stopped on another member. |
| Does an evacuation that moves nothing work? | Yes. Mode `stop` overrides every instance's `cluster.evacuate`, took 3 seconds, and the restore started the apps again. An app was down for about 33 seconds. |
| Does the controller stay on its member through an evacuation? | No. Virga's notes said it would stop, and Incus moved it, first of all. A bridged NIC whose `parent` is a managed network counts as movable in Incus. Every other move then failed on `:3370: i/o timeout`. |
| And with `cluster.evacuate=stop` on the controller's instance? | The other apps move while it still runs, and it stops last. |
| How does the controller's member come back? | It has to be `Online` before anything can start on it, and an ordinary restore starts the apps at once, before there is a controller. A restore with mode `skip` makes it `Online` and starts nothing. The controller then answered about 5 seconds after its start, the satellites were `ONLINE` within 8, and Incus found the pool again within 15. |
| Can a restore that failed be run again? | It succeeds, and an app that failed to start in the first one can stay stopped. So the restore runs once everything is ready. |
| What re-attaches a replica that stays behind? | LINSTOR's `deactivate` and `activate` of that replica. It was `UpToDate` 2 seconds later while the app ran on, with one up-to-date peer and the tie breaker. |
| Does a volume that grew keep its size? | Yes, through the controller's upgrade and all three reboots, when its exact size was cleared. Clearing works at `VERSION_MISMATCH` too. |
| What does a controller version the repository lacks look like? | `packages.linbit.com has no linstor-controller 1.99.0`, exit code 3 after 4 seconds, and the controller runs on. |
| Which driver list does a founder give after a bootstrap? | One without `linstor`, so the model has the pool as `remote: false`. |
| `place_count` 4 on three nodes? | The pool is created, and the first volume fails with a long placement error. |
| What does a join go by? | LINSTOR's resource group. Unsetting Incus's `linstor.resource_group.storage_pool` leaves the group as it was, so the key can't be trusted. |

## Decisions this plan makes

1. **The satellites are staged after the last member's whole check,** and not before each member's check as section 6.4 has it. A satellite staged early would be started by any reboot before the controller is upgraded. `--stage-only` therefore stages no satellite, and a note says so. Members that stage on their own don't matter any more.
2. **While another member's satellite isn't `ONLINE`, an evacuation stops every instance in place.** The alternative is an app that can't start where it was moved. It costs each app on such a member one stop, for as long as the member's reboot takes. Every member that evacuates while another's satellite is on the old version is such a member. With diskless members, which come last, that includes the controller's.
3. **The controller's member is evacuated last of those with storage,** and its instance has to stay on it. An instance that Incus would move takes the whole member with it into mode `stop`, with a note that names `cluster.evacuate=stop`. The example sets it. It rests on Incus stopping the instances that stay only once it has moved the others, `evacuateInstances` in `cmd/incusd/api_cluster_evacuation.go`, there since 7.8.0. 7.7.0 takes both in one boot order.
4. **No downgrade is offered.** LINSTOR's database migrates forward and goes back only from a copy. The join's refusal offers a controller upgrade when the satellite is the newer one, and only the staging of the controller's version otherwise.
5. **A node that joins can't run an older satellite.** The first start of a service that was never on takes the staged version. Only a node whose satellite ran before can, it reads `VERSION_MISMATCH`, and a reboot fixes it. The gate stays as it is.
6. **The join refuses another storage pool,** and names the fixed name as the reason. The gate reads LINSTOR's resource group. That locks out a cluster that wasn't set up by Virga and has names of its own for the two pools, so the other option of section 14, the names as settings of the linstor section, becomes an item of phase 10d.
7. **`place_count` above the number of nodes with storage is refused by the gate `the linstor section`,** after the default of 2. A topology of one node has to say `place_count: 1`.
8. **The remedy picks a replica only when its peers are a majority without it:** those that stay connected to each other, an up-to-date one among them, are more than half of the resource's replicas, the tie breaker counted. With `place_count` 2 the spec's two up-to-date peers never exist, so the remedy would never run. A pass re-attaches at most one replica of a resource, since the next can be spared only once that one is connected again. A remedy that fixed something doesn't run again in its wait.
9. **The sizes are judged before anything goes down.** The gates judge the plan's model, so a resume passes whatever containers are gone. The clearing goes by the plan's model and the newest one, right before a member's evacuation while its containers run, and is left out once that evacuation began.
10. **The scenario of the update starts on the older release** and is offered the release under test. The driver takes both from `test/pick`. For this phase's proof that is the pair above, which differs in LINSTOR.
11. **`TestUpdateFromThePreviousStable` keeps an environment of its own,** and with it the step `delete`. The key of `clustered` covers every package reachable from what builds it, `incusos` and the engine among them, and those are the changes that have this area run. A kept environment would be rebuilt nearly every time, and the runner deletes it before every run.
12. **The apps that are down don't wait for a resync.** With an evacuation in mode `stop` every wait before the restore is time the member's apps are down. So the restore comes once the satellite is back, the member has its pools and its replicas can be used, and the wait on `Synced` follows it. The restore can't go without the last of the three: a replica without a majority of its peers, or without a peer that has the data, can't be opened, and a restore that failed can lose that an app ran. It holds within seconds of the satellite, since the volume of an app that is down isn't written meanwhile. What still syncs belongs to apps on other members, and DRBD reads from the peer. While the member's apps run elsewhere, the restore waits for `Synced` as before, since nothing is down and moving them back can wait.

## Files

| File | Responsibility |
|---|---|
| `linstor/update.go` (new) | the update's hooks: the gates, the satellites, the controller, the order |
| `linstor/reboot.go` (new) | the reboot's hooks: sizes, waits, the controller's member, the evacuation's mode |
| `linstor/reattach.go` (new) | the remedy: which replicas, and their deactivate and activate |
| `linstor/checks.go`, `steps.go`, `join.go`, `bootstrap.go`, `settings.go`, `state.go`, `observe.go` | as today |
| `incusos/update.go`, `reboot.go`, `member.go` | the new hooks, the mode, the restore that starts nothing |
| `module/peers.go` | whether one member and the others reach each other |
| `cluster/devices.go`, `module.go`, `reboot.go`, `poweroff.go` | what Incus moves, starting one instance |
| `examples/cluster-linstor/`, `test/example/example_test.go` | the controller's upgrade and the scenario |
| `test/hooked/hooked.go`, `test/system/update/update_test.go` | the new hook in the system test |
| `test/pick/` | the release that is no longer passed over |

---

### Task 1: The release picker passes over nothing

A stable release after 202612192303 has shipped, so the entry of 202612182214 goes, as section 10.2 says.

**Files:** Modify `test/pick/pick.go` (`Unbooted`, `For`, `newest`), `test/pick/pick_test.go`, `release/store.go` (`StableBefore`), `release/store_test.go`, `docs/SPEC.md` 10.2 and 15.2.

**Interfaces:**
- Produces: `func (s *Store) StableBefore(ctx context.Context, version string) (string, error)`, without `skip`, which nothing else gives.

- [ ] **Step 1:** Delete `Unbooted`, `newest` and `TestForPassesOverAnUnbootedNewest`. `For` takes `s.Resolve(ctx, "")` and `s.StableBefore(ctx, r.Release)`. The cases of `release/store_test.go` that skip a release go.
- [ ] **Step 2:** `go test ./test/pick ./release` passes, and `grep -rn 'Unbooted\|202612182214' --include=*.go .` finds nothing but test data that lists upstream's releases.
- [ ] **Step 3:** Commit `tests: Take every stable release`, and `docs:` without the paragraph in 10.2, "passing over the releases above" in the two bullets after it, and the row in 15.2. Delete the memory `drop-202612182214-skip.md` and its line in `MEMORY.md`.

### Task 2: What an evacuation moves

**Files:** Modify `cluster/module.go:429` (`driversOf`) and its reads, `cluster/devices.go:18-65`, `cluster/reboot.go:36` (`evacuationNotes`), `cluster/poweroff.go` (`changeState`'s neighbours). Test `cluster/devices_test.go`, `cluster/reboot_test.go`, `cluster/module_test.go`.

**Interfaces:**
- Produces: `func (i Instance) Stays() bool`, whether an evacuation as configured stops i on its member. `func StartInstance(ctx context.Context, a *plan.Action, c *model.Cluster, i Instance) error`, which starts i in its project and waits for it within `startDeadline`, nil when it runs already. `State.NetworksUnread string`, json `networks_unread,omitempty`.

- [ ] **Step 1: Write the failing tests.**
  - `TestFixedBy` gains: a NIC with `nictype: bridged` and `parent: incusbr0`, managed, gives none. The same with an unmanaged `parent` gives `[eth0]`. `nictype: macvlan` with a managed `parent` gives `[eth0]`. With the networks unread, the bridged NIC gives none.
  - `TestDriversRightAfterABootstrap`: a server whose `storage_supported_drivers` lacks `linstor`, and a pool of that driver. Want `Driver{Name: "linstor", Remote: true}`. An instance with a custom volume on it has no `fixed_by`.
  - `TestStays`: true for `cluster.evacuate` `stop`, `stateful-stop` and `force-stop`, true for `auto` with a `fixed_by`, false for `auto` without one, false for `migrate` and `live-migrate` whatever fixes it.
  - `TestStartInstance`: one start request in the instance's project, and none for one that is `Running`.
- [ ] **Step 2:** `go test ./cluster` fails on each.
- [ ] **Step 3: Implement.** The driver `linstor` is remote whatever the server's list says. The managed networks are those of `GET /1.0/networks?recursion=1` in the project `default`, read with the pools and within their 30 seconds. When they can't be read a bridged NIC counts as movable, and `evacuationNotes` adds `the networks of the cluster weren't read, so an instance on a bridge can stop where this says that it moves: <reason>`. `evacuationNotes` uses `Stays`.
- [ ] **Step 4:** `go test ./cluster ./incusos ./linstor` passes.
- [ ] **Step 5:** Commit `cluster: Count what Incus moves off a member as it does`, `cluster: Start one instance for another module`, and `docs:` for 6.3: the observed networks, what counts as movable, and two rows in 15.2, so a change upstream is noticed: `nicBridged.CanMigrate` in `internal/server/device/nic_bridged.go` at 7.8.0, and that an evacuation stops the instances that stay only after it moved the others, `evacuateInstances` in `cmd/incusd/api_cluster_evacuation.go`, since 7.8.0. The second names what breaks without it: the moves of the controller's member fail once the controller is stopped.

### Task 3: The cluster reaches a member that is back

**Files:** Modify `module/peers.go`, `incusos/reboot.go:84` (`rebootEntries`). Test `module/peers_test.go`, `incusos/reboot_test.go`, `incusos/update_test.go` (`rolled`, `roll`).

**Interfaces:**
- Produces: `func (t *Target) AskPeer(ctx context.Context, member string) error`, nil when member reaches every other member that is `Online` and each of them reaches member. Its failures are those of `AskPeers`, so `Unreached` reads them.

- [ ] **Step 1: Write the failing tests.**
  - `TestAskPeer`: with `node-1` refusing `node-2`, `AskPeer(ctx, "node-2")` names the pair and `AskPeer(ctx, "node-3")` is nil. With `node-3` `Offline`, `AskPeer(ctx, "node-2")` is nil and `node-3` is asked nothing.
  - `TestRebootPlan` and `rolled` want the wait `node-2 and the others reach each other` right after `node-2 is ready and back in the cluster`.
  - `TestTheClusterReachesAMemberThatIsBack`: the fake answers for the member with 503 `Cluster member "node-2" is offline`, then 500 `Missing event connection with target cluster member`, then well. The wait passes on the third ask, and no hook's entry ran before it.
- [ ] **Step 2:** `go test ./module ./incusos` fails on each.
- [ ] **Step 3: Implement.** The wait has the probe `AskPeer` and the deadline `rebootDeadline`. It comes before the hooks' `AfterReboot` entries.
- [ ] **Step 4:** `go test ./module ./incusos ./cluster ./runtime` passes.
- [ ] **Step 5:** Commit `module: Ask whether one member and the others reach each other`, `incusos: Wait until the cluster reaches a member that is back`, and `docs:` for 6.2's steps 6 and 7 and 5.8.

### Task 4: What the update and the reboot offer a storage module

**Files:** Modify `incusos/update.go` (`Updater`, `TakesPart`, `planUpdate`, `target`), `incusos/reboot.go` (`rebootEntries`, `evacuateStep`, `restoreStep`, `rebooted`), `incusos/member.go:26-108`, `cluster/reboot.go:36`, `cluster/reboot.go:31` (an empty `AfterRestore`), `test/hooked/hooked.go`, `test/system/update/update_test.go` (`stage`, `hooks`). Test `incusos/reboot_test.go`, `incusos/update_test.go`, `cluster/reboot_test.go`.

**Interfaces:**
- Consumes: nothing of Tasks 2 and 3.
- Produces, all in `incusos`:
  - `Updater` gains `BeforeStaging(p *plan.Plan, c *model.Cluster, a UpdateArgs)`, called once before any member is checked, with `--stage-only` too.
  - `Rebooter` gains `AfterRestore(p *plan.Plan, c *model.Cluster, a RebootArgs)`, whose entries come right after `restore <member>`.
  - `type Evacuator interface { EvacuationMode(c *model.Cluster, member string) (mode, why string) }`. Mode `""` leaves each instance to its `cluster.evacuate`. A module that implements it takes part in both operations.
  - `func EvacuationMode(p *plan.Plan, c *model.Cluster, member string) (mode, why string)`, the first hook's answer that isn't `""`.
  - `func ReadmitStep(c *model.Cluster, member string) plan.Step`, named `readmit <member>`.
  - `func Target(c *model.Cluster) (release string, unknown bool, err error)` and `func Rebooted(planned *model.Cluster, member string) model.Check`, the present `target` and `rebooted` renamed.
  - `func EvacuationBegan(p *plan.Plan, member string) bool` and `func RestoreBegan(p *plan.Plan, member string) bool`, whether an earlier run of p's operation began that step.

- [ ] **Step 1: Write the failing tests.**
  - `TestEvacuationMode`: a hook that answers `stop`, `node-1's satellite is VERSION_MISMATCH`. The fake gets `{"action":"evacuate","mode":"stop"}`, and the run says `every instance on node-2 stops where it is: node-1's satellite is VERSION_MISMATCH`. The hook is asked with the run's newest model and not with the plan's. A hook that answers `""` leaves the body as it is today, `{"action":"evacuate"}`.
  - `TestReadmit`: the step sends `{"action":"restore","mode":"skip"}` and is done once the member is `Online` and has booted again. With it among a member's `AfterReboot` entries, `restore node-2` still sends its restore though the member is `Online`, once, and a resume whose record has it as done sends none. Without it `restore node-2` is done on an `Online` member, as today.
  - `TestUpdatePlan` and `TestUpdateStageOnly`: the entries of `BeforeStaging` come before `check a`, and those of `AfterRestore` between `restore a` and `a runs <target>`.
  - `TestEvacuationNotes`: a mode `stop` on the plan's model gives the single note `evacuating node-2 stops every instance on it: <why>` in place of those for each instance.
- [ ] **Step 2:** `go test ./incusos ./cluster` fails on each.
- [ ] **Step 3: Implement.** `memberState` and `asked` take the whole `api.ClusterMemberStatePost`. The evacuate step asks `EvacuationMode` in its `Do` with `a.Target.Earlier`, else the plan's model. `rebootEntries` leaves `Done` out of the restore when the hooks added an entry named `readmit <member>`.
- [ ] **Step 4:** `test/hooked` notes `before staging` and `after the restore of <member>`. The steps `stage` and `hooks` of the system test want the first before any member's check, and `hooks` the second after each restore.
- [ ] **Step 5:** `go test ./incusos ./cluster ./linstor ./test/...` and `go vet -tags system ./test/system/update` pass.
- [ ] **Step 6:** Commit `incusos: Let a module decide how a member evacuates`, `incusos: Bring a member back with nothing started on it`, `incusos: Give a module its turn before an update stages`, and `docs:` for 6.2: the hooks, steps 3, 8 and what follows it.

### Task 5: LINSTOR's checks, and what bootstrap and join refuse

**Files:** Modify `linstor/checks.go` (`useUnknown`, `readings`, `sizeUnread`), `join.go:60`, `settings.go:57`, `steps.go:85-135`, `bootstrap.go:36`, `state.go`, `observe.go`, `linstor/testdata/`. Test `linstor/checks_test.go`, `device_test.go`, `join_test.go`, `settings_test.go`, `bootstrap_test.go`, `observe_test.go`.

**Interfaces:**
- Produces: `func pinStep(c *model.Cluster, node string) plan.Step`, named `pin <node>'s incus-linstor`. `State.PlacesOn map[string][]string`, json `places_on`, by Incus pool the storage pools LINSTOR's resource group of it places on, empty for any.

- [ ] **Step 1: Write the failing tests.**
  - `rebootFirst` ends with `Reboot node-2 first with virga incusos reboot node-2 so it runs the controller's version`.
  - `TestAnOldSizeWithoutLinks`: every satellite is at `VERSION_MISMATCH`, no replica gives a link, and one member reads the exact size while another wasn't read. Want `SizesRead` to fail with `the size of containers/incus-volume-app wasn't read, no satellite gives its links and no container runs on node-3. Start a container on it whose disks aren't on LINSTOR`. The same with every replica's device read passes, and with one that reads larger than the exact size `NoDrift` reports the volume.
  - `TestSettingsOf` gains: `place_count: 4` on three nodes gives `place_count is 4, and 3 nodes have LINSTOR storage`. Unset with two of three nodes diskless gives `place_count is 2, and 1 node has LINSTOR storage. Set place_count: 1 for volumes without a second replica`.
  - `TestJoinGateOnTheResourceGroup`: a group that places on `[fast]` gives `the pool remote places on LINSTOR's storage pool fast, and a join gives node-3 one named linstor, the only name Virga has for it, which remote would never place on. Have it place on both first, with linstor resource-group modify remote --storage-pool fast linstor where the controller runs`. One that places on `[fast linstor]` and one without a list pass.
  - `TestJoinGateRefusesAnotherVersion`, with controller 1.36.0 and 1.35.3 staged: `The join needs node-3 to have 1.36.0 staged`, and no other way. With controller 1.35.3 and 1.36.0 staged it adds `, or the controller upgraded to 1.36.0`.
  - `TestSatelliteThatDidNotStart`: the wait `node-3's satellite is online` on `OFFLINE` ends with `The satellite may not run. GET /1.0/debug/log?unit=linstor-satellite on node-3's IncusOS API has its journal`. On any other status it adds nothing.
  - `TestPinStep`: a PUT to `/1.0/applications/incus-linstor` with every field of its config given back and `pin_current_versions: true`, and no request when it is pinned. `joinEntries` and the bootstrap's entries have the step right after `enable <node>'s satellite`.
- [ ] **Step 2:** `go test ./linstor` fails on each.
- [ ] **Step 3: Implement.** In `readings` a size above the exact one always counts. An equal one counts when the replica's links to its peers with a disk are up as either end gives them, or when the device of every replica was read. `PlacesOn` comes from `GET /v1/resource-groups` with the controller's other lists. The group is the pool's `linstor.resource_group.name`, else the pool's name. Its pools are `select_filter.storage_pool_list`.
- [ ] **Step 4:** Add `resource-groups.json` to the recorded answers in `linstor/testdata`, with `DfltRscGrp` and `remote` as a cluster gave them. `go test ./linstor` passes.
- [ ] **Step 5:** Commit one change at a time, `linstor: …`, and `docs:` for 6.4: the section's table, what is observed, the checks, bootstrap's and join's entries, and 15.2's row on `place_count`. Section 14's phase 10d gets the item that the names of the IncusOS pool and of LINSTOR's storage pool become settings of the linstor section, with `linstor` for both when they aren't set, so a cluster that Virga didn't set up can take a join. The refusal goes with it.

### Task 6: linstor's part in a member's reboot

The gate `no node runs incus-linstor` refuses with the linstor module too until Task 7, so the tests build the plan from the hooks.

**Files:** Create `linstor/reboot.go`, `linstor/reattach.go`, `linstor/reboot_test.go`, `linstor/reattach_test.go`. Modify `linstor/power.go` (`clearStep`'s `Do`, shared).

**Interfaces:**
- Consumes: `Instance.Stays`, `cluster.StartInstance`, `cluster.PoolsCreatedOn`, `incusos.Evacuator`, `ReadmitStep`, `Rebooted`, `EvacuationBegan`, `RestoreBegan`.
- Produces: `Module` implements `incusos.Rebooter` and `incusos.Evacuator`. `func reattachable(s *State) []reattach`, with `type reattach struct{ Resource, Node string }`.

What the hooks add for `<member>`, in this order:

| Where | Entry | Holds or is done when |
|---|---|---|
| gate | `the sizes of <member>'s volumes were read` | on the plan's model, `SizesRead` for the volumes with a replica on the member |
| gate, within `reconnectTime` | `LINSTOR is in sync for <member>'s reboot` | `Synced`. It passes on a resume, which can find any member of a roll on its way back, and the wait below judges it then |
| before | wait `LINSTOR is in sync before <member> reboots`, 15 minutes | `Synced` and `StagedMatchesController(member)`. Or the member has booted again, or it is `Evacuated`, has the controller's instance and the lists are unread |
| before | step `keep the size of <member>'s volumes that grew` | no volume with a replica on it is both exact and grown. Left out once `EvacuationBegan` |
| after | step `readmit <member>`, then `start LINSTOR's controller on <member>` | only when the controller's instance is on the member in the plan's model. The instance is `Running` |
| after | wait `<member>'s satellite is back`, 5 minutes | `SatelliteOnline(member)` |
| after | wait `<member> has its storage pools`, 5 minutes | `cluster.PoolsCreatedOn(member)` |
| after | wait `<member> can be restored`, 15 minutes | `Synced`. Or an instance that ran on the member in the plan's model is stopped there, and every replica on the member is usable. The remedy `re-attach the replicas that are behind` runs after 5 minutes without change |
| after the restore | wait `LINSTOR is in sync with <member> back`, 15 minutes | `Synced`, with the same remedy after 5 minutes. Left out on a resume when a later member's evacuation began and its restore didn't, since that one is down and its own wait covers this |

A replica is usable when it and its connected peers are more than half of the resource's replicas, and either its own disks are `UpToDate` or a connected peer with a disk isn't known to be behind. A peer whose satellite is on another version gives no state, and counts as not behind.

All of "after" is left out once `RestoreBegan`, and on a resume with a later member's evacuation begun as above. Without a connection to a controller there is none of it.

- [ ] **Step 1: Write the failing tests** of the plan.
  - `TestRebootPart` wants the names above for `node-2`, and for `node-1`, where the controller runs, the two more.
  - `TestRebootWithAControllerElsewhere`: an empty `Controller.Instance`, and an `InstanceUnread`. No entry of either plan starts or readmits anything.
  - `TestSizesBeforeAReboot`: a volume of `node-2` and `node-3` that wasn't read refuses the reboot of both and not of `node-1`. A resume on a live model without a container on `node-2` passes the gate, and once the evacuation began has no clear step.
  - `TestADriftedVolumeOnTheEvacuatedMember`: the only containers that show the volume run on `node-2` and the volume grew after the plan. The clear step's request goes out before the evacuation's, and on a resume with `node-2` `Evacuated` nothing refuses.
  - `TestRestoreWithoutTheResync`, on `<member> can be restored` for `node-2` after its boot, with `default/app` in the plan's model running there. The app stopped on `node-2` and another volume's replica there `SyncTarget` with its peer connected: holds. The same with `node-1` and `node-3` at `VERSION_MISMATCH` and giving no state: holds. The app running on `node-1`: doesn't hold until `Synced`. The app stopped on `node-2` and a replica there with no connected peer: doesn't hold, `containers/incus-volume-app on node-2 reaches 0 of its 2 peers`.
  - `TestSyncedAfterTheRestore`: the wait comes after `restore node-2` and has the remedy. On a resume with `node-3` evacuated and not restored, `node-2`'s is left out and `node-3`'s isn't.
  - `TestStagedAnotherVersionEndsTheWait`: controller 1.36.0, `node-2` with 1.35.3 staged. The wait before the reboot ends at once, `model.WontRecover`.
  - `TestResumeWithTheControllersMemberDown`: `node-1` is `Evacuated`, the controller's lists are unread. The gate and the wait before the reboot hold, and `node-1 can be restored` doesn't.
  - `TestResumeWhileAnotherMemberComesBack`: a resumed update with `node-2` rebooted and not yet in sync. No gate refuses, `LINSTOR is in sync before node-2 reboots` holds and `LINSTOR is in sync before node-3 reboots` doesn't.
- [ ] **Step 2: Write the failing test** `TestEvacuationModeOfLINSTOR`: `""` with every satellite `ONLINE`. `stop` with `node-3's satellite is VERSION_MISMATCH, and no app on LINSTOR can start there` while `node-2` evacuates, and `""` when only `node-2`'s own satellite is so. `stop` for the controller's member while a diskless `node-4` is still on the old version. `stop` when the lists are unread. `stop` when the controller's instance is on the member and `Stays` is false, with `LINSTOR's controller default/linstor-controller would move with the others. With cluster.evacuate=stop on it the others move`.
- [ ] **Step 3: Write the failing tests** of the remedy in `TestReattachable`. A replica is picked when its disk is behind, `InUse` is false, it has a disk and isn't being deleted, no replication state is another than `Established`, none of its disks reads `SyncTarget`, which LINSTOR gives without the state while a peer's satellite hasn't connected, its satellite is `ONLINE`, and its peers can spare it, decision 8. One case each leaves it out: in use, use unknown, `SyncTarget`, satellite at `VERSION_MISMATCH`, two copies without a tie breaker, four copies with a link down, peers without a link, no peer up to date. Of two replicas of one resource that are behind it picks one. `TestReattach` wants `deactivate` then `activate` for it. When `activate` fails, the error has `Run linstor resource activate node-2 <resource> where the controller runs`.
- [ ] **Step 4:** `go test ./linstor` fails on each.
- [ ] **Step 5: Implement.** The clear step takes the volumes that grew by the plan's model or by the newest one and are still exact in the newest, and says each with the size it keeps. The start step takes the instance from the plan's model and uses `cluster.StartInstance`. The remedy uses golinstor's `Resources.Deactivate` and `Resources.Activate`, one replica after another, and reports `fixed` when it did one.
- [ ] **Step 6:** `go test ./linstor ./cluster ./incusos` passes.
- [ ] **Step 7:** Commit `linstor: Re-attach a replica that stays behind`, `linstor: Take part in a member's reboot`.

### Task 7: linstor's part in the update, and the gate goes for a Virga with the module

**Files:** Create `linstor/update.go`, `linstor/update_test.go`. Modify `linstor/bootstrap.go:29` (`TakesPartThrough`), `incusos/reboot.go` (`gateLinstor`) and `incusos/update.go` where they gate on `incus-linstor`, and the roll in `incusos/update.go`. Test `incusos/update_test.go`, `incusos/reboot_test.go`.

**Interfaces:**
- Consumes: `incusos.Updater`, `Orderer`, `Target`, `EvacuationBegan`, `Client.Within`, `linstor.Version`, `ControllerAnswers`.
- Produces: `type ControllerUpgrader interface { UpgradeController(p *plan.Plan, c *model.Cluster, a incusos.UpdateArgs) }`, for the module that installs a new controller version. The version is known once the members staged it, so its step takes `linstor.Version` of the newest model. `func ControllerUpgraded(c *model.Cluster) error`, a check for that step's `Done`: every member has staged the target's satellite and the controller answers with that version. In `incusos`, `type RebootRequirer interface { NeedsReboot(c *model.Cluster, member string) bool }`: the roll also takes a member that runs the target when a module says that it needs a reboot. linstor's three conditions are in SPEC.md 6.4.

What the hooks add:

| Hook | Entries |
|---|---|
| `BeforeStaging` | nothing on a resume. Gate `incus-linstor is pinned on every member`: `node-2 doesn't pin incus-linstor, so the check would move its satellite off the controller's version. PUT {"config":{"pin_current_versions":true}} to /1.0/applications/incus-linstor on its IncusOS API`. Gate `LINSTOR is in sync` within `reconnectTime`. With `--stage-only` the note `the LINSTOR satellites are staged by the update that reboots the members`. |
| `BeforeFirstReboot` | left out once any member's evacuation began, but for the postcondition `every member's satellite is online`. Step `stage <member>'s satellite` for each member. Wait `the members staged one satellite version`. Wait `LINSTOR is in sync before its controller is upgraded`, 15 minutes. The `ControllerUpgrader` hooks. Wait `LINSTOR's controller runs the staged version`, 5 minutes. The two waits before the hooks hold too while the controller is unread, once an earlier run began a step of the hooks. Note `when the satellites' version changes, a member that reboots while another's satellite is still on the old one stops its instances in place instead of moving them, whatever the note on its evacuation says`, since the notes of each evacuation go by the cluster as it is planned. |
| `MemberOrder` | members whose satellite has a storage pool before those without, and the controller's member after every other with one. Nothing when the lists are unread. |

- [ ] **Step 1: Write the failing tests** of the plan.
  - `TestUpdatePart` wants the names above in their places, and with `--stage-only` the gates and the note alone.
  - `TestUpdateWithoutLINSTOR`: no connection, with and without the topology's section. The plan's entries, gates, notes and postconditions are those without the module.
  - `TestMemberOrderOfLINSTOR`: the controller on `node-1` and `node-4` diskless give `node-2`, `node-3`, `node-1`, `node-4`.
  - `TestResumeOfAnUpdateOnLINSTOR`: with `evacuate node-2` begun, no satellite is staged and no controller upgraded.
  - `TestTakesPartThrough` gains `incusos.Update` for a `ControllerUpgrader`.
  - `TestUpdateRebootsWhomAModuleNeedsRebooted` in `incusos` and `TestUpdateRebootsForTheSatelliteAlone` in `linstor`, for a member that runs the target.
- [ ] **Step 2: Write the failing tests** of the steps.
  - `TestStageSatellitePinsAgain`: the fake gets PUT with `false`, the check, PUT with `true`. The last one goes out too when the check fails with 500, and when the context is cancelled during the check. The step is done when the member pins it and `Applications["incus-linstor"].Version` is at least the target.
  - `TestStagedSatellitesDiffer`: `node-1` with 1.36.0 and `node-2` with 1.37.0 end the wait at once, with `A newer release shipped while this update ran. No member was rebooted. Run virga operation abandon and the update again`.
  - `TestControllerNewerThanStaged`: controller 1.37.0 and 1.36.0 staged end the plan's wait before the upgrader's step runs, with `LINSTOR's controller is 1.37.0, newer than the satellite 1.36.0 the members staged, and it can't go back`.
  - `TestNoOneUpgradesTheController`: no hook, controller 1.35.3, 1.36.0 staged. The last wait ends at once with `Install version 1.36.0 where LINSTOR's controller runs, then run virga operation resume. No member was rebooted`. A controller that doesn't answer yet is waited for.
- [ ] **Step 3:** `go test ./linstor` fails on each.
- [ ] **Step 4: Implement.** The application's check runs with `Client.Within(30*time.Minute)`, and the second pin with `context.WithoutCancel` and a minute of its own. The controller that is newer is judged by the wait `the members staged one satellite version`, with `numbers`.
- [ ] **Step 5:** The gate `no node runs incus-linstor` stays for a Virga without the linstor module, `cmd/virga` outside a repository among them, since that one has nothing that waits for `Synced`. `gateLinstor` adds it only when no module named `linstor` is in the plan, and `TestUpdateGates` has both cases.
- [ ] **Step 6:** `go test ./linstor ./incusos ./cluster ./runtime` passes, and `just check` too.
- [ ] **Step 7:** Commit `linstor: Take part in an update`, `incusos: Update and reboot a cluster on LINSTOR`, and `docs:`:
  - 6.4, "Its part in the OS update" at full depth in place of contract depth, from the tables of Tasks 6 and 7, with why the evacuation stops the apps, how the controller's member comes back, why the restore comes before the resync when apps are down and what still holds it back, and the remedy's peers. What it costs is that a member's apps are down for as long as its reboot takes, and no number of seconds, since the 33 above are a virtual node's.
  - 6.2 with the gate for a Virga without the linstor module alone, and the roll's `RebootRequirer`. 5.6's order. The introduction of 6.4.
  - 12: an update that changes LINSTOR's version stops in place every instance of each member that evacuates while another member's satellite is still on the old version, for as long as that member's reboot takes. Only the last member to reboot moves its apps, so the controller's member does when no diskless one follows it. The controller's instance should have `cluster.evacuate=stop`. A volume without a second replica is away while its member reboots. Of several controllers the update judges and upgrades the one that answers first.
  - 15.2: an app can't start where the satellite is on another version, a restore that failed can lose that an app ran, and mode `skip`.

### Task 8: The example updates

**Files:** Modify `examples/cluster-linstor/main.tf`, `README.md`, `virga/controller/{module.go,install.go,module_test.go}`, `virga/cluster_test.go`, `test/example/example_test.go`, `test/models/linstor.json`.

**Interfaces:**
- Consumes: `linstor.ControllerUpgrader`, `linstor.ControllerUpgraded`, `linstor.Version`.

- [ ] **Step 1: Write the failing test** `TestUpgradeController` in `module_test.go`, with `setExecute`: the step `upgrade LINSTOR's controller` runs `install.sh` with `1.36.0`, the version of the newest model, when the plan's model has 1.35.3 staged. It is done by `linstor.ControllerUpgraded`. A script that exits 3 with `packages.linbit.com has no linstor-controller 1.36.0` fails the step with that line.
- [ ] **Step 2:** `go test ./...` in `examples/cluster-linstor/virga` fails, then implement `UpgradeController` on what `installStep` uses, and it passes.
- [ ] **Step 3:** `main.tf` gives the controller's instance `"cluster.evacuate" = "stop"`. The README says what an update does to the apps and to the controller, and that a repository without this module installs the version by hand and resumes.
- [ ] **Step 4: Write the scenario** `TestUpdateMovesLINSTOR`, first in `cluster_test.go`. It skips unless `UPDATE_FROM` and `VIRGA_RELEASE` are set, sets `VIRGA_RELEASE` to the first for itself, starts from `platform` and offers the second:
  1. The app's volume grows, as in `TestPowerOffKeepsAGrownVolume`.
  2. `virga incusos update` through `c.Do`.
  3. Every member runs the release, every satellite is `ONLINE` and pinned, and the controller has the version of `linstor.Version`. The log says whether that version changed.
  4. `Synced`, `NoDrift` and `Agrees` hold, the app runs, its device kept its size, and the controller runs on its first member.
  5. `virga incusos reboot` of the controller's member, then 4 again.
- [ ] **Step 5:** The driver sets both variables from `test/pick`'s pair for the step `scenario`, adds the scenario to `shapes`, and runs `virga env snapshot prune` after it, so `stale` finds only the layers of the release under test. An example without the scenario gets neither.
- [ ] **Step 6:** Run the scenario with `virga test` in a copy of the example, whose layers stay between runs. A failure in what Tasks 2 to 7 built goes back to its task, with a decide test first.
- [ ] **Step 7: See the missing version live,** once, in that copy's scenario. Before the update, `onMember` puts a script `apt-cache` that prints nothing into `/usr/local/sbin` of the controller's container. `c.Fails` in place of `c.Do` wants the error `packages.linbit.com has no linstor-controller 1.36.0` and every member on its old boot. Then the script goes, `Resume` of what `c.Fails` gave ends done, and the rest of the scenario passes. The example keeps `c.Do`.
- [ ] **Step 8:** `VIRGA_RECORD=$PWD/test/models just example cluster-linstor` records the model again. Its diff has `pinned: true`, `places_on`, no `fixed_by` on the controller, and no key or token.
- [ ] **Step 9:** Commit `examples: Take LINSTOR's controller through an update`, `tests: Update the LINSTOR example`, `tests: Record the LINSTOR model again`, and `docs:` for 10.2 (the scenario, the two releases, the time it takes) and the README's part in 6.4.

### Task 9: Prove it and close the phase

- [ ] **Step 1:** `just check` and `just test` at once, both pass.
- [ ] **Step 2:** `incus list virga: --all-projects status=running` shows nothing of another session. Then `VIRGA_SYSTEM_ENVS=2 just system`, every area, since `module` is part of the engine, with no failure and no skip. Phase 10a measured 44 to 46 minutes for it. No Go file is saved meanwhile.
- [ ] **Step 3:** `just example all`, with no failure. The scenario's log says that LINSTOR's version changed. If upstream has shipped a release since, whose pair has one LINSTOR version, run `VIRGA_RELEASE=202612240411 just example cluster-linstor` for the proof.
- [ ] **Step 4:** Section 14's "Phase 10c" gets its "Settles": "What was tried on a cluster" in its own words, the decisions, and at which commit the runs passed. Item by item each has a commit and a test, or moves to 10d with the reason. Section 11's table gains a row for linstor's part in update and reboot. `docs/TESTING.md`'s row of `update` stays, since the test keeps its own environment. Commit `docs: Record what phase 10c settled`.
- [ ] **Step 5:** Push `linstor-update` with `--no-follow-tags` and open the pull request once both runs passed. Its title says what changes, with no phase number, and its text has no dates. The user reviews and merges.

## Where each item of section 14 went

| Item | Task |
|---|---|
| the parts in update and reboot, the controller's upgrade, the gate that goes for a Virga with the module | 6, 7 |
| the gate on `Synced` rides out a reconnect | 7, 8 |
| `UseKnown` names the command | 5 |
| an old size without links | 5, and the reboot's gate in 6 |
| a pool on LINSTOR counts as remote | 2 |
| a join on a cluster with another storage pool | 5, decision 6, and the names as settings in 10d |
| a satellite that didn't start | 5 |
| a join with an older satellite running | answered, decision 5 |
| the join's refusal offers no downgrade | 5, decision 4 |
| a controller version the repository lacks | 8, step 7 |
| `place_count` above the nodes with storage | 5, decision 7 |
| the system test and the kept environment | decision 11, no change |
| members that stage on their own | 7, decision 1 |
| the wait proves that the cluster reaches the member | 3 |
| when a roll reads the sizes, and what a resume judges | 6, decision 9 |

An update of a cluster with several LINSTOR controllers isn't tried, since no example has two. Section 12 says what it does, Task 7.
