# Phase 10b: LINSTOR Through a Power-off, Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A cluster with LINSTOR is powered off only when its volumes come back, and its apps start again only once they have.

**Architecture:** linstor implements the three hooks the power operations already have, `cluster.PowerOffer`, `cluster.PowerOner` and `cluster.Infrastructure`. They rest on its checks, which are corrected first, and on one new reading, the live size of each DRBD device over Incus's SFTP. `PowerOffer` gains a place before the first stop, and the engine a gate that observes again for a moment before it refuses.

**Tech Stack:** Go 1.26.12, Incus 7.8.0's client, golinstor v0.66.0, `github.com/pkg/sftp` v1.13.13 (BSD-2-Clause), which becomes a direct dependency.

**Spec:** `docs/SPEC.md` section 14 "Phase 10b" and section 6.4, with 5.5, 5.6, 6.2, 6.3, 5.8 and 10.2 where a task names them. Where this plan and SPEC.md disagree, stop and say so.

## Global Constraints

- **`virga incusos update` and `reboot` keep refusing a cluster with LINSTOR.** The gate `no node runs incus-linstor` and its text, `noLinstor` in `incusos/reboot.go`, stay byte for byte as they are until phase 10c.
- `virga incusos update --stage-only`, bootstrap, join and poweron never ask for a volume's size.
- Section 14's "Phase 12" isn't touched. What this phase leaves over goes to 10c or 10d.
- The engine imports no module, `test/lint/engine-imports-no-module.sh`. `module`, `plan`, `op`, `runtime`, `env` and `harness` are engine code.
- An observation changes nothing on the cluster.
- `storage.linstor.client_key` reaches no model, no record, no log line and no error text.
- Nothing of this phase runs against a real cluster. Name the remote in every incus command, `virga:` for test machines. The user's own repository is closed.
- Exit codes: 0 done, 1 failed, 2 refused with nothing changed.
- Comments are one line and say what is, never what was. Docs go easy on semicolons.
- Each commit passes `just check` and `just test` on its own and follows `CONTRIBUTING.md`. SPEC.md changes are in a `docs:` commit of their own, `go.mod` and `go.sum` in a `go.mod:` one, a recorded model in a `tests:` one. Run `just fmt` first.
- No Go file is saved while `just system` runs.
- The workstation holds two environments at once and other sessions start some there. Look at `incus list virga: --all-projects status=running` before starting one, and never touch one this work didn't make.

## Review Focus

1. **A satellite that gives no state of its replicas**, one of another version than the controller's for one. `Idle` could never hold after the apps were stopped. The power-off refuses before it stops any. Task 10, `TestPowerOffRefusesWhatItCouldNotFinish`.
2. **A controller that Virga can't tell is an instance**, by a host name or in another project than `default`. It would be stopped as an app, and every wait after it would run out with the apps down. Task 8, `TestFindInstance`, and Task 10's gate `LINSTOR's controller is known`.
3. **A resume after the first member went off.** No satellite there can be online again before the power-on, so linstor's gates and waits would hold the power-off up for good. Task 10, `TestPowerOffResume`.
4. **A container that takes the SFTP connection and never answers.** The size is read through the member's next container, and the observation ends in time. Task 9, `TestObserveSizesPassesOverASilentContainer`.
5. **Something that still uses a volume once the apps are stopped**, infrastructure with its disk on LINSTOR or Incus's own `storage.backups_volume`. The wait names the volume and says how to go on. Task 10, `TestPowerOffWaitsSayHowToGoOn`.

## What was tried on a cluster

On `examples/cluster-linstor`, release 202612240411, controller and satellites 1.36.0. This answers what section 14 has the phase's first task see, so no task repeats it.

| Question | Answer |
|---|---|
| Does a container read the size? | Yes, an unprivileged one of Alpine and one of Debian: `/sys/block/drbd1000/size` has 20971520, sectors of 512 bytes. |
| Through a file pull? | **No.** `GET /1.0/instances/<name>/files` gives the content and then `unexpected EOF`, since a file in `/sys` says it has 4096 bytes. `GET /1.0/instances/<name>/sftp` works: 20 reads over one connection in 32 to 40 ms. |
| Does a diskless replica's device have the size? | Yes, a tie breaker's too, and it grows with the others. |
| How is a device made to grow? | `drbdsetup resize <minor>` on one member with a disk, without `--size`. The device grew by 8 KiB on all three members. LINSTOR's `size_kib` stayed. |
| What does a grown volume do whose exact size is still set? | With every member off and on again it came back with its old size. With **one** member restarted alone, that member attached at the old size, went `Inconsistent`, and its connection went `StandAlone`. |
| What does clearing the exact size do? | `PUT /v1/resource-definitions/<name>` with `delete_props: ["DrbdOptions/ExactSize"]`. The replicas stayed connected and `UpToDate`, and the size held through a power-off and a power-on. |
| What does a stop do to a grown volume that another instance has open? | **It shrinks under it.** Node-2 had the volume open through a diskless replica, and node-3's diskless replica was deleted, as Incus does when an app stops there. LINSTOR rewrote the peers' configuration, and DRBD took the device back to the exact size on every member within 3 seconds, node-2's open one too. Nothing was refused and the peers stayed connected. Three times of three. With the exact size cleared first the same deletion changed nothing. |
| How does a lost disk read? | After `drbdsetup detach` the replica's disk is `Diskless` and its flags are empty. A diskless one has the flag `DISKLESS`. `virga linstor synced` passed. |
| How long does a member that is down take? | An observation took 26 seconds. |

## Decisions this plan makes

1. **SFTP in place of a file pull,** by the table above. Section 6.4 and section 14 say file pull, Task 9 corrects them.
2. **One size is enough for a volume.** DRBD gives every connected replica the same size, and the gate on `Synced` beside it wants them connected. So the gate refuses a volume only when no member gave its size.
3. **A power-off refuses while a satellite gives no state of a replica it has.** `Synced` passes a satellite at `VERSION_MISMATCH`, and `Idle` can't hold with one. Section 14 leaves open whether a gate or the wait says so. A gate says it while the apps still run. Until phase 10c its text names the IncusOS API for the reboot of that member, since `virga incusos reboot` refuses LINSTOR, and 10c changes the text. Between a controller's upgrade and the members' reboots every satellite is on another version, so no power-off runs then, which section 12 says.
4. **The controller's instance is looked for in every project, and by the addresses of a host name.** Today either one leaves it unknown, and a power-off would stop it as an app.
5. **The cluster module keeps the infrastructure a power-off left running,** beside the list of stopped apps. At a power-on's plan the controller isn't up yet, so its instance can't be told by its address, and the plan would note it as an app that is left alone.
6. **linstor adds nothing without a `storage.linstor.controller_connection`,** and nothing to a resume once a member's power-off began.
7. **The exact sizes are cleared before anything else is done,** before the running apps are noted. A clear that fails then fails while every app runs, and the list is taken right before the stops, on a resume too. A stop can itself bring the old size back: when an app stops on a member without a disk, Incus deletes the diskless replica there, and LINSTOR rewrites the definition's configuration on its peers. The device then shrinks on every member, under an instance that has it open too, by the table above. So `PowerOffer` gets a second method, for entries before the stops. The waits on `Synced` and `Idle` stay after them.
8. **What 10a's reviews left comes first,** Tasks 2 to 5. They are in `cluster`, `incusos` and `runtime`, and Task 10 rests on Task 2.
9. **Task 1 is a pull request of its own,** #20, from the branch `fakes-keep-their-port`. It mends the test that failed on `main` in run 77. The rest is on `linstor-power-off`, rebased on the `main` that has it.

## Files

| File | Responsibility |
|---|---|
| `internal/fake/port.go` (new) | a port that stays the test's own, listening or not |
| `internal/fake/sftp.go` (new) | the files of a fake node's instances over SFTP |
| `linstor/power.go` (new) | the three hooks, with their steps, waits and gates |
| `linstor/device.go` (new) | the live sizes of the DRBD devices |
| `linstor/instance.go` (new) | the controller's instance, moved out of `observe.go`, which has 494 lines |
| `linstor/checks.go`, `state.go`, `client.go`, `incus.go`, `observe.go` | as today |
| `plan/plan.go`, `runtime/operate.go` | a gate that observes again |
| `runtime/run.go`, `runtime/power.go`, `cluster/`, `incusos/` | what 10a's reviews left |
| `harness/harness.go` | a power cycle for a scenario |
| `examples/cluster-linstor/`, `test/example/example_test.go` | the layer `platform` and the scenario |

---

### Task 1: A fake keeps its port

A stopped fake frees its port, and the next fake of any package can be given it. Then another test's request arrives there. Run 77 failed so in `TestObserveOnlyReads`: its fake saw `GET /os/1.0`, which only `incusos` asks. `TestObserveAControllerThatDoesNotAnswer/refused` fails the same way.

**Files:** Create `internal/fake/port.go`, `internal/fake/port_test.go`. Modify `internal/fake/node.go` (`newNode`, `Stop`), `linstor/observe_test.go:608-620`, `linstor/bootstrap_test.go:657`, `incusos/update_test.go:248`.

**Interfaces:**
- Produces: `func Listen(t testing.TB) net.Listener`, on `127.0.0.1` at a port that refuses once the listener is closed and is given to no other until the test ends. `func Refused(t testing.TB) string`, the `127.0.0.1:<port>` of one that is closed already. `(*Node).Stop()` keeps its signature, and the node's address refuses until the test ends.

- [x] **Step 1: Write the failing test** `TestAStoppedNodeKeepsItsPort`: after `n.Stop()`, a dial of `n.Addr()` fails with `connection refused` and `net.Listen("tcp", n.Addr())` fails with `address already in use`. `TestRefused` wants the same of `fake.Refused(t)`.
- [x] **Step 2:** `go test ./internal/fake` fails: the listen succeeds.
- [x] **Step 3: Implement.** A holder socket with `SO_REUSEPORT` is bound to `127.0.0.1:0` and never listens. `Listen` opens the listener on the same port with `net.ListenConfig.Control` setting `SO_REUSEPORT` too, and `newNode` gives it to its unstarted `httptest.Server` in place of that one's own. `t.Cleanup` closes the holder last. Tried on Linux: 200 of 200 dials reach the listener, and 60,000 other listeners were never given the port. `golang.org/x/sys/unix` is a dependency already.
- [x] **Step 4:** The two tests of `linstor` start a server only to close it, and take `fake.Refused(t)`. The index server in `incusos/update_test.go` answers before it is closed, and gets a listener of `fake.Listen(t)`.
- [x] **Step 5:** `go test ./internal/fake ./module ./incusos ./cluster ./runtime ./linstor` passes, and so does `go test ./linstor -run TestObserveAControllerThatDoesNotAnswer -count=300`.
- [x] **Step 6:** Commit `internal/fake: Keep a stopped node's port`, and `docs: Drop the test that shares a port from phase 10b`, which takes that item out of section 14.

### Task 2: No step passes over a list that wasn't read

**Files:** Modify `runtime/run.go:239` (`observeListed`), `cluster/poweroff.go` (`planPowerOff`, `appsStopped`). Test `runtime/operate_test.go`, `cluster/poweroff_test.go`, `incusos/operate_test.go`.

**Interfaces:**
- Produces: `func PowerOffBegan(p *plan.Plan, c *model.Cluster) bool` in `cluster/poweroff.go`, whether an earlier run of p's operation began the power-off of a member of c. Task 10 uses it.

- [ ] **Step 1: Write the failing tests.**
  - `TestPowerOffStopsNoAppUnseen`: an environment's power-off whose first observation after `note the running apps` has no server. Want an error of the step `stop the apps of priority 0`, no `:poweroff` request at any fake, and the app's stop not reported as `done already`.
  - `TestARebootNeedsTheListRightBefore`: the list is lost between the wait `every member but node-2 is still up` and the step `reboot node-2`. Want an error and no reboot request.
  - `TestAWaitNeedsTheListOfTheMembers` gains a case of an environment that wants the same.
- [ ] **Step 2:** Run them, each fails.
- [ ] **Step 3: Implement.**
  - `observeListed` fails whenever `c.MembersUnread` isn't empty, on an environment too. Its error is `model.ErrMembersUnread` alone, and the reason goes to the run's log, since a wait's remedy goes by a report that stays the same.
  - `appsStopped` fails on a model without a server.
  - Once `PowerOffBegan`, `planPowerOff` adds no stop step. All of them come before the first power-off, so they ran.
- [ ] **Step 4:** `TestStuckNamesTheGentlerWayFirst` and `TestAResumedRebootWaitsForTheList` rest on the old behaviour. Their waits now report the unread list. Keep what each asserts of the ways out and of the number of reboots sent.
- [ ] **Step 5:** `go test ./runtime ./cluster ./incusos` passes.
- [ ] **Step 6:** Commit per package, and `docs:` for 5.5, 6.2 and 6.3, which say this of a real cluster only.

### Task 3: The power-off's cut connection and its last way out

**Files:** Modify `cluster/poweroff.go` (`stopApp`, `answeringOrPoweredOff`). Test `cluster/poweroff_test.go`.

- [ ] **Step 1: Write the failing tests.**
  - `TestStopAppAfterACutConnection`: the fake cuts the connection of the clean stop's wait, and the instance is `Stopped` two reads later. Want one stop request and none with `force`. A second case never stops, and wants the forced stop once the clean stop's deadline has passed.
  - `TestPowerOffGatesOnResume` gains a member whose Incus restarted while the others are off. Want the refusal to end with `An Incus that starts while the others are off waits for them. Switch the others on and resume the operation, or abandon it and power node-3 off by hand`.
- [ ] **Step 2:** Run them, both fail.
- [ ] **Step 3: Implement.** An error of the clean stop that `plan.IsFinal` doesn't mark got no answer. `stopApp` then reads the instance every 2 seconds until it is `Stopped`, it is gone or the clean stop's deadline passes, and only then stops it by force. The gate's text is added on a resume with `PowerOffBegan` alone.
- [ ] **Step 4:** `go test ./cluster` passes. Commit `cluster: Wait out a cut connection before a forced stop`, `cluster: Say how a power-off without a quorum goes on`, and `docs:` for 6.3.

### Task 4: The power-on names one way on

**Files:** Modify `cluster/poweron.go` (`startStep`, `keptLine`, lines 61, 469 and 496 to 498), `cluster/module.go:138`, `runtime/power.go:222`. Test `cluster/poweron_test.go`, `runtime/power_test.go`.

- [ ] **Step 1: Write the failing tests.**
  - `TestAResumedPowerOnStartsWhatIsLeft`: a start step was done in the first run and its app is still stopped as the power-off left it. Want the resume to start it and to end done.
  - The error of a power-on that left a stopped app names `virga operation resume <id>` first and holds no `run poweron again`.
  - `TestStuckNamesTheGentlerWayFirst` gains a wait whose remedy changes nothing, `runtime.ErrStalled`, and wants the sentence on `virga env stop --force lab`.
- [ ] **Step 2:** Run them, each fails.
- [ ] **Step 3: Implement.** `plan.Step` gets `Again bool`, a step without a `Done` that a resume runs again though the record has it as done. `startStep` and `clearListStep` set it, so a resume starts what is left and clears the list. A `Done` would pass over the step without naming the apps it leaves alone. `keptLine` ends with `. Resume this operation to start it` for a stopped app. `stuckPowerOn` takes `ErrStalled` as it takes `ErrTimeout`.
- [ ] **Step 4:** Every line a person reads says `power-on` for the operation and `virga cluster poweron` for the command: `kept for the next power-on: default/x, it is Error`. `grep -rnE '(next|another|the|a) poweron' --include=*.go .` finds nothing outside of comments that name the command.
- [ ] **Step 5:** `go test ./cluster ./runtime` passes. Commit per package, and `docs:` for 6.3 and 5.8.

### Task 5: What a reboot, an update and a removal say and count

**Files:** Modify `incusos/reboot.go:72` and `:93`, `incusos/update.go:151`, `runtime/wait.go:134`, `cluster/remove.go:123` (`keepsMajority`). Test beside each.

- [ ] **Step 1: Write the failing tests.**
  - Both plans' last wait has an `OnTimeout` that says `node-2 has rebooted and is restored. Only this wait is left`, and for the update `every member runs <release>. Only this wait is left`.
  - `TestAResumedRebootAfterARefusedEvacuation`: the list has node-2 as `Online` and node-3 goes off after the gates. Want no `may still be Evacuated` in the error, and no `. ` before the operation's own ways out.
  - `TestRemoveCountsAVoterThatJustWentDown`: five voters, node-1 is lost, node-4 and node-5 are still listed `Online` and nothing answers at their addresses. Want the refusal `without node-1, 2 of 4 database voters left are online or answer while evacuated, and a majority needs 3`. A second case has no member's address answering, as through one forwarded port, and goes by the list.
- [ ] **Step 2:** Run them, each fails.
- [ ] **Step 3: Implement.** `runtime/wait.go` adds nothing for an empty text. The reboot's first wait gives its text only when the report is an `evacuatedError` or wraps `model.ErrMembersUnread`. `keepsMajority` counts an `Online` voter whose `Nodes[name].Answers` is false as down, when another member's is true.
- [ ] **Step 4:** `go test ./incusos ./runtime ./cluster` passes. Commit per package, and `docs:` for 6.2 and 6.3. Section 14's open question on the voter is answered there.

### Task 6: A gate that observes again before it refuses

**Files:** Modify `plan/plan.go`, `runtime/operate.go:113` and `:337`. Test `plan/plan_test.go`, `runtime/operate_test.go`.

**Interfaces:**
- Produces: `func (p *Plan) GateWithin(name string, within time.Duration, check model.Check)` and `func (p *Plan) Within(gate string) time.Duration`, 0 for a gate added with `Gate`. `Gates()` keeps its type.

- [ ] **Step 1: Write the failing tests** in `TestAGateObservesAgain`, with `within` shortened:
  - The gate fails on the first model and holds on the second. The operation goes on, from the plan it had.
  - It never holds. The refusal has the last report, exit code 2, and an observation began after `within` had passed.
  - A gate without `within` fails beside it. The refusal comes after one observation and has both reports.
  - Its failure is marked `model.WontRecover`. The refusal comes after one observation.
  - A context cancelled meanwhile ends it with the context's error.
- [ ] **Step 2:** Run them, they don't compile.
- [ ] **Step 3: Implement** `func (o *operation) gates(ctx context.Context, c *model.Cluster) error`. While every gate that fails has a `within` and none is `WontRecover`, it observes every `probeInterval` and asks every gate again, so that all of them hold on one model, the last time on an observation that began once the longest `within` had passed. The first time it prints the event `gate <name>: waiting, <report>`. `gatesHold` in `runtime/power.go` polls already and stays.
- [ ] **Step 4:** `go test ./plan ./runtime` passes. Commit `plan: Let a gate observe again before it refuses`, `runtime: …`, and `docs:` for the plan's entries in 5.6.

### Task 7: linstor's checks say what is wrong

**Files:** Modify `linstor/checks.go`, `linstor/join.go` (the refusal's text). Test `linstor/checks_test.go`, `linstor/join_test.go`.

**Interfaces:**
- Produces: `var UseKnown model.Check`, holds when every replica's `InUse` is known. Task 10 uses it.

- [ ] **Step 1: Write the failing tests,** each on a model of three nodes:

| Test | Model | Want |
|---|---|---|
| `TestSyncedOfALostDisk` | node-2's replica has the disk `Diskless` without the flag | `app-res on node-2 has lost its disk` |
| | the same with `Diskless: true` | holds |
| `TestSyncedOfADeletionThatWaits` | node-2 is `VERSION_MISMATCH` and its replica is `Deleting` | `app-res on node-2 is being deleted` |
| `TestSyncedOfAMemberThatIsDown` | node-2 is `OFFLINE`, two resources, each peer's connection to it is `Connecting` | exactly `node-2 is OFFLINE (one of another version than the controller's reads so for up to 10 seconds at a time), 4 connections to node-2 are down` |
| | the same, one of the four is `StandAlone` | that one named with its resource, `3 connections to node-2 are down`, marked `ErrWontRecover` |
| `TestIdleOfASatelliteWithoutState` | node-2 is `VERSION_MISMATCH` with two replicas | `whether 2 replicas on node-2 are in use is unknown while its satellite is VERSION_MISMATCH` |
| `TestControllerAnswers` | node-2's application wasn't read | `node-2's satellite wasn't read: <reason>`, not marked, so a wait's report names the member it waits for |
| `TestUseKnown` | node-2 is `VERSION_MISMATCH` with two replicas | `node-2's satellite is VERSION_MISMATCH and gives no state of its 2 replicas. Reboot node-2 first with POST /1.0/system/:reboot on its IncusOS API so it runs the controller's version`, marked `ErrWontRecover` |
| | node-2 is `OFFLINE` | the text of `Idle`, not marked |

- [ ] **Step 2:** `go test ./linstor -run 'Synced|Idle|UseKnown'` fails.
- [ ] **Step 3: Implement.** No part of a report has a comma of its own, so `stagedMatches` says `node-3 has satellite 1.35.3 staged while the controller is 1.36.0`, in the join's refusal too. A connection that isn't `Connected` to a node whose satellite isn't `ONLINE` or `VERSION_MISMATCH` is counted and not listed, unless it is `StandAlone`.
- [ ] **Step 4:** `TestReportsHaveNoCommaOfTheirOwn` splits every report of the tables above at `, ` and wants as many parts as the check has findings.
- [ ] **Step 5:** `go test ./linstor` passes. Commit `linstor: Tell a lost disk from a diskless replica`, `linstor: Sum up what a member that is down leaves`, and `docs:` for 6.4's checks and the join's gate.

### Task 8: The controller is reached and found in time

**Files:** Modify `linstor/client.go`, `linstor/steps.go:298`, `linstor/observe.go`, `linstor/incus.go`, `module/target.go` (`HTTPClient`). Create `linstor/instance.go`. Test `linstor/client_test.go`, `linstor/instance_test.go`, `linstor/observe_test.go`.

**Interfaces:**
- Produces: `func newControllerClient(ctx context.Context, t *module.Target, c *model.Cluster) (*controllerClient, error)`, whose `BaseURL()` is the one controller that answered. `func (t *Target) HTTPClientOver(config *tls.Config) *http.Client` in `module`, which `HTTPClient` is built on.

- [ ] **Step 1: Write the failing tests** of `https` in `TestControllerOnHTTPS`, against a TLS controller whose certificate is signed by a CA the test makes and which wants a client certificate:
  - A real cluster's target with a stored server certificate, and the three keys in what `GET /1.0` answers. Want the controller read, and the marker in `client_key` found nowhere in the encoded model or in the run's request log.
  - `ca_cert` is of another CA. Want the controller unread, with `certificate signed by unknown authority`.
  - `client_cert` is set and `GET /1.0` shows no key. Want `storage.linstor.client_key isn't set or isn't shown to this client`.
  - An environment without `ca_cert`. Want it read unverified, as today.
- [ ] **Step 2: Write the failing test** `TestAConnectionOfSeveralControllers`: of three, one takes the connection and never answers, one refuses, one answers. Want the third read and the observation done in `module.DialTimeout` and a second. With none that answers, each one's reason.
- [ ] **Step 3: Write the failing test** `TestFindInstance`, with the number of requests the fake saw:

| Case | Want |
|---|---|
| the address is an instance's of `default`, of 40 instances | found, one `GET /1.0/instances?…recursion=2` and no `/state` |
| of the project `infra` | found |
| of two projects, `default` among them | the one of `default` |
| of two others | `InstanceUnread`: `several instances have the address 10.0.0.5: a/x and b/y` |
| the connection has a host name that resolves to it | found |
| a name that doesn't resolve | `InstanceUnread` with the reason |
| no instance has it | neither, and the run's next observation doesn't ask while the same instances run |

- [ ] **Step 4: Write the failing test** `TestReadVolumesOfALargePool`: 200 volumes whose snapshots take 50 ms each. Want all names within 3 seconds, and never more than 10 requests at once.
- [ ] **Step 5:** Run them, each fails.
- [ ] **Step 6: Implement.**
  - With an `https` controller among the URLs, read `storage.linstor.ca_cert`, `client_cert` and `client_key` from the cluster's own `GET /1.0`. The CA is the only root when it is set, else the system's are, as `internal/server/storage/linstor/linstor.go` in Incus does it. No `ServerCertificate` pin.
  - With several URLs, ask each for `/v1/controller/version` at once within `module.DialTimeout` and take the first in the connection's order that answers. golinstor gets that one URL, and with one it never looks for another.
  - `GetInstancesFullAllProjects` in place of one state after another. An instance that isn't stopped and has no state in the answer is named as today.
  - `errgroup` with `SetLimit(10)` over the volumes.
- [ ] **Step 7:** `go test ./module ./linstor` passes. Commit `module: …`, one `linstor:` commit for each of the four, and `docs:`: 6.4's observation, the limitation on `https` out of the list of section 12 and wherever `grep -n 'on .https. isn' docs/SPEC.md` finds it, the join's refusal lifted.

### Task 9: The live size of each DRBD device

**Files:** Create `linstor/device.go`, `linstor/device_test.go`, `internal/fake/sftp.go`. Modify `linstor/state.go`, `linstor/observe.go` (`volumesOf`, `Observe`), `linstor/checks.go`, `go.mod`.

**Interfaces:**
- Produces, in `VolumeDefinition`:

```go
Minor         int               `json:"minor"`                    // of its DRBD device, the same on every member
Devices       map[string]int64  `json:"devices,omitempty"`        // an exact volume's device size in KiB, by node, where it was read
DevicesUnread map[string]string `json:"devices_unread,omitempty"` // why it wasn't, by the other nodes with a replica
```

- Produces: `var NoDrift, SizesRead model.Check`, `func grown(s *State) []VolumeDefinition`, the exact volumes with a device larger than `SizeKiB`, and `func (s *State) volumeName(resource string) string`, `containers/incus-volume-app` for one of Incus's and else LINSTOR's name.
- Produces: `func (n *Node) Files(project, instance string, files map[string]string)` in `internal/fake`, served over SFTP on `/1.0/instances/<instance>/sftp`.

- [ ] **Step 1:** `go.mod: Use pkg/sftp directly`, with its row in SPEC 4.1's table "When a module needs them": `the size of a DRBD device, read in a container. Incus's file pull can't read /sys. BSD-2-Clause, and Incus's client has it already`.
- [ ] **Step 2: Write the failing tests.**
  - `TestObserveSizes`: two exact volumes on three nodes and one that isn't exact, a container running on each node. Want 10485760 KiB of `20971520\n`, one connection per node, and nothing read for the volume that isn't exact.
  - `TestObserveSizesPassesOverASilentContainer`: the first container of node-1 takes the connection and says nothing. Want the size from the second, within 11 seconds in real time or its shortened limit.
  - `TestObserveSizesWithoutAContainer`: node-2 has a virtual machine and a stopped container. Want `DevicesUnread["node-2"]` to be `no container runs there`.
  - A device that is missing, and one with `abc` in its file, are each unread with the reason, and the other volumes of the node are read.
  - `TestSizesRead` on models: read on one of three members holds. Read on none, all without a container: exactly `the size of containers/incus-volume-app wasn't read, no container runs on node-2 or node-3. Start any container on one of them`. With a failed read on node-2: `the size of containers/incus-volume-app wasn't read (node-2: <reason>)`.
  - `TestNoDrift`: a device of 10485768 KiB on three nodes gives `the device of containers/incus-volume-app is 8 KiB larger than its exact size`. Unread fails with `SizesRead`'s text. A volume without `Exact` holds at any size.
- [ ] **Step 3:** Run them, they don't compile.
- [ ] **Step 4: Implement.** After the controller's lists, for each node with a replica of an exact volume and all nodes at once: its running containers of every project by project and name, the first that gives the sizes, each within 10 seconds, all within `module.RequestTimeout`. Use `GetInstanceFileSFTPConn` and `sftp.NewClientPipe`, with `SetDeadline` on the connection, since Incus's client binds it to no context. A virtual machine's `/sys` is its own, so only containers count. The minor comes from the definition's DRBD layer data, `DrbdVolumeDefinition.MinorNumber`.
- [ ] **Step 5:** `go test ./internal/fake ./linstor` passes. Commit `internal/fake: …`, `linstor: Read the size of each DRBD device`, and `docs:` for 6.4, its lead paragraph included, and 14. They say SFTP, and that these connections aren't in the run's request log, since Incus's client opens them itself.

### Task 10: linstor's part in powering off and on

**Files:** Create `linstor/power.go`, `linstor/power_test.go`. Modify `cluster/state.go:36`, `cluster/apps.go`, `cluster/poweroff.go` (`noteStep`), `cluster/poweron.go`, `linstor/module.go`. Test also `cluster/poweron_test.go`.

**Interfaces:**
- Consumes: `cluster.PowerOffBegan` (Task 2), `Plan.GateWithin` (Task 6), `UseKnown` (Task 7), `newControllerClient` (Task 8), `SizesRead`, `grown`, `volumeName` (Task 9).
- Produces: `AppsRunning(p *plan.Plan, c *model.Cluster, a PowerOffArgs)` in `cluster.PowerOffer`, beside `AppsStopped`: what the module does while every app still runs, before the step `note the running apps`. `test/hooked` implements it.
- Produces: `Kept.Infrastructure []KeptInstance` with `json:"infrastructure,omitempty"` in `cluster`, `type KeptInstance struct { Project, Name string }`. `linstor.Module` implements `cluster.PowerOffer`, `cluster.PowerOner` and `cluster.Infrastructure`.

- [ ] **Step 1: Write the failing test** of the plan, `TestPowerOffPlan`, on a model with one grown volume. After cluster's own:

| Kind | Name | Judges |
|---|---|---|
| gate, within 10 s | `LINSTOR's controller is known` | the live model: `InstanceUnread` is empty |
| gate, within 10 s | `LINSTOR is in sync` | live, `Synced` |
| gate | `every member starts the controller's satellite` | live, `StagedMatchesController` of every member |
| gate, within 10 s | `whether each replica is in use is known` | live, `UseKnown` |
| gate | `the size of every exact volume was read` | **the plan's model**, on a resume too, `SizesRead` |
| step, before the stops | `clear the exact size of containers/incus-volume-app` | done once the definition isn't `Exact` or is gone |
| wait, 5 min | `LINSTOR is in sync` | `Synced` |
| wait, 2 min | `no replica is in use` | `Idle` |

  The clear steps come before `note the running apps`, the waits after the last `stop the apps …` and before the first `power off …`. The step's `Say` is `clear DrbdOptions/ExactSize on the definition of containers/incus-volume-app, whose device is 8 KiB larger, so the device keeps its size. It isn't set again, since LINSTOR takes it only before a replica is deployed. Incus drops it too when it resizes a volume`. The note has the controller under `The infrastructure it leaves running`, and no stop step has it.
- [ ] **Step 2: Write the failing tests** of what it refuses and leaves out.
  - `TestPowerOffRefusesWhatItCouldNotFinish`: a satellite at `VERSION_MISMATCH` with a replica, a volume no size was read of, a controller whose instance is unread. Want each gate's text, and the volume's to have its members and the way out.
  - `TestPowerHooks` in `cluster` wants `a apps running` and `b apps running` before `note the running apps`.
  - `TestPowerOffRidesOutASatellite`: node-3 is `OFFLINE` in the first model and `ONLINE` in the second. Want the operation to go on.
  - `TestPowerOffResume`: before any power-off began, the sizes are judged on the recorded model, and a live one without a container running holds. Once one began, linstor adds no gate, step or wait.
  - `TestPowerOffWithoutAController`: no connection is set, with and without the section. linstor adds nothing.
  - `TestPowerOffWaitsSayHowToGoOn`: the timeout of `no replica is in use` ends with `Stop what still uses them and resume the operation. Once it is abandoned, virga cluster poweron starts the apps again`.
- [ ] **Step 3: Write the failing tests** of the power-on.
  - `TestPowerOnPlan`: after `every infrastructure instance is running` come `every member's satellite is online`, 5 minutes, and `LINSTOR is in sync`, 15 minutes, before the first start. Without a connection there is neither.
  - `TestPowerOnKnowsTheInfrastructure` in `cluster`: the kept document names `default/linstor-controller`, which the list has as `Stopped`, and no hook names it. Want it in no `stopped and left alone` note and in the report of `every infrastructure instance is running`. A kept one the cluster no longer lists is passed over. The clear step leaves no `infrastructure` behind.
- [ ] **Step 4:** Run them, each fails.
- [ ] **Step 5: Implement** the hooks in `linstor/power.go`. The clear step sends `ResourceDefinitions.Modify(ctx, name, golinstor.GenericPropsModify{DeleteProps: …})` with `DrbdOptions/ExactSize`. In `cluster`, `noteStep` keeps the refs of `infrastructure(p, c)`. Only a power-on reads them back, since a later power-off must not take an instance for infrastructure that was once.
- [ ] **Step 6:** `go test ./cluster ./linstor` passes, and the help of `virga cluster poweroff` in `examples/cluster-linstor` names linstor among those that take part.
- [ ] **Step 7:** Commit `cluster: Keep the infrastructure a power-off leaves running`, `linstor: Take part in powering off and on`, and `docs:`:
  - 6.4's table at full depth in place of contract depth, with the clear before the stops and why, what a stop does to a grown volume otherwise, that the exact size isn't set again, and that Incus's driver leaves a definition without it as well.
  - 6.3's steps and hooks, and the kept document in 5.5.
  - 12: between a controller's upgrade and the members' reboots every satellite is on another version, and no power-off runs.
  - 14: phase 10c has `UseKnown`'s text name `virga incusos reboot`.

### Task 11: The example powers off and on

**Files:** Modify `examples/cluster-linstor/virga/main.go`, `cluster_test.go`, `examples/cluster-linstor/README.md`, `harness/harness.go`, `test/example/example_test.go`, `test/models/linstor.json`. Create `test/example/power_test.go`.

**Interfaces:**
- Produces: `func (c *Cluster) PowerCycle(t testing.TB)` in `harness`, `StopEnv` then `StartEnv` of its run, as `virga env stop` and `virga env start` do. `shape.tests []string` in place of `shape.test`, and `shape.unreadSize bool` for the driver's new step `unread size`.

- [ ] **Step 1:** Add `var platform = layer.New("platform", cluster.Clustered, tofu.Apply.With(tofu.ApplyArgs{}))` to the example as `examples/cluster-basic` has it, and to its `shapes` entry. `TestAppRunsOnLINSTOR` starts from `platform`, without its first apply.
- [ ] **Step 2: Write** `TestPowerOffKeepsAGrownVolume`, from `platform`:
  1. `drbdsetup resize <Minor>` of the app's volume, through `c.Env().Machine(node).Exec` on a member with a disk, right before the check, since LINSTOR's next rewrite of the configuration takes it back. `linstor.NoDrift` fails and names `containers/incus-volume-app`.
  2. `c.PowerCycle(t)`.
  3. `Synced`, `NoDrift` and `Agrees` hold, the app's volume isn't `Exact` and its device is still 8 KiB larger, the app runs, and no list of stopped apps is left.
  4. The controller was named as infrastructure: the kept list of the power-off didn't have it. Read it from the record's log of `note the running apps`, which counts one app.
- [ ] **Step 3: Write the driver's step** `unread size`, after `record` and before `nowhere`, on the environment the scenario left. It is in the driver and not in the example, since it moves a replica by hand, which nobody should copy. The controller's container on node-1 reads every volume that has a replica there, so the app's volume leaves node-1 first, through golinstor at the connection's address:
  1. Set `DrbdOptions/auto-add-quorum-tiebreaker` to `false` on the definition, give node-2 and node-3 a replica with a disk each (`Resources.Diskful` where one has a diskless one), wait until `virga linstor synced` exits 0, then `Resources.Delete` on node-1.
  2. `virga env shell cluster-linstor -- incus stop cluster-linstor:app`. `virga cluster poweroff --env cluster-linstor` exits 2 with `no container runs on node-2 or node-3. Start any container on one of them`, and every machine still runs.
  3. Start the app the same way. `virga env stop` and `virga env start` exit 0, and so does `virga linstor synced`.
- [ ] **Step 4:** Run the scenario with `virga test` in `examples/cluster-linstor`, whose layers stay between runs, then `just example cluster-linstor` for the driver's step. A failure in what Tasks 7 to 10 built goes back to its task with a decide test first.
- [ ] **Step 5:** Record `test/models/linstor.json` again, `VIRGA_RECORD=$PWD/test/models just example cluster-linstor`, and look through its diff for a key or a token.
- [ ] **Step 6:** Commit `harness: …`, `examples: …`, `tests: …` for the driver, `tests: Record the LINSTOR model again`, and `docs:` for 10.2 (the layer, the scenario, the driver's step, the time it takes), the README and 14's "has no `platform` layer".

### Task 12: Prove it and close the phase

- [ ] **Step 1:** `just check` and `just test` at once, both pass.
- [ ] **Step 2: Ask the user** before the two long runs, since other sessions use the workstation, and wait for the answer. The suite took 44 to 46 minutes in two environments in phase 10a, and both examples 15 minutes before this phase's scenarios.
- [ ] **Step 3:** `VIRGA_SYSTEM_ENVS=2 just system` with no failure and no skip, then `just example all`. Save no Go file meanwhile.
- [ ] **Step 4:** Section 14's "Phase 10b" gets its "Settles": the table "What was tried on a cluster" in its own words, and at which commit the runs passed. Each item under "Delivers" has a commit and a test, or moves to 10c or 10d with the reason. Section 11's table gains a row for linstor's part in poweroff and poweron, and section 11 says that a satellite that reconnects during a power-off wasn't seen on a cluster. Commit `docs: Record what phase 10b settled`.
- [ ] **Step 5:** Push `linstor-power-off` with `--no-follow-tags` and open the pull request once both runs passed. Its title says what changes, with no phase number, and its text has no dates. The user reviews and merges.

## Where each item of section 14 went

| Item | Task |
|---|---|
| parts in poweroff and poweron, the controller as infrastructure | 10 |
| `NoDrift`, the DRBD size | 9 |
| an unread size refuses | 9, 10, 11 |
| the gate on `Synced` rides out a reconnect | 6, 10 |
| a lost disk, a deletion that waits, `Idle`, the report | 7 |
| `https`, several controllers, `findInstance`, `readVolumes` | 8 |
| `appsStopped` and the reboot's step on an environment | 2 |
| the cut connection, the resume without a quorum | 3 |
| one way on, `ErrStalled`, one word for the power-on | 4 |
| the last wait of a reboot and an update, `may still be Evacuated`, the removal's voters | 5 |
| `TestObserveAControllerThatDoesNotAnswer/refused` | 1 |
| what the first task sees on a cluster | done, "What was tried on a cluster" |
| the layer `platform` and the scenarios | 11 |

The power-off on the example with a satellite that reconnects isn't in a scenario. A satellite of another version with a replica is now refused, decision 3, and one that drops out for a moment can't be timed on a cluster. Task 10's `TestPowerOffRidesOutASatellite` shows it on models, and Task 12 says so in section 11.
