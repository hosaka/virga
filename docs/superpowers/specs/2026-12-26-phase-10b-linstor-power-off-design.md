# Phase 10b: LINSTOR through a power-off

**Delivers:** linstor's parts in poweroff and poweron, its controller named as infrastructure among them, [linstor](2026-12-29-module-linstor-design.md), and what they rest on in linstor's checks and in what it observes.

- **A power-off clears the exact size of a volume that grew before it stops an app,** and stops nothing when that fails. `TestPowerOffPlan`, `TestClearTheExactSize`, `TestPowerOffResume` and the scenario `TestPowerOffKeepsAGrownVolume` of `examples/cluster-linstor`.
- **The controller stays up until its member goes off,** and a list from before this phase that has it as an app says how to go on. `TestNoteTheInfrastructure`, `TestPowerOnKnowsTheInfrastructure` and `TestPowerOnOfAControllerKeptAsAnApp`.
- **A power-off that LINSTOR would hold up refuses while every app runs:** a satellite that gives no state of its replicas, a controller that isn't known, infrastructure on LINSTOR. `TestPowerOffGates`, `TestPowerOffRefusesWhatItCouldNotFinish`, `TestPowerOffOfInfrastructureOnLINSTOR` and `TestUseKnown`.
- **`NoDrift` and the size of each volume's DRBD device.** Virga reads `/sys/block/drbd<minor>/size` over SFTP through a container that runs on the member, and only for volumes with an exact size. `TestObserveSizes`, `TestObserveSizesPassesOverASilentContainer`, `TestObserveSizesOverAConnectionThatEndsInTheHandshake`, `TestSizesRead` and `TestNoDrift`.
- **Each state that a failure or an interrupt can leave has a way on,** in the refusal or in the wait's error, and a wait says it however it ends, [Operations](2026-12-29-operations-design.md). `TestEachStateAFailureLeavesHasAWayOn`, `TestAFailedWaitSaysHowToGoOn` and `TestPowerOnWaitsSayHowToGoOn`.
- **Infrastructure that Incus won't start again with its member is noted before the power-off.** `TestAPowerOffNotesTheInfrastructureThatStaysDown` and `TestTheWaitForTheInfrastructureSaysHowToGoOn`.
- **A volume whose size can't be read refuses the power-off,** with the volume, its members and the way out. `TestPowerOffGates` and the step `unread size` of `just example cluster-linstor`.
- **A gate can observe again for a time before it refuses,** [Operations](2026-12-29-operations-design.md), and all gates hold on one model. The gate on `Synced` rides out a satellite that reconnects so. `TestGateWithin`, `TestAGateObservesAgain` and `TestPowerOffRidesOutASatellite`.
- **`Synced` tells a replica that lost its disk from a diskless one,** and fails on a deletion that waits. `TestSyncedOfALostDisk` and `TestSyncedOfADeletionThatWaits`.
- **`Idle` names a satellite that gives no state,** and a failed check's report has one line of parts for a member that is down. `TestIdleOfASatelliteWithoutState`, `TestSyncedOfAMemberThatIsDown` and `TestReportsHaveNoCommaOfTheirOwn`.
- **A controller on `https` is read on a real cluster,** with the CA, the certificate and the key from the cluster's config. The key reaches no model. `TestControllerOnHTTPS` and `TestControllerOnHTTPSWithoutItsKeys`.
- **Looking for the controller's instance costs an observation little.** `TestFindInstanceAsksNothing`, `TestFindInstanceThatIsKnown` and `TestFindInstanceWithoutAnAnswer`.
- **The volumes of a large pool are read in time.** `TestReadVolumesOfALargePool`.
- **A connection that names several controllers keeps to the observation's limit.** `TestAConnectionOfSeveralControllers`.

The power-off, the power-on, the removal and the reboot, [incusos](2026-12-29-module-incusos-design.md) and [cluster](2026-12-29-module-cluster-design.md):

- **A power-off doesn't take its apps for stopped when their list wasn't read,** nor does a reboot go on without the list of an environment's members. `TestPowerOffStopsNoAppUnseen` and `TestARebootNeedsTheListRightBefore`.
- **A connection that breaks under an app's clean stop isn't followed by the forced stop at once.** `TestStopAppAfterACutConnection`.
- **A resume whose last member restarted its Incus without a quorum has a way out in its refusal.** `TestPowerOffGatesOnResume`.
- **A power-on that left a stopped app names one way on,** since a resume runs the starts again. `TestAResumedPowerOnStartsWhatIsLeft` and `TestResumeRunsAStepThatRunsAgain`.
- **A reboot and an update whose members don't reach each other say that their work is done.** `TestTheLastWaitSaysThatTheWorkIsDone`.
- **The first wait of a resumed reboot goes by its report.** `TestTheFirstWaitOfAResumedRebootNamesAWayOnByItsReport` and `TestAResumedRebootAfterARefusedEvacuation`.
- **`virga env start` names the stop by force when its power-on stalls.** `TestStuckNamesTheGentlerWayFirst`.
- **A person reads one word for the power-on.**
- **A removal right after a loss counts no voter that is down.** `TestRemoveCountsAVoterThatJustWentDown`.

**Lifts:** the refusal of every `virga cluster join` on a real cluster that has the linstor section in its topology and its controller on `https`, by the gate `<node>'s satellite is the controller's version`, [linstor](2026-12-29-module-linstor-design.md).

**Proven by:** two runs on the workstation, on release 202612240411.

- `VIRGA_SYSTEM_ENVS=2 just system` passed all 39 tests in 44 minutes 53 seconds at `d7a1734`. `cluster/power` took 304 seconds.
- `just example all` passed both examples in 23 minutes 13 seconds at `17a059d`, `cluster-linstor` in 15 minutes 44. Its scenarios power a cluster with a grown volume off and on and move the app, and its step `unread size` has a power-off refused. After `d7a1734` only that example's scenario and the docs changed.

**Settles:**
- **A container reads the size of a DRBD device,** an unprivileged one too, over SFTP and not by a file pull, which ends in `unexpected EOF`. A diskless replica's device has the size, and a tie breaker's.
- **What a grown volume does whose exact size is still set.** With every member off and on again it comes back at its old size. With one member restarted alone, that member attaches at the old size, goes `Inconsistent` and its connection `StandAlone`.
- **A stop can shrink a grown volume that another instance has open.** Incus deletes the diskless replica of the app that stopped, LINSTOR rewrites the configuration of its peers, and DRBD takes the device back to the exact size within 3 seconds, on every member, three times of three. So the clear goes before the first stop. With the exact size cleared the same deletion changed nothing.
- **Clearing the exact size keeps the size** through a power-off and a power-on, and what was written into the grown part.
- **A cluster powered off by v0.1.0 comes up with this version** once its controller is started by hand. The power-on ran out after 5 minutes with that advice, and its resume ended in 5 seconds.
- **An observation of a cluster with one member down takes 26 seconds.**
