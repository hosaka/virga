# Phase 10a: Power, Start and Resume Hold Up, Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A power-off, a power-on, a reboot and a resume go by what is true on the cluster, lose track of no app, and say why they wait, so the LINSTOR stages after this one build on operations that hold.

**Architecture:** The wait `every member reaches the others` moves from `runtime` into a probe of the core, `module.Target.AskPeers`, which every operation that starts a member ends with. A step's failure can say that its request changed nothing, `plan.Unsent`, and a resume reads that from the record's log. The other fixes are each local to one function of `cluster`, `incusos`, `runtime` or `module`.

**Tech Stack:** Go 1.26.12, Incus 7.8.0's client, `net/http/httptrace`. Nothing new.

**Spec:** `docs/SPEC.md` section 14 "Phase 10a" as Task 1 writes it, and sections 5.5, 5.6, 5.8, 5.9, 6.2, 6.3, 7.2 and 10.2 as each task leaves them. Where this plan and SPEC.md disagree, stop and say so.

## Global Constraints

- Task 1 is a pull request of its own, from the branch `split-phase-10`. Tasks 2 to 11 are on the branch `power-start-and-resume`, which starts from the `main` that has it merged. Nothing is done on `main`.
- **`virga incusos update` and `reboot` keep refusing a cluster with LINSTOR.** The gate `no node runs incus-linstor` and its text, `noLinstor` in `incusos/reboot.go`, stay byte for byte as they are until phase 10c.
- **Section 14's "Phase 11" and "Phase 12" aren't touched.** Phase 12's entry is being rewritten separately. None of its items moves into a phase 10 stage.
- `linstor/`, `ovn/`, `tofu/` and `seam/` aren't touched in this stage, but for one case in `linstor/bootstrap_test.go`, whose loop calls the check of every wait and meets one that has only a probe.
- The engine imports no module, `test/lint/engine-imports-no-module.sh`. `module`, `plan`, `runtime`, `env` and `harness` are engine code.
- Nothing of this stage runs against a real cluster. Name the remote in every incus command, `virga:` for test machines. The user's own repository is closed.
- Exit codes: 0 done, 1 failed, 2 refused with nothing changed.
- Comments are one line and say what is, never what was. Docs go easy on semicolons.
- Each commit passes `just check` and `just test` on its own and follows `CONTRIBUTING.md`, with SPEC.md changes in a `docs:` commit of their own. Run `just fmt` first.
- No Go file is saved while `just system` runs.
- The workstation holds two environments at once, and another branch starts some there. Tasks 6 and 10 take one each and start it once `incus list virga: --all-projects status=running` has the machines of one environment at most. Task 11 asks the user first.

## How phase 10 is split

The user decided the order. Task 1 writes it into section 14, each bullet of today's entry moved whole into one stage. A later stage gets its plan once the stage before it is merged.

| Stage | Heading | Takes these bullets of today's entry | Lifts which refusal |
|---|---|---|---|
| 10a | Phase 10a: power, start and resume hold up | a resumed power-off (3), an app lost between power-off and power-on (4), a start that ends too early (4), the power-on's remedy, what a reboot asks of the others, how long an observation waits, and the interrupt of the example driver, decision 1 | none |
| 10b | Phase 10b: LINSTOR through a power-off | linstor's parts in poweroff and poweron, its controller as infrastructure, the `platform` layer of `cluster-linstor`, `NoDrift` and the DRBD size, the gate that rides out a reconnect, `Synced`, `Idle`, the readable report, a controller on `https`, `findInstance`, `readVolumes`, a connection with several controllers, and `TestObserveAControllerThatDoesNotAnswer/refused` as its first commit | the refusal of every `virga cluster join` on a real cluster whose controller is on `https`, by the gate `<node>'s satellite is the controller's version`. A power-off of a cluster with LINSTOR isn't refused today. |
| 10c | Phase 10c: LINSTOR through an update | linstor's parts in update and reboot, the controller's upgrade, a pool on LINSTOR counts as remote, a join's storage pool, a satellite that didn't start, a join with an older satellite running, the way out that is a downgrade, a version the package repository lacks, `place_count`, `TestUpdateFromThePreviousStable` from the kept environment, the members that stage on their own, the wait after a reboot | `no node runs incus-linstor`, in `virga incusos update` and in `virga incusos reboot` |
| 10d | Phase 10d: commands, applies and staging | a layer's build through the bindings, every fix to external commands, every item on applies, `seam`, staging and the unit tests, and what is left of the example driver's item | the refusal of a plan with two applies of the same targets |

`https` is in 10b and not in 10c, because linstor's gates join the power-off there. A real cluster whose controller is on `https` can be powered off today and couldn't be any more.

## Decisions this plan makes

1. **The driver's interrupt moves into this stage, the rest of its item stays in 10d.** Checked on this machine:

   | Item of the driver | Costs the LINSTOR stages time | Stage |
   |---|---|---|
   | A run that is ended leaves work behind | **Yes.** SIGTERM to `go test` leaves the driver and its child running. They hold the environment and its lock for the rest of the scenario, so the next run is refused until they end. | 10a, Task 10 |
   | The launcher's build stays in the cache | No, about 37 MB of disk per interrupted run. It goes with the same fix. | 10a, Task 10 |
   | The state directory is never emptied | No. The search reads 19 MB in 30 ms, so 1 GB of old runs is under 2 seconds. | 10d |
   | The recipe's 150 minutes | No. It matters once what runs before an example takes over 30 minutes. `cluster-basic` takes 11, and `cluster-linstor` is last. | 10d |
   | `nowhere` doesn't search the copy, repeated helpers | No | 10d |

   What an interrupt still costs is by design: the environment stays for a look, and the next run starts from nothing, 8 minutes for `cluster-linstor`'s layers. While a scenario is being written, run it with `virga test` in `examples/<name>`, whose `go.mod` replaces Virga with the checkout and whose layers stay between runs. The driver is for the proof.
2. **The power-off clears drift after the stop, by what was observed before it.** For 10b, written down now because it changes section 6.4. The step doesn't move. The plan is built from a model read while the containers ran, and it names the volumes to clear. The gate on unread sizes judges that same model, so a resume, whose containers are stopped, isn't refused by it.
3. **A volume whose size can't be read refuses the operations that take a member down,** per volume: `the size of <volume> wasn't read, no container runs on node-2 or node-4. Start any container on one of them`. That is the power-off, the update and the reboot, the last for volumes with a replica on its member alone. `virga incusos update --stage-only`, bootstrap, join and poweron never ask. When a roll reads the sizes is left to 10c. A member is evacuated before its reboot, so by the run's newest observation its own containers are gone, and a volume readable only through them would stop the roll with the member `Evacuated`.
4. **The wait `every member reaches the others` is part of the operations** and no longer a step of `virga env start`. It is a probe, so it asks every 2 seconds. It comes after poweron's first wait, after bootstrap's last join, at the end of `join`, `reboot` and `update`, and in the harness's `c.Start`. `virga env start` gets it with the poweron it runs. A member it leaves out is neither asked nor asked for:

   | Where | Leaves out | Why |
   |---|---|---|
   | `virga cluster poweron`, and `virga env start` through it | none | Its first wait holds once every member answers. A lost node that is still a member fails the start there, before this wait. |
   | `virga cluster bootstrap` | none | Every member is a node it joined itself. |
   | `virga cluster join` | the members the plan's model has as `Offline`, and those it has as `Evacuated`, `Evacuating` or `Restoring` at whose address nothing answered, but never the node that joins | It has no gate on the other members, so a join beside a dead member does its work and has to end. Incus never lists a member as `Offline` that was evacuated before it went down, so there the address decides. A resume rebuilds the plan from the recorded model, section 5.6, so it leaves out the same members. A join run again for a node that is a member already can find that node `Offline`, and it is the one to wait for. A member that goes down after the plan was made isn't left out. The join then fails on the wait with its work done, until the member is back or the operation is abandoned, and its text says so, decision 12. |
   | `virga incusos reboot` | none | Its gate wants every other member online, on a resume too. |
   | `virga incusos update` | none | Its gate wants every member online, on a resume too. |
   | `c.Start(node)` of the harness | the nodes still recorded as lost | Their machines are down. With half of the nodes or more lost there is no quorum, and it doesn't wait at all. Nodes that say they are no cluster, as from the layer `installed`, have no members to wait for. |
5. **A member this machine can't dial is passed over when another member reached it in the same round.** Virga can use a real cluster through one address, and a wait that fails there would fail an update that worked. That one address needn't be a member's own, a forwarded port isn't. So when this machine can dial no member at all, the address that answered passes on a request to each of them instead.
6. **"Never left" is recorded as a negative.** A failed step's log line gets `unsent` when its request never left or was refused, and a resume takes such a step as not begun. Anything else that started still counts as begun, a process killed in between included. The reverse, a line for an accepted request, would leave a member that went off just before the kill impossible to resume. An error answer counts as a refusal whatever its status, a 502 too, which Incus's proxy can give after the member accepted the request. A member that went off all the same then refuses the resume, so the refusal says what the member answered and how to go on.
7. **`TestClientLosesNoAnswerToAChangeItCouldNotWrite` found a real fault.** In 1 of 3000 runs `net/http` returned the read side's error, `use of closed network connection`, for a write that failed, and Virga took the change for sent. The client now counts the bytes the connection took, and takes a request for sent once they are more than the records TLS writes on its own, an alert or a close, which are under 30 bytes each. A failed write alone isn't the measure: closing a connection to a node that just went off writes too, and that write fails after the request got through.
8. **An app in `Error` is read again before the list is kept.** Incus lists an instance so while it can't reach its member. Leaving such an app out would lose one that runs. One that still can't be read stays out and is named. Its stop is tried like any other's, since Incus stops a VM in `Error` by force. A container in `Error` it refuses to stop, so when Incus answers the forced stop with an error and a read of that one app, which its own member answers, still says `Error`, the power-off names it and goes on. A stop that got no answer isn't one that failed. Each stop goes by the shutdown timeout read right before it, since the list has none for an app in `Error`.
9. **An app still in `Error` at the power-on keeps its entry.** The last step keeps the list with those entries alone and names them, and with the entries that still count, of an app that left `Error` after its start step ran. An app that is broken for good is named by each power-on and blocks none.
10. **A remedy has its own time to work, `Remedy.Settle`.** The power-on's is 10 minutes, what Incus's startup took on the real cluster before systemd restarted it, section 6.3.
11. **The certificate of a node that is no member is taken at the TLS handshake,** and nothing more is asked of it there. An observation waits at most `DialTimeout` twice for it, 10 seconds, once for the connection and once for the handshake.
12. **A join whose last wait times out says that its work is done.** The wait is the plan's last entry, and the two postconditions after it are what the wait `<node> is online with its pools` held on before, so abandoning loses nothing. The text comes between the wait's report and the two commands `Operate` names: `node-3 is a member already, and node-2 doesn't reach the others. Bring node-2 back and resume the operation, or abandon it, which loses nothing since the join's work is done`. A wait gets a field for such a sentence, since only the operation knows it.

## Review Focus

- **A first run asks a member, a second run's request to it is refused.** The member was asked, and a resume has to count it. Test in Task 4.
- **Virga runs where only one member's address is reachable.** The new wait passes and doesn't hold an update to its timeout. Test in Task 2.
- **An app is broken for good and always in `Error`.** Power-off and power-on both end as done, each time. Test in Task 5.
- **`virga env stop` on nodes that never formed a cluster** prints no new line, since nothing was skipped. Test in Task 6.
- **Another member is `Online` and still booting when a reboot begins.** The reboot is refused, and between the evacuation and the reboot it waits. Test in Task 8.

---

### Task 1: SPEC.md has the four stages

**Files:**
- Modify: `docs/SPEC.md` sections 6.4 and 14, and each line outside section 14 that says `phase 10`

- [ ] **Step 1: Section 14.** Replace the heading "Phase 10: LINSTOR's update and power parts" with the four headings of the table above, each with its own **Delivers**, a sentence **Lifts:** and **Proven by:**. Move each bullet whole, with its test. The driver's bullet is split as decision 1 has it.
  - 10a, **Lifts:** `none. Update and reboot keep refusing a cluster whose nodes run incus-linstor.` **Proven by:** the system tests, all areas, and `just example all`.
  - 10b, **Lifts:** the refusal of every `virga cluster join` on a real cluster whose controller is on `https`, by the gate `<node>'s satellite is the controller's version`. It says too that a power-off of a cluster with LINSTOR isn't refused before this stage. **Proven by:** phase 4's scenarios on `examples/cluster-linstor`, which gains its `platform` layer here. Its **Delivers** gets decision 3, and what its first task sees on a cluster: that a container reads `/sys/block/drbd<minor>/size`, that a diskless replica's device has the size too, and how a device is made to grow for the test.
  - 10c, **Lifts:** ``the gate `no node runs incus-linstor`, of `virga incusos update` and of `virga incusos reboot`.`` **Proven by:** phase 6's scenarios on `examples/cluster-linstor`. Its **Delivers** gets the question of when a roll reads the sizes, with the case of decision 3 and a test for it: a drifted volume whose only containers run on the member that is evacuated.
  - 10d, **Lifts:** `the refusal of a plan with two applies of the same targets.` To the bullet on a layer's build through the bindings add: a build whose poweron a command carries out runs none of its plan, so the build waits for `every member reaches the others` itself.
- [ ] **Step 2: Section 6.4, the table "Its part in powering off and on".** The two rows read:
  - poweroff gates: `Synced`, `StagedMatchesController` for every member, since each boots what it staged, and the size of every volume with an exact size was read. The last judges the model the plan was made from, and a resume that model too.
  - poweroff, after the apps have stopped: Clear the exact size of each volume that had grown in the model the plan was made from, a wait for `Synced`, a wait for `Idle`. That model was read while the containers ran. By now none is left to read a size through.
  - Section 5.6 lists the gates that judge what the plan was decided from instead of the live model. It gains this one, from phase 10b on.
- [ ] **Step 3: Section 6.4, the table "Its part in the OS update".** The row "gates" gains: the size of every volume with an exact size was read, but not with `--stage-only`, which takes no member down. Under the table: `virga incusos reboot` has the gate for the volumes with a replica on its member. After it the refusal's text, decision 3. The row "before a member's reboot" stays as it is, and nothing here says when a roll reads the sizes. That is 10c's question.
- [ ] **Step 4: The references.** `grep -n 'hase 10' docs/SPEC.md` and give each its stage: 10b for `NoDrift`, the DRBD size and `https`, 10c for the LINSTOR refusal, 10d for commands, interrupts and layer keys.
- [ ] **Step 5: Check.** `git diff -U0 docs/SPEC.md | grep -c 'Phase 12'` is 0. Every bullet of `git show main:docs/SPEC.md` under "Phase 10" is under one stage, none under two.
- [ ] **Step 6: Commit** this plan as `docs: Plan phase 10a, power, start and resume`, then SPEC.md as `docs: Split phase 10 into four stages`.
- [ ] **Step 7: The pull request** of these two commits, from `split-phase-10`. Wait until the user has merged it. Then `git fetch` and `git switch -c power-start-and-resume origin/main`.

### Task 2: One probe asks whether the members reach each other

**Files:**
- Create: `module/peers.go`, `module/peers_test.go`, `plan/peers.go`
- Modify: `module/observe.go` (`observeCore`, so its reads can be reported)

**Interfaces:**
- Produces:

```go
// package module
// AskPeers has every member the cluster lists pass GET /1.0 to every other at once, each within RequestTimeout, and is every failure, named by its nodes. The members of except are neither asked nor asked for.
func (t *Target) AskPeers(ctx context.Context, except ...string) error

// Unreached names, sorted, the members that don't reach the others by err, an error of AskPeers: those that couldn't be asked themselves, and of the failures that name none of these the members in every one, or all they name when none is in every one. It is empty for an error that names no member.
func Unreached(err error) []string

// package plan
// PeersDeadline bounds PeersWait, which takes Incus a heartbeat, 10 seconds.
const PeersDeadline = 2 * time.Minute

// PeersWait is the wait until every member the cluster lists passes a request to every other, with those of except left out on both sides.
func PeersWait(except ...string) Wait // Name "every member reaches the others", a Probe and no Check
```

- [ ] **Step 1: Write the failing tests** in `module/peers_test.go`, on `fake.NewCluster`. They cover as single asks what `TestReached` and `TestReachedAsksAStalledMemberAgain` cover in `runtime/power_test.go`, whose helpers `member`, `passes` and `refuses` show the fakes to use. Those two stay in `runtime` until Task 3 deletes the code they test.
  - `TestAskPeers`: with every request passed on, nil. With node-2 refusing node-1, an error that contains `node-2 to node-1: Target cluster member is unavailable`. With that and `except` node-1, nil. With node-1 refusing to pass anything on as well, `except` node-1 is still nil, and no fake got a request that node-1 was to pass on or to answer through another.
  - `TestAskPeersPassesOverAMemberOnlyTheOthersReach`: node-3 is listed at an address that refuses connections. While node-1 passes a request to node-3, nil. Once neither node-1 nor node-2 does, an error that names node-3.
  - `TestAskPeersThroughAnEntryThatIsNoMember`: three members listed at addresses that refuse connections, and the remote's address answers as a member. While it passes a request on to each of the three, nil. Once it answers one for node-2 with `Target cluster member is unavailable`, an error, and `Unreached` gives node-2 alone. When that address is a member's that `except` names, it is asked for nothing and the members' own dial errors stand.
  - `TestAskPeersAsksAStalledMemberAgain`: node-2 answers `/1.0` and stalls on a request for node-1. The ask ends soon after `RequestTimeout` with `node-2 to node-1: ` and the deadline, and the next ask, which node-2 answers, is nil.
  - `TestAskPeersSaysWhatEachNodeAnswered`: no node answers as a member. node-1's member list is a 503 `boom`, node-2 answers unclustered. `errors.Is(err, module.ErrNoCluster)`, and the text has both addresses, `boom`, and `isn't clustered`.
  - `TestAskPeersReadsNothingKept`: a target whose `Keeper.Load` fails the test when called.
  - `TestUnreached`, on errors that `AskPeers` gave: of three members with node-2 off, `node-2`. Of five with node-4 and node-5 off, those two. With node-1 and node-3 alone refusing each other, both. With the error of `TestAskPeersSaysWhatEachNodeAnswered`, and with one that isn't of `AskPeers`, none.
- [ ] **Step 2:** `go test ./module -run 'TestAskPeers|TestUnreached'`. Expected: FAIL, `AskPeers` undefined.
- [ ] **Step 3: Implement.** Split `observeCore` so `AskPeers` gets the core together with its candidates and their reads. It calls neither `Observe` nor the `Keeper`. A member whose own address fails on the dial or the lookup is passed over when some other member's request to it succeeded in the same call. Otherwise its dial error counts.
- [ ] **Step 4:** Run the tests again, and `go test ./plan`. Expected: PASS.
- [ ] **Step 5: Commit** `module: Ask every member whether it reaches the others`, then `plan: Add the wait for the members to reach each other`.

### Task 3: Every start of a member ends with that wait

**Files:**
- Modify: `plan/plan.go` (`Wait`), `runtime/wait.go` (`held`), `cluster/poweron.go` (`planPowerOn`), `cluster/bootstrap.go` (`planBootstrap`), `cluster/join.go` (`planJoin`), `incusos/reboot.go` (`planReboot`), `incusos/update.go` (`planUpdate`), `harness/harness.go` (`Cluster.Start`), `runtime/power.go` (`StartEnv`, `stuck`, `powerOn`), `runtime/export_test.go`
- Test: the plan tests of `cluster` and `incusos`, `cluster/join_test.go`, `runtime/wait_test.go`, `runtime/power_test.go`, `test/system/cluster/power/power_test.go`, `test/system/cluster/rejoin/rejoin_test.go`

**Interfaces:**
- Consumes: `plan.PeersWait(except ...string) plan.Wait`, `plan.PeersDeadline`, `module.Unreached(err error) []string`
- Produces: `Wait.OnTimeout func(report error) string // what the wait's timeout says after its last report, nil for nothing more`

- [ ] **Step 1: Change the entry lists of the plan tests** to have `every member reaches the others`:
  - `TestPowerOnPlan`: second, after `every member is online and answers for its pools`, so modules' hooks and the starts come after it.
  - Bootstrap's plan: after the last join's entries and before the step that makes the remote, once. A topology of one node has none.
  - Join's, reboot's and update's plans: last. An update that reboots no member has none, `--stage-only` included. A roll of three has one, after the last `<member> runs <release>`.
  - `TestJoinPlan` gains two cases. With node-2 `Offline` in the model, node-3 joining and node-1 and node-4 online, the plan has the note `node-2 is Offline, so the join doesn't wait until it and the others reach each other`. With node-2 `Evacuated` and nothing answering at its address the note begins `node-2 is Evacuated and doesn't answer, so`, and with something answering there is none. With node-3 itself a member that is `Offline`, as when its join is run again, there is no such note.
  - A new test, `TestJoinBesideAMemberThatIsOffline`, runs a whole join on fakes as `TestJoinOfARealNode` does. node-2 is `Offline` at an address that refuses connections, and node-1 answers a request for it with `Target cluster member is unavailable`. The join ends as done, and so it does with node-2 `Evacuated` there. A second case fails the join's last step before the wait once, and its resume ends as done.
  - `TestJoinSaysHowToGoOnWhenAMemberIsNotReached`, on fakes with node-3 joined and node-2 refusing connections since the plan was made: the report of the plan's last wait, given to that wait's `OnTimeout`, makes decision 12's text word for word. With several members, two that are off or two that refuse each other, it reads `node-3 is a member already, and node-1 and node-3 don't reach every other member. Bring them back and resume …`. With a report that names no member it reads `node-3 is a member already. Once every member reaches the others, resume the operation, or abandon it, which loses nothing since the join's work is done`.
  - `runtime`, `TestATimeoutSaysHowToGoOn`: an operation whose last wait has an `OnTimeout` and never holds. The error has the last report, then `OnTimeout`'s text, then `virga operation resume <id>` and `virga operation abandon <id>`, in this order, and is `ErrTimeout`.
- [ ] **Step 2: Write the failing test** `TestStuckNamesTheGentlerWayFirst` in `runtime/power_test.go`. A timeout of `the nodes say whether they are a cluster` and one of `the gates of cluster.poweron hold` read, after the wait's own error: `virga env start lab run again waits on and stops nothing. virga env stop --force lab stops its machines, as a power cut does`. A timeout inside the poweron names `virga operation resume <id>` first, as `Operate` words it, then the `--force` sentence, and not `virga env start`, which an unfinished poweron refuses.
- [ ] **Step 3:** `go test ./cluster ./incusos ./runtime`. Expected: FAIL on the lists and on the texts.
- [ ] **Step 4: Implement.** Add the waits, the join's with its `OnTimeout`. Delete `reached`, `askPeers`, `askPeer`, `reachWait` and `reachDeadline` from `runtime/power.go`, the call in `StartEnv`, `Reached` from `runtime/export_test.go`, and `TestReached` and `TestReachedAsksAStalledMemberAgain`, which Task 2's tests replace.
- [ ] **Step 5: `c.Start`.** After the fault it runs `c.run.Wait` on `plan.PeersWait` with the nodes still recorded as lost left out, with a deadline of 15 minutes, since the node boots first. With half of the environment's nodes or more lost it returns at once. Before that wait it asks the nodes that aren't lost whether they are a cluster, as `virga env start` does with `formed`, which `runtime` exports for it, within the same 15 minutes. When they aren't one, it returns.
- [ ] **Step 6: The system tests.** In `power_test.go` the step `timeout` also wants `virga env start` in stderr, before `virga env stop --force`. In `rejoin_test.go` the step `answers` wants `wait every member reaches the others: done` in what `c.Start` prints, read with `suite.Printed`.
- [ ] **Step 7:** `go test ./cluster ./incusos ./runtime ./harness` and `go vet -tags system ./test/...`. Expected: PASS.
- [ ] **Step 8: SPEC.md.** 5.8: the bullet on the wait says it is poweron's, asks every 2 seconds, and has decision 5's rule. Under it comes decision 4's table, all six rows, with the sentence that a member left out is neither asked nor asked for. The bullet on timeouts has the two texts. 5.6 "Waits": a wait can say how to go on at its timeout. 6.3, the join: decision 12's text and why abandoning loses nothing. 5.9: `Start(node)` waits. 6.2 and 6.3: the entry in the update, the reboot, bootstrap, join and poweron. 15.2: the row on `Target cluster member is unavailable`.
- [ ] **Step 9: Commit** per package, `incusos: ...`, `cluster: ...`, `runtime: ...`, `harness: Wait for a started node to reach the others`, `tests: ...`, `docs: ...`. The commit that adds poweron's wait comes before the one that drops `virga env start`'s.

### Task 4: A resume knows a request that never left

**Files:**
- Modify: `plan/plan.go`, `runtime/record.go` (`Outcome`), `runtime/operate.go` (`startedSteps`, `ended`, `took`), `module/target.go` (`HTTPClient`), `incusos/client.go` (`send`), `cluster/poweroff.go` (`powerOffStep`)
- Test: `plan/plan_test.go`, `runtime/operate_test.go`, `module/target_test.go`, `incusos/client_test.go`, `cluster/poweroff_test.go`

**Interfaces:**
- Produces:

```go
// package plan
// Unsent marks err as of a request that changed nothing, since it never left or was refused. Its step fails at once, as with Final, and a resume takes the step for one that never began.
func Unsent(err error) error // IsFinal holds for it too, nil stays nil
func IsUnsent(err error) bool

// Refused is Unsent for a request that was answered with an error, and keeps that answer, its status and what it says.
func Refused(err error, answer string) error

// Answer is the answer a Refused in err keeps, "" for any other error.
func Answer(err error) string

// Answered is the error answer that a request of the step got last in an earlier run, "" when it got none.
func (p *Plan) Answered(step string) string

// package runtime
Outcome.Unsent bool `json:"unsent,omitempty"` // of a failed step whose request never left or was refused
Outcome.Answer string `json:"answer,omitempty"` // the error answer that refused it, "" when it never left

// package module
// Written is how many bytes conn, a connection of an HTTPClient, has taken.
func Written(conn net.Conn) int64
```

- [ ] **Step 1: Write the failing tests.**
  - `runtime`, `TestAResumeKnowsWhatBegan` gains a step whose `Do` fails with `plan.Unsent(errors.New("boom"))`: the log has it `failed` with `Unsent`, and on the resume `Began` is false for it. The step that fails with `plan.Final` still counts as begun.
  - `runtime`, `TestAStepAnEarlierRunAskedStaysBegun`: run 1 starts step b and times out on it, run 2's `Do` of b is `Unsent`. In run 3 `Began("b")` is true.
  - `runtime`, `TestAProbedStepLogsItsReport`: a probe that reports `one` twice, `two` once and then holds. The run's log has `step a: waiting, one` once and `step a: waiting, two` once. Stdout has neither.
  - `cluster`, `TestResumePowerOffAfterARequestThatNeverLeft`: node-1's power-off stops both fake nodes, so node-2's request finds no route. The resume with nothing answering is `ErrRefused` by the gate `every member answers at its address` and names node-2.
  - `cluster`, `TestResumePowerOffAfterARefusedRequest`: node-2 answers `boom` and is stopped after the run. The resume is refused the same way.
  - `cluster`, `TestAResumeSaysWhatARefusedPowerOffAnswered`: node-2 answers its power-off with 502 and is stopped after the run. The gate `every member answers at its address` refuses the resume with `node-2 answered 502 Bad Gateway to its power-off and doesn't answer now. Switch it on and resume the operation, or abandon it`. The answer is the log's, so with a 500 `boom` it reads `500 Internal Server Error boom`. The text stays when a run between the two failed on a request that never left. After a request that never left alone, and with a log that has no `answer`, the gate says what it says today.
- [ ] **Step 2:** `go test ./runtime ./cluster -run 'TestAResume|TestAStepAn|TestAProbedStep|TestResumePowerOff'`. Expected: FAIL.
- [ ] **Step 3: Implement.** `startedSteps` leaves out a step only when every start of it, run by run, was followed by an `Unsent` failure. `powerOffStep` marks `notAsked` with `plan.Unsent` in place of `plan.Final`. `took` logs a probed step's report whenever it differs from the last one it logged.
- [ ] **Step 4: The client.** `HTTPClient` dials a connection that counts the bytes its writes took. `Written` finds it under a `*tls.Conn` through `NetConn`. `send` notes `Written` in the trace's `GotConn`, and an error is `noAnswer` only when the request was traced as written, at least 100 more bytes were taken since, and `unwritten` is false. The smallest request takes about 200. The unit test in `module/target_test.go`, `TestWrittenCountsWhatTheConnectionTook`, sends one request and polls until the count has grown by the request's size, since an answer can arrive before the write returns, and gets 0 more after a `CloseWrite`. `TestClientLosesNoAnswerToAChangeWhoseConnectionBroke` in `incusos/client_test.go` closes the connection in the trace's `WroteRequest`, which is before the flush, and wants no lost answer. It fails every time without the count.
- [ ] **Step 5:** `go test ./plan ./module ./incusos ./runtime ./cluster`. Expected: PASS, `TestResumePowerOffSkipsAMemberThatWentOff` among them, where the answer is lost and node-1 still counts as asked.
- [ ] **Step 6: The flaky test.** Build it once with `go test -c -o <scratch>/incusos.test ./incusos`, then start three processes of it at once from `incusos/`, each with `-test.count=3000 -test.run 'TestClientLosesNoAnswerToAChangeItCouldNotWrite$'`, about 30 seconds in all. Expected: PASS in all three. Before the fix it failed in 1 of 3000 runs here and in 3 of 1200 by section 14, so 9000 passes show the difference.
- [ ] **Step 7: SPEC.md.** 5.6 "The operation record": the `log.jsonl` row and the bullet on `Plan.Began`. 5.6 "Steps": a probed step's report in the log. 6.3: the bullet "A request that never left asks nothing" says a resume knows it. Name what stays: a process killed between the step's start and its outcome leaves the member counted as asked. 6.3 has the refusal's text too, and 5.6 the `answer`. 15.2 gets a row: Incus's proxy answers 502 when its connection to IncusOS breaks, after it passed a request on too, and a 502 after a power-off that the member accepted wasn't seen. Where upstream: `osProxyErrorHandler` at 7.8.0. How Virga notices: a resume is refused over a member that is off, with that text.
- [ ] **Step 8: Commit** per package.

### Task 5: A power-off and a power-on lose no app

**Files:**
- Modify: `cluster/poweroff.go` (`noteStep`, `noted`), `cluster/poweron.go` (`clearListStep`, `planPowerOn`), `cluster/module.go` (the conversion from `api.Instance` that `noteStep` shares)
- Test: `cluster/poweroff_test.go`, `cluster/poweron_test.go`

- [ ] **Step 1: Write the failing tests.**
  - `TestNoteAnAppInError`, on models: an app in `Error` with no earlier entry isn't in the list, and the step's line ends with `not known whether they run: default/x`. With an earlier entry, that entry stays unchanged, whatever its `LastUsed`, and the app is named all the same unless its `last_used_at` was read and is the entry's. It may have run since that entry was made.
  - `TestNoteReadsAnAppInErrorAgain`, on fake nodes: the plan's model has x in `Error`. When Incus now has it `Running`, the kept entry has the `last_used_at` and the `boot.autostart.priority` it answers. When it has it `Stopped`, x isn't in the list. When it answers 404, x isn't in the list and isn't named.
  - `TestClearKeepsAnAppInError`: of the entries a, x and y, Incus has a `Running`, x in `Error` and y gone. What the module keeps afterwards is x's entry alone, unchanged, and the step says `kept for the next poweron: default/x, it is Error`. With no app in `Error` the document is removed, as `TestClearTheList` has it. An entry whose app is `Stopped` with the `last_used_at` it was noted with stays too, `kept for the next poweron: default/z, it is Stopped. Abandon this operation and run poweron again to start it`, since a resume passes over the start steps that ran.
  - `TestAPowerOffPassesOverAnAppThatIsBroken`: a whole power-off on fakes with x always in `Error` and its stop refused, cleanly and by force. The operation ends as done, the step says `default/x is in Error and can't be stopped, left as it is`, and the other apps of its priority are stopped. When x's stop by force works it is stopped as any app. When the connection breaks under the forced stop, x isn't passed over. A power-off that passed over x and failed later on ends as done on its resume, which tried x's stop again. When the stop fails and x then reads `Running`, or can't be read, the step fails as it does today.
  - `TestAStopGoesByTheTimeoutReadBeforeIt`: x is in `Error` in the plan's model, without its config, and answers `Running` with a `boot.host_shutdown_timeout` of 600. Its stop carries 600.
  - `TestAnAppBrokenForGoodBlocksNothing`, through `Operate`: a power-on whose list has x alone, always in `Error`, ends as done, and so does the next one.
- [ ] **Step 2:** `go test ./cluster -run 'TestNote|TestClear|TestAnApp'`. Expected: FAIL.
- [ ] **Step 3: Implement.** `noted` stays a function of the model. `noteStep`'s `Do` first reads each app in `Error` through `reach` on the online members and puts what it learns into its copy of the instances. A read that fails leaves the app in `Error`. `clearListStep(c *model.Cluster, kept Kept) plan.Step` reads each entry's instance at `memberAddresses(c)`. A read that fails with anything but 404 fails the step, so the list stays for the resume. `running` doesn't change, since a stop step reads each app before it stops it. `Done` of a stop step accepts an app in `Error` only once this run's `Do` passed over it, so a resume tries its stop again. The reads of several apps in the note step and in the clear step go through one helper, each within `module.RequestTimeout`.
- [ ] **Step 4:** `go test ./cluster`. Expected: PASS.
- [ ] **Step 5: SPEC.md 6.3,** steps 1 of poweroff and 5 of poweron. **Commit** `cluster: Lose no app that Incus lists in Error`, then `docs: ...`.

### Task 6: The power-off refuses a member that is starting, and a skipped one is named

**Files:**
- Modify: `cluster/join.go` (`answering`), `cluster/poweroff.go` (`answeringOrPoweredOff`), `runtime/power.go` (`StopEnv`, `powerOff`), `runtime/export_test.go`
- Test: `cluster/poweroff_test.go`, `runtime/power_test.go`, `test/system/cluster/power/power_test.go`

**Interfaces:**
- Produces: `func incusAnswers(c *model.Cluster, node string) error` in `cluster/join.go`, `answersAtAddress` and then the node's `Unread`, which `answering` and the gate share. `func (r *Run) whyNoPowerOff(ctx context.Context, nodes []string) string` in `runtime/power.go`, why no poweroff runs, "" when every node says it isn't clustered.

- [ ] **Step 1: Write the failing tests.**
  - `TestPowerOffGates` gains a member that is `Online`, accepts a connection and has `Unread` `starting up`: `every member answers at its address` fails with `node-3's Incus doesn't answer: starting up`. In `TestPowerOffGatesOnResume` the same member passes once its power-off began. A member that answered its power-off with 502 in an earlier run and is no longer in the live model keeps `node-2 isn't in the model`, without the text on how to switch it on. One of three nodes with the quorum there and `Offline` gets `node-2 is Offline` from `every member is online` and that text from this gate.
  - `TestStopSaysThatItSkipsThePowerOff`: nodes that answer clustered with a member list of 503 give `the nodes are in a cluster that gives no list of its members, so Virga stops no app itself and keeps no list of them for the next power-on`. The text says only what Virga leaves out: Incus itself starts the apps again that ran, and a machine that shuts down may well stop its apps cleanly. Nodes of which one doesn't answer and none is clustered give `whether the nodes are a cluster isn't known: ` with that node's error, and the same ending. Nodes that all answer unclustered give "".
- [ ] **Step 2:** `go test ./cluster ./runtime`. Expected: FAIL.
- [ ] **Step 3: Implement.** `StopEnv` gives `powerOff` the machines that run. When the observation has no server and the modules have a power-off, `powerOff` asks those nodes with `ask` and prints the reason as an event of kind `env` with the status `no poweroff`. Then the machines stop as they do today.
- [ ] **Step 4: See it on a cluster.** `TestClusterPowerOffAndOn` gains the step `no quorum` after `start`: it stops two machines by force through `env.Machine(node).Stop(ctx, 0)`, wants `virga env stop` to exit 0 with `no poweroff` in stdout, and `virga env start` to bring the cluster back healthy. What a member without a quorum answers on `GET /1.0` isn't known, and either text passes. Say in the report which one it was, and how many seconds the step adds to `TestClusterPowerOffAndOn`.
- [ ] **Step 5:** `go test ./cluster ./runtime`, then `just system cluster -run TestClusterPowerOffAndOn`. Expected: PASS. The package took 192 seconds in phase 9d's table, section 14. When its new time puts `cluster/power` at another place among the packages, the `tests:` commit also moves it in `system_order` in the `justfile`, and corrects the minutes of the area `cluster` in `docs/TESTING.md`.
- [ ] **Step 6: SPEC.md.** 5.8, `virga env stop`. 6.3, the gate's row: nothing answers there, its name doesn't resolve, or its Incus doesn't answer yet. **Commit** `cluster: ...`, `runtime: ...`, `tests: ...`, `docs: ...`.

### Task 7: A restarted Incus gets the time to start

**Files:**
- Modify: `plan/plan.go` (`Remedy`), `runtime/wait.go` (`held`), `cluster/poweron.go` (`restartRemedy`)
- Test: `runtime/wait_test.go`, `cluster/poweron_test.go`

**Interfaces:**
- Produces: `Remedy.Settle time.Duration // how long the report may stay the same once the remedy fixed something, the wait's Stall when 0`

- [ ] **Step 1: Write the failing tests.** `TestWaitGivesItsRemedyTimeToSettle`: a check that gives the same report for 200 ms and then holds, a stall of 50 ms, a remedy that fixes something with a `Settle` of 1 s. The wait holds and the remedy ran once. With a check that never holds and a `Settle` of 100 ms it is `ErrStalled`, and the text names 100 ms, not the stall. `TestRestartWhereTheLeaderIsLost` also wants the remedy's `Settle` to be 10 minutes and less than the wait's deadline.
- [ ] **Step 2:** `go test ./runtime ./cluster -run 'TestWait|TestRestart'`. Expected: FAIL.
- [ ] **Step 3: Implement,** with `restartSettle = 10 * time.Minute` beside `leaderStall`.
- [ ] **Step 4:** Run again. Expected: PASS.
- [ ] **Step 5: SPEC.md.** 5.6 "Waits", the bullet on a remedy that fixed something. 6.3, poweron's step 1: 10 minutes in place of "2 minutes more", with the real cluster's number as the reason. **Commit** per package.

### Task 8: A reboot asks the other members themselves

**Files:**
- Modify: `incusos/reboot.go` (`othersOnline`, `rebootEntries`), `incusos/module.go` (`endpoint`), `incusos/client.go` (`Endpoint`, `hops`)
- Test: `incusos/reboot_test.go`, `incusos/hooks_test.go`, `incusos/update_test.go`

- [ ] **Step 1: Write the failing tests.**
  - `TestRebootGates`: with node-3 `Online` and its node `Unread: "no route"`, `every member but node-2 is online` fails and has `node-3` and `no route`. With node-3 `Online`, read and not ready, it fails too.
  - `TestRebootPlan` and the update's lists: between `evacuate <member>` and `reboot <member>` there is the wait `every member but <member> is still up`.
  - That wait's check holds on a model where the member has booted again since the plan, whatever the others say, and fails on the first model above.
  - `TestAnEvacuatedMemberIsARoute`: a node is reached at its own address, through the members that are `Online` or `Blocked`, at its fallback listener, and only then through those `Evacuated`, `Evacuating` or `Restoring`. One of these that takes a request and never answers doesn't keep Virga from the fallback listener, which the gate `<member> is lost` of `virga cluster remove` relies on. A reboot of the one member this machine can dial finds the others through it once it is `Evacuated`. Incus passes a request with `?target=` on whatever the state of the member that got it.
- [ ] **Step 2:** `go test ./incusos`. Expected: FAIL.
- [ ] **Step 3: Implement.** A member other than the one to reboot has to be `Online` and to hold `NodeReady`. The gate and both waits use that one check, the waits through `orRebooted`, with `rebootDeadline`. `noLinstor` and its gate stay as they are.
- [ ] **Step 4:** Run again. Expected: PASS.
- [ ] **Step 5: SPEC.md.** 6.2, the gate's row, and the wait as a step of its own between 3 and 4. A roll that stops there leaves its member `Evacuated`, and `virga operation resume` goes on. 15.2, the row on a member that Incus lists `Online`. **Commit** `incusos: Ask the other members before a reboot takes one down`, then `docs: ...`.

### Task 9: A node that never answers adds nothing for its certificate

**Files:**
- Modify: `module/observe.go` (`presentedAt`)
- Test: `module/observe_test.go`

- [ ] **Step 1: Write the failing test** `TestObserveTakesTheCertificateOfANodeThatNeverAnswers`: a formed real cluster and a topology node that is no member, whose handler for every path blocks until the request's context ends, with `RequestTimeout` 5 s. `Observe` with no module returns within 2 s, and the node's `OwnCertificate` is the one it presents. A second node, `fake.Stalled`, which never finishes the handshake, has none, and with `DialTimeout` 200 ms costs under 1 s.
- [ ] **Step 2:** `go test ./module -run TestObserveTakes`. Expected: FAIL after 5 s.
- [ ] **Step 3: Implement.** Take the certificate in an `httptrace.ClientTrace`'s `TLSHandshakeDone` and cancel the request there, so the proxy and the dial stay `HTTPClient`'s.
- [ ] **Step 4:** `go test ./module`. Expected: PASS, `TestObserveARealNodeThatIsNoMember` among them.
- [ ] **Step 5: SPEC.md** 5.5 "Observing", the paragraph "Every read is bounded", with decision 11, and 7.2, the paragraph on the one request that is unverified. The modules' own reads of such a node still take up to `RequestTimeout` each, and 5.5 doesn't promise otherwise. **Commit** `module: Take a node's certificate at the handshake`, then `docs: ...`.

### Task 10: The example driver ends what it started

**Files:**
- Create: `test/example/interrupt.go`, `test/example/interrupt_test.go`, both without a build tag, so `just test` runs them
- Modify: `test/example/example_test.go` (`TestExample`, `virga`, `command`), `justfile` (`example`)

**Interfaces:**
- Produces:

```go
// interruptible is ctx, cancelled at SIGINT, SIGQUIT, SIGTERM, SIGHUP or SIGPIPE, and once the process that started this one is gone.
func interruptible(ctx context.Context) (context.Context, context.CancelFunc)

// endable puts cmd in a process group of its own and has it end with one interrupt when its context is cancelled, killed 15 seconds later.
func endable(cmd *exec.Cmd)
```

- [ ] **Step 1: Write the failing test** `TestAnInterruptEndsWhatRuns`. The test starts itself again as a helper that runs `sleep 60` through both functions and prints its process id. The cases, side by side: each of the five signals to the helper, and a kill of the shell that started the helper. Each time the helper and the `sleep` are gone within 5 seconds.
- [ ] **Step 2:** `go test ./test/example`. Expected: FAIL, undefined.
- [ ] **Step 3: Implement.** The parent is asked for every second with `os.Getppid`. The group of its own is what keeps a terminal's Ctrl-C from reaching `virga` twice, whose second interrupt kills it, `virga.go`. The 15 seconds are more than the 10 that `virga test` gives what it runs.
- [ ] **Step 4: Use them.** `TestExample` makes the context, and `virga` and `command` run on it. After an interrupt the step fails with `interrupted`, `run`'s cleanup removes the launcher's build, and `t.TempDir` the copy. The environment is left as it is, with the hint that `run` prints today. The recipe `example` runs `TestExample` alone, and puts `go test` in the place of its shell, so that a SIGTERM to `just` reaches it.
- [ ] **Step 5: See it once.** Start `just example cluster-basic` in the background, send SIGTERM to its `go test` while `installed` is being built, and check within 20 seconds that no `virga` of it runs and that `~/.cache/virga/builds` has no new directory. Then `virga env delete cluster-basic`.
- [ ] **Step 6: SPEC.md 10.2,** the driver's bullets: what an interrupt ends, removes and leaves. **Commit** `tests: End what the example driver started at an interrupt`, then `docs: ...`.

### Task 11: The proof

- [ ] **Step 1:** `just check` and `just test` on the branch's last commit.
- [ ] **Step 2:** Tell the user that this run is next and that it takes two environments, and wait for the answer. Then `VIRGA_SYSTEM_ENVS=2 just system`, all areas, since `module`, `plan`, `runtime` and `harness` are the engine. In its events, count the lines `wait every member reaches the others: waiting` and what they reported.
- [ ] **Step 3:** Tell the user that this run is next and that it takes one environment, and wait for the answer. Then `just example all`, after Step 2 and not beside it, since each takes three nodes of memory. Compare its time with phase 9b's 20 minutes 13 seconds.
- [ ] **Step 4: SPEC.md section 14 "Phase 10a",** its **Proven by** and **Settles**: the commits, the releases, the times, each Delivers bullet with its test, and what these runs settled: which text a cluster without a quorum gave, and how often the wait met a member that didn't reach another.
- [ ] **Step 5:** Each review finding that stays open goes into the Delivers of 10b, 10c or 10d, with its why and its test. None goes into phase 12.
- [ ] **Step 6: Commit** `docs: Give phase 10a's runs`. Then superpowers:finishing-a-development-branch. The PR's title says what changed for a user, for one `Keep track of every app and member through a power-off, a start and a resume`.

### Task 12: A member list that wasn't read isn't an empty one

From the review of the whole branch and the user's review at `de0cdf3`.

**Files:**
- Modify: `model/model.go`, `module/observe.go`, `module/target.go`, `module/peers.go`, `cluster/`, `incusos/`, `linstor/checks.go`, `runtime/operate.go`
- Test: beside each, `incusos/client_test.go`, `test/system/cluster/power/power_test.go`

**Interfaces:**

```go
// MembersUnread is why a cluster that answered gave no list of its members, as without a quorum. Server is nil then, and "" when the list was read or no cluster answered.
MembersUnread string `json:"members_unread,omitempty"` // in model.Cluster

// ErrNoCluster means that no cluster is formed. module.ErrNoCluster is this one.
var ErrNoCluster = errors.New("no cluster is formed")

// MemberNames are the names of c's members in order. It fails when their list wasn't read, with MembersUnread or as ErrNoCluster.
func (c *Cluster) MemberNames() ([]string, error)
```

A model with a `Server` has its member list. `MembersUnread` is a state of its own beside it, never a `Server` without members.

- [ ] **Step 1: The list, tests first.** `TestMemberNames` in `model`: a read list, no cluster, a list that wasn't read. `TestEachMemberOfAnUnreadList` in `incusos`: `eachMember` fails on both of the last two. Every check that goes through the members takes them from `MemberNames`: `eachMember` and with it all its callers, `Healthy`, `everyMemberAnswers`, `keepsMajority`, `releaseOf`, `onlineOrPoweredOff`, `oneStaged`, `stageBegan`, `ControllerAnswers`. A `c.Server == nil` test that `MemberNames` makes needless goes. Loops that only build a plan or a list of addresses, `stage`, `rollOrder`, `memberAddresses`, `onlineMembers` and the others `grep 'maps.Keys(c.Members)'` finds, are gone through one by one: they change where an empty result does harm.
- [ ] **Step 2: Those that pass on purpose say so.** `onlineOrPoweredOff` takes its members from the plan's model. Once an earlier run began a member's power-off, an unread list passes, and the gate `every member answers at its address` judges the members left. Before that it fails. The gate of a reboot, on a resume whose `reboot <member>` began, passes an unread list too, since nothing left takes a member down and the wait after it reads the list. Each has a test for both sides.
- [ ] **Step 3: The reboot isn't sent.** `TestARebootIsNotSentWhenTheListIsUnread`, through `Operate` on fakes: the list is a 503 from the end of the evacuation on, the wait `every member but <member> is still up` doesn't hold, and no `POST` of a reboot is sent. No case waits for a moment: the fake answers 503 from the request that ends the evacuation on.
- [ ] **Step 4: The stop says how to go on.** The wait between the evacuation and the reboot gets an `OnTimeout`, and the gate of a resume or a new reboot that finds the member `Evacuated` by an earlier run says the same: the member is still `Evacuated`. Once the other members are back, `virga operation resume` goes on. When one is lost for good, abandon the operation, `incus cluster restore <member>`, then `virga cluster remove <lost member>`. That way is walked once on fakes, gates included, in `TestTheWayOutOfAStoppedRebootWorks`, and the texts name the commands in the order that works. A resume names `virga operation abandon` first, whether or not its operation evacuated the member itself, and with the list unread the text says that the member may still be `Evacuated`. SPEC.md 6.2, and section 12 gets the limitation: with one member lost for good and another evacuated by a reboot that stopped, no Virga command gets the cluster out.
- [ ] **Step 5: A power-off without a quorum is resumed on a real cluster.** When no candidate gives the list and one answered `GET /1.0` as clustered, the core is `MembersUnread` with that error, and with an `Earlier` model that one's nodes, held to the cluster's certificate as a `Dark` one's are. A server that answers as clustered with another certificate fingerprint than the `Earlier` model's is of another cluster, and the observation fails and names both. Without an `Earlier`, as in a first `virga status`, the observation fails as today, and says that the remote gives no list of its members in place of `answers at none of its addresses`. `TestResumePowerOffWithoutAQuorum`: three members, node-3's power-off refused, then resumed with the list unread, for a remote with all three addresses, with node-3's alone, with node-1's alone, and for an environment. Each ends as done. `TestObserveAClusterThatGivesNoList`, and `AskPeers` fails on that state. `header` doesn't call it `not formed yet`, and `a cluster to power off` refuses it on a first run with the reason and not as nodes that aren't clustered. SPEC.md 5.5, 6.3, and 11.2 gets the row: a real power-off resumed once the members left have no quorum.
- [ ] **Step 6: What the byte count rests on.** `TestNoConnectionIsUsedTwice` in `incusos/client_test.go` fails when the client's transport can speak HTTP/2 or keeps a connection, against a TLS server that offers both. A request can then be under 100 bytes, `minRequest`, and would count as never sent.
- [ ] **Step 7: On machines.** `TestClusterPowerOffAndOn` gains the step `evacuated`: node-2 is evacuated through Incus's API, asked for `GET /os/1.0?target=node-3`, and restored. SPEC.md 15.2 says what it answered.
- [ ] **Step 8: The table** for the pull request, in the report: each check above and each loop, what an unread list did there before and does now, whether a gate before it refuses an unread list already, and whether it also runs as a wait or a postcondition.
- [ ] **Step 9: SPEC.md section 14.** 10a's entry has these fixes and their tests. 10b keeps the apps whose list wasn't read, loses the text of `virga cluster poweroff` without a quorum, and gets the five smaller points of the review that stay. **Commit** per package as `CONTRIBUTING.md` has it.
- [ ] **Step 10: The proof again.** `VIRGA_SYSTEM_ENVS=2 just system`, all areas, since `model` and `module` are the engine, and `just example all`, on the last commit.
