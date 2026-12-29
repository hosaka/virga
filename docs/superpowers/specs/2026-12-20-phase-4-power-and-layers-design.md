# Phase 4: power and layers

**Delivers:** `virga cluster poweroff` and `poweron` with the infrastructure hook, and `virga env stop` and `start` through them. Layer keys with the code hashed, manifests, restoring by key, `--reuse-stale`, `virga env rebuild` and `virga env snapshot`. `harness.Start`, `c.Check` and `c.Eventually`. The record's line when a step begins, which a gate can read, and a real cluster that went down observed from the earlier model.

**Proven by:**
- A second start from `clustered` restores in seconds and the cluster is healthy after `poweron`. `TestLayerRestore`, its `restore` and `harness` steps. In `TestLayers` the restore took 1.45 seconds, and the `harness` step, which restores the layer and starts it with its power-on, 42.
- Editing a comment in the cluster module makes `clustered` stale and names the package. `TestLayerStaleAndReused`'s `stale` step, and `TestCodeSeesAComment`.
- `--reuse-stale` restores it anyway and says what changed. `TestLayerStaleAndReused`'s `reuse` step, and `TestRouteTo`.
- Editing a test rebuilds none of the declared layers. `TestLayerStaleAndReused`'s `tests` step, and `TestCodeIgnoresTests`.
- Another release rebuilds everything from `installed` up. `TestLayerCreateAndRebuild`'s `release` step, and `TestKeyChangesWithEachInput`.
- Three members power off one after the other with the database leader last, and power on with every member answering. `TestClusterPowerOffAndOn`'s `stop` and `start` steps, and in `cluster` `TestPowerOffPlan`, `TestPowerOnPlan`, `TestPowerHooks` and `TestPowerOnRecordedModels`. A virtual cluster has no app until the probe, so the stops and starts of apps and a resume's gates are proven on fakes: `TestStopTheApps`, `TestStartTheApps`, `TestStartPicksWhenItBegins`, `TestPowerOnStartsTheAppsOfAnOfflineMember` and `TestPowerOffGatesOnResume`. The member wait's remedy is reached and its pools are waited for, `TestPowerOnWaitStallsWhileTheHeartbeatAges` and `TestPowerOnWaitsForEveryMemberToAnswer`.
- A binary run outside its source says so for every layer, and refuses to build, a new environment before its pool is checked. `TestLayerOutsideItsSource`, and `TestUnknownCode`.
- A named layer is taken, listed and deleted, and `empty` can't be deleted. `TestLayerNamed`.
- A restore puts back what was kept and abandons the unfinished operation. `TestClusterBootstrap`, whose `founder`, `join` and `settles` steps restore `installed`. A restore by key puts back the setup's topology, `TestLayerRestore`'s `restore` step.

`TestLayers` ran on 2026-12-21 at `831cbbd`, its `create` on release 202612151427, with Incus 7.7, and its `release` step on 202612192303, with Incus 7.8.

**Settles:**
- The last member's Incus serves its IncusOS API without the database's quorum, [incusos](2026-12-29-module-incusos-design.md). In each of `TestLayers`' four power-offs the last member, the other two off, answered `POST /1.0/system/:poweroff` on its own address.
- A virtual member with no app goes off within about a minute. In the `stop` step node-1 was off 34 seconds after it was asked, node-2 51 and node-3, the database leader, 46. The 15 minutes per member are the real cluster's margin. With phase 9c's probe a power-off of three virtual members takes 82 to 89 seconds, from its first request to its last check.
- The leader remedy didn't run in any of the run's power-ons: every member came back `Online` without it. Twice every member was `Online` before node-2's pool could be read, and the member wait held only once it was.
- Restoring `clustered` on three nodes takes 1.45 seconds on a btrfs pool.
- The manifest of `clustered` is 7553 bytes.
