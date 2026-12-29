# A Pool That Differs From Node to Node, Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A topology describes a cluster where one node holds a pool's drives and the others have the pool as a volume in IncusOS's `local`, a pool can be left to the repository's code, and a join answers for every pool with the right source.

**Architecture:** A pool of the cluster section gets `in_local`, `local_quota` and `created_by`. One exported method of `cluster.Settings` gives the source of a pool on a node, and bootstrap, the join and a new check use it. The model keeps each pool's `source` on each member, so the join can answer for a pool that the section lacks and `cluster.Healthy` can compare the sources with the topology.

**Tech Stack:** Go 1.26, the Incus and incus-osd API packages, `units` of `github.com/lxc/incus/v7/shared/units` for sizes. No new dependency.

**Spec:** `docs/superpowers/specs/2026-12-29-phase-12-a-running-cluster-design.md`, the section "Phase 12a: a pool differs from node to node". Read it before any task.

## Global Constraints

- `just check` and `just test` pass on every commit. Commits follow `CONTRIBUTING.md`: one for each package, `<package>: Change XYZ`.
- Code comments are one line. A doc comment on an exported name of `cluster` or `incusos` is documentation, wrapped at 80 columns and written with the `/simple-english` skill. No semicolons in prose.
- `docs/*.md` are written with the `/simple-english` skill.
- The two names are fixed: the source is `<pool>/incus` on a node with drives and `local/<pool>` on a node in `in_local`. No key changes either.
- `driver` is required on every pool and must be `zfs`, with `created_by: code` too.
- The linstor section gets none of the three keys. `seam.Facts` doesn't change.
- A pool without the new keys plans as it does today: the same gates, steps, waits, names and texts.
- Every incus command names the remote `virga:`. Nothing runs against a real cluster, and no command gets `--cluster`.
- No Go file changes while `just test system` runs. Make sure that the host has free memory right before a heavy run.
- No tag is created, moved or pushed. Nothing is pushed without the user's word.

## Decisions this plan makes

The design leaves these to the plan.

- **The check is `cluster.PoolSources`,** a `model.Check`. `cluster.Healthy` runs it. It is no named check of its own in `Checks()`, so `virga status` has one line for the cluster as before.
- **What the check says.** A source that differs: `pool data has the source local/dta on node-2, and the topology gives it local/data there`. A pool that was read without a source: `pool data on node-2 has no source in the model`. A topology whose section isn't valid fails the check with the section's error. A topology without the section, and a model without a topology, pass.
- **A member whose pool wasn't read.** `PoolSources` passes over it, since `Healthy` reports it already with `pool data on node-2 wasn't read: <why>`. For a member that is `Online`, the join's gate refuses it with the same text. The gate passes over a member that isn't `Online`.
- **A join goes by the pools that the cluster has,** in its answer, in its wait `<node> is online with its pools` and in its postcondition `every pool is created on <node>`. So a join while a pool is `Pending` on every member goes through, and the repository's code defines the pool on the new member with its next apply. `PoolsCreatedOn` as an exported check and `Healthy` keep their meaning, and such a pool can still fail them.
- **The cluster has a pool** if the model has the pool and, among its entries that were read, at least one isn't `Pending`. It also has the pool when no entry was read. Incus asks a joining member for nothing of a pending pool, `clusterPutJoin` in `cmd/incusd/api_cluster.go` at 7.8.0.
- **Two pools with one source on a node.** If the source that the join sends for a pool outside the section is the source of a pool of the section on the joining node, the join's gate refuses: `pool local has the source local/incus, which is where the topology puts pool incus on node-3. Give one of them another name`. The gate `topology` can't know a pool outside the section, so it says nothing.
- **A volume in `local` that still holds an earlier pool.** Nothing new. The volume step is done, since the volume is there, and Incus refuses the join with `Provided ZFS pool (or dataset) isn't empty`. A node that was removed and not reinstalled is refused before that by the gate `node <node> can join`, because its Incus is still clustered. The cluster design says how to delete the volume.
- **The name of a pool with `in_local`** must be one that ZFS takes for a volume: a letter, then letters, digits, `_`, `.`, `:` or `-`. A pool without `in_local` keeps today's rule.
- **The area's package is `test/system/cluster/storage`,** with `TestClusterStorageNode`. It makes an environment of its own, as `TestUpdateFromThePreviousStable` does, and keeps no layer. The kept environment stays the reference topology.
- **A quota is sent in bytes and printed as a size,** in the largest of the units B, KiB, MiB, GiB, TiB, PiB and EiB that divides it with nothing left over. So the text is exact and the topology's parser reads it back as the same number. `2GiB` prints as `2GiB`, 1.5 GiB as `1536MiB`, `20GB` as `19531250KiB`, and 2147483649 as `2147483649B`.

## Review Focus

- A model that an earlier Virga recorded has no `source`. `PoolSources` must say so and not compare `""` with the topology in silence. Test in Task 7.
- The cluster's pools weren't read at a join that isn't part of a bootstrap. The gate must refuse with the reason, and the join must not go on with an empty answer. Test in Task 5.
- `local_quota` with a value that parses and makes no sense: `0`, `-1GiB`, an empty string in the YAML. Each is refused by the gate `topology`. Test in Task 2.
- The founder is in `in_local`, and a pool has no drives at all. Bootstrap creates the Incus pool on the founder with `local/<pool>`. Test in Task 3.
- `--wipe node-2:data` for a node that has `data` as a drive of the topology and the pool in `local`. It is refused with today's text, and no wipe step is planned. Test in Task 3.

---

### Task 1: A volume in a pool that the node has

**Files:** Modify `incusos/storage.go`, `incusos/storage_test.go`.

**Produces:** `PoolSpec.Quota int64`, the quota of the volume in bytes, 0 for none. A `PoolSpec` with no `Drives` names a pool that the node has already. For such a spec `StorageGates` adds the gate `pool <node>:<pool>`, one time for each pool name however many specs name it, and `StorageSteps` adds the volume step alone. The unexported `volume` body gets `Quota int64` with `json:"quota,omitempty"`.

- [ ] **Step 1:** `TestStorageStepsOfAVolumeInAPoolTheNodeHas`, on `three-installed.json` with `PoolSpec{Name: "local", Volume: "data", Quota: 2147483648}` for `node-2`. The plan has the gate `pool node-2:local` and one step, `create volume local/data on node-2`, and no step `create pool local on node-2`. The step says `create the volume data for the use incus in node-2's pool local, with a quota of 2GiB, with POST /1.0/system/storage/:create-volume`. With the quotas 1610612736, 20000000000 and 2147483649 the clause is `with a quota of 1536MiB`, `19531250KiB` and `2147483649B`. Its request body is `{"pool":"local","name":"data","use":"incus","quota":2147483648}`. Without a quota the text has no clause on it and the body has no `quota`. On a model whose node has no pool `local` the gate refuses with `node-2 has no pool local`. On a model whose `local` lists the volume `data` the step is done.
- [ ] **Step 2:** `go test ./incusos -run TestStorageStepsOfAVolumeInAPoolTheNodeHas`, expect a build failure.
- [ ] **Step 3:** Implement. A spec with drives plans as before, and `TestStorageSteps` stays as it is. Update the doc comments of `PoolSpec`, `StorageGates` and `StorageSteps`.
- [ ] **Step 4:** `go test ./incusos`, expect ok.
- [ ] **Step 5:** `just check && just test`, commit `incusos: Create a volume with a quota in a pool that the node has`.

### Task 2: The three keys of a pool

**Files:** Modify `cluster/settings.go`, `cluster/settings_test.go`.

**Consumes:** `incusos.PoolSpec.Quota` and the spec without drives, from Task 1.

**Produces:**

- `PoolSettings.InLocal []string` as `in_local`, `PoolSettings.LocalQuota string` as `local_quota`, `PoolSettings.CreatedBy string` as `created_by`, each with `omitempty`.
- `const CreatedByCode = "code"`.
- `func (s Settings) Source(pool, node string) (source string, ok bool)`. If the section has no such pool, `ok` is false. The source is `local/<pool>` for a node in `InLocal` and `<pool>/incus` for any other node.
- `PoolSpecs` returns, for a node in `InLocal`, `incusos.PoolSpec{Name: "local", Volume: <pool>, Quota: <bytes>}` in the pool's place, with no `Type` and no `Drives`.

- [ ] **Step 1:** Extend `TestSettingsOf` with a section that has all three keys, and with these refusals, each after `topology <name>: the section of module cluster: `:
  - `pool local has the name of IncusOS's own pool`
  - `pool data has node-9 in in_local, which isn't a node of the topology`
  - `pool data has node-2 in in_local twice`
  - `pool data has local_quota and no node in in_local`
  - `pool data has local_quota "big", which isn't a size such as 20GiB`
  - `pool data has local_quota "0", and a quota is above zero`, and the same for `"-1GiB"`
  - `pool data has created_by "virga", and the only value is code`
  - `pool my_pool! has in_local, and its name isn't one that ZFS takes for a volume: a letter, then letters, digits, "_", ".", ":" or "-"`
  - `pool data is on drive data, which node node-3 lacks`, for a node that `in_local` doesn't list. A node in `in_local` that lacks the drive is accepted.
  - `pool data has no drives`, for a pool whose `in_local` doesn't list every node. A pool with no drives whose `in_local` lists every node is accepted.
- [ ] **Step 2:** `TestSource`: with `data` on `drives: [data]` and `in_local: [node-2, node-3]`, `Source("data", "node-1")` is `"data/incus", true`, `Source("data", "node-2")` is `"local/data", true`, and `Source("bulk", "node-1")` is `"", false`.
- [ ] **Step 3:** Extend `TestPoolSpecs`: for `node-2` the spec is `{Name: "local", Volume: "data", Quota: 2147483648}` with `local_quota: 2GiB`, and for `node-1` it is today's spec.
- [ ] **Step 4:** `go test ./cluster -run 'TestSettingsOf|TestSource|TestPoolSpecs'`, expect a build failure.
- [ ] **Step 5:** Implement, with `units.ParseByteSizeString` for the quota. Write the doc comments of the three fields, of `CreatedByCode` and of `Source`, and update those of `Settings`, `PoolSettings`, `SettingsOf` and `PoolSpecs`.
- [ ] **Step 6:** `go test ./cluster ./linstor`, expect ok. linstor builds its IncusOS pool through `PoolSettings` and must plan as before.
- [ ] **Step 7:** `just check && just test`, commit `cluster: Let a pool be in local on some nodes and be left to the code`.

### Task 3: Bootstrap and the join go by the section

**Files:** Modify `cluster/bootstrap.go`, `cluster/join.go`, `cluster/bootstrap_test.go`, `cluster/join_test.go`.

**Consumes:** `Settings.Source`, `PoolSettings.CreatedBy`, `PoolSettings.InLocal`, from Task 2.

**Produces:** `joinEntries` takes the pools that the join answers for, `func joinEntries(p *plan.Plan, c *model.Cluster, s scope, a JoinArgs, members []string, answered []PoolSettings)`. The unexported `source(pool)` goes, and every caller uses `Settings.Source`. `func clusterHas(c *model.Cluster, pool string) bool`, which is the rule of the decisions above.

The tests use this section on the three nodes of `three-installed.json`, `node-1` first:

```yaml
pools:
  - {name: data, driver: zfs, drives: [data], in_local: [node-2, node-3], local_quota: 2GiB}
  - {name: bulk, driver: zfs, in_local: [node-1, node-2, node-3], created_by: code}
```

- [ ] **Step 1:** `TestBootstrapPlanOfPoolsThatDiffer`. The plan has `create pool data on node-1` and `create volume data/incus on node-1`, and `create volume local/bulk on node-1`. It has `create volume local/data on node-2`, `create volume local/bulk on node-2`, and the same two for `node-3`. It has the step `create pool data`, which says `create the Incus pool data, zfs on node-1's data/incus, with POST /1.0/storage-pools`, and no step `create pool bulk`. It has no gate `drive node-2:data`. The member config of the join of `node-2` is one key, `storage-pool` `data` `source` `local/data`. Read it as `TestJoinSendsAModulesMemberConfig` does.
- [ ] **Step 2:** `TestBootstrapOnAFounderInLocal`. With `--founder node-2` the step `create pool data` says `zfs on node-2's local/data`, and its request has the source `local/data`.
- [ ] **Step 3:** `TestJoinAnswersForThePoolsTheClusterHas`, on `clustered.json` with the section above and the node `node-3` taken out of the members. With `bulk` not in the model's pools, the join sends `data` with `local/data` alone. With `bulk` in them as `Created` on `node-1` and `node-2`, it sends both, `bulk` with `local/bulk`. With `bulk` as `Pending` on both, it sends `data` alone.
- [ ] **Step 4:** `TestWipeOfADriveOnANodeInLocal`. `--wipe node-2:data` is refused with `--wipe node-2:data names drive data, which no pool of topology <name> has on node-2`. `--wipe node-1:data` is accepted.
- [ ] **Step 5:** Run the four, expect failures.
- [ ] **Step 6:** Implement. `planBootstrap` skips `poolStep` for a pool with `CreatedByCode` and passes the pools without it to `joinEntries`. `planJoin` passes the section's pools for which `clusterHas` holds. `pooledDrives` leaves out the drives of a pool on a node that the pool has in `InLocal`.
- [ ] **Step 7:** `go test ./cluster ./linstor ./ovn`, expect ok.
- [ ] **Step 8:** `just check && just test`, commit `cluster: Create and join each pool on the storage its node has`.

### Task 4: The model keeps each pool's source

**Files:** Modify `cluster/state.go`, `cluster/module.go`, `cluster/module_test.go`.

**Produces:** `Pool.Source string` with `json:"source,omitempty"`, the `source` of the pool's config on the member. It is `""` for a pool that wasn't read. `readPool` sets it from `pool.Config["source"]`.

- [ ] **Step 1:** Extend the test of the module's observation of the pools in `cluster/module_test.go`: the server answers `data` for `?target=node-2` with the config `{"source": "local/data"}`, and the model has `Pools["data"]["node-2"].Source == "local/data"`. An entry that is `Unread` has no source.
- [ ] **Step 2:** Run it, expect a failure. Implement. Run `go test ./cluster`, expect ok.
- [ ] **Step 3:** `just check && just test`, commit `cluster: Keep the source of each pool on each member`.

### Task 5: The join answers for a pool that the section lacks

**Files:** Modify `cluster/join.go`, `cluster/join_test.go`.

**Consumes:** `Pool.Source` from Task 4, `clusterHas` and `joinEntries` from Task 3.

**Produces:** `func outsidePools(p *plan.Plan, c *model.Cluster, s Settings, a JoinArgs) ([]api.ClusterMemberConfigKey, error)`. It is the key `source` of each pool that the cluster has, that the section lacks and that no `MemberConfigurer` of the plan answers for, with the source that the members have. `planJoin` adds the gate `sources of the pools outside the topology`, which fails with the error of `outsidePools`, and `memberConfig` appends the keys after those of the modules. A join of bootstrap has neither, since no such pool is there.

The rule, over the members that are `Online`, the joining node left out:

- Every entry that was read has the same source: the join sends it.
- Two differ: `pool local has the source local/incus on node-1 and local/other on node-2, and the cluster section of the topology doesn't list it. Add the pool to the section, with the storage it has on each node`.
- An entry of an `Online` member wasn't read: `pool local on node-2 wasn't read: <why>`.
- No `Online` member has an entry that was read: `pool local isn't in the cluster section of the topology, and no member that is Online gave its source`.
- Every entry that was read has an empty source: `pool local isn't in the cluster section of the topology, and the members that are Online have no source for it. Add the pool to the section, or let a module answer the join for it`. The join sends no empty value and doesn't leave the pool out, because Incus then fails inside the join. A model that an earlier Virga recorded has no sources, and a resume from it ends here.
- The source is the one that `Settings.Source` gives a pool of the section on the joining node: the text of the decision above.
- The cluster's pools weren't read at all: `the cluster's pools weren't read: <why>`.

- [ ] **Step 1:** `TestJoinAnswersForAPoolOutsideTheSection`, on `clustered.json` with `node-3` taken out of the members and a pool `local` added to the model's pools. One subtest for each line of the rule, with the exact text, the line on the empty source among them: the entries of `node-1` and `node-2` are `Created` with the source `""`. Also: a member that is `Offline` with an unread entry is passed over, and the join sends `local/incus`. A pool that a `MemberConfigurer` of the plan answers for gets no second key. A pool that is `Pending` on every member gets none.
- [ ] **Step 2:** Run it, expect a failure. Implement. `go test ./cluster ./linstor`, expect ok. linstor answers for its own pool, so its join has one key for it as before.
- [ ] **Step 3:** `just check && just test`, commit `cluster: Answer a join for a pool that the topology doesn't list`.

### Task 5b: The join waits for the pools it answered for

**Files:** Modify `cluster/join.go`, `cluster/join_test.go`.

**Consumes:** `clusterHas`, from Task 3.

**Produces:** `func poolsJoinedOn(member string) model.Check`, unexported, in `cluster/join.go`. It is `PoolsCreatedOn(member)` over the pools for which `clusterHas` holds on the model that it judges, and it passes over every other pool. The wait `<node> is online with its pools` of `joinEntries` and the postcondition `every pool is created on <node>` of `planJoin` use it in place of `PoolsCreatedOn`. The exported `PoolsCreatedOn` and `Healthy` keep their meaning and their code: a pool that is `Pending` on every member still fails both.

Why: a join sends nothing for a pool that is `Pending` on every member, since Incus asks a joining member for nothing of a pending pool. The wait must agree with the join, so it waits only for the pools that the join answered for. Such a join goes through, and the repository's code defines the pool on the new member with its next apply.

- [ ] **Step 1:** `TestJoinPassesOverAPoolThatIsPendingEverywhere`, on `clustered.json` with `node-3` taken out of the members, as `TestJoinAnswersForThePoolsTheClusterHas` builds its model, and a pool `bulk` of the section with `created_by: code` that is `Pending` on `node-1` and `node-2`:
  - The join's member config has no key for `bulk`.
  - On a model where `node-3` is `Online`, `data` is `Created` on `node-3`, and `bulk` is `Pending` on all three members, the check of the wait `node-3 is online with its pools` holds, and the postcondition `every pool is created on node-3` holds.
  - On the same model `PoolsCreatedOn("node-3")` fails with `pool bulk is Pending on node-3`, and `Healthy` fails.
  - With `bulk` as `Created` on `node-1` and `node-2` and `Pending` on `node-3`, the wait's check fails with `pool bulk is Pending on node-3`.
  - With `data` as `Pending` on `node-3` and `Created` on the others, the wait's check fails with `pool data is Pending on node-3`.
  - With the cluster's pools unread (`PoolsUnread` set), the wait's check fails with `the cluster's pools weren't read: <why>`, as `PoolsCreatedOn` does.
- [ ] **Step 2:** `clusterHas` goes by the entries that were read: it holds when at least one of them isn't `Pending`, and when none was read. Its cases in `cluster/join_test.go` get one more: `Pending` on the members that were read and unread on another doesn't hold. In `TestJoinAnswersForAPoolOutsideTheSection`, a pool outside the section that is `Pending` on the `Online` members and unread on an `Offline` one gets no key and no refusal.
- [ ] **Step 3:** The refusal for sources that differ says `no source` and `none` for an empty one. Subtests with the whole texts: `pool local has no source on node-1 and local/incus on node-2, and the cluster section of the topology doesn't list it. Add the pool to the section, with the storage it has on each node`, and `pool local has the source local/incus on node-1 and none on node-2, and the cluster section of the topology doesn't list it. Add the pool to the section, with the storage it has on each node`.
- [ ] **Step 4:** Run them, expect failures.
- [ ] **Step 5:** Implement. A join of bootstrap goes through `joinEntries` too, so its wait changes the same way. The doc comment of `Join` says what the join sends for the pools: the topology's source for a pool of the section that the cluster has, each module's keys, and the members' source for a pool that the section lacks.
- [ ] **Step 6:** `go test ./cluster ./linstor ./ovn`, expect ok.
- [ ] **Step 7:** `just check && just test`, commit `cluster: Wait at a join for the pools it answered for`.

### Task 6: The recorded models, again

**Files:** Modify `test/models/*.json`.

Task 7 makes `cluster.Healthy` fail on a model without sources, so the committed models are recorded again first. This run is also the proof that Tasks 1 to 5b changed nothing for the reference topology.

- [ ] **Step 1:** Ask the user before this step. `just test system ci` deletes the kept environments of the host. Then record as `docs/TESTING.md` says under `VIRGA_RECORD`: `just test system ci`, then the two `VIRGA_RECORD=$PWD/test/models` runs. Make sure of free memory first, and change no Go file during the runs.
- [ ] **Step 2:** Record `linstor.json` and `ovn.json` with `VIRGA_RECORD=$PWD/test/models just test example cluster-linstor` and the same for `cluster-ovn`.
- [ ] **Step 3:** Make sure that every pool entry that was read has a `source` in each file: `data/incus` for `data`, and the resource group for LINSTOR's pool. `lost.json` keeps an unread entry without one. Read the diff of each file for anything else that changed. If something did, say what it is in the commit's body.
- [ ] **Step 4:** `just check && just test`, commit `tests: Record the models again with the source of each pool`.

### Task 7: The check on the sources

**Files:** Modify `cluster/checks.go`, `cluster/checks_test.go`, `cluster/join.go`, `cluster/join_test.go`, `cluster/module.go` (the `Summary` and `Covers` of `cluster.healthy`), `linstor/checks_test.go`.

**Consumes:** `Pool.Source`, `Settings.Source`, `clusterHas`.

**Produces:** `var PoolSources model.Check`, as the decisions above say. `Healthy` appends its error to its own. `planJoin` adds the gate `sources of the pools`, which is `PoolSources` over the members that are `Online`, and which refuses an unread entry of such a member.

- [ ] **Step 1:** `TestPoolSources`, on `clustered.json` with the reference topology:
  - As recorded it passes, and `Healthy` passes.
  - With `Pools["data"]["node-2"].Source = "local/dta"` it fails with `pool data has the source local/dta on node-2, and the topology gives it local/data there`, for a topology that has `node-2` in `in_local`. `Healthy` fails with the same text.
  - With that source set to `""` it fails with `pool data on node-2 has no source in the model`.
  - An unread entry is passed over. A pool of the section that the model lacks is passed over. A pool that the section lacks is passed over.
  - A model without a topology, and a topology without the section, pass.
  - A section that isn't valid fails with the section's error.
- [ ] **Step 2:** `TestJoinGateOnTheSources`, on `clustered.json` with `node-3` taken out. A source that differs on `node-2` refuses the join with the text above. An unread entry on `node-2`, which is `Online`, refuses with `pool data on node-2 wasn't read: <why>`. The same entry on a member that is `Offline` is passed over.
- [ ] **Step 3:** Run both, expect failures. Implement. Update the doc comment of `Healthy` and the `Summary` and `Covers` of the named check: each pool of the topology must also have, on each member, the source that the topology gives it.
- [ ] **Step 4:** `go test ./...`, expect ok. A test of another package that fails here has a model or a topology whose sources differ. Correct the test's model, and not the check.
- [ ] **Step 5:** `TestHealthyOnTheRecordedModel` in `linstor/checks_test.go`: `cluster.Healthy(bootstrapped(t))` is nil, on `linstor.json` as Task 6 recorded it. `TestChecksOnTheRecordedModel` of `ovn` asks the same of `ovn.json` already. These two are the proof that the examples' clusters pass the check, since each recorded model carries its topology.
- [ ] **Step 6:** `just check && just test`, commit `cluster: Compare the source of each pool with the topology`, then `linstor: Ask the cluster's health check on the recorded model`.

### Task 8: The area's test

**Files:** Create `test/system/cluster/storage/main_test.go`, `test/system/cluster/storage/storage_test.go`. Modify `docs/TESTING.md`.

`TestClusterStorageNode` follows `TestUpdateFromThePreviousStable` for its environment: `suite.Name(t)`, a `virga.Setup` with `suite.Modules()`, the layer `cluster.Clustered` and its topology, `t.Setenv("VIRGA_ENV", name)`, and `harness.Start(t, setup, cluster.Clustered, nil)`, which bootstraps. Its topology is the reference topology with these changes: `node-1` has the drives `data` and `bulk`, `node-2` and `node-3` have none, and the section is:

```yaml
pools:
  - {name: data, driver: zfs, drives: [data], in_local: [node-2, node-3], local_quota: 2GiB}
  - {name: bulk, driver: zfs, drives: [bulk], in_local: [node-2, node-3], created_by: code}
```

The expected sources are a table of plain text in the test, and nothing in the test calls `Settings.Source`:

| Pool | `node-1` | `node-2` | `node-3` |
|---|---|---|---|
| `data` | `data/incus` | `local/data` | `local/data` |
| `bulk` | `bulk/incus` | `local/bulk` | `local/bulk` |
| `local` | `local/incus` | `local/incus` | `local/incus` |

- [ ] **Step 1:** Write the test with `suite.RunSteps`:
  - `bootstrapped`: through the Incus API, `data` is `Created` on each member with its source of the table, as `bootstrap_test.go` reads it with `UseTarget`. The cluster's pool names have no `bulk`. Through `GET /1.0/system/storage` of each node, with `incusos.NodeClient`: `node-1` has the pool `bulk` with the volume `incus`. `node-2` and `node-3` have in `local` the volume `data` with `quota_in_bytes` 2147483648 and the volume `bulk` with the quota 0.
  - `code`: for `bulk` and then for `local`, define the pool on each member with `UseTarget(member).CreateStoragePool` and its source of the table, driver `zfs`, then create it with `CreateStoragePool` without a target, as `CreatePool` in `cluster/bootstrap.go` does for one member.
  - `healthy`: `c.Eventually(t, cluster.Healthy)` and `c.Check(t, cluster.PoolSources)`. Each of the three pools is `Created` on each member with its source of the table.
  - `lost`: `c.Kill(t, "node-3")`, wait for `cluster.MemberIs("node-3", cluster.Offline)`, `cluster.Remove` of `node-3` as `TestClusterRemoveAndRejoin` removes its node, `c.Reinstall(t, "node-3")` and `install.Ready`.
  - `rejoined`: `c.Do(t, cluster.Join.With(cluster.JoinArgs{Node: "node-3"}))`, with no `--wipe`. Then `c.Eventually(t, cluster.Healthy)`, each of the three pools is `Created` on `node-3` with its source of the table, and its volume `local/data` has the quota 2147483648 again.
- [ ] **Step 2:** Add the package to the row of `cluster` in the table of areas of `docs/TESTING.md`, and a line for the test under the tests' descriptions. The minutes come in Task 10.
- [ ] **Step 3:** `just check && just test`, which builds the test under its tag and runs none of it. Commit `tests: Prove a cluster with a storage node`.

### Task 9: The designs

**Files:** Modify `docs/superpowers/specs/2026-12-29-module-cluster-design.md`, `2026-12-29-module-incusos-design.md`, `2026-12-29-topology-design.md`, `2026-12-29-phase-12-a-running-cluster-design.md`, `docs/UPSTREAM.md`, `docs/ROADMAP.md`.

- [ ] **Step 1:** In the cluster design, bring these to the state that is built: the section with its three keys and its refusals, the model's `source`, bootstrap's pools, the member's own config with the three kinds of answer, that the join's answer, its wait and its postcondition all go by the pools that the cluster has, the two new gates of a join, `Healthy` with `PoolSources`, and the drive rule's line on a node in `in_local`. Add how a volume in `local` with an earlier pool is deleted, `POST /1.0/system/storage/:delete-volume` on the node. Say that Virga never makes Incus's pool `local`, and that code which expects it from IncusOS's defaults fails on a virtual copy. Take out the sentence that sends the reader to phase 12a for what the section can't say.
- [ ] **Step 2:** In the incusos design, the storage step for a volume in a pool that the node has, with its gate and its quota. In the topology design, one sentence that a pool can differ from node to node, with the link.
- [ ] **Step 3:** In the phase's design, put the decisions of this plan in the place of the list under "Its plan settles" of 12a.
- [ ] **Step 4:** `docs/UPSTREAM.md`: a row for the pending pool that a join isn't asked for, with `clusterPutJoin` and the way Virga notices, and the count in the introduction. In the row on a dataset source, the check exists now.
- [ ] **Step 5:** `docs/ROADMAP.md`: the row of phase 12 says that 12a is built. The item under "Further work" on a pool that is added to the section of a running cluster stays. Add one sentence to it: a join answers for such a pool with `created_by: code`, and its storage on the members that are there is still made by hand.
- [ ] **Step 6:** `just check`, commit `docs: Describe a pool that differs from node to node as built`.

### Task 10: Proof and review

- [ ] **Step 1:** With free memory checked first: `just test system cluster`, the whole area. After Task 6 only `cluster` changes, and `PoolSources` is a function of the model and the topology. The runs of Task 6 are the proof for `incusos`: its change is in the storage steps, which a bootstrap and a join run and no test of `install` does, and the test of `update` ran there. The examples ran there too, and Task 7 asks `cluster.Healthy` on their recorded models. Put the minutes of `cluster` into `docs/TESTING.md`, commit `docs: Give the time of the area cluster`.
- [ ] **Step 2:** A fresh reviewer reads the whole branch against this plan and the design. Findings are corrected in the commit that they belong to.
