# Further work

The detail of ten items under [Further work](../../ROADMAP.md#further-work), which says each in a sentence or two and links to its heading here. None of them has a phase yet.

## What an install that runs out of time shows

The wait for the node to be ready, `waitReady` in `install/install.go`, ends after 15 minutes with the node's last answer and the last lines of the incus-osd journal, which it reads through the VM's agent. `virga env start` ends with the same wait. When the agent doesn't answer, the error leaves those lines empty and doesn't say why. It has nothing of the machine's console, and a test deletes the environment afterwards, so nothing is left to look at. That happened once, in `TestEnvCreateRace`, phase 10d. The wait could print the whole diagnosis of [Logging and error reporting](2026-12-29-logging-and-errors-design.md), or only that the agent gave no answer and the console's last lines. It concerns every install, a replaced node's no more than another's.

## Observations while a member is down

An observation tries every route to a node whose own dial just failed, and the cluster module dials it again, since only a host that took a request is remembered, [The model and checks](2026-12-29-model-and-checks-design.md). In a traced power-off that observed its members, node-2's read cost 5 seconds for the dial of its address, 10 for `?target=node-2` through node-1, and 5 for its fallback listener on 8445, one after the other, and the cluster module's `?target=` reads of its pools came on top. Those that pay are the tests with a node down: `TestClusterRemoveAndRejoin`, `TestClusterRemoveByCommand`, `TestClusterRemoveByHand` and `TestClusterStartLeavesALostNodeDown`, whose node-1 is killed for most of each, `TestUpdateFromThePreviousStable` in its reboots and in its `reinstall` step, and every power-off's one observation at the end, 19 seconds. In the second of the two runs measured, [Phase 9c: faster system tests](2026-12-24-phase-9c-faster-system-tests-design.md), requests to a fallback listener or with `?target=` that failed after 2.5 seconds or more were 74 with 320 seconds in `TestLoseANode` and 25 with 158 seconds in `TestUpdate`. These sums count requests that ran side by side each in full, and include the tests' power-offs, which phase 9c shortens.

## A first re-ask of `Done` after 2 seconds

A step's `Done` would first be asked again after 2 seconds and not after 10, [Operations](2026-12-29-operations-design.md). In the operation records of two complete runs of `just test system`, bootstrap, join and update ran 187 steps a run. 184 of them took under 2 seconds from their start to done, 59 seconds together, so their `Done` held when it was first asked. The other 3 are the update's reboots, 21 to 30 seconds each, whose `Done` held at the second or third re-ask because a reboot takes that long. No step's `Done` held at the first 10 second re-ask, so a first re-ask after 2 seconds saves 0 seconds a run. One wait held at its first re-ask, `node-3 is ready and back in the cluster` after 10.3 seconds.

## A named layer that holds the state its machines were taken with

An apply whose state is over the allowance fails, and what is kept is then the path of a file, [The model and checks](2026-12-29-model-and-checks-design.md). A named layer taken after it holds that path. A later apply of the same run overwrites the file, so after a restore of the layer an apply starts from a state newer than the machines, and nothing says so. Such a layer could be refused, or take the state with it.

## Testing with a locally built provider

An operator who applies with a locally built provider, through `dev_overrides` or a mirror in tofu's CLI configuration or from a directory such as `~/.terraform.d/plugins`, tests without it, since a test's tofu takes every provider from its registry, [tofu](2026-12-29-module-tofu-design.md). Hashing the configuration file into a layer's key and passing it on wouldn't fix that alone. The key would have to cover the provider binary a `dev_overrides` block points at, which changes with every build while the file stays the same.

## A staging that never empties a repository in a subdirectory of a checkout

`Stage` refuses to empty a directory that holds a `.git`, [Working with your HCL](2026-12-29-seam-design.md), which a repository in a subdirectory of a checkout doesn't. With its two directories swapped it empties such a repository all the same, when the earlier copy is in a checkout too, as under a state directory in a versioned home. Only a mistake in Virga swaps them. A refusal of every copy inside a checkout would refuse that home, so something else has to tell a copy from a repository.

## Layers shared between the tests of one run

Sharing is built as one environment for each place, one test after another: the tests that start from a layer share the kept environment of their process's place, [Virga's own tests](2026-12-29-own-tests-design.md), each restoring the layer it starts from, as a repository's own scenarios do, [The harness](2026-12-29-harness-design.md). The other way is a clone on the pool in another environment, which isn't built. Both need tests whose layers have the same keys, and a test that takes a layer must not assert that the layer was built. The tests that make their own environment have other keys for the same release and topology, because each names its topology after its environment, the topology with its name is hashed into `empty`'s key, and every key above takes that one in, [Layers and the cache](2026-12-29-layers-design.md). These build their own:

| Build | Test | Why another test's layer can't stand in |
|---|---|---|
| `installed`, `clustered` | `TestAdapterInitAndTest` | its scenario runs in the adapter's own binary, whose module is in `clustered`'s key, and its `delete` step deletes the environment |
| `installed` | `TestClusterBootstrap` | its `create` step asserts that the three installs ran at once, from `virga env create`'s output |
| `installed`, one node | `TestEnvCLI`, `TestEnvCreateRace` | another topology, and each tests the create |
| `installed`, `clustered`, older release | `TestLayerCreateAndRebuild` | its `create` step asserts `built` for both |
| `installed`, `clustered`, release under test | `TestLayerCreateAndRebuild` | its `release` step asserts `building` for both |
| `installed`, `clustered`, older release | `TestUpdateFromThePreviousStable` | the kept environment holds the release under test, and its `delete` step deletes the environment. Its `clustered` has another key too: `test/hooked` takes part in bootstrap and in both power operations. |

Those are 11 builds, `installed` 7 times and `clustered` 4 times, and a full run builds each once more for every kept environment it uses. A test on the kept environment saves the two builds, 124 seconds for `installed` and about 120 for `clustered`, less a restore's 43. The two ways cost differently:

- **A clone** needs the environment it clones from to exist, and each test deletes its own, three of them as a check. A fixture environment built only to be cloned from adds the builds it saves. A cluster's layer can be cloned into another environment only where the two have the same node addresses, and each environment has its own /24, [The topology](2026-12-29-topology-design.md), so a clone has to answer for two, with other node addresses in a formed cluster. Such a layer also holds what the environment that built it gave its nodes, [Installing IncusOS](2026-12-29-installing-incusos-design.md): their MAC addresses, by which each node's network configuration finds its interface, and its client certificate, the only one the nodes trust. A clone has to answer for both as well.
- **One environment for each place, one test after another,** keeps no failed test's environment to inspect once the next test on it starts, unless the run ends at the first failure, with `-failfast`. Its tests don't depend on their order, since each restores the layer it starts from.

Sharing pays where a test takes a layer it doesn't check.

## One copy of the source for a whole run of the system tests

`TestLayerCreateAndRebuild`, `TestLayerRestore`, `TestLayerNamed`, `TestLayerStaleAndReused` and `TestClusterRemoveAndRejoin` work in a copy of the repository that each takes as it begins. Every other test that starts from a layer or builds one hashes the checkout itself whenever it needs a key, so an edit during a run reaches it. This isn't fixed. One way is that `just test system` takes one copy of the source as it starts and runs every package in it. That would keep an edit out of the tests' own code too, since `go test` builds a package only when it comes to it. What a file that takes part in a layer's key, [Layers and the cache](2026-12-29-layers-design.md), does when it is saved during a run, from reading the code and not from a run:

- It costs the next test on the kept environment a build of that layer and of each layer above it.
- In the seconds between the two starts of `TestClusterRemoveByCommand` it fails the test's check that `clustered` was restored.
- During `TestClusterBootstrap`, once its environment is there, a file in `installed`'s key fails the test's next restore of `installed`, which is refused as stale.
- During `TestAdapterInitAndTest`, once its scenario has built `clustered`, it fails the `stale` step, which first asks for a current one.

## A system test of the import on a cluster with LINSTOR

`virga init --cluster` writes the linstor section when Incus uses a LINSTOR controller and has one pool on it, [Phase 12d](2026-12-29-phase-12-a-running-cluster-design.md#the-linstor-section). Unit tests prove that part on the recorded model `test/models/linstor.json`, and one import of a real cluster with a controller, one pool on LINSTOR, three nodes with storage and one diskless node wrote the section that was written by hand before. The model has neither the place count of a resource group nor the IncusOS pool under a storage pool, so the tests set both by hand.

No test runs `virga init --cluster` on a cluster with a LINSTOR controller. `TestAdapterInitFromACluster`, which runs the command on a virtual cluster, has one without LINSTOR. For the proof, a system test needs a cluster with a controller, and no system test has one. The examples have one, but they are repositories to copy and not test rigs. The test then imports that cluster and asserts that the written section is the one that built it, and that `linstor.described` passes with it. No live cluster showed an import that writes no section, which is a cluster with two pools on LINSTOR or one with the key unset, so the test has those cases too.

## What the forge does with a run that waits when another is started in its group

The workflows that run the system tests share one concurrency group, [Virga's own tests](2026-12-29-own-tests-design.md). The case that matters is a merge during a run while a nightly waits. If the forge keeps one waiting run a group, the merge's run displaces the nightly, and that night's daily build goes untested. Whether more than one can wait isn't known. It wasn't tried, and is looked at the first time it happens.
