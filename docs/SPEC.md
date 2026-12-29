# Virga Specification

## Contents

1. Introduction
2. Goals and non-goals
3. Supported systems
4. Toolchain
5. Architecture
6. Modules
7. Integration
8. Configuration
9. Command line interface
10. Testing
11. Status
12. Limitations
13. Further work
14. Roadmap
15. Appendix

## Introduction

Virga is one tool that runs the routine operations on an Incus and IncusOS cluster and tests them on a virtual copy. The name is rain that evaporates before it reaches the ground: your changes fall on a cluster before they reach production or real hardware.

Its engine knows Incus, IncusOS and clusters. Operations are Go modules. Virga ships the basics (bootstrap, join, removing a lost node, OS updates, LINSTOR, OVN), you write the rest for your setup the same way, and anyone can reuse either. A thin adapter in your repository lists the modules and says what is specific to you.

Every operation observes the cluster, decides a plan and only then acts, and the same code runs against a real cluster when one is named and against a virtual one otherwise. The virtual cluster is real IncusOS in virtual machines, built in layers that are cached as snapshots, so a test starts from the lowest layer it needs and rerunning the real procedure is cheap enough that it actually gets done.

[Virga design](superpowers/specs/2026-12-18-virga-design.md) is the design this grew from and is background only. Where the two differ this file is right, and [Where this departs from DESIGN.md](superpowers/specs/2026-12-18-virga-design.md#where-this-departs-from-design-md) lists the differences.

### How to read this specification

The spec is written at two depths.

- **Full depth** for everything the reference topology and the examples `cluster-basic` and `cluster-linstor` exercise: the substrate, installing IncusOS, the model, operations and the module API, the incusos and cluster modules, what the linstor module observes and checks, its parts in bootstrap and join, in the OS update and in powering off and on, layers, environments, bindings, the CLI, the harness, the adapter, the seam and the tofu module. A builder can plan from these sections without asking.
- **Contract depth** for LINSTOR's and OVN's parts in removing a node: what each must do, its gates and steps, and the upstream facts it rests on. Their internals are written into this file when their roadmap phase is planned.

Sections at contract depth say so in their first line. The module API is designed against LINSTOR's and OVN's parts from the start, so filling them in later doesn't change it.

## Goals and non-goals

### Goals

- **Run the routine operations of a cluster safely:** bootstrap, join, removing a lost node, OS updates, power off and on, status. Every one checks every gate before the first step, and shows its plan before it changes a real cluster.
- **Test those operations on a virtual copy** of the cluster that is described once, for test and production alike.
- **Find the bugs that manual steps hide.** A configuration that expects one member to found the cluster, a join under the wrong member name, a certificate a failed join left trusted, a rebuilt node's old pool on its drive, a LINSTOR controller newer than its satellites.
- **Stay extensible in plain Go.** Virga's own modules use the module interface and nothing else, and yours sit next to them.
- **Keep your infrastructure code the code production runs.** It is fed through one explicit seam, never instrumented.
- **Serve people and agents with one CLI** that explains itself and never hangs on a question.

### Non-goals

- **Hardware.** GPU firmware, a UPS that stops answering on USB, NVMe quirks. Virga tests what you configure and how you operate it, not what the machine does.
- **A task runner.** Linting, encrypting secrets and scaffolding work on the repository and not on the cluster, and a module interface built to observe, decide and act on a cluster is no fit for them. Planning and applying your code on a real cluster stays yours too. Virga applies it to a virtual cluster alone, [tofu](superpowers/specs/2026-12-29-module-tofu-design.md).
- **What runs on the cluster.** Apps and their configuration stay in your infrastructure code.
- **Backups and restores of your data.** They are too specific to each setup. They are your modules, and the harness checks their outcome.
- **Testing Incus or IncusOS themselves.** Both have their own test suites.
- **A daemon.** Virga is a library with one binary on top. A service can come later on the library.

## Supported systems

### Requirements

To run operations on a real cluster, Virga needs only the machine it runs on to reach the cluster, with an Incus remote for it. Linux and macOS, x86_64 and aarch64. A repository with a `virga/` directory needs a Go toolchain too, [The adapter](superpowers/specs/2026-12-29-adapter-design.md).

A virtual cluster needs more of the host:

| Needs | Why |
|---|---|
| Linux, x86_64 | aarch64 isn't checked yet |
| `/dev/kvm`, readable and writable | the nodes are KVM virtual machines |
| an Incus daemon with the QEMU driver and UEFI firmware, under an Incus remote named `virga` | it runs the machines. [The substrate](superpowers/specs/2026-12-29-substrate-design.md) says why the remote has that name. |
| firmware that reports a Secure Boot state | IncusOS doesn't boot without one. Which `security.secureboot` gives it is a host setting, [The substrate](superpowers/specs/2026-12-29-substrate-design.md). |
| swtpm | Incus starts it for each machine's TPM, which IncusOS requires |
| a btrfs storage pool on that server: an existing one that is given to Virga, or a loop-backed one Virga creates | a layer is a snapshot of every machine at once. [The substrate](superpowers/specs/2026-12-29-substrate-design.md) has the other drivers. |
| memory for the topology: 4 GiB a node by default | the reference topology takes about 12 GiB |
| a node reaches the host on the bridge's address, on a port Virga picks | the mirror listens there, [Releases](superpowers/specs/2026-12-29-incusos-releases-design.md). The development workstation needed no firewall change for it. |
| `git` and `tofu`, for a repository whose tofu code is applied | the staged copy is built from git's list, [Working with your HCL](superpowers/specs/2026-12-29-seam-design.md), and tofu runs on it, [tofu](superpowers/specs/2026-12-29-module-tofu-design.md) |
| disk for the release store, about 4.3 GB a release | the release's files and its install ISO, decompressed, [What Virga reads and writes](superpowers/specs/2026-12-29-files-design.md) |

Developed on: Void Linux, kernel 6.18, Incus 7.6, QEMU 11.1, a btrfs pool.

### Incus and IncusOS

| | Supported |
|---|---|
| IncusOS | the releases on the `stable` channel that upstream still lists |
| Incus, on the cluster | the version the IncusOS release ships |
| Incus, on the host of a virtual cluster | 7.0 or newer |
| the Incus Go client Virga builds against | `github.com/lxc/incus/v7` |

A cluster that runs Incus on another operating system isn't supported: Virga's modules reach each node through the IncusOS API.

### A runner for the system tests

A runner that runs `just test system` for the workflows of [Virga's own tests](superpowers/specs/2026-12-29-own-tests-design.md) is the host of a virtual cluster, so it needs everything in the second table of [Requirements](#requirements). This section says what it needs beyond that.

The setup Virga expects is a runner of its own for the repository, whose job runs on the host.

- **On the host, not in a container.** The mirror binds the address of the environment's bridge and the tests reach the nodes over it, [The substrate](superpowers/specs/2026-12-29-substrate-design.md) and [Releases](superpowers/specs/2026-12-29-incusos-releases-design.md), so the tests have to run in the network namespace the daemon makes its bridges in. A job on the host does. A job in a container has a namespace of its own, and Forgejo's runner sets the network for all of its jobs at once: it ignores `--network` in a job's container options, checked on runner 13.2.
- **Of its own.** A run holds the machine for 40 to 110 minutes, and its job is root on a host with KVM and the Incus daemon. A runner registered for this repository alone hands neither the wait nor the host to another repository's jobs.

| Needs | Why |
|---|---|
| Incus 7.0 or newer, [Incus and IncusOS](#incus-and-incusos), installed on the host as a service that outlives the jobs | A distribution's own package can be older, as Debian 13's 6.0 is. It brings QEMU, UEFI firmware and swtpm, [Requirements](#requirements). A run first deletes what an earlier one left, [Virga's own tests](superpowers/specs/2026-12-29-own-tests-design.md). |
| the `virga` remote in the client configuration of the user the jobs run as, `incus remote add virga unix://` | [The substrate](superpowers/specs/2026-12-29-substrate-design.md). It is added once, when the runner is set up. |
| that user's cache directory kept between jobs, with about 33 GB | The release store, [What Virga reads and writes](superpowers/specs/2026-12-29-files-design.md), and beside it the files that name the release that last passed on each channel. A release is about 4.3 GB, and the one under test 3.9 GB more with the raw image `TestInstallFromMedia` downloads, [Releases](superpowers/specs/2026-12-29-incusos-releases-design.md), about 8.2 GB. In a store that held nothing else, a nightly that passes leaves three releases, about 17 GB: the daily build it tested, the stable release it took as the older one and the stored stable release before that. A run of System tests on a stable release that passes leaves two there. One between two nightlies, [Virga's own tests](superpowers/specs/2026-12-29-own-tests-design.md), tests the newest stable release, which is there already, and adds its raw image, 3.9 GB, about 21 GB. The 33 GB cover that and the next night's run while no build has failed: the new build under test, 8.2 GB, and the image `TestInstallFromMedia` makes beside the store while it runs, about the raw image's 3.4 GB, about 32 GB in all. They don't cover more. A new stable release to take as the older one adds 4.3 GB until the run passes, and a run that fails deletes nothing, so each build that failed stays, up to 8.2 GB each, until a later run passes, [Virga's own tests](superpowers/specs/2026-12-29-own-tests-design.md). |
| room for the pool: 200 GiB where Incus keeps its loop files, or an existing btrfs pool that `VIRGA_POOL` names | Each place of [Virga's own tests](superpowers/specs/2026-12-29-own-tests-design.md) can have two environments on the pool, its kept one and the one a test makes, with a ceiling of 162 GiB each. The disks are thin, so they use less, [The topology](superpowers/specs/2026-12-29-topology-design.md). Virga's loop file is sparse and 200 GiB is its ceiling, [The substrate](superpowers/specs/2026-12-29-substrate-design.md). On a file system of its own it can't fill the one the runner works on, and neither can an existing pool that has a disk to itself. [Virga's own tests](superpowers/specs/2026-12-29-own-tests-design.md) says which of the two the runs use. |
| memory that is the runner's for the whole run: the reference topology's 12 GiB for each environment at once, and room for the daemon, the build and the page cache | [Requirements](#requirements) and [Virga's own tests](superpowers/specs/2026-12-29-own-tests-design.md). A node that loses its memory mid-test fails the run in a way that reads as Virga's. |
| 4 CPUs for each environment at once | `docs/TESTING.md` has what a run used |
| one job at a time | [Virga's own tests](superpowers/specs/2026-12-29-own-tests-design.md). A run begins by deleting every environment on the daemon, another run's too. |
| a time limit for a job that a whole run fits in | `just test system` stops a package of the tests at 60 minutes and has no limit for the whole run. The workflows give the job 170. |
| git, curl and Node on the host | The workflow's actions run on the host. Go and `just` come from mise, [Dependencies](#dependencies). |
| the internet | upstream's index and files, and the node `TestInstallFromMedia` installs follows its default provider. The area `ovn` takes images from `images.linuxcontainers.org` and packages from `pkgs.zabbly.com` and Debian's mirrors, `docs/TESTING.md` |

- **The host's settings are the repository's Actions variables.** `VIRGA_SECUREBOOT` and `VIRGA_POOL` are settings of the host, [The substrate](superpowers/specs/2026-12-29-substrate-design.md), so the workflows read them from variables and name no host. `VIRGA_SYSTEM_ENVS` is how many environments at once the runner has the memory, the CPUs and the pool for, 1 when it is unset, [Virga's own tests](superpowers/specs/2026-12-29-own-tests-design.md). `VIRGA_FIRMWARE_COMMAND` is a command that prints the version of the firmware the daemon uses, for a run's summary, [Virga's own tests](superpowers/specs/2026-12-29-own-tests-design.md): the Incus API gives its own version and QEMU's, and nothing gives the firmware's.
- **The daemon's firewall rules are its own.** Incus keeps an nftables table with rules for its bridges alone, and an environment's bridge exists only while the environment does. A host firewall that drops by default has to let the nodes reach the bridge's address on any port, for the mirror, and forward and masquerade what they send out, as on any host of [Requirements](#requirements). Another container runtime on the host is the usual conflict: Docker sets the forward chain's policy to drop, and what Incus's bridges need then has to be allowed by hand. A runner of its own has no other runtime.

#### A runner that is a virtual machine

- **The hypervisor has nested virtualization on,** and gives the runner a CPU model that carries the virtualization extension, the host's own model in practice. `/dev/kvm` in the runner shows both.
- **The nodes are then guests of a guest.** Virga's tests start containers in the nodes and never a virtual machine, so two levels are all a runner needs.
- **The runner's memory is fixed,** with no ballooning. A hypervisor that takes memory back from the runner takes it from under running nodes, and with no swap the runner's kernel kills one.
- **The firmware the nodes boot is the one the runner's Incus ships,** whatever the hypervisor's own. `VIRGA_SECUREBOOT` follows the package the runner's Incus comes from, [The substrate](superpowers/specs/2026-12-29-substrate-design.md): one that brings its own QEMU and firmware decides it, whatever the distribution under it.
- **The pool's file system is a disk of its own from the hypervisor,** which can be sized, wiped and replaced without the runner's system disk.
- **A run takes longer than on hardware,** 61 minutes in two environments on the runner below, where the development workstation took 43 for the same tests. `docs/TESTING.md` has the times for other numbers of environments.

Checked on: Debian 13, kernel 6.12, in a virtual machine, with Incus 7.8 from Zabbly's package, which brings its own QEMU, 11.2, and UEFI firmware, and swtpm in its `incus-base`. `VIRGA_SECUREBOOT` is `false` there, and the pool is an existing btrfs pool on a disk of its own.

## Toolchain

### Dependencies

Virga builds on the packages Incus and IncusOS publish and on the libraries they already depend on. Versions are those of Incus's `main` in December 2026. Every dependency has to be compatible with the Apache 2.0 license, which `just check` enforces.

From Incus and IncusOS:

| Package | For Virga |
|---|---|
| `lxc/incus/v7/client`, `shared/api` | the host's and the cluster's Incus API: machines, snapshots, exec, files, storage, networks, operations |
| `shared/cliconfig` | the Incus client's remotes and certificates, for `--cluster` and the `virga` remote |
| `shared/cmd` | Incus's own table, CSV, JSON and YAML rendering |
| `shared/tls` | an environment's client certificate |
| `shared/units`, `shared/osarch`, `shared/termios` | sizes such as `4GiB`, architecture names, whether stdin is a terminal |
| `lxc/incus-os/incus-osd/api`, with `seed` and `images` | IncusOS's API types, the seeds and the release index. Pinned at the pseudo-version Incus's own `go.mod` pins, so the two agree. |

From the start:

| Module | For Virga |
|---|---|
| `spf13/cobra`, `spf13/pflag` | the CLI, behind the engine. Modules never import it. |
| `go.yaml.in/yaml/v4` | seeds and the topology |
| `golang.org/x/sync` | parallel installs where one failure cancels the others |
| `golang.org/x/sys` | the holder of an operation on macOS, read through `sysctl`, [Operations](superpowers/specs/2026-12-29-operations-design.md). BSD-3-Clause. |
| `smallstep/pkcs7` | the signature of a release index, [Releases](superpowers/specs/2026-12-29-incusos-releases-design.md). MIT. |
| `klauspost/pgzip` | decompressing release files, and compressing the probe's image |
| `kdomanski/iso9660` | the seed ISO. BSD-2-Clause. Neither upstream uses it. It writes plain ISO 9660 names, lower case with a `;1` version, and IncusOS reads them because Linux mounts the image without the version. Phase 1 installed every node from such an image. |
| `hashicorp/hcl/v2` with `hclwrite`, `zclconf/go-cty` | the seam's placement edits and environment files, [Working with your HCL](superpowers/specs/2026-12-29-seam-design.md). MPL-2.0 and MIT. |

When a module needs them:

| Module | For Virga |
|---|---|
| `LINBIT/golinstor` v0.66.0 | the linstor module. It is the client Incus's own LINSTOR driver uses. |
| `pkg/sftp` | the size of a DRBD device, read in a container. Incus's file pull can't read `/sys`. BSD-2-Clause, and Incus's client has it already. |
| `ovn-kubernetes/libovsdb` v0.9.1 | the ovn module, once reading the databases needs typed rows. Running `ovs-appctl` through exec comes first. |

### Build

- **The module** is `hosaka.cc/virga`, on the Go version `go.mod` names.
- **`cmd/virga`** is the launcher, [The adapter](superpowers/specs/2026-12-29-adapter-design.md). Where it finds no `virga/` directory it is Virga itself, with the modules incusos and cluster and the reference topology. A repository's adapter adds linstor and tofu, [linstor](superpowers/specs/2026-12-29-module-linstor-design.md) and [tofu](superpowers/specs/2026-12-29-module-tofu-design.md).
- **The tools** are pinned in `mise.toml`, tofu among them. `just check` runs the formatting, the linters and the license check, and cross-builds and vets for macOS, the system tests included. It fails on a govulncheck finding, and needs the network for govulncheck's database. It fails on a goreleaser configuration that isn't valid, and skips that check where git has no remote, since goreleaser needs one. It also fails on a workflow or an action that writes an input, a variable or a secret into a `run:` line: the value goes through `env:` and is read as a shell variable. The pre-commit hook runs `just check`, and lints the workflows and the action as well. A commit that changes only markdown gets the spelling check of its files alone, one that only deletes files gets neither, and the Tests workflow runs all of it either way. `just check` also checks the formatting of the examples' HCL and lints their modules. `just test unit`, or `just test` alone, runs the unit tests, one of them with the real tofu, and those of the examples' modules. Both need `tofu` on the path. `just test system` runs the system tests and `just test system <area>...` those of the areas named, [Virga's own tests](superpowers/specs/2026-12-29-own-tests-design.md), built with `CGO_ENABLED=0` so the probe can pack the test binary, [The harness](superpowers/specs/2026-12-29-harness-design.md). It stops a package at 60 minutes and hands what follows the areas to `go test` as separate words, so `just test system env install -run 'TestEnvCLI|TestInstallOneNode'` arrives as it is written. `just test example <name>` runs an example under `examples/` on a virtual cluster, and `just test example all` runs each of them, [Virga's own tests](superpowers/specs/2026-12-29-own-tests-design.md).
- **Releases** are made by a tag. The Release workflow, [Virga's own tests](superpowers/specs/2026-12-29-own-tests-design.md), runs on a pushed `v*` tag and has goreleaser build Virga for Linux and macOS on x86_64 and aarch64, statically linked. The forge's release has the four binaries as they are, with `checksums.txt`, and as its notes a line for each pull request merged since the release before it, `<title> (!<number>)`, or `<title> (#<number>)` for one that was opened on GitHub. That is the title of the merge commit, which `.forgejo/default_merge_message/MERGE_TEMPLATE.md` gives it, and the maintainer writes GitHub's number. A candidate counts as no release there. `just build` builds the host's own into `dist/`.
- **GitHub and Codeberg get a copy of each release,** with the same title, notes and files. The workflow's second job makes it from the release on Forgejo with `.forgejo/scripts/mirror-release.sh`, which checks the files against `checksums.txt`. In the notes, `!<number>` becomes a link to Forgejo. The script waits until the push mirror has brought the tag and never makes one. It skips a mirror it has no token for and leaves a release that is there already.
- **The release is built with `-trimpath`,** so two builds of one tag are the same bytes whatever the directory. Virga's own code reads no source path from the binary, and in its dependencies the flag changes only the file names they print: go-json looks for the name `<autogenerated>`, which stays as it is.
- **The version** is the one Go stamps into every build from git, and it is written nowhere else: the tag on its commit, or a version made of the commit where there is no tag, and either with `+dirty` when the tree has changes that weren't committed. It is `v0.<n>.<p>` while the module interface may change, [The adapter](superpowers/specs/2026-12-29-adapter-design.md). Each merged phase gets the next `n` and a fix between two phases the next `p`. A tag is final, since Go's proxy and checksum database keep what they have seen, so a release that went wrong gets a new version.
- **Installing one** is `go install hosaka.cc/virga/cmd/virga@latest`. A machine without Go downloads the newest release's file, which the forge serves under `/releases/download/latest/` and which is never a candidate's. The README has both. A repository pins its own in `virga/go.mod`, [The adapter](superpowers/specs/2026-12-29-adapter-design.md).

The build of a repository's `virga/` directory is in [The adapter](superpowers/specs/2026-12-29-adapter-design.md).

## Architecture

Its subsections are designs of their own now: [Packages](superpowers/specs/2026-12-29-packages-design.md), [The substrate](superpowers/specs/2026-12-29-substrate-design.md), [Releases](superpowers/specs/2026-12-29-incusos-releases-design.md), [Installing IncusOS](superpowers/specs/2026-12-29-installing-incusos-design.md), [The model and checks](superpowers/specs/2026-12-29-model-and-checks-design.md), [Operations](superpowers/specs/2026-12-29-operations-design.md), [Layers and the cache](superpowers/specs/2026-12-29-layers-design.md), [Environments](superpowers/specs/2026-12-29-environments-design.md) and [Faults](superpowers/specs/2026-12-29-faults-design.md).

## Modules

Its subsections are designs of their own now: [The module interface](superpowers/specs/2026-12-29-module-interface-design.md), [incusos](superpowers/specs/2026-12-29-module-incusos-design.md), [cluster](superpowers/specs/2026-12-29-module-cluster-design.md), [linstor](superpowers/specs/2026-12-29-module-linstor-design.md), [ovn](superpowers/specs/2026-12-29-module-ovn-design.md) and [tofu](superpowers/specs/2026-12-29-module-tofu-design.md).

## Integration

Its subsections are designs of their own now: [The adapter](superpowers/specs/2026-12-29-adapter-design.md), [Real clusters](superpowers/specs/2026-12-29-real-clusters-design.md), [Working with your HCL](superpowers/specs/2026-12-29-seam-design.md) and [Logging and error reporting](superpowers/specs/2026-12-29-logging-and-errors-design.md).

## Configuration

Its subsections are designs of their own now: [The topology](superpowers/specs/2026-12-29-topology-design.md) and [What Virga reads and writes](superpowers/specs/2026-12-29-files-design.md).

The command line interface, which followed this section, is [Command line interface](superpowers/specs/2026-12-29-cli-design.md) now.

## Testing

Its subsections are designs of their own now: [The harness](superpowers/specs/2026-12-29-harness-design.md) and [Virga's own tests](superpowers/specs/2026-12-29-own-tests-design.md).

The status, the limitations, the further work and the roadmap, which followed this section, are in [ROADMAP.md](ROADMAP.md) now.

## Appendix

The reference machine is at the end of [The topology](superpowers/specs/2026-12-29-topology-design.md), the assumptions about upstream are in [UPSTREAM.md](UPSTREAM.md), and where the specification departs from the first design is at the end of [Virga design](superpowers/specs/2026-12-18-virga-design.md).
