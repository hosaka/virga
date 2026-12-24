# Phase 9d: Focused System Tests, Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A branch proves itself with `just system <area>` for the areas it touched, in minutes, on an environment kept between runs, and the full run moves to the runner after a merge with every check of today's suite still made.

**Architecture:** Every system test is named `Test<Area><What>` and stands alone. A test that starts from a layer takes it from one kept environment, `sys-kept`, through one fixture that restores the layer by its key or builds it, as `harness.Start` does for a repository's scenarios. A test whose subject is the creation of an environment still makes and deletes its own. `TestLayers` and `TestLoseANode` are split along those lines, with no check dropped.

**Tech Stack:** Go 1.26.12, just 1.59, Forgejo Actions. Nothing new.

**Spec:** `docs/SPEC.md` section 14 "Phase 9d" as Task 1 writes it, and section 10.2 as Task 8 leaves it. `docs/TESTING.md`, which Task 8 creates, is not part of the specification. Where this plan and SPEC.md disagree, stop and say so.

## Global Constraints

- Work on the branch `focused-system-tests`, from `main`, never on `main`. No forge variable is changed and no runner command is run without the user's go-ahead.
- The stage is 9d. It comes after 9c, before phase 10, and renumbers nothing.
- **No check is lost.** Every assertion of today's 27 tests is made by a test afterwards, with the same condition and the same failure text apart from names. The two tables below say where each check of `TestLayers` and `TestLoseANode` goes. A check that can't move as the table says stops its task.
- **No engine or module code changes.** The stage touches `test/system/`, `test/lint/`, `justfile`, `.forgejo/`, `docs/`, `AGENTS.md` and two comments in `cluster/` and `incusos/`. A need to change anything else stops the task.
- **One full run, in Task 9.** Tasks 2 to 5 run only the tests they touch, with `-run`. A run with `-run` keeps the kept environment.
- Nothing of this stage is run against a real cluster. Name the remote in every incus command, `virga:` for test machines.
- Exact values: the kept environment is `sys-kept`, its project `virga-sys-kept`. The areas are `host`, `env`, `install`, `layer`, `cluster`, `update`, `adapter` and `ci`. The suite has 35 tests afterwards where it has 27.
- Commits follow `CONTRIBUTING.md`: `docs:`, `tests:`, `tools:`, `ci:`, `cluster:`, `incusos:`, one package each, each passing `just check` and `just test`. `just check` cross-builds and vets the system tests, so they compile at every commit.
- Run `just fmt` before `just check`. Keep Bash output small.
- No semicolons in the docs.

## Decisions this plan makes

1. **Eight areas, the seven given and `CI`.** `TestCIClean` tests `test/ci`, which is none of Virga's parts, and keeps its name.
2. **`TestInstall` and the other tests of one node keep their own environments.** So do `TestClusterBootstrap`, `TestLayerCreateAndRebuild`, `TestUpdateFromThePreviousStable` and `TestAdapterInitAndTest`. Each either asserts the creation or the build, or ends with a check of `virga env delete`. The table in Task 8 gives the reason for each.
3. **One kept environment, `sys-kept`, on the reference topology under that name.** The topology with its name is hashed into `empty`'s key, section 5.7, so one name gives every test the same keys. It holds `installed` and `clustered` for the release under test.
4. **A run without `-run`, `-skip` or `-list` is a full run and deletes `sys-kept` before its first test.** That is the whole rule, and it needs no variable. Its tests then share the environment as a focused run's do, so the full run is the proof that the tests stand alone on it.
5. **Who deletes `sys-kept`:** a full run at its start, `test/ci clean` on the runner before every run, `TestCIClean` before it runs `clean`, and the engine when `empty` is stale. A developer deletes it with `go run ./cmd/virga env delete sys-kept`.
6. **The fixture prunes on every call.** It deletes the snapshots that aren't current and every named layer, so the environment holds two built layers and never grows with the edits of a branch. A test that takes a named layer takes it itself.
7. **A run that passes stops the kept environment's machines by force as it ends.** Three machines of 4 GiB don't stay up after `just system cluster`. A run that fails leaves them as the failed test left them.
8. **The checks of `TestLayers`' steps `stop` to `unknown` move from the older release to the release under test.** They ran on the older one only because `create` pinned it for the `release` step. The older release is still powered off and on, by `TestLayerCreateAndRebuild`'s `create` and by the build `TestUpdateFromThePreviousStable` starts from.
9. **`TestLoseANode`'s check that a restore removes `user.virga.lost` moves to `TestLayerRestore`,** as a step that loses a node first. In `TestClusterRemoveByHand` alone it would hold with nothing to remove.
10. **`TestLoseANode`'s `named` step stays the last step of `TestClusterRemoveAndRejoin`.** Its subject is the rejoined cluster, stopped, kept and started again, which no other test has.
11. **Citations follow by one rule.** A citation that says which test holds a claim gets the new name, and the step's name where it names one. A sentence that records a run, with a commit, a date or the whole test's duration, keeps the name the test had at that commit. The stage's entry in section 14 has the table from old names to new.
12. **Two lines of `AGENTS.md` stay where an agent always reads them:** the remote in every incus command, and never `--cluster` from a fresh build. The line on `CONTRIBUTING.md` stays too. Every other testing line moves to `docs/TESTING.md`.
13. **The Full run skips a push that changes docs alone,** with `paths-ignore` for `docs/**` and `*.md`. Plan commits go to `main` directly and would each take the runner for a full run. What was checked is in Task 7.

## The new names

| Today | Afterwards | File afterwards |
|---|---|---|
| `TestPoolIsBtrfs` | `TestHostPoolIsBtrfs` | `host_test.go` |
| `TestProjectAndBridge` | `TestHostProjectAndBridge` | `host_test.go` |
| `TestUnmarkedProjectIsNotTouched` | `TestHostUnmarkedProjectIsNotTouched` | `host_test.go` |
| `TestDeleteProjectLeavesOtherProjects` | `TestHostDeleteProjectLeavesOtherProjects` | `host_test.go` |
| `TestMachineLifecycle` | `TestHostMachineLifecycle` | `host_machine_test.go`, was `machine_test.go` |
| `TestEnvCreateOpenDelete`, `TestEnvCreateCleansUpAfterAFailure`, `TestEnvCreateLeavesAnExistingEnvironment`, `TestEnvCreateRace`, `TestEnvSnapshotRefusesARunningMachine`, `TestEnvKeeps`, `TestEnvLayers` | unchanged | `env_test.go` |
| `TestEnvLock`, `TestEnvLockRace`, `TestEnvSchema` | unchanged | `env_lock_test.go`, was `lock_test.go` |
| `TestCLI` | `TestEnvCLI` | `env_cli_test.go`, was `cli_test.go` |
| `TestUpstreamIndexVerifies` | `TestInstallUpstreamIndexVerifies` | `install_test.go` |
| `TestInstall` | `TestInstallOneNode` | `install_test.go` |
| `TestSecureBootIsDetected` | `TestInstallDetectsSecureBoot` | `install_test.go` |
| `TestPinHoldsThePreviousStable` | `TestInstallPinHoldsThePreviousStable` | `install_test.go` |
| `TestMedia` | `TestInstallFromMedia` | `install_media_test.go`, was `media_test.go` |
| `TestBootstrap` | `TestClusterBootstrap` | `cluster_bootstrap_test.go`, was `bootstrap_test.go` |
| `TestLayers` | `TestLayerCreateAndRebuild`, `TestLayerRestore`, `TestLayerStaleAndReused`, `TestLayerOutsideItsSource`, `TestLayerNamed`, `TestClusterPowerOffAndOn` | `layer_rebuild_test.go`, `layer_restore_test.go`, `layer_stale_test.go` for the two after it, `layer_named_test.go`, `cluster_power_test.go` |
| `TestLoseANode` | `TestClusterRemoveAndRejoin`, `TestClusterRemoveByCommand`, `TestClusterRemoveByHand`, `TestClusterStartLeavesALostNodeDown` | `cluster_remove_test.go`, was `lose_test.go` |
| `TestUpdate` | `TestUpdateFromThePreviousStable` | `update_test.go` |
| `TestAdapter` | `TestAdapterInitAndTest` | `adapter_test.go` |
| `TestCIClean` | unchanged | `ci_test.go` |

`main_test.go` keeps `TestMain` and the helpers every file uses. `kept_test.go` is new and holds the fixture.

## Every check of `TestLayers`

"Kept" means the test starts with `keptAt(t, cluster.Clustered)`, Task 3. "Own" means an environment of `name(t)` that the test creates and deletes.

| Step today | Check | Test afterwards, its step |
|---|---|---|
| `create` | `env create --layer clustered --release <older>` exits 0 and prints `built` for `installed` and `clustered` | `TestLayerCreateAndRebuild`, own, `create` |
| `create` | `cluster healthy` exits 0 | same |
| `create` | the layers are `empty`, `installed` and `clustered`, each current, `clustered` running, and their keys are kept for later steps | same |
| `create` | the environment is at the older release | same |
| `create` | `env show` has the layer `clustered` | same |
| `create` | the line `SETTLED: the manifest of clustered is <n> bytes` | same |
| `create` | a probe starts on node-2, its marker intact, with the line on its image's upload | `TestClusterPowerOffAndOn`, kept, `probe` |
| `unknown layers` | `env create <other> --layer nosuch` exits 2 naming `nosuch` and `clustered`, and leaves no environment | `TestLayerCreateAndRebuild`, `unknown layers` |
| `unknown layers` | `env rebuild nosuch` exits 2 naming both, and the project's keys are the same | same |
| `stop` | `env stop` exits 0 with `post no member answers: ok` | `TestClusterPowerOffAndOn`, `stop` |
| `stop` | a note names the probe among the apps it stops, `step stop the apps of priority 0: done`, nothing stopped by force | same |
| `stop` | three members are powered off, the database leader last | same |
| `stop` | every machine is `Stopped` | same |
| `stop` | the operation's log has each member's `started` and `done`, with a `SETTLED` line each | same |
| `stop` | a second `env stop` exits 0 with `already stopped` | same |
| `stop` | `cluster healthy` exits 1 | same |
| `timeout` | with `runtime.FormedDeadline` at one second `env start` exits 1 with a diagnosis, naming `virga env stop --force`, and every machine is `Running` | `TestClusterPowerOffAndOn`, `timeout` |
| `start` | `env start` exits 0 with its three lines: every member online, the apps of priority 0 started, every member reaching the others | `TestClusterPowerOffAndOn`, `start` |
| `start` | the probe's container is `Running` and its marker intact | same |
| `start` | `cluster healthy` and `incusos ready` exit 0 | same |
| `start` | the line `SETTLED: the leader remedy ran` | same |
| `start` | `user.virga.kept.cluster` is gone | same |
| `start` | a second `env start` exits 0 with the note that no list of apps is kept | same |
| `restore` | with another topology written to the project, `env snapshot restore clustered` exits 0 with `layer clustered: restored` within `restoreBound`, with its `SETTLED` line | `TestLayerRestore`, kept, `restore` |
| `restore` | every machine is `Stopped` | same |
| `restore` | the project's topology is the setup's again | same |
| `harness` | `harness.Start` at `clustered` logs `layer clustered: restored` and no `: building` | `TestLayerRestore`, `harness` |
| `harness` | `cluster.Healthy` and `incusos.Ready` hold | same |
| `stale` | after an edit of `cluster/state.go` in the copy, `empty` and `installed` are current and `clustered` is stale with `package hosaka.cc/virga/cluster changed` | `TestLayerStaleAndReused`, kept, `stale` |
| `stale` | `env snapshot restore clustered` exits 2 naming the package and `--reuse-stale` | same |
| `stale` | every machine is `Running` and the project's keys are the same | same |
| `reuse` | `env snapshot restore clustered --reuse-stale` exits 0 with `layer clustered: stale, reused: package hosaka.cc/virga/cluster changed` | `TestLayerStaleAndReused`, `reuse` |
| `reuse` | `env start` and `cluster healthy` exit 0 | same |
| `tests` | with `cluster/state.go` put back the three layers are current with the keys the test began with | `TestLayerStaleAndReused`, `tests` |
| `tests` | a comment in `cluster/bootstrap_test.go` and in a system test's file leaves them so | same, with `test/system/layer_stale_test.go` as the second file |
| `unknown` | outside the source the three layers are none current, each saying only that it runs outside its source | `TestLayerOutsideItsSource`, kept |
| `unknown` | `env snapshot restore clustered` exits 2 naming `--reuse-stale` and the source tree, not `virga env rebuild` | same |
| `unknown` | `env rebuild clustered` exits 2 naming the source tree and no flag | same |
| `unknown` | `env create <other> --layer installed --pool <missing>` exits 2 naming the source tree, and leaves no project | same |
| `release` | `env rebuild clustered --release <newer>` exits 0, building `installed` and `clustered`, without `creating it again` | `TestLayerCreateAndRebuild`, `release` |
| `release` | the environment's id is `create`'s | same |
| `release` | `env show` has the newer release | same |
| `release` | `env start` exits 0, `status` has every node on the newer release, `cluster healthy` exits 0 | same |
| `release` | `installed` and `clustered` are there twice each, once current and once stale with `the release changed` | same |
| `release` | `env snapshot prune` exits 0 with two lines, one snapshot of each | same |
| `release` | the three layers are all current | same |
| `named` | `env snapshot create mine` exits 0 and every machine is `Stopped` | `TestLayerNamed`, kept |
| `named` | `env snapshot list` starts no run | same |
| `named` | there are four layers, `mine` last, on `clustered`, current and running | same |
| `named` | `env show` has the layer `mine` with its key | same |
| `named` | `env snapshot create clustered` exits 2 | same |
| `named` | a test takes `mine` with `c.Snapshot`: one `mine` is left, current and running, with the key of the test's code | same, its `harness` subtest, which calls `harness.Start` and not the fixture |
| `named` | `env snapshot create two` exits 2 with `taken on layer mine`, and every machine is `Running` | same |
| `named` | `env snapshot restore clustered` exits 0 | same |
| `named` | `env snapshot create mine` exits 0 with one `deleted` line, of the test's key, and `mine` has the key the command line gave it before | same |
| `named` | `env snapshot delete mine` exits 0 and no layer `mine` is left | same |
| `named` | `env snapshot delete empty` exits 2 naming `virga env delete` | same |
| `delete` | `env delete` exits 0 and nothing of the environment is left on the host | `TestLayerCreateAndRebuild`, `delete` |

## Every check of `TestLoseANode`

| Step today | Check | Test afterwards, its step |
|---|---|---|
| `plan` | `harness.Start` at `clustered` with no binding | `TestClusterRemoveAndRejoin`, kept |
| `plan/probe` | probes start on node-2 and node-1, both markers intact | same, `probe` |
| `plan/kill` | node-1 killed is `Offline`, with its `SETTLED` line, and `env show` lists it as lost | same, `kill` |
| `plan/answers` | node-1 started is `Online`, its removal is refused saying `Online`, and `fault.Start` of it says it isn't lost | same, `answers` |
| `plan/fails` | a check that fails names node-1 and the run's log, after a diagnosis and the shell command | same, `fails` |
| `plan/remove` | node-1 lost, `lost.json` recorded, the `SETTLED` line on the trust store | same, `remove` |
| `plan/remove` | the removal prints both notes on the probe's data before its first step | same |
| `plan/remove` | the cluster is healthy and `removed.json` recorded | same |
| `plan/reinstall` | node-1 reinstalled is ready, no node is lost, node-1 is no member, with its `SETTLED` line | same, `reinstall` |
| `plan/rejoin` | the join over the old pool fails offering `--wipe node-1:data` and `:import-pool` | same, `rejoin` |
| `plan/rejoin` | resumed with the wipe it ends, and the cluster is healthy | same |
| `plan/marker` | node-2's probe has its marker, node-1's is gone, and a failed probe check is diagnosed | same, `marker` |
| `plan/named` | `c.Snapshot(t, "rejoined")`, then `harness.Start` at the named layer logs `layer rejoined: restored` and no `: building`, and the cluster is healthy | same, `named` |
| `command` | `harness.Start` with the removal bound to `testdata/remove.sh` logs `layer clustered: restored` | `TestClusterRemoveByCommand`, kept |
| `command` | the removal prints the script's line, with the environment's name in it, and `post node-1 isn't a member: ok` | same |
| `command` | the cluster is healthy and node-1 is lost | same |
| `by hand` | after the restore `user.virga.lost` is gone | `TestLayerRestore`, `lost`: `fault.Kill` of node-1, `env show` lists it as lost, `env snapshot restore clustered` exits 0, and the key is gone |
| `by hand` | `env continue` with no test waiting exits 2 with `no test waits` | `TestClusterRemoveByHand`, kept |
| `by hand` | `env shell -- sh` exits 3 with `INCUS_CONF` and the environment as the default remote, and the file is gone afterwards | same |
| `by hand` | the person removes node-1 in `env shell` and runs `env continue`, both exit 0 | same |
| `by hand` | the removal prints the runbook's four lines and ends | same |
| `by hand` | `user.virga.continue` is gone, the cluster is healthy and node-1 is lost | same |
| `env start` | the environment is unlocked | `TestClusterStartLeavesALostNodeDown`, kept, after its `lost` step |
| `env start` | `env stop` exits 0 | same |
| `env start` | `env start` exits 0 with `left down, lost: node-1` | same |
| `env start` | node-1's machine isn't running and the cluster is healthy | same |

`TestClusterStartLeavesALostNodeDown` gets to the state `by hand` left with a `lost` step of its own, a subtest so its lock is released: `harness.Start` at `clustered`, `lose`, `c.Do(t, removeNode1)`, `c.Eventually(t, cluster.Healthy)` and `requireLost(t, "node-1")`.

## What isn't built

Task 8 gives each a home in SPEC.md.

- **`TestUpdateFromThePreviousStable` from the kept environment.** It builds `installed` and `clustered` on the older release, about 4 of its 11 minutes, and its `delete` step checks `virga env delete` on the updated cluster. From the kept environment that check goes or the environment goes with it. Its `clustered` has another key too, since `test/hooked` takes part. Home: phase 10's Delivers, which works on the update.
- **What the forge does with a run that waits when another is started in its group.** The case that matters is a merge during a run while a nightly waits. If the forge keeps one waiting run a group, the merge's Full run displaces the nightly and that night's daily build goes untested. Forgejo's documentation says that the invocations of a group are executed in sequence, the earlier before the newer, and doesn't say whether more than one can wait. Not tried, to be looked at the first time it happens. Home: section 13.

## Review Focus

- **`go test -list` must not delete the kept environment,** nor a run with `-skip`. Only a run with none of `-run`, `-skip` and `-list` is a full run. Task 3, Step 6.
- **The process `--detach` starts is the test binary again, with no `-run`.** It has to reach `virga.Run` before `TestMain` looks at the flags, or every detached update deletes `sys-kept` in the middle of a run and nothing fails. Task 3, Step 2, and Task 9, Step 4.
- **A failed or interrupted run leaves the kept environment with a lost node, an unfinished operation, a named layer or a dead process's lock.** The next test has to pass. Task 5, Step 6 runs a test that takes a named layer twice in a row and after one that leaves a node lost.
- **A new file that git doesn't list yet is in the checkout's keys.** `copySource` copies what `git ls-files` lists, so the copy of `TestLayerStaleAndReused` would have other keys than the checkout, and the two would build and prune each other's `clustered` on every run. Task 4, Step 2 and Step 6.
- **`TestCIClean` skips where the remote holds an environment the suite didn't make,** as today. With `sys-kept` on the remote it would always skip, so it deletes `sys-kept` first. Task 3, Step 4, and Task 9 counts the skips of the full run.
- **`keptAt` repeats `harness.Start` up to `Ensure`, so a change to `harness.Start` has to reach it.** `keptAt`'s comment has the same sentence. When the two give other keys, `harness.Start` builds where `keptAt` just restored, and `TestLayerRestore`'s `harness` step fails on its `: building` line. Task 3, Step 1, and Task 4, Step 3.

---

### Task 1: SPEC.md has the stage

**Files:**
- Modify: `docs/SPEC.md` section 14, a new entry after "Phase 9c"

- [ ] **Step 1: Branch.** `git switch -c focused-system-tests` from `main`, which has this plan already, as `docs: Plan phase 9d, focused system tests`.

- [ ] **Step 2: Write the entry "Phase 9d: focused system tests".** It says, in the SPEC's voice: a stage between two phases that changes how Virga's own tests are run. **Delivers:** names that carry the area, `just system <area>`, tests that stand alone, the kept environment `sys-kept` with who deletes it, the Full run workflow, and `docs/TESTING.md`. The reason is the 70.5 minutes of the last full run, with the per-test times from the brief: `TestLoseANode` 18.4, `TestLayers` 16.8, `TestUpdate` 11.2, `TestBootstrap` 4.9, `TestAdapter` 4.9, `TestCLI` 4.3, `TestInstall` 3.1, three of about 2 each, 17 of just over a minute together, about 4 minutes to build `installed` and `clustered` and 43 seconds for a restore. It holds the table "The new names" of this plan, without the file column. It has no **Proven by** yet, Task 9 writes it.

- [ ] **Step 3: `just check`, then commit.**

```bash
git add docs/SPEC.md
git commit -m "docs: Add phase 9d, focused system tests"
```

### Task 2: The tests that only change their name

**Files:**
- Rename: `test/system/machine_test.go`, `lock_test.go`, `cli_test.go`, `media_test.go`, `bootstrap_test.go` to the names in "The new names", with `git mv`
- Modify: those five and `test/system/host_test.go`, `install_test.go`, `update_test.go`, `adapter_test.go`, `main_test.go`
- Modify: `cluster/recorded_test.go:15`, `incusos/recorded_test.go:16` and `:68`, comments only

**Interfaces:**
- Produces: the 16 names of the table that aren't of `TestLayers` or `TestLoseANode`. The types `cliTest`, `bootstrapTest`, `mediaTest`, `updateTest` and `adapterTest` keep their names.

- [ ] **Step 1: Rename the functions and the files.** Every comment that names a test gets its new name: the struct comments, `TestMain`'s, which names `TestUpdate`'s setup, and `skipOverOthers`'s.

- [ ] **Step 2: List what the binary has.**

Run: `CGO_ENABLED=0 go test -tags system -list '.*' ./test/system/ | grep -c '^Test'`
Expected: `27`, and `grep -c '^Test\(Host\|Env\|Install\|Cluster\|Update\|Adapter\|CI\)'` on the same list gives `25`, all but `TestLayers` and `TestLoseANode`.

- [ ] **Step 3: Run one renamed test of each file that was renamed, the quick ones.**

Run: `just system -run '^(TestHostMachineLifecycle|TestEnvLock|TestInstallUpstreamIndexVerifies)$'`
Expected: PASS, under a minute.

- [ ] **Step 4: `just fmt`, `just check`, `just test`, then commit, one commit a package.**

```bash
git add test/system && git commit -m "tests: Name the system tests after their areas"
git add cluster && git commit -m "cluster: Name the tests that recorded its models"
git add incusos && git commit -m "incusos: Name the tests that recorded its models"
```

### Task 3: The kept environment, and the first test on it

**Files:**
- Create: `test/system/kept_test.go`, `test/system/layer_stale_test.go`
- Modify: `test/system/main_test.go` (`TestMain`), `test/system/ci_test.go` (`TestCIClean`), `test/system/layers_test.go` (its `unknown` step and helpers move out), `lose_test.go` (helpers move out)

**Interfaces:**
- Produces, all in `kept_test.go`:
  - `const keptName = "sys-kept"`
  - `func keptSetup() virga.Setup`: `modules()`, `[]layer.Layer{cluster.Clustered}` and `topology.Reference()` with `Name` set to `keptName`.
  - `func keptAt(t *testing.T, l layer.Layer) *env.Env`: leaves `sys-kept` stopped at `l` on the release under test, unlocked, holding no snapshot but the current ones of `installed` and `clustered`, and points `harness.Start` at it for the rest of the test. Its comment ends with: "It repeats harness.Start up to Ensure, so a change to harness.Start has to reach it."
  - `type onEnv struct { name string; setup virga.Setup }` with the methods `virga`, `config`, `requireCode`, `layers`, `mine`, `show`, `requireMachines` and `requireLost`, which are `layersTest`'s and `loseTest`'s of those names today, bodies unchanged.
  - `func kept() onEnv`: `onEnv{name: keptName, setup: keptSetup()}`.
  - `func wholeSuite() bool`, `func deleteKept() error`, `func stopKept() error`, for `TestMain`.
  - `TestLayerOutsideItsSource` in `layer_stale_test.go`, the fixture's first user. A fixture nothing calls fails `just check`.

- [ ] **Step 1: Write `keptAt`.** It does what `harness.Start` does up to `r.Ensure`, `harness/harness.go:99-155`, and stops there:
  - `t.Setenv` of `VIRGA_ENV` to `keptName`, `VIRGA_RELEASE` to `testRelease(t)` and `VIRGA_REUSE_STALE` to `""`.
  - `runtime.Start(runtime.Options{Out: t.Output(), Modules: modules()})`, closed in a `t.Cleanup`.
  - `runtime.Layers{Known, Topology, Release, Store, Code}` as `harness.Start` fills them: the topology through `WithoutHardware()`, the release `testRelease(t)`, the store `store()`, the code `layer.NewHasher("")`.
  - `r.Ensure` with `runtime.Want{Name: keptName, Settings: settings(t), Layer: l.Name(), Command: "go test " + t.Name(), Layers: layers}`. On an error it unlocks what `Ensure` returned and fails the test with the run's log path.
  - `r.PruneLayers(e, layers)`, then `r.DeleteLayer(e, name, "")` once for every layer name in `e.Manifests()` that `layer.Find(layers.Known, name)` doesn't find, which are the named ones.
  - `e.Unlock()`, and it returns `e`.

  `harness.Start` after it finds the layer current and restores it again, which is the 43 seconds of a second start.

- [ ] **Step 2: Change `TestMain`.** In this order: the `XDG_STATE_HOME` line, the `cli.Detached()` branch as it is, then `flag.Parse()`, `deleteKept()` when `wholeSuite()`, `code := m.Run()`, `stopKept()` when `code == 0`, `os.Exit(code)`. An error of `deleteKept` is printed to stderr and exits 1 before any test. An error of `stopKept` is printed and changes no exit code.
  - `wholeSuite` is true when `flag.Lookup` gives an empty value for each of `test.run`, `test.skip` and `test.list`.
  - `deleteKept` is `env.Delete(h, keptName)` on `substrate.Connect()`. It fails on a live process's lock, which is another run.
  - `stopKept` opens `sys-kept`, returns nil when the host has none or its lock is held, and stops its machines with `StopEnv(ctx, e, true)` of a `runtime.Start` run that writes to `io.Discard`.

- [ ] **Step 3: Move the helpers.** `layersTest`'s methods `virga`, `requireCode`, `layers`, `mine`, `show` and `requireMachines` and `loseTest`'s `virga`, `config` and `requireLost` become `onEnv`'s. `layersTest` and `loseTest` embed `onEnv` and lose their own `name` and `setup` fields, so both tests still compile and run as they are. `layerStates` and `shown` move to `kept_test.go` with them.

- [ ] **Step 4: `TestCIClean` gives up the kept environment.** Before its first `skipOverOthers` it calls `env.Delete(h, keptName)` and fails on an error. Its comment says that `clean` deletes every environment, the kept one too, so the test deletes that one itself and skips over any other. Nothing else in it changes.

- [ ] **Step 5: `TestLayerOutsideItsSource`.** `keptAt(t, cluster.Clustered)`, then the body of `TestLayers`' `unknown` step, on `kept()`. Its `other` is `name(t)` and its missing pool `other + "-missing"`. `TestLayers` loses the step and the method, and its other 13 steps run as before, since none leans on `unknown`.

- [ ] **Step 6: Run it, and verify the rules of `TestMain`.**

```bash
just system -run '^TestLayerOutsideItsSource$'                        # PASS, creates sys-kept and builds both layers, about 5 minutes
just system -run '^TestLayerOutsideItsSource$' 2>&1 | grep -c ': building'    # 0, and the run takes seconds
CGO_ENABLED=0 go test -tags system -list '.*' ./test/system/ >/dev/null
incus project list virga: -f csv -c n | grep -c '^virga-sys-kept'      # 1: -list deleted nothing
just system -run '^TestHostPoolIsBtrfs$'
incus project list virga: -f csv -c n | grep -c '^virga-sys-kept'      # 1: a run with -run deleted nothing
just system -run '^TestCIClean$' 2>&1 | grep '^--- '                   # --- PASS, not SKIP
incus project list virga: -f csv -c n | grep -c '^virga-sys-kept'      # 0: the test gave it up
```

If the remote holds an environment of the developer's, `TestCIClean` skips as it does today. Say so and go on.

- [ ] **Step 7: `just fmt`, `just check`, `just test`, then commit.**

```bash
git add test/system && git commit -m "tests: Keep one environment for the tests that start from a layer"
```

### Task 4: `TestLayers` becomes five more tests

**Files:**
- Delete: `test/system/layers_test.go`
- Create: `test/system/layer_rebuild_test.go`, `layer_restore_test.go`, `layer_named_test.go`, `cluster_power_test.go`
- Modify: `test/system/layer_stale_test.go`

**Interfaces:**
- Consumes: `keptAt`, `kept`, `onEnv`, `keptName` from Task 3.
- Produces: the five tests of the table "Every check of `TestLayers`" that Task 3 didn't write, each check in the test and step the table names. Their types are `rebuildTest`, `staleTest`, `restoreTest` and `powerTest`, each with `onEnv` embedded and the fields of `layersTest` its steps read: `previous`, `newer`, `env` and `keys` for the first, `source`, `state` and `keys` for the second, none for the third, `probe` for the last. `TestLayerNamed` needs none and runs on `kept()`. Helpers land where their first user is: `copySource`, `checkout`, `copyFile` and `appendLine` in `layer_stale_test.go`, `startProbe`, `uploadTimer`, `roundTripFunc`, `databaseLeader`, `outcomeAt` and `machineStatuses` in `cluster_power_test.go`, `setProjectKeys`, `topologyYAML` and `restoreBound` in `layer_restore_test.go`.

Every step body moves as it is. What changes is the receiver's type and what the test does before its first step, below.

- [ ] **Step 1: `TestLayerCreateAndRebuild`.** Own environment: `name(t)`, the reference topology under that name, `takenPair(t)`. Steps `create`, `unknown layers`, `release`, `delete`, with `runSteps`. `create` loses its last line, the probe. No copy of the repository, it edits none.

- [ ] **Step 2: `TestLayerStaleAndReused`.** `copySource(t)` first, then `keptAt(t, cluster.Clustered)` from inside the copy, then `env start` with `requireCode(t, 0, ...)`, since `stale` asserts running machines, then the keys from `layers(t)` into the test's `keys`. Steps `stale`, `reuse`, `tests`. In `tests` the second file is `test/system/layer_stale_test.go`. `copySource` lists with `git ls-files -z --cached --others --exclude-standard`, so a file git doesn't list yet is in the copy as it is in the checkout's keys, and its comment says so.

- [ ] **Step 3: `TestLayerRestore`.** `keptAt(t, cluster.Clustered)`, `env start` exits 0, since the restore's bound is for a running cluster as today. Steps `restore`, `harness`, `lost`. `lost` is new and holds the check that moves here from `TestLoseANode`:

```go
func (c *restoreTest) lost(t *testing.T) {
	err := fault.Kill(t.Context(), open(t, c.name), "node-1")
	if err != nil {
		t.Fatalf("fault.Kill of node-1: %v", err)
	}

	c.requireLost(t, "node-1")
	c.requireCode(t, 0, "env", "snapshot", "restore", "clustered")

	value, ok := projectConfig(t, c.name)["user.virga.lost"]
	if ok {
		t.Fatalf("after the restore user.virga.lost is %q, want it gone", value)
	}
}
```

- [ ] **Step 4: `TestLayerNamed`.** `keptAt(t, cluster.Clustered)`, `env start` exits 0, then the body of `named` with `mineByTest`. The `harness` subtest inside `mineByTest` keeps its three `t.Setenv` lines and calls `harness.Start` directly. `keptAt` there would delete the command line's `mine` before the test's replaces it.

- [ ] **Step 5: `TestClusterPowerOffAndOn`.** `keptAt(t, cluster.Clustered)`, `env start` exits 0. Steps `probe`, which is `startProbe(t, keptName, "node-2")`, then `stop`, `timeout`, `start`.

- [ ] **Step 6: Run the six, then with a file git doesn't list.**

Run: `just system -run '^(TestLayer|TestClusterPowerOffAndOn$)'`
Expected: 6 tests PASS in about 25 minutes, with `layer clustered: building` 3 times, once for `sys-kept`, which Task 3's last step deleted, and twice in `TestLayerCreateAndRebuild`. Afterwards `incus list virga: --project virga-sys-kept -f csv -c s | sort -u` prints `STOPPED` alone, since a run that passed stopped what its last test left running.

```bash
printf 'package cluster\n\n// A file git does not list yet.\n' > cluster/zz_unlisted.go
just system -run '^TestLayer(StaleAndReused|OutsideItsSource)$' 2>&1 | grep -c 'layer clustered: building'   # 1
just system -run '^TestLayer(StaleAndReused|OutsideItsSource)$' 2>&1 | grep -c 'layer clustered: building'   # 0
rm cluster/zz_unlisted.go
just system -run '^TestLayerOutsideItsSource$' 2>&1 | grep -c 'layer clustered: building'                    # 1, back on the checkout's key
```

The first count is 1 because the file changed `clustered`'s key. The second is 0 because the copy and the checkout agree on it. A 1 or a 2 there means they build over each other, each run. The three builds take about 12 minutes.

- [ ] **Step 7: `just fmt`, `just check`, `just test`, then commit.**

```bash
git add test/system && git commit -m "tests: Split TestLayers into tests that stand alone"
```

### Task 5: `TestLoseANode` becomes four tests

**Files:**
- Rename: `test/system/lose_test.go` to `cluster_remove_test.go`, with `git mv`

**Interfaces:**
- Consumes: `keptAt`, `kept`, `onEnv` from Task 3.
- Produces: the four tests of the table "Every check of `TestLoseANode`". `loseTest` becomes `removeTest`, with `onEnv` embedded and the fields `c`, `probe` and `own`. `runSteps`, `step`, `lose`, `notMember`, `recorder`, `recording`, `printed`, `removeNode1` and `personDeadline` stay in this file.

- [ ] **Step 1: `TestClusterRemoveAndRejoin`.** `keptAt(t, cluster.Clustered)`, `l.c = harness.Start(t, l.setup, cluster.Clustered, nil)`, then the nine steps of `plan` with `runSteps`, `named` last.

- [ ] **Step 2: `TestClusterRemoveByCommand`.** `keptAt`, then the body of `command`.

- [ ] **Step 3: `TestClusterRemoveByHand`.** `keptAt`, then the body of `byHand` without its first check, the one of `user.virga.lost`, which `TestLayerRestore` makes.

- [ ] **Step 4: `TestClusterStartLeavesALostNodeDown`.** `keptAt`, the `lost` step the table describes, as a `t.Run`, then the body of `envStart`.

- [ ] **Step 5: Run the four.**

Run: `just system -run '^TestCluster(Remove|StartLeaves)'`
Expected: 4 tests PASS in about 20 minutes, with no `: building` in the output, since Task 4 left both layers current.

- [ ] **Step 6: Run what an earlier test's leftovers could break.**

```bash
just system -run '^TestClusterRemoveByCommand$'      # leaves node-1 lost and the machines stopped by the run's end
just system -run '^TestLayerNamed$'                  # PASS on what it left
just system -run '^TestClusterRemoveAndRejoin$'      # leaves the named layer rejoined
just system -run '^TestClusterRemoveAndRejoin$'      # PASS, takes rejoined again with the same key
```

Expected: four PASS. A failure of the fourth with a snapshot that exists already means `keptAt` didn't delete the named layer.

- [ ] **Step 7: `just fmt`, `just check`, `just test`, then commit.**

```bash
git add test/system && git commit -m "tests: Split TestLoseANode into tests that stand alone"
```

### Task 6: `just system <area>` and the lint on names

**Files:**
- Modify: `justfile`
- Create: `test/lint/system-test-names.sh`

**Interfaces:**
- Produces: `just system [area] [go test's arguments]`, and a script `just check` runs with the others of `test/lint/`.

- [ ] **Step 1: The recipe.** One list, a variable at the top of the justfile, which the lint reads too:

```just
system_areas := "host env install layer cluster update adapter ci"

# Static, since the probe packs the test binary into its image.
[arg('args', help='An area, then what go test takes, e.g. cluster -run TestClusterBootstrap')]
[doc('run the system tests, all of them or one area (needs KVM, swtpm and the `virga` Incus remote)')]
[positional-arguments]
system *args: (onpath 'go')
    #!/usr/bin/env bash
    set -euo pipefail
    run=()
    if [ $# -gt 0 ] && [ "${1#-}" = "$1" ]; then
      case " {{ system_areas }} " in
        *" $1 "*) run=(-run "^Test(?i:$1)[A-Z]") ;;
        *) echo "no area $1, only: {{ system_areas }}" >&2; exit 2 ;;
      esac
      shift
    fi
    CGO_ENABLED=0 go test -tags system -count=1 -p 1 -timeout 150m -v "${run[@]}" "$@" ./test/system/...
```

A later `-run` among the arguments replaces the area's, as go test takes the last.

- [ ] **Step 2: The lint.** `test/lint/system-test-names.sh` reads the list from the justfile's `system_areas` line and fails, naming the file and the function, for every `func Test` of `test/system/*_test.go` but `TestMain` whose name isn't `Test`, an area in any case, then an upper-case letter. It fails too when the line isn't found. Shell as the others there, and `shellcheck` passes on it.

- [ ] **Step 3: See the lint fail and pass.**

```bash
sed -i 's/^func TestHostPoolIsBtrfs/func TestPoolIsBtrfs/' test/system/host_test.go
test/lint/system-test-names.sh; echo $?        # names TestPoolIsBtrfs, 1
git checkout test/system/host_test.go
test/lint/system-test-names.sh; echo $?        # 0
```

- [ ] **Step 4: See the recipe choose.**

```bash
just system nosuch; echo $?                                          # "no area nosuch, only: host env ...", 2
just system host 2>&1 | grep -c '^--- PASS'                           # 5
just system ci 2>&1 | grep '^--- '                                    # TestCIClean alone, and not TestClusterBootstrap
just system host -run '^TestHostPoolIsBtrfs$' 2>&1 | grep -c '^--- PASS'   # 1
```

`just system ci` deletes `sys-kept`, which Task 9 builds again.

- [ ] **Step 5: `just check`, `just test`, then commit.**

```bash
git add justfile test/lint && git commit -m "tools: Run one area of the system tests"
```

### Task 7: The full run on a push to `main`

**Files:**
- Create: `.forgejo/workflows/full-run.yml`
- Modify: `.forgejo/workflows/nightly.yml`, `test-release.yml`, the comment on the group

- [ ] **Step 1: Write the workflow.** `name: Full run`, the trigger below, the concurrency group `system-tests` with `cancel-in-progress: false`, and one job that is Test release's job, `runs-on: linux-amd64-incus`, `timeout-minutes: 170`, the same three steps with the same pinned actions. The action gets `secureboot`, `pool` and `firmware-command` from the same variables and no `release`, `channel` or `skip-passed`, so it runs on the newest stable and never skips a release that passed. The comment on the group in all three files says that every workflow that runs the system tests names it.

```yaml
on:
  push:
    branches:
      - main
    # A push that changes nothing else starts no run
    paths-ignore:
      - 'docs/**'
      - '*.md'
```

What was checked, on 2026-12-24:

  - Forgejo's documentation of the development version lists `paths-ignore` among the filters of `push`, beside `branches`, with "If multiple filters are set, the workflow will only be triggered if they all match" and, for the ignore list, "The filter triggers if all of the changed files match any of the supplied path globs". The documentation of v17.0.5 names `branches` and `paths` there and not `paths-ignore`, and neither says what `*` and `**` match.
  - The source settles both. `matchPushEvent` in `modules/actions/workflows.go` has the case `paths-ignore` at each of the tags v7.0.0, v11.0.0, v13.0.0, v15.0.0 and v17.0.0. It takes the files changed since the push's `before` commit, and the workflow is skipped only when `workflowpattern.Filter` holds, which is when every changed file matches a pattern. So a push with any other file still runs.
  - In the runner's `act/workflowpattern`, `*` compiles to `[^/]*` and `**` to `.*`. So `docs/**` is everything under `docs/` and `*.md` the markdown files of the repository's root alone, `README.md`, `AGENTS.md` and `CONTRIBUTING.md` today. A `README.md` under `examples/` starts a run.
  - Read in the same function and not tried: when the forge can't list the changed files it logs an error and starts no run.

  Which version the forge runs wasn't read, its API gave a 404 to a request without a login. If it is older than v7.0.0, stop and say so.

- [ ] **Step 2: `just check`.** It runs `test/lint/workflow-inputs.sh` on the new file. Expected: pass.

- [ ] **Step 3: Commit.** Nothing goes to `main` ahead of the branch. The merge is the first push that has the file, and it changes more than docs, so the merge starts the first Full run. The filter can't be shown on the branch. The first push of docs alone to `main` after the merge shows it, and section 10.2 says that it wasn't shown until then.

```bash
git add .forgejo && git commit -m "ci: Run the system tests on a push to main"
```

### Task 8: `docs/TESTING.md`, and SPEC.md and AGENTS.md follow

**Files:**
- Create: `docs/TESTING.md`
- Modify: `AGENTS.md`, `docs/SPEC.md` sections 3.3, 10.2, 13 and 14, and every line that cites a renamed test

- [ ] **Step 1: Write `docs/TESTING.md`.** Its first lines say that it is how Virga's tests are run and written and that it isn't part of the specification. Its sections, in order:
  - **What a branch runs.** `just check`, `just test`, and `just system <area>` for each area it touches. A change to a module touches the areas of the table's last column. A change to any other package of section 5.1 is a change to the engine and touches every area. A plan's proof names the areas it ran, each with its time.
  - **Where the full run happens.** On the runner after a merge, by the Full run workflow, on the stable channel. A push that changes only `docs/` and the root's markdown files starts none. Nightly stays on the daily channel, and Test release is started by hand for a branch. A full run takes the runner for more than an hour, so nobody starts one per commit.
  - **The areas.** The table below, with the times Task 9 measures.
  - **Running them.** `just system`, `just system <area>`, go test's arguments after the area, `-failfast` to keep a failed test's environment for a look, what a run needs, the variables `VIRGA_RELEASE`, `VIRGA_CHANNEL`, `VIRGA_POOL`, `VIRGA_SECUREBOOT` and `VIRGA_RECORD`, and the logs under `$TMPDIR/virga-system/state`. These come from section 10.2's paragraphs on phases 1 to 8.
  - **The kept environment.** Its name, what it holds, the five that delete it, decision 5, that a full run starts from nothing, that a run that passes stops its machines, that the next test restores over what a failed one left, that two runs at once on one host fail on its lock, and `go run ./cmd/virga env shell sys-kept`.
  - **Writing a system test.** A new feature gets its own test, `Test<Area><What>`, which `just check` holds it to. It starts with `keptAt(t, <layer>)` and leans on nothing another test left. Steps are for one story on one cluster, never a place to add an unrelated check. It makes its own environment with `name(t)` only when the creation, the build or the deletion is what it checks, and then it deletes it. Excessive unit tests are discouraged.
  - **Examples.** `just example <name>`, what it needs, that it is no part of `just system` or of a workflow.

| Area | Covers | Tests | Starts from | A change to these touches it |
|---|---|---|---|---|
| `host` | the pool, projects, the bridge, one machine | the 5 `TestHost…` | nothing | the engine |
| `env` | create, delete, the lock, the schema, snapshots, the CLI on one node | the 10 `TestEnv…` of today and `TestEnvCLI` | nothing, `TestEnvCLI` and `TestEnvCreateRace` install one node | the engine |
| `install` | an install, media, the pin, Secure Boot, upstream's index | the 5 `TestInstall…` | nothing, one node each | `incusos`, the engine |
| `layer` | create at a layer, rebuild on another release, restore, stale and reused, outside the source, named layers | the 5 `TestLayer…` | the kept `clustered`. `TestLayerCreateAndRebuild` builds its own twice, since it asserts both builds and the deletion. | the engine |
| `cluster` | bootstrap, join, power-off and power-on, a lost node removed three ways and rejoined | the 6 `TestCluster…` | the kept `clustered`. `TestClusterBootstrap` creates its own, since it asserts that three installs run at once. | `cluster`, the engine |
| `update` | an update from the previous stable, detached, a reinstall after it, a reboot | `TestUpdateFromThePreviousStable` | its own, on the older release with `test/hooked` | `incusos`, the engine |
| `adapter` | the launcher, `virga init`, `virga test` | `TestAdapterInitAndTest` | its own, by its scenario | `adapter`, `cmd/virga` |
| `ci` | `test/ci clean` | `TestCIClean` | nothing. It deletes the kept environment. | `test/ci`, `test/pick`, `.forgejo/` |

`linstor`, `ovn` and `tofu` have no area. Their proof is an example.

- [ ] **Step 2: `AGENTS.md`.** The section "Testing / validation" keeps three lines: the one on `CONTRIBUTING.md`, the one on the remote and the one on `--cluster`. A new first line points to `docs/TESTING.md` for how tests are run and written, to be read before running or writing one. Every other line of the section goes, its content being in TESTING.md, and the line that asks for existing system tests to be extended goes without a successor.

- [ ] **Step 3: What moves out of section 10.2.** These leave SPEC.md for TESTING.md's table and its "Running them":
  - the sentence that the paragraphs below name the releases of a default run,
  - the paragraphs on phases 1 to 8, from "Phase 1's system tests run one node at a time" to the bullet on `TestUpdate`'s `reinstall` step,
  - the paragraph on how long `just system` takes.

  These stay: the table of kinds, the paragraph on 202612182214, what `test/pick` decides, the driver of `just example`, the build tag, and "In CI". In their place section 10.2 gets one paragraph that names `docs/TESTING.md`, and a short part "Areas and the kept environment" with the contract: the name pattern and the lint, `just system <area>`, `sys-kept` and its key, the five that delete it, and that a run with none of `-run`, `-skip` and `-list` is a full run.

- [ ] **Step 4: What changes in what stays.**
  - The table of kinds: system tests run by `just system`, by area on a branch, in full on the runner.
  - The bullet that `TestLoseANode` and `TestAdapter`'s scenario leave the release to `harness.Start` names `TestAdapterInitAndTest`'s scenario alone. The tests on the kept environment name the release `test/pick` gives.
  - "Every roadmap phase is proven by a run on a workstation" becomes: by the areas it touches, on the workstation, or by an example, and the full run follows the merge.
  - "In CI": three workflows, a row for Full run, started by a push to `main` that changes more than `docs/` and the root's markdown files, on the newest stable, with what Task 7 checked of the filter and that the skip wasn't shown yet. Test release and Nightly still don't run on a push. The Full run's file needs no earlier push, the merge that brings it starts it. The bullet on `clean`: a test that makes its own environment deletes it, the kept one outlasts the run, and the next run's `clean` deletes it.
  - Section 3.3 and every other line that says "section 10.2" for something that moved names `docs/TESTING.md`. Find them with `grep -n 'section 10\.2' docs/SPEC.md`, 20 lines today.
  - `test/ci/main.go:57` cites section 10.2 for the CI's chores, which stay there. No change.

- [ ] **Step 5: Section 13.** The entry "Layers shared between the tests of one run" says what phase 9d built, one environment, one test after another, and what still builds its own, with the table's reasons brought to the new names. The clone stays as it is described. One new line, as "What isn't built" has it: a merge during a run while a nightly waits in the same group, what one waiting run a group would do to that night's daily build, what Forgejo's documentation says and doesn't, and that it wasn't tried and is looked at the first time it happens. Phase 10's Delivers in section 14 gets `TestUpdateFromThePreviousStable` from the kept environment, with its 4 of 11 minutes and what stands in the way.

- [ ] **Step 6: The citations, by decision 11.** For each old name, `grep -n '\bTestName\b' docs/SPEC.md`. A line that says which test or step holds a claim gets the new test and step from the tables of this plan. A sentence with a commit, a date or the whole test's seconds keeps the old name. Then:

```bash
grep -rhoE '^func (Test[A-Za-z0-9_]+)' --include='*_test.go' . | sed 's/func //' | sort -u > /tmp/funcs
grep -ohE '`Test[A-Za-z0-9_]+' docs/SPEC.md docs/TESTING.md | tr -d '`' | sort -u | comm -23 - /tmp/funcs
```

Expected: `TestCheckNewest` and `TestClusterForms`, which the list has today, and old names only. For each old name printed, every line of `grep -n` on it is a record of a run.

- [ ] **Step 7: `just check`, then commit.**

```bash
git add docs/TESTING.md docs/SPEC.md && git commit -m "docs: Say how tests are run and written in TESTING.md"
git add AGENTS.md && git commit -m "docs: Point AGENTS.md to TESTING.md"
```

### Task 9: The proof

**Files:**
- Modify: `docs/TESTING.md` (the times), `docs/SPEC.md` section 14 "Phase 9d" (**Proven by**)

- [ ] **Step 1: The remote holds nothing of anyone's.**

Run: `incus project list virga: -f csv -c n | grep '^virga-'`
Expected: nothing, or `virga-sys-kept` alone. Any other environment makes `TestCIClean` skip, so stop and say which.

- [ ] **Step 2: The suite has the 35 tests.**

Run: `CGO_ENABLED=0 go test -tags system -list '.*' ./test/system/ | grep '^Test' | sort`
Expected: the 35 names of "The new names", no `TestLayers`, no `TestLoseANode`.

- [ ] **Step 3: Build the kept environment, then each area alone, timed.**

```bash
just system -run '^TestLayerOutsideItsSource$'      # builds installed and clustered of sys-kept
for a in host env install layer cluster update adapter; do
  /usr/bin/time -f "$a %e s" just system "$a" > "/tmp/area-$a.log" 2>&1 || echo "$a FAILED"
  grep -E '^(--- |ok|FAIL)' "/tmp/area-$a.log" | cut -c1-120; grep -c 'layer clustered: building' "/tmp/area-$a.log"
done
/usr/bin/time -f "ci %e s" just system ci > /tmp/area-ci.log 2>&1; grep -E '^(--- |ok|FAIL)' /tmp/area-ci.log
```

Expected: every test PASS but `TestInstallDetectsSecureBoot`, which skips where `VIRGA_SECUREBOOT` isn't true. The count of `layer clustered: building` is 2 for `layer`, both in `TestLayerCreateAndRebuild`, 1 for `update`, 1 for `adapter` and 0 for every other. One more in an area's log is a build of `sys-kept`, which means a test changed a key or a prune took a current layer. `ci` runs last, since it deletes `sys-kept`. Expected times, to be replaced by the measured ones: `host` under 1 minute, `env` 8, `install` 8, `layer` 15, `cluster` 25, `update` 11, `adapter` 5, `ci` seconds.

- [ ] **Step 4: One full run.**

Run: `/usr/bin/time -f "full %e s" just system > /tmp/full.log 2>&1; grep -cE '^--- PASS' /tmp/full.log; grep -E '^--- (FAIL|SKIP)|^(ok|FAIL)' /tmp/full.log`
Expected: 35 top-level results, all PASS but the one skip of Step 3, and `TestCIClean` among the PASS. `sys-kept` is created once: `grep -c 'layer clustered: building' /tmp/full.log` gives 5, one for `sys-kept`, two for `TestLayerCreateAndRebuild` and one each for the update and the adapter's scenario. A sixth means the detached update or another process deleted `sys-kept` midway, Review Focus. `grep -c 'remedy ' /tmp/full.log` is noted as phase 9c noted it.

- [ ] **Step 5: Every check was made.** Go down both tables of this plan. For each row, the named test, and the step where it names one, has a `--- PASS` line in `/tmp/full.log`. As an aid, the failure texts that were removed and not added again:

```bash
git diff main --no-renames -- test/system | grep -E '^[-+].*t\.Fatalf?\(' | sed -E 's/^([-+])[^"]*("[^"]*").*/\1 \2/' | sort -k2 | uniq -f1 -u | grep '^-'
```

Expected: nothing, or texts that differ from an added one by a test's or a file's name alone. Read each line it prints against the tables.

- [ ] **Step 6: Write the times and the proof.** TESTING.md's table gets a column with each area's measured time. Section 14's entry gets **Proven by:** the commit, each area's time on the kept environment, the full run's test count and seconds, how often `installed` and `clustered` were built in it, and the skip.

- [ ] **Step 7: `just check`, then commit.**

```bash
git add docs && git commit -m "docs: Give phase 9d's runs and the areas' times"
```
