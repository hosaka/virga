# Phase 9e: system tests in more than one environment

A stage between two phases that changes how Virga's own tests are run, so that they run in several environments at once and the full run is as short as the hardware allows, with every check still made.

**Delivers:** `VIRGA_SYSTEM_ENVS`, the number of environments the system tests may run in at once. Unset or empty means 1, and at 1 the packages run one after another. The suite enforces the number itself, however the tests were started. The host has as many places as the number says, numbered from 1. A test process takes one when a test first asks for an environment, holds it until it exits, and waits where none is free. Each place has its own kept environment, `sys-kept` for place 1 and `sys-kept-<n>` for place n, and its own state directory, so two processes share neither. A process that takes a place begins by stopping the machines of every kept environment whose place nobody holds.

Each area is a directory of Go packages, which `go test` runs side by side, and `just system` starts them longest first. It pipes `go test -json` through `test/ci log`, which streams the log and keeps the events of every run, passed tests too. One new test, `TestEnvCreateAtOnceTakesTwoSubnets`, makes the suite 36.

A full run no longer deletes the kept environments itself. On the runner `test/ci clean` deletes them before every run. On a workstation `TestCIClean` does. It takes the whole host, and `just system` runs it first and by itself, so a full run still starts from nothing. It skips when the remote holds an environment that isn't a kept one, and the kept environments then stay.

Three changes to the engine come with it. The first two are needed once another environment on the host changes while a command runs:

- **A create claims its subnet.** Two `env.Create` in the same instant picked the same subnet, 3 times out of 3, and the second failed when `dnsmasq` couldn't listen on the address the first had. Now the second takes the next one. `FreeSubnet`, which looks at the host's interfaces one by one, passes over one that is gone by the time it is read, as when another environment stops a machine.
- **`env.List` passes over an environment that is deleted meanwhile,** between the read of the projects and the read of its keys.
- **The release store trusts a file only when it is whole,** [Releases](2026-12-29-incusos-releases-design.md).

The Test release workflow gets an input `envs`, which overrides the runner's `VIRGA_SYSTEM_ENVS` for one run when it is given.

The packages, with what their tests took on the workstation at `135ca39`, in phase 9d's proof:

| Package | Tests | Seconds | Environment |
|---|---|---|---|
| `update` | `TestUpdateFromThePreviousStable` | 738 | its own |
| `layer/rebuild` | `TestLayerCreateAndRebuild` | 563 | its own |
| `cluster/remove` | `TestClusterRemoveByCommand`, `TestClusterRemoveByHand`, `TestClusterStartLeavesALostNodeDown` | 460 | kept |
| `cluster/rejoin` | `TestClusterRemoveAndRejoin` | 448 | kept |
| `layer/restore` | `TestLayerNamed`, `TestLayerStaleAndReused`, `TestLayerRestore`, `TestLayerOutsideItsSource` | 406 | kept |
| `install/node` | `TestInstallOneNode`, `TestInstallPinHoldsThePreviousStable`, `TestInstallDetectsSecureBoot`, `TestInstallUpstreamIndexVerifies` | 292 | its own |
| `cluster/bootstrap` | `TestClusterBootstrap` | 289 | its own |
| `adapter` | `TestAdapterInitAndTest` | 275 | its own |
| `env/cli` | `TestEnvCLI` | 257 | its own |
| `cluster/power` | `TestClusterPowerOffAndOn` | 192 | kept |
| `install/media` | `TestInstallFromMedia` | 167 | its own |
| `env/create` | `TestEnvCreateRace`, the nine other tests of `create_test.go` and `lock_test.go`, and `TestEnvCreateAtOnceTakesTwoSubnets` | 146 | its own |
| `host` | the 5 `TestHost…` | 6 | its own |
| `ci` | `TestCIClean` | 2 | the whole host |

`env/create`'s time is without the new test. However the tests are split, a full run takes at least as long as the update test.

`docs/TESTING.md` has what a full run takes on the runner in 1 to 4 environments, with the memory and the CPUs it uses, and how to choose the number.

**Proven by:** full runs on the workstation and on the runner. On the workstation, `VIRGA_SYSTEM_ENVS=2 just system` at `1dd2289` passed all 36 tests in 43 minutes, where the full run at `135ca39`, with the tests in one package and one environment, took 74. On the runner, Test release at `d152285` passed with `envs` at 3 and at 4, 35 tests each and `TestInstallDetectsSecureBoot` skipped.
