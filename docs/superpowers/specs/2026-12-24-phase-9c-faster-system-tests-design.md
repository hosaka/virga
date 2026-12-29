# Phase 9c: faster system tests

A stage between two phases that changes how long Virga's own tests take, proven by `just system` on the reference topology.

**Delivers:** a probe on a step and on a wait, [Operations](2026-12-29-operations-design.md). The power-off asks a member it has turned off at its own address alone and observes the cluster once, [cluster](2026-12-29-module-cluster-design.md). A power-on takes an app that Incus lists in `Error` as not read yet whatever its member's status, [cluster](2026-12-29-module-cluster-design.md), since after any stop of the whole cluster Incus lists members `Online` that don't answer yet, and the quicker power-off made the system tests meet it. The remedy of the power-on's first wait restarts Incus on a member that is `Online` and whose pools weren't all read too, when its journal shows it lost the leader, [cluster](2026-12-29-module-cluster-design.md). What the stage found and didn't build is in [Further work](../../ROADMAP.md#further-work).

The reason is in the logs of two complete runs on the workstation, 88 minutes each, on 2026-12-23 and 2026-12-24:

- `installed` is built 8 times a run, 110 to 137 seconds each. `clustered` is built 5 times, 205 to 237 seconds each.
- 10 power-offs took 26 minutes in the first run, 152 to 186 seconds each.
- A test that starts from a restored `clustered` runs after 43 seconds.
- No power-on ran its remedy in either run.

One power-off traced took 173 seconds:

| Part | Took | The member stopped answering after |
|---|---|---|
| `power off node-2` | 35 s | under 10 s |
| `power off node-3` | 45 s | 2 s |
| `power off node-1`, the leader | 49 s | 38 s |
| the wait `nothing answers at any member's address` | 25 s | all were off |
| the postconditions | 19 s | all were off |

With a probe every 2 seconds the three steps take about 12, 5 and 40 seconds, the last wait one round of dials, and the postconditions their 19. That is about 80 seconds, 90 less, and 15 minutes over 10 power-offs. Expected: a run of 88 less 15, about 73 minutes.

**Proven by:** one `just system` on the workstation, at `64764bf`: its 27 tests passed in 4233 seconds. `installed` was built 8 times and `clustered` 5. The run had 10 power-offs, counted from the first request to the last check. The nine of three members took 82 to 89 seconds and the one of two members 44. A member that wasn't the last was off 7 seconds after its request. A run before the fix to the power-on's apps, at `0e24e9f`, failed `TestLayers` at its `start` step: the power-on started no app, since Incus listed the app's instance in `Error` on a member it listed `Online`. In this run that step passed. No remedy ran, so the run didn't reach the restart of a member that is listed `Online` and doesn't answer for its pools, which rests on `cluster`'s unit test `TestRestartWhereTheLeaderIsLost` alone.
