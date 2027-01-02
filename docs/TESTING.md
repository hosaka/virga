# How Virga is tested

This document says how to run and write the tests for Virga.

## What a branch runs

```bash
just check
just test unit
just test system <area>...
```

- **`just test unit`** runs the unit tests. `just test` alone does the same.
- **`just test system <area>...`** runs the areas the branch touches, on the development workstation.
- **A change to a module** touches the areas that name it in the last column of the table below, and so does one to `internal/adapter`, `cmd/virga`, `test/ci`, `test/pick` or `.forgejo/`.
- **A change to any other package** is a change to the engine and touches every area.
- **A change under `test/system/`** touches the area of its directory, and one to `test/suite`, the helpers the areas share, touches every area.
- **A change to `linstor` or `tofu`** touches no area. Its proof is an example, at the end of this file.
- **A change to `ovn`** touches the area `ovn`, and the example `cluster-ovn` is part of its proof.
- **A plan's proof** names the areas it ran, each with its time.

## Where the full run happens

The whole suite runs on the CI runner after a merge, by the System tests workflow, on the newest release of the stable channel. A push that changes only documentation or the markdown files does not start a full run.

The whole suite runs in two more ways:

- **System tests** can be started by hand too, for a branch, from the repository's Actions page, with an optional `release` and an optional `envs`, how many environments the run uses at once.
- **System tests daily** starts by itself each night, on the newest build of the daily channel.

A full run takes the runner for 40 to 110 minutes, so nobody starts one per commit. Start System tests for the branch when a change should pass the whole suite before it is merged, unless no changes were made to the functionality of Virga. [A runner for the system tests](#a-runner-for-the-system-tests) below says how to set up the runner.

### How many environments to give the runner

The repository's Actions variable `VIRGA_SYSTEM_ENVS` says how many environments a run uses at once, 1 when it is unset. This is what a full run took on a runner with 12 CPUs, a virtual machine:

| Environments | Time | Time saved | RAM used at most | CPUs used on average | CPUs used at most |
|---|---|---|---|---|---|
| 1 | 96 min | | 7 GiB | 1.6 | 4.4 |
| 2 | 61 min | 36% | 13 GiB | 3.7 | 8.2 |
| 3 | 47 min | 51% | 17 GiB | 5.8 | 11.5 |
| 4 | 43 min | 55% | 22 GiB | 7.7 | 12 |

- **The area `ovn` isn't in these times.** It adds about 13 minutes in one environment.
- **Count 4 CPUs and 12 GiB of memory for each environment.** A run used less memory than that, but 12 GiB is what its three nodes may take.
- **More environments help less and less.** On this runner 3 is the best choice: with 4 all the CPUs were busy at times, and the run was only 4 minutes shorter.

## A runner for the system tests

A runner that runs `just test system` for the workflows is the host of a virtual cluster. So it needs everything that [Requirements](SPEC.md#requirements) asks of such a host. This section says what it needs in addition.

Virga expects a runner that this repository has to itself, and a job that runs on the host.

The job runs on the host, and not in a container, because of the network. The mirror is the part of Virga that serves a release to the nodes. It listens on the address of the bridge of the environment, and the tests connect to the nodes over that bridge. So the tests must run in the network namespace in which the Incus daemon makes its bridges. A job on the host does. A job in a container has a namespace of its own. Forgejo's runner sets the network for all of its jobs at once, and it ignores `--network` in the container options of a job. This was seen on runner 13.2.

The repository has the runner to itself for two reasons. A run holds the machine for 40 to 110 minutes. And the job of a run is root on a host that has KVM and the Incus daemon. A runner that is registered for this repository alone gives neither the wait nor the host to the jobs of another repository.

### What the runner needs

| The runner needs | Why |
|---|---|
| Incus 7.0 or newer, [Incus and IncusOS](SPEC.md#incus-and-incusos), installed on the host as a service that keeps running after a job ends | The package of a distribution can be older. Debian 13 has 6.0. Incus brings QEMU, the UEFI firmware and swtpm, which [Requirements](SPEC.md#requirements) asks for. A run first deletes what an earlier run left. |
| The `virga` remote in the Incus client configuration of the user that runs the jobs | Virga builds virtual clusters only on the Incus server behind this remote. When you set up the runner, add it one time: `incus remote add virga unix://`. |
| The cache directory of that user, kept between jobs, with about 33 GB | It holds the release store. "The cache directory" below has the numbers. |
| Room for the pool: 200 GiB where Incus keeps its loop files, or a btrfs pool that exists already and that `VIRGA_POOL` names | "The pool" below says how much the tests can use. |
| Memory that belongs to the runner for the whole run: 12 GiB for each environment that runs at the same time, and room for the daemon, the build and the page cache | The reference topology takes 12 GiB. If a node loses its memory during a test, the run fails, and the failure looks like a fault of Virga. |
| 4 CPUs for each environment that runs at the same time | The table above shows what a run used. |
| One job at a time | A run starts by deleting every environment on the daemon, and that includes the environments of another run. |
| A time limit for the job that a whole run fits in | `just test system` stops a package of the tests at 60 minutes, and it has no limit for the whole run. The workflows give the job 170 minutes. |
| git, curl and Node on the host | The actions of the workflow run on the host. Go and `just` come from mise. |
| The internet | The tests read the index and the files of upstream, and the node that `TestInstallFromMedia` installs follows its default provider. The area `ovn` takes images from `images.linuxcontainers.org`, and packages from `pkgs.zabbly.com` and the mirrors of Debian. "Running them" below says more. |

### The pool

For each environment that runs at the same time, the pool can hold two environments: the kept environment, and the environment that a test makes. Each of the two can grow to 162 GiB at most. The disks are thin, so the environments use less.

The loop file that Virga creates is sparse, and 200 GiB is the most that it can grow to. If the loop file is on a file system of its own, it cannot fill the file system that the runner works on. A btrfs pool that has a disk to itself cannot fill it either.

### The cache directory

The cache directory holds the release store. Beside the store it holds the files that name the release that last passed the tests on each channel. The store takes most of the room, and these are its numbers:

- A release is about 4.3 GB.
- The release under test is 3.9 GB more, about 8.2 GB, because `TestInstallFromMedia` downloads its raw image.
- A nightly run is a run of System tests daily. If the store held nothing else, a nightly run that passes leaves three releases, about 17 GB: the daily build that it tested, the stable release that it took as the older release, and the stored stable release before that one.
- A run of System tests on a stable release that passes leaves two releases there.
- A run of System tests between two nightly runs tests the newest stable release. That release is in the store already, so the run adds only its raw image, 3.9 GB. The store then holds about 21 GB.
- The next nightly run adds the new build under test, 8.2 GB. While it runs, `TestInstallFromMedia` also makes an image beside the store, which is about as large as the raw image, 3.4 GB. This is about 32 GB in all.

The 33 GB are enough for all of this while no build fails. They are not enough for more. A new stable release that a run takes as the older release adds 4.3 GB until the run passes. A run that fails deletes nothing. So each build that failed stays until a later run passes, and each can take 8.2 GB.

### The configuration of the host

The workflows name no host. They read the configuration of the host from the Actions variables of the repository:

- `VIRGA_SECUREBOOT` is the Secure Boot configuration of the host, [The substrate](superpowers/specs/2026-12-29-substrate-design.md).
- `VIRGA_POOL` is the btrfs pool of the host to use.
- `VIRGA_SYSTEM_ENVS` is the number of environments that run at the same time. Give the number that the runner has the memory, the CPUs and the pool for. When the variable is unset, it is 1.
- `VIRGA_FIRMWARE_COMMAND` is a command that prints the version of the firmware that the daemon uses. The summary of a run shows it. The Incus API gives its own version and the version of QEMU, but nothing gives the version of the firmware.

### The firewall

Incus keeps firewall rules of its own. It has an nftables table with rules for its bridges only, and the bridge of an environment exists only while the environment exists.

If the firewall of the host drops packets by default, it must let the nodes connect to the address of the bridge on any port, because the mirror listens there. It must also forward and masquerade what the nodes send out. Every host of a virtual cluster needs this, [Requirements](SPEC.md#requirements). The development workstation needed no change to its firewall for it.

A second container runtime on the host is the usual cause of a conflict. Docker sets the policy of the forward chain to drop, and then you must allow by hand what the bridges of Incus need. A runner that the repository has to itself has no other runtime.

### A runner that is a virtual machine

A runner can be a virtual machine. The nodes are then guests of a guest. The tests of Virga start containers in the nodes and never a virtual machine, so a runner needs no more than these two levels.

Such a runner needs this from its hypervisor:

- Nested virtualization is on, and the runner gets a CPU model that has the virtualization extension. In practice this is the CPU model of the host. `/dev/kvm` in the runner shows both.
- The memory of the runner is fixed, with no ballooning. A hypervisor that takes memory back from the runner takes it from nodes that run. With no swap, the kernel of the runner then kills a node.
- The file system of the pool is a disk of its own from the hypervisor. You can then size, wipe and replace it without the system disk of the runner.

The nodes boot the firmware that the Incus of the runner ships, whatever firmware the hypervisor has. `VIRGA_SECUREBOOT` follows the package that the Incus of the runner comes from. A package that brings its own QEMU and firmware decides its value, whatever the distribution under it.

A run takes longer than on hardware. On the runner below, a run in two environments took 61 minutes. The development workstation took 43 minutes for the same tests. The table above has the times for other numbers of environments.

The runner that this was seen on is a virtual machine with Debian 13 and kernel 6.12. Its Incus 7.8 comes from Zabbly's package, which brings its own QEMU 11.2 and UEFI firmware, and swtpm in its `incus-base`. `VIRGA_SECUREBOOT` is `false` there, and the pool is a btrfs pool that existed already, on a disk of its own.

## The areas

An area is a directory under `test/system/` that holds one or more Go packages. The tests of a package run one after another in a process of their own, and packages can run side by side, with `VIRGA_SYSTEM_ENVS` below.

A test starts from nothing, from an environment of its own, or from the layer `clustered` of a kept environment, which has a section below.

| Area | Packages | Covers | Tests | Starts from | Minutes | A change to these touches it |
|---|---|---|---|---|---|---|
| `host` | `host` | the pool, projects, the bridge, one machine, the Secure Boot setting | the 7 `TestHost…` | nothing | under 1 | the engine |
| `env` | `env/cli`, `env/create` | create, delete, the lock, the schema, snapshots, the CLI on one node | the 12 `TestEnv…` | nothing, `TestEnvCLI` and `TestEnvCreateRace` install one node | 7 | the engine |
| `install` | `install/node`, `install/media` | an install, media, the pin, Secure Boot, the interface's name, upstream's index | the 6 `TestInstall…` | nothing, one node each, but for the test of the index, which installs none | 10 | `incusos`, the engine |
| `layer` | `layer/rebuild`, `layer/restore` | create at a layer, rebuild on another release, restore, stale and reused, outside the source, named layers | the 5 `TestLayer…` | the kept `clustered`. `TestLayerCreateAndRebuild` builds its own twice, since it asserts both builds and the deletion. | 16 | the engine |
| `cluster` | `cluster/remove`, `cluster/rejoin`, `cluster/bootstrap`, `cluster/power`, `cluster/storage` | bootstrap, join, power-off and power-on, a lost node removed three ways and rejoined, a start with a lost node, pools that differ from node to node | the 8 `TestCluster…` | the kept `clustered`. `TestClusterBootstrap` creates its own, since it asserts that three installs run at once. `TestClusterStorageNode` creates its own, since it needs another topology. | 36 | `cluster`, the engine |
| `update` | `update` | an update from the previous stable, detached, a reinstall after it, a reboot | `TestUpdateFromThePreviousStable` | its own, on the older release with `test/hooked` | 12 | `incusos`, the engine |
| `ovn` | `ovn` | OVN with a central down, a member's reboot, power-off and power-on, a node that joins again | the 2 `TestOVN…` | the kept `clustered` | 12 | `ovn`, the `install.sh` of `examples/cluster-ovn`, the engine |
| `adapter` | `adapter` | the launcher, `virga init`, `virga test`, a topology that is read from a running cluster | the 2 `TestAdapter…` | their own. `TestAdapterInitAndTest` builds it by its scenario. `TestAdapterInitFromACluster` needs another topology. | 7 | `internal/adapter`, `cmd/virga`, the engine |
| `ci` | `ci` | `test/ci clean` | `TestCIClean` | nothing. It takes the whole host and deletes the kept environments. | under 1 | `test/ci`, `test/pick`, `.forgejo/`, the engine |

The minutes are from the development workstation, each area alone in one environment, with the kept environment's layers current. Those of `install` include the first download of the raw image.

`linstor` and `tofu` have no area. Their proof is an example.

What some of the tests do. The older release is the newest stable one before the release under test.

- **`TestEnvCLI`** installs one node through the CLI, finds in the list that it runs, how old it is and where it was created from, opens a shell on it, which then counts as work by hand, reads it in every format, times out two waits and records three models.
- **`TestInstallUpstreamIndexVerifies`** verifies upstream's live index against the embedded root.
- **`TestInstallNamesTheInterface`** installs a node from a topology whose list of networks has the parent `lan`. It finds the node with a bridge of that name and without `uplink`, then creates a `physical` network on the bridge.
- **`TestInstallFromMedia`** builds an install image with `incusos.Media`, installs a machine from it, and reads the node at the address of its network seed with the client's certificate. The node follows its default provider. The image is made beside the release store, since it takes gigabytes, and goes with the test.
- **`TestLayerCreateAndRebuild`** creates its environment at `clustered` on the older release and starts it with `harness.Start` and `VIRGA_RELEASE` unset, which has to restore the layer on the environment's own release. Then it rebuilds it on the release under test, prunes the older layers and deletes it.
- **`TestLayerRestore`** restores `clustered` over another topology, by `harness.Start` and with a node lost.
- **`TestLayerStaleAndReused`** edits its copy of the repository, which makes `clustered` stale, and reuses the layer.
- **`TestLayerOutsideItsSource`** runs command lines outside the repository, where no layer has a key.
- **`TestLayerNamed`** takes a named layer by the command line and by a test, lists it and deletes it, and finds one taken on another refused.
- **`TestClusterBootstrap`** creates the reference topology's environment through the CLI, its three nodes installed at once as the layer `installed`. It kills a bootstrap and resumes it, then restores `installed` and starts it again to bootstrap with another founder, to join a node with its drive wiped and to fail a join. It records three models on the way. Its `founder` step kills a bootstrap first, and the restore abandons it.
- **`TestClusterPowerOffAndOn`** powers the cluster off and on, with a probe that its `stop` step stops and its `start` step starts. In between a start with a deadline of one second times out. Its `evacuated` step evacuates a member, asks another member's IncusOS through it and restores it. Its `no quorum` step then stops two machines by force, finds `virga env stop` say that it runs no power-off, and starts the cluster again, where the probe has to run again.
- **`TestClusterRemoveAndRejoin`** loses a node of a cluster with a `physical` network: killed, started again and its removal refused, killed again and removed, reinstalled and joined again, with a probe's marker on a surviving member. It records two models, then takes a named layer of the rejoined cluster and starts from it.
  - Its `old pool` step finds the join stopped by the pool that the node's drive has from before the reinstall.
  - Its `leftover` step makes the node's storage ready itself, since Incus creates a joining node's pools before its networks. Then it sends a join request of its own without the network's parent. Incus refuses it and leaves the pool `data` in the node's own Incus.
  - Its `rejoin` step goes on with the join. It wants the clear step to delete that pool and the storage step to make the pool's volume again. The step after it finds the network on the node with its parent.
- **`TestClusterRemoveByCommand` and `TestClusterRemoveByHand`** do the same removal by an external command and by hand. Both use the `incus` command, through the client configuration Virga writes.
- **`TestClusterStartLeavesALostNodeDown`** removes a lost node, stops the environment and finds the node left down at `virga env start`.
- **`TestClusterStartRefusesALostMember`** loses a node, stops the environment by force and finds `virga env start` refused with no operation left unfinished, then removes the node and starts the environment.
- **`TestClusterStorageNode`** starts from a cluster in which node-1 has two data drives and the other nodes have none. The pools `data` and `bulk` are on the drives of node-1, and on the other nodes they are volumes in IncusOS's pool `local`. The pool `late` is a volume in `local` on every node. Bootstrap creates `data` and prepares the storage of the other two. The test then reads each of these volumes in `local` from the nodes: `data` has the quota of the topology, and `bulk` and `late` have none. It creates `bulk` and an Incus pool `local` through the Incus API, as the code of a repository does, and compares the source of each pool on each member with a table in the test. Then it kills node-3, removes it and reinstalls it. It defines `late` on the two members that are left and doesn't create it, so node-3 joins again while that pool is `Pending`. After the join, node-3 has `data`, `bulk` and `local` with the same sources, and its volume `data` has its quota again. At the end the test defines `late` on node-3 and creates it, and finds the cluster healthy and `late` on every member with its source.
- **`TestUpdateFromThePreviousStable`** installs the reference topology at `clustered` on the older release and updates it to the release under test.
  - Its `staged` step finds the pinned cluster's update refused, offers the newer release with `c.Offer`, stages it with `--stage-only` while a watcher notes how each member is read, and records `three-staged.json`.
  - It starts a probe on node-2, takes the reboot order and the probe's note from a dry run, detaches the update and waits for it in pieces. Then it checks a test module's hooks, the releases, the cluster's health and the probe's marker.
  - The detached update's process is the test binary started again. When `VIRGA_DETACHED` is set, `suite.Main` runs it as Virga with the setup that this package's `TestMain` passes.
  - Its `reinstall` step kills node-3, removes it, reinstalls it with `virga env reinstall` and joins it again with its drive wiped. It finds the environment recorded at the older release before the reinstall and at the newer one after it, and the node installed on the newer one.
  - Its last steps reboot node-2 alone and delete the environment.
- **`TestOVNRebootAndPowerCycle`** runs OVN's three centrals in a project of their own, one on each member, where a volume on the member's own pool keeps each. A network without an uplink is beside one with an uplink. With a central stopped `virga ovn raft` fails and the reboot of a member is refused. Then it reboots the member whose central leads the southbound database, and powers the cluster off and on.
- **`TestOVNNodeJoins`** runs the centrals on node-1 and node-2, loses node-3, removes it and installs it again. Its join is refused until the old chassis is deleted. After the join a container on node-3 reaches one on node-1 over OVN.
- **`TestAdapterInitAndTest`** builds the launcher from the checkout, creates an adapter with `virga init --virga`, adds a module of its own to it and runs its scenario with `virga test`, which builds an environment up to `clustered`. It then powers the cluster off by hand, finds `virga test` refused with the record as it was, and has `virga test --replace` replace the cluster. An edit to the module makes `clustered` stale and names the package.
- **`TestAdapterInitFromACluster`** starts from a cluster whose pool `data` is on a drive of node-1, and on the other nodes a volume in IncusOS's pool `local` with a quota. It sets a secret in the configuration of node-1's provider and creates a `physical` network. Then it names the cluster by an Incus remote, as a user names a real cluster, in a client configuration that the test makes for itself. `virga init --cluster` reads the topology through that remote. The test compares the nodes, the drives, the pools, the networks and the `hardware` of each node with what built the cluster. It finds the secret left out and named, and `virga incusos media` refused for that node. At the end `virga status --cluster` has no difference to show, and of its checks only `incusos.trusted` fails, since IncusOS calls a virtual node degraded.
- **`TestCIClean`** runs `test/ci clean` after it has made an environment whose lock names a holder on another host, a project that isn't Virga's, a state directory and an image as a media test leaves one. Without `VIRGA_CI_CLEAN` the command exits 2 with a line on stderr that names the variable and what `clean` deletes, and deletes nothing. With it the environment, the state directory and the image go, and the project stays. `clean` deletes every environment on the `virga` remote, so the test skips where the remote holds one that is neither its own nor a kept one, as a developer's machine may. Otherwise it deletes the kept ones itself first. It takes the whole host: it waits until no other system test has an environment, and the others wait for it.

## Running them

```bash
just test system cluster                                            # one area
just test system layer cluster                                      # two areas
just test system cluster -run TestClusterBootstrap                  # one test
just test system env install -run 'TestEnvCLI|TestInstallOneNode'   # tests of two areas
just test system cluster -failfast                                  # stop at the first failure
VIRGA_SYSTEM_ENVS=2 just test system cluster                        # in two environments at once
just test system                                                    # the whole suite
```

- **The areas come first and go test's arguments after them.** The recipe refuses with exit code 2, before any test starts, an area it doesn't know, an area's name after the first flag, any other word that is neither a flag nor a flag's value, one of the five flags below without its value, `-args` and `--`, and a `VIRGA_SYSTEM_ENVS` that isn't a whole number from 1 up. So `just test system nosuch` and `just test system -v layers` run nothing, and neither does `just test system -run host`, since an area's name is refused as a flag's value too.
- **A flag's value is written `-flag=value`,** `-shuffle=on` for one. Only `-run`, `-skip`, `-list`, `-count` and `-timeout` can have theirs as the next word.
- **`-run` and `-skip` pick among the tests of the areas named.** With no area named, every package is built and started, also those in which they pick nothing. So name the areas too.
- **`just test system` alone is a full run.** `ci` runs first and by itself, in any run that has it, and the other packages start longest first. `TestCIClean` deletes the kept environments, so a full run starts from nothing. Where that test skips they stay, and its SKIP line names the environments it skipped for.
- **`-failfast` stops a package at its first failed test and starts no further package.** Those that run already go on, and after a failed `ci` none of the others start. The failed test's environment is left for a look when it is a kept one, since no later test restores over it. A test that makes its own environment deletes it when it fails too, and leaves its log.
- **`VIRGA_SYSTEM_ENVS` is how many environments the tests use at once.** It is 1 when unset, since an environment takes 12 GiB of memory. "How many environments to give the runner" above has what more of them save.
  - The host has as many places as the number says, numbered from 1. A package's process takes the lowest free one when a test first asks for an environment, and holds it until the process ends. A process whose tests ask for none takes none.
  - A process that finds every place taken waits for one and says who has them, `waiting for an environment, 1 of 1 in use: cluster/remove (pid 4711)` for one.
  - The places are the host's, whatever started the tests, so a second run beside the first is safe. It waits wherever it needs a place that the first one has. A run at 1 only ever takes place 1.
  - A place is a lock on a file in `$TMPDIR/virga-system`. Two runs with different `TMPDIR`s don't see each other's.
- **The recipe stops a package at 60 minutes,** with `-timeout`, and the wait for a place counts. A process that has waited for half of the time it had left gives up, and its test fails with who has the places. A `-timeout` of your own replaces the recipe's.
- **The whole suite takes about 100 minutes in one environment and 50 in two** on the development workstation. The runner's times are above.
- **Without `just`,** give `go test` what the recipe does: `CGO_ENABLED=0 go test -v -tags system -count=1 -p 1 -timeout 60m ./test/system/cluster/...`. `-p` is how many packages it starts at once, so it goes with `VIRGA_SYSTEM_ENVS`. With a higher `-p` the packages over the number only wait, and with `-p` over 1 `go test -v` prints a package's output when the package ends, so you don't see it wait. Without `-timeout` `go test` stops a package at 10 minutes, less than `update` takes. Run `./test/system/ci/` in a command of its own, since it waits for every other package.
- **The tests are built with `CGO_ENABLED=0`,** statically linked, which the probe needs.

What a run needs, beside what [Requirements](SPEC.md#requirements) asks of the host of a virtual cluster:

- **KVM, swtpm, an Incus daemon with a btrfs pool under the remote `virga`, and the `incus` command on `PATH`.** So the tests run on the developer's machine and on the CI runner.
- **12 GiB of memory for each environment at once,** for its three nodes. `host`, `env` and `install` run one node at a time, so there it is 4 GiB.
- **Room on the pool.** A node has a 50 GiB root and a 4 GiB data drive, thin on the pool, so an environment of three nodes takes 162 GiB at most. Each place can have two environments on the pool, its kept one and the one a test makes. The pool Virga creates has 200 GiB, less than the two ceilings together.
- **The release store.** The two newest stable releases are about 1.7 GB of downloads and 8.5 GB in the store. `TestInstallFromMedia` downloads the raw image, 510 MB, the first time.
- **The internet,** for upstream's index, the downloads and the node of `TestInstallFromMedia`. The area `ovn` takes its containers' images from `images.linuxcontainers.org` and installs OVN from `pkgs.zabbly.com` and Debian's mirrors in each test. It fails when `pkgs.zabbly.com` doesn't have the OVN series that the members of the release under test run.

The development workstation runs Void Linux with kernel 6.18, Incus 7.6 and QEMU 11.1, and it has a btrfs pool.

The variables a run reads:

| Variable | What it sets |
|---|---|
| `VIRGA_RELEASE` | the release under test. Unset, it is the newest on the channel. A test that needs an older one takes the newest stable release before it. |
| `VIRGA_CHANNEL` | the channel whose newest release is tested when none is named, `stable` when unset |
| `VIRGA_POOL` | the btrfs pool of the host to use. Unset, it is the pool `virga`, which Virga creates. |
| `VIRGA_SECUREBOOT` | the host's Secure Boot setting, `false` when unset, [The substrate](superpowers/specs/2026-12-29-substrate-design.md) |
| `VIRGA_SYSTEM_ENVS` | how many environments the tests use at once, 1 when unset or empty |
| `VIRGA_RECORD` | the directory for the models that `TestEnvCLI`, `TestClusterBootstrap`, `TestClusterRemoveAndRejoin` and `TestUpdateFromThePreviousStable` record. Unset, they go with the test. |

`VIRGA_RECORD=$PWD/test/models` records the committed models again, all but `linstor.json` and `ovn.json`, which the examples `cluster-linstor` and `cluster-ovn` record. The path has to be absolute, since each package's tests run in its own directory.

A new environment takes the lowest free 10.171.N.0/24, and the committed models of the system tests are all on 10.171.0.0/24. To record them there again, start with no environment on the host, use one environment at a time, and run the tests that make their own environment before the one that builds the kept one:

```bash
just test system ci     # deletes the kept environments
VIRGA_SYSTEM_ENVS=1 VIRGA_RECORD=$PWD/test/models just test system env cluster update -run 'TestEnvCLI|TestClusterBootstrap|TestUpdateFromThePreviousStable'
VIRGA_SYSTEM_ENVS=1 VIRGA_RECORD=$PWD/test/models just test system cluster -run TestClusterRemoveAndRejoin
```

What a run leaves is under `$TMPDIR/virga-system`, `/tmp/virga-system` when `TMPDIR` is unset:

- **The tests' output,** in `events/<time>-<pid>.json`, as the events of `go test -json`. `just test system` prints it as it comes, each line behind its package, `[cluster/remove]` for one. Each package's own lines are in the directory of the same name without `.json`, in `cluster-remove.log` for that one, and can be followed there during the run. At the end it names each test that failed or didn't finish, and on the last line the file. `go run ./test/ci summary <file>` prints what the tests did and how long each package took. It takes the release, the channel and the number of environments from `VIRGA_RELEASE`, `VIRGA_CHANNEL` and `VIRGA_SYSTEM_ENVS` of its own call, so give it the run's. With no `VIRGA_RELEASE` it names the release that is the newest when you call it. It lists only the packages that had started, so after `-failfast` or an interrupt the others aren't in it. A full run is one with 44 tests.
- **The logs of the runs of Virga that the tests start,** apart from the runs of real clusters. Each place has a state directory of its own, `state/<place>`, and a log is `virga/runs/<id>/log` in it. A test that fails in a harness call or in `suite.KeptAt` prints the path of its own. `state/0` has those of tests in no place and of the stops of kept environments.

## The kept environments

A kept environment is on the reference topology and outlasts a run. Each place has one, `sys-kept` for place 1 and `sys-kept-<n>` for place n, in the project `virga-sys-kept` or `virga-sys-kept-<n>`. It holds the layers `installed` and `clustered` for the release under test. A test that starts from a layer takes the one of its process's place with `suite.KeptAt`, in `test/suite/kept.go`, which restores the layer by its key, or builds it when the environment has none with that key. `suite.KeptAt` then deletes the snapshots that aren't current and every named layer.

- **The first test in a place that needs it builds it,** in about 4 minutes on the development workstation. A restore takes seconds.
- **It holds one release and one state of the code.** An edit that changes a layer's key, [Environments and layers](SPEC.md#environments-and-layers), or another release has the next test build the layer again, and the earlier one is deleted.
- **A package that used it and passed stops its machines,** by force. One that failed leaves them as the failed test left them.
- **A process that takes a place begins by stopping the machines of every kept environment whose place is free,** its own among them, so what a failed run left isn't one environment more than the number allows. If you are looking at a failed test's `sys-kept`, the next run that takes a place stops its machines. When it can't stop one, its test fails and says why.
- **A failed run needs no cleaning up.** The next test on it restores over whatever is there: a lost node, an unfinished operation, a named layer or the lock of a dead process.
- **An interrupted run, or one that hits `-timeout`, can leave another environment,** the one of the test it was in when that test makes its own. It is named `sys-<hex>` and its machines still run, beside those the number allows. Nothing deletes it but you, with the commands below, and `TestCIClean` skips while it is there. When one package times out or crashes, the rest of the run goes on beside those machines, up to 12 GiB over what the number allows. An update that was already detached goes on by itself and holds its environment's lock, so `virga env delete` refuses until it ends.
- **It keeps the pool and the Secure Boot setting it was created with.** A run with another `VIRGA_POOL` or `VIRGA_SECUREBOOT` still gets the old ones. Delete the environment to apply them.

Four things delete it:

- `TestCIClean`, before it runs `clean`, unless the test skips. So `just test system` and `just test system ci` delete every kept environment.
- `test/ci clean`, on the runner before every run
- the engine, when the layer `empty` is stale, which is when the topology changed or the code that creates an environment. It creates it again.
- you, with the command below. After a change of `env.Schema` you have to, before any system test runs. Until then every test that needs an environment fails, with an error that names the kept environment and says to delete it. The same goes for one whose stored topology has a field the checkout doesn't know, as after a switch to an older branch. `virga env delete` can't read that one either, so delete it on the branch that created it.

```bash
go run ./cmd/virga env start sys-kept                # a package that passed left its machines stopped
go run ./cmd/virga env shell sys-kept                # a shell whose incus reaches its cluster
incus list virga: --project virga-sys-kept           # its machines on the host
go run ./cmd/virga env delete sys-kept
go run ./cmd/virga env list                          # every environment, sys-kept-2 and a sys-<hex> an interrupted run left too
go run ./cmd/virga env delete sys-<hex>
```

**Save no Go file while a run is going.** Each package is built when its turn comes, and a layer's key is read from the source as the tests run. A run that proves something is a run of a commit.

## Writing a system test

A feature gets a test of its own, named `Test<Area><What>` after one of the areas above. It goes in a package of that area whose tests get their environment the same way, or in a new one. `test/system/cluster/power/` is one for the kept environment. `just check` fails on a test whose name isn't of its directory's area, and on a test file outside the areas' directories. The build tag on its first line keeps it out of `just test`.

```go
//go:build system

package power

func TestClusterDoesWhat(t *testing.T) {
	suite.KeptAt(t, cluster.Clustered)

	c := harness.Start(t, suite.Kept(t).Setup, cluster.Clustered, nil)
	c.Check(t, cluster.Healthy)
}
```

Each package also has a `TestMain`, in a file of its own:

```go
//go:build system

package power

func TestMain(m *testing.M) {
	suite.Main(m, nil)
}
```

- **A package is what runs beside others.** Its tests run one after another in one place, so none calls `t.Parallel`. A package of its own lets a long test run beside the rest, and short ones share one.
- **A package's tests all start from the kept environment, or all make their own.** A test on the kept environment leaves its machines running until the process ends, so an environment that a later test makes would take its 12 GiB beside them, in one place.
- **A new package that takes minutes goes into `system_order`,** in `test/test.just`, at the place its time gives it. One that isn't there runs after those that are.
- **A test starts with `suite.KeptAt(t, <layer>)`** and leans on nothing another test left. `suite.KeptAt` leaves the environment stopped and unlocked. `harness.Start` starts its cluster, and so does `suite.Kept(t).RequireCode(t, 0, "env", "start")` for a test of command lines.
- **Steps are for one story on one cluster,** each working on what the ones before it left. They are never a place to add an unrelated check.
- **It makes its own environment under the name `suite.Name(t)` gives** only when the creation, the build or the deletion is what it checks, or when it needs a topology of its own, and then it deletes it.
- **It gets an environment in no other way.** `suite.KeptAt` and `suite.Name` are what takes the process's place, and nothing counts an environment under another name.
- **`harness.Start` holds the environment's lock** until the test that called it ends. Call it in a subtest when a command line that takes the lock comes after it.
- **A test that compares keys, edits the source or takes a named layer** calls `suite.CopySource(t)` before `suite.KeptAt` and works in that copy. What it edits stays out of the checkout, and its keys are all of one state of the source.
- **A check on what one start logged reads that run's log:** `before := suite.RunDirs(t)` ahead of the start, then `suite.NewLog(t, before)`. The newest run's id doesn't tell, since its time is to the second and `suite.KeptAt` starts a run of its own.
- **A test that runs an operation with `--detach`** needs its setup as the second argument of `suite.Main`, as `update` has it. The detached process is the package's test binary, and with `nil` there it exits with an error.

Excessive unit tests are discouraged.

## Examples

`just test example <name>` runs an example under `examples/` on a virtual cluster, and `just test example all` runs each of them. It needs what the system tests need, and tofu. The examples are no part of `just test system` or of a workflow, so they run on the developer's machine alone. Each example's logs are under `$TMPDIR/virga-example/<name>/state`, until its next run starts.
