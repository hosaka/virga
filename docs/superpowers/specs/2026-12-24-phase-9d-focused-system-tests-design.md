# Phase 9d: focused system tests

A stage between two phases that changes how Virga's own tests are run, so that a branch proves itself with the tests of what it touched, in minutes, and the full run moves to the runner after a merge with every check still made.

**Delivers:** system test names that carry their area, `Test<Area><What>`, the areas being `host`, `env`, `install`, `layer`, `cluster`, `update`, `adapter` and `ci`. `just system <area>`, which runs one area's tests. Tests that stand alone. The kept environment `sys-kept`, from which a test that starts from a layer takes it. The Full run workflow, which runs the whole suite on the runner after a merge. `docs/TESTING.md`, which says how Virga is tested and isn't part of this specification.

A full run, one without `-run`, `-skip` or `-list`, deletes `sys-kept` before its first test and says so. `test/ci clean` deletes it on the runner before every run, `TestCIClean` deletes it before it runs `clean`, the engine deletes it when `empty` is stale, and a developer deletes it with `go run ./cmd/virga env delete sys-kept`. One run at a time uses it. The first to claim it holds it until that run ends, and meanwhile any other fails when it comes to use it.

`TestLayerCreateAndRebuild` starts its environment, on the older release, with `VIRGA_RELEASE` unset in its `harness` step. The layer has to be restored on the environment's own release, which `TestLayerRestore` can't show in a run that names no release, since the kept environment is on the channel's newest then.

The reason is the 70.5 minutes of the full run at `64764bf`, 4233 seconds:

- `TestLoseANode` took 18.4 minutes, `TestLayers` 16.8 and `TestUpdate` 11.2.
- `TestBootstrap` and `TestAdapter` took 4.9 minutes each, `TestCLI` 4.3 and `TestInstall` 3.1.
- Three more tests took about 2 minutes each, and the other 17 just over a minute together.
- Building `installed` and `clustered` takes about 4 minutes, and restoring a layer 43 seconds.

The new names:

| Today | Afterwards |
|---|---|
| `TestPoolIsBtrfs` | `TestHostPoolIsBtrfs` |
| `TestProjectAndBridge` | `TestHostProjectAndBridge` |
| `TestUnmarkedProjectIsNotTouched` | `TestHostUnmarkedProjectIsNotTouched` |
| `TestDeleteProjectLeavesOtherProjects` | `TestHostDeleteProjectLeavesOtherProjects` |
| `TestMachineLifecycle` | `TestHostMachineLifecycle` |
| `TestEnvCreateOpenDelete`, `TestEnvCreateCleansUpAfterAFailure`, `TestEnvCreateLeavesAnExistingEnvironment`, `TestEnvCreateRace`, `TestEnvSnapshotRefusesARunningMachine`, `TestEnvKeeps`, `TestEnvLayers` | unchanged |
| `TestEnvLock`, `TestEnvLockRace`, `TestEnvSchema` | unchanged |
| `TestCLI` | `TestEnvCLI` |
| `TestUpstreamIndexVerifies` | `TestInstallUpstreamIndexVerifies` |
| `TestInstall` | `TestInstallOneNode` |
| `TestSecureBootIsDetected` | `TestInstallDetectsSecureBoot` |
| `TestPinHoldsThePreviousStable` | `TestInstallPinHoldsThePreviousStable` |
| `TestMedia` | `TestInstallFromMedia` |
| `TestBootstrap` | `TestClusterBootstrap` |
| `TestLayers` | `TestLayerCreateAndRebuild`, `TestLayerRestore`, `TestLayerStaleAndReused`, `TestLayerOutsideItsSource`, `TestLayerNamed`, `TestClusterPowerOffAndOn` |
| `TestLoseANode` | `TestClusterRemoveAndRejoin`, `TestClusterRemoveByCommand`, `TestClusterRemoveByHand`, `TestClusterStartLeavesALostNodeDown` |
| `TestUpdate` | `TestUpdateFromThePreviousStable` |
| `TestAdapter` | `TestAdapterInitAndTest` |
| `TestCIClean` | unchanged |

**Proven by:** each area alone and then one `just system`, on the workstation, at `135ca39`. The release under test was 202612240411 and the older one 202612192303. Each area alone, with the layers of `sys-kept` current:

| Area | Took |
|---|---|
| `host` | 6 s |
| `env` | 401 s |
| `install` | 461 s |
| `layer` | 969 s |
| `cluster` | 1390 s |
| `update` | 739 s |
| `adapter` | 276 s |
| `ci` | 3 s |

`install`'s time has the first download of the raw image in it.

The full run's 35 tests passed in 4421 seconds, 188 more than the 4233 of the run at `64764bf`. The likely cause, which wasn't measured: the run restores `clustered` 18 times, and a test on the kept environment that goes on through `harness.Start` restores it twice, once in `keptAt` and once in `harness.Start`, [Further work](../../ROADMAP.md#further-work). None was skipped. `TestInstallDetectsSecureBoot` skips where `VIRGA_SECUREBOOT` isn't true, and on the workstation it is. The run began by deleting the kept environment and said so before its first test. `installed` was built 8 times and `clustered` 5, one of each for `sys-kept`, in `TestClusterPowerOffAndOn`, the first test that starts from it. `remedy ` is in the log once, in the line of that test which says none ran.

One run between the areas and the full run failed. It was `TestLayerOutsideItsSource` alone, to build `sys-kept` again after `ci` had deleted it. It built both layers, and then upstream's server reset the connection on which `virga env create` reads the index, ahead of the refusal the test checks, [Further work](../../ROADMAP.md#further-work). The same test passed when it was run again.
