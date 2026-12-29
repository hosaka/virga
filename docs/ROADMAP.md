## 14. Roadmap

Each phase has a plan of its own, written when the phase before it is done, and the plan names the sections of this file it implements. A phase is finished when its proof passes on the development workstation. Phases 1 to 7 run on the reference topology, and phase 8 runs their system tests on a CI runner. Phases 9a, 9b and 10a to 14 run on the examples under `examples/`, each a complete small repository. They are at contract depth until they are reached, and so is phase 15, which unit tests prove. The stages 9c, 9d and 9e change how Virga's own tests run and are proven by the system tests. Phase 10a and the stages 12a, 12d, 13a and 13b are proven by the system tests too. Stage 9f releases Virga and is proven on the forge and with the released binary.

- [Phase 1: one machine](superpowers/specs/2026-12-19-phase-1-one-machine-design.md)
- [Phase 2: the model and status](superpowers/specs/2026-12-19-phase-2-model-and-status-design.md)
- [Phase 3: operations and bootstrap](superpowers/specs/2026-12-19-phase-3-operations-and-bootstrap-design.md)
- [Phase 4: power and layers](superpowers/specs/2026-12-20-phase-4-power-and-layers-design.md)
- [Phase 5: lose a node](superpowers/specs/2026-12-21-phase-5-lose-a-node-design.md)
- [Phase 6: update](superpowers/specs/2026-12-22-phase-6-update-design.md)
- [Phase 7: the adapter](superpowers/specs/2026-12-22-phase-7-the-adapter-design.md)
- [Phase 8: system tests in CI](superpowers/specs/2026-12-23-phase-8-system-tests-in-ci-design.md)
- [Phase 9a: a repository's code is applied](superpowers/specs/2026-12-23-phase-9a-the-seam-design.md)
- [Phase 9b: a cluster with LINSTOR bootstraps](superpowers/specs/2026-12-23-phase-9b-linstor-bootstraps-design.md)
- [Phase 9c: faster system tests](superpowers/specs/2026-12-24-phase-9c-faster-system-tests-design.md)
- [Phase 9d: focused system tests](superpowers/specs/2026-12-24-phase-9d-focused-system-tests-design.md)
- [Phase 9e: system tests in more than one environment](superpowers/specs/2026-12-25-phase-9e-parallel-system-tests-design.md)
- [Phase 9f: releases](superpowers/specs/2026-12-25-phase-9f-releases-design.md)
- [Phase 10a: power, start and resume hold up](superpowers/specs/2026-12-25-phase-10a-power-start-and-resume-design.md)
- [Phase 10b: LINSTOR through a power-off](superpowers/specs/2026-12-26-phase-10b-linstor-power-off-design.md)
- [Phase 10c: LINSTOR through an update](superpowers/specs/2026-12-26-phase-10c-linstor-update-design.md)
- [Phase 10d: commands, applies and staging](superpowers/specs/2026-12-27-phase-10d-commands-applies-staging-design.md)
- [Phase 10e: apps wait for their pool on LINSTOR](superpowers/specs/2026-12-28-phase-10e-apps-wait-for-their-pool-design.md)
- [Phase 11: OVN](superpowers/specs/2026-12-28-phase-11-ovn-design.md)
- [Phase 12: Virga on a cluster that runs already](superpowers/specs/2026-12-29-phase-12-a-running-cluster-design.md)
- [Phase 13: a node is replaced](superpowers/specs/2026-12-28-phase-13-a-node-is-replaced-design.md)
- [Phase 14: the LINSTOR controller comes back with its database](superpowers/specs/2026-12-28-phase-14-linstor-controller-comes-back-design.md)
- [Phase 15: operations that stop halfway](superpowers/specs/2026-12-28-phase-15-operations-that-stop-halfway-design.md)

## 11. Status

Phases 1 to 7, 9a to 9f, 10a to 10d and 11 are built. Phase 8 is built and its proof has passed in part: the system tests pass on the CI runner on a stable release, and the runs on a daily build and the nightly are still to come, section 14. Each roadmap phase updates this section when its proof has passed.

| Operation or part | Decide tests | Virtual cluster | Real hardware |
|---|---|---|---|
| install | | yes, 2026-12-19, releases 202612151427 and 202612070351 | |
| status | yes, 2026-12-19 | yes, 2026-12-19, release 202612151427 | yes, 2026-12-19 |
| bootstrap, join | yes, 2026-12-20 | yes, 2026-12-20, releases 202612192303 and 202612151427 | |
| poweroff, poweron | yes, 2026-12-21 | yes, 2026-12-21, releases 202612151427 and 202612192303 | |
| remove | yes, 2026-12-21 | yes, 2026-12-21, release 202612192303 | |
| update, reboot | yes, 2026-12-22 | yes, 2026-12-22, releases 202612151427 and 202612192303 | |
| the launcher, `virga init`, `virga test` | | yes, 2026-12-22, release 202612192303 | |
| media | | yes, 2026-12-22, release 202612192303 | |
| a reinstall after an update | | yes, 2026-12-23, releases 202612151427 and 202612192303 | |
| the system tests on a CI runner, started by hand with no release named | | yes, 2026-12-23, releases 202612192303 and 202612151427 | |
| tofu's apply of a staged repository, a placement edit | | yes, release 202612192303 | |
| linstor's part in bootstrap and join, a controller that tofu makes | yes | yes, release 202612192303 | |
| linstor's part in poweroff and poweron, a volume that grew | yes | yes, release 202612240411 | |
| linstor's part in update and reboot, the controller's upgrade | yes | yes, releases 202612192303 and 202612240411 | |
| ovn's part in poweroff, poweron, a member's reboot and join, centrals that a module of the repository sets up | yes | yes, release 202612240411 | |
| ovn's part in the update | yes | | |
| a layer built through a bound script, an interrupted apply | yes | yes, by hand | |
| a released binary, its `virga test` and its layer keys | | yes, `v0.1.0-rc.1` and `v0.1.0`, release 202612240411 | |

A satellite that reconnects while the gates of a power-off, an update or a reboot are asked wasn't seen on a cluster, since that moment can't be timed there. `TestPowerOffRidesOutASatellite` has it on models, and `TestUpdatePart` and `TestRebootPart` hold that the gates of the other two observe for as long.

### 11.1 Checked on real hardware

- **`virga status --cluster`,** 2026-12-19, at `e9eb67c`. Incus 7.8 on every member, its application at release 202612182214. IncusOS 202612151427 on three members and 202612182214 on the fourth. The run's log held 62 requests, all of them `GET`. `incusos.diagnosable` found every member's fallback listener on a random port, and passed once the operator's configuration gave each listener a `listen_address`.
- **The ovn module's reads,** on a cluster of four members with Incus 7.8, section 15.2: both databases' rafts, the chassis' host names, and the port of a routed network on the uplink's bridge of every member.

### 11.2 Still not checked on real hardware

Everything else. What a virtual cluster can't show is proven by unit tests alone, and waits for the first real run of each:

- **The macOS binaries.** Every release has them, `just check` builds and vets the code, and none has been run.
- **A real bootstrap:** nodes reached at their topology's addresses, the remote its last step adds, and what the modules kept moving to the cluster's fingerprint, sections 6.3 and 7.2.
- **A join of a real node to a formed cluster:** the node read and joined on a certificate of its own, and the cluster's expected from it once it is a member, section 7.2. When Incus changes the certificate it presents during a join, and which one IncusOS's fallback listener presents before and after, hasn't been seen on hardware.
- **LINSTOR on real nodes:** its drives found by their ids, a controller on real hardware, and a power-off, a power-on, an update and a reboot of such a cluster. The controller of `examples/cluster-linstor` can't be bootstrapped there, since tofu's gate refuses a real cluster.
- **An install from a USB stick.** A virtual machine installed from the same image on a disk, section 5.4.
- **An update that plans from upstream's index,** read through the workstation's proxy settings and verified, section 6.2. The test verifies the live index, and no update has used it.
- **A real power-on whose machines come back minutes apart,** through which the member wait runs on, section 6.3.
- **A real power-off of a remote reached by name,** whose name stops resolving once the cluster is off, section 5.5.
- **A real power-off resumed once the members left have no quorum,** and give no list of the members, sections 5.5 and 6.3. `TestResumePowerOffWithoutAQuorum` has it on fakes, for a remote with every member's address, with that of the last one and with that of one that is off.

## 12. Limitations

- **Operation records are local.** Two operators on two machines aren't protected from starting operations on the same real cluster at once. Accepted until more than one operator needs it.
- **An external command is hashed as one file.** A layer's key sees an edit to the executable an operation's spec names as its `Command` or a scenario binds to it, not to what that executable calls. Commands are glue for scripts a user already has. Go modules are how Virga is meant to be extended.
- **A scenario that binds a command to an operation of a layer's build shares no such layer with the CLI,** nor with a scenario that has other bindings. Each finds the other's layer stale, section 5.7, so on one environment each builds its own the first time and restores that one from then on. `virga env snapshot prune` deletes the ones the scenario built, and its next run builds them again. An environment for each, by `VIRGA_ENV`, keeps both.
- **A real node's network isn't reproduced.** A virtual node has one NIC that carries every role, whatever bonds and VLANs the hardware has.
- **A real bootstrap verifies no server.** An IncusOS node presents a certificate it made at its first boot, and its console shows no fingerprint to compare, so there is nothing to ask the operator for. Bootstrap can't tell a real node from a machine that answers at its address, from its first step to its last and in a resume. Someone on the nodes' network could read a join token, or have a certificate of their own stored as the remote's. Every run through the remote expects the certificate that was stored, section 7.2.
- **A power-off needs every member's name until it has asked the member.** When the members' addresses are names and an app of the cluster serves them, the step that stops the apps takes the names away. The first member's step then fails, the apps are stopped and every member runs. Names that this machine resolves without the cluster, in `/etc/hosts` for one, get past it.
- **No power-off runs between a LINSTOR controller's upgrade and the members' reboots.** Every satellite is on another version than the controller then and gives no state of its replicas, so whether one is in use isn't known, and `virga cluster poweroff` refuses. It names each member to reboot first, section 6.4.
- **An update that changes LINSTOR's version takes the apps down, member by member.** Each member that evacuates while another member's satellite is still on the old version stops every instance in place, those that aren't on LINSTOR too, and they are down for as long as that member's reboot takes. Only the last member to reboot moves its apps. That is the controller's member when no diskless one follows it, and with diskless members the controller's member stops its own in place as well, section 6.4.
- **LINSTOR's controller doesn't move in an evacuation.** Unless its instance has `cluster.evacuate=stop` an evacuation would move the controller among the others, so every instance on its member is stopped in place instead. With it the others move, those with data on a local pool by a copy each way. The reboot's plan says which these are, section 6.4.
- **A volume without a second replica is away while its member reboots,** and with it any app that uses it.
- **An update upgrades one LINSTOR controller.** Of several in `storage.linstor.controller_connection` it judges the one that answers first, and that is the one it has upgraded. The others are yours to bring to its version.
- **A cluster on LINSTOR is updated and rebooted only by a Virga that has the linstor module.** A `virga` outside a repository hasn't, nor has a repository that doesn't list it, and both are refused, section 6.2.
- **A real node that joins is trusted by the certificate it presents first.** The plan of `virga cluster join` notes its SHA-256, and the node's console shows none to compare it with, as in a bootstrap. A machine that answers at the node's address while the plan is made is given the join token, and can become a member with it. One that takes the address after that gets nothing, section 7.2.
- **An evacuation may stop an instance in place.** When no other member can take an instance, Incus stops it on the member it evacuates, and the reboot's notes, which say that it moves, don't show it. The causes are the instance's cluster group, a project's `restricted.cluster.groups`, and members with `scheduler.instance` set to `manual` or `group`. A placement scriptlet does it too when it asks Incus for something that isn't there, such as a project. One that fails in any other way fails the evacuation. Read at Incus 7.8.0: `evacuateMoveInstanceStep` and `evacuateClusterSelectTarget` in `cmd/incusd/api_cluster_evacuation.go`, `GetCandidateMembers` in `internal/server/db/node.go`, `InstancePlacementRun` in `internal/server/scriptlet/instance_placement.go`.
- **Virga doesn't restore a member that hasn't rebooted.** With one member lost for good and another `Evacuated` by a reboot that stopped, no Virga command gets the cluster out. The reboot waits for the lost member, and the removal of the lost one is refused when both vote in the database, since an `Evacuated` voter isn't `Online`. `incus cluster restore` is the way, and the refusals name it in its place among the commands, section 6.2.
- **A member that dies while it evacuates stays `Evacuating`.** Incus gives the maintenance state before it looks at the heartbeat, `ToAPI` in `internal/server/db/node.go` at 7.8.0, so the member never shows as `Offline`. A resume waits for it and says `<member> still evacuates` every 15 minutes, until the member's Incus is back or the run is interrupted.
- **A password on the `virga` remote's own client key isn't asked for.** Every command on an environment and `harness.Start` fail with the Incus client's `Private key is password protected and no helper was configured`. Virga asks for the password of a real cluster's key alone, section 7.1. The `virga` remote needs a key without one.
- **Whether OVN's central can move with an evacuation isn't known.** It is down while it moves, out and back, and Incus moves the member's apps in the same evacuation, whose networks need the databases to start elsewhere. So a member with OVN's only central, or with most of them, isn't rebooted or updated, section 6.5. Three centrals on three members are.
- **A central newer than the members isn't noticed.** `ovn-northd` must not be newer than the members' `ovn-controller`, and IncusOS's API doesn't give that one's version, section 6.5. The release's manifest has it.
- **No run has installed a new OVN series on centrals that work.** `examples/cluster-ovn` does that in one central after the other once an update brought the members a new series, and its scenario has no update. Unit tests alone show it.
- **An old index may stop verifying.** A node checks the index's signature with the certificates of the time it boots, and `virga incusos media` with those of the time it runs. The certificate that signs upstream's index in December 2026 is valid until 2027-10-20, so a release kept in the store past that may fail to install.
- **A pinned release outlives upstream only in the release store.** Upstream lists three stable releases at a time. An older one can be installed for as long as its directory is kept.
- **A LINSTOR controller on `http` has no authentication.** Anything that reaches its port can change the cluster's storage. `examples/cluster-linstor` has it that way, which is right for a test and wrong for a real cluster.
- **The binary of `examples/cluster-linstor` can't bootstrap its real cluster.** Its module `virga/controller` applies tofu code in the middle of the bootstrap, and tofu's gate refuses a real cluster, section 6.6. A real cluster is bootstrapped by a binary without that module, with a controller brought by hand, section 6.4.

## 13. Further work

- **A lock on the cluster itself,** so an unfinished operation is visible to every operator. Not before a second operator needs it.
- **Removing a working member:** evacuate, leave the cluster cleanly, wipe. DESIGN.md covers the lost node only.
- **Importing a rebuilt node's old pool as an operation.** The drive rule only points at IncusOS's `:import-pool`. After a rejoin Incus may also need `incus admin recover` to see what the pool holds, which is unchecked.
- **A pool added to the cluster module's section of a running cluster.** Bootstrap makes each Incus pool while the founder is the only member, section 6.3, so for a pool that is added later a second bootstrap fails at `create pool <pool>`. Each member would need its storage and its own definition of the pool before the pool is created.
- **Testing with a locally built provider.** An operator who applies with one, through `dev_overrides` or a mirror in tofu's CLI configuration or from a directory such as `~/.terraform.d/plugins`, tests without it, since a test's tofu takes every provider from its registry, section 6.6. Hashing the configuration file into a layer's key and passing it on wouldn't fix that alone. The key would have to cover the provider binary a `dev_overrides` block points at, which changes with every build while the file stays the same.
- **The `Partition` and `SlowDisk` faults,** at contract depth in section 5.9.

  | Fault | What the engine does | Depth |
  |---|---|---|
  | `Partition(groups)` | nodes in different groups can't reach each other. The host still reaches all of them. | contract |
  | `SlowDisk(node, drive, limit)` | caps a drive's throughput with the disk device's `limits.read` and `limits.write` | contract |

- **Fakes for the outside world,** behind the same endpoints your providers use: a router, a DNS provider's API, backup repositories, mail, a UPS.
- **Placement as data,** the end state of section 7.3.
- **A third topology with other storage,** Ceph for one, which IncusOS deploys on its own nodes through the incus application's `ceph-initialize` and `ceph-add-drive` actions. It is the bar for calling Virga general, and for moving the API past v0.
- **Installing a build of an arbitrary IncusOS commit,** so a fix can be checked before any channel carries it. Upstream's index has the daily builds, section 10.2, and nothing between them. The lead is the route of upstream's own `make test`: an image built with test certificates, an index that `image-publisher sync` signs with them, and the ordinary `images` provider. The mirror would serve that index as it serves upstream's.
- **ZFS and thin LVM host pools, and aarch64 hosts,** each once a run has proven it.
- **Exporting and importing layers,** which a runner that starts empty would use to start from a built cluster.
- **Layers shared between the tests of one run.** It is built as one environment for each place, one test after another: the tests that start from a layer share the kept environment of their process's place, section 10.2, each restoring the layer it starts from, as a repository's own scenarios do, section 10.1. The other way is a clone on the pool in another environment, which isn't built. Both need tests whose layers have the same keys, and a test that takes a layer must not assert that the layer was built. The tests that make their own environment have other keys for the same release and topology, because each names its topology after its environment, the topology with its name is hashed into `empty`'s key, and every key above takes that one in, section 5.7. These build their own:

  | Build | Test | Why another test's layer can't stand in |
  |---|---|---|
  | `installed`, `clustered` | `TestAdapterInitAndTest` | its scenario runs in the adapter's own binary, whose module is in `clustered`'s key, and its `delete` step deletes the environment |
  | `installed` | `TestClusterBootstrap` | its `create` step asserts that the three installs ran at once, from `virga env create`'s output |
  | `installed`, one node | `TestEnvCLI`, `TestEnvCreateRace` | another topology, and each tests the create |
  | `installed`, `clustered`, older release | `TestLayerCreateAndRebuild` | its `create` step asserts `built` for both |
  | `installed`, `clustered`, release under test | `TestLayerCreateAndRebuild` | its `release` step asserts `building` for both |
  | `installed`, `clustered`, older release | `TestUpdateFromThePreviousStable` | the kept environment holds the release under test, and its `delete` step deletes the environment. Its `clustered` has another key too: `test/hooked` takes part in bootstrap and in both power operations. |

  Those are 11 builds, `installed` 7 times and `clustered` 4 times, and a full run builds each once more for every kept environment it uses. A test on the kept environment saves the two builds, 124 seconds for `installed` and about 120 for `clustered`, less a restore's 43. The two ways cost differently:

  - **A clone** needs the environment it clones from to exist, and each test deletes its own, three of them as a check. A fixture environment built only to be cloned from adds the builds it saves. A cluster's layer can be cloned into another environment only where the two have the same node addresses, and each environment has its own /24, section 8.1, so a clone has to answer for two, with other node addresses in a formed cluster. Such a layer also holds what the environment that built it gave its nodes, section 5.4: their MAC addresses, by which each node's network configuration finds its interface, and its client certificate, the only one the nodes trust. A clone has to answer for both as well.
  - **One environment for each place, one test after another,** keeps no failed test's environment to inspect once the next test on it starts, unless the run ends at the first failure, with `-failfast`. Its tests don't depend on their order, since each restores the layer it starts from.

  Sharing pays where a test takes a layer it doesn't check.
- **One copy of the source for a whole run of the system tests.** `TestLayerCreateAndRebuild`, `TestLayerRestore`, `TestLayerNamed`, `TestLayerStaleAndReused` and `TestClusterRemoveAndRejoin` work in a copy of the repository that each takes as it begins. Every other test that starts from a layer or builds one hashes the checkout itself whenever it needs a key, so an edit during a run reaches it. This isn't fixed. One way is that `just test system` takes one copy of the source as it starts and runs every package in it. That would keep an edit out of the tests' own code too, since `go test` builds a package only when it comes to it. What a file that takes part in a layer's key, section 5.7, does when it is saved during a run, from reading the code and not from a run:

  - It costs the next test on the kept environment a build of that layer and of each layer above it.
  - In the seconds between the two starts of `TestClusterRemoveByCommand` it fails the test's check that `clustered` was restored.
  - During `TestClusterBootstrap`, once its environment is there, a file in `installed`'s key fails the test's next restore of `installed`, which is refused as stale.
  - During `TestAdapterInitAndTest`, once its scenario has built `clustered`, it fails the `stale` step, which first asks for a current one.
- **An entry of `harness` that ensures a layer and stops there.** The system tests' `suite.KeptAt` repeats `harness.Start` up to `Ensure`, since phase 9d changed no engine code, and a change to one has to reach the other. With such an entry `suite.KeptAt` would call it. Not built.
- **One restore for a test on the kept environment.** `suite.KeptAt` restores `clustered`, and `harness.Start` restores it again in a test that goes on through it, the four tests of `cluster/remove` and `cluster/rejoin`. The full run of phase 9d restores `clustered` 18 times. A later change can drop the second restore where no check is about it. `TestClusterRemoveByCommand` checks that `harness.Start` restored. What the second restore costs wasn't measured.
- **A last check of `TestLayerOutsideItsSource` that needs no network.** It runs `virga env create` with no `--release`, so the command reads upstream's index before it refuses for want of a source, and one reset connection fails the test, in a full run on the runner as well. Naming the release under test in that command would spare the read, since `release.Store.Resolve` returns a stored release without one. Not tried.
- **One download of a file that two test processes miss at once.** The release store writes a file under a temporary name and renames it, so two processes that both miss it download it twice, and one copy stays. That wastes a download and is never wrong. The processes of a run in more than one environment can meet it, on a release the store doesn't have yet. A lock on the store would end it. Not built.
- **`virga env delete` of an environment whose stored topology this Virga can't read,** one with a field it doesn't know for example. It refuses, although it only has to delete the environment, since `unfinishedOn` in `cli/env.go` passes over `env.ErrSchema` and nothing else. Until then one deletes it on the branch that created it, as `docs/TESTING.md` says.
- **A package that failed without a failed test, named at the end of `test/ci log`,** one that doesn't compile for example. Today the end names tests alone, and the summary shows such a package.
- **A first re-ask of `Done` after 2 seconds,** section 5.6. In the operation records of two complete runs of `just test system`, bootstrap, join and update ran 187 steps a run. 184 of them took under 2 seconds from their start to done, 59 seconds together, so their `Done` held when it was first asked. The other 3 are the update's reboots, 21 to 30 seconds each, whose `Done` held at the second or third re-ask because a reboot takes that long. No step's `Done` held at the first 10 second re-ask, so a first re-ask after 2 seconds saves 0 seconds a run. One wait held at its first re-ask, `node-3 is ready and back in the cluster` after 10.3 seconds.
- **Observations while a member is down.** An observation tries every route to a node whose own dial just failed, and the cluster module dials it again, since only a host that took a request is remembered, section 5.5. In a traced power-off that observed its members, node-2's read cost 5 seconds for the dial of its address, 10 for `?target=node-2` through node-1, and 5 for its fallback listener on 8445, one after the other, and the cluster module's `?target=` reads of its pools came on top. Those that pay are the tests with a node down: `TestClusterRemoveAndRejoin`, `TestClusterRemoveByCommand`, `TestClusterRemoveByHand` and `TestClusterStartLeavesALostNodeDown`, whose node-1 is killed for most of each, `TestUpdateFromThePreviousStable` in its reboots and in its `reinstall` step, and every power-off's one observation at the end, 19 seconds. In the second of the two runs measured, section 14, requests to a fallback listener or with `?target=` that failed after 2.5 seconds or more were 74 with 320 seconds in `TestLoseANode` and 25 with 158 seconds in `TestUpdate`. These sums count requests that ran side by side each in full, and include the tests' power-offs, which phase 9c shortens.
- **A nightly on the tests that face the build alone,** with the full suite left to System tests. A choice left open. The nightly runs the full suite for now, section 10.2.
- **What the forge does with a run that waits when another is started in its group.** The workflows that run the system tests share one concurrency group, section 10.2. The case that matters is a merge during a run while a nightly waits. If the forge keeps one waiting run a group, the merge's run displaces the nightly, and that night's daily build goes untested. Whether more than one can wait isn't known. It wasn't tried, and is looked at the first time it happens.
- **A wrong `true` for Secure Boot detected** from the console's `Access Denied -- rejected probably by Secure Boot`, as a wrong `false` is from its line, section 5.2.
- **Typed OVN database access** through generated libovsdb bindings.
- **A reinstalled node's chassis told from the one it had before,** where the two have the same host name. `ChassisComplete` can't, and only the join's gate refuses it, section 6.5. An OVN network with an uplink has a gateway group in the northbound database, whose members Incus names by the chassis each member really has. One that the southbound database doesn't list would show it.
- **A missing port that a managed network hides.** The module asks for the state of an uplink's bridge by the device's name, and a managed OVN network of that name answers in its place, so the uplink passes for one without a bridge. Asking for the uplink's own state would tell, section 6.5.
- **Centrals that show only an IPv6 address at first,** which read as outside the cluster for that look, section 6.5. Only an address of the key's family would have to count.
- **One of each helper in this repository.** `within` and `waitDone` of the area `ovn` are near copies of `eventually` in `test/system/update` and of `suite.OutcomeAt`, and `report` in `ovn` is the third copy of what `cluster` has as `join` and `linstor` as `report`. `.golangci.yml` has room for the module path of one example, `cluster-linstor/virga`. So in `examples/cluster-ovn/virga/main.go` only a comment behind the import of the example's own package keeps `just fmt` from moving it among the standard library's.
- **What an install that runs out of time shows.** The wait for the node to be ready, `waitReady` in `install/install.go`, ends after 15 minutes with the node's last answer and the last lines of the incus-osd journal, which it reads through the VM's agent. `virga env start` ends with the same wait. When the agent doesn't answer, the error leaves those lines empty and doesn't say why. It has nothing of the machine's console, and a test deletes the environment afterwards, so nothing is left to look at. That happened once, in `TestEnvCreateRace`, phase 10d. The wait could print the whole diagnosis of section 7.4, or only that the agent gave no answer and the console's last lines. It concerns every install, a replaced node's no more than another's.
- **An image that trusts the certificate a bootstrap will present.** A bootstrap with `--cluster <name>` presents `clientcerts/<name>.crt` when the client has it with its key, and `virga incusos media --remote <name>` refuses a remote the client lacks, section 7.2, so no image can trust that certificate before the cluster is formed. The command could take a name with such a pair too. Without the pair the bootstrap presents `client.crt`, which every image trusts, and a replaced node's cluster has its remote.
- **A layer built by a module that the adapter's `main` package declares.** Its key asks `go list` for a package named `main`, which fails, section 5.7. A module in a package of its own, as the examples have theirs, builds one. The packages of the environment files' writers are named right already.
- **A named layer that holds the state its machines were taken with.** An apply whose state is over the allowance fails, and what is kept is then the path of a file, section 5.5. A named layer taken after it holds that path. A later apply of the same run overwrites the file, so after a restore of the layer an apply starts from a state newer than the machines, and nothing says so. Such a layer could be refused, or take the state with it.
- **A staging that never empties a repository in a subdirectory of a checkout.** `Stage` refuses to empty a directory that holds a `.git`, section 7.3, which such a repository doesn't. With its two directories swapped it empties one all the same, when the earlier copy is in a checkout too, as under a state directory in a versioned home. Only a mistake in Virga swaps them. A refusal of every copy inside a checkout would refuse that home, so something else has to tell a copy from a repository.
- **A layer that keeps the list of lost nodes,** so a test can take one with a node lost, section 5.7, and several scenarios can start from it. The manifest would hold the list as it holds what modules keep, and a restore would set it. No scenario of phase 13 needs one, since each loses its node and replaces it in one run.
- **Refusing a root that reads another state,** as section 6.6 has the rule. The providers that a root needs don't tell, since `terraform_data` belongs to the built-in provider as `terraform_remote_state` does. So it takes a look at the code of the root and of its modules.
- **A daemon with an API,** on top of the library, if environments ever need to outlive their users' sessions.
- **A run for each new stable release that starts by itself,** and on a pull request the tests quick enough for it. A stable release is tested by the first run of System tests after it, which a push to `main` or someone by hand starts, section 10.2.
- **System tests on a hosted runner,** with nested KVM or with a remote Incus server, for a repository that has no runner of its own.
- **A remote Incus server,** with the mirror in an instance on the test LAN and install media uploaded through the API.
