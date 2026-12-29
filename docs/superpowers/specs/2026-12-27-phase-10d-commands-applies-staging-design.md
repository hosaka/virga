# Phase 10d: commands, applies and staging

**Delivers:** fixes to a layer's build, to external commands, to an interrupted scenario, to applies, to the staging of a repository, to how a node is read, to a resumed power-on, to linstor's part in the update and the reboot, to join, to the unit tests and to the driver of `just example`, and two names in the linstor section.

A layer's build, [Layers and the cache](2026-12-29-layers-design.md), [Environments](2026-12-29-environments-design.md) and [The harness](2026-12-29-harness-design.md):

- **A layer is built through the scenario's bindings,** so a repository whose `poweroff` and `poweron` are bound to its own scripts runs them in its layers' builds too. An operation bound to `harness.ByHand` goes by its spec there, since nobody waits at a build. `TestABuildRunsTheBoundCommands`, `TestALayerIsBuiltAndFoundThroughTheBindings`, `TestBindingCarriers` and `TestOptionsHaveTheBindings`.
- **A layer's key has the hash of each command that its build runs,** bound by a scenario or named by a spec, those of the power-off and the power-on among them. A command that isn't there fails the key. `TestKeyTakesABoundCommand`, `TestKeyTakesAPowerOperationsOwnCommand`, `TestKeyWithoutABindingIsPinned` and `TestKeyOfAMissingBoundCommand`.
- **A build stops at a command or a staged file that changed since its key was taken,** and says what to run. `TestALayersBuildHoldsItsCommandsToItsKey` and `TestALayersBuildHoldsWhatItStagesToItsKey`.
- **A start whose power-on a command carried out waits until every member reaches the others.** `TestAPowerOnByACommandWaitsForThePeers`.
- **A scenario resolves an operation's own command against the adapter's directory,** as the binary does, so both get the same key and run the same file. `TestAScenarioInASubpackageHasTheBinarysKey` and `TestOptionsOutsideAnAdapter`.

External commands and work by hand, [Operations](2026-12-29-operations-design.md) and [The adapter](2026-12-29-adapter-design.md):

- **A command is done once it exits,** also when a child it left holds its stdout. `TestCommandThatLeavesAChildIsDone`, `TestRunDoesNotWaitForAChild` and `TestRunEndsUnderAChildThatGoesOnWriting`.
- **An interrupt ends what a command left running,** with one SIGTERM and no SIGKILL. A run that ends by itself leaves it, since a script may mean to. `TestInterruptEndsWhatACommandLeft`, `TestInterruptAsACommandExits`, `TestInterruptSignalsAChildOnce` and `TestChildOutlivesARunThatEnded`.
- **A command that ignores SIGTERM is killed 10 seconds after an interrupt.** `TestCommandThatIgnoresSIGTERMIsKilled` and `TestRunKillsWhatIgnoresTheInterrupt`.
- **An operation that a command or a person carried out and nothing checked doesn't end as done.** It fails and is no refusal, since whoever carried it out has acted by then. `TestCarriedWithoutAPostconditionIsNotDone` and `TestACarriedJoinOfAnUnknownNodeIsNotDone`.
- **A power-off that a command or a person carries out keeps the list of the apps that ran,** by the mark `Keeps` of a step that only keeps a fact. One whose instances weren't read leaves the list there was. `TestACarriedPowerOffKeepsTheAppsThatRan`, `TestACarriedPowerOffWithInstancesUnreadKeepsTheOlderList`, `TestCarriedRunsTheStepsThatKeep` and `TestCarriedStopsAtAStepThatCannotKeep`.
- **A configuration directory that can't be removed fails the run** after exit code 2 too. `TestARefusalWhoseConfigurationStaysIsAFailure`.
- **A refusal has a reason when stderr's last line is blank.** The reason is then the last line that isn't blank. `TestCommandRefusesWithABlankLastLine`.
- **One failed read doesn't end a person's wait.** `TestByHandGoesOnAfterAFailedRead` and `TestByHandEndsWithItsContext`.
- **Neither a command nor `virga env shell` gets the caller's `INCUS_PROJECT`.** `TestClientEnvLeavesTheCallersProject`.

An interrupt of a scenario, [tofu](2026-12-29-module-tofu-design.md), [The adapter](2026-12-29-adapter-design.md) and [Command line interface](2026-12-29-cli-design.md):

- **It ends the command or the apply that a call of the harness runs,** as one of a `virga` command does, and tofu's state is kept. `TestInterruptOfAScenarioEndsItsCommand`, `TestInterruptOfAScenarioKeepsTofusState` and `TestInterruptibleEndsAProcessWithoutAHandler`.
- **A second one cuts nothing short,** and `virga test` gives an interrupted run 45 seconds, since tofu alone gets 30 to save its state. `TestASecondInterruptLeavesTofuItsTime`, `TestInterruptiblePassesOnTheFirstSignal`, `TestInterruptibleReturnsToAHandler` and `TestTestInterrupted`.

Applies and the staging of a repository, [The model and checks](2026-12-29-model-and-checks-design.md), [tofu](2026-12-29-module-tofu-design.md) and [Working with your HCL](2026-12-29-seam-design.md):

- **Two applies with the same targets fit in one plan,** the second with a number in its name. `TestEntriesNumbersASecondApply`.
- **An apply loses no state that it starts from,** one over the allowance included, whenever Virga is killed. `TestApplyLosesNoStateOverTheAllowance` and `TestApplyPassesWithAStartedFileItCannotRemove`.
- **An apply after one that was cut short says which state it starts from,** and its failure says what that state may lack. One whose state file is gone fails before tofu runs. `TestApplyAfterOneCutShort` and `TestApplyWhoseStateFileIsGone`.
- **`seam` holds under a caller's `GIT_TRACE` and for a map whose key is `for`.** `TestListUnderGitTrace` and `TestValuesTakeAKeyNamedFor`.
- **A `Stage` whose two directories are swapped empties no repository that has a `.git`.** One in a subdirectory of its checkout, as each of `examples/` is, has none of its own and is still emptied when the earlier copy is in a checkout too. [Further work](../../ROADMAP.md#further-work) has the rest. `TestStageRefusesACopyThatIsACheckout`.
- **A staging fails with its own reason and leaves nothing behind:** an environment without facts isn't taken for a real cluster, git has 30 seconds to list and ends with an interrupt, and a panic in an environment file's `Write` leaves no client configuration. `TestWorkspaceWithoutFacts`, `TestStagedGivesUpOnAGitThatHangs`, `TestStagedEndsWithItsContext` and `TestAPanicInWriteLeavesNoConfiguration`.
- **A step that asks for the staged copy fails before anything is staged where no module of its operation implements `seam.User`,** and names the operation and its modules. `TestWorkspaceOfAnOperationWithoutAUser` and `TestWorking`.

How a node is read, [The model and checks](2026-12-29-model-and-checks-design.md) and [incusos](2026-12-29-module-incusos-design.md):

- **A host that takes a request and never answers is asked once in an observation,** for its IncusOS API and for its Incus apart, however many modules read it. `TestSilence`, `TestSilenceEndsWithAnAnswer`, `TestAnObservationAsksEachAPIOfASilentNodeOnce`, `TestAnObservationReadsAClusterWhoseOSHangs`, `TestAnObservationReadsTheOSOfANodeWhoseIncusHangs` and `TestAnObservationReadsASizePastASilentContainer`.
- **A member that hangs doesn't keep Virga from a node's other routes,** its fallback listener among them. The next route is asked beside it after its share of the time, and its request goes on, so a member that is only slow is still heard. `TestAHangingMemberLeavesTimeForTheFallback`, `TestTheDirectRouteKeepsItsTime`, `TestARefusalWaitsForTheRoutesBeforeIt` and `TestASlowNodeThroughAMemberIsNotLost`.

A resumed power-on, [cluster](2026-12-29-module-cluster-design.md):

- **It goes by the list as it is kept when it runs.** An app whose start failed stays on the list with the `last_used_at` that start left, so the resume starts it, and one that someone else started since is left alone. `TestAResumeStartsAnAppWhoseStartFailed`, `TestAResumeStartsAnAppWhoseStartFailedLate`, `TestAResumeThatCannotStartAnAppIsNotDone` and `TestAnAppSomeoneStartedMeanwhileIsLeftAlone`.
- **The step that clears the list brings no entry back** when it runs again. `TestClearingTheListAgainBringsNoEntryBack`.
- **A start whose end isn't known is named** with what a resume may make of it. `TestStartTriesWithinItsDeadline`, `TestAFailedStartThatKeepsNothing` and `TestAStartStepThatReadsNoAppAgainNamesEach`.

linstor's part in the update and in a member's reboot, [incusos](2026-12-29-module-incusos-design.md) and [linstor](2026-12-29-module-linstor-design.md):

- **A reboot of a member that staged another satellite than the controller's version is refused by a gate.** `TestRebootGateOnTheStagedSatellite` and `TestARollHasNoGateOnTheStagedSatellite`.
- **An update that can't tell whether a member is behind is refused,** one with `--stage-only` when it has nothing else to do. Any other that ran ends as done only when the next would find no member to reboot, also when a command carried it out. `TestAnUpdateThatCannotTellIsRefused`, `TestAnUpdateAsksAgainWhoReboots`, `TestAnUpdateLeavesNoSatelliteBehind`, `TestAWholeUpdateLeavesNoMemberToReboot` and `TestAnUpdateByACommandLeavesNoMemberToReboot`.
- **A controller that gives no answer is reported by one gate.** The others that need it are `not judged` and name that one, [Operations](2026-12-29-operations-design.md). A gate that isn't judged never counts as passed. `TestUnjudged`, `TestAGateNotJudgedIsSaidOnce`, `TestAGateNotJudgedAloneRefuses`, `TestPowerOffNamesTheControllerOnce`, `TestUpdateNamesTheControllerOnce`, `TestRebootNamesTheControllerOnce` and `TestJoinNamesTheControllerOnce`.
- **These ends say how to go on:**
  - A member that staged or booted another release than the update's. `TestAnUpdateThatMissedItsTargetStartsOver` and `TestTheWayToTheNextUpdate`.
  - The controller's upgrade when `linstor.ControllerUpgraded` doesn't hold. `TestAnUpgradeThatIsNotDoneGoesOn` and `TestAMemberThatStagedALaterReleaseByItself`.
  - The two waits between a member's reboot and its restore. `TestARebootStoppedBeforeTheRestoreGoesOn` and `TestAResumeOffersTheRestoreByHand`.
  - An old size behind a lost link. `TestASizeBehindALostLinkGoesOn`.
  - The step `upgrade LINSTOR's controller` of the example while the controller's instance is stopped. `TestAnUpgradeInAStoppedInstance` in the example.
- **The re-attach remedy looks at every group of connected peers** and takes a replica when one of them is enough without it, by the votes as DRBD counts them. A restore asks for the votes too and takes no tie. `TestSparedByTheLargestGroup`, `TestReattachableKeepsTheQuorum` and `TestRestoreNeedsMoreThanHalfOfTheDisks`.
- **The remedy takes the member's own replica first in the wait before its restore,** goes on to the next resource after a deactivation without an answer, and says when nothing was sent. `TestTheMembersOwnReplicaComesFirst`, `TestAReattachGoesOnAfterNoAnswer` and `TestNothingWasSent`.
- **The remedy stops at a replica that it may have left down,** and the wait fails. `TestAReattachThatLeavesAReplicaDownStops`.
- **An app that Incus's own start leaves stopped on the controller's member is started again,** by a list that Virga keeps before the evacuation. An app that someone stops by hand during the reboot is started with it. `TestAnAppThatFailedInIncussOwnStartIsStarted`, `TestNoteWhatRuns`, `TestStartWhatStopped`, `TestAResumeStillStartsIt`, `TestAKilledRebootStillStartsIt`, `TestTheListEndsWithTheReboot`, `TestARebootThatCantReadWhatRunsEvacuatesNothing` and `TestACarriedRebootKeepsNoList`.

The linstor section, a join and what counts as running, [cluster](2026-12-29-module-cluster-design.md) and [linstor](2026-12-29-module-linstor-design.md):

- **The names of the IncusOS pool and of LINSTOR's storage pool are settings,** `os_pool` and `storage_pool`, `linstor` for both when they aren't set. A name that ZFS or LINSTOR wouldn't take is refused by the gate `the linstor section`. `TestSettingsNameThePools`, `TestSettingsRefuseAPoolName`, `TestJoinUnderOtherNames`, `TestStoragePoolUnderOtherNames`, `TestStoragePoolNamesInAnotherCase` and `TestASectionWithoutTheNamesKeepsItsKey`.
- **A join gives the Incus pool the source it has on the cluster,** the name of its resource group, and is refused while that isn't known. `TestMemberConfig`, `TestJoinGateOnAResourceGroupThatWasNotRead` and `TestResumedJoinWithAnotherSourceThanTheResourceGroup`.
- **A join is refused while the release of a member that is `Online` wasn't read.** `TestJoinGateOnMembersWhoseReleaseWasNotRead`.
- **An instance that is `Ready` counts as running,** in a power-on, in the list of what runs on a member before its reboot, in what has to run again after it, and where a size is read through a container. `TestIsRunning`, `TestStartCountsARunningApp`, `TestNoteWhatRuns`, `TestRunsAgain` and `TestObserveSizesWithoutAContainer`.

The unit tests and the driver of `just example`, [Virga's own tests](2026-12-29-own-tests-design.md):

- **Three tests have the time they need on a loaded machine.** `TestFormedPrintsItsReportWhenItChanges` and `TestStartTriesWithinItsDeadline` have no window to miss, and `TestStuckNamesTheGentlerWayFirst` has a second for each start. `TestFormedTimesOut` is the first one's timeout by itself.
- **A staging is tested while its files are swapped, and what it never opens as root too.** `TestStageUnderASwap` and `TestNoIgnoredOrEnvironmentFileIsOpened`.
- **The run alone holds a scenario's placement edits,** and a test asks the run for them. `TestPlacementFailsAtTheCall`.
- **`runtime` doesn't repeat `cli`'s tests of what a setup's modules need of the seam manifest.** `TestASetupWhoseModulesNeedNoSeamIsAccepted`, `TestASetupWhoseModuleNeedsASeamIsRefused` and `TestASeamThatDoesNotValidateIsRefused`.
- **The step `nowhere` compares the example's copy too** with what it was before the first command. `TestFiles`, `TestChanges` and `TestChangesBesideTheDriversOwn`.
- **Each example has a state directory of its own, emptied as its run starts, and 150 minutes of its own.** No unit test has either. The driver's runs show the first, and none has met the second.

**Lifts:** the refusal of a plan with two applies of the same targets, and that of a join to a pool that places on storage pools of other names, by the gate `the pool <pool> can place on <node>`, once the section names them.

**Proven by:** the tests these items name, the system tests and the examples on virtual clusters, and runs by hand of what no scenario brings about. No run had a node that takes a request and never answers, a power-on in which a start failed, a controller that gave no answer at the gates, an update that missed its target, a replica that the remedy took, or a cluster whose LINSTOR pools have names of their own.

- `VIRGA_SYSTEM_ENVS=2 just system` passed 37 of 38 tests in 61 minutes 53 seconds at `690d88e`. `TestEnvCreateRace` failed. Of its two creates at once the second was refused, as it should be, but the machine of the first never came on the network after its install, for 15 minutes, and its agent didn't run. The requests up to its start from disk were those of an install that works. What held the machine up isn't known, since the test had deleted it. The test then passed 5 of 5 times at `c2aa4ae`.
- `just example all` passed both examples in 40 minutes 58 seconds at `c2aa4ae`, `cluster-basic` in 8 minutes 4 and `cluster-linstor` in 32 minutes 54, where LINSTOR went from 1.35.3 to 1.36.0. Between `690d88e` and `c2aa4ae` only `docs/SPEC.md` and the time limit in one unit test changed, `TestStuckNamesTheGentlerWayFirst`.
- `just example cluster-linstor` passed with every scenario in 32 minutes 23 seconds at `163ae6c`. At `0418c42` its last scenario, `TestAppRunsOnLINSTOR`, had failed on a pool that Incus found late, [Assumptions about upstream](../../UPSTREAM.md).
- By hand on a copy of `examples/cluster-linstor`, `virga incusos reboot` of the controller's member with an app whose container ends in Incus's own start:
  - At `163ae6c` the step `start what stopped on node-1` started the app, and the reboot ended as done.
  - With an app that ends at each start the step failed there and named it. A resume failed the same way and kept the list. Once the app was repaired a resume started it, ended as done and removed the list.
  - At `690d88e` the failing case ran again, and the app was `Stopped` when the step said that it had stopped.
- By hand on a copy of `examples/cluster-basic` at `3aa19bf`:
  - Ctrl-C 2 seconds into tofu's apply of the layer `platform`. `virga test` ended 3.7 seconds later, no process of tofu or of a provider was left, and tofu's state was kept with no apply in flight. The next `virga test` abandoned the operation, restored `clustered`, built `platform` and passed in 140 seconds.
  - SIGTERM to `virga test` alone, 2 seconds into a scenario's own apply. It ended 0.2 seconds later, no process of tofu was left, its state was kept, and the next `virga test` passed in 42 seconds.
  - `cluster.PowerOff` bound to a script that stops the apps and powers each member off through its IncusOS API. The builds of `clustered` and `platform` each ran it, in 220 seconds with the scenario. The next run restored `platform` and didn't run it, in 47 seconds. After an edit of the script both layers were built through it again.
- By hand on a copy of `examples/cluster-basic` at `c2aa4ae`, Ctrl-C 2 seconds into the scenario's own `tofu apply`. `virga test` ended 4.3 seconds later with exit code 1, no process of tofu or of a provider was left, and tofu's state was kept with no apply in flight. The next `virga test` passed.

**Settles:**
- **Why `TestAppRunsOnLINSTOR` couldn't delete its app at `0418c42`:** a power-on had started the app before Incus found its pool. Incus then counted a second mount of the volume, [Assumptions about upstream](../../UPSTREAM.md). Phase 10e has the guard. Virga's reads of a container's files aren't the cause. 18 rounds with reads, while the container ran, while it started and around its stop, left no volume mounted, and neither did 6 without.
- **What becomes of an app whose container ends as Incus starts it on the controller's member:** Incus leaves it stopped, and so does the restore after it. Only Virga's step brings it back.
- **Whether `go test` waits for a test binary that takes its time after a Ctrl-C:** yes. One that ended 4 seconds after the signal had its output printed. So a scenario can end tofu and keep its state before it goes.
- **What git opens when it lists a repository:** no ignored file and no ignored directory, watched with inotify. The watch shows it as root too, where a file without permissions proves nothing.
- **Which map keys `seam.Values` has to quote:** only `for`, in a map and in a map inside a list. `if`, `in`, `null`, `true`, `for_each`, `a.b`, an empty key, `${x}` and `%{if}` read back as they were.
- **What a script needs that powers a member off with `incus query`:** `-d '{}'`. Without it the client sends the JSON string `""` as the body, and the script failed.
