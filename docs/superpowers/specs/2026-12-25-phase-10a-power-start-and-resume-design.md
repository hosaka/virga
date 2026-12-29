# Phase 10a: power, start and resume hold up

**Delivers:** fixes to a resumed power-off, to the power-on after a power-off, to a member's start and its reboot, to the core's observation and to the driver of `just example`.

A resumed power-off knows how each member answered, [cluster](2026-12-29-module-cluster-design.md):

- **A power-off request that never left, or that the member answered with an error, doesn't count as begun on a resume,** and the record says which it was. A refusal over such a member gives its answer and both ways out. `TestResumePowerOffAfterARequestThatNeverLeft`, `TestResumePowerOffAfterARefusedRequest` and `TestAResumeSaysWhatARefusedPowerOffAnswered`.
- **The client tells a change that went out from one that never left by the bytes its connection took.** `TestClientLosesNoAnswerToAChangeItCouldNotWrite` failed in 3 of 1200 runs before that and in none of 3600 since.
- **A step with a probe logs its probe's report when the report changes.** `TestAProbedStepLogsItsReport`.

A power-off and the power-on after it lose track of no app, [cluster](2026-12-29-module-cluster-design.md):

- **The power-off reads an app in `Error` again before it saves the list.** One that runs is listed, an earlier entry stays, and one it can't tell is named. `TestNoteAnAppInError` and `TestNoteReadsAnAppInErrorAgain`.
- **It stops an app in `Error` like any other,** within the timeout read right before the stop, and passes over one that Incus can't stop. `TestAPowerOffPassesOverAnAppThatIsBroken` and `TestAStopGoesByTheTimeoutReadBeforeIt`.
- **The power-on keeps the entry of an app that is in `Error` or still to start.** `TestClearKeepsAnAppInError` and `TestAnAppBrokenForGoodBlocksNothing`.
- **`virga env stop` says so when it runs no power-off,** [Environments](2026-12-29-environments-design.md). `TestStopSaysThatItSkipsThePowerOff` and the step `no quorum` of `TestClusterPowerOffAndOn`.
- **The gate `every member answers at its address` refuses a member whose Incus is still starting.** `TestPowerOffGates`.

A start of a member ends once every member reaches the others, [Environments](2026-12-29-environments-design.md) and [Assumptions about upstream](../../UPSTREAM.md):

- **The wait `every member reaches the others` ends every operation that starts a member,** and asks each member itself. [Environments](2026-12-29-environments-design.md) has whom it leaves out. `TestAskPeers`, `TestPeersWait`, `TestJoinBesideAMemberThatIsOffline`, `TestStartOfANodeWaitsForTheMembers` and the step `answers` of `TestClusterRemoveAndRejoin`.
- **It says what each node answered,** and reads nothing the modules kept. `TestAskPeersSaysWhatEachNodeAnswered` and `TestAskPeersReadsNothingKept`.
- **Its timeout says how to go on.** `virga env start` names itself before `virga env stop --force`, and a join says that its work is done. `TestStuckNamesTheGentlerWayFirst`, `TestJoinSaysHowToGoOnWhenAMemberIsNotReached` and the step `timeout` of `TestClusterPowerOffAndOn`.

A member list that wasn't read isn't an empty one, [The model and checks](2026-12-29-model-and-checks-design.md):

- **A check that goes through the members fails without their list,** as a gate, a wait and a postcondition. `TestMemberNames`, `TestEachMemberOfAnUnreadList`, `TestGatesWithoutTheMemberList`, `TestWaitsAndPostconditionsWithoutTheMemberList`, `TestAnUpdateWithoutTheMemberListIsNotUpToDate`, `TestChecksOfAnUnreadMemberList`, `TestAskPeersOfAClusterThatGivesNoList` and `TestChecksWithoutACluster`.
- **A reboot isn't sent to a cluster that lost its quorum once the member was `Evacuated`,** [incusos](2026-12-29-module-incusos-design.md). `TestARebootIsNotSentWhenTheListIsUnread`. A resume whose member is rebooting goes on without the list, `TestAResumedRebootWaitsForTheList`.
- **A reboot or a roll that stops with a member `Evacuated` says so and names both ways on.** `TestTheWayOutOfAStoppedRebootWorks` takes the one without the lost member, gates included, and `TestAnUpdateSaysHowAnEvacuatedMemberGoesOn` has the roll's text.
- **A power-off is resumed on a real cluster whose last members have no quorum,** [cluster](2026-12-29-module-cluster-design.md). `TestResumePowerOffWithoutAQuorum`, `TestObserveAClusterThatGivesNoList` and `TestResumeAClusterThatGivesNoList`. [Still not checked on real hardware](../../ROADMAP.md#still-not-checked-on-real-hardware) has what waits for a real one.
- **A resume without the member list notices another cluster at the same addresses,** by the certificate's fingerprint. `TestObserveAnotherClusterThatGivesNoList` and `TestResumePowerOffOnAnotherClusterWithoutAQuorum`.
- **What runs after the gates needs the list on a real cluster,** as it did before a resume could be observed without it. `TestAWaitNeedsTheListOfTheMembers` and `TestPowerOffOfARealClusterThatLosesItsList`.

The others:

- **A remedy has its own time to work,** [Operations](2026-12-29-operations-design.md), and an Incus that the power-on restarted has 10 minutes, [cluster](2026-12-29-module-cluster-design.md). `TestWaitGivesItsRemedyTimeToSettle`.
- **A reboot asks the other members themselves,** before the evacuation and again before the reboot, [incusos](2026-12-29-module-incusos-design.md). `TestRebootGates` and `TestRebootWaitsForTheOtherMembers`.
- **A node is reached through an evacuated member too,** as the last route, [incusos](2026-12-29-module-incusos-design.md). `TestAnEvacuatedMemberIsARoute`, `TestAHangingEvacuatedMemberKeepsNoFallbackListenerFromANode` and the step `evacuated` of `TestClusterPowerOffAndOn`.
- **The certificate of a node that is no member is taken at the TLS handshake,** [The model and checks](2026-12-29-model-and-checks-design.md) and [Real clusters](2026-12-29-real-clusters-design.md). `TestObserveTakesTheCertificateOfANodeThatNeverAnswers`.
- **A client's requests go over HTTP/1.1, each on a connection of its own,** which the count of the bytes that went out rests on, [cluster](2026-12-29-module-cluster-design.md). `TestNoConnectionIsUsedTwice`.
- **An interrupt of `just example` ends what it started,** [Virga's own tests](2026-12-29-own-tests-design.md). `TestAnInterruptEndsWhatRuns`, and once on machines with a SIGTERM while `installed` was being built.

**Lifts:** none. Update and reboot keep refusing a cluster whose nodes run `incus-linstor`, which phase 10c changes.

**Proven by:** two runs on the workstation, on release 202612240411, both at `68b966c`.

- `VIRGA_SYSTEM_ENVS=2 just system` passed all 36 tests in 43 minutes 34 seconds, as phase 9e's did in 43. `cluster/power` took 313 seconds, 121 of them in the step `no quorum`. The suite passed twice before, at `20c5dfc` in 48 minutes and at `c823116` in 46.
- `just example all` passed both examples in 14 minutes 34 seconds, where phase 9b's run took 20 minutes 13 and the one at `f09c424` 17 minutes 35. The wait `every member reaches the others` ran 5 times there and reported a member that didn't reach another once.

**Settles:**
- **What a member without a quorum answers.** `GET /1.0` as before, clustered, within milliseconds, and `RAFT cluster is unavailable` for the list of the members. For a moment after the loss it still gives the list, [Assumptions about upstream](../../UPSTREAM.md).
- **Incus itself starts the apps again that ran** when their member went down, whether the host shut the machine down or stopped it by force. So a stop without a power-off loses the list and not the apps.
- **How often the wait met a member that didn't reach another.** A full run has it 38 times. It reported one 8 times at `20c5dfc` and 12 times at `68b966c`, in `layer/rebuild`, `layer/restore`, `cluster/remove` and `cluster/rejoin`, and held each time.
- **An app in `Error` keeps its entry in the list** through a power-on that can't start it.
- **How long an observation waits for a node that takes a connection and never answers.** 10 seconds at most for its certificate. One that takes the modules' requests and answers none costs 35 seconds, or a minute when the core waited for it too, however many modules read it. One whose TLS handshake never ends isn't remembered, so each read tries it again, [The model and checks](2026-12-29-model-and-checks-design.md).
