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

## 1. Introduction

Virga is one tool that runs the routine operations on an Incus and IncusOS cluster and tests them on a virtual copy. The name is rain that evaporates before it reaches the ground: your changes fall on a cluster before they reach production or real hardware.

Its engine knows Incus, IncusOS and clusters. Operations are Go modules. Virga ships the basics (bootstrap, join, removing a lost node, OS updates, LINSTOR, OVN), you write the rest for your setup the same way, and anyone can reuse either. A thin adapter in your repository lists the modules and says what is specific to you.

Every operation observes the cluster, decides a plan and only then acts, and the same code runs against a real cluster when one is named and against a virtual one otherwise. The virtual cluster is real IncusOS in virtual machines, built in layers that are cached as snapshots, so a test starts from the lowest layer it needs and rerunning the real procedure is cheap enough that it actually gets done.

`docs/DESIGN.md` is the design this grew from and is background only. Where the two differ this file is right, and section 15.3 lists the differences.

### 1.1 How to read this specification

The spec is written at two depths.

- **Full depth** for everything the reference topology and the examples `cluster-basic` and `cluster-linstor` exercise: the substrate, installing IncusOS, the model, operations and the module API, the incusos and cluster modules, what the linstor module observes and checks, its parts in bootstrap and join, in the OS update and in powering off and on, layers, environments, bindings, the CLI, the harness, the adapter, the seam and the tofu module. A builder can plan from these sections without asking.
- **Contract depth** for LINSTOR's and OVN's parts in removing a node: what each must do, its gates and steps, and the upstream facts it rests on. Their internals are written into this file when their roadmap phase is planned.

Sections at contract depth say so in their first line. The module API is designed against LINSTOR's and OVN's parts from the start, so filling them in later doesn't change it.

## 2. Goals and non-goals

### 2.1 Goals

- **Run the routine operations of a cluster safely:** bootstrap, join, removing a lost node, OS updates, power off and on, status. Every one checks every gate before the first step, and shows its plan before it changes a real cluster.
- **Test those operations on a virtual copy** of the cluster that is described once, for test and production alike.
- **Find the bugs that manual steps hide.** A configuration that expects one member to found the cluster, a join under the wrong member name, a certificate a failed join left trusted, a rebuilt node's old pool on its drive, a LINSTOR controller newer than its satellites.
- **Stay extensible in plain Go.** Virga's own modules use the module interface and nothing else, and yours sit next to them.
- **Keep your infrastructure code the code production runs.** It is fed through one explicit seam, never instrumented.
- **Serve people and agents with one CLI** that explains itself and never hangs on a question.

### 2.2 Non-goals

- **Hardware.** GPU firmware, a UPS that stops answering on USB, NVMe quirks. Virga tests what you configure and how you operate it, not what the machine does.
- **A task runner.** Linting, encrypting secrets and scaffolding work on the repository and not on the cluster, and a module interface built to observe, decide and act on a cluster is no fit for them. Planning and applying your code on a real cluster stays yours too. Virga applies it to a virtual cluster alone, section 6.6.
- **What runs on the cluster.** Apps and their configuration stay in your infrastructure code.
- **Backups and restores of your data.** They are too specific to each setup. They are your modules, and the harness checks their outcome.
- **Testing Incus or IncusOS themselves.** Both have their own test suites.
- **A daemon.** Virga is a library with one binary on top. A service can come later on the library.

## 3. Supported systems

### 3.1 Requirements

To run operations on a real cluster, Virga needs only the machine it runs on to reach the cluster, with an Incus remote for it. Linux and macOS, x86_64 and aarch64. A repository with a `virga/` directory needs a Go toolchain too, section 7.1.

A virtual cluster needs more of the host:

| Needs | Why |
|---|---|
| Linux, x86_64 | aarch64 isn't checked yet |
| `/dev/kvm`, readable and writable | the nodes are KVM virtual machines |
| an Incus daemon with the QEMU driver and UEFI firmware, under an Incus remote named `virga` | it runs the machines. Section 5.2 says why the remote has that name. |
| firmware that reports a Secure Boot state | IncusOS doesn't boot without one. Which `security.secureboot` gives it is a host setting, section 5.2. |
| swtpm | Incus starts it for each machine's TPM, which IncusOS requires |
| a btrfs storage pool on that server: an existing one that is given to Virga, or a loop-backed one Virga creates | a layer is a snapshot of every machine at once. Section 5.2 has the other drivers. |
| memory for the topology: 4 GiB a node by default | the reference topology takes about 12 GiB |
| a node reaches the host on the bridge's address, on a port Virga picks | the mirror listens there, section 5.3. The development workstation needed no firewall change for it. |
| `git` and `tofu`, for a repository whose tofu code is applied | the staged copy is built from git's list, section 7.3, and tofu runs on it, section 6.6 |
| disk for the release store, about 4.3 GB a release | the release's files and its install ISO, decompressed, section 8.2 |

Developed on: Void Linux, kernel 6.18, Incus 7.6, QEMU 11.1, a btrfs pool.

### 3.2 Incus and IncusOS

| | Supported |
|---|---|
| IncusOS | the releases on the `stable` channel that upstream still lists |
| Incus, on the cluster | the version the IncusOS release ships |
| Incus, on the host of a virtual cluster | 7.0 or newer |
| the Incus Go client Virga builds against | `github.com/lxc/incus/v7` |

A cluster that runs Incus on another operating system isn't supported: Virga's modules reach each node through the IncusOS API.

### 3.3 A runner for the system tests

A runner that runs `just test system` for the workflows of section 10.2 is the host of a virtual cluster, so it needs everything in the second table of section 3.1. This section says what it needs beyond that.

The setup Virga expects is a runner of its own for the repository, whose job runs on the host.

- **On the host, not in a container.** The mirror binds the address of the environment's bridge and the tests reach the nodes over it, sections 5.2 and 5.3, so the tests have to run in the network namespace the daemon makes its bridges in. A job on the host does. A job in a container has a namespace of its own, and Forgejo's runner sets the network for all of its jobs at once: it ignores `--network` in a job's container options, checked on runner 13.2.
- **Of its own.** A run holds the machine for 40 to 110 minutes, and its job is root on a host with KVM and the Incus daemon. A runner registered for this repository alone hands neither the wait nor the host to another repository's jobs.

| Needs | Why |
|---|---|
| Incus 7.0 or newer, section 3.2, installed on the host as a service that outlives the jobs | A distribution's own package can be older, as Debian 13's 6.0 is. It brings QEMU, UEFI firmware and swtpm, section 3.1. A run first deletes what an earlier one left, section 10.2. |
| the `virga` remote in the client configuration of the user the jobs run as, `incus remote add virga unix://` | section 5.2. It is added once, when the runner is set up. |
| that user's cache directory kept between jobs, with about 33 GB | The release store, section 8.2, and beside it the files that name the release that last passed on each channel. A release is about 4.3 GB, and the one under test 3.9 GB more with the raw image `TestInstallFromMedia` downloads, section 5.3, about 8.2 GB. In a store that held nothing else, a nightly that passes leaves three releases, about 17 GB: the daily build it tested, the stable release it took as the older one and the stored stable release before that. A run of System tests on a stable release that passes leaves two there. One between two nightlies, section 10.2, tests the newest stable release, which is there already, and adds its raw image, 3.9 GB, about 21 GB. The 33 GB cover that and the next night's run while no build has failed: the new build under test, 8.2 GB, and the image `TestInstallFromMedia` makes beside the store while it runs, about the raw image's 3.4 GB, about 32 GB in all. They don't cover more. A new stable release to take as the older one adds 4.3 GB until the run passes, and a run that fails deletes nothing, so each build that failed stays, up to 8.2 GB each, until a later run passes, section 10.2. |
| room for the pool: 200 GiB where Incus keeps its loop files, or an existing btrfs pool that `VIRGA_POOL` names | Each place of section 10.2 can have two environments on the pool, its kept one and the one a test makes, with a ceiling of 162 GiB each. The disks are thin, so they use less, section 8.1. Virga's loop file is sparse and 200 GiB is its ceiling, section 5.2. On a file system of its own it can't fill the one the runner works on, and neither can an existing pool that has a disk to itself. Section 10.2 says which of the two the runs use. |
| memory that is the runner's for the whole run: the reference topology's 12 GiB for each environment at once, and room for the daemon, the build and the page cache | sections 3.1 and 10.2. A node that loses its memory mid-test fails the run in a way that reads as Virga's. |
| 4 CPUs for each environment at once | `docs/TESTING.md` has what a run used |
| one job at a time | section 10.2. A run begins by deleting every environment on the daemon, another run's too. |
| a time limit for a job that a whole run fits in | `just test system` stops a package of the tests at 60 minutes and has no limit for the whole run. The workflows give the job 170. |
| git, curl and Node on the host | The workflow's actions run on the host. Go and `just` come from mise, section 4.1. |
| the internet | upstream's index and files, and the node `TestInstallFromMedia` installs follows its default provider. The area `ovn` takes images from `images.linuxcontainers.org` and packages from `pkgs.zabbly.com` and Debian's mirrors, `docs/TESTING.md` |

- **The host's settings are the repository's Actions variables.** `VIRGA_SECUREBOOT` and `VIRGA_POOL` are settings of the host, section 5.2, so the workflows read them from variables and name no host. `VIRGA_SYSTEM_ENVS` is how many environments at once the runner has the memory, the CPUs and the pool for, 1 when it is unset, section 10.2. `VIRGA_FIRMWARE_COMMAND` is a command that prints the version of the firmware the daemon uses, for a run's summary, section 10.2: the Incus API gives its own version and QEMU's, and nothing gives the firmware's.
- **The daemon's firewall rules are its own.** Incus keeps an nftables table with rules for its bridges alone, and an environment's bridge exists only while the environment does. A host firewall that drops by default has to let the nodes reach the bridge's address on any port, for the mirror, and forward and masquerade what they send out, as on any host of section 3.1. Another container runtime on the host is the usual conflict: Docker sets the forward chain's policy to drop, and what Incus's bridges need then has to be allowed by hand. A runner of its own has no other runtime.

#### A runner that is a virtual machine

- **The hypervisor has nested virtualization on,** and gives the runner a CPU model that carries the virtualization extension, the host's own model in practice. `/dev/kvm` in the runner shows both.
- **The nodes are then guests of a guest.** Virga's tests start containers in the nodes and never a virtual machine, so two levels are all a runner needs.
- **The runner's memory is fixed,** with no ballooning. A hypervisor that takes memory back from the runner takes it from under running nodes, and with no swap the runner's kernel kills one.
- **The firmware the nodes boot is the one the runner's Incus ships,** whatever the hypervisor's own. `VIRGA_SECUREBOOT` follows the package the runner's Incus comes from, section 5.2: one that brings its own QEMU and firmware decides it, whatever the distribution under it.
- **The pool's file system is a disk of its own from the hypervisor,** which can be sized, wiped and replaced without the runner's system disk.
- **A run takes longer than on hardware,** 61 minutes in two environments on the runner below, where the development workstation took 43 for the same tests. `docs/TESTING.md` has the times for other numbers of environments.

Checked on: Debian 13, kernel 6.12, in a virtual machine, with Incus 7.8 from Zabbly's package, which brings its own QEMU, 11.2, and UEFI firmware, and swtpm in its `incus-base`. `VIRGA_SECUREBOOT` is `false` there, and the pool is an existing btrfs pool on a disk of its own.

## 4. Toolchain

### 4.1 Dependencies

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
| `golang.org/x/sys` | the holder of an operation on macOS, read through `sysctl`, section 5.6. BSD-3-Clause. |
| `smallstep/pkcs7` | the signature of a release index, section 5.3. MIT. |
| `klauspost/pgzip` | decompressing release files, and compressing the probe's image |
| `kdomanski/iso9660` | the seed ISO. BSD-2-Clause. Neither upstream uses it. It writes plain ISO 9660 names, lower case with a `;1` version, and IncusOS reads them because Linux mounts the image without the version. Phase 1 installed every node from such an image. |
| `hashicorp/hcl/v2` with `hclwrite`, `zclconf/go-cty` | the seam's placement edits and environment files, section 7.3. MPL-2.0 and MIT. |

When a module needs them:

| Module | For Virga |
|---|---|
| `LINBIT/golinstor` v0.66.0 | the linstor module. It is the client Incus's own LINSTOR driver uses. |
| `pkg/sftp` | the size of a DRBD device, read in a container. Incus's file pull can't read `/sys`. BSD-2-Clause, and Incus's client has it already. |
| `ovn-kubernetes/libovsdb` v0.9.1 | the ovn module, once reading the databases needs typed rows. Running `ovs-appctl` through exec comes first. |

### 4.2 Build

- **The module** is `hosaka.cc/virga`, on the Go version `go.mod` names.
- **`cmd/virga`** is the launcher, section 7.1. Where it finds no `virga/` directory it is Virga itself, with the modules incusos and cluster and the reference topology. A repository's adapter adds linstor and tofu, sections 6.4 and 6.6.
- **The tools** are pinned in `mise.toml`, tofu among them. `just check` runs the formatting, the linters and the license check, and cross-builds and vets for macOS, the system tests included. It fails on a govulncheck finding, and needs the network for govulncheck's database. It fails on a goreleaser configuration that isn't valid, and skips that check where git has no remote, since goreleaser needs one. It also fails on a workflow or an action that writes an input, a variable or a secret into a `run:` line: the value goes through `env:` and is read as a shell variable. The pre-commit hook runs `just check`, and lints the workflows and the action as well. A commit that changes only markdown gets the spelling check of its files alone, one that only deletes files gets neither, and the Tests workflow runs all of it either way. `just check` also checks the formatting of the examples' HCL and lints their modules. `just test unit`, or `just test` alone, runs the unit tests, one of them with the real tofu, and those of the examples' modules. Both need `tofu` on the path. `just test system` runs the system tests and `just test system <area>...` those of the areas named, section 10.2, built with `CGO_ENABLED=0` so the probe can pack the test binary, section 10.1. It stops a package at 60 minutes and hands what follows the areas to `go test` as separate words, so `just test system env install -run 'TestEnvCLI|TestInstallOneNode'` arrives as it is written. `just test example <name>` runs an example under `examples/` on a virtual cluster, and `just test example all` runs each of them, section 10.2.
- **Releases** are made by a tag. The Release workflow, section 10.2, runs on a pushed `v*` tag and has goreleaser build Virga for Linux and macOS on x86_64 and aarch64, statically linked. The forge's release has the four binaries as they are, with `checksums.txt`, and as its notes a line for each pull request merged since the release before it, `<title> (!<number>)`, or `<title> (#<number>)` for one that was opened on GitHub. That is the title of the merge commit, which `.forgejo/default_merge_message/MERGE_TEMPLATE.md` gives it, and the maintainer writes GitHub's number. A candidate counts as no release there. `just build` builds the host's own into `dist/`.
- **GitHub and Codeberg get a copy of each release,** with the same title, notes and files. The workflow's second job makes it from the release on Forgejo with `.forgejo/scripts/mirror-release.sh`, which checks the files against `checksums.txt`. In the notes, `!<number>` becomes a link to Forgejo. The script waits until the push mirror has brought the tag and never makes one. It skips a mirror it has no token for and leaves a release that is there already.
- **The release is built with `-trimpath`,** so two builds of one tag are the same bytes whatever the directory. Virga's own code reads no source path from the binary, and in its dependencies the flag changes only the file names they print: go-json looks for the name `<autogenerated>`, which stays as it is.
- **The version** is the one Go stamps into every build from git, and it is written nowhere else: the tag on its commit, or a version made of the commit where there is no tag, and either with `+dirty` when the tree has changes that weren't committed. It is `v0.<n>.<p>` while the module interface may change, section 7.1. Each merged phase gets the next `n` and a fix between two phases the next `p`. A tag is final, since Go's proxy and checksum database keep what they have seen, so a release that went wrong gets a new version.
- **Installing one** is `go install hosaka.cc/virga/cmd/virga@latest`. A machine without Go downloads the newest release's file, which the forge serves under `/releases/download/latest/` and which is never a candidate's. The README has both. A repository pins its own in `virga/go.mod`, section 7.1.

The build of a repository's `virga/` directory is in section 7.1.

## 5. Architecture

### 5.1 Packages

The engine is a library, and the binary is a thin layer on it. Knowledge flows one way: an adapter imports the engine, modules import the engine and each other's public parts, and the engine imports no module.

| Package | What it owns |
|---|---|
| `substrate` | the host: projects, machines, volumes, snapshots, the bridge |
| `release` | the release store and the mirror |
| `seed` | seeds from IncusOS's types, the seed ISO, the raw install image |
| `install` | installing a node, telling when it's ready, and offering an environment a release |
| `topology` | the topology struct and its YAML |
| `model` | the core model, module parts, checks, recorded models |
| `plan` | gates, steps, waits, postconditions, sections, notes, the summary, and the order among members |
| `op` | operation specs, their arguments, a module's local commands and `op.Power` |
| `module` | the module interface, hooks and the order among modules |
| `runtime` | running a plan: confirmation, records, resuming, detaching, deadlines and the diagnosis. Carrying an operation out by an external command or by hand, and the client configuration either gets. Staging the workspace a step runs a tool in. Stopping and starting an environment, and bringing it to a layer. |
| `env` | environments: the project's keys, the lock, their life cycle, a layer's snapshots and manifests |
| `layer` | declaring layers, keys, manifests and hashing the code |
| `fault` | faults: killing, starting and reinstalling a node |
| `seam` | what git would commit of your repository, the seam manifest, the facts, the staged copy and placement edits, section 7.3 |
| `harness` | scenarios and their bindings |
| `harness/probe` | the probe: its image, its container and its process |
| `adapter` | a repository's `virga/` directory: creating it, finding it, building it and running its scenarios |
| `cli` | the command tree, formats and help |
| `incusos`, `cluster`, `linstor`, `ovn` | Virga's modules |
| `tofu` | Virga's module that runs tofu on the staged copy, which a repository adds, section 6.6 |
| `internal/process` | running an external process in a group of its own until it exits: its output line by line, its interrupt and what it leaves running. `runtime` runs a command through it, and `tofu` runs tofu. |
| the root package | `virga.Setup` and `virga.Run` |
| `cmd/virga` | the launcher |

A commit's prefix is the package it changes, as CONTRIBUTING.md describes.

### 5.2 The substrate

The substrate makes the machines a virtual cluster runs on, and nothing else in the engine touches the host. It reaches the host only through the Incus API and never through a host path, so the same code can later drive a remote Incus server.

#### The host is a remote named `virga`

Virtual clusters are built on the Incus server behind the remote named `virga`, and on no other. Virga never falls back to `local` or to the client's default remote. `local` is where a user's own machines run, and being the default doesn't make it Virga's to build on.

The user says which server Virga may use by adding the remote once:

```
incus remote add virga unix://
```

Without it, every command that needs a host refuses and prints that command on a line of its own, ready to copy. A command that can reach a real cluster also says how, with `--cluster <remote>`, section 7.2. The same remote later names a remote Incus server.

#### Virga touches only what it made

On the host, Virga creates a project and a bridge per environment and, when no pool is given to it, one storage pool. A project `vg-firmware-<id>` is there for 2 seconds while Virga finds the Secure Boot setting, below. Each carries the key `user.virga.owned`. What is inside a marked project is Virga's too. Virga never changes or deletes a project, network, pool, instance or volume outside of that, whatever its name.

#### What an environment is made of

| Thing | Settings |
|---|---|
| a project, `virga-<name>` | `features.profiles` and `features.storage.volumes` on, `features.networks` off |
| a storage pool | btrfs, shared with other environments, below |
| a bridge, the test LAN | plays the router: NAT, DNS and DHCP. No IPv6. MTU 9000. |
| one virtual machine per node | below |
| one block volume per data drive | in the project, attached to its node as a disk |

The bridge's name is `vg-` and eight characters of a hash of the environment's name, because an interface name stops at 15 characters.

The bridge has MTU 9000. IncusOS leaves its own interface at 1500, so OVN's tunnels run over 1500, and an app on an OVN network has 1442. The centrals are on the LAN itself, where their rafts settle within seconds, section 6.5. A fixed lease in `raw.dnsmasq`, one line per instance, keeps the address of anything the configuration reaches by IP across restores.

#### One machine per node

```
instance <node>, type virtual-machine, created empty and stopped
  limits.cpu, limits.memory                            from the topology
  security.secureboot: <host setting>
  systemd.credential.fully-enable-incus-agent: "true"

devices
  root      disk  pool <pool>, size 50GiB, io.bus virtio-scsi
  vtpm      tpm
  eth0      nic   network <bridge>, hwaddr <pinned MAC>
  <drive>   disk  a block volume on <pool>, io.bus virtio-scsi, one per data drive
```

- **Secure Boot** depends on the host's firmware, below.
- **The agent.** incus-osd enables incus-agent when the systemd credential `fully-enable-incus-agent` exists. Section 7.2 says who may use it.
- **Drive names.** A block volume attached as a disk shows up in the node as `/dev/disk/by-id/scsi-0QEMU_QEMU_HARDDISK_incus_<device name>`, so the device is named after the topology's drive and seeds name drives by id, as on hardware. Every disk's bus is pinned to `virtio-scsi`, because the id depends on it. A drive's name is letters and digits, 30 at most: Incus escapes a hyphen in the serial and hashes a longer name. The limit is SCSI's. On `nvme` and `virtio-blk` Incus hashes past 14 characters.
- **The MAC is pinned,** because the node's network seed names its interface by it.
- **An install medium** is a device of its own while a node installs. An ISO volume is attached as a CD-ROM, or on a named bus as a disk, which an install from a raw image needs, section 5.4.

#### Secure Boot is a host setting

IncusOS needs firmware that reports a Secure Boot state, and which value of `security.secureboot` gives it one depends on the firmware the host's Incus ships with. An Incus package that brings its own QEMU and firmware decides it, whatever the distribution under it, and otherwise the distribution's firmware does.

| Setting | What Incus does | Where it works |
|---|---|---|
| `false` | uses its generic firmware, with no keys | Where that firmware has Secure Boot, as on Debian, and as with Zabbly's Incus package, which brings its own firmware, checked on Debian 13. The IncusOS installer enrolls its own keys. Upstream documents this setting for an Incus virtual machine. |
| `true` | uses its Secure Boot firmware | Where the generic firmware has no Secure Boot at all, as on Void Linux. On a host of the first kind it loads Microsoft's keys and IncusOS can't enroll its own. |

- **Virga finds it when it creates an environment,** before anything is downloaded, and stores it in `user.virga.host`. An environment that exists keeps its own.
  - It starts an empty machine on the generic firmware, in a project of its own, and reads the UEFI variables the firmware writes. Firmware built with Secure Boot writes `CustomMode`, and before `BootOrder`. So `CustomMode` says `false`, and `BootOrder` without it says `true`. That takes 2 seconds, and after 30 the create fails. Deleting the project gets another 30, and an error names one that stays behind.
  - The project is deleted before the create goes on, after an interrupt too, which then ends a test run as at any other time. One that a killed process left is deleted the next time, once it is 2 minutes old.
- **A value that is given wins,** and nothing is started: `--secureboot` or `--secureboot=false` at `virga env create`, `VIRGA_SECUREBOOT` for a test run.
- **An Incus without the API extension `instance_nvram`** can't say what the firmware wrote. The setting is `false` there unless it is given, and the log says why.
- **A wrong `false` is detected.** IncusOS's initrd then stops at `Unable to determine SecureBoot state` on the console and the agent never comes up. Install step 3 reads the console log, section 5.4, and fails with an error that says how to delete the environment and create it again, since it keeps its setting.
- **A wrong `true` isn't.** On a host that takes `false` the firmware then refuses IncusOS's boot loader, the agent never comes up, and install step 3 fails after its 5 minutes with the console log, section 5.4. Its last lines hold `Access Denied -- rejected probably by Secure Boot`, and no error names the setting.

#### Snapshots

A layer is taken with every machine stopped, and a snapshot is refused while one runs: one snapshot of each machine and one of each volume attached to it, all under one name, the layer's name and the first 12 characters of its key, or `empty` for the layer `empty`. A name the machines have already is deleted from every machine before any takes it again. A machine's snapshot holds its root disk, its TPM state and its firmware variables. A restore stops every machine by force, then brings each back to the snapshot. Restoring one doesn't recreate the machine, which would delete its other snapshots. An install restores a machine's system alone, its root disk, TPM state and firmware variables, and leaves its drive volumes as they are, section 5.4.

#### The pool

An environment's machines and volumes are on one storage pool of the host.

- **An existing pool** is named with `--pool` at `virga env create`, or with `VIRGA_POOL` for a test run. Virga uses it and never changes it.
- **Otherwise the pool is `virga`.** Virga creates it the first time it's needed: btrfs, loop-backed, 200GiB, marked as Virga's. A loop file is sparse, so the size is a ceiling. The run prints a line when it creates the pool. Of two runs that both find it missing, the second takes the pool the first created, and waits up to a minute for it to be `Created`.
- **Environments share the pool,** and deleting an environment leaves it. Virga never deletes a pool. `incus storage delete virga:virga` does, once no environment is left.

Virga reaches the pool only through the Incus API and has no code for any driver. The driver decides how fast a layer is taken and restored, so Virga checks it.

| Driver | |
|---|---|
| btrfs | accepted. Snapshots are copy-on-write and instant. |
| ZFS, thin LVM | likely work unchanged. Accepted once a run on each has proven it. |
| `dir` | refused. It copies every disk at each snapshot and restore. |

On a host that runs IncusOS itself Incus refuses loop-backed pools, so only an existing pool works there.

### 5.3 Releases

A release is one IncusOS version, a timestamp such as `202612151427`, with the OS image and every application published under it: Incus, `incus-linstor`, `incus-ceph` and the rest. A virtual cluster runs exactly one release until a test updates it.

#### What IncusOS does

Checked against `incus-osd` at `f64ffc4`.

- A node reads `<server_url>/index.sjson` from its provider and verifies the S/MIME signature against the root CA embedded in its image. Only upstream can sign an index a stock image accepts.
- It takes the first entry that carries its update channel. There is no way to ask for a version.
- It downloads each file from `<server_url>/<version>/<filename>` and checks the `sha256` the index gives.
- The install image holds no applications. A node downloads them on its first boot, even with `check_frequency: never`.
- An update check applies application updates at once and restarts them. Only the OS update waits for the reboot.
- When no entry carries the node's channel, the provider offers only the entry of the release the node is running.
- Upstream lists three stable releases at a time, about three weeks.
- Its index has three channels, `daily`, `stable` and `testing`. A promotion adds a channel to a build, so every stable release is on `testing` and `stable`. A daily build isn't promoted and is on `daily` alone, and the index listed three of them at a time in December 2026.
- It checks the index's signature and nothing else about its age: nothing in incus-osd reads a release's publish time. An index a few days old is accepted while its certificates are valid.

#### The pin

Every virtual node is seeded with an update channel of Virga's own, `virga-pinned`, which no release carries. The provider then offers the node its own release and nothing else, so its applications come at the version of its image and no check ever finds an update.

```yaml
# update.yaml
auto_reboot: false
channel: virga-pinned
check_frequency: never
```

An environment's release is the one `--release` or `VIRGA_RELEASE` names when it is created, else its topology's, else the newest on `stable`. A test run can name another channel to take the newest of, `VIRGA_CHANNEL`, section 10.2, and a channel upstream's index lacks fails with a line that names the channels it has. The release is recorded with the environment and is an input to the `installed` layer's key. Another can be asked for later, section 5.8. Any release upstream still lists can be pinned, on any machine. Whether a daily build installs under the pin as a stable release does hasn't been seen yet, section 14.

The recorded release, `user.virga.release`, is the one the environment was installed on or last restored to, section 5.7. An update doesn't change it. A reinstall sets it to the release the other nodes run, section 5.9.

After a node's first boot the engine reads the version of each application from the IncusOS API and fails the install when one differs from the pinned release. The error says to try a newer Virga, because it means upstream changed the fallback the pin rests on.

#### The release store

The engine keeps releases in a store on the machine that runs Virga, one directory per release. It holds the files a virtual cluster needs for the host's architecture, each checked against its `sha256`, and two kinds of signed index, below. A file is downloaded once, when an environment first needs it. It is on the disk before it gets its name, so a power cut leaves none half written, and one whose size isn't the index's is downloaded again. The raw image is downloaded for `virga incusos media` alone, for the architecture it builds for, and takes 3.9 GB with its compressed copy. The OS image's manifest, which lists its packages and their versions, is fetched when the version of a package in a release is asked for.

| Index | What it is |
|---|---|
| `index.sjson` | the newest signed index that lists the release, replaced whenever upstream's index lists it |
| `newest-<channel>.sjson` | the index in which the release was the newest on that channel, one for each such channel. It is written when a fetched index shows the release so, and never replaced by one that doesn't. |

A fetch overwrites the first, so the second is what lets an update target a release that is no longer the newest, below. A release's directory that holds `index.sjson` alone works unchanged: that index counts while it shows the release as the newest on the channel, and a fetch whose index no longer does keeps it under the second name before it replaces it.

A release upstream has pruned stays usable for as long as its directory is in the store. The store is plain files, and copying a release's directory into another machine's store is all that moving it takes.

#### The mirror

Nodes never reach upstream. The engine serves the store on the test LAN over plain HTTP, the index and the files unchanged, and `provider.yaml` points every node at it:

```yaml
# provider.yaml
name: images
config:
  server_url: http://<mirror>/os
```

Plain HTTP is enough: the index is signed and every file is checked against it. For an install the mirror serves the release's `index.sjson`. For an update it serves the index in which the release is the newest on the channel it is offered on, below.

The mirror is part of the Virga process. It listens on the test bridge's address, and only while nodes install, or until the end of a test that offers a release: a node with its applications installed and `check_frequency: never` skips the check at boot, so nothing asks for the mirror between runs. A mirror that runs in an instance on the test LAN comes with support for a remote Incus server, see Further work.

#### Updating in a test

A test moves a virtual cluster to another release in two steps. First it offers the release, `c.Offer(t, release)`, section 10.1, which is the engine's `install.Offer`:

1. It stores upstream's index for the release when upstream lists it, and otherwise goes by the stored one.
2. It takes the channel on which the store holds the release as the newest: `stable`, else another channel the release's index lists it on. A stable release is offered on `stable` and a daily build on `daily`. A release that was the newest on none of them in any index the store holds is refused, since no node would take it: `release <version> is in no index in the store at <dir> as the newest on <channels>`, with the channels that were tried, `stable or daily` for a daily build.
3. It starts a mirror on the environment's bridge that serves the index in which the release is the newest on that channel.
4. It gives each node that isn't lost the mirror's `server_url` and that channel through the IncusOS API, `PUT /1.0/system/provider` and `PUT /1.0/system/update`, each document read first and sent back whole, since a `PUT` replaces it. The provider's URL changes along with the channel, because the mirror listens on a free port each time.

The mirror serves until the test that called `harness.Start` ends, so an offer made in one step serves the steps after it. Then the update operation runs as it would on a real cluster, its target what the nodes' provider offers, section 6.2.

The mirror can't write an index, so the target has to be the newest release on its channel in some index the store holds. A release upstream has since superseded can be offered when the store fetched it while it was the newest, and not otherwise. An update test installs the newest stable release older than the release under test and updates to the release under test, section 10.2. When the release under test is the newest on its channel, upstream's current index allows the update and nothing kept from an earlier run is needed.

#### On a real cluster

Virga never changes a real node's provider, channel or any other update setting. Its update operation works with whatever the cluster's own provider offers, and refuses a member that would reboot by itself once it has staged an update, section 6.2.

Virga plans such an update from upstream's index, and builds a real node's install image from a release the index lists, so it verifies the index's signature before it uses one for either:

- **Against upstream's root.** The certificate `Incus OS - Root E1` is embedded, as Operations Center embeds it, section 15.2. Virga checks the chain to that root and not which update CA is below it. It checks in Go, so the workstation needs no `openssl`.
- **At the workstation's time,** as a node does, so verifying needs a right clock and a signer's certificate that hasn't expired. Nothing checks how old a signed index is.
- **An index that doesn't verify** counts as one that couldn't be read. The update then has no target and takes `--stage-only` alone, section 6.2, and `virga incusos media` fails. A provider with an `update_ca` of its own gets the same.
- **A virtual cluster's index isn't verified by Virga.** It is upstream's own bytes or a test's, and the nodes verify it.

### 5.4 Installing IncusOS

#### The medium

A node installs from two volumes, both attached as ISO images:

| Volume | What it is | How many |
|---|---|---|
| the install image | the release's `image-iso` file from the release store, unchanged | one per release in the environment, shared by every node, read-only |
| the seed image | an ISO 9660 image labelled `SEED_DATA` with the node's seed files at its root | one per node, a few KiB |

IncusOS reads its seed from a device with that label when one is present, and upstream tests this path. The engine detaches both volumes after the install, as upstream requires for a seed device it didn't write itself.

The other medium, the raw image with the seeds in its seed partition, is what a USB stick gets. `virga incusos media` builds it, section 6.2. The seed partition is the second entry of the image's GPT, labelled `seed-data`, 100 MiB from byte 2148532224 in upstream's layout. Virga reads the entry from the image and writes the seeds there as a tar, from the partition's first sector on. It fails on an image whose second partition has another label, and on seeds larger than the partition.

One system test installs a node from such an image, so that path stays proven. Virga reaches the host through the Incus API alone, so the test imports the image as an ISO volume and attaches it with `io.bus=nvme`, which makes it a disk and not a CD-ROM. The host refuses every write to that disk, though the node takes it for writable, section 15.2.

#### The seeds

Every seed is built from IncusOS's own Go types in `incus-osd/api/seed` and validated before anything boots. A seed file is `<name>.yaml` or `<name>.json`. IncusOS silently ignores a `.yml` file on a seed device. These are a virtual node's, and `<...>` comes from the topology and the environment. Section 6.2 has a real node's.

`install.yaml`:

```yaml
target:
  id: scsi-0QEMU_QEMU_HARDDISK_incus_root
```

The target has to be named because a node has data drives too.

`network.yaml`:

```yaml
dns:
  domain: <domain>
  hostname: <node>
  nameservers: [<gateway>]
time:
  timezone: <timezone>
interfaces:
  - name: uplink
    hwaddr: <pinned MAC>
    addresses: [<address>/24]
    routes:
      - to: 0.0.0.0/0
        via: <gateway>
    roles: [management, cluster, instances]
```

`incus.yaml`. No defaults, because bootstrap creates storage and networks itself and a joining node may have none:

```yaml
apply_defaults: false
preseed:
  certificates:
    - name: virga
      type: client
      certificate: <the environment's client certificate>
```

`update.yaml` and `provider.yaml` are in section 5.3.

`applications.yaml` lists `incus` and then what the modules add, each application once and in the order of the module list. A module adds to a node's seeds by implementing `module.Seeder`:

```go
// package module
type Seeder interface {
	Seeds(t *topology.Topology, node string) Seeds
}

type Seeds struct {
	Applications []string
}
```

linstor adds `incus-linstor` to every node, the diskless ones as well, when the topology has its section, section 6.4. Every install takes the modules' part: a build of `installed`, `virga env reinstall`, a harness's `c.Reinstall` and the media of a real node, section 6.2. A module can be asked for a node the topology doesn't list. What the modules add is in the key of `installed`, section 5.7.

#### Installing a node

1. Stop the machine if it runs and restore its system from its `empty` snapshot: its root disk, TPM state and firmware variables. IncusOS refuses to install over an earlier install. Its data drives stay as they are: an install from `empty` had them brought back by the layer's restore already, and a reinstall keeps them, section 5.9.
2. Attach the install image with `boot.priority=10` and the seed image, and start the machine.
3. Wait for the agent, which comes up within a minute of a boot. Fail as soon as the console log shows `Unable to determine SecureBoot state`, with an error that names the host's Secure Boot setting, section 5.2. After 5 minutes, fail with the console log.
4. Wait for `IncusOS was successfully installed` in the incus-osd journal of the current boot. Fail at once if the machine stops. After 20 minutes, fail with the journal's last 20 lines.
5. Stop the machine, 120 seconds gracefully then by force. Detach both images and start it.
6. Wait until the node answers on its IncusOS API and reports `system_is_ready`. Incus serves that API under `/os` on port 8443 of the node's address, section 6.2.
7. Check every application's version against the pinned release, section 5.3.
8. Give the node's fallback listener a fixed port, 8445, section 6.2. The `PUT` replaces the whole configuration and is refused without trusted certificates, so the engine reads the configuration, changes `listen_address` and sends it back.

The install itself is watched through the agent, because a node that is installing has no API yet. From step 6 on the engine uses the IncusOS API as it would on hardware.

An install takes about three minutes, so the nodes install in parallel and one failure cancels the others. The `installed` layer is taken after every node has passed step 8 and the cluster's machines have been stopped. A reinstall, section 5.9, installs one node the same way.

### 5.5 The model and checks

The model is the typed state of one cluster at one moment. Operations decide from it, checks judge it, and `virga status` prints it. It has a core the engine owns and one part per loaded module.

#### The core

The engine's `model.Cluster` holds what the Incus API says about any cluster, and nothing a module could be loaded without:

| Field | What it holds | From |
|---|---|---|
| `Topology` | the cluster's description as it was given, section 8.1, without any node's `hardware`. Empty when a real cluster is read without one. | the setup, or the environment's project |
| `Nodes` | by name: every node of the topology and every member, each with the address it's reached at, a member's own and else the topology's. A node that isn't a member of its formed real cluster has the certificate of its own that it is held to as well, section 7.2. | the member list, the topology and what the node presents |
| `Server` | the server's version, its cluster-wide config keys, the address of the member that answered and the fingerprint of the cluster's certificate, which names a real cluster, section 5.6. Absent until the cluster is formed, and while no member gives the list of its members. | `GET /1.0` |
| `MembersUnread` | why a cluster that answered gave no list of its members, as without a quorum. Empty when the list was read, and when no cluster answered. | `GET /1.0/cluster/members` |
| `Members` | by name: address, roles, status and its message, architecture, failure domain, groups | `GET /1.0/cluster/members` |

A model with a `Server` has its member list. A formed cluster has a member, so a list that comes back empty counts as one that wasn't read. Every check that goes through the members takes their names from `Cluster.MemberNames`, which fails when the list wasn't read, so a check can't hold because it had no member to ask. The gates that hold without the list are a resume's, sections 6.2 and 6.3, and they go by the plan's members.

A node is a machine. A member is a node that Incus counts in the cluster. Before bootstrap a model has nodes and no members, and a node about to join is a node and not yet a member. Module parts that hold something per machine are keyed by node name, so `virga status` works on a single installed node and bootstrap can gate on nodes that are no one's members yet.

The topology is in the model because a plan is decided from the model and the arguments alone, and bootstrap and join decide from the description.

A topology whose nodes have addresses, section 8.1, describes one real cluster, and the binary may be pointed at another whose members have the same names. So a member is reached at the address its cluster lists for it, whatever the topology says, and the topology's address is for a node that is no member. Such a node presents a certificate of its own, which section 7.2 has the rules for. An environment's nodes are reached at the addresses the environment gave them, and those of a bootstrap that has no remote yet at the topology's.

A member's status is what Incus reports: `Online`, `Offline`, `Evacuated`, `Evacuating`, `Restoring` or `Blocked`. The core's types are Virga's own, not Incus's `shared/api` structs, so a new Incus major version doesn't change the import path of every module.

#### Module parts

Everything else belongs to a module. A module defines its own state type and an accessor, and reads another module's part through that module's accessor:

```go
// in Virga's linstor module
type State struct {
	Controller Controller
	Satellites map[string]Satellite
}

func From(c *model.Cluster) *State
```

- IncusOS state per member is the incusos module's part, on the same terms as LINSTOR's, OVN's or yours.
- A module declares the modules whose parts it reads. A binary whose module list misses one of them refuses to start with exit code 2 and names it.
- An accessor panics when its module's part is absent. That only happens when a module reads a part it didn't declare, so the first test finds it.
- A part's type round-trips through JSON without loss.
- The model holds no secrets. An observer leaves out keys, passwords and tokens, and a module's client reads the ones it needs when it connects. The incusos observer never keeps `pool_recovery_keys`.
- A config key is a secret when Incus hides it, as `network.ovn.client_key` and `acme.eab.hmac`, or when the last word of its last dotted segment, split at `_` or `-`, is `key`, `password`, `secret` or `token`. `user.api-key` is left out. `cluster.join_token_expiry` is kept, because a duration isn't a secret.
- A real node's `hardware`, section 8.1, can hold keys, WireGuard's for one. The CLI and the harness take it out of the topology before they hand it to anything else, so no seed reaches the model, a record or an environment's project. One reaches a layer's key only within the single hash of a package that embeds the topology, section 7.3. Only a local command gets the topology with its `hardware`, which `virga incusos media` needs, section 6.1.

#### Observing

Each module has one observer that fills its part. Observers run in the order of what they read: the core first, then each module after the modules it declared. An observer gets the model built so far, which is how linstor finds its controller in `storage.linstor.controller_connection` and ovn its centrals from `network.ovn.northbound_connection`.

A source that doesn't answer isn't an error of the observation. The observer records what it couldn't read at the grain it reads it, a member or a controller, with the reason. A lost node's IncusOS API never answers, and the model of that cluster still has to be whole enough to plan its removal. Checks and gates treat what couldn't be read as not satisfied.

The core reads from every candidate at once, a real cluster's addresses or an environment's nodes, and takes the first that answers as a member of a cluster, cancelling the others. A member that is down costs nothing once another answers, and `Server` has the address of whichever answered first. When none answers as a member, the core waits for every read. A real cluster's first address in order that answered is then a single node, and an environment's nodes are its topology's. A real cluster that has no remote yet is its topology's nodes at their addresses, section 7.2.

A real cluster from none of whose addresses an answer comes back, each name failing to resolve or each connection failing or timing out, is observed from the earlier model: the run's last whole observation, or a resume's recorded model. Its core is the earlier model's nodes at their addresses, with no server and no members, so a power-off can see its last member gone. Such a model never becomes the earlier one, and the cluster keeps the name the earlier model gives it, its certificate's fingerprint, section 5.6. An address that answers `GET /1.0` with an error fails the observation, and so does a first observation, which has no earlier model.

A real cluster whose members answer `GET /1.0` as clustered and give no list of themselves, as without a quorum, is observed from the earlier model too, each node held to the certificate it has there. `MembersUnread` says why. A first observation, such as `virga status`, fails: `the remote <name> didn't list its members: <address>: <why>`. An environment's model has its nodes without an earlier one, and so has that of a real cluster that has no remote yet, so their first observation doesn't fail.

In an operation only the gates and the steps before anything changed judge a model without the list, and only the operation's first one. Each later observation of the run fails without it, an environment's too, so a wait goes on until the list is there and a step that needs a new model ends with that error, `the cluster didn't list its members`. Why goes to the run's log and not into the error, so a wait's report stays the same and its remedy comes, section 5.6. Nodes that are in no cluster have no list either, and an operation on them goes on.

The earlier model stands only for its own cluster. When one of the members that answer has another certificate fingerprint than it has, the observation fails: `the remote <name>: <address> answers as the cluster <fingerprint> and not as <fingerprint>, which it was before`. So a resume isn't carried out on another cluster at the same addresses, whose list wasn't read. An earlier model without a server knows no cluster, and the observation then fails as a first one does.

Every read is bounded. The nodes are read in parallel and a node's read gets 30 seconds at most, so a node that accepts a connection and never answers costs its own entry and nothing else, as does one that accepts none, such as a paused machine. The cluster module reads the pools and then the lists of instances and volumes, 30 seconds each, so its part takes a minute at worst. The linstor module's takes 2 minutes and 5 seconds at worst: 30 seconds for the controller's certificates, 5 to pick one of several controllers, 30 for its version and lists, and 60 to look up its name and then its instance, with the sizes of the devices read meanwhile. With one controller on `http` it is a minute and a half. The nodes' and Incus's lists are read beside all of that. The certificate of a node of a formed real cluster that is no member is taken at the TLS handshake, and nothing more is asked of the node there. An observation waits for it 10 seconds at most, 5 for the connection and 5 for the handshake, so a node that accepts the connection and never answers adds nothing to the modules' own reads of it.

**A host that takes a request and never answers is asked once in an observation,** once for its IncusOS API, the paths under `/os`, and once for its Incus. The first read waits out its time. Every request of the same kind after it fails at once, and its reason is `<host> took a request and didn't answer in time, and is not asked again in this observation`, with `a request for <target>` in it when Incus was to pass it on. The core's reads and the modules' share this by host, `?target=` and API, so a member that hangs on what it passes on to one node is still asked for the others.

- **A host is silent** when a request got its connection, TLS handshake included, and its time was up before any answer. A connection or a handshake that fails or times out doesn't count, and neither does a request that was cancelled, as the core cancels the others once a member answered, so a later read tries such a host again.
- **A host that answered once is never silent,** with an error status too, on the API and for the `?target=` it answered. So one container whose SFTP server hangs doesn't keep Virga from the next one, though the requests for both go to the same member, section 6.4.
- **Incus and the IncusOS API are apart,** since each can hang alone. A member whose IncusOS API hangs still gives the cluster's pools and lists, and a node whose Incus hangs is still read by the `incusos` module.
- **A node whose own IncusOS API is silent has 5 seconds for its Incus's `GET /1.0`** in place of 30, unless its Incus answered before in the observation. Incus answers that request from memory, so one that takes longer most likely hangs as well. A node where both hang costs an observation 35 seconds, or a minute when the core waited for it too, however many modules read it.
- **It lasts for one observation.** The next one asks every host anew, and an operation's requests outside an observation always go out.
- **A request that is spared isn't in the run's log,** since it never went out.

#### What a module keeps

Some facts can't be observed. Which instances the last power-off stopped and which it left running as infrastructure, what ran on a member before its reboot, or that a drive held a pool before its node was reinstalled, is known only because Virga did it.

A step can keep such a fact: a small JSON document under its module's name, which replaces what the module kept before. Keeping nil removes it, and so does keeping a nil pointer, slice or map. Each observation loads every module's document once, after the core, and hands each observer its own, so it reaches a plan through the model like everything else. Environments and real clusters keep through one interface, `module.Keeper`, so a module keeps the same way on both.

- **For an environment** it is on the project, `user.virga.kept.<module>`. A layer's manifest holds a copy, and restoring the layer brings it back.
- **For a real cluster** it is a file per module under `<state>/virga/clusters/<fingerprint>/`, local as the records are. Until bootstrap has formed the cluster the directory is named after the remote, section 5.6.
- **A document that couldn't be saved fails its step at once,** since no observation would bring it back.
- **A gate never rests on it,** because it may be missing. Kept state feeds notes and choices: what a power-on starts, the infrastructure it waits for, what a reboot starts again, a warning about a drive.
- **It holds no secrets,** as the rest of the model. A tool's state, below, may.

#### A tool's state

A tool that Virga runs on your code has a state of its own, tofu's for one, section 6.6. It travels as its module's kept document and is a different kind of thing from a kept fact. A kept fact is small and may be missing. A state is neither.

It is saved gzip then base64, and a layer's manifest copies it as it copies every kept document. Restoring `platform` brings back the state that matches the machines, and restoring `clustered` brings back none. This holds for it:

- **It has an allowance, 64 KiB as stored.** Every command reads the project's config whole, and each layer's manifest holds a copy. An apply whose state is over the allowance fails once tofu has run. The state stays in its file, the document is then `{"file": "<that file>"}`, and the error names the size, the allowance and the path. The next apply starts from the file. A named layer taken then holds the path and not the state, and a later apply of the same run writes that file, so after a restore of the layer an apply starts from what the file holds by then, which can be newer than the machines.
- **The next apply rests on it, so an apply marks itself before tofu runs.** The document is `{"state": ..., "in_flight": "<the state file tofu is writing>"}` from before tofu starts until the state it leaves is kept. It has no `state` when the apply starts from none.
- **tofu never writes the only copy of the state an apply starts from.** An apply that starts from a state over the allowance first writes it to `terraform.tfstate.started`, beside the file tofu writes, and the document has that path as `file` while tofu runs. So a Virga killed at any moment loses no state there was to start from. The copy is removed once another state is kept. One that can't be removed stays, and the apply doesn't fail for it.
- **Only a state is kept,** and a file is one when it holds a JSON object, so one that was cut off isn't. When tofu leaves other content, it is moved to `terraform.tfstate.broken` beside the file and the step fails. When tofu leaves the file empty or gone, the step fails if the apply started from a state. In both cases the state the apply started from is put back into the file and the document stays as marked, and an apply that started from none keeps nothing. A move or a put-back that fails leaves the document as marked too, and the error says so.
- **With no document at all an apply plans from no state,** which is right on a cluster nothing was applied to. Virga doesn't look whether the root's resources exist all the same. Where they do, tofu can only create, and Incus refuses the first one that exists. So the error of every apply that fails after it started from no state ends with one line more: `the apply started from no state. If this cluster holds the root's resources already, their state is lost, and restoring a layer brings back a cluster and a state that match`. Nothing that exists is changed or destroyed on the way.
- **It may hold secrets, an environment's alone,** which the adapter made up for the test. The module's part of the model is empty, so the state reaches no model, record or status, and no gate rests on it.

A document with `in_flight` set was left by an apply that never kept its state. The next one then says which state it starts from. When it fails, its error ends with one line more wherever that state may lack what the cluster holds:

| The document | The apply starts from | It says | The last line of its error |
|---|---|---|---|
| there is none | no state | nothing | the one above, `the apply started from no state` and so on |
| has a `state` or a `file`, and no `in_flight` | that one | nothing | none |
| `in_flight` holds a state | that one, as tofu left it | `an apply never kept its state, so this one starts from what it left in <path>` | `the apply started from what one that was cut short left, so the cluster may hold resources that no state names. Restore a layer with virga env snapshot restore` |
| `in_flight` is empty or gone, its directory is there, and there is a `state` or a `file` | the `state` or the `file` | `an apply never kept its state and left none in <path>, so this one starts from the state kept before it` | `the apply started from the state kept before one that was cut short, so the cluster may hold resources that no state names. Restore a layer with virga env snapshot restore` |
| `in_flight` holds anything else, and there is a `state` or a `file` | the `state` or the `file` | `an apply never kept its state and what <path> holds isn't a state, so this one starts from the state kept before it` | the same as in the row above |
| `in_flight` is empty or gone, its directory is there, and there is neither | no state | nothing | the one above, `the apply started from no state` and so on |

What tofu left in `in_flight` lacks what it created after its last write when tofu was killed, or when its output's reader went away, as with a killed Virga. The apply can then fail on Incus's `already exists`, and the way out is to restore a layer.

An apply that can't read the state there was fails before tofu runs, and the document stays as it is. Each of these errors ends with `so the cluster may hold resources that no state names. Restore a layer with virga env snapshot restore`:

| The document | The error begins with |
|---|---|
| `in_flight` holds anything else, and there is no `state` and no `file` | `an apply never kept its state and what <path> holds isn't a state` |
| `in_flight` is gone with its directory, whatever else there is | `an apply never kept its state and <path> is gone` |
| the `file` the apply would start from is gone | `tofu's state is over the allowance and <path>, which held it, is gone` |
| the `file` the apply would start from holds anything else | `tofu's state is over the allowance and <path>, which held it, holds none` |

#### Recorded models

A model serializes to one JSON document: the core, then each part under its module's name. A recorded model is that document in a file. Checks and decide steps are unit-tested against recorded models, and a recorded model loads only in a binary that has every module the recording names. A recording with a field the binary doesn't know is refused with the part named, so a recording that no longer matches its types fails loudly instead of loading with zero values. A field the recording lacks loads as its zero value.

The recorded models committed to Virga's repository come from virtual clusters only. A model of a real cluster holds no secrets, but it still describes someone's infrastructure, and it stays on the machine that recorded it.

#### Checks

A check is a Go function of the model that returns an error: `cluster.Healthy`, `linstor.SatelliteOnline("node-2")`, `ovn.RaftComplete`. A check that takes arguments is a function that returns a check. The same check serves four uses:

- `Eventually` in a test, while things settle
- an assertion after a step
- an operation's postcondition
- `virga status` on a real cluster

A check that a module lists for `virga status` is a `model.NamedCheck`. Its `Summary` and `Covers` are the summary and the description of its command, `virga cluster healthy` for one. A column that a module adds to `virga status` has a `Help`, a few words on what its values say. A module whose observation runs commands in instances, as ovn's does, implements `module.Executor`. Its `Executes` names them, for the help of each command that reads a cluster.

### 5.6 Operations

An operation observes the cluster into a model, decides a plan from it, and only then acts. The same code runs on a real cluster and on a virtual one. An operation that needs a read no other run needs, as the update does with the provider's offer, does it once per run, a resume's included: after the first observation, into that same model, and before the plan and its gates. Only a gate that observes again, below, has it read again, into the new model.

#### The plan

A plan is built by the operation's owner and by every loaded module that takes part in it. It has four kinds of entry:

| Entry | What it is | When it runs |
|---|---|---|
| gate | a named condition on the model that must hold for the operation to be safe | all of them, before any step |
| step | one change: what it says, how to do it, and how to tell it's done | in plan order |
| wait | a check that must hold within a deadline | in plan order, before the entry after it |
| postcondition | a check that says the operation worked | all of them, after the last step, within a deadline |

Every gate from every module is evaluated before anything changes, and all the failures are reported together. An operation with a failed gate is refused: nothing changed, exit code 2. Its error reads `refused, nothing changed:` and then every failed gate with its reason. Once the gates have passed, an operation that works on your repository checks it too, section 7.3.

A gate that can't be judged for a reason that another gate of the plan reports marks its failure with that gate's name, `model.Unjudged`. Several gates need what one server says, and while it doesn't answer its reason is given once. Such a gate is `not judged, it waits on the gate <name>`, in the run's lines and events and in the refusal. It never counts as passed.

- **It is not judged only while the gate it waits on is refused on the same model.** When that one holds, isn't in the plan or waits on it in turn, the gate is refused with its own reason, so nothing runs past a gate that wasn't judged.
- **When the gate it waits on waits on another,** it names the refused one at the end.
- **Outside the gates the mark says nothing.** A wait, a postcondition or a check that `virga` or a scenario asks fails with the reason itself.

A gate can say how long its condition may take to hold, `Plan.GateWithin`, for one that also fails for a moment on a cluster that is well. While every gate that is refused says so, the run observes again every 2 seconds and asks every gate on the new model. The last time is on an observation that began once the longest time of those that are refused had passed, counted from the first model. A gate that isn't judged has the time of the one it waits on, whatever its own.

- **All gates have to hold on one model.** A gate that held before and fails now is judged like any other.
- **It prints `gate <name>: waiting, <report>` once** for each gate that waits, and `not judged` once for each that waits on another. At the end comes every gate's `ok`, `refused` or `not judged` by the model that decided. A dry run waits as well.
- **It refuses at once** when a gate without such a time is refused, or when its check says that waiting won't help. A gate has no time either in a plan that can't pass on a later model, as one of linstor's made without the controller's lists, section 6.4. The error has every failed gate, as above.
- **The plan stays the one made from the first model,** which the record has and the plan's lines go by. The steps start from the newest one.
- **An observation that fails is no answer about a gate,** and neither is one without the list of the members, section 5.5, so the run asks on. When the last one fails, the refusal has each failed gate's last report and then why there was no model.
- **An observation takes its own time,** section 5.5, so the refusal can come minutes later than the gates' times when nothing answers.
- **A resume that finds another cluster than its record's is refused at once.** A server that gives no list of its members and proves to be of another cluster fails the observation instead, so there the refusal comes once the time has passed.

A wait is for a condition that has to be true again mid-operation. The OS update waits for replicas to be in sync before each next reboot, which a gate at the start can't promise.

A plan also says things to the person who reads it. None of them changes what runs or refuses anything:

- **A section,** `Plan.Section`, is a part of the plan that is read as one, such as one member's reboot. The entries and notes added after it are in it, a hook's too, and its title is printed above them. What comes before the first section has no title.
- **A note,** `Plan.Note`, is a line in its section that explains or warns, such as a member that boots a newer OS at its next power-on. The things it is about, such as instances, are its items and not part of its text.
- **The summary** says what is about to happen, a line each. `Plan.Summary` adds one, and `Plan.Caution` one that mustn't be missed: data that is deleted, or a run that is going to stop. The operation adds its own lines and each hook those of its part. `Plan.Carried` tells them that a command or a person carries the operation out, below, where the plan's own steps don't run. It is printed under the plan's header and once more right above the confirmation, section 7.4.

Postconditions decide whether an operation worked, whoever carried it out. For a removal: the member is gone, the OVN rafts and chassis are clean, LINSTOR forgot it. The owner and every hook add their own. They are checked together, as one wait named `postconditions` with a deadline of 5 minutes, so a timeout prints the diagnosis as any wait's does.

#### Order

The owner's plan function decides where its own entries go and where each hook is called. Among the modules that implement a hook, a module runs after the modules whose parts it declared it reads, and the order of the module list breaks ties. Listing modules in another order can't reorder an operation.

#### Waits

A wait polls its check every 10 seconds until it holds or its deadline passes.

- **It says why it's still waiting,** printing what the check reports whenever that changes, and nothing while it stays the same.
- **A check can say that waiting won't help.** The wait then fails at once with the check's reason. A DRBD connection that went `StandAlone` never recovers by waiting.
- **A wait can carry one remedy,** a `plan.Remedy` with a name, what it says and what it does, which reports whether it fixed something. It runs when the check's report hasn't changed for a stall period, and is given the model the check failed on, or none when the last observation failed. LINSTOR's sync wait re-attaches replicas that stopped resyncing.
- **A remedy that fixed something doesn't run again.** It has its own time to work, `Settle`, or without one another stall period. If the report then stays the same for that long, the wait fails and prints the diagnosis, as a timeout does. Once the report has changed, as after a fix of only a part of what the wait waits for, the wait goes on to its deadline. A request that was sent counts as a fix whether or not its answer came back.
- **A remedy that found nothing to fix** leaves the wait running to its deadline and says so, `remedy <name> found nothing to fix`. It runs again after the next stall period without a change, since what the wait waits for may still be on its way.
- **A remedy that fails on an error the cluster answered,** as a step does below, fails the wait at once. Any other error goes to the run's log.
- **On a timeout it prints a diagnosis:** what each member sees on its own, as section 7.4 describes.
- **A wait can carry a probe in place of its check,** asked every 2 seconds. Its timeout prints the diagnosis of the run's earlier model, section 5.5, since the wait observed none.
- **A wait can say how to go on when it fails,** where only the operation knows it. The text follows the wait's last report, which it is made from, and comes before the two commands every unfinished operation names. It comes at the deadline, when the remedy changed nothing and when the check says that waiting won't help, so it doesn't speak of the time. A join's last wait has one and a power-on's wait on the infrastructure, section 6.3, and so do waits of an update and of a member's reboot, section 6.2, and the waits on LINSTOR of a power-off, a power-on, an update and a member's reboot, section 6.4.

#### Order among members

An operation that works through the members one by one has an order of its own, and its hooks can constrain it. A hook gives constraints, `plan.Before`, each saying that one member comes before another and why, and the owner sorts the members with `plan.Order(preferred, constraints)`: at each place it takes the first member of its own preference whose predecessors are placed, so every constraint holds and the preference decides the rest. A constraint that names a member the cluster lacks is passed over. Constraints that contradict each other fail a gate that names them, each as `<first> before <then> (<why>)`. A hook that can't tell its constraints gives the reason beside those it knows. When these can hold together the same gate fails with that reason, which `model.Unjudged` can mark as another gate's to report. The update prefers the members that don't vote first, then the voters, the database leader last, each group by name, and its hook is `incusos.Orderer`, section 6.2. linstor's constraints put the members with LINSTOR storage first and the controller's member last among them, section 6.4, so there the leader isn't always the last to reboot.

#### Steps

A step says how to tell it's done with its `Done`, a check of the model like any other, and the runtime asks it twice. What couldn't be read doesn't count as done. An answer that a step's probe, below, gives after the run was interrupted or the deadline passed counts for nothing.

- **Before the step,** against the live cluster. A step that is already done is skipped and shown as such.
- **After `Do` returns,** against a fresh observation at once and then every 10 seconds until the step's deadline, a minute unless the step names another. A step that never becomes done has failed, whatever `Do` returned.
- **An error the cluster answered fails the step at once,** an error status or an operation that ended in failure, and `Done` isn't asked. `Do` marks such an error with `plan.Final`, as it marks any failure that waiting can't change, a document it couldn't keep for one. An answer that waiting changes isn't final: the `Do` asks again for as long as it sees fit, as the reboot's evacuate and restore do while Incus answers that it can't reach the member yet, section 6.2. Any other error, a connection that broke or a timeout, may have lost the answer, so it goes to the run's log and `Done` decides until the deadline: a join whose request loses its connection while Incus restarts is done once the member shows up. An error that isn't marked counts as a lost answer.

A step with nothing observable, restarting a service for one, leaves `Done` out. It fails when `Do` does, and the operation's record decides whether it ran. One that is safe to run twice can set `Again`, which has no place beside a `Done`, and a resume then runs it though the record has it as done.

A step that only keeps a fact, section 5.5, and changes nothing in the cluster can set `Keeps`, which has no place beside a `Done` either. A command or a person carries out the cluster's changes and can't keep a fact for Virga, so a carried run runs these steps first, section 5.6. That is for a fact a later operation goes by, as the power-off's list. A step that keeps one for a later step of the same plan leaves `Keeps` out, since who carries the plan out does both, as with `note what runs on <member>`, section 6.4.

A step can carry a probe, a question its `Do`'s module asks the cluster directly, a dial of one address for one. The runtime then asks the probe where it would ask `Done`, before the step and after `Do` at once and then every 2 seconds, and observes nothing for the step. `Done` still says how the step stands on the model a plan is listed from. A probe is for a step whose `Done` reads one thing that the rest of an observation would wait long for, as a member that is off makes every other read of it run into a timeout. While the runtime waits after `Do`, the probe's report goes to the run's log each time it changes, `step <name>: waiting, <report>`, and isn't printed.

#### The operation record

An operation writes a record once its gates have passed and it is confirmed, before its first entry, unless a command or a person carries it out, below. The record is the directory `<state>/virga/operations/<id>/` and holds three files:

| File | What it holds |
|---|---|
| `model.json` | the model the plan was built from |
| `log.jsonl` | a line per gate, step, wait and postcondition, with the run and the outcome, and a line when a step's `Do` begins. A failed step's line has `unsent` when its `Do` said that its request changed nothing, and `answer`, the error that request was answered with, when it was refused |
| `record.json` | the operation, its cluster, the id and arguments of each run, its status and the process that holds it |

A run names the record of its first operation by its own id and each later one by a new id of the same form, as a layer's build does for its bootstrap and its power-off. A resume goes on under the record's id.

A plan is a pure function of the model and the arguments, so the record reproduces the plan exactly. `record.json` is replaced whole and the log grows a whole line at a time, so a kill leaves a record that reads, and a last line the kill cut short is ignored.

The record is what resuming works from. A plan rebuilt from the live cluster can't finish a removal: once the member is gone from Incus, nothing says which OVN raft server or chassis was its.

- **The plan's structure comes from the recorded model.** Resuming rebuilds the plan from it and walks the entries in order, asking each step's `Done`, or its probe when it has one, against the live cluster.
- **Its safety comes from the live cluster.** A gate is a function of the live model, and every gate runs again on resume. Two of the update's judge what the plan itself was decided from instead, the release the provider offered and the order among the members, section 6.2. The gates on the volumes' sizes of a power-off and of a member's reboot do so too, section 6.4. A gate has to pass when its subject is already gone. If the lost node answers again between the failure and the resume, the gate refuses. It has to pass on what its own operation already did too: a node that is a member of the cluster being formed passes bootstrap's gates, so a bootstrap can be resumed and run twice. Where the live model can't tell, a gate also reads which steps an earlier run of its operation began, `Plan.Began`, from the record's log: poweroff's gate passes a member that isn't `Online` once its power-off began, section 6.3. A step whose `Do` says that its request changed nothing hasn't begun. It marks the error of a request that never left with `plan.Unsent`, and of one that was answered with an error with `plan.Refused`, which keeps the answer. Both fail the step at once as `plan.Final` does, and the log has the failure as `unsent`, with its `answer`, the last of which a gate reads by `Plan.Answered`. That holds only when every start of the step, run by run, ended so. Any other start counts as begun, one without an outcome too, since its process was killed. Only the power-off's steps say so, section 6.3. Every other step that started counts as begun however it failed, a refused `reboot <member>` for one.
- **The record serves the rest of the runtime too:** `virga operation show`, `virga operation log` and `virga operation wait` read it, and `--detach` hands it to another process, below.
- **A record holds a recorded model,** so a run that failed is a test case for the decide step that planned it, on the machine that has the record.

An operation is unfinished from the moment its record is written until it ends as done or is abandoned. A failed step, a wait that timed out and a process that died all leave it unfinished, and so does a run that SIGINT, SIGTERM or SIGHUP ends, which cancels what runs. A run started with SIGHUP ignored, as `nohup` does, goes on when its terminal closes. A refused operation changed nothing and leaves nothing behind, and a run interrupted at its confirmation is refused.

While a process runs an operation, the record names it: its host, its process id, the host's boot and the process's start time. Linux gives the last two in `/proc`, macOS through `sysctl`. A process that got the same id later, after the holder ended or after a reboot, isn't the holder, and a record that names no boot and start time is held by no process of its host. The record names no process once the run ends.

A cluster has at most one unfinished operation. Starting another is refused with exit code 2, and the message names `virga operation resume <id>` and `virga operation abandon <id>`. A dry run starts nothing, so it isn't refused: a note names the unfinished operation, and the dry run writes no record and takes no lock.

- **Resuming can change flags.** `virga operation resume <id>` takes the operation's own flags, and one that is given replaces the recorded value. Positional arguments can't change. The plan is rebuilt from the recorded model and the new arguments, and the record keeps both sets. A join that failed on an old pool goes on this way with `--wipe`.
- **A resume is checked like a first run.** It observes the cluster, runs every gate of the rebuilt plan against that live model, and prints the plan with what is done and what is left. On a real cluster it asks for confirmation again, so a wipe added on resume is listed before anyone confirms it.
- **A resume is refused,** with exit code 2 and nothing changed, for an id no record has, a record that is done or abandoned, one of another cluster than its target is now, one whose operation or recorded model needs a module this binary lacks, one whose recorded model has no part of a module this binary has, and one a process may still run: its holder on this host while that process lives, or a holder on another host, which this host can't tell is gone. The refusal says which.
- **Abandoning gives an operation up** and changes nothing on the cluster, and the record stays readable. `virga operation abandon` refuses a record whose holder still runs on this host and names the process, which would overwrite the abandon as it ends.
- **Entries have names.** The log refers to a gate, step, wait or postcondition by its name, unique within its kind, so a plan that gained a step still knows which of the others ran.
- **A restore ends it.** Restoring a layer or deleting an environment abandons the environment's unfinished operation and says so, because the cluster it described is gone. The records stay readable. A restore refuses, before any machine stops, an operation whose holder still runs on this host, as `virga operation abandon` does.

A record names its cluster. An environment is named by its name and by the id it got when it was created, so a new environment under an old name inherits nothing. A real cluster is named by the fingerprint of its certificate, and before bootstrap has formed it, by the name given to `--cluster`. A record is local to the machine that ran the operation, see Limitations.

A run's record and what its steps keep, section 5.5, are under one name for the whole run. A real cluster that bootstrap forms has no certificate when the run starts, so both are under `remote:<name>`, `<name>` being what `--cluster` was given:

- **Bootstrap's last step moves what the modules kept** to the cluster's fingerprint, where every run through the new remote looks. The record stays where it is.
- **An unfinished record under `remote:<name>`** also refuses a run through the remote `<name>`, which finds the cluster by its fingerprint.
- **A resume reads the cluster at its topology's addresses** when the record is under `remote:<name>` and its operation forms the cluster. Every other resume on a real cluster goes through the remote, with the cluster's certificate expected.

#### Carried out by a command or by hand

An operation can be carried out by an external command, section 7.1, or by a person, section 10.1, in place of its plan's gates and of the steps without `Keeps`. The run refuses a cluster with an unfinished operation as every run does, builds the plan for its postconditions and its notes, and prints the notes. A dry run and a run on a real cluster print the summary too and list the steps with `Keeps`, as a plan's own run lists its steps, who carries it out, `command <path>: to do` or `by hand: to do`, and the postconditions, and a real cluster asks for the confirmation. Then those steps run, in plan order and with no record. When one fails or the run is interrupted during it, the command never starts and the person is never asked. Then the operation is carried out, and its postconditions are waited for as one wait named `postconditions`, 5 minutes, as any plan's are. The run ends with `operation <module>.<operation>: done`. A plan without a postcondition has nothing to check, as a join's of a node the topology lacks, so the run fails once the operation is carried out and says that nothing was checked and that whether it is done isn't known.

A run by hand reads every 2 seconds whether the person continued. A read that fails is made again until the run ends, and is printed unless it failed the same way as the one printed last.

Such a run writes no record. The engine has none of the command's or the person's steps to resume from, and a command's refusal changed nothing on the cluster. What the steps with `Keeps` kept before the command started stays. A resume that a command or a person would carry out is refused with exit code 2, since there is no record to go on from.

#### Detached operations

There is no daemon. `--detach` plans and asks in the foreground, then hands the record over to a process of its own:

1. The run observes, evaluates the gates, prints the plan, asks for the confirmation on a real cluster and writes the record, as any run does. It prints the plan on an environment too, since another process carries it out.
2. In place of carrying the plan out, it leaves the record held by no process and releases the environment's lock.
3. It starts the same binary again as `virga operation resume <id> --yes`, in a session of its own, with `VIRGA_DETACHED=1` and its stdout and stderr in `detached.stdout` and `detached.stderr` of the run's directory. The `--yes` passes on the confirmation that was just given for that record and those arguments.
4. It returns once the record has the new process's run, and prints `operation <id>: detached, virga operation wait <id> waits for it`, with exit code 0.

The background process takes the environment's lock, on an environment, runs the operation and writes its record as it goes, as any resume does.

- **`--detach` needs no `--yes`,** since the foreground asks. A refusal comes from the foreground, with exit code 2 and no record.
- **A process that ends before it took the record** fails the command with exit code 1. The command copies both files to its own stdout and stderr, says the operation is unfinished and names `virga operation resume <id>` and `virga operation abandon <id>`. It never says `detached` then.
- **`virga operation resume <id> --detach`** works the same way.
- **`--detach` with `--dry-run` is a usage error.** An operation a command or a person carries out is refused with `--detach`, exit code 2, since it keeps no record to go on with. So is one whose client key has a password, section 7.1, since the background process has no terminal to ask at.

`virga operation wait <id>` reads the record every second until the operation has ended or `--timeout` passes, 5 minutes by default. An operation has ended once it is done, abandoned, or unfinished with no process left that may run it, so a wait on one whose process died returns at once. One held by a process of another host counts as running, since this host can't tell whether that process is gone. A long operation is waited for in pieces that fit a tool's time limit, by running `wait` again for as long as it exits 3. `show` and `log` read the same record.

| Exit code | `virga operation wait` |
|---|---|
| 0 | the operation is done, `operation <id>: done` |
| 1 | it ended unfinished, with its failure or `its process is gone` and how it goes on, or it was abandoned, or its record couldn't be read. For a detached process that is gone it names its output, the `detached.stderr` of the run that started it. It looks for one at the operation's last run and the one before it only. |
| 2 | a usage error, or an id no record has |
| 3 | it was still running when the timeout passed: `operation <id> is still running after <timeout>, at <kind> <name>`, the last entry of its log |

A script can then loop on 3, and `wait && next` can't take a timeout for done.

### 5.7 Layers and the cache

A layer is the state of a whole virtual cluster at one point of its build, kept as a snapshot of every machine and every volume attached to it, taken under one name while all of them are stopped. A test starts from the lowest layer it needs.

| Layer | What it holds | Built by |
|---|---|---|
| `empty` | the machines, their disks, TPM and firmware state, the test LAN | the engine |
| `installed` | IncusOS installed from seeds, every node ready, the release pinned | the engine |
| `clustered` | the cluster formed, every node joined with its local pools, and LINSTOR with its Incus pool where the topology has linstor's section | `virga cluster bootstrap`, with the parts other modules have in it |
| `platform` | OVN where used, then your infrastructure code. The reference topology has none. | the modules' operations and your code |
| a named layer | whatever a test left, under the name it gave | that test, or `virga env snapshot create` |

#### Declaring a layer

`empty` and `installed` are the engine's. A layer above them is a value: its name, the layer below it and the intents that build it, in order.

```go
// package cluster
var Clustered = layer.New("clustered", layer.Installed, Bootstrap.With(BootstrapArgs{}))
```

- `clustered` is the cluster module's, since the engine imports no module.
- `platform` is declared in your adapter, section 7.1, because what it builds is yours.
- The setup lists the layers a binary knows, so `virga env create --layer` and `virga env rebuild` can name them.
- A build ends with the cluster stopped and the snapshot taken.
- **A layer's name** is lower-case letters, digits and hyphens, starting with a letter. The binary checks the setup's layers when it starts, and `harness.Start` checks them too. A name listed twice or that is the engine's, a layer with no intent or with one no loaded module owns, a named layer, and a layer below that the setup doesn't list refuse to start with exit code 2.
- **A named layer that a test takes** is the value `layer.Named(name, below)`, which `harness.Start` is given to start from it. The setup doesn't list it, since nothing builds it.

#### The key

A layer's key is a hash of the key of the layer below, the layer's data and the code that builds it. A layer is restored only when its key matches. Nothing is reused silently.

| Input | What it covers |
|---|---|
| the key below | everything the layer was built on |
| data | what the layer reads, below |
| code | every package reachable from what builds the layer |

| Layer | Its data | What builds it |
|---|---|---|
| `empty` | the topology without its `release` and `modules`, and the host settings | `hosaka.cc/virga/env` |
| `installed` | the release, and the applications the loaded modules add to each node's seeds, section 5.4 | `hosaka.cc/virga/install` |
| a declared layer | the arguments of each intent, the file of each command that carries out an operation of the build, and the topology's section of each module that builds it. Where one of them works on the staged copy, section 7.3, an input `file <path>` for each staged file too. | the module that owns each intent and every loaded module that takes part in one, itself or through another module's hook, section 6.1, and the same for the power-off and power-on of the module that implements `op.Power`, since every build ends with a power-off, section 6.3. Where one of them works on the staged copy, the package of each environment file's writer too. |

The code is what the layer actually depends on, package by package:

- **The packages** are those that build the layer and everything they import, listed with `go list -deps`.
- **A package built from local source** is hashed by the content of the source and embedded files its build takes, test files left out. That covers your own modules, a replaced checkout, and Virga itself while it's being developed. Section 7.3 has what this means for a file git ignores.
- **A released module** counts once, whichever of its packages are reachable, with the hash `go.sum` records for it, which pins its contents and not only its version string. So does a vendored module. In a `go.work` workspace the hash comes from the `go.sum` of any of its main modules, and `go.work.sum` isn't read.
- **As the binary was built.** `go list` runs with the build's own `CGO_ENABLED`, and outside a workspace when the binary was built outside it, which Virga tells by a workspace module the build has at a released version. A binary built outside a workspace that none of its dependencies is part of, and run inside one, isn't told apart. Where another module of that workspace asks for a newer version of a shared dependency, the key has the newer version.
- **The standard library** counts as the Go version.
- **A command that carries out an operation of the build** adds the hash of its file. The operations of a build are the layer's intents and the power-off and power-on of the module that implements `op.Power`. The input is `command <path>` for a command that the operation's spec names, section 6.1, with the path as the spec has it, which section 7.1 resolves. It is `the command bound to <module>.<operation>` for one that a scenario binds to the operation, section 10.1. That one runs in place of the spec's, so the spec's adds nothing then. A file that can't be read fails the key, and `harness.Start` with it. A command bound to any other operation adds nothing, and neither does `harness.ByHand`.
- **A module that works on the staged copy** implements `seam.User`, and the copy is then data of each layer the module helps build. Such a layer's key takes the copy once the repository has passed the check of section 7.3, and without that the layer has no key, below. A staged file's hash is of its mode and content, or of a link's target. An environment file isn't staged from your repository, so its content there is in no key, and the code that writes it is. A writer in the adapter's `main` package brings in everything that package imports. In `examples/cluster-basic` an edit to `main.tf` makes `platform` stale, `file main.tf changed`, and leaves `clustered` alone. In `examples/cluster-linstor` a module that works on the copy takes part in bootstrap, so the same edit makes `clustered` stale too.
- **What a layer's build stages is held to its key.** The key is taken before the build starts. Each staging of the build, section 7.3, compares the files as they were copied, before the placement edits, with the ones in the key. On a difference its step fails and the build ends with exit code 1 and no snapshot. The error names the layer, the step and three files at most: `file main.tf changed since the layer's key was taken, so nothing was applied from the copy. Run virga test again, or virga env rebuild platform`. Either of the two builds the layer from the repository as it is then, on the highest layer below whose key matches, which is restored and not built again. `virga env create` run again refuses, since the environment is there. In a scenario that binds a command to any operation, section 10.1, the error ends with `Run virga test again` alone. The CLI knows no binding, so its rebuild could build another layer.
- **So is each command that a layer's build runs,** one bound to an operation and one that an operation's spec names. Its file is hashed again right before it starts. When the key has another hash the command isn't run, its operation fails and the build ends as above: `the command bound to cluster.poweroff changed since the layer's key was taken, so it wasn't run. Run virga test again`, or `command <path> changed` for a spec's own, with the ending that a staging's error has. An edit while the command runs isn't noticed, though a shell reads a script as it goes.
- **An edit after a build's last staging and the end of its last command** doesn't touch the build. The next run finds the layer current or stale by the repository and the commands as they are then.

Editing an app module or a test leaves the cluster layer alone. Editing bootstrap, or a helper it imports, makes the cluster layer and every layer above it stale. A comment counts as an edit, which is the price of not parsing the code.

One function computes the keys, whoever asks, so the CLI and a test run on the same checkout get the same ones. The exception is a scenario that binds a command to an operation of a layer's build. The CLI knows no binding and builds the layer with other code, so one key for both would be wrong. To the CLI the layer that the scenario built is stale, `the command bound to cluster.poweroff is gone`, and `virga env snapshot prune` deletes it. Section 12 has what that costs.

- **In a source tree,** a process inside its main module's source, with a Go toolchain on the path, hashes with `go list`. The process is in the directory `VIRGA_DIR` names, and in its working directory when that isn't set. So a build the launcher made hashes its adapter wherever in the repository `virga` was started, section 7.1. A test ignores `VIRGA_DIR` and uses its working directory, its package's. A test run is in a source tree, and so is a `cmd/virga` built and run from Virga's checkout.
- **A released binary** hashes nothing. It is one whose build info gives its main module a version that isn't `(devel)` and doesn't end in `+dirty`, and a hash for every dependency. Every layer takes the whole binary as its code: its main module at that version, each dependency with its hash, and the Go version. A clean build of a commit without a tag is one too. Go gives it a version made of the commit, `v0.0.0-20261225135655-b624e8c99e6f` for one, which says what its code is as exactly as a tag does.
- **Any other binary can't tell what it was built from,** and says why: `go list` fails in its source, with go's error, or gives no answer within 10 seconds, its source is there and no go tool is on the path, it was built in a `go.work` workspace and runs outside it, it was built from a tree with changes that weren't committed, or it is a development build run outside its source.

A binary that can't tell its code keys no layer. Every snapshot is stale and what changed is that reason alone. A restore needs `--reuse-stale`. A build or a prune is refused with exit code 2, and the error says to run it in the directory of its source code. `virga env create` refuses before it makes sure of the pool, so nothing has changed.

A repository that can't be staged, section 7.3, does the same to the layers that need the staged copy and to no other:

- **A layer whose key takes the staged copy has no key,** and neither has a layer built on it. Its snapshot is stale and what changed is that reason alone, the refusal's own text.
- **`virga env snapshot list` shows it so** and isn't refused. It exits as it does for any stale layer.
- **A restore of it needs `--reuse-stale`.** Its build is refused with exit code 2, and so is a prune, which would delete a snapshot that may be current.
- **Every other layer is keyed as ever,** so `virga env snapshot restore clustered` works outside a checkout where bootstrap applies none of your code.
- **An interrupt while a key is taken** ends git's listing. It says nothing of the repository, so no layer is stale for it.

Taking a named layer, below, computes no key but its own, from the one the layer under it was stored with. So neither a binary that can't tell its code nor a repository that can't be staged stops `virga env snapshot create`. `c.Snapshot` fails the test in the first case, since it keys the test's code.

A named layer's key is a hash of its name, the key of the layer it was taken on and, for one a test takes, the code of the test binary that took it, since the steps that led to it are that code. Its manifest holds the release of the layer below.

- **The test binary's code** is every package of its test package and everything they import, its test files included, built with its tags, hashed as above.
- **`c.Snapshot(t, name)`** stops the cluster, takes the layer keyed with that code and starts the cluster again, section 10.1.
- **`harness.Start` restores a named layer** only when its whole key matches, or with `VIRGA_REUSE_STALE` the newest of its name, and never builds one. Without such a snapshot it fails the test, says what changed, and that the test that calls `c.Snapshot` takes it.
- **One that `virga env snapshot create` takes** has no code in its key, only its name and the layer below. Where a test then looks for one of its own, what changed is that: `it was taken with virga env snapshot create, which keys no test's code`.
- **Taking one deletes the older ones,** the snapshots of the same name on the same layer that have another key, with a line for each. `virga env snapshot create` deletes one a test took too. If a delete fails, the new layer is there, and the error names the `virga env snapshot delete` that is left to do.
- **It is taken on a layer the setup builds.** On `empty`, whose machines have no system, on another named layer and on a layer the binary doesn't build, `virga env snapshot create` refuses with exit code 2 and `c.Snapshot` fails the test, before anything stops. An environment may hold one on `empty` from an earlier Virga. It counts as current, and `harness.Start` takes it only with `VIRGA_REUSE_STALE` and then waits for machines that never start.
- **No layer is taken while a node is lost.** A layer doesn't keep the list of lost nodes, section 5.9, and its restore would start a dead node's machine from its disk as the kill left it. `virga env snapshot create` refuses with exit code 2 and `c.Snapshot` fails the test, before anything stops, and the refusal names the lost nodes and `virga env reinstall <node> <env>`.

#### The manifest

Each layer has a manifest on the project, `user.virga.manifest.<layer>.<key>`: every input with its own hash, the code one local package or released module at a time, and the release the layer was built on. In `examples/cluster-basic` `clustered`'s is about 9 KB and `platform`'s about 14. When a key doesn't match, the engine compares manifests and says what changed, "package hosaka.cc/virga/cluster changed" or "the topology changed", not just that something did.

The manifest also holds what the modules kept when the snapshot was taken, section 5.5. The list of apps `poweroff` stopped is there, which `poweron` needs to start them again, and so is tofu's state, which the next apply starts from.

#### Getting to a layer

`virga env create`, `virga env rebuild` and `harness.Start` bring an environment to a layer the same way. The layer's snapshot is restored when its key matches. Otherwise the highest layer below whose key matches is restored, and every layer from there up is built.

- **`empty` is the environment as `virga env create` makes it.** When its key doesn't match, or `virga env rebuild empty` asks for it, the environment is deleted with every snapshot it has, the named layers among them, and created again under its name, with a new id, on the same pool and with the same Secure Boot setting. A line says so, with what changed. `harness.Start` refuses that while the environment holds work done by hand, section 5.8.
- **Every restore puts back** what the modules kept and the release the layer was built on, both from its manifest. A restore by key puts back the setup's topology too, so a build above it reads the module sections its key was made of. Until every machine is back, `user.virga.layer` names no layer, and the restored layer's keys are written in one update.
- **A layer is there** when every machine and every volume attached to it has its snapshot and the project its manifest. A snapshot that failed halfway leaves a layer that isn't there.

#### Reusing a stale layer

Rebuilding the cluster layer costs minutes, and an edit to a comment in bootstrap doesn't need it. Reusing a stale layer is allowed, as a choice:

- **`--reuse-stale` applies to the layer asked for.** `virga env snapshot restore --reuse-stale` restores its snapshot whose key matches, else its newest whatever its key, and so does `harness.Start` with `VIRGA_REUSE_STALE`, which `virga test --reuse-stale` sets. A layer with no snapshot is built by key as always, and a stale layer below it is never built on.
- Every such restore prints the layer and what changed since it was built, from the manifest.
- `virga env rebuild <layer>` does the opposite and rebuilds a layer whose key still matches, from the highest layer below whose key matches.

#### Where layers live

Layers are snapshots inside the environment, so an environment's layers go when it does. `virga env snapshot list` shows them, the newest first, with their keys, the layer each was taken on, when, whether each is current and which one the machines run from. It reads without starting a run, so it leaves no run directory. A named layer is current while the layer it was taken on is: the command line can't hash a test binary, so `list` and `prune` judge a named layer a test took by the layer below too. An environment keeps one snapshot per layer name and key, and of a named layer one per layer below.

A declared layer that the setup no longer lists isn't taken for a named one. Its manifest has the arguments of the intents that built it, so its snapshot is stale, `layer <name> is no longer one the setup declares`, and `prune` deletes it.

- `virga env snapshot prune` deletes every snapshot that isn't current, `empty`'s excepted, with its manifest, and whatever a snapshot that failed halfway left.
- `virga env snapshot delete <layer>` deletes a layer's snapshots, and with `--key` only those whose key starts with it. `empty` goes only with the environment.

### 5.8 Environments

An environment is one virtual cluster: its machines, its network and its layers. It is the Incus project `virga-<name>`, named after its topology unless another name is given, and it lasts until `virga env delete <name>`. A test that fails leaves its environment as the failure left it.

#### Its state lives in Incus

Everything Virga knows about an environment is on its project, as `user.virga.*` config keys, and its lock is a profile in the project, below. No local file can disagree with what Incus holds, and an environment on a remote Incus server needs nothing copied.

| Key | What it holds |
|---|---|
| `user.virga.owned` | Virga's mark, section 5.2. The bridge carries it too. |
| `user.virga.schema` | the version of this table |
| `user.virga.id` | a random id from its creation, which operation records name |
| `user.virga.topology` | the topology the environment was created from, replaced by the setup's at each restore by key, section 5.7 |
| `user.virga.release` | the pinned release, section 5.3: the one the environment was installed on, after a restore the one the layer was built on, and after a reinstall the one the other nodes run, section 5.9. An update doesn't change it. |
| `user.virga.subnet` | the /24 its test LAN uses, section 8.1 |
| `user.virga.host` | the host settings it was created with: the storage pool and Secure Boot |
| `user.virga.layer` | the name and key of the layer its machines currently run from, none while a restore runs |
| `user.virga.manifest.<layer>.<key>` | a layer's manifest, section 5.7 |
| `user.virga.kept.<module>` | what a module keeps, section 5.5 |
| `user.virga.from` | the directory `virga/` was in when the environment was created, or the working directory of a `virga` without one |
| `user.virga.use` | who used the cluster last since its layer was put there, below: the command, whether a test ran it, and when |
| `user.virga.continue` | `waiting` while a test waits on a person, set by the test, then `continued`, set by `virga env continue`. The test removes it once it goes on or gives up, and a restore removes it, section 10.1. |
| `user.virga.lost` | the nodes a fault destroyed, a JSON array of their names, sorted, section 5.9 |
| `user.virga.client.certificate`, `user.virga.client.key` | the client certificate the nodes trust, and its key |

The client key is on the project because whoever can reach the project can already run commands in its nodes through the agent. Keeping the key elsewhere would protect nothing. It is a throwaway key, made for this environment and trusted by nothing else.

Layers are snapshots of the environment's machines and volumes, so an environment's cache lives and dies with it. Section 5.7 has the keys.

`virga env create` makes the machines and installs them, so it ends at `installed` with the nodes running. `--layer` names a layer above it to build to, section 5.7. `--layer empty` is a usage error, since the machines of `empty` have no system to start.

- **A name that is taken is refused** with exit code 2 before the pool or anything else is touched, and the error names `virga env delete <name>`. It is checked again inside the lock: the project is the lock of an environment not made yet, since Incus creates a project of one name once. Of two creates of one name the loser is refused the same way, and is never told to delete the winner's environment.
- **The names `local` and `images` are refused.** An environment's cluster is a remote under the environment's name in every client configuration Virga writes, section 7.1. The Incus client keeps the remote name `local` for itself, and `images` is the public image server there. `virga env create` refuses either with exit code 2 before it asks for the host, and `harness.Start` fails the test before it touches anything. The name is the environment's, so a topology with such a name is created under another one.
- **An environment that doesn't exist is refused** with exit code 2 wherever a command names one, and the error names `virga env create <name>` and `virga env list`. `virga env delete` is the exception: it says the environment doesn't exist and exits 0.

`virga env list` shows whether each environment runs: `running`, `stopped`, `2 of 3 running` for one of which some machines run, and `no machines`. After its release, its nodes and its subnet it shows when the oldest of its machines was created, the directory it was created from and who holds its lock. It has a `-` for the directory of an environment that an earlier Virga created.

The release a layer is built on is the one `--release` or `VIRGA_RELEASE` names, else the environment's own, the recorded one. `virga env rebuild <layer> --release` pins the environment to another release and builds from `installed` up. The snapshots of the old release stay, for `virga env snapshot prune` to delete. A reinstall after an update changes the recorded release, section 5.9, and with it the key of `installed` where no release is named, so the layers built before the update are no longer current.

`virga env create` and `harness.Start` end with the environment running. `virga env rebuild`, `virga env snapshot create` and `virga env snapshot restore` leave it stopped, and say that `virga env start` starts it.

#### Work done by hand

A test starts by putting a layer back, which replaces the cluster in the environment. So the environment records who used its cluster last, and a test refuses to replace one that was last used by hand, before it changes anything.

- **An operation counts as work by hand** from its first change on, a detached one too. A dry run, a check, a refused operation and one that finds nothing to do don't count. A resume of what a test's operation began leaves the cluster the test's, since a failed test names that resume as the way on.
- **`virga env shell` counts where nothing is recorded yet.** On what a test left it doesn't, since such a shell is there to look at a failure and would otherwise block the next run, so the next test replaces what was changed there. It records nothing on an environment another process holds.
- **What Virga can make again doesn't count,** so `virga env create`, `start`, `stop`, `reinstall`, `rebuild` and `virga env snapshot restore` record nothing. Putting a layer back removes the record.
- **`virga env snapshot create` removes a record of work by hand,** since the layer keeps that work.
- **An environment with a layer taken by hand isn't created again** for a test either. A stale `empty` asks for that, section 5.7, and it deletes every layer the environment has. `c.Snapshot` still replaces a layer of its own name on the same layer, section 5.7.
- **The refusal names what would go,** the cluster, the layers that `virga env snapshot create` took, or both, and the ways on: give the tests another environment with `VIRGA_ENV`, or let them replace all of it with `virga test --replace`, which sets `VIRGA_REPLACE=1`. It names `virga env snapshot create` too where that would keep the work. A test doesn't ask, since `go test` gives it no terminal.

#### Stopping and starting

`virga env stop` and `virga env start` run `virga cluster poweroff` and `poweron`, section 6.3, and stop and start the machines through the host. Where the spec of either names a command, the command carries it out, section 5.6. The harness stops and starts an environment the same way, and there a command that the scenario binds to either does, section 10.1.

- **`virga env stop`** runs the poweroff when the nodes form a cluster, deciding that and planning the poweroff from one observation, then stops every machine that still runs, within 2 minutes and then by force. A poweroff that refuses changes nothing, and its error names `virga env stop --force`, as `virga env snapshot create`'s does. A first poweroff refuses a member that isn't `Online`, one whose machine was stopped behind Virga's back for one.

  An observation also has no cluster when none of the members gives a list of the members, as without a quorum. So before it runs no poweroff, the stop sends every running node one more `GET /1.0`, all at once. It waits up to 30 seconds for all of them to answer, and ends at the first that answers clustered. When all say that they aren't clustered there is nothing to power off, and nothing is said. Otherwise the line `env <env>: no poweroff` says why:
  - `the nodes are in a cluster that didn't list its members`. A member that lost the quorum while it ran gives this one, since it still answers `GET /1.0`. The database leader still gives the list for a moment after the others went down. A stop in that moment runs the poweroff, which refuses, since nothing answers at their addresses.
  - `Virga can't tell whether the nodes are a cluster: `, and then what each of them answered.

  Both end with `so Virga stops no app itself and keeps no list of them for the next power-on`. The machines are then stopped through the host. Incus itself starts the apps again that ran when their member went down, unless their `boot.autostart` says otherwise. The stops at the end of a layer's build and in `virga env snapshot create` say it too.
- **`virga env stop --force`** stops every machine at once and runs no operation, as a power cut does. It is the way out of an environment whose poweroff refuses.
- **`virga env start`** starts every stopped machine, then asks each node's own Incus every 10 seconds whether it is clustered, since a clustered node that starts answers only once its database has a quorum. That is the wait `the nodes say whether they are a cluster`, which prints its report whenever it changes, as a wait does. A round ends at the first node that answers clustered, and a timeout gives the last whole round's report. A member that lost the quorum while it ran still answers clustered, and then the next wait, for poweron's gates, lasts until the quorum is back.
- **Once one node answers that it is clustered,** `virga env start` waits until poweron's gates hold, as the wait `the gates of cluster.poweron hold`, so a gate that refuses on a list Incus can't read yet is waited out, then runs the poweron planned from the observation they held on. A list that comes and goes after a reboot can't refuse it then. It runs none once every node has answered that it isn't. A real `virga cluster poweron` still refuses at once.
- **The poweron waits until every member reaches the others,** once every member is online, section 6.3. This is the wait `every member reaches the others`, within 2 minutes, and every operation that starts a member has it. Each member the cluster lists is asked `GET /1.0?target=<other>` for every other, each request within 30 seconds, every 2 seconds until all are answered. A member's Incus remembers which members it couldn't reach and looks again at a heartbeat, every 10 seconds. After a cold start two members can therefore both be `Online` while one still refuses to pass a request to the other, section 15.2, and poweron's own wait reads every member through a single one, which doesn't show it. A node that isn't a member isn't asked.

  A member this machine can't dial is passed over when another member reached it in the same round, since Virga can use a real cluster through one address, and a wait that failed there would fail an update that worked. That one address needn't be a member's own, a forwarded port isn't. So when this machine can dial no member at all, the address that answered passes on a request to each of them instead, unless it is the address of a member that is left out.

  A member's reboot has the wait `<member> and the others reach each other` once the member is back, section 6.2. It asks the same way, among that member and the others that are `Online`, and only a failure between the member and another one counts. But the address that answered passes requests on even when it is the address of a member that isn't waited for. That member just gave the list, so it is up, and on a resume of a roll it can be `Evacuated` and the only way to the others.

  A member that the wait `every member reaches the others` leaves out is neither asked nor asked for:

  | Where | Leaves out | Why |
  |---|---|---|
  | `virga cluster poweron`, and `virga env start` through it | none | Its first wait holds once every member answers. A lost node that is still a member fails the start there, before this wait. |
  | `virga env start` after a poweron that a command carried out | the nodes recorded as lost | Their machines are left down, and the start waits for none of them itself. |
  | `virga cluster bootstrap` | none | Every member is a node it joined itself. |
  | `virga cluster join` | the members the plan's model has as `Offline`, and those it has as `Evacuated`, `Evacuating` or `Restoring` at whose address nothing answered, but never the node that joins | It has no gate on the other members, so a join beside a dead member does its work and has to end. Incus never lists a member as `Offline` that was under maintenance when it went down, so there the address decides. A resume rebuilds the plan from the recorded model, section 5.6, so it leaves out the same members. A join run again for a node that is a member already can find that node `Offline`, and it is the one to wait for. A member that goes down after the plan was made isn't left out. The join then fails on the wait with its work done, until the member is back or the operation is abandoned, and its text says so, section 6.3. |
  | `virga incusos reboot` | none | Its gate wants every other member online and ready, on a resume too. |
  | `virga incusos update` | none | Its gate wants every member online, on a resume too. |
  | `c.Start(node)` of the harness | the nodes still recorded as lost | Their machines are down. With half of the nodes or more lost there is no quorum, and it doesn't wait at all. Nodes that say they are no cluster, as from the layer `installed`, have no members to wait for. |
- **After a poweron that a command carried out** the start itself waits until every member reaches the others, since none of the plan's waits ran. The members may still be starting then, so the wait has what is left of the 15 minutes below, and 2 minutes at least. When it times out, a start run again is not refused, since a command keeps no record, and runs the command again.
- **The two waits before the poweron share 15 minutes,** counted from when the start begins. The start ends with a wait until every node is ready. A timeout of the two or of one of the poweron's own, or a remedy of one that changes nothing, prints the diagnosis, and its error names the ways out, one that stops nothing first:
  - One of the two, or the one after a command, ends with `virga env start <env> run again waits on and stops nothing. virga env stop --force <env> stops its machines, as a power cut does`.
  - One of the poweron's own waits leaves the poweron unfinished, which refuses another `virga env start`. It names `virga operation resume <id>` and `virga operation abandon <id>`, as every unfinished operation does, and then ends with the sentence on `virga env stop --force`.
- **A lost node is left down,** section 5.9: its machine isn't started, it isn't asked whether it is clustered and it isn't waited for, and a line names the lost nodes and `virga env reinstall <node> <env>`. The poweron's plan still waits for a lost node that is a member, as a dead member holds a real cluster's power-on. The start then fails and leaves the poweron unfinished, and `virga operation abandon` and `virga cluster remove` take the node out of the cluster.
- An environment that is stopped already is left as it is, and a start on one that runs only runs the poweron again. An interrupt cancels a machine's stop or start, as it does a wait.

#### One process at a time

A virtual cluster belongs to the process that is using it. That process holds the environment's lock, a profile named `virga-lock` in the project. Its config key `user.virga.holder` names the holder's host, its process id, its command and when it started, and no instance uses the profile.

Taking the lock creates the profile. Incus creates a profile of one name in a project once, inside the transaction that writes it, so two processes can't both succeed. Releasing the lock deletes the profile, and deleting the environment deletes it with the project.

The lock isn't a key on the project. Incus checks a project update's ETag before the transaction that writes the update, so two updates with the same ETag can both succeed. Checked against Incus at `b2f925d`.

- A process that finds the lock held refuses with exit code 2 and says who holds it.
- A lock whose holder is a process on this host that no longer exists is taken over, with a line saying so. The takeover deletes the old profile and creates a new one, which two processes arriving together could both do, so it is best effort.
- Any other stale lock needs `virga env unlock <name>`.

A run's tests go one at a time against its environment, and the lock is why a second `go test` on the same environment refuses instead of corrupting the first.

### 5.9 Faults

A fault is something the engine does to a virtual cluster that an operator would never do on purpose. Faults take an environment and can't be given a real cluster.

| Fault | What the engine does | Depth |
|---|---|---|
| `Kill(node)` | stops the machine by force, as a power cut does, then records the node as lost. `virga env start` leaves it down, section 5.8. | full |
| `Start(node)` | refuses a node that isn't lost. It powers a killed node on again with its disks as they were, then takes it off the list. Then it asks the nodes that aren't lost whether they are a cluster, as `virga env start` does, and ends once every member reaches the others, or once every node has answered that it isn't clustered. The two waits share 15 minutes, since the node boots first. With half of the nodes or more lost it ends at once, section 5.8. It is the case "a node that answers again isn't lost". | full |
| `Reinstall(node)` | installs the node again, section 5.4: its system from its `empty` snapshot, its data drives kept as they are, on the release the other nodes run, below. Then it takes the node off the list. It is how a lost node is rebuilt, and how a rebuilt node meets its old pool. `virga env reinstall` runs it, under the environment's lock. | full |
| `Partition(groups)` | nodes in different groups can't reach each other. The host still reaches all of them. | contract |
| `SlowDisk(node, drive, limit)` | caps a drive's throughput with the disk device's `limits.read` and `limits.write` | contract |

A node the topology lacks is an error of each fault. The lost nodes are the project's `user.virga.lost`, and `virga env show` lists them. A restore removes the list, in the same project update that records the restore, since every machine comes back from the layer's snapshot. No layer holds a lost node, because none is taken while a node is lost, section 5.7.

A reinstall installs the release the environment's other nodes run, so a node rebuilt after an update is on the release of the cluster it joins again.

- **It asks each other node** that isn't lost and whose machine runs for its release, through the IncusOS API. A node that is lost, whose machine doesn't run, or that runs and doesn't answer has no say, and the install's log names one that didn't answer.
- **Their release becomes the environment's,** `user.virga.release`, before the install starts, so an install that fails leaves the new record.
- **While they run more than one release it refuses** with exit code 2 and nothing changed: `<node> runs <release> and <node> runs <release>, finish the update before a reinstall`.
- **With no other node that answers** it installs the release the environment is recorded at, also when every other machine runs and none answers.

A node killed seconds after a write loses what was still in its page cache. A test that checks data after a fault syncs first, which the probe does for it, section 10.1.

## 6. Modules

### 6.1 The module interface

A module is a Go package: the part of the model it observes, its checks, the operations it owns and its part in other modules' operations. Virga's own modules use this interface and nothing else.

#### Declaring an operation

An operation is a value in its module's package, made from a spec and typed by its arguments:

```go
// package cluster
type RemoveArgs struct {
	Member string `arg:"member" help:"The member to remove"`
}

var Remove = op.New(op.Spec[RemoveArgs]{
	Name:    "remove", // virga cluster remove <member>
	Summary: "Remove a member that's lost for good",
	Plan:    planRemove, // func(*plan.Plan, *model.Cluster, RemoveArgs)
})
```

The arguments struct is the one definition of what the operation takes:

| Use | What the engine does with the struct |
|---|---|
| the CLI | derives the positional arguments, the flags and their help from its tags |
| a test | `cluster.Remove.With(cluster.RemoveArgs{Member: "node-1"})` is the intent a scenario asks for |
| an external command | gets it as JSON on stdin |
| the operation record | stores it as JSON |

- **Every exported field is an argument,** a positional with `arg:"<name>"` or a flag with `flag:"<name>"`, and `help:"..."` is its help. Positionals keep the order of the fields.
- **An argument is** a `string`, a `bool`, an `int`, a `[]string`, or a type that parses from text and writes itself as text. A `[]string` takes more than one value, and only the last positional can be one. A `bool` is never a positional, and no flag takes the name of one the engine adds. `op.New` panics on a struct it can't use, so the first test of the module finds it.
- A module never imports the CLI framework. `--dry-run`, `--yes`, `--detach`, the help layout and the exit codes come from the engine for every operation.
- The spec carries the summary, the description and the examples that the command's help prints.
- **The spec's `Observe`** reads what this operation alone needs into its module's part of the model, section 5.6. The update reads the provider's offer in it.
- **The spec's `Forms`** says that the operation forms its cluster, so `--cluster` may name a remote the Incus client doesn't have yet, section 7.2.
- **A module that owns operations** implements `op.Owner`, whose `Operations` lists them, and each becomes a command under the module's name, section 9.

An operation is carried out by a plan or by an external command. A spec has `Plan`, or `Command` with the path of a tool and `Posts`, a function of the arguments that gives its postconditions, since it has no plan to carry them. `op.New` panics on a spec with both `Plan` and `Command`, with neither, or with `Posts` and no `Command`. One without `Posts` is carried out and then fails, since nothing checks it, section 5.6. A script kept for now is then an operation like any other, with a name, help and postconditions, on a real cluster as well as in a test. The CLI carries it out by its command, section 5.6, and its help gives a command's exit codes. A definition's `Command()` is `""` for an operation its plan carries out. Section 7.1 has the contract an external command follows.

#### Taking part in another module's operation

The module that owns an operation exports one hook interface per operation, in its own package. A module takes part by implementing it, and the owner's plan calls every loaded module that does:

```go
// package cluster
type Remover interface {
	RemoveMember(p *plan.Plan, c *model.Cluster, a RemoveArgs)
}

// package linstor
var _ cluster.Remover = Module{}

func (Module) RemoveMember(p *plan.Plan, c *model.Cluster, a cluster.RemoveArgs) {
	if From(c).Settings == nil {
		return // the topology has no linstor section
	}
	// p.Gate(...), p.Step(...), p.Post(...)
}
```

- A hook adds gates, steps, waits and postconditions to the plan it's given. It changes nothing itself.
- A hook takes the operation's arguments struct, so a new argument doesn't break the modules that take part.
- **A removal's part goes by the topology or the cluster's settings,** and not by what the lost member ran. Its steps are always planned, and one is done when nothing of the member is left.
- **The spec's `TakesPart`** says whether a module implements one of the operation's hooks, and the operation's help names each loaded module for which it does.
- **A part can have hooks of its own.** linstor's part in bootstrap calls the modules that implement `linstor.ControllerHost`, and its part in the update those that implement `linstor.ControllerUpgrader`, section 6.4. A module whose part has a hook implements `op.Through`, whose `TakesPartThrough(d op.Definition, m module.Module) bool` says whether `m` answers a hook its part in `d` has. A module that answers takes part in the operation like one that implements the owner's hook, and so does one that answers a hook of its own part: the help names it, its code and its section are in the layer's key, section 5.7, and the repository is checked for it when it works on the staged copy, section 7.3.
- An operation with more than one moment has one method per moment. The power-off has one while every app still runs and one once they have stopped. The OS update has one before anything is staged, one before a member's check and one before the first reboot, and it asks one which members need a reboot although they run the target. The reboot has one before a member's reboot, one after it and one after the member's restore, which the update's roll calls for each member, and one that a member's evacuation asks as it begins. The join has one before the join, one after, and one for what the join answers about the member, section 6.3. Bootstrap and join have one more, for the drives a module's pools are on, section 6.3 too.
- Every module that implements a hook carries the `var _` line, so the compiler rejects a method whose name or signature drifted.

The cluster module's remove knows nothing of LINSTOR or OVN. A cluster on plain ZFS loads incusos and cluster only, and its remove is the cluster module's entries alone.

#### A local command

A module can have a command that reaches no cluster and has no plan, as `virga incusos media` is. The module implements `op.LocalOwner`, whose `Locals` lists its commands, each an `op.Local` with a name, its help, its arguments and the function that runs it.

- The function gets the topology with each node's `hardware`, section 8.1, the release store, the loaded modules' part in a node's seeds, section 5.4, the certificate the Incus client presents to a remote and the command's stdout.
- The command takes no `--cluster` and no `--env`, and prints plain text whatever `--format` says.
- An error that wraps `op.ErrRefused` ends it with exit code 2, any other with 1.
- An operation, a check and a local command of one module can't share a name.

### 6.2 incusos

The incusos module owns what happens to a node's operating system: updates, reboots, the nodes' storage and install media.

#### Its part of the model

Per node, a member or not, read from that node's own IncusOS API:

| What | From |
|---|---|
| the running release, the release staged for the next boot, whether the system is ready, the uptime, and when the node booted, below | `GET /1.0`, `environment.os_version`, `os_version_next`, `system_is_ready`, `uptime`, and the read's round trip |
| the boot's id, empty when the journal can't be read | `GET /1.0/debug/log?boot=0&entries=1`, `_BOOT_ID` |
| whether IncusOS reboots by itself once it has staged an update, the update channel, check frequency, and the last check: its status, when it began, whether a reboot is needed, and on a node that reports them whether a check runs and the OS's own status | `GET /1.0/system/update`, `auto_reboot`, `channel`, `check_frequency`, `status`, `last_check`, `needs_reboot`, `in_progress`, `os_status` |
| the provider | `GET /1.0/system/provider` |
| each application's version, its friendly version and whether it's pinned, or why its read failed | `GET /1.0/applications/<name>` |
| each drive: its id, whether it boots the node and the pool it's a member of. Each pool: its type, drives and volumes. | `GET /1.0/system/storage` |
| the security state: Secure Boot, the TPM, whether the node counts itself degraded. Never the recovery keys. | `GET /1.0/system/security` |
| the fallback listener: whether it's active, its address, whether it's persistent, and the fingerprints of the certificates it trusts | `GET /1.0/system/fallback-listener` |
| the route that answered, below | the client |
| the reason, when the node doesn't answer | the failed request |

The boot is the answer's time less the uptime, to the second, `booted`, the latest the node may have booted. `boot_spread` is how much earlier it may have booted, in whole seconds: the read's round trip, rounded up to the second, and the second the uptime is truncated to. `virga incusos reboot` tells a reboot by the boot's id, and by these times where a model has no id, below. The uptime alone can't tell it, since it passes the value it had before again minutes after the reboot.

The update state is read before `GET /1.0`, so a check that ends between the two is never read as over with its release not staged yet. The journal is read last, so one that never answers takes no other read's time.

In an update's run the part also holds `offers`, what each `images` provider the nodes follow offers: for each `server_url` and channel, the newest release that carries the channel, none when no release does, or why the index couldn't be read. A node that isn't a member of a formed real cluster is left out, section 7.2. The update reads `<server_url>/index.sjson` once per server when the run starts, section 5.6, within 30 seconds each, and presents no certificate. A virtual cluster's is read with no proxy, since the mirror is on the host's bridge. A real cluster's is read through the workstation's proxy settings and verified, section 5.3. An offer also has the version of the LINSTOR satellite that the release carries, or why that wasn't read. It is read only where a member the offer is for has the application `incus-linstor`, from the release's `image-manifest` of that component for the node's architecture, a file of the index that is checked against its `sha256` as any other. A manifest that can't be read refuses nothing, the plan then says that the version isn't known, section 6.4. No observation reads an index: a status and a power-on's waits must not depend on upstream, and after a power cut there may be no internet yet.

An application whose read fails keeps the reason and leaves the rest of the node read. With Incus stopped, incus-osd answers 500 for the `incus` application, and that is the node the fallback route exists to read.

The part also holds what the module kept, the pools Virga created, below.

#### Reaching a node's IncusOS API

Checked against `incus-osd` at `f64ffc4` and Incus at `42684fb`. incus-osd has no network listener of its own.

- Incus serves the IncusOS API under `/os` on its port 8443.
- The fallback listener serves it when Incus can't. incus-osd starts the listener by itself when Incus fails to start, when the node's local storage fails to come up, and when the node boots from its backup image. With `persistent` set, it starts at every boot. In an update from Incus 7.7 to 7.8, a member whose Incus waited for the others for under 30 seconds didn't start it, section 14.
- The listener is on a random port unless `listen_address` fixes one.
- It trusts only the client certificates in its own configuration. incus-osd fills that list once, when Incus is first set up, with the client certificates in the preseed of the node's Incus seed. A certificate added to Incus later isn't on it.
- An Incus that is still starting answers a remote client with 503, `/os` included. A member that was updated ahead of the others stays in that state until they catch up, and the startup check admits requests that another member forwards, both read from the code. On the update from 202612151427, Incus 7.7, to 202612192303, Incus 7.8, the members behind caught up within 28 seconds, below, and the member ahead was read at its own address throughout, though one read of it stalled for 23 seconds before it answered. While its Incus restarted, the other members answered 500 for it, `Missing event connection with target cluster member` and `Target cluster member is unavailable`, and the next poll read it at its own address again. A request forwarded to a member that waits longer hasn't been seen to work, sections 14 and 15.2.
- An Incus whose database has lost its quorum still serves `/os`. The last member of a power-off, the others off, answers its `:poweroff` on its own address, section 6.3, seen on Incus 7.7 and 7.8. An Incus that is shutting down serves it too: the 503 it answers then leaves the `os` API out, `cmd/incusd/daemon.go` at 7.7.0 and 7.8.0.
- IncusOS refuses to stop Incus, `:stop`, unless the fallback listener is active.

The module's client tries these routes to a node, in order:

| Route | When it works |
|---|---|
| the node's own address, port 8443, `/os` | Incus on the node is up. The normal case, and the only route to a node that isn't a member. |
| another member that is `Online` or `Blocked`, with `?target=`, by name | the node is a member, and this machine can't reach it at its own address or its Incus is starting. While a stage runs every member behind is `Blocked`, so those are tried too. |
| the node's fallback listener | it is active, and Virga knows where it listens: on a virtual node the port the install fixed, on a real one the port found in an earlier model, else in the model at hand, else a port the other nodes report for theirs, below |
| another member that is `Evacuated`, `Evacuating` or `Restoring`, with `?target=`, by name | the node is a member. Incus passes the request on whatever the state of the member that got it, `apiOSProxy` in `cmd/incusd/api_os.go`, read at 7.8.0, so such a member serves, and it can be the only one this machine reaches. These come after the fallback listener because Incus never says `Offline` of a member that was evacuated before it went down, so one of them can be off, or take a request and never answer, and ahead of the listener it would hold it up for its share of the time, below. The gate `<member> is lost` of `virga cluster remove` relies on that read, section 6.3. |

- **A route didn't answer** when the request failed before a response, or the response was 502 or 503. An Incus that is starting answers 503, and Incus's proxy answers 502 when incus-osd is down.
- **On a route through another member a 500 is no answer either.** Incus answers 500 when the forwarding member can't reach the target, read in Incus at `b2f925d`.
- **Any other status is the node's own answer,** an error included, and no other route is tried. While a route before it is still asked, an error waits for that one to end, since a listener that doesn't trust the client refuses what a slow member may still give.
- **A client tries the route that answered last first,** then the others in order. Every observation starts a fresh client, so each one reaches a node at its own address first, section 7.2.
- **A member that hangs holds the next route up for its share of the time.** An observation's read of a node has 30 seconds over all its routes. A request through another member has the time left divided by the routes left, itself among them, and then the next route is asked beside it. The request goes on, so a slow member is still heard, and the first route that answers ends the others. The node's own address and its listener have all the time left before the next route is asked, so one that takes the request and never answers uses it up. A module that reads the node later in the same observation passes over what was silent before, section 5.5, but not over a member that hung until another route answered, whose request was cancelled. It gives that one its share of the time again.
- **A change goes by the route that answered last and no other.** A request that failed without an answer may still have been carried out, so a change is never sent twice. The client marks the error of a change that went out and lost its answer, so a step can tell it from one that never left, as a power-off's does, section 6.3.
- **A virtual node's server certificate isn't verified.** It doesn't exist before the first boot and changes when the node joins a cluster, and the test LAN is a bridge on the host.
- **A real cluster's certificate is pinned** to the one the Incus client stored for the remote, as the client itself does it, so a member reached at its own address verifies without a hostname. A remote with no stored certificate is verified by the system's roots.
- **A virtual node gets `listen_address: ":8445"` at install** and nothing else. A failed Incus is then reachable at a known port, and the listener still starts only when incus-osd starts it, as on a real node with defaults.
- **A virtual node's listener trusts Virga** because the environment's client certificate is in every node's Incus seed, section 5.4.
- **A real node's listener is found in an earlier model:** the run's last whole observation, or for a resume's first observation the recorded model. An observation that leaves the node unread keeps the listener's address the earlier model had, so the route outlasts it when no other node reports the same port. The update's waits on a real cluster are where that matters. A module that reads the node after this one in the same observation takes the port this one just found.
- **The other nodes' ports are tried next.** A run's first observation has no earlier model, so it would have no fallback route to a node whose Incus is already down, the very node a removal must not take for lost. Once every node is read, each real node that no route answered and whose port was unknown is tried at its host on each port the nodes read report for their listeners, by that route alone, in port order. What a node that isn't a member of a formed cluster reports isn't tried on another, section 7.2. The first that answers reads the node, by the route `fallback`. A listener on a random port has no `listen_address` and reports no port, so on a cluster where no node reports one, a node whose Incus died and whose address no earlier model has can't be tried this way, and `virga cluster remove` notes it, section 6.3.
- **A real cluster's fallback listener is read and never changed.** `virga status` reports two things per member: whether the listener has a fixed port, and whether it trusts the certificate Virga is using. Without both, that member can't be diagnosed through the API once its Incus fails.

#### The nodes' storage

Bootstrap and join give each node its storage through this module's gates and steps, sections 6.3 and 6.4. On a node, a pool of the cluster module's settings is an IncusOS pool on the drives the pool names, with a volume `incus` in it for Incus. linstor's is the pool that its section's `os_pool` names, `linstor` by default, on the drives of the section, with a volume `linstor` for LINSTOR. A drive is found by its id under `/dev/disk/by-id/`: on real hardware the id the topology gives it, on a virtual node its device's, section 5.2.

The gates are the drive rule of section 6.3, one per drive of each pool, and its note for a drive that looks free on a node where the module kept a pool on it. The steps, pool by pool:

| Step | `Do` | `Done` |
|---|---|---|
| `wipe <node>:<drive>`, only for a drive `--wipe` names that the model shows free | reads `GET /1.0/system/storage`. A drive that is in the pool being created already is left as it is, with a line saying so. For any other it sends `POST /1.0/system/storage/:wipe-drive`, and the node's answer is the step's. The request gets 5 minutes, since IncusOS wipes while it runs and stops when it ends. | none |
| `create pool <pool> on <node>` | reads `GET /1.0/system/storage` and sends its `config` back by `PUT` with `pools` set to this pool alone: its name, its type and its drives' ids. Every other field goes back as the node gave it, one Virga doesn't know included. Then it prints the reminder to save the pool's key, section 6.3, and keeps the pool's drives. | the node has the pool |
| `create volume <pool>/<volume> on <node>` | `POST /1.0/system/storage/:create-volume`, the volume `incus` for the use `incus`, or `linstor` for the use `linstor` | the pool has the volume |

- **The wipe reads the node first.** A resume plans from the recorded model, where the drive was still free, and may add `--wipe` for a drive that an earlier run already put in its pool. IncusOS refuses to wipe a drive in a pool, so without the read that operation could only be abandoned.
- **What the module keeps** is the pools Virga created, by node, drive and pool. A pool step writes its node's drives into what the run's newest observation shows kept, in place of what was kept for them before, so the pools a bootstrap creates on every node add up.
- **A pool the node refuses to create** fails its step at once with the node's answer, and says a drive may hold a pool from before a reinstall, with the drive rule's two ways out: import it with its key, or resume with `--wipe` for each of the pool's drives. No error text of IncusOS is parsed to tell an old pool from another cause.
- **An error status the node answered is marked final,** section 5.6, so the module's steps fail at once on it. A request that got no answer is left to `Done`.

#### `virga incusos media <node>`

Builds the install image for a real node. It is a local command, section 6.1: it reaches no cluster and has no plan. Whoever boots the stick installs IncusOS on the disk the node's `install` seed picks.

| | |
|---|---|
| Input | the node's entry in the topology with its `hardware` seeds, section 8.1 |
| `--release` | the release to install, the newest on `stable` without it |
| `--architecture` | `x86_64` or `aarch64`, this machine's without it |
| `--output` | the image's path, `<node>-<release>.img` in the working directory without it |
| `--remote` | the Incus remote of the cluster the node is for, for the node to trust the certificate the client presents to it |
| Output | one raw image file for a USB stick, the release's raw image with the node's seeds in its seed partition, section 5.4. Then a line, `wrote <path>: IncusOS <release> for <node>. Write the whole file to a USB stick`. |
| Certificate | The certificate the Incus client presents goes into the Incus seed's preseed as a trusted client. Bootstrap and join reach the node with it, and the node's fallback listener trusts it from the first boot. It is `client.crt`. With `--remote` it is the remote's own, `clientcerts/<remote>.crt`, when the client has that one and its key, else `client.crt`. No key goes into an image. |

The seeds are the node's `hardware`, completed:

| Seed | What the image gets |
|---|---|
| `install` | `hardware.install` as it is |
| `network` | `hardware.network`, or an empty one, which IncusOS configures by itself. Where they aren't set, its hostname is the node's name and its domain and timezone the topology's. |
| `incus` | no defaults, and the client certificate trusted as `virga` |
| `applications` | `incus`, then those of `hardware.applications`, then what the modules add, section 5.4, each once |
| `update`, `provider`, `services` | `hardware`'s, and no such seed without one, which leaves IncusOS its defaults. The pin of section 5.3 is for virtual clusters only. |

- **It refuses, with exit code 2,** a node the topology lacks, a node with no `hardware.install`, since an image without an install seed runs from the stick and installs nothing, a `hardware.update` that IncusOS wouldn't take, an Incus client without a `client.crt` and its `client.key`, naming `incus remote generate-certificate`, a `--remote` the client doesn't have, and an output that exists.
- **An image has one primary application, Incus,** since IncusOS refuses a second. Applications that name `incus-lts-7.0`, `migration-manager` or `operations-center` are refused before the release is looked up, with exit code 2: `node node-1: hardware.applications has operations-center, which can't be installed beside Incus. IncusOS takes one primary application, and that is Incus`.
- **The release's index has to be signed by upstream,** section 5.3. It is verified on every run, a stored index too, before the raw image is fetched. One that isn't fails the command with exit code 1.
- **Only you can read the image,** mode 0600, since the seeds may hold a key or a password. A failure or an interrupt leaves no image.
- **The raw image stays in the release store,** section 5.3, so a second node's image needs no download.

#### What IncusOS does on an update

Checked against `incus-osd` at `f64ffc4` and its documentation.

- `POST /1.0/system/update/:check` returns at once and the check runs behind it. It updates Secure Boot keys, then every application, then the OS.
- An application update is applied at once. Incus restarts. `incus-linstor` has no reload of its own, so its new satellite is on disk and starts at the next boot.
- The OS update is downloaded and staged. It takes effect at the next boot, and `os_version_next` names it.
- A pinned application, `pin_current_versions`, is skipped by the check.
- `POST /1.0/applications/<name>/:check-update` checks one application.
- A check's last status is `OS update check completed` when it staged nothing and `<os> has been updated to version <version>` when it staged a release, `internal/update/update.go`. Any other status it ends on is a failure, most of them starting with `Failed to`.
- Some statuses are those of a check that goes on: `Checking for Secure Boot updates`, `Secure Boot update check completed`, `Checking for application updates`, `Application update check completed` and `Checking for OS updates`. So are the failures of an application, which the check goes past to the OS: `Failed to check for update for application '<name>'`, `Failed to reload application`, `Failed to load application` and `Failed to start application`. `Skipping update check outside of maintenance window(s)` is written over a running check's status by the scheduler, and `last_check` stays as it is.
- From `cf98c0cf` on, incus-osd reports whether a check runs, `in_progress`, and the last status of the OS and of each application apart, `os_status` and `application_status`. Daily releases from 202612202004 on have them, and no stable release yet.
- From `9b828801` on, an application tied to the running release that isn't offered for it, `gpu-support` for one, ends the check before the OS, `ErrRebootRequired`. Its status is that of a check that goes on, `Failed to check for update for application 'gpu-support'`, and `in_progress` tells the two apart.
- IncusOS never installs an OS release older than the running one. It does stage one that is older than a release it staged before.
- With `auto_reboot` set, incus-osd reboots the node as soon as a check has staged an OS update, with no evacuation.
- While members run different Incus versions, Incus reports the ones behind as `Blocked` with "Needs updating to newer version".
- On the update from 202612151427, Incus 7.7, to 202612192303, Incus 7.8, the members behind were `Blocked` for 1 to 28 seconds once the first member's Incus ran 7.8. Then every member began a check within the same 0.3 seconds, the first one again too, and the members behind staged the target on their own, before the update reached them. What started those checks wasn't verified.

#### `virga incusos update`

Brings every member to the release its provider offers, in two phases, the way Operations Center rolls a cluster.

The target comes from the model, in this order:

1. **The release every member read has staged,** when at least one of them doesn't run it yet. A second `virga incusos update` rolls what the first staged this way.
2. **Else what the members' provider offers on their channel,** the part's offer for their `server_url` and channel, read when the run starts.
3. **Else the target is unknown:** with a provider other than `images`, with members that name no channel, since IncusOS then takes a release of any, and with an index that couldn't be read or verified. The update is then refused, with the hint that `--stage-only` stages what the provider offers and a second run rolls it. `--stage-only` checks every member and waits for each check to finish.

Two offers refuse the update, with `--stage-only` too: none, when no release carries the channel, and a release older than what a member runs, since IncusOS installs no older one. Where every member runs and has staged the target already, and no hook needs one rebooted, a note says so, `every member runs <release>, the newest on <channel>, nothing to update`, the plan has no step and the operation ends done. Where a hook can't tell whether one has to reboot, a gate below refuses the update unless it knows within 10 seconds that none has to, since exit code 0 would say that the cluster is updated. The note then ends at the channel, since an update that a command or a person carries out prints it with no gate judged.

An `images` provider with no `server_url` follows upstream's server, `https://images.linuxcontainers.org/os`, incus-osd's default, and the texts name that server. A virtual cluster is pinned, section 5.3, so its update is refused until a test offers it a release. The refusal names `c.Offer` and the help of `virga incusos update`, which has such a test to copy.

| Gate | Refuses when |
|---|---|
| `every member is online, answers on its IncusOS API and is ready` | a member is down, still starting or not ready. It passes an `Evacuated` member, which the gate below judges, and a `Blocked` one once a stage began: an earlier run began a member's check, `Plan.Began`, or a member has staged a release it doesn't run. An update abandoned mid-stage can then be started again. It passes an `Evacuating` member once an earlier run began its evacuation, and a `Restoring` one once an earlier run began its reboot. It doesn't ask a member whose `reboot <member>` an earlier run began to be read or ready, since a resume may find it down. Without the member list it passes a roll that is rebooting a member, below. When it fails with a member that this update left `Evacuated`, or may have, it gives the ways on of the reboot's step 4. |
| `the members agree on provider and channel` | two members differ in provider, server or channel, and would update to different releases |
| `no member is evacuated` | a member is `Evacuated`, as a reboot that didn't finish leaves it, and names `virga incusos reboot <member>`, which finishes that reboot. It passes a member whose evacuation an earlier run of this update began, and without the member list a roll that is rebooting a member. |
| `the provider offers a release` | the target is unknown, unless `--stage-only`, or the offer is one of the two that refuse. It judges the offer the plan was built from, so a resume keeps the first run's. |
| `whether each member has to reboot is known`, within 10 seconds | a hook couldn't tell it, when the update was planned, of a member that runs the target and that no hook was known to need rebooted, and on the live model still can't. linstor can't while the controller's lists weren't read or while the member's satellite is away, section 6.4. The refusal has each reason once, then `Run the update again`. Or such a member has to reboot by now, which refuses at once, since this plan lacks that reboot: `node-2 has to reboot, which this update was planned without: <why>. Run the update again`. It holds once each of these members is known to need none, as the plan has it. The other members aren't asked about again. The gate is in the plan only when a hook couldn't tell, and with `--stage-only`, which reboots no one, only when there is nothing else to do. It refuses at once where the plan has no order among its members either, which it can't get any more. A resume doesn't have it, since the first run got past it. |
| `the order among members holds` | the hooks' constraints contradict each other, section 5.6, or a hook can't tell its own. linstor can't while the controller's lists weren't read, and the gate then waits on `LINSTOR is in sync`, section 6.4, or on the gate above when that has the same reason. An update whose offer is refused has neither, so there this one is refused with the reason, then `Run the update again`. It judges the order the plan was made with, so a resume keeps the first run's. |
| `no node runs incus-linstor` | a node has the application `incus-linstor`. One that isn't a member of a formed real cluster doesn't count, section 7.2. The gate is there only when the linstor module isn't among the modules, as in a `virga` that runs outside a repository. Nothing would wait for `Synced` between two members' reboots then, and the refusal names the linstor module as what is missing. With the module its own gates judge LINSTOR, section 6.4. |
| `no member reboots by itself after an update` | a member has `auto_reboot` set, with or without `--stage-only`. IncusOS would reboot it as soon as its check staged the update, unevacuated, and Virga never changes a node's update settings. The refusal names the members. |

**What the plan says first,** its summary: `IncusOS goes from <release> to <target> on <members>`, a line for each release the members run, `<member> runs <target> already and has to reboot: <why>` for one that only a hook needs rebooted, then `reboots one member at a time: <members>` in the order of the roll. With `--stage-only` it is `stages IncusOS <target> on <members> and reboots no member`, or that every member has staged it already. The hooks add theirs, what LINSTOR does, section 6.4, and what each evacuation stops and moves, section 6.3. The plan's sections are `stage <target>`, `before the first reboot`, one for each member it reboots by the member's name, and `after the last reboot`.

**Before the stage** the hooks' entries that come once, with `--stage-only` too and when every member has staged the target already. An update with nothing to do has none.

**Stage**, one member at a time by name, for each member that hasn't staged the target, every member when the target is unknown:

1. The hooks' entries before the member's check.
2. `check <member>`: `POST /1.0/system/update/:check` on its IncusOS API, which updates its applications at once and stages the OS. It is done once the member has staged the target, or while a check that began after the plan's model was read runs. With the target unknown such a check that finished is done too. A check that ended without staging the target isn't, so a resume checks again. One that finished with a release later than the target is done, and the wait after it reports that.
3. A wait `<member> staged <target>`, 30 minutes for the check and its downloads. It fails at once when a check since the plan's model ended without staging the target: `<member> finished its check and staged <release>, not <target>`, or `<member>'s check ended on: <status>`. After a release later than the target it says how to start over, below, since a resume keeps its target, and `No member was rebooted` before that unless an earlier run began a member's reboot. With the target unknown the wait is `<member> finished its check`, and fails at once on a check that ended any other way.

A check has ended when `last_check` has moved and `in_progress` is false. On a node that doesn't report `in_progress`, it has ended when its status is none of those of a check that goes on, above.

After the last member, a note that Incus restarts on each member as its check updates it, and a wait `every member is online`, 15 minutes, which passes an `Evacuated` or `Evacuating` member whose evacuation an earlier run began. The members behind are `Blocked` for as long as the cluster runs two Incus versions, so the waits after each member's check read that node's IncusOS API, by the second route above while its Incus waits for the others, and not the cluster's member list. Members behind may stage on their own, as they did from 7.7 to 7.8, and their `check` steps are then done already.

`--stage-only` stops here. Its postconditions: every member staged the target, or with the target unknown the members staged one release, and every member is `Online`.

**Roll**, of each member that doesn't run the target and of each that a hook needs rebooted all the same, `incusos.RebootRequirer`. linstor's does so for a member whose satellite is behind, section 6.4. The plan's model alone settles which members these are, so a resume rolls the same ones. A member that is known to be behind is rolled, whatever else isn't known of it. The gate above asks the hook again of those it can't tell of there, and a postcondition below of every member. Each time it is given the target the plan was made for, since a run's models have no offer and the members can stage a newer release meanwhile. First come the hooks' entries once before the first reboot, then the reboot below for each of these members, in the order among members and with the same entries for either kind. The gates the hooks add for each member's reboot are checked up front with the others.

After each member's restore, and the hooks' entries that follow it, a wait `<member> runs <target>`, 15 minutes, fails at once when the member booted another release: `<member> booted <release>, not <target>. IncusOS may have staged a newer release mid-roll, or the older image was picked at the boot menu`. The roll stops there with the member `Online` and what ran on it back. A resume doesn't evacuate or reboot that member again, so it stops at the same wait, or before it at the member's check.

**An update that missed its target says how to start over,** at that wait and at the one after a check: `Run virga operation abandon and the update again, which brings every member to the newest release`. What the gates of the next update need first is named in between, `Run virga operation abandon, then <command>, then the update again`:

- `incus cluster restore <remote>:<member>` for a member that is still `Evacuated` and has booted again, and `virga incusos reboot <member> once every other member is Online` for one that hasn't. A resume can meet one, when a member rolled earlier has staged a later release by itself, and the others can be `Blocked` then, which a gate of that reboot refuses.
- `virga incusos update --stage-only` with a provider that never says what it offers, unless every member has staged one release that one of them doesn't run.

After the last member a wait `every member reaches the others`, section 5.8, so what comes after the update can go from member to member. An update that reboots no member has none.

Postconditions, of every update but one with `--stage-only`:

- `every member runs <target>`.
- `every member is online`, each `Online`.
- `what ran on <member> runs again`, for each member it reboots.
- `no member is left to reboot`: asked again on the live model, the hooks know of each member that an update to the target has no reason to reboot it. So an update ends as done only when the next one would find no member to reboot, also one that a command or a person carries out, for which no gate is judged, section 5.6. It fails with `node-2 has to reboot: <why>. The next update does that`, or with why a hook can't tell. Where no update can reboot the member yet, the hook says what has to come first, `incusos.WaitsFor`, and the text ends with it, `The next update does that once <condition>`, as the gate's does after `Run the update again`. A member can be on its way down when it is asked, so it has the 5 minutes that every postcondition has. It is left out where no module can need a reboot.

Hooks: `incusos.Updater`, once before anything is staged, before a member's check and once before the first reboot. `incusos.Orderer`, the order among members. `incusos.RebootRequirer`, whether a member needs a reboot although it runs the target, and why, or why that isn't known, to which the update adds how to go on. `incusos.Rebooter`, the reboot's, before a member's reboot, after it and after the member's restore. `incusos.Evacuator`, the reboot's too, how a member evacuates. `incusos.RollEvacuator`, how a member is going to evacuate once the roll gets to it, for the plan's notes and summary alone.

#### `virga incusos reboot <member>`

Reboots one member and brings back what ran on it. The update's roll is this plan's entries once per member.

| Gate | Refuses when |
|---|---|
| `<member> is a member and answers` | it isn't a member, or its IncusOS API wasn't read: there is nothing to reboot through the API. It passes once an earlier run began the member's reboot, since a resume may find it down. |
| `<member> is online or evacuated` | the member is in any other status. It passes an `Evacuating` member once an earlier run began the evacuation, and any status once one began the reboot. |
| `every member but <member> is online` | another member isn't `Online`, or its IncusOS API wasn't read or doesn't report it ready: the cluster would lose a second member. Incus can list a member `Online` that is gone or still booting, section 15.2. Without the member list it passes once an earlier run began the member's reboot, below. When it fails with the member `Evacuated`, or on a resume that can't tell, it gives the ways on of step 4. |
| `no node runs incus-linstor` | as the update's, and only without the linstor module too |

1. The hooks' entries before the reboot.
2. A wait `every member but <member> is online`, 15 minutes, for what the gate of the same name asks. It holds once the member has booted again, since nothing left of its reboot takes it down. Where the member can be `Evacuated` from before this wait, as on a resume that began its evacuation, a wait that runs out says the way on of step 4, but only when its last report has the member `Evacuated` or is that the member list wasn't read. A list that has it in another status leaves nothing to go on from, and a wait that no observation finished says none either, since the resume's gate says it then.
3. `evacuate <member>` through Incus, `POST /1.0/cluster/members/<member>/state` with action `evacuate`. Each instance's `cluster.evacuate` decides whether it moves or stops, and with `auto` its devices do, section 6.3. A module that implements `incusos.Evacuator` can have every instance stop where it is instead, for one when an app couldn't start on another member. The first that asks for it decides, the request then has mode `stop`, which Incus puts before each `cluster.evacuate`, and the run says `every instance on <member> stops where it is: <why>`. The modules are asked right before the request, on the run's newest model, since the answer can change while a roll goes on. The plan's notes go by the answer for the plan's model. In a roll that model no longer holds once the first member has rebooted, so there a module that implements `incusos.RollEvacuator` is asked in its place. It is given the members that reboot after this one and says what `EvacuationMode` is going to answer at this one's turn. A runbook's line for the step has the mode and the reason by the plan's model. Done once the member is `Evacuated` or has booted again.
4. A wait `every member but <member> is still up`, 15 minutes, which asks the same again, since another member can go down while the evacuation runs. It doesn't hold while the member list can't be read, so a cluster that lost its quorum while the evacuation ran gets no reboot. The step after it observes once more and needs the list too. One that is lost right after the wait held fails the step with no reboot sent, and a resume says how to go on. A run that stops at the wait leaves the member `Evacuated`, a roll's too, and says how to go on: `<member> is still Evacuated. Once the other members are back, go on with virga operation resume. When one of them is lost for good, run virga operation abandon, then incus cluster restore <remote>:<member>, then virga cluster remove <lost member>`. Only that order works. Virga refuses the removal while an operation is unfinished, and while the member is `Evacuated`, since the gate `the database keeps a majority without <lost member>` counts the voters that are `Online`. The remote is the cluster's, since the client's default one can be another. A resume names the abandon whether or not its operation evacuated the member itself, and a new reboot of a member left `Evacuated` says the same without it. Where the member list wasn't read the text has `may still be Evacuated`, since only the list tells.
5. `reboot <member>` through its own IncusOS API, `POST /1.0/system/:reboot`. Done once the member has booted again: the boot's id is another than in the plan's model. Where one of the two has no id, the earliest the live read says the member may have booted has to be after the latest the plan's model says it may have. A virtual member boots again about 10 seconds after the request, so that comparison allows for the reads' own uncertainty and adds no margin. A clock that steps can mislead the times and not the id.
6. A wait `<member> is ready and back in the cluster`, 15 minutes: the node answers, it is ready, and the member is `Online` or `Evacuated`. That is all it proves. Incus 7.8 lists a member that has just rebooted as `Evacuated` before its heartbeat reaches the cluster, `ToAPI` in `internal/server/db/node.go` at 7.8.0, and refuses a change of its state with 503, `Cluster member "<member>" is offline`, until it does, for about 15 seconds on a virtual cluster. The member that is asked may then still lack its event connection to the one that rebooted, and answers 500, `Target cluster member is unavailable`, `EventListenerWait` in `internal/server/cluster/events.go` at 7.8.0. Evacuate and restore therefore ask again every 5 seconds while Incus gives either answer, for up to 15 minutes, and the wait of step 7 keeps a hook's step after the reboot from meeting either. Incus's other answer for that connection, a 500 `Missing event connection with target cluster member`, is final to evacuate and restore. When the wait runs out the member is still `Evacuated`, unless someone restored it by hand meanwhile, and it says how to go on: `See to what the report names and resume the operation, which restores <member>. Once its Incus answers, incus cluster restore <remote>:<member> brings back what can't wait`. Incus refuses the restore of a member it can't reach. It restores one that is `Online` too, as after a readmission, and starts what ran there and is still down. On a resume whose earlier run began the restore the text leaves out `, which restores <member>`, since a restore that ended with the member `Online` is passed over whether or not all that ran there came back. The text can't tell a restore by hand, and still speaks of the resume that restores the member then. Once an earlier run finished the restore, `Plan.Finished`, it says nothing. A restore whose answer was lost counts as finished too once its `Done` holds, whether or not all that ran on the member came back.
7. A wait `<member> and the others reach each other`, 15 minutes: the member passes a request to every other member that is `Online`, and each of those to it, asked as section 5.8 says, so a hook's step after the reboot can go through the cluster. The member itself is asked whatever its status, `Evacuated` in the ordinary case. Another member that is `Offline`, `Evacuated` or `Blocked` isn't waited for, so on a resume of a roll the wait of a member done earlier holds while a later one is down. When it runs out it says how to go on as the wait before it, with another condition: `Through a member that reaches it, incus cluster restore <remote>:<member> brings back what can't wait`. The member that is asked passes the restore's request on as it does this wait's, so one that doesn't reach the other can't restore it either.
8. The hooks' entries after the reboot. A module with an instance on the member that has to run before the others there adds `incusos.ReadmitStep` first, `readmit <member>`: the action `restore` with mode `skip`, which makes the member `Online` and starts nothing itself. Incus starts no instance on a member that is `Evacuated`, and Virga can't put a step between two starts of an ordinary restore. On a member that is `Online` Incus starts what ran there by itself once it finds a storage pool it missed at its own start, section 15.2, which can be before the restore below. Done as that restore is.
9. `restore <member>` through Incus, action `restore`, which brings back what the evacuation moved or stopped. Done once the member is `Online` and has booted again. A member that was readmitted is that before its restore, so there the step has no `Done` and the record decides whether it ran, section 5.6, also on a resume whose hooks leave the readmission out.
10. The hooks' entries after the restore, for what the restore leaves stopped and for a wait that mustn't keep down what ran on the member.
11. A wait `every member reaches the others`, section 5.8. The update has it once, after its last member. When it runs out the work is done, and the error says so: `<member> has rebooted and is restored. Only this wait is left`, and an update's `every member runs <release>. Only this wait is left`.

An evacuation and a restore take as long as Incus takes. Virga waits for Incus's own operation and says every 15 minutes that it still runs, `the evacuation of <member> still runs`. A wait that breaks off goes on as long as Incus still answers for the operation. The 15 minutes of evacuate, reboot and restore bound what comes after `Do`, the time until `Done` holds, but for the restore of a readmitted member, which has no `Done`.

A resume that finds the member `Evacuating` asks for nothing and waits for the evacuation under way, `<member> is evacuating already, waiting for it`, for as long as reads of the member's status answer. It gives up once none has answered for 15 minutes, and fails when the evacuation ends with the member anything but `Evacuated`. Section 12 has a member that dies meanwhile. One it finds `Restoring` has the 15 minutes of step 6. An Incus that restarts in the middle of either takes the change back, `Evacuating` to `Online` and `Restoring` to `Evacuated`, `evacuateReconcileState` in `cmd/incusd/api_cluster_evacuation.go` at 7.8.0.

A member's entries are tied to this reboot by its boot: once it has booted again since the plan's model, both waits before the reboot hold and the evacuation is done, and only then does the restore count. A resume therefore goes on from where the member is.

A resume can also meet a cluster that gives no list of its members, since the member that reboots can be the remote's only address, or one of the voters a majority needs. Once an earlier run began a member's reboot, and evacuated no other since, the gates that go through the members pass without the list. Nothing left takes a member down before a wait has read it, since the first one, `every member but <member> is online`, goes on until the list is there. At any other point the gates refuse, a resume that would stage or evacuate included.

A member left `Evacuated` by a reboot that was abandoned is finished by `virga incusos reboot <member>`, its evacuation shown done already. The member that LINSTOR's controller runs on is the exception. Its controller is stopped with it, so the lists that linstor's gates judge can't be read, and they refuse and name `incus cluster restore <remote>:<member>`, section 6.4.

A reboot or a roll that is abandoned between a member's readmission, step 8, and its restore leaves the member `Online` without what ran on it. What moved runs on another member, as the apps of the controller's member mostly do, and what stopped on it is still stopped, unless Incus started it as step 8 says. `incus cluster restore <remote>:<member>` brings both back.

Restore comes after the hooks of step 8 on purpose. A start fails while its storage isn't ready, and LINSTOR's hook waits for the satellite and for sync first.

Postconditions: the member is `Online`, and every instance that ran on it before runs again, on it or elsewhere.

The cluster module takes part in the reboot, section 6.3: `incusos` can't read the instance list, since `cluster` imports it.

The update's roll prefers the members that don't vote first, then the voters, the database leader last, each group by name, and the modules that implement `incusos.Orderer` constrain it, section 5.6.

### 6.3 cluster

The cluster module owns the cluster as Incus sees it: forming it, joining and removing members, the client's remote, and powering it off and on.

#### Its part of the model

| What | From |
|---|---|
| every instance: project, name, type, the member it's on, its status, when Incus last started it, `cluster.evacuate`, `boot.stop.priority`, `boot.autostart`, `boot.autostart.priority`, `boot.host_shutdown_timeout` | `GET /1.0/instances` across projects, `last_used_at` for the start |
| each instance's pools: those of its disk devices, and those its own volumes are on | its expanded devices, and the pools' volume lists below |
| each instance's devices that keep it on its member when it evacuates by `auto`, `fixed_by`, section "Its part in the reboot" below | its expanded devices, the pools' drivers, the managed networks and the custom volumes of the pools that aren't remote |
| every storage pool's status on every member | `GET /1.0/storage-pools/<pool>?target=<member>` |
| each pool's driver, and whether that driver is remote | `GET /1.0/storage-pools?recursion=1`, and `GET /1.0`'s `storage_supported_drivers`. The driver `linstor` is remote whatever that list says, since a server leaves it out from the bootstrap until its Incus restarts. |
| the managed networks of the project `default` | `GET /1.0/networks?recursion=1` |
| the custom volumes of each pool that isn't remote, each with its project and the member it's on | `GET /1.0/storage-pools/<pool>/volumes?recursion=1&all-projects=true`, for every pool |
| which project an instance's custom volumes are in, the default project's when its own has `features.storage.volumes` off | `GET /1.0/projects`, when a local pool has a custom volume |
| whether anything answers at each node's address, or the name in it that didn't resolve | a connection to its port 8443 |
| whether each node is clustered | its own `GET /1.0` |
| the trust store: each certificate's name, type and fingerprint, never the certificate itself | `GET /1.0/certificates` |

The instances, the pools, their volumes and the trust store are read once the cluster is formed. Incus lists an instance on a member it can't reach with its name, project, type, location and status `Error` alone, without its config or its devices. It answers a pool's volume list from its database without reaching the members, so a dead member's volumes are listed too, and an instance whose devices are missing still gets its pools from its own volumes. The pools and the networks are read first, within 30 seconds of their own, and then the lists, so neither spends the other's time. Networks that can't be read are marked with the reason, `networks_unread`. When the pools can't be listed or their drivers read, the pools, the volumes and the networks are unread, `pools_unread` and `networks_unread` with the same reason, and the instances are read all the same. One pool's status that can't be read on one member is marked there alone, that entry's `unread`. A volume list or a project list that fails leaves the volumes unread and the rest of the part read. A pool the model has no driver for counts as local. The module reads the incusos module's part too, for each node's readiness, release and drives. The part also holds what the module kept, the list of apps the last power-off stopped and the infrastructure it left running, below.

An instance runs while its status is `Running` or `Ready`, which Incus gives in place of `Running` once the guest has said that it is ready, section 15.2. What starts instances, or waits until they run again, goes by that. One that is `Frozen` is paused and doesn't run.

#### Its section of the topology

The cluster module's section of a topology lists the pools every member has, section 8.1. A pool is an Incus pool of the driver `zfs` on an IncusOS pool of the drives it names, which every node of the topology has. One drive makes a `zfs-raid0` pool, and more need a `layout`, one of the IncusOS pool types `zfs-raid1`, `zfs-raid10`, `zfs-raidz1`, `zfs-raidz2` and `zfs-raidz3`. On each member the Incus pool's source is the volume `<pool>/incus` its storage step made, section 6.2. A topology without the section has no pools.

The gate `topology` of bootstrap and join refuses a section Virga can't create on every node, and says why: a pool listed twice or without a name, a driver other than `zfs`, a pool with no drives, a drive a node lacks, more than one drive and no layout, an unknown layout, and a drive in two pools, named with both.

At contract depth, with phase 13b, section 14: a list `networks` beside `pools` names each `physical` network of the cluster and the interface that is its `parent` on every member. A join answers Incus with it, and a gate refuses the join while the cluster has a `physical` network that the list lacks.

The section has no place for a pool that some nodes have on other storage than the rest, nor for Incus's pool `local`. Phase 12a changes that, section 14.

#### `virga cluster bootstrap`

Turns installed nodes into the cluster the topology describes. It builds the `clustered` layer.

Storage comes before the joins. Incus asks a joining member for its own value of every member-specific key of the pools that exist, so a pool has to be there for a join to answer for it. That leaves one path by which a member gets its storage, the join, used at bootstrap and for every node after.

| Gate | Refuses when |
|---|---|
| `topology` | the cluster has no topology, its section above is refused, `--founder` names a node it lacks, or a `--wipe` value isn't `<node>:<drive>` of one of its nodes and a drive one of the node's pools is on, below |
| `<founder> founds the cluster` | a cluster is formed already and the founder isn't a member, so it would form a second one. The refusal names the members, one of which `--founder` can name. |
| `node <node> can cluster`, for every node | it isn't ready, its Incus doesn't answer, or one of the two refusals of join's gate below |
| `one release` | two nodes run different releases, so the members would start on different Incus versions |
| the drive rule below, for every drive of every pool | a drive boots a node or belongs to another pool |

1. The founder's storage, as in the join below.
2. Set the founder's `cluster.https_address` and enable clustering under its topology name.
3. Create each Incus pool on the founder: defined there with its source, unless the cluster has it pending already, then created. A pool that a failed create left `Errored` is created again without config, since Incus has it from that create and refuses it a second time.
4. The hooks' entries once the cluster is formed, `Bootstrapper.ClusterFormed`. Its arguments name the founder whether `--founder` did or not. linstor's controller, satellite and Incus pool on the founder come here, section 6.4.
5. The join below, for every other node in topology order, reached at the founder's address, with the hooks' entries of a join. `cluster.Bootstraps(p)` tells such a hook that the plan is a bootstrap's. After the last one a wait `every member reaches the others`, section 5.8, once, which a topology of one node has none of.
6. On a real cluster, `add the client's remote`: read the cluster's certificate from the founder and add the remote to the Incus client's configuration, at every node's address in topology order, with that certificate stored as the remote's. The configuration is saved as a removal's repoint saves it, below. Then what the modules kept moves to the cluster's fingerprint, section 5.6.

On a real cluster `--cluster <name>` names the remote that step 6 adds, since none exists yet. It is the one operation whose `--cluster` may be a remote the Incus client lacks. The nodes are reached at the topology's addresses with the certificate the Incus client presents to `<name>`: `client.crt`, which `virga incusos media` put into every node's seed, unless the client has a `clientcerts/<name>.crt` with its key. Their servers aren't verified for the whole bootstrap, sections 7.2 and 12. A real cluster gets its topology from an adapter whose nodes have addresses, section 8.1, and without one the bootstrap is refused.

- **A remote of that name at the same addresses** keeps what you set on it and gets the certificate when it has none stored. When another one is stored, the step fails and leaves it as it is, since the one it read came over a connection that isn't verified. The error has both fingerprints and names `incus remote remove <name>`, for a stored one of a cluster that is gone. A remote at other addresses fails the step too, which names the same command.
- **A run that came through the cluster's remote,** a second bootstrap of a formed cluster, says that the client has it and adds nothing.
- **A remote whose server isn't clustered** is refused before the plan, when the topology's nodes have addresses, and the refusal names `incus remote remove <name>` and says that the nodes' certificates aren't checked until the bootstrap is over. The nodes are reached at the topology's addresses then, and never through a remote.
- **The step has no `Done`,** so the record decides whether it ran.

The founder is the topology's first node unless `--founder <node>` names another. A configuration that only works with one particular founder is a bug this argument exists to find. Once a cluster is formed, the founder has to be one of its members, so a resume or a second run that names a founder outside it is refused rather than forming a second cluster.

**`--wipe` names a drive of any module's pool,** in a join as in a bootstrap. The gate `topology` takes a drive that one of the cluster module's pools is on, or a pool of a module that implements `cluster.DriveOwner`, on the node the value names:

```go
// package cluster
type DriveOwner interface {
	OwnDrives(c *model.Cluster, node string) ([]string, error)
}
```

- **linstor answers with its section's drives,** and with none for a diskless node.
- **A drive no pool is on** is refused: `--wipe node-3:spare names drive spare, which no pool of topology cluster-linstor has on node-3`.
- **A module that can't tell** has the gate refuse with the module's words, as linstor does while its section is one it refuses, section 6.4.
- **The module whose pool the drive is on wipes it,** once, as a step before that pool is created. The cluster module refuses a drive that two of its own pools are on, and linstor a drive that one of the cluster module's pools is on. Between two other modules nothing compares the drives. Where both plan their pools with `incusos.StorageGates`, the gate `drive <node>:<drive>` is in the plan twice, and such a plan is refused before anything runs.

Postconditions: every node of the topology is a member and `Online`, and every pool is `Created` on every member.

#### `virga cluster join <node>`

Joins one installed node, a new one or one rebuilt after a loss.

| Gate | Refuses when |
|---|---|
| `topology` | as bootstrap's, and a `--wipe` value names another node's drive, since a join changes its own node alone |
| `the cluster is formed` | there is no cluster to join |
| `node <node> can join` | it isn't ready, its Incus doesn't answer, or one of the two refusals below |
| `release of <node>` | its release wasn't read, or a member runs another, so it would join on another Incus version and the cluster would block. Or, while the node is still to join, the release of a member that is `Online` wasn't read: `node-2 is Online and its release wasn't read: <why>. Run this again once every member that is Online answers on its IncusOS API. One that is down is passed over once Incus has it Offline`. A member of any other status that wasn't read is passed over, so a cluster with a lost member can still take a node |
| the drive rule below, for each of its drives | a drive boots the node or belongs to another pool |

Whether the node can join is decided by what its own Incus says and whether the cluster has a member of its name:

| The node's Incus | A member of its name | The gate |
|---|---|---|
| isn't clustered | none | passes, the node is to join |
| is clustered | there | passes, the join is done, which a resume or a second run finds |
| isn't clustered | there | refuses: the old member wasn't removed first, and the refusal names `virga cluster remove <node>` |
| is clustered | none | refuses: the node already belongs to another cluster |

1. The clear step, `clear <node>'s certificate`: delete every server certificate under the node's name that an earlier, failed join left in the cluster's trust store. It is always planned, since a resume plans from a model observed before the join failed, and it is done once no such certificate is left or the node is a member.
2. The hooks' entries before the join, `Joiner.BeforeJoin`. linstor's storage, satellite and registration on the node come here, section 6.4.
3. The node's storage, section 6.2: for each pool of the topology, an IncusOS pool on the pool's drives and a volume in it for Incus.
4. Join, in one step: read the cluster's certificate from a member that is online and reach the node, then ask the cluster for a join token under the node's topology name and join with it, with the member's own config below. No token is asked for when either end can't be reached. The token is a secret, so it lives in this step alone and is never printed, logged or recorded, which it would have to be if a resume could start between the two.
5. A wait, `<node> is online with its pools`, until the member is `Online` and every pool is `Created` on it, within 5 minutes.
6. The hooks' entries after the join, `Joiner.AfterJoin`.
7. A wait `every member reaches the others`, section 5.8. It leaves out the members beside the node that the plan's model has as `Offline`, or as `Evacuated`, `Evacuating` or `Restoring` with nothing answering at their address. A note names each: `node-2 is Offline, so the join doesn't wait until it and the others reach each other`, or `node-2 is Evacuated and doesn't answer, so` and the same. Bootstrap has the wait once, after its last join.

**A join whose last wait times out says that its work is done.** A member that went down after the plan was made isn't left out, and the join fails on it. Between the wait's report and the two commands of an unfinished operation the error says `node-3 is a member already, and node-2 doesn't reach the others. Bring node-2 back and resume the operation, or abandon it, which loses nothing since the join's work is done`. With several members it says `node-1 and node-3 don't reach every other member. Bring them back and resume ...`, whether they are off or refuse each other. When the report names no member, as when no node answers, it says `Once every member reaches the others, resume the operation, or abandon it, ...`. Abandoning loses nothing because the wait is the plan's last entry, and the two postconditions after it are what the wait `<node> is online with its pools` held on before.

On a formed real cluster the plan notes the certificate that the node presents and that nothing has verified, section 7.2.

**The member's own config** is what Incus asks a joining member for, a value of each member-specific key of the pools and networks that exist. The step sends the node's source for each pool of the cluster module's section, then what each module that implements `cluster.MemberConfigurer` answers, in bootstrap's joins too:

```go
// package cluster
type MemberConfigurer interface {
	MemberConfig(c *model.Cluster, a JoinArgs) []api.ClusterMemberConfigKey
}
```

linstor answers for its Incus pool. No module of Virga answers for a network, and one kind of network needs it: on a cluster with a `physical` network Incus refuses the join with `Invalid value for network "uplink" option "parent": Required value`, unless a module of yours answers for its `parent`. Incus has created the pools on the node by then, so the node's own Incus keeps its local pool, and each later try fails with `Config key "source" is cluster member specific` until that pool is deleted on the node. Phase 13b has the join answer for it, section 14.

A failed join leaves the node's certificate in the cluster's trust store, which is what the clear step is for. On Incus 7.7 and 7.8 a join that failed on its pool's source left the node's server certificate trusted, and the resume's clear step deleted it before the node joined. The Incus source, read at 7.7.0 and at 7.8.0 alike, says why: `clusterPutJoin` trusts the node with `cluster.SetupTrust` before `clusterInitMember` creates its pools, and nothing takes the trust back when a later part fails. In the same source `SetupTrust` ignores the 409 of a certificate trusted already, so a retry with the node's own certificate would go through without the step. The step is for a node that comes back with a new certificate under its old name, a reinstalled one.

The member name is always the node's name in the topology, never what the node calls itself. A member that joins under its fully qualified name gets no LINSTOR pool.

A request that starts an Incus operation, forming the cluster or joining, waits for it by the operation's own `GET /1.0/operations/<id>/wait` request, within the step's deadline: a minute to form, two to join. The node's Incus can restart during a join, and a wait whose connection breaks then has lost its answer, so the step's `Done` decides, section 5.6. What couldn't be read counts as not done here too: while the cluster isn't formed or its lists weren't read, the clear step isn't done and no pool counts as `Created` on a member.

Postconditions: the node is a member and `Online`, and every pool is `Created` on it.

#### The drive rule

Bootstrap and join create pools on drives, and a drive may hold something already. IncusOS encrypts every pool with a key it generates, so a node reinstalled after a loss can't open the pool its drive still holds.

What IncusOS reports about a drive decides what Virga can know before it acts:

| IncusOS reports | What Virga does |
|---|---|
| no drive of that id, or nothing, since the node wasn't read | refuses in a gate |
| `boot` is true | refuses in a gate. IncusOS refuses to wipe a boot drive too. |
| `member_pool` names the pool being created | nothing, the step is done |
| `member_pool` names another pool | refuses in a gate. IncusOS refuses to wipe a drive in a pool the node has. |
| neither, the drive looks free | creates the pool on it |

A drive with a pool the node hasn't imported looks free: `member_pool` is empty. No check before the step can tell it from an empty drive, so Virga doesn't pretend to have one. It finds out one of two ways.

- **From what it kept.** The step that creates a pool keeps the node, the drive and the pool, section 5.5. When a drive that looks free is on that list, the plan carries a note saying so.
- **From the failure.** Creating the pool fails on the old label, and the step fails with it.

Either way the message offers the two ways out:

1. **Import the old pool with its key,** `POST /1.0/system/storage/:import-pool`. This is for data that exists nowhere else. An import that fails, on a wrong key for one, may cost the node the key it has stored for a pool of that name, as read in IncusOS's code and not tried, section 15.2.
2. **Go on with `--wipe <node>:<drive>`,** by resuming the failed operation with that flag, section 5.6. This is the usual answer for a drive whose data comes back from replicas.

A wipe is never implied. With `--wipe` the plan lists the wipe as a step of its own, before the pool is created, and on a real cluster the confirmation comes after that list.

Virga doesn't store pool keys. A live node reports them under `pool_recovery_keys` in `GET /1.0/system/security`, and after a step creates a pool the run prints a line reminding the operator to save that pool's key, with the request that shows it.

#### `virga cluster remove <member>`

Removes a member that is lost for good. A member that still answers isn't lost, and removing a working member is a different procedure, see Further work.

| Gate | Refuses when |
|---|---|
| `<member> is lost` | the plan's model has no such member, `<member> isn't a member of the cluster`. A live model that lacks it passes, as a resume finds it removed. Otherwise it refuses a member whose status is neither `Offline` nor one of the maintenance statuses `Evacuated`, `Evacuating` and `Restoring`, which Incus reports before it looks at the heartbeat, so a member that dies in one keeps it. It refuses one whose address nothing probed or where Incus answers, and one whose IncusOS wasn't observed or answers by any route the incusos client has, its fallback listener included, section 6.2. A node whose Incus died while IncusOS runs answers only on its fallback listener, and restarting its Incus may save it. |
| `the database keeps a majority without <member>` | the voters are the members whose roles have `database` or `database-leader`. Without the member, no more than half of the voters left are `Online`. The list alone isn't enough, since it can have a member that just went down as `Online`, section 15.2. So an `Online` voter also counts as down when nothing answers at its address and some member's address does answer. Where none answers, as through one forwarded port, and for a voter whose address wasn't asked, as with a name that doesn't resolve, the list decides. The refusal names the voters nothing answers for: `without node-1, 2 of 4 database voters left are online and a majority needs 3. Nothing answers for node-4 or node-5`. |

The plan's notes come before the confirmation, and in a dry run:

- **On a real cluster, a fallback listener that couldn't be tried.** When no route answered for the member, the earlier model gave no address for its listener and no node read reports its listener's port, a note says that IncusOS on the member couldn't be tried on its fallback listener, and to check the member is down before confirming.
- **What the forced removal deletes.** Incus deletes the member's instances and custom volumes from the cluster, and every volume on the member's local pools goes with them, custom volumes no instance uses included, since `storage_volumes.node_id` references `nodes` `ON DELETE CASCADE` in Incus's cluster schema. Volumes on a remote pool, LINSTOR's for one, survive, as rehearsed on 2026-12-14, and local ones don't. A note names each instance on the member, `<project>/<name> loses its data on pool <pool>`, `keeps its volumes on pool <pool>` or `has no volume`, and each custom volume on it, `custom volume <project>/<name> loses its data on pool <pool>`, or says the removal deletes none.
- **What couldn't be read.** The summary has a caution when what the removal deletes isn't known, or which custom volumes it does. When the pools weren't read, an instance's line says that whether its data is kept isn't known. When any volume list failed, a note says that some instances' pools and some custom volumes may be missing, and that whether a member without instances has custom volumes isn't known. An instance on the dead member has its pools from those lists alone, so one whose list failed still reads `has no volume`, which phase 13a fixes, section 14.

1. `remove <member>`: `DELETE /1.0/cluster/members/<member>?force=1`, through the first member online that answers. It is done once the member isn't one.
2. On a real cluster, `repoint the client's remote off <member>`: drop `https://<member's address>` from the remote's addresses, clear the last working address when it was that one, add the address of the first member online by name when none is left, and save the configuration. A remote that names neither is left as it is, and one at the member's address alone with no member online fails the step. The configuration is the file the remote was read from, `module.Target.Config`. It is never written in place, since the client's save truncates the file it writes and a write cut off halfway would lose every remote. It is saved to a temporary file in the same directory with the original's mode, synced, renamed over the original, and the directory is synced. A `config.yml` that is a symlink is resolved first, so the link stays and its target is replaced. The step has no `Done`, so the record decides whether it ran. It is planned when the incusos part isn't virtual.
3. The hooks' entries, `Remover.RemoveMember`, section 6.1.

Postconditions: the member is gone from the member list, and no trusted certificate carries its name. Incus deletes a member's server certificate with its forced removal, section 14, so no step clears it.

Removal comes before anything moves in your configuration. Once its OVN central has been moved in the placement, nothing says which raft server was the lost node's.

On a virtual cluster a removed node stays in the environment as a lost machine until `virga env reinstall <node>` gives it a fresh install to join with.

#### Infrastructure and apps

A cluster's own services run on its members as instances: a LINSTOR controller, OVN's centrals, whatever else it can't work without. Powering a cluster off and on has to tell these from the apps.

A module names the instances the cluster depends on through a hook:

```go
// package cluster
type Infrastructure interface {
	Infrastructure(c *model.Cluster) []Instance
}
```

linstor names its controller and ovn its centrals. Your own module adds the rest, by a profile or however your configuration marks them. Every instance no module names is an app.

#### `virga cluster poweroff`

Stops the apps and powers off every member, for maintenance. It doesn't evacuate: nothing could take the instances, and a restore would start a member's apps next to the infrastructure they need.

| Gate | Refuses when |
|---|---|
| a cluster to power off | nodes answer and none is in a cluster. `virga env stop` stops nodes that aren't clustered. Or nothing answers at any node's address, so whether a cluster runs can't be told. Or the cluster gives no list of its members, as without a quorum, and the refusal says why. |
| every member is `Online` | the cluster is already degraded, a member that is down included |
| every member answers at its address | nothing answers there from this machine or its name doesn't resolve, so nothing could tell later whether the member is off. Or its Incus doesn't answer yet, as while it starts: `node-3's Incus doesn't answer: <why>`. |
| the cluster's instances were read | the instance list couldn't be read, so the apps can't be told |

A resume meets a cluster that is going down, so the gates pass on what the operation already did, section 5.6. A member whose power-off an earlier run began passes `every member is online` and `every member answers at its address`. The second goes by the plan's members, so one that was never asked has to answer even when the resume reads no cluster. The last one can, since a member without a quorum still answers `GET /1.0`, section 5.8. Once any member's has begun, `a cluster to power off` and `every member is online` pass without a member list, since the last members lose the quorum as the others go and give none while they still answer. The plan then has no step that stops apps, since all of them come before the first power-off and so ran. An app that was started since goes down with its member, and Incus itself starts it again unless its `boot.autostart` says otherwise, section 5.8. Before that a list that wasn't read is refused. Once any member's has begun, a member where something answers at the address while its Incus gives no answer, as one that started while the others are off, also gets the way out after what is wrong with it: `node-3's Incus doesn't answer: <why>. An Incus that starts while the others are off waits for them. Switch the others on and resume the operation, or abandon it and power node-3 off by hand`. A resume on a real cluster takes the members' addresses from its record then, whichever of them the remote names, and is refused when another cluster answers, section 5.5.

A note names each member that boots another release at its next power-on. One has the apps it stops, and another the infrastructure it leaves running or that no module names any. Once an earlier run began a member's power-off it names no app: `the apps were stopped before the first member went off. One started since goes down with its member, and Incus starts it again with it unless its boot.autostart says otherwise`.

1. The hooks' entries while every app still runs. linstor clears the exact size of each volume that grew, since a stop can shrink it, section 6.4.
2. Keep the list of the apps that run, section 5.5, in a step of its own before the first stop, so a kill between the stops loses nothing. An entry holds the app's `last_used_at` and its `boot.autostart.priority`. A list kept before, which no power-on cleared, adds its entries that still count, so a power-off that is run again keeps the apps its first run stopped. An entry counts while its instance is an app, is stopped and has the entry's `last_used_at`, which Incus sets only when it starts an instance, and one kept from before takes the app's current `boot.autostart.priority`. The others, started since or gone, are dropped. Incus lists an instance in `Error` while it can't reach its member, although it may be running. So the step first reads each app in `Error` again, through an online member, and takes what it answers, one it no longer has being gone. An app still in `Error`, or whose read fails, keeps an earlier entry unchanged. Without one it isn't listed. The step's line names each such app, `not known whether they run: <project>/<name>`, unless its `last_used_at` was read and is its entry's, since it may have run since that entry was made. The step is planned only when the cluster is formed and its instances were read, so a resume that reads no server leaves the list as it was, and so does a carried run whose instances weren't read, which asks no gate. The step only keeps a fact, so a command or a person that carries the power-off out finds the list kept, section 5.6. Beside the list it keeps the project and name of each instance a module names as infrastructure, for the power-on, and the mark that a power-off made the list, `by_poweroff`. The mark stays while a power-on updates entries.
3. Stop the apps, one `boot.stop.priority` at a time from the highest, all of a priority at once. Each instance gets a clean stop within its own `boot.host_shutdown_timeout`, 30 seconds without one, then a forced one. The timeout is the one read right before the stop, which waits longer than the step's deadline for a longer one. A step's deadline is its longest timeout and a minute. A clean stop that got no answer, as when its connection is cut, may still be under way. So the step reads the app every 2 seconds until it is `Stopped`, it is gone or the clean stop's deadline passes, and only then stops it by force. It says so when it starts: `the connection broke while <project>/<name> was stopping, reading on until it is stopped`. A read that fails says nothing about the app, and the step reads again. A clean stop that Incus answered with an error is followed by the forced one at once. An app deleted since the plan or while its stop runs is passed over, with the line `passed over <project>/<name>, Incus no longer has it`. Incus refuses to stop a container in `Error`, and stops a virtual machine in `Error` by force, so an app in `Error` is stopped like any other. The list has no config for it, so its `boot.stop.priority` counts as 0. When Incus answers the forced stop with an error, the step reads that one app again. A forced stop that got no answer isn't one that failed. The step then waits for the app to be `Stopped`, and fails when it isn't within the step's deadline. A `GET` of one instance is answered by the app's own member, so `Error` there is the app's state, where in the list it can mean that the member couldn't be reached. An app still in `Error` is left as it is, `<project>/<name> is in Error and can't be stopped, left as it is`, and any other, or one that can't be read, fails the step. The step's `Done` takes an app in `Error` for stopped only once this run passed over it, so a resume before the first power-off tries its stop again. No app counts as stopped on a cluster that wasn't read, so no member is powered off before the apps were seen to stop.
4. The hooks' entries after the apps have stopped.
5. Power off each member through its own IncusOS API, `POST /1.0/system/:poweroff`, one after the other by name with the database leader last. Each is a step whose `Done` is that the member is off, within 15 minutes, so a resume skips the members that are off. The step's probe, section 5.6, dials the member's own address.
6. A wait until every member is off, 15 minutes. The wait's probe dials every member's address at once.

Infrastructure instances aren't stopped by a step. They go down with their member and come back with it, unless their `boot.autostart` is false. A note names each such one: `default/linstor-controller has boot.autostart=false, so it won't start with its member. The power-on waits until someone starts it with incus start`.

Postcondition: nothing answers at any member's address.

The steps and the last wait go by one rule. A member is off when it was asked to power off and nothing answers at its address. The postcondition leaves the asking out, since a command or a person that carries the power-off out, section 5.6, asks the members without the run knowing. A run that carries out the plan has passed the last wait by then.

- **It was asked** when this run's request went out or an earlier run began its step. One that wasn't is never off, however little answers.
- **A request that never left asks nothing, and neither does one that was refused.** When it fails on the name's lookup or on the connection, or is answered with an error, a 502 or 503 included, the step fails at once with that error. A resume knows it from the record's log, section 5.6: the step hasn't begun, unless another run did ask the member, so the member has to be `Online` and answer again. When its power-off was answered with an error and nothing answers at its address now, the gate says so, with the last answer the log has: `node-2 answered 502 Bad Gateway to its power-off and doesn't answer now. Switch it on and resume the operation, or abandon it`. A 502 can come after the member accepted the request, section 15.2. One that went out and lost its answer counts as asked. So does one whose process was killed between the step's start and its outcome, since nothing tells whether the request left.
- **A name that doesn't resolve isn't silence.** In the run that asked the member it counts as off, since the name server may have gone down with the cluster. When only an earlier run asked it, or a command or a person did, the check fails with `the name <name> doesn't resolve, so Virga can't tell whether <member> is off`.

The power-off steps and the last wait observe no cluster. A member that is off makes an observation wait out a timeout for each read of it, on its main listener, on its fallback listener and through the other members, and once two of three are off the last member's Incus answers the cluster's lists with a 503 after 10 and 20 seconds. The postcondition is the one observation of the whole cluster.

The members go one at a time, so the last one always shuts down without the database's quorum, and is asked without one. Its Incus still serves `/os` then, section 6.2. The 15 minutes come from the real cluster, where one member's API closed 2.5 minutes after it was asked and another's after 5.5, and the slow ones went last. A virtual member goes off within about a minute, and a power-off of three takes 82 to 89 seconds, section 14. The last one stops answering about 35 seconds after its request, likely because Incus retries its role handover for 30 seconds at shutdown while it finds no leader, `handoverMemberRole` in `cmd/incusd/api_cluster.go` at 7.8.0. That is read in the source and not in a node's journal, so it is unconfirmed.

#### `virga cluster poweron`

Starts the apps once every member is back on. On a real cluster the operator powers the machines on first. On a virtual one `virga env start` does.

| Gate | Refuses when |
|---|---|
| the cluster is formed and its instances were read | no cluster answers, or its instance list couldn't be read. The plan is decided from that list, and one that wasn't read would start nothing and call it done. |

Its list is the one the last `poweroff` of this cluster kept, or what the last `poweron` left of it, steps 4 and 5, or with `--all-stopped` every stopped app with its `last_used_at`. It starts the entries that still count, as poweroff's step `note the running apps` counts them, and those not read yet: the ones whose instance has the status `Error`, as Incus lists it, without its config or `last_used_at`, when it couldn't reach the member, and the ones on a member that isn't `Online` yet. The member's status alone isn't enough: once no heartbeat round was written for the offline threshold, 20 seconds, Incus compares each member's last round with the last one written, not with now. So after any stop of the whole cluster, a power cut included, every member whose last round is within that threshold of the last one written is `Online`, whether it answers or not, until the new leader's first round, which may come only once its own startup has finished. This is no cost of the quicker power-off alone, and a poweron after a power cut, step 5, meets it as well. `--all-stopped` lists the apps not read yet too, with no `last_used_at`, and an entry without one counts while its app is stopped. Their priority is Incus's empty one, so they start with priority 0. An instance whose location names no member is judged by its status and `last_used_at` as any other. Without a kept list it starts nothing, and a note says so and names `--all-stopped`. Another note names the stopped apps it leaves alone, marking those of the list that were started since the power-off.

What the power-off kept as infrastructure is no app of the power-on. A module may know an instance only once it runs, as linstor finds its controller by its address, so none may name it when the plan is made. Only a power-on goes by the kept infrastructure. A later power-off asks the modules anew, since an instance that was infrastructure once may be an app by then.

1. A wait until every member is `Online` and each pool was read on every member, so the cluster answers for each, 15 minutes, named `every member is online and answers for its pools`. Its report leaves out what Incus says, a member's message with its heartbeat's age and why the member list or a pool wasn't read, so it stays the same while nothing changes, and a timeout's diagnosis gives why each pool read failed. Its remedy, after 2 minutes without a change, restarts Incus through the IncusOS API, `POST /1.0/applications/incus/:restart`, on each member that isn't `Online` or whose pools weren't all read, which is every member when the members or the pools couldn't be listed at all, and whose last 50 lines of the `incus` journal show `Failed to get leader cluster member address`: stopping every member at once makes some database role handovers fail, and such a member stays stuck until its Incus restarts. When it restarted one, a report that still doesn't change for 10 minutes fails the wait, section 5.6: a restarted member can stay `Online` for longer than 2 minutes before it serves its API. The 15 minutes still bound the wait: a member restarted more than 5 minutes into it has only what is left of them, the wait then ends as a timeout, and another power-on goes on from there. When no member needs it the wait runs on to its 15 minutes, and the remedy looks again after the next 2 minutes without a change, section 5.6. On a real cluster the operator switches the machines on by hand, so a member can stay down for minutes, still booting or not yet switched on, and no remedy helps a member that isn't up. On the real cluster's power-on of 2026-10-24, Incus's startup also hung on two members for about 10 minutes until systemd restarted it. The remedy's 10 minutes are for a startup like that.
2. A wait `every member reaches the others`, section 5.8, then one until every infrastructure instance is running, 10 minutes: each one a module names, and each one the power-off kept. An instance a module names that isn't in the cluster fails it. A kept one that the cluster no longer has is passed over. When it fails while one the cluster has doesn't run, it says how to go on: `Incus starts an instance with its member unless its boot.autostart is false. Start it with incus start and resume the operation`.
3. The hooks' entries once the infrastructure is running. linstor's hook needs its controller and ovn's its centrals, which are infrastructure, so infrastructure can't depend on anything a hook waits for.
4. Start the apps, one `boot.autostart.priority` at a time from the highest, all of a priority at once, an entry not read yet by the priority it kept. A step picks its apps once, when it begins, from what each instance says then, and names each other one that doesn't run: gone, started since the power-off, or in another state. One that is deleted while its start runs is left alone too, `left alone: <project>/<name>, it is gone`. It doesn't pick again on a retry, since Incus sets `last_used_at` partway through a start. A start that fails is tried again every 10 seconds within 10 minutes, because storage and networks come up at their own pace, and each try waits only for what is left of them. A start that still fails names what Incus last answered, since the last try can run out of time before Incus answers it. After a failed start the instance is read, and one that runs counts as started, so no Incus error text is parsed. The step reaches the cluster at any member, the `Online` ones first. It has no `Done` and sets `Again`, so a resume runs it again, and it picks again and starts what is left.
5. Remove the list, as it is kept when the step runs, so a second poweron starts nothing. The step is planned when there is a list or the plan starts an app, whose start may add one. A poweron run to make sure after a power cut would otherwise start apps from an old list, those stopped on purpose since among them. The step reads the instance of each entry. The entries of those in `Error` stay, and so do those that still count, as of an app that left `Error` after its start step ran, so nothing forgets an app the power-on didn't start: `kept for the next power-on: <project>/<name>, it is <status>`. One in `Error` stays with the `last_used_at` the step reads, unless that is empty, since a start that worked can leave the app in `Error` too, and it still counts then once the app is `Stopped`. The postcondition fails on one that is stopped, so its line goes on: `Resume this operation to start it`. What stays has no infrastructure, which runs by then, and no `by_poweroff`, so it doesn't say that the power-off left none running. This step sets `Again` too, so a resume runs the start steps and it again, which starts the app and removes its entry, and brings back none that an earlier run removed. An app that is broken for good is named by each power-on and fails none. A read that fails for another reason than the instance being gone fails the step, so the whole list stays for a resume.

**A failed start stays on the list.** One that fails after Incus has set the app's `last_used_at` leaves the app looking as if someone had started it since. So once a start step's starts have ended, it reads each app whose start failed. For one with another `last_used_at` than its entry's it keeps the entry with the new one, and adds it when the list lacks the app, as after `--all-stopped`. It does so whatever the app's status, since an app the start left in `Error` can be `Stopped` later, but never with an empty `last_used_at`. The other entries stay as they are, and so does the infrastructure kept beside the list.

**So does an app that runs after a failed start, until the list is removed.** Such an app counts as started, and the step doesn't fail for it. But Incus also reports `Running` while it cleans up after a container that ended, section 15.2, so one read at that moment can be `Stopped` right after. The step keeps its entry with the `last_used_at` of the read that found it running, and an entry it can't keep gets a line and fails nothing. An app that is `Stopped` when step 5 reads it still counts, so the postcondition names it and a resume starts it. One that runs then leaves the list, so no later power-on starts it once someone stops it. That goes for one Incus is still cleaning up after as well, and the operation ends as done with it stopped. While a run that failed on another app leaves the list as it is, an app someone stops by hand looks like one that ended by itself, so the resume starts it.

**A start can go on after the step's time is up.** Incus reports an app as `Stopped` for as long as a start of it runs, and sets `last_used_at` late in it, so a read during a start tells nothing. When no answer of Incus says that the last start of an app ended, because its time ran out or a connection broke, the step waits up to 30 seconds more for that end before it reads the app. A start that works meanwhile is no failure. An interrupt ends the wait at once.

**A start it can't tell the end of is named.** A resume may take such a start for someone else's, when it sets `last_used_at` and fails later, and then leaves the app stopped. So the step's error says so for each app whose start still hadn't ended by Incus's answers, that couldn't be read after its start, as after an interrupt, or whose new entry couldn't be kept, and that `incus start` starts it then. Its entry stays as it was, or has what the read gave. A run that is killed during a start says nothing, and its resume may leave the app stopped as well.

**A resume goes by the entries as they are kept when it runs.** Its plan is built from the recorded model, section 5.6, so a start step and the postcondition take the kept entry of an app where it isn't the one the plan had. An app that someone started and stopped between the failure and the resume has yet another `last_used_at` and is left alone. An entry that is still the one the plan had holds no app back from `--all-stopped`, which also starts those started since the power-off.

Postcondition: no entry it set out to start still counts. It can't tell an app that stopped right after its start from one that was left alone, since both are stopped with another `last_used_at`.

The hooks are `PowerOffer.AppsRunning`, while every app still runs and before their list is kept, `PowerOffer.AppsStopped`, once the apps have stopped and before any member goes off, and `PowerOner.InfrastructureRunning`, once the infrastructure runs and before any app starts. A power-off calls both of its hooks also when no cluster was read and on a resume after a member's power-off began, which `cluster.PowerOffBegan` tells, and the module decides what it adds then. A module that implements `Infrastructure` takes part in both: poweroff leaves its instances running and poweron waits for them. So one it names that isn't in the cluster fails the power-on, and one with a volume on LINSTOR refuses the power-off, section 6.4. A module that only names infrastructure and has no power hook is named in both operations' help all the same.

`virga env stop` and `virga env start` run these two operations on a virtual cluster, section 5.8. The engine imports no module, so it defines an interface, `op.Power`, that gives it the two intents, and the cluster module implements it. Nodes that aren't clustered are stopped and started through the host. A layer's snapshot is taken with the members stopped, so every layer build from `clustered` up exercises both.

#### Its part in the reboot

The cluster module implements `incusos.Rebooter`, so it takes part in `virga incusos reboot` and in each member's reboot in the update's roll, section 6.2.

- **A gate, `the instances on <member> were read`,** since what the evacuation does is decided from them.
- **Notes on what the evacuation does to each instance on the member,** below. A note says it for all the instances it is true of, with how many they are, and has them as its items, by `<project>/<name>`.
- **A line of the summary** with the numbers, `node-1: 1 instance stops, and is down until it is restored, 8 instances move to other members and back, 4 of them with a copy of their data`. While the volumes weren't all listed or the networks weren't read, a caution follows that more of them may stop or be copied.
- **A postcondition after the reboot, `what ran on <member> runs again`:** each instance that ran on the member in the plan's model runs, on any member.

| The note is about | What it says |
|---|---|
| a running instance whose `cluster.evacuate` is `stop`, `stateful-stop` or `force-stop` | the evacuation stops it, and the restore starts it |
| a running one that a device keeps on the member, named with the devices | the same |
| a stopped one that the evacuation would stop, or whose `boot.autostart` isn't true | it is stopped already and stays so, the restore starts only what ran |
| a stopped one that moves and whose `boot.autostart` is true | the evacuation starts it on the member it moves to |
| one whose `cluster.evacuate` asks for a move that a device can't make | the evacuation may fail on it |
| one that moves with data on a local pool, named with the pools | the evacuation copies its data to another member, and the restore copies it back |
| one that moves with its volumes on remote pools | the evacuation moves it with nothing to copy |
| a member whose instances a module has all stop where they are, section 6.2 | the evacuation stops every instance on it, and why. It is the only note then, and goes by the plan's model, while the evacuation asks again when it begins |
| an instance list or pools that weren't read | what the evacuation moves and stops is unknown |
| volumes that weren't all listed | which instances a device keeps on the member and which are copied isn't known, besides the notes above |
| networks that weren't read | an instance on a bridge can stop where the notes above say that it moves |

A member with no instance has no note, only its line of the summary, `node-3: no instance runs on it`. A stopped instance that moves is named in the note on the move too. Incus may stop an instance in place all the same, section 12.

Incus's `auto`, the default `cluster.evacuate`, moves an instance unless one of its devices can't move, and stops it then. Whether a device can move is its `CanMigrate`, `internal/server/device/` at 7.8.0, and an instance's `fixed_by` lists the devices that can't by the same rule:

- **A disk moves** when it is the root, on a remote pool, or one Incus makes up, `cloud-init:config`, `agent:config`, `tmpfs:` or `tmpfs-overlay:`. A custom volume on a local pool, looked up by its pool, project, member and name, moves when the device sets `dependent` or the volume `migration.follow_instance`, unless it is a filesystem volume of a stateful virtual machine. Any other disk, a host path for one, stays.
- **A NIC moves** when it names a network, and one of `nictype: bridged` when its `parent` names a managed network of the project `default` too. While the networks are unread every such NIC counts as movable. `none` and `tpm` devices move.
- **Every other device stays:** block devices, USB, GPUs and the rest.

The root counts as movable on any pool, so an instance whose root is on a local pool is copied to another member and copied back by the restore. On a real cluster the devices that stop an instance are the per-member ones. A probe's container stops, since its volume on the local pool `data` keeps it on its member, section 10.1.

### 6.4 linstor

The linstor module reads the cluster's LINSTOR, judges it, brings LINSTOR up as a cluster is bootstrapped and as nodes join, and takes it through an OS update, a member's reboot and a power-off. Its part in removing a node is at contract depth, and its internals are written when the roadmap reaches it.

A repository that uses LINSTOR lists `linstor.Module{}` with incusos and cluster, whose parts it reads, and has the module's section in its topology. `examples/cluster-linstor` is one. Without the section the module adds nothing to a node's seeds, to a bootstrap or to a join, and still reads and checks a cluster that has a controller.

#### Its section of the topology

```yaml
modules:
  linstor:
    pool: remote
    drives: [linstor]
```

| Field | What it is |
|---|---|
| `pool` | the name of the Incus pool on LINSTOR |
| `drives` | each member's drives for LINSTOR, by the names the topology gives them |
| `layout` | the IncusOS pool type of more than one drive, as for a pool of the cluster module, section 6.3 |
| `diskless` | the nodes without LINSTOR storage. They need no drive, and are satellites like the others. |
| `place_count` | how many replicas a volume has, 2 when it isn't set. At most the number of nodes with LINSTOR storage, so a topology with one such node sets 1. |
| `os_pool` | the name of the IncusOS pool on a member's drives, `linstor` when it isn't set |
| `storage_pool` | the name of LINSTOR's storage pool on it, `linstor` when it isn't set |

The two names are for a cluster that Virga didn't set up, whose pools have names of their own. They can be the same. The volume on the IncusOS pool is `linstor` whatever the pool is called, as is its use, which IncusOS names. A section without the two keys reads as before and leaves every layer's key as it was.

A section Virga can't create on every node is refused by the gate `the linstor section`, which says why: no name for the pool, a negative `place_count`, a name one of the cluster module's pools has, a pool name of the list below, a drive that is in one of the cluster module's pools, a diskless node the topology lacks, no drives while a node isn't diskless, a drive that a node with storage lacks, a `place_count` above the number of nodes that aren't diskless, more than one drive and no layout, and an unknown layout. The count is judged with the default of 2 filled in: `place_count is 2, and 1 node has LINSTOR storage. Set place_count: 1 for volumes without a second replica`.

The names it refuses:

- **An `os_pool` that a pool of the cluster module is named,** since both would be the IncusOS pool of that name. ZFS tells case apart here.
- **An `os_pool` that ZFS takes for no pool:** one that doesn't begin with a letter, one with another character than letters, digits, spaces and `_ - . :`, `log`, and one that begins with `mirror`, `raidz`, `draid` or `spare`.
- **An `os_pool` of `local`,** IncusOS's own pool on the boot drive. The section's drives take a pool of another name, which needn't be the one the other members use, since a LINSTOR storage pool has a dataset of its own on each node.
- **A `storage_pool` that LINSTOR takes for no storage pool:** it takes 3 to 48 characters, the first a letter or `_`, the rest letters, digits, `_` or `-`, at least one of them a letter.
- **A `storage_pool` of `DfltDisklessStorPool`,** which LINSTOR has on every node.

LINSTOR compares names without case, and so does Virga with those of storage pools: one that LINSTOR lists as `fast` is the section's `Fast`.

#### What it observes

- The controller: its address from `storage.linstor.controller_connection`, its version, and the instance and member it runs on.
- Every satellite: the address and the connection status LINSTOR has for it, and its storage pools but `DfltDisklessStorPool`, which every one has.
- Every resource: its replicas, each volume's disk state, its peer connections and replication states, whether it's in use.
- Every volume definition: its size, whether that is exact, and the minor of its DRBD device when LINSTOR gives one. Of one with an exact size also the device's size on every member with a replica.
- What Incus has in its pools of the driver `linstor`, the volumes and snapshots of every project, by the names LINSTOR has for them.
- Per Incus pool of that driver: the name of its resource group in LINSTOR, `resource_groups`, and the storage pools that group places on, `places_on`, empty for one that places on any.
- Per node of the model: the satellite version staged for the next boot, whether `incus-linstor` is pinned, whether the node's LINSTOR service is switched on, whether the topology's section lists it as diskless, and the IP addresses of its address in the topology.
- What the module kept, the instances that ran on a member before its reboot, below.

The controller, the nodes and Incus's lists are read side by side, each read within 30 seconds. Incus lists a volume's snapshots by the volume, so those of 10 volumes are asked for at once, and none after one failed. What can't be read is recorded with the reason, and the rest is read all the same. When one of the controller's lists can't be read, all of them are empty and the reason is one, since a replica without its satellite says little. Without a formed cluster the part has the section, the nodes and what the module kept alone.

- **The controller is read directly,** at the address Incus has for it, from where Virga runs. An address without a scheme is `http`, and one without a port has 3370, as Incus reads them. An IPv6 address without either needs no brackets. Virga takes nothing from the shell's `LS_*` variables, but one of them that names a file that can't be read leaves the controller unread.
- **The key takes several addresses** separated by commas. Each controller is asked for its version at once, within 5 seconds, and the first in the key's order that answers is the one Virga reads and changes. When none answers, the controller is unread with each one's reason.
- **A controller on `https`** is verified as Incus verifies it, by `storage.linstor.ca_cert` alone when that is set and by the system's roots otherwise. The certificate the Incus client stored for the remote plays no part. Without the CA nothing is verified in an environment or in the bootstrap of a real cluster. With `storage.linstor.client_cert` set, Virga presents that certificate with `storage.linstor.client_key`. It reads the three from the cluster's `GET /1.0` each time it connects, and the key reaches no model, record, log or error. Incus shows the key to an admin alone, so for any other client, and when the key isn't set, such a controller is unread, `storage.linstor.client_key isn't set or isn't shown to this client`.
- **The controller's instance** is the one that has the address of the connection, or an address that the host name there resolves to where Virga runs. Of several controllers it goes by the one that answered. An instance of the project `default` comes before those of other projects.
  - **One request looks for it,** `GET /1.0/instances?recursion=2` over all projects, which has every instance's addresses. While every instance is stopped there is none.
  - **The run's later observations take it from the one that found it** while the connection stays and the cluster lists the instance. A search that found none settles that only when every instance that runs and may have an address showed one, `instance_settled`. Which may have one goes by its expanded devices, section 6.5. Later observations of a controller that answered then look again only once other instances run. Without the field each one looks. With several controllers each observation looks, since another may answer.
  - **It isn't known,** `instance_unread` with the reason, when the name doesn't resolve, when several instances have the address and none of them is in `default`, `several instances have the address 10.0.0.5: a/x and b/y`, and when none has it and Incus gives no state of one that isn't stopped, as of one on a lost member, or leaves out one that runs, as one that moves meanwhile.
  - **An instance that runs and shows none of the addresses it may have doesn't make it unknown,** it only keeps the search from settling. So a controller in an instance that has no address yet reads as one in no instance, until an observation sees the address.
- **The size of a DRBD device** isn't in LINSTOR's API. A volume whose definition has `DrbdOptions/ExactSize` can have grown past that size, and shrinks back when every replica goes down. So Virga reads `/sys/block/drbd<minor>/size` on every member with a replica of such a volume, a diskless one too, since its device has the size as well. While no volume has an exact size it asks nothing.
  - **It reads the file in a container,** over SFTP, since IncusOS has no shell and `/sys` in a container has the host's devices. A virtual machine's `/sys` is its own. Incus's file pull can't read there, since a file of `/sys` says that it has 4096 bytes whatever it has. The file has the size in sectors of 512 bytes, the model in KiB.
  - **One connection to a member is enough.** The first of its running containers that answers, by project and name, gives the sizes of all its volumes. One that refuses the connection, breaks it or takes over 10 seconds is passed over. A connection that ends before SFTP's handshake does is tried once more on the same container first, since Incus can connect to an SFTP server that is just exiting, section 15.2. The 10 seconds are for both tries and all the reads through that one container, so a member with very many exact volumes behind a slow link can give no size, and the operation that needs it is refused. The members are read at once and all within 30 seconds, after the controller's lists.
  - **A size that wasn't read** has its reason by member, in `devices_unread`: `no container runs there`, why the last container tried gave nothing, with its name, why the instances weren't read, or what is wrong with that one device's file. A size of 0 is such a reason, since a device has none until it has a disk or a peer to take it from. `LINSTOR gives no minor of its device` is one too, and then no file is read. A minor of 0 counts as none, since LINSTOR numbers its devices from 1000 by default.
- **The staged satellite** is the first word of the application's `friendly_version`, `1.35.3 [202612151427]`. IncusOS changes it as an update is staged, before the reboot, so it is the satellite the next start runs and not always the running one.
- **A service that is switched on** doesn't say that the satellite runs. IncusOS reports no state for it, so whether it does is LINSTOR's word, the connection status.
- **A replica's peers** are DRBD's connections, which it names by hostname. They are translated through each node's `NodeUname` property to LINSTOR's names.
- **A replica whose satellite gives no state** has none in the model either: whether it is in use is unknown, and not false.
- **A pool's resource group** is the one its `linstor.resource_group.name` names, and the one of the pool's own name while that is unset. What it places on is LINSTOR's word, the group's `storage_pool_list` in `GET /v1/resource-groups`. Incus's `linstor.resource_group.storage_pool` doesn't tell, since the group stays as it was when that key is unset. A pool whose group LINSTOR doesn't list, or whose config wasn't read, has no entry in `places_on`, and none has one while the controller's lists weren't read.
- **Names in LINSTOR** follow Incus's driver: the type `containers`, `virtual-machines`, `images` or `custom`, then the pool's `linstor.volume.prefix`, `incus-volume-` by default, then the name, with the project before it for a custom volume and for an instance outside `default`. A resource without Incus's `Aux/Incus/type` isn't Incus's.

Of LINSTOR's properties the model has the ones named here and no other, since a property can hold a secret.

#### Checks

| Check | Holds when |
|---|---|
| `Synced` | Every satellite is `ONLINE`, or `VERSION_MISMATCH` on a member of the cluster, and no replica is being deleted. On the online ones every disk is `UpToDate`, or `Diskless` on a replica that has the flag `DISKLESS`, every peer is connected and every replication state is `Established`. A `StandAlone` connection means waiting won't help. |
| `SatelliteOnline(member)` | the member's satellite is `ONLINE`. Of one at `VERSION_MISMATCH` it says `node-1 runs another satellite than the controller until it reboots`. When the member has another version staged than the controller's, as after a power cut that booted it, a reboot changes nothing and it says to bring the older of the two to the newer one: `node-1's satellite is 1.36.0 and the controller 1.35.3. Bring the controller to 1.36.0`, or `Bring node-1's satellite to <version>`. |
| `SizesRead` | Of every volume with an exact size a size was read that counts, below. The check fails per volume, with why the reads failed and the links to bring back or the members to start a container on. A volume without a replica has no device and is left out. |
| `NoDrift` | `SizesRead` holds and no DRBD device grew past the exact size of its volume |
| `Idle` | no resource is in use. A replica whose satellite gives no state may be, so the check fails and names the satellite's status. |
| `UseKnown` | it is known of every replica whether it is in use. A satellite at `VERSION_MISMATCH` gives no state of its replicas until its node reboots, so for one that has replicas the check says to reboot the node first with `virga incusos reboot <node>`, and that waiting won't help. When the node has another version staged than the controller's it says what `SatelliteOnline` does instead. |
| `Agrees` | Incus and LINSTOR know the same volumes and snapshots, resources Incus didn't make left out |
| `StagedMatchesController(member)` | the satellite the member starts at its next boot is the controller's version |
| `ControllerAnswers` | the controller answers and every member has its version staged. A member with another version staged means waiting won't help. |

`VERSION_MISMATCH` counts as in sync because DRBD replicates without its satellite, and mostly the member only has to reboot into the satellite the controller already matches. Of its own replicas only a deletion is judged, which is LINSTOR's own word, since the satellite gives no state of them. Its peers' connections to it are judged. Such a satellite can read `OFFLINE` for up to 10 seconds as it connects, and the checks say so of an `OFFLINE` one.

- **Which size counts.** DRBD gives each connected replica the same size, so one reading can be enough.
  - **A size above the exact one always counts,** since it shows that the volume grew.
  - **An equal one counts from a replica that is connected to every peer with a disk.** One that lost such a peer can have the size of before: `node-1: its replica isn't connected to node-2`. Either end's word on a link is taken, so a satellite that gives no connections has those its peers give.
  - **A link that neither end gives isn't known,** as while every satellite is at `VERSION_MISMATCH` in an update, and an equal size can then be an old one too. It counts only when the device of every replica was read.
  - **The refusal names the members without a running container,** as long as no link is lost. One container is enough on a member whose replica is connected. Where no satellite gives the links it takes one on each: `the size of <volume> wasn't read, no satellite gives its links and no container runs on node-3. Start a container on it whose disks aren't on LINSTOR`. No app on LINSTOR starts on a member whose satellite is at `VERSION_MISMATCH`, so the disks are named wherever such a member is. Where a read failed on a member whose replica is connected, `the size of <volume> wasn't read (node-2: <why>)` is the whole refusal, unless a container on another connected one would do. That read alone makes a size count, and a container on a member without links doesn't.
  - **Once a link is lost the refusal names the links to bring back,** whatever a container could read: `Bring back the link between node-1 and node-2`, or `Bring back the links between node-1 and node-2 and between node-1 and node-3`. `Synced` fails for a lost link too, and an update, a reboot and a power-off have both gates, so none goes on without it. Where still no size would count with the links back, it goes on with the members whose container would read one, `, and start a container on node-2`. One of them is enough.
- **A replica that lost its disk** reads `Diskless` as a tie breaker does, and has no flag `DISKLESS`. One that is being made reads so for a moment too, so waiting may help.
- **A member that is down** is summed up. `Synced` names its satellite once and counts the connections to it, `4 connections to node-2 are down`, and leaves out their replication states. It does so where LINSTOR lists the peer's satellite as neither `ONLINE` nor `VERSION_MISMATCH`, and a `StandAlone` connection is named all the same. `Idle` and `UseKnown` count the replicas of unknown use by node.

- **A satellite that isn't `ONLINE` and whose node is no member of the cluster** is named by `Synced` with the status LINSTOR gives it and a way out: `node-4 is OFFLINE and no member of the cluster. If that is a node that is gone remove it with linstor node lost node-4`. It can be a lost node, which `virga cluster remove` leaves in LINSTOR, or one that was never a member and only reboots, whose replicas `linstor node lost` would cost. The check can't tell the two, so waiting may help. One that is `ONLINE` and no member is judged as a member's.
- **Without a formed cluster every check fails,** as it does when what it needs wasn't read.
- **While `storage.linstor.controller_connection` is unset,** `Synced`, `Idle`, `Agrees`, `SizesRead` and `NoDrift` hold on a cluster whose topology has no linstor section, and fail on one whose topology has it. `SatelliteOnline`, `StagedMatchesController` and `ControllerAnswers` fail on either.
- **A controller that gives no answer or no lists is reported by one gate** of an operation, and those that need it beside that one aren't judged, section 5.6. That gate is `LINSTOR is in sync` in a power-off and an update, `whether each member has to reboot is known` in an update with nothing to do, `LINSTOR is in sync for <member>'s reboot` in a reboot alone, and in a join `<node>'s satellite is the controller's version`, in a bootstrap that of the first node that joins. A gate with a reason of its own, such as a node that isn't ready, is refused with that beside it. So is each gate of a join or a bootstrap that needs the lists of a controller that gives its version alone.
- **A power-off, an update or a member's reboot planned without the controller's lists is refused at once,** since the plan can't pass once they are read. The gate on `Synced` waits for a controller only where the plan has them, as on a resume.
- **`linstor.synced` and `linstor.agrees`** are the checks the module lists as commands, `virga linstor synced` and `virga linstor agrees`, section 9.

#### Its part in the OS update

LINSTOR refuses a satellite whose version differs from its controller's, even by a minor release. Upstream's answer is to pin `incus-linstor`, and the update is built around the pin: the members stage the OS, then each stages its satellite, the controller is upgraded once, and the members reboot into satellites that match it.

It adds nothing on a cluster whose `storage.linstor.controller_connection` is unset. A Virga without the linstor module refuses the update and the reboot of a cluster whose members run `incus-linstor`, by the gate `no node runs incus-linstor`, section 6.2. So does a repository that doesn't list the module.

**Before anything is staged,** on a first run only, since an earlier run can have left a member unpinned or its volumes behind:

| Gate | Refuses when |
|---|---|
| `incus-linstor is pinned on every member` | a member doesn't pin the application: `node-2 doesn't pin incus-linstor, so the check would move its satellite off the controller's version`, with the `PUT` that pins it. Or a member has no satellite staged, or it wasn't read. |
| `LINSTOR is in sync`, within 10 seconds | `Synced` fails |

With `--stage-only` that is all, and `LINSTOR is in sync` is what refuses it while the controller gives no lists. An update with nothing to do has neither gate, with `--stage-only` too, and `whether each member has to reboot is known` refuses it then, section 6.2. Beside either one `the order among members holds` isn't judged.

**What the plan says of LINSTOR's version.** The version the update brings is that of the satellite a member has from the update's release or a newer one already, or else that of the satellite in the release the provider offers, section 6.2. The two differ when a newer release came out after the members staged theirs, since the members stage the satellite of what is offered then. The summary compares it with the controller's:

| The release's satellite | The summary says |
|---|---|
| is newer than the controller | `LINSTOR goes from 1.35.3 to 1.36.0` |
| has the controller's version | `LINSTOR stays at 1.35.3` |
| is newer, with `--stage-only` | `LINSTOR stays at 1.35.3 until the update that reboots the members brings it to 1.36.0` |
| is older than the controller | a caution that the controller can't go back, and that this run stops before the first reboot, or with `--stage-only` that the update which reboots the members does |
| isn't known, or the controller wasn't read | `whether LINSTOR's version changes isn't known, <why>`, and a caution that if it changes every member but the last to reboot stops its instances where they are, whatever the summary says of them |

When the version changes and no module adds an entry to upgrade the controller, below, a caution says that this run stops before the first reboot, what to install and that `virga operation resume` goes on. A resume before the first reboot says that it stops unless the controller runs that version by now. One that comes later has no such caution, since the controller is upgraded by then. Where a command or a person carries the update out nothing stops for the controller, so there the caution says which version it has to run before the first reboot and that Virga doesn't see to that.

With `--stage-only` a note says that the satellites are staged by the update that reboots the members. Staged on their own they would wait there for the next reboot of any kind, which would start them against the old controller.

**Once before the first reboot:**

1. `stage <member>'s satellite` for each member, by name: read the config of its application `incus-linstor`, send it back with the pin off, check that one application with `POST /1.0/applications/incus-linstor/:check-update`, within 30 minutes with its download, and send the config with the pin on. The running satellite isn't touched. The pin goes back on whether the check worked or not, and after an interrupt too, with a minute of its own. Where that fails the step says so: `node-1's incus-linstor may have stayed unpinned: <why>. Resume the operation, which pins it`. Done once the member pins the application and has it from the update's target, or from a newer release.
2. A wait `the members staged one satellite version`, 5 minutes. It ends at once in two cases, before the controller is touched:
   - The versions differ: `A newer release shipped while this update ran. No member was rebooted. Run virga operation abandon and the update again`. That update has each member stage the satellite of the newest release one of them has.
   - The controller is the newer one: `LINSTOR's controller is 1.37.0, newer than the satellite 1.36.0 the members staged, and it can't go back`, since LINSTOR's database goes back only from a copy. The way on is `Once every member has staged a release with that satellite or a newer one, with POST /1.0/system/update/:check on its IncusOS API, run virga operation abandon and the update again`.
3. A wait `LINSTOR is in sync before its controller is upgraded` for `Synced`, 15 minutes.
4. The entries of the modules that implement `linstor.ControllerUpgrader`, below.
5. A wait `LINSTOR's controller runs the staged version`, 5 minutes. A controller that gives no answer is waited for, as one that restarts. One that answers with an older version ends the wait at once: `Install version 1.36.0 where LINSTOR's controller runs, then run virga operation resume. No member was rebooted`. A newer one ends it as in entry 2.

These five are left out once an earlier run began to evacuate a member, since the controller is upgraded by then. An update gets one more postcondition, `every member's satellite is online`.

**On a resume whose earlier run began the controller's upgrade,** the waits of entries 2 and 3 hold while the controller gives no answer. An install that was cut short can leave it down, and only the upgrade's step brings it back, which then runs again.

- **A controller that answers is judged as on a first run,** and satellites of different versions still end entry 2.
- **When either wait fails, it names the install.** After versions that differ it goes on `An earlier run began to upgrade LINSTOR's controller. If that was cut short, finish the install where the controller runs first, since no update starts without a controller that answers`, before the abandon. After any other report, but for a controller that is the newer one, it goes on `If that was cut short, the resume runs it again. See to what the report names, or finish the install where the controller runs, and resume the operation`.

**The controller's upgrade** is a step of the update and no operation of its own, so Virga has no command for it. Only the update needs it, and there the version is the one the members staged, which a version given by hand could miss. Installing the package where the controller runs is your module's part, because where the controller lives is yours to decide. The module implements `linstor.ControllerUpgrader`:

```go
type ControllerUpgrader interface {
    UpgradeController(p *plan.Plan, c *model.Cluster, a incusos.UpdateArgs)
}
```

The version isn't known when the plan is made, so its step takes `linstor.Version` of the run's newest model, the one version every member has staged. `linstor.ControllerUpgraded` is the check for its `Done`: every member has staged the satellite of the update's target or of a newer release, and the controller answers with that version. Where no offer names a target, the release each member has staged takes its place. Its failure says how the update goes on, below. The step has to expect a controller that is down, as an install that was cut short leaves it, and should have a `Deadline` of 5 minutes, as the wait of entry 5 has, since a step without one gives the new controller a minute to answer. Without a module that answers the hook the update stops at the wait of entry 5, and is resumed once the version it names is installed. That is how a cluster whose controller Virga can't reach is updated.

What `linstor.ControllerUpgraded` says when the step has run and it still doesn't hold:

- **A controller that wasn't read:** how to start one that is stopped, as the waits say, below.
- **An older controller, and a newer one:** what the wait of entry 5 says of it.
- **A member with the satellite of an older release than it has staged:** `No member was rebooted. Run virga operation abandon and the update again, which stages it`. The member staged that release by itself while the update ran, and the pin left its satellite as it was. A resume keeps its target and has nothing to stage there. `incusos.StartOver` gives the sentence, with what the next update needs first, section 6.2.

The module of `examples/cluster-linstor` adds one step, `upgrade LINSTOR's controller`, which runs the script of its bootstrap again in the controller's instance, at the new version, and gives the controller 5 minutes to answer. The script repairs an install that was cut short, at the version it was given. `dpkg --configure -a` sets up packages that are only unpacked, and one that is half installed, as a full disk can leave it, is installed again, since the script names `linstor-controller` and `linstor-common` at their exact version. Only where apt refuses that, for a package that lacks a dependency, does `apt-get install --fix-broken` run first. It may remove nothing, and both packages are pinned to the version, since apt would take the newest and LINSTOR's database doesn't go back. An install that fails ends the step with apt's and dpkg's last lines, `failed to write (Disk quota exceeded)` among them for a full disk. A version that `packages.linbit.com` lacks fails it with `packages.linbit.com has no linstor-controller 1.36.0`. No member has rebooted then and the old controller runs on, so the update is resumed once the repository has the version. An instance that is stopped fails it before the script runs, `linstor-controller isn't running. Start it with incus start <remote>:linstor-controller, then resume the operation`, and on a member that is `Evacuated`, where Incus starts none, with `incus cluster restore <remote>:<member>` in place of the start.

Of several controllers in `storage.linstor.controller_connection` the update judges the one that answers first.

**The members it reboots** are the update's, those that don't run the target, and three more kinds that do:

- **One whose staged satellite is from an older release than the one the update stages,** the target or a newer one that another member staged a satellite of another version from. It got the release without this update, as from `virga incusos reboot` after `--stage-only`. Left out it would stay on the old satellite, with the controller on the new version.
- **One whose staged satellite is of another version than the controller's.** An update that was abandoned before the controller's upgrade leaves it so. Its satellite may still run at the controller's old version and be `ONLINE`, and is at `VERSION_MISMATCH` once the controller is upgraded. While the controller's version isn't known this isn't judged. Where the controller is the newer one, the next update stops at entry 2 unless a newer release brings a satellite as new. So the reason ends `, and it can't go back`, and the way on is `The next update does that once a release has the satellite 1.37.0 or a newer one`.
- **One whose satellite is at `VERSION_MISMATCH`,** as an update that was abandoned after the upgrade can leave it. The new update then reboots that member alone.

Whether the satellite of the newer release is of another LINSTOR version is known only once it is staged, so a member of the first kind can be rebooted for one of the same version. That happens to it once, since it has the release's satellite from then on. A newer satellite that another member staged already tells its version, so one of the same version reboots no other member.

**When it can't tell** whether a member that runs the target is of one of these kinds, the gate `whether each member has to reboot is known` refuses the update, section 6.2:

- **The controller's lists weren't read.** The gate says why once for all members, then how to start a controller that is stopped. An update planned without them is refused at once, since its order among the members stays unknown.
- **The member's satellite is away,** neither `ONLINE` nor at `VERSION_MISMATCH`: `whether node-2 has to reboot for its satellite isn't known, it is OFFLINE. Bring the satellite back`. A satellite of another version than the controller's reads `OFFLINE` for up to 10 seconds at a time, so the gate gives it as long. At `VERSION_MISMATCH` the refusal says that its member has to reboot, and a new update reboots it. At `ONLINE` the update goes on.
- **LINSTOR doesn't list the member:** `LINSTOR has no node node-2. Register it with linstor node create node-2 <address>`. The address is the member's first IP address, at which a join registers it, and is left out while none is known.
- **What the member has staged wasn't read,** since that can be the satellite of an older release.

An update that has something to do has gates that give such a reason too. `LINSTOR is in sync` has it for the lists and for a satellite that is away, `incus-linstor is pinned on every member` for what is staged. While one of them has every reason, that one is refused and this gate isn't judged. `LINSTOR is in sync for <member>'s reboot` isn't judged either while `LINSTOR is in sync` is refused, so a reason is given once, however many members are rolled. Where the reasons aren't all one gate's, as with a satellite that is away beside a member that LINSTOR doesn't list, this gate is refused with all of them, and the other one with its own again. At `VERSION_MISMATCH` a satellite counts as in sync, so then this gate alone keeps the update from leaving its member behind.

**At its end** the module is asked of every member again, for the postcondition `no member is left to reboot`, section 6.2. It fails while a member is of one of the kinds above, even with its satellite `ONLINE`, and while the module can't tell, as of a satellite that is away. A newer OS release that a member staged by itself after its reboot is no reason, since its satellite is pinned and stays the one of the update. Neither is a satellite of a newer release than the target when it is of the same version, as when a release came out between two members' satellites.

**The order among members:** those with LINSTOR storage come first, the controller's member last among them, then the diskless ones. A diskless member needs its peers on the controller's version to attach its volumes again. While the controller's lists weren't read the module can't tell this order, and the update's gate on it isn't judged, section 6.2.

**For each member's reboot,** in the roll and in `virga incusos reboot`, these gates, of which a resume has the first alone and a roll the first two:

| Gate | Refuses when |
|---|---|
| `the sizes of <member>'s volumes were read` | `SizesRead` fails on a volume with a replica on that member, on the model the plan was made from. |
| `LINSTOR is in sync for <member>'s reboot`, within 10 seconds | `Synced` fails. In an update it then waits on `LINSTOR is in sync`, which asks the same, and isn't judged. A resume can find any member of a roll on its way back, which the waits below judge. |
| `<member> starts the controller's satellite` | the member has another version staged than the controller's, which the controller would refuse once it runs: `node-2 has satellite 1.36.0 staged while the controller is 1.35.3. Bring the controller to 1.36.0`. The older of the two is the one to change. Or it has none staged, or that wasn't read. A roll brings both to one version before its first reboot. |

The first refuses per volume, as a power-off's does: `the size of <volume> wasn't read, no container runs on node-2 or node-4. Start any container on one of them`. Where a satellite is at `VERSION_MISMATCH` it asks for a container whose disks aren't on LINSTOR, as under the checks above.

Before the member is evacuated:

1. A wait `LINSTOR is in sync before <member> reboots` for `Synced` and `StagedMatchesController`, 15 minutes. A member that staged another version ends it at once.
2. `keep the size of <member>'s volumes that grew`: clear the exact size of each volume with a replica on the member that grew past it, as a power-off does, below, so the replica attaches at the size it grew to. It takes those that grew by the plan's model and those that grew by the newest one, since a size that was read for the plan may not be read again right before the evacuation. One whose exact size is cleared already, as by the step of another member of the roll, is left out.
3. Only for the member that the controller's instance runs on: `note what runs on <member>`, the list that entry 8 goes by, below.

After its reboot:

4. Only for the member that the controller's instance runs on: `readmit <member>`, section 6.2, and `start LINSTOR's controller on <member>`. Nothing starts on a member that is `Evacuated`, and Virga can't put a step between two starts of an ordinary restore, so the apps would start before there is a controller to give them their disks. The readmission makes the member `Online` and starts nothing itself. Once the controller runs, Incus finds its LINSTOR pool again and starts what ran on the member, section 15.2, so the apps can be up before the restore of entry 8.
5. A wait `<member>'s satellite is back` for `SatelliteOnline`, 5 minutes.
6. A wait `<member> has its storage pools`, 5 minutes.
7. A wait `<member> can be restored`, 15 minutes, with the remedy below.
8. The member's restore, and then, only for the member that the controller's instance runs on, `start what stopped on <member>`, below.
9. A wait `LINSTOR is in sync with <member> back` for `Synced`, 15 minutes, with the same remedy.

**What the evacuation does with the apps.** No app can start on a member whose satellite is on another version than the controller's, since LINSTOR gives no device there. So a member that evacuates while another member's satellite isn't `ONLINE` does so in mode `stop`: its instances stop in place and nothing moves. That is every member but the last one when the update changes LINSTOR's version, and none when it doesn't. The plan says so of each member when the version is known, above. It goes by the members that reboot later, since those before it run the controller's version by then. So an update that finds the controller upgraded already, as after one that was abandoned, says the same. The apps of such a member are down for as long as its reboot takes. The mode is `stop` too when the controller's lists weren't read, and when the controller's own instance would move with the others.

**`cluster.evacuate=stop` on the controller's instance** has it stop last, while the others move before it. That isn't free: an instance with data on a local pool is copied to another member and back, which can take longer than the reboot it is spared. So where the controller's move is why a member stops everything, a note says what the others would do instead: how many would move with nothing to copy, and how many with a copy each way, those named with their pools. `cluster.evacuate=stop` on those keeps them on the member too.

**When a member is restored** goes by whether its apps are down:

- **While its apps run on other members** the wait `<member> can be restored` is for `Synced`. Nothing is down, so moving them back can wait.
- **While an instance that ran on it is stopped there** it is for less, since every wait before the restore is time the apps are down: the satellite is `ONLINE` and each replica on the member can be used. What still syncs doesn't hold the restore back, DRBD reads that from the peer, and `Synced` is waited for after the restore.
- **A replica can be used** when it is up to date or reaches one that is, and when it and the replicas it reaches are more than half of the resource's, the tie breaker counted, and more than half of those with a disk. DRBD opens no replica without a quorum, so a restore before that fails to start the app. A restore that failed can lose that the app ran, and the next one then leaves it stopped, section 15.2.
- **A restore isn't started on a tie,** which is exactly half of the replicas with a disk and the tie breaker. A tie breaker keeps a quorum and doesn't give one, and a member that has just booted has none. It takes a second lost member to get there, or a link that is down between the member and the one with the other copy, so an ordinary reboot isn't held back.

**An app that fails in Incus's own start is started again.** On the controller's member Incus starts what ran there before Virga's restore, entry 4. An app whose container ends during such a start is recorded as stopped, section 15.2, and the restore leaves it. So Virga goes by a list of its own.

- **The list** has the instances that run on the member before its evacuation, by the run's newest model, without the controller's own. Only the wait `every member but <member> is online` is between the two. It is kept, section 5.5, in place of any that an abandoned reboot left, and removed once each of them runs again or is gone. A resume makes it anew until the evacuation has begun, and goes by it from then on. When the instances weren't read the step fails, with nothing evacuated.
- **An instance that is in `Error` is read again,** by itself, before the list is kept. Incus lists all that is on a member in `Error` while the member it was asked through can't connect to that one, whether it runs or not, and passes a read of one instance on to its member. One that runs goes into the list, one that is stopped, gone or on another member by then doesn't. One that can't be read fails the step, which names it and why, `what Incus lists in Error on node-1 wasn't read: default/app: ...`, with nothing evacuated. One that its own member has in `Error` doesn't hold the reboot up, which may be what cures it. It isn't in the list, and the step says so, `running on node-1: default/web, not known whether they run: default/app`.
- **Each one that doesn't run is started,** all at once, on the member it is on by then, and the step says so, `started: default/app, it didn't run`. One that runs isn't touched, on this member or on another.
- **It counts as running once two looks in a row, 10 seconds apart, find it so,** with no start between them. An app can end again right after its start, as one whose database isn't up yet, and Incus lists one as `Running` too while it cleans up after one that ended, section 15.2. A start that fails or doesn't last is tried again every 10 seconds within a minute, since Incus may be trying the app at that very time. After the minute nothing is started any more and the app is only looked at, so one that the last start or Incus itself brought up still counts. It fails at the first look after the minute that doesn't find it running: with what Incus said to the last start, with `default/app: it was started and stopped again`, or with `default/app: it stopped again` where Virga had nothing to start. A look after the minute that gets no answer fails it too, with the read's own error.
- **A start that hangs takes longer than the minute.** One that Incus accepted and doesn't end is waited for up to 10 minutes.
- **One that fails keeps none of the others down.** The step then fails, names each app that didn't start with what Incus said, and leaves the list. A resume starts what is left, also when its earlier run finished the restore. It fails again while an app doesn't start, also for one that the plan's model has as stopped, which `what ran on <member> runs again` passes over. No wait on the controller comes before the step on such a resume, so the failure says how to start a controller that gave no lists, as the waits do, below.
- **One that is gone** is left alone, `left alone: default/app, it is gone`.
- **An app that someone stops by hand during the reboot is started again.** Virga goes by what ran before the evacuation, as Incus's restore does for what the evacuation stopped. Incus itself leaves an app that was stopped by hand, and Virga can't tell it from one whose start failed, since Incus records both as stopped.
- **Neither step has a `Done`.** The apps can run before the start as after it, so the record decides whether it ran. A command or a person that carries the reboot out does both steps, and Virga keeps no list then, section 5.6.

**The remedy** of the waits 7 and 9, `re-attach the replicas that are behind`, runs after 5 minutes without a change. It deactivates and activates, in LINSTOR, a replica whose disk is behind and that nothing uses.

- **A sync that stands still is no reason to leave a replica out.** On a real cluster with DRBD 9.3.5 one stood at 0.04% for over ten minutes after its member's reboot, paused with one peer and silent with the other, and this brought it in sync. A sync that advances never gets that far, since the report has the percentage of each disk that syncs, also while the wait `<member> can be restored` asks for less than `Synced`.
- **A replica that syncs with a disk that has no percentage is left out,** since the report can't show whether it advances. One whose sync DRBD has paused is taken with or without one.
- **The peers that stay have to be enough without it.** There has to be a group of them that are all connected to each other and that keeps both the data and the quorum. Every group is looked at, which matters from five replicas on. In it:
  - One is up to date. A replica without a disk never counts as that.
  - They are more than half of the resource's replicas, the tie breaker counted.
  - They are more than half of the replicas with a disk, which are the ones DRBD counts. Exactly half of those is enough together with more than half of the replicas without a disk. Such a tie is enough here and not for a restore, since the quorum is there already and the tie breaker keeps it.
  - Every peer that is in use is one of them, so no app loses its quorum. So is every peer whose satellite doesn't say whether it is in use.
  - None is being deleted. Such a peer still counts among all the replicas.

  With `place_count` 2 and a tie breaker two of three stay. A volume of two copies without a tie breaker is never re-attached.
- **A peer whose satellite is still on the old version gives no disk state,** so it doesn't count as up to date. In an update that changes LINSTOR's version and with `place_count` 2, nothing is re-attached until the member with the other copy has rebooted, and the wait runs out on a replica that stays behind.
- **At most one replica of a resource in a pass,** and a remedy that fixed something doesn't run again in its wait, section 5.6. The second of two that are behind gets its turn in the next wait with the remedy, or on a resume. The wait `<member> can be restored` takes the member's own replica first, since that is the one its restore needs. Where that one can't be taken, and in the wait after the restore, it is the first by the node's name.
- **It activates whatever the deactivation answered,** after an interrupt too, so no replica is left down. A deactivation that was sent and got no answer counts as a fix, section 5.6.
- **The pass goes on to the next resource** when the deactivation was taken or got no answer, and the activation worked. A request without an answer can take 30 seconds, so after one each further resource is read anew from the controller, and its replica is taken only when it still can be. When the lists can't be read the pass ends, and the run's log says why.
- **An activation that failed ends the pass and fails the wait,** since the replica may be down. The failure has the `linstor resource activate` to run by hand. A deactivation that LINSTOR refused ends the pass and fails the wait too, also when the activation worked.
- **A deactivation that couldn't be dialed ends the pass,** with the replica as it was. Where the activation couldn't be dialed either, the wait goes on too, and the run's log says that nothing was sent. When the pass re-attached no replica before that one, it counts as no fix, and the remedy gets another turn after the next 5 minutes without a change.

**The waits say how to go on when they fail.** Where the controller gave no answer or no lists, they say how to start one that is stopped, `If LINSTOR's controller runs in an instance that is stopped, start it with incus start, or on a member that is Evacuated with incus cluster restore <remote>:<member>, and resume the operation`. Those between the reboot and the restore name `incus cluster restore <remote>:<member>` for what can't wait.

#### Its part in powering off and on

The module names the controller's instance as infrastructure whenever it knows it, so a power-off leaves it running and a power-on waits for it, section 6.3. It adds nothing else on a cluster whose `storage.linstor.controller_connection` is unset, and nothing to a resume once a member's power-off began, since the controller may be off by then.

**In a power-off,** after the cluster module's gates:

| Gate | Refuses when |
|---|---|
| `LINSTOR's controller is known`, within 10 seconds | it isn't known which instance the controller runs in, `instance_unread`. The plan would stop it as an app. When Incus gives no state of an instance that may be it, the refusal goes on `Delete it if it is broken for good and start the power-off again`, and on a resume `Delete it if it is broken for good` before how the operation goes on. It refuses at once when the instance is known now and the plan doesn't leave it running, since the plan was made before that. |
| `no infrastructure has a volume on LINSTOR` | an instance that a module names as infrastructure has a volume in a pool of the driver `linstor`: `default/ovn-central is infrastructure and has a volume in the LINSTOR pool remote. Move it to a local pool first`. A power-off leaves it running, so the wait for `Idle` below could never hold. Or the pools weren't read, so which are on LINSTOR isn't known. Where no instance refuses it while the gate above can't tell which one the controller runs in, it isn't judged and waits on that gate. |
| `LINSTOR is in sync`, within 10 seconds | `Synced` fails. The time is for a satellite that connects anew, and on a resume for a controller that does. |
| `every member starts the controller's satellite` | `ControllerAnswers` fails, since each member boots what it staged. This gate has no time and refuses at once, since a member that staged another version doesn't change it by itself. |
| `whether each replica is in use is known`, within 10 seconds | `UseKnown` fails. The wait for `Idle` below could never hold, so this refuses while the apps still run. |
| `the size of every exact volume was read` | `SizesRead` fails on the model the plan was made from, a resume's recorded one too. On a resume the containers have stopped, and none may be left to read a size through. A container started since doesn't change the record, so the refusal then ends in `Abandon this operation and start the power-off again`. |
| `no volume grew since this was planned` | a volume grew that the plan doesn't clear: `containers/incus-volume-app grew since this was planned. Start the power-off again`, on a resume `Abandon this operation and start the power-off again`. The plan stays the one made from the first model, while the gates can hold on a later one, section 5.6. Or the controller's lists weren't read. |

**The refusals say how to go on.** The apps still run on a first run, so the report is enough there. Only where the controller's lists weren't read does `LINSTOR is in sync` go on `If LINSTOR's controller runs in an instance that is stopped, start it with incus start and start the power-off again`. On a resume the apps may be stopped:

- **Where the controller's lists weren't read,** `LINSTOR is in sync` ends in `Abandon this operation and run virga cluster poweron`. The power-off may have stopped the controller as an app, and the power-on says how to start it.
- **Any other refusal** ends in `See to what the report names and resume the operation. If the apps have to run before that, abandon it and start those that are stopped with incus start`. It doesn't name the power-on, which starts no app before LINSTOR is in sync either. Where LINSTOR isn't in sync, only the gate of that name says it.
- **The two gates on the sizes,** and the one on the controller when its instance is known now, end in `Abandon this operation and start the power-off again`, since the plan can't change any more.

1. While every app still runs, `clear the exact size of <volume>` for each volume that had grown in the model the plan was made from, by name. It deletes `DrbdOptions/ExactSize` from the volume's resource definition, with `PUT /v1/resource-definitions/<name>` on the controller. Done once the definition has no exact size or is gone, by lists that were read.
2. After the apps have stopped, a wait `LINSTOR is in sync` for `Synced`, 5 minutes, and a wait `no replica is in use` for `Idle`, 2 minutes. Each says how to go on when it fails. The first: `The apps are stopped. LINSTOR has to be in sync before a member goes off and before an app starts again. See to what the report names and resume the operation`. The second: `Stop what still uses them or see to the satellite the report names, and resume the operation. Once it is abandoned, virga cluster poweron starts the apps again when LINSTOR is in sync`. Where the controller's lists weren't read, both say `The apps are stopped. Abandon this operation and run virga cluster poweron`.

A note says so when no instance shows the controller's address: `no instance of this cluster shows the address of LINSTOR's controller, 10.0.0.5. If one runs it all the same, it is stopped as an app unless a module names it as infrastructure`. When that happens the first wait after the stops fails, and on a resume the gate `LINSTOR is in sync` refuses before it. Both say to abandon the operation and run the power-on. A module of the repository that names the instance as infrastructure keeps it running, section 6.3.

Of several controllers in `storage.linstor.controller_connection` only the one that answers is left running. Others that run in instances are apps, which the power-off stops and the power-on starts.

- **The clear comes before the first stop,** since a stop can already bring the old size back. When an app stops on a member without a disk of its volume, Incus deletes the diskless replica there, and LINSTOR rewrites the configuration of its peers. With the exact size still set DRBD then takes the device back to it on every member, under an instance that has it open too, and nothing is refused.
- **A volume that comes up again with its exact size** has its old size after every member was off. When one member alone restarts, that member attaches at the old size, goes `Inconsistent` and its connection goes `StandAlone`.
- **With the exact size cleared** the replicas stay connected and `UpToDate`, and the device keeps its size through the power-off and the power-on.
- **The exact size isn't set again.** LINSTOR takes it only before a replica is deployed. Incus's driver leaves a definition without it as well: it deletes the property when it resizes a volume, `resizeVolume` in `internal/server/storage/drivers/driver_linstor_utils.go` at 7.8.0.
- **A clear that fails** fails while every app runs, and a resume goes on with it.
- **A virtual machine's two volumes** are in one definition, so one step clears both.

**In a power-on,** once the infrastructure is running and before the first app starts: a wait `every member's satellite is online` for `SatelliteOnline` of every member, 5 minutes, then a wait `LINSTOR is in sync` for `Synced`, 15 minutes. No app starts before both hold, so a controller that was stopped as an app has to be started by hand. When either wait fails while the controller's lists weren't read, it says how to go on: `If LINSTOR's controller runs in an instance that is stopped, start it with incus start and resume the operation`. After any other report it says `No app was started. LINSTOR has to be in sync first. See to what the report names and resume the operation. incus start starts an app that can't wait`, without its first sentence once an earlier run began to start apps.

#### Its part in bootstrap, join and remove

With the section in the topology, every node's seeds name the application `incus-linstor`, section 5.4, and bootstrap and join make each node a LINSTOR satellite before it joins the cluster. Bootstrap brings the controller up in between, once there is a cluster for it to run on.

**In bootstrap,** once the cluster is formed and has the cluster module's pools, for the founder:

| Gate | Refuses when |
|---|---|
| `the linstor section` | the section is one Virga can't create, above. The part has no other gate and no entry then. |
| `every node runs incus-linstor` | a node has no satellite staged, or its application wasn't read. The refusal says how a node gets the application: `POST /1.0/applications` on its IncusOS API, or an image `virga incusos media` builds for this topology. |
| `one satellite version` | the nodes have different satellites staged. The refusal has each node's version. |
| `LINSTOR lists no old storage pool on <founder>` | as a join's gate of that name, below. It can refuse a second bootstrap of a formed cluster. A first one passes it, before there is a controller, and so does its resume once the founder has the pool. |
| the drive rule of section 6.3, for each of the founder's drives of the section | a drive boots the node or belongs to another pool |

1. The founder's storage, section 6.2: `create pool <os_pool> on <founder>` and `create volume <os_pool>/linstor on <founder>`, each done as the table there says.
2. `enable <founder>'s satellite`: read the node's LINSTOR service, `GET /1.0/services/linstor` on its IncusOS API, and send it back by `PUT` switched on, every other field as the node gave it. A service that is on already is left alone, since IncusOS answers any `PUT` by stopping a running satellite and taking its DRBD devices down. Done once the service is switched on, whether or not the satellite runs yet.
3. `pin <founder>'s incus-linstor`: read the application, `GET /1.0/applications/incus-linstor` on the same API, and send its config back by `PUT` with `pin_current_versions` set, every other field as the node gave it. One that is pinned is left alone. A pinned application is skipped by a check for updates, so no check takes the satellite off the controller's version. Done once the application is pinned.
4. The controller, through the hook below.
5. A wait, `the controller answers`, for `ControllerAnswers` within 5 minutes.
6. `register <founder> in LINSTOR`: `POST /v1/nodes` on the controller, a node of type `SATELLITE` under the member's name with one interface `default`, at the first of the node's IP addresses, port 3366, unencrypted. Done once LINSTOR lists a node of that name at one of the node's IP addresses.
7. A wait, `<founder>'s satellite is online`, for `SatelliteOnline` within 2 minutes. When it runs out on a satellite that is `OFFLINE`, which may not have started, it says so: `The satellite may not run. GET /1.0/debug/log?unit=linstor-satellite on node-1's IncusOS API has its journal`.
8. `create LINSTOR's storage pool on <founder>`: the storage pool `<storage_pool>` of the kind `ZFS_THIN` on the dataset `<os_pool>/linstor`. Done once LINSTOR lists a storage pool of that name on the node, whatever its kind or its dataset. So a node rebuilt under its old name at its old address is taken as registered, with the storage pool LINSTOR listed for it before, where the gate `LINSTOR lists no old storage pool on <node>` doesn't refuse it first, below.
9. `create the Incus pool <pool>`: a pool of the driver `linstor` on the storage pool `<storage_pool>`, `linstor.resource_group.storage_pool`, with the section's `place_count` as `linstor.resource_group.place_count`. Done once the pool is `Created` on the founder.

Bootstrap gets one more postcondition, `every member's satellite is online`.

**In a join,** a bootstrap's joins included, before the node's own storage and the join:

| Gate | Refuses when |
|---|---|
| `the linstor section, for <node>` | as bootstrap's |
| `<node>'s satellite is the controller's version` | the node has another version staged than the controller's, or none, or either of the two wasn't read, `the controller wasn't read: <reason>`. It holds while `storage.linstor.controller_connection` is unset, as it is before a bootstrap brings a controller. The refusal of another version has both versions and the way out: `node-3 has satellite 1.35.3 staged while the controller is 1.36.0. The join needs node-3 to have 1.36.0 staged`. Of a node with the newer one it goes on `, or the controller upgraded to 1.36.0`. It offers no older controller, since LINSTOR's database goes back only from a copy. The first such gate of a plan has why the controller gave no answer or no lists beside any reason of the node's, since the others wait on it. |
| `LINSTOR lists no old storage pool on <node>` | LINSTOR lists the storage pool `<storage_pool>` on the node, and the node's IncusOS has no pool `<os_pool>`. The refusal names the ways out, below. In order: it holds while `storage.linstor.controller_connection` is unset, as the gate above does. It refuses a node that wasn't read or isn't ready yet, with the reason. It holds for a node that has the pool, whatever LINSTOR lists. For any other, a diskless one too, it refuses when the controller's lists weren't read, with the reason, and then goes by what they have. |
| `the pool <pool> can place on <node>` | LINSTOR's resource group of the Incus pool places on storage pools and `<storage_pool>` isn't one of them. The refusal says how to name it, below. It holds for a group without such a list, and for a pool the model has no `places_on` of, as before a bootstrap creates it. While the controller's lists weren't read it refuses, with the reason, on a resume too. It also refuses what the next gate does. A diskless node has the next one in its place. |
| `the pool <pool> has a source for <node>`, for a diskless node | the `source` that the join would answer, below, may not be the pool's resource group, which Incus refuses. Either the group isn't known, since Incus gave no config of its pools: `the resource group of the pool remote isn't known, what Incus has in the LINSTOR pool wasn't read: <why>`. Or a resume's plan has another one than the pool has: `the plan joins node-3 with the source remote for the pool remote, but the pool's resource group is lab now, so Incus would refuse the join. Abandon the operation and run it again. The new plan has the right group`. It holds once the node is a member, and where Incus has no pool on LINSTOR yet. Of a bootstrap's joins the first one's gate on the pool has the reason, and the others wait on it |
| the drive rule, for each of the node's drives of the section | as bootstrap's |

Then steps 1, 2, 3, 6, 7 and 8 above, for the node. For the join itself the module answers the Incus pool's `source` on the member, the name of its resource group in LINSTOR: the pool's `linstor.resource_group.name`, which Incus sets to the pool's own name when it creates a pool without one, and the pool's own name where Incus has no such pool yet, as before a bootstrap creates it. Incus gives the joining member the cluster's config of the pool, and refuses a `source` that differs from that group. Incus takes a join that doesn't answer it too, and the member then has no `source` for the pool.

- **The satellite is online before the join,** since Incus mounts its pools as a node joins, and the driver's mount fails unless LINSTOR has a node of the member's name that is `ONLINE`. Incus registers no satellite itself.
- **The storage pool waits for `ONLINE` too.** The satellite listens 2 to 4 seconds after its service is switched on, and LINSTOR takes the registration before that. It refuses a storage pool until the satellite is `ONLINE`, with `The satellite does not support the device provider ZFS`.
- **IncusOS makes the volume `linstor` with encryption off,** as every volume of the use `linstor`, while a pool's other volumes have the pool's encryption. Its source gives the reason that LINSTOR doesn't support encryption, `incus-osd/internal/rest/api_system_storage.go` at `f64ffc4`. No node's dataset was looked at.
- **`ZFS_THIN` and not `ZFS`,** which reserves a volume's whole size. On a 4 GiB drive it refused a volume of Incus's default size, 10 GiB, with `Not enough available nodes`.
- **A diskless node** has no drive gate, no storage steps and no storage pool. It is switched on, registered and waited for like the others, and has the pool's `source`.
- **A node that LINSTOR lists already** is registered when its address there is one of the node's own. At any other address the step fails, and a resume fails with it until the entry is gone: `LINSTOR lists node-3 at 10.0.0.13, not at 10.0.0.23. If that is a node that is gone, remove it with linstor node lost node-3 and resume the operation`. LINSTOR takes a node by its IP address, so a node whose address in the topology is a name is registered at the first address the name has where Virga runs.
- **A node without the pool that LINSTOR lists,** a rebuilt one or a member whose pool IncusOS couldn't load at boot, would get a new, empty dataset where LINSTOR still lists the storage pool and the replicas it had. What LINSTOR does with those isn't verified, and the bad case is a replica that looks healthy and isn't. The gate `LINSTOR lists no old storage pool on <node>` refuses it, for the founder as for a joining node: `LINSTOR lists the storage pool linstor on node-3, and node-3 has no IncusOS pool linstor. For data that exists nowhere else, import the old pool with its key, POST /1.0/system/storage/:import-pool, and run this again. Otherwise remove LINSTOR's entry and its replicas there with linstor node lost node-3 on the controller, and run this again, with --wipe node-3:<drive> for a drive that still holds the old pool`. An import that fails, on a wrong key for one, may cost a member whose pool couldn't be loaded the key it has stored for it, as read in IncusOS's code and not tried, section 15.2. A node that is diskless in the topology isn't offered the wipe. The gate looks at LINSTOR's storage pool `<storage_pool>` alone, so a node that LINSTOR lists with a storage pool of another name, one made by hand, passes. A new node passes too, since LINSTOR lists no storage pool on it. Once `storage.linstor.controller_connection` is set, it passes only when the lists were read. A node that has its pool from the run being resumed passes whether they were read or not.
- **A pool that places on other storage pools** than `<storage_pool>` would never have anything placed on the one a join makes. The gate `the pool <pool> can place on <node>` refuses it: `the pool remote places on LINSTOR's storage pool fast, and a join gives node-3 one named linstor, which remote would never place on. Name it in the linstor section, storage_pool: fast, with os_pool for the IncusOS pool it is on`. Of several storage pools it says to name one of them, and gives the first. The gate `LINSTOR lists no old storage pool on <node>` passes a node whose old storage pool has another name than the section's.
- **The gate can't see a controller that comes later.** It is checked before any step, so it holds for a run that starts with `storage.linstor.controller_connection` unset, a first bootstrap with its joins or a join. If the controller that comes then has a kept database, the nodes it lists at their addresses are taken as registered, with their storage pools, on new datasets. A resume refuses only those that have no pool `<os_pool>` yet. So remove the entries of a kept database by hand, `linstor node lost <node>` for each node, before Incus is pointed at its controller.
- **A rebuilt node joins by hand** with `virga cluster remove <node>` while the lost one is down, the reinstall, and `linstor node lost <node>` on the controller.
  Then comes `virga cluster join <node>`, with `--wipe <node>:<drive>` for each drive that still holds an old pool, the cluster module's and linstor's alike, section 6.3. A node reinstalled before its old member was removed is powered off for `virga cluster remove`, which refuses a member that answers. This way wasn't run on a cluster. It rests on LINSTOR taking the node in `linstor node lost`, and the gate that stops a join which skips that step rests on LINSTOR still listing the storage pool of a node it can't reach.
- **A join while `storage.linstor.controller_connection` is unset** passes its gates and fails at `register <node> in LINSTOR`, at once and with the words of bootstrap's wait below: set the key to the address of a controller of the version the node has staged, and resume the operation. By then the node has its IncusOS pool and volume for LINSTOR, unless it is diskless, and its service is switched on, which the resume finds done.
- **A bootstrap resumed with the key set while no controller answers** is refused on a cluster of several nodes, by the gate `<node>'s satellite is the controller's version` of the first node that joins, one that has joined already too, and the other nodes' aren't judged. The wait for the controller isn't reached, so get the controller to answer first. One that gives its version and no lists is refused by `the pool <pool> can place on <node>`. A cluster of one node has no join, and its resume waits for the controller once the founder has its IncusOS pool.
- **A join that is given up after the registration** leaves the node in LINSTOR, and no operation takes it out. `linstor node lost <node>` does, by hand.
- **The Incus pool is made while the founder is the only member,** and each join brings it to one more. A section added to the topology of a cluster that has its members already doesn't get there: a second bootstrap fails at `create the Incus pool <pool>`, since Incus wants the pool defined on every member first. Phase 12b takes this up, section 14.

**The controller** is your module's to bring, since where it runs is yours to decide. The module implements `linstor.ControllerHost`, and its entries come after the founder's satellite is switched on:

```go
// package linstor
type ControllerHost interface {
	Controller(p *plan.Plan, c *model.Cluster, a cluster.BootstrapArgs)
}
```

- **What it has to reach** is a `storage.linstor.controller_connection` that names a controller of the satellites' version. `linstor.Version(c)` is that version, the one every node has staged, and once there are members every member. The wait after the hook checks both.
- **The founder is the only member there is** when the entries run, and `a.Founder` names it. An instance for the controller can be placed on it alone, on a pool the cluster module made and on a network that later joins don't have to answer for, section 6.3. Phase 12b takes up code that creates the controller only once every member is there, section 14.
- **Bootstrap is the one operation with this hook.** The module takes part in it through linstor's part, section 6.1, so in `examples/cluster-linstor` the help of `virga cluster bootstrap` names the repository's own module, and `clustered`'s key has its code.
- **Where no module implements it,** the wait runs out while the key is unset, and says what to do: `storage.linstor.controller_connection is unset. Set it to the address of a controller of version 1.35.3, incus config set <remote>: storage.linstor.controller_connection=http://<address>:3370, and resume the operation`. A controller brought by hand goes the same way.
- **A controller of another version** ends the wait at once, since waiting doesn't change it.

The example's module makes the controller's instance and points Incus at it by applying the repository's tofu code in part, `tofu.Entries` with targets, section 6.6, and installs the package with a script in between, section 7.3.

**In remove,** at contract depth, with phase 13c, section 14:

| Hook | What linstor adds |
|---|---|
| remove gates | the member's satellite isn't `ONLINE`. LINSTOR only loses a node it can't reach. |
| remove | mark the node lost in LINSTOR, done when LINSTOR doesn't list it |
| remove postconditions | LINSTOR no longer lists the node |

- **The part is planned whenever the topology has the linstor section,** whatever LINSTOR has of the member.
- **A node of the topology that isn't a member can be removed too.** `virga cluster remove <node>` then clears what LINSTOR still lists of it, as after a join that was given up.
- **A controller that gives no lists doesn't hold up the removal,** since it may have been lost with the member and can be made elsewhere only once the member is gone. The removal then goes on without linstor's part, and a note says to run the same command again once a controller answers.
- **The replicas don't come back by themselves.** After `linstor node lost` a volume stays below its place count until `linstor resource-group adjust <group>`, seen on a rehearsal. Virga names that command, with the group of each Incus pool that has such a volume, and doesn't run it. The removal names it, and so does the join of the node after it, since a place count of all the nodes has room only then. `Synced` doesn't show the gap: it holds with one replica left.

### 6.5 ovn

The part in removing a node is at contract depth and comes with phase 13d, section 14.

The ovn module reads the cluster's OVN, judges it, names its centrals as infrastructure, and takes OVN through a join, a member's reboot, an OS update, a power-off and a power-on.

A repository that uses OVN lists `ovn.Module{}` with incusos and cluster, whose parts it reads. `examples/cluster-ovn` is one. The module has no section in the topology, since the cluster says all it needs: its centrals are the ones `network.ovn.northbound_connection` names. A lost node can't take that key with it. While it is unset the module adds nothing to any operation.

#### What runs where

- **A chassis runs on every member.** IncusOS has it as its OVN service, `PUT /1.0/services/ovn`, which starts Open vSwitch and `ovn-controller`. The service needs the addresses of the southbound database.
- **A central is an instance of yours,** with the northbound and the southbound database and `ovn-northd` in it. IncusOS runs none itself. Where the centrals run and what installs them is your repository's to decide.
- **Three centrals on three members** is what the module is made for. Each database is a raft of its own, and it takes writes while most of its servers are up. With three, one member can be down.
- **Each database has to be a raft,** that of a single central too. A standalone one has no `cluster/status`, so it reads as unread, and every power-off, reboot and update is refused.

OVN comes up in this order, once every member has joined:

1. The centrals' instances, with OVN's packages in them.
2. Each member's OVN service, with the southbound addresses of the centrals.
3. `network.ovn.northbound_connection`. Incus connects each member to its own Open vSwitch when the key is set, and refuses the key while a member has none: `Failed to connect to OVS`.
4. The uplink and the networks on it.

That is the layer `platform` and no part of a bootstrap, since no join needs OVN. The module brings the second step, for a module of your repository to put between its own:

```go
// package ovn
// ServiceEntries adds a step for each member of c that switches its OVN service on, with the southbound database that southbound gives once the first of them runs.
func ServiceEntries(p *plan.Plan, c *model.Cluster, southbound func(ctx context.Context, a *plan.Action) (string, error))
```

- **Each step is** `enable <member>'s OVN service`: read the service, `GET /1.0/services/ovn` on the member's IncusOS API, and send it back by `PUT` switched on with that database, every other field as the member gave it. A tunnel address and a protocol that are unset stay so. IncusOS then takes the address of the interface with the role `cluster`, and Geneve.
- **A member that works is left alone,** since IncusOS answers any `PUT` with `enabled` by restarting `ovn-controller`. That is a member whose service is on with that database, which was a chassis as the plan was made, by `ChassisOn`, and whose step no earlier run of the operation began.
- **Every other member is sent the settings.** So each one is while the key is unset, the chassis weren't read or the centrals run outside the cluster, and on a resume each whose step an earlier run began, also when it finished there.
- **A `PUT` that failed leaves the settings stored,** section 15.2. The service then reads as on and may not run, and IncusOS can't switch it off again when Open vSwitch didn't start. So nothing is taken back. A resume sends the settings again, and so does a new operation, unless the member was a chassis before and its row still stands.
- **The error of a `PUT` has the status alone, and two ways on:** `PUT /1.0/services/ovn on node-1's IncusOS API was answered with the status 500, and the answer's text is left out, since it can have the settings and their TLS key. A reboot of the node starts Open vSwitch, if that is what failed. incus admin os service edit <remote>:ovn --target node-1 sends the settings by hand and shows IncusOS's reason`. For a node that isn't a member yet the command is `incus admin os service edit <remote>:ovn with a remote of node-4's own`. One that got no status says why, and quotes no answer either, section 7.4.
- **`southbound` is asked once in a run at most,** by the first step that runs. When it fails or gives no database the step fails and nothing was sent.
- **The module adds nothing to a node's seeds.** The service wants the centrals' addresses, which a virtual cluster has only once its LAN is made, and a node that joins needs the step anyway. A real node's seeds can switch the service on by `hardware.services.ovn`, section 8.1.
- **IncusOS's own control plane isn't used.** The action `ovn-initialize` of its application `incus` makes three centrals, and sets the key before it switches a service on. On a cluster that never had OVN it fails there, with the refusal above. Seen on release 202612240411, section 15.2.

#### What it observes

- The centrals, one for each address in `network.ovn.northbound_connection`: the instance that has the address, its member and the networks its NICs are on.
- Both rafts on every central, by `ovs-appctl --timeout=5 -t /run/ovn/ovnnb_db.ctl cluster/status OVN_Northbound` and the same for the southbound database, `ovnsb_db.ctl` and `OVN_Southbound`: the status, the leader and the servers' addresses.
- Every chassis the southbound database lists: its name, its host name and its tunnel addresses.
- Per node of the model: its host name, and its OVN service, whether that is on, its database, its tunnel address and protocol, and whether it has a TLS key.
- Every OVN network of every project, with its uplink, and per member that is `Online` the status Incus gives it there and whether its port to the uplink is there.

The nodes, the networks and the instances are read side by side, then the centrals and after them the chassis. Each node and each central has 30 seconds of its own. The list of the networks and every member's reads of them share one 30 seconds. What can't be read is recorded with the reason, and the rest is read all the same. Without a formed cluster the part has the nodes alone.

- **A central's instance is looked for as LINSTOR's controller is,** section 6.4: by one request over all projects, `default` before the others, from the run's earlier observation while the key is the same and the cluster lists the instance. So a central that is stopped later in a run, or whose operation is resumed, is still known.
- **An address in no instance** is a stopped central or one that runs elsewhere. Where at least one other address is found it counts as stopped, `no running instance has the address 10.0.0.103`. Where none is found and every instance that runs and may have an address showed one, the centrals run outside the cluster, `outside`.
- **An instance may have an address** when one of its expanded devices is of the type `nic`, `infiniband` or `pci`, the last for a network card that is passed through. Any other is passed over. A device of the type `usb` doesn't count, since a virtual machine with a USB token in it would then block every power-off. So a central that shows no address and has its network behind a USB adapter goes unnoticed.
- **Centrals that are all stopped read as outside the cluster** while another instance runs, unless this run or its operation's record knows their instances. Nothing tells the two apart.
- **While no instance runs nothing settles where the centrals are.** Each counts as stopped then, so `OVN is complete` refuses a power-off, a reboot and an update, also with the centrals outside. One instance that runs and shows an address settles it.
- **An instance that runs and shows none of the addresses it may have** may be a central, as a virtual machine whose addresses Incus can't tell. Where none of the addresses is found it then isn't known where the centrals run, and each has the reason `default/vm runs and shows no address, so it may have 10.0.0.101 or 10.0.0.102 or 10.0.0.103. Stop it, or have Incus see its address, as with the incus-agent in a virtual machine`. So with the centrals outside one such instance refuses a power-off, a reboot and an update until it is stopped or shows an address.
- **The commands run in the central through Incus's exec API,** over a websocket, which leaves no file on the member. Incus's own OVN client lives under `internal/` and can't be imported. Generated libovsdb bindings are for later, section 13.
- **The chassis come from one central,** the first whose southbound database has a leader, by `ovn-sbctl --no-leader-only --format=json` on its local socket. A database without a leader refuses the connection.
- **The service's TLS key is read and never kept.** IncusOS gives `tls_client_key` in clear. It reaches no model, record, log line or error, and neither does `network.ovn.client_key`, section 5.5.
- **A network's port to its uplink** is a veth Incus puts on the uplink's bridge as it starts the network, `incusovn<id>a`. The module looks for it in the bridge's `upper_devices`, `GET /1.0/networks/<parent>/state?target=<member>`. The veth is gone after a boot. Where the uplink's `parent` is no bridge there is nothing to look for, and the status alone is judged.
  - **An uplink with a `vlan`** has the port only where its `parent` filters VLANs, `vlan_filtering` in the bridge's state. Elsewhere Incus takes the VLAN's own device, which is no bridge, so there is nothing to look for either.
- **A network's status on a member and an uplink's `parent` there** come from the network's own `GET /1.0/networks/<name>?target=<member>`. In a cluster the list of all networks gives neither, with a target too, and tells only which networks there are and the status each has in the cluster.
- **A network whose creation failed on a member is started nowhere as the members boot,** nor is one whose creation isn't done. The list has them as `Errored` and `Pending`. Neither has a port to look for, and an uplink that only such networks use isn't counted among those of its bridge.

#### Checks

| Check | Holds when |
|---|---|
| `RaftComplete` | On every central both databases say `cluster member`, name a leader and list as many servers as the key has addresses. A central that wasn't read fails it with the reason. |
| `HasLeader` | Each database has a leader by the word of any one central, which can be another one for each of the two. It is what a change to OVN needs, and holds with one of three centrals down. |
| `ChassisComplete` | Every member has its OVN service on and a chassis of its host name, and no chassis is of a host that is no member: `OVN lists the chassis 3fb7e1d5-… of node-3.virga.test, which is no member. Remove it with ovn-sbctl --no-leader-only chassis-del 3fb7e1d5-… in a central`. A node that has its service on, as a join that failed leaves it, would register the chassis again, so of that one it says `OVN lists the chassis 3fb7e1d5-… of node-3.virga.test, which is no member yet and has its OVN service on. Finish its join, or switch the service off and remove the chassis with ovn-sbctl --no-leader-only chassis-del 3fb7e1d5-… in a central`. While the host name of a member isn't known no such chassis is named, since it could be that member's. |
| `ChassisOn(member)` | the first half of `ChassisComplete` for one member |
| `NetworksStarted` | On every member that is `Online` no OVN network is `Unavailable`, and each has its port to the uplink. |
| `NetworksStartedOn(member)` | the same for one member, which has to be `Online` |

- **`ovn.raft`, `ovn.chassis` and `ovn.networks`** are the checks the module lists as commands, `RaftComplete`, `ChassisComplete` and `NetworksStarted`, section 9.
- **Without a formed cluster every check fails,** as it does when what it needs wasn't read, and while `network.ovn.northbound_connection` is unset.
- **`Created` doesn't say that a network has started.** Incus starts a member's networks before its instances. After a power-off no central answers then, and the first try fails as Incus loads the network. That failure leaves no warning. Incus tries again every minute, and until a try works the status goes by whether a central answers the member:
  - **While none does it is `Unavailable`,** since Incus can't load the network. It refuses to start an instance on it then.
  - **Once one accepts the member's connection it is `Created`,** before the network has started. The member's apps start then and reach each other, and nothing on the uplink. Only the port tells that.
  - **Nothing tells whether a network without an uplink has started,** nor one whose uplink has no bridge, since neither has a port to look for. There `NetworksStarted` can hold up to a minute too early.
  - **A central that has lost its majority accepts the connection too.** So `NetworksStarted` says nothing of the databases, and a power-on and a reboot wait for `RaftComplete` too.
- **`Unknown` is fine.** It is the status of an OVN network on a member that joined after the network was made, for good.
- **A chassis is matched to its member by host name,** IncusOS's `environment.hostname`, which the service hands to OVN. So `ChassisComplete` can't tell the row of a lost node from the one of the node reinstalled under its name. The join refuses that case, below.
- **Centrals outside the cluster's instances aren't judged.** `RaftComplete`, `HasLeader` and `ChassisComplete` fail and say so. The parts below leave out what rests on the three, and a note says it: `OVN's centrals run in no instance of this cluster, 10.0.0.5, 10.0.0.6 and 10.0.0.7, so Virga doesn't judge their databases`.

#### What it refuses and what it notes

| Gate | In | Refuses when |
|---|---|---|
| `OVN's centrals are known`, within 10 seconds | a power-off, a reboot, an update | It isn't known which instance has an address of the key: several have it, Incus gives no state of one that may, or none is found and an instance shows no address, above. An instance that is broken for good never has a state, so that refusal goes on `Delete it if it is broken for good`. Or one is known now that the plan was made without, which the power-off would stop as an app. |
| `no central is on an OVN network` | as above | A central has a NIC on a network of the type `ovn`: `default/ovn-central-1 is on the OVN network apps, which only starts once the centrals answer. Move it to a network that isn't OVN's`. After a power-off neither would come up. While a `Blocked` member has the gates hold, below, a reboot and an update never ask this, since none of their waits does. |
| `OVN is complete`, within 10 seconds | as above | `RaftComplete` fails. The time is for a central that restarts. The gate holds once the model says `outside`, as a plan can be made before a search settles that. In a reboot and an update it asks for less beside a member that is `Evacuated`, whose central may be stopped until its restore: a majority of the centrals up on the other members, as the first wait of a reboot has it, below. So a reboot that was abandoned can be finished, section 6.2. Where that majority is missing and a central is known to be on the member, the refusal ends in `incus cluster restore <remote>:<member> starts the central that stopped with <member>`. A new operation doesn't know the instance of a central that stopped before it, and names its address alone. While a member is `Blocked` it holds in the two, and so do the other gates on the centrals. An update that was abandoned in its stage leaves one so, and the Incus of the member that waits for it tells nothing of what runs there. |
| `OVN keeps its majority without <member>` | a reboot, an update for each member it reboots | The centrals on the other members are less than a majority: `node-1 runs 2 of OVN's 3 centrals, and the databases take no change while it reboots. Move one to another member`. A member may have at most (n-1)/2 of n centrals, so with all three on one it ends in `Move two to other members`. Where the cluster's members together can't carry all of them that way no move helps, and it ends in `Run three centrals on three members`. That is so of four centrals on three members and of fewer than three centrals. Of the only central it says `node-1 runs OVN's only central, and the databases take no change while it reboots. Run three centrals on three members`. |
| `OVN has a leader`, within 10 seconds | a join | `HasLeader` fails, so the node couldn't become a chassis. |
| `a member has OVN's database` | a join | No other member that is `Online` has its OVN service on, so there is none to take the settings from. |
| `OVN lists no old chassis of <node>` | a join | The node's own service is off, and a chassis has its host name or the address of its tunnels. The refusal is below. It refuses too when the node's service or the chassis weren't read. |

- **Every central on the member counts as lost.** One that stays on its member, by `cluster.evacuate` or by a device that can't move, stops with it. One that the evacuation moves is down while it moves, out and back, and what the members' networks do meanwhile isn't known, section 12. So the refusal of the only central doesn't offer `cluster.evacuate=migrate`.
- **A central with a volume on LINSTOR** is refused by linstor's gate `no infrastructure has a volume on LINSTOR`, section 6.4, in a power-off. A reboot and an update have no gate for one.
- **Other infrastructure on an OVN network is noted,** in a power-off: `default/linstor-controller is infrastructure on the OVN network apps, which comes up after a power-on only once Incus has tried it again, up to a minute after the centrals run`. It works, only later.
- **Centrals outside the cluster's instances are noted,** above. In a power-off the note goes on `If one runs in an instance all the same, it is stopped as an app unless a module names it as infrastructure`.

#### Its part in powering off and on

The module names the instances of its centrals as infrastructure whenever it knows them. So a power-off leaves them running and a power-on waits for them, section 6.3.

**In a power-off** it adds the first three gates above and nothing else. A power-on starts no app before OVN is complete, so a power-off that begins without a complete OVN could leave the apps down. It adds nothing to a resume once a member's power-off began. On a resume before that the apps may be stopped, so a refusal of the three ends in `See to what the report names and resume the operation. If the apps have to run before that, abandon it and start those that are stopped with incus start`. Only the one of a central that is known only now ends in `Abandon this operation and start the power-off again`, since the plan can't change any more.

- **Virga stops no central.** Each goes down with its member, after the apps, and Incus stops a member's networks after its instances.
- **The members after the first take longer.** Once two of three centrals are gone the databases take no change, and Incus waits for one before it lets a network go. In the power-offs seen the first member was off after 2 seconds, and each of the other two after up to 43. The power-off gives a member 15 minutes.
- **LINSTOR's controller and the centrals have no order between them.** Neither may need the other: linstor refuses a central on LINSTOR, and this module only notes a controller on an OVN network.

**In a power-on,** once the infrastructure is running and before the first app starts, three waits:

1. `OVN is complete`, for `RaftComplete`, 5 minutes.
2. `every member is a chassis`, for `ChassisOn` of every member, 5 minutes.
3. `every OVN network has started`, for `NetworksStarted`, 5 minutes. It is the one that takes time, up to a minute from Incus's start, above. An app that starts before it has no uplink. Where the uplink has no bridge the wait tells only that a central answers each member, so an app can start up to a minute before it has its uplink. A start that Incus refuses on an `Unavailable` network is tried again, section 6.3.

The first two are met too where the centrals run outside the cluster: once the model says `outside`, or while no central's instance is known and the list that `cluster` keeps was made by a power-off, `by_poweroff`, and names no infrastructure. A power-off that passed its gates leaves such a list only with the centrals outside. A list without the mark tells nothing, and the two waits judge as usual. Centrals that show only an IPv6 address at first, before they have the one of the key, read as outside for that look, so the two can hold early. The third still keeps the apps back.

When one runs out it says `No app was started. OVN has to be up first. See to what the report names and resume the operation. incus start starts an app that can't wait`, without its first sentence once an earlier run began to start apps.

#### Its part in a member's reboot and in the OS update

An update reboots its members one after the other and calls the same hooks for each. Before the first one it adds the gates above. Once an earlier run began a member's check, its evacuation or its reboot a resume asks none of them, since a central can be unread, stopped or on another member by then, and a refusal would leave the roll stuck halfway. A reboot that finishes a member left `Evacuated` has no evacuation to begin, so there the reboot is the first step that tells. The first wait below judges OVN then, before each evacuation that is left.

1. Before the member is evacuated a wait `OVN is ready for <member>'s reboot`, 5 minutes: `RaftComplete`, `ChassisOn` every member that is `Online`, `NetworksStarted`, and that more than half of the centrals run on other members, as the gate on the majority has it and with its text, since a central can have moved after the gates. So with three centrals on three members no evacuation begins while another central is down, also on a resume, and the member's apps move to members whose networks are up. The exception is a central that goes down after this look, which isn't noticed before the reboot. A central that moved with the evacuation is moved back by the restore and is down while it moves, section 12.
   - **Of a member that is `Evacuated` already** it asks only for a majority up on the other members: more than half of the centrals run there, and both databases of each say `cluster member` and name a leader. Its own central isn't asked for. The failure reads `OVN has 1 of its 3 centrals up on other members than node-1, and needs 2 while node-1 reboots: ` and then why each of the others isn't up.
   - **On a resume once the member's evacuation or its `reboot <member>` began** it holds while the member is `Evacuated` or `Evacuating` and once it has booted again, since nothing evacuates it again then. Incus gives these two statuses before it looks at whether the member answers, so one that is off after its evacuation has them too. A member in any other status, `Offline`, `Blocked` or `Restoring` for one, can come back `Online` after an evacuation or a reboot that failed, and is evacuated again. Of that one it asks for the same majority up on the others. An `Evacuating` member is `Online` again when its evacuation fails or its Incus restarts. Where that happens between this look and the step, the step evacuates it without another. With the centrals outside there is nothing left to ask, and it is left out.
   - **Once `reboot <member>` began it has 15 minutes,** as incusos's wait after it has. The member can be booting still and be the remote's only address, and no wait holds without the list of the members. When it runs out it goes on as incusos's wait for that boot does, section 6.2: `See to what the report names and resume the operation, which restores <member>. Once its Incus answers, incus cluster restore <remote>:<member> brings back what can't wait`.
2. Once the member is back and before its restore, a wait `OVN has a leader before <member>'s restore`, for `HasLeader`, 5 minutes. The restore starts the member's networks in one try, and moves its apps back onto them. An app whose network didn't start stays stopped. The failure ends as `incusos.BeforeRestore` has it, section 6.2.
3. After the restore a wait `OVN is ready with <member> back`, 5 minutes: `RaftComplete`, `ChassisOn` every member that is `Online`, `NetworksStarted`. It doesn't ask for the majority on the other members. When it runs out: `<member> is restored, and OVN has to be complete before a member goes down again. See to what the report names and resume the operation`. All three are left out on a resume for a member whose restore was done before another member's evacuation began.

- **A central should stay on its member,** by `cluster.evacuate` or by a device that can't move, such as a volume on a local pool. An evacuation stops those last, after the apps have moved, whichever of the two keeps them.
- **What a reboot costs the apps** was seen on three virtual nodes: between two apps on the other members no packet of 95 was lost, and 4 of 95 to the uplink while the gateway moved from the member to another.
- **The centrals' packages are yours to update, after the members.** `ovn-northd` must not be newer than the members' `ovn-controller`. So the members are updated first, which an IncusOS update does, and the centrals after, one at a time.
- **A release's manifest says which OVN its members run,** as the version of the package `ovn-host`, `1:26.09.0-…` in 202612240411. The centrals take the same series, `26.09`. After its first release a series gets fixes, and a feature only by exception, so a central may have a later one of the same series. While the members run several releases the oldest counts.
- **No check compares the two.** IncusOS's API doesn't give the version its `ovn-controller` has, section 12.

#### Its part in a join

A bootstrap has none, since the key is unset while its nodes join, and neither has one that is resumed or run again once the key is set. In a join the three gates above, then before the node's storage:

1. `enable <node>'s OVN service`: read the service of the first member by name that is `Online` and has it on as the step runs, and send it to the node with the member's database, protocol and TLS fields. The tunnel address and every other field stay the node's own. They are sent to a node whose service is on with them already too, and again on a resume, since that doesn't say that the service runs. While Open vSwitch is down the `PUT` fails, and the node doesn't join. The TLS key goes from one node to the other within the step, and the run's line names the member and the database, `switching it on with node-1's settings and the southbound database tcp:…`. What a failed `PUT` leaves, and its error, are as in `ServiceEntries`, above.

After the join, two waits: `<node> is a chassis`, for `ChassisOn`, 2 minutes, and `<node>'s OVN networks have started`, for `NetworksStartedOn`, 5 minutes. When one runs out it says `<node> is a member already. See to what the report names and resume the operation`.

- **The service comes before the join,** since Incus starts the cluster's networks on the node as it joins, and connects to the node's Open vSwitch for them.
- **An old chassis keeps the node out.** OVN lets no two chassis have the same tunnel address. A node that was reinstalled has a new chassis name, and `ovn-controller` then only logs `already has encap ip '10.0.0.13' and type 'geneve', cannot duplicate`. Everything else looks well: the join is done, a chassis of the node's host name is listed, and an app on the node gets no address. So the gate refuses: `OVN still lists the chassis 3fb7e1d5-… of node-3, from before it was reinstalled, and node-3 can't become one beside it. Remove it with ovn-sbctl --no-leader-only chassis-del 3fb7e1d5-… in a central and run this again`. Once it is gone the node's own is there within a second. With `--no-leader-only` any central takes the command. Without it only the one that leads the southbound database does, and the others answer `database connection failed ()`. From phase 13d on the removal of the lost node deletes it.
- **The address of the node's tunnels** is its `tunnel_address`, and while that is unset the gate goes by the node's own address. IncusOS then takes the one of the interface with the role `cluster`, and gives that role to the management interface when no other has it.
- **With the centrals outside the cluster** the join has neither the gate on a leader, nor the one on an old chassis, nor the wait `<node> is a chassis`. So an old chassis goes unnoticed there.
- **A node whose service was on already,** by its seeds, may have made the row itself. The gate holds for it.
- **A join makes no central.** One for the new node is an instance of your repository. It has to join the databases there are and must never make its own, which would split OVN in two.
- **The cluster's `physical` networks** want an answer for the joining member, their `parent`. That is the cluster module's and comes with phase 13b, section 14. Until then Incus refuses a join to a cluster that has one, as the uplink is.

#### Its part in removing a node

At contract depth: a gate that the other centrals keep a majority, then the lost member's central is kicked from both rafts and its chassis deleted. The operation's record has which server and which chassis were the member's.

- **The part is planned whenever `network.ovn.northbound_connection` is set,** whatever the member ran.
- **A central in the lost one's place is your repository's to make.** It has to be told of one that is left, the first central too. The first created the databases, and a new one in its place that isn't told of another starts empty databases of its own.

### 6.6 tofu

The tofu module applies your infrastructure code to a virtual cluster. It runs `tofu` on the staged copy of your repository, section 7.3, and keeps tofu's state with the environment. It reads the incusos module's part, its own part of the model is empty, and it has no checks.

Virga's own build and what `virga init` writes carry incusos and cluster and leave tofu out, as they do linstor. A repository adds `tofu.Module{}` together with its seam manifest, section 7.3.

#### `virga tofu apply`

Applies the root of your repository. `--target <resource>`, given once for each, applies that resource and what it depends on alone, as tofu's `-target` does. A scenario runs it with `c.Do(t, tofu.Apply.With(tofu.ApplyArgs{}))`, and the same intent builds a `platform` layer, section 5.7.

| Gate | Refuses when |
|---|---|
| `tofu runs on an environment` | the cluster is a real one, `<name> is a real cluster. Run tofu in your own root there`, with its topology's name, or `this` when it is read without a topology. A real cluster's apply is yours, in your own root with your own backend. |
| `tofu is installed` | `tofu` isn't on the path. The refusal names `mise install`. |

Once both hold, the repository is checked, section 7.3.

Its one step is `tofu apply`, or with targets `tofu apply -target=<a> -target=<b>`. A second apply of the same targets in one plan has a number in its name, `tofu apply -target=<a> (2)`, and so has each after it. It has no `Done`, so the operation's record decides whether it ran, section 5.6, and a resume runs again one that didn't finish. In it Virga:

1. Stages the repository anew, section 7.3. The step fails on one that no longer passes the check, on an override file that would take the backend, below, and in a layer's build on files that aren't the ones in the layer's key, section 5.7.
2. Removes what your repository holds of its own state from the copy's root: `terraform.tfstate`, `terraform.tfstate.backup`, `terraform.tfstate.d` and `errored.tfstate`. `tofu init` would ask to migrate a state it finds there. The run's log names what was removed.
3. Takes the state to start from, and says which it is when an earlier apply never kept its own, section 5.5.
4. Asks tofu which providers the root needs, and fails on one the seam manifest doesn't name, below.
5. Writes the state to `scratch/terraform.tfstate` in the workspace, one over the allowance to `scratch/terraform.tfstate.started` before that, and marks the apply as in flight, section 5.5.
6. Writes `virga_override.tf` into the copy's root, with a `backend "local"` at that state file.
7. Runs `tofu init`, checks the backend tofu chose, below, and runs `tofu apply` with the targets, both in the copy's root and neither with a question.
8. Keeps the state tofu left, whether the apply failed or not, unless it is no state, section 5.5. One over the allowance stays in its file, and the file's path is what is kept. The next apply then knows what this one created. An `errored.tfstate`, where tofu puts a state it couldn't save, is moved to `scratch/` under the first free name, `errored.tfstate.1` after `errored.tfstate`. The step's error says where it is and to restore a layer, and no later apply reads it.

Every line tofu prints goes to the run's log, and a failure carries the last 20 lines of its stderr. An interrupt of a `virga` command or of a scenario, section 9, sends tofu one SIGINT and gives it 30 seconds to end, and the state it wrote by then is kept.

- **The state is the module's kept document,** `user.virga.kept.tofu` on the project. Section 5.5 has its allowance, where a state over it is, and which state an apply starts from, after one that was cut short and when there is none.
- **The state's backend is Virga's.** The override file takes the place of a remote backend that your root names before tofu asks it for anything, so an apply never uses the backend that your own applies use. `TestTheOverrideReplacesARemoteBackend` in `tofu` shows it with the real tofu, on a root whose backend can't be reached. A `terraform_remote_state` that names that backend still reads the state there, below. The file is written for a root with no backend block too, and the run of `examples/cluster-basic`, which has none, shows that.
- **No override file of yours takes the backend back.** tofu merges a root's override files in the order of their names, and one that sorts after Virga's would win. So the step fails, before tofu runs, on a file of the root named `virga_override` with any extension tofu loads, and on any other override file that sets a `backend` or a `cloud` block or can't be read. One that sets neither is merged as ever. After `tofu init` the step reads the backend tofu recorded and applies nothing unless that is `local` at Virga's state file. The error gives the backend's type alone, since its configuration may hold a password.
- **tofu's own files stay outside the copy.** `TF_DATA_DIR` is `scratch/data`, and the state is in `scratch/` too. A `.terraform/` that your repository fails to ignore is then copied and never read.
- **A provider the seam manifest doesn't name is refused,** before tofu fetches any and with nothing applied, marked or kept: `the root needs the provider <source>, and the seam manifest doesn't name it, so nothing was applied. Name it in Providers once its settings come from an environment file`. The root needs it for its own code, for a module's or for a resource in the state the apply starts from. tofu's built-in provider, `terraform.io/builtin/terraform`, needs no naming. A provider also reads credentials from files under `HOME`, which tofu's environment keeps, so the list below alone wouldn't stop a second one from reaching what the shell's user can.
- **tofu says what a root needs,** Virga doesn't read it out of the code. `tofu providers` answers once an `init` has chosen the backend and installed the modules. So the step first runs an `init` that looks for providers in an empty directory, which fails for a root that needs one, and then `tofu providers`. The run's log has that `init`'s errors, after a line that says what they are. Both work in `scratch/providers`, which is removed, on a copy of the state, and a `.terraform.lock.hcl` of the root is set aside for them. A module from a registry or a git remote is fetched for this `init` too, and once more for the apply's own. When `tofu providers` names none though the `init` looked for one, the step fails. `TestAProviderOfALocalModuleIsRefusedUnfetched` in `tofu` shows the refusal with the real tofu.
- **tofu's environment is a list,** `passed` in `tofu/apply.go`, and no setting. Of the shell tofu gets `PATH`, `HOME`, `TMPDIR`, `HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY` and their lowercase forms, `SSL_CERT_FILE` and `SSL_CERT_DIR`, which are what it, git and its plugins need to run and to fetch a provider. Virga sets `INCUS_CONF` and `INCUS_GLOBAL_CONF`, which name a client configuration made for the step, as an external command gets, section 7.1, and `TF_DATA_DIR`, `TF_PLUGIN_CACHE_DIR`, `TF_CLI_CONFIG_FILE` and `TF_IN_AUTOMATION`. Nothing else of the shell reaches tofu: no `TF_VAR_*` or `TF_CLI_ARGS` with production's values, no `INCUS_PROJECT` and no `AWS_*`. `SSH_AUTH_SOCK` doesn't either, so a module from a git remote can't be fetched with an SSH agent's key. A provider's endpoints and secrets belong in an environment file the test writes, section 7.3.
- **The root's code runs as the operator,** as the adapter's does. Virga refuses a provider nobody named, and can't judge what the root's own code reads or runs. Three examples: a `terraform_remote_state` reads whatever state it names and puts that state's outputs into the kept one, and it belongs to the built-in provider, which needs no naming. A `local-exec` runs any command. A function such as `file()` reads any path, one outside the copy too.
- **A test doesn't read another state.** What your root takes from one with a `terraform_remote_state` is environment, section 7.3. So the root reads it from an input, and an environment file gives the test its value. Virga doesn't refuse a root that reads one yet, section 13.
- **An `incus` command in a `local-exec` lands on the environment** when it names no remote. The command gets tofu's environment, so it has a `PATH`, and the default remote of the client configuration in `INCUS_CONF` is the environment's cluster. None of your own remotes is in that configuration. The Incus client's own `local` is in every one, so a command that names `local:` still reaches the daemon on the machine that runs Virga. `TestALocalExecReachesTheEnvironment` in `tofu` shows it with the real tofu. The provider `lxc/incus` uses the same default, unless its block names a `config_dir` or a `default_remote`. The examples' blocks name a `default_remote`, from their inputs.
- **tofu's CLI configuration is Virga's,** `scratch/virga.tofurc`, which `TF_CLI_CONFIG_FILE` names. It holds `provider_installation { direct {} }` and nothing else, so every provider comes from its registry, or from the plugin cache, below. A `~/.tofurc` isn't read, and its `dev_overrides` and mirrors swap no provider for another build. Without that block tofu searches five directories first, and starts a provider it finds there: `terraform.d/plugins` in the root, `~/.terraform.d/plugins`, `~/.local/share/terraform/plugins`, `/usr/local/share/terraform/plugins` and `/usr/share/terraform/plugins`. A `.terraform.lock.hcl` alone wouldn't stop that, since its checksums protect only a provider it has an entry with hashes for. `TestAPlantedProviderIsNeverStarted` in `tofu` shows it with the real tofu for the first three. Section 13 has what this means for an operator who applies with a build of their own.
- **The provider is fetched once per machine.** `TF_PLUGIN_CACHE_DIR` is `<cache>/virga/tofu/plugins`, section 8.2. With it and a `.terraform.lock.hcl` that your repository commits, `tofu init` works offline after the first run, measured at 0.05 seconds.
- **How a placement edit moves an instance is the provider's, and differs by version.** `lxc/incus` 1.2.1 replaces it: a changed `target` is planned as destroy and create, in that order, so an apply that fails in between leaves no instance. Later releases will move it in place: upstream's commit `fed2cd9`, "instance: Move instance on target change", does so and is in no release yet. `examples/cluster-basic` pins 1.2.1 in its lock file, and its scenario asserts where the instance is after the apply and that it runs, and nothing about how it got there.
- **Another module can apply part of the root** in its part of another operation, section 7.3. `tofu.Entries` adds the two gates, unless the plan has them, and the step to that operation's plan. `examples/cluster-linstor` does so twice in a bootstrap, `tofu apply -target=incus_instance.linstor_controller` and `tofu apply -target=incus_server.linstor`, with the controller's install in between. The gates then hold for the whole operation, so a bootstrap with such a module is refused on a real cluster.

## 7. Integration

### 7.1 The adapter

#### The `virga/` directory

The adapter is a Go module in a `virga/` directory next to your infrastructure code, and the only code that knows your repository exists.

| In it | What it holds |
|---|---|
| `main.go` | the `virga.Setup` value: the module list, the topology, embedded from `topology.yaml`, the layers, and the seam manifest where there is one, section 7.3 |
| your modules | whatever your setup needs: `backup/`, or `controller/`, which brings up the LINSTOR controller |
| `topology.yaml` | the topology, when it isn't built in Go, section 8.1 |
| `*_test.go` | the scenarios and their bindings |
| `go.mod`, `go.sum` | the version of Virga and of every module, pinned |

It has its own `go.mod` so the repository root doesn't become a Go project, and tofu reads only the `.tf` files of the root, so it never sees the directory.

`virga init` creates one, has git ignore the install images beside it, and `virga test` runs its scenarios, section 9.

#### The launcher

The installed `virga` command is a launcher.

- **It finds `virga/`** in the working directory, its symlinks resolved, or in a parent, as git finds `.git`. A `virga` directory counts when it has a `go.mod`, Virga's own checkout excepted, whose module is `hosaka.cc/virga`.
- **It builds the directory on every start,** with `go build` and `CGO_ENABLED=0`, and Go's own build cache decides what is stale: the directory's packages, `go.sum`, the Go version, a local module that `go.mod` replaces a dependency with, such as a Virga checkout under development, and a `go.work` workspace. A build of `cmd/virga` with nothing changed takes 0.09 seconds on the reference machine.
- **It then runs the build in its own place,** with `VIRGA_DIR` set to the directory. The build is kept in the cache, section 8.2, one per directory, and two starts build one after the other.
- **A build that fails** prints Go's errors and exits 1, and the earlier build isn't run. An interrupted one leaves the earlier build whole. Without a go tool on the path it exits 2. What the go tool prints goes to stderr, so the command's stdout is its own.
- **The Virga library inside** is the version `virga/go.mod` asks for, not the launcher's. A checkout from a year ago runs the Virga it was written for. `virga --version` prints that version too, since the build in `virga/` answers it. Outside such a repository it prints the installed command's own. Where a checkout replaces the library it prints `(devel)`.
- **Without a `virga/` directory** it runs its own build, with Virga's modules only and without tofu, section 6.6. A released `virga` needs no Go toolchain there. With a `virga/` directory every command builds it first, and `virga init`, which makes one, runs the go tool too.

The launcher runs the code of the `virga/` directory it finds, whoever owns it, as `just` does with a justfile. A module runs with the cluster's admin certificate, the same trust as a tofu provider, and `go.sum` pins exactly what runs.

#### External commands

An external command is glue for a script a user already has. It carries out one operation and Virga checks the outcome.

| It gets | How |
|---|---|
| the target | `INCUS_CONF` names a client configuration made for this run, whose default remote is the target cluster under the target's name. Its only other remote is the public image server, below. A script's plain `incus` commands then reach the cluster under test and nothing else. `INCUS_GLOBAL_CONF` names an empty directory inside it, so no system-wide remote is merged in, and `INCUS_REMOTE` and `INCUS_PROJECT` are dropped. |
| the operation's arguments | as JSON on stdin, then a newline |
| what it's part of | `VIRGA_OPERATION`, `<module>.<operation>`, and `VIRGA_TARGET`, which is `virtual` or `real` |

| It answers | Meaning |
|---|---|
| exit code 0 | done |
| exit code 2 | refused, nothing changed. The refusal is `the command <path> refused: <reason>`, the reason being the last of stderr's last 20 lines that isn't blank, or `it gave no reason on stderr`. |
| any other exit code | failed, with stderr's last 20 lines |
| a JSON object with a string `message` on a line of stdout | optional progress, printed as `command <path>: <message>` |

Every other line of its stdout and every line of its stderr goes to the run's log. It has no model, no plan and no dry run. That is enough because the postconditions are checked afterwards, whoever did the work.

- **The client configuration** is a directory `$TMPDIR/virga-incus-*`, mode 0700. `config.yml` has the target's remote: an environment's members online, the one that answered first ahead of the others, or before it is formed its first node by name that answers, and a real cluster's remote's own addresses. `client.crt` is the target's certificate. `client.key` is a symlink to the file the key was read from, so a killed run leaves no copy of a real cluster's key behind, and a 0600 copy only for a key that no file holds as it is: an environment's, one a remote holds itself, and one with a password, below. `servercerts/<remote>.crt` pins the cluster's certificate, an environment's as its node presents it and a real remote's as the client stored it. A real remote with none stored gets none, so the `incus` command verifies against the system's roots, as it does for that remote. A target named `local`, a remote the client keeps for itself, or `images`, the image server's, below, is refused with exit code 2.
- **It lists the public image server `images`** beside the target, `https://images.linuxcontainers.org`, as the Incus client's own first configuration does. `images:alpine/3.25` then resolves in a script, in `virga env shell` and for tofu's provider, which gets such a configuration too, section 6.6.
- **A client key with a password** is asked for at the terminal, `password of <file>: `, by every command that reaches the real cluster. An external command gets the decrypted key as a 0600 copy. Without a terminal, and with `--detach`, it is refused with exit code 2 and no record, and the refusal says how to get asked.
- **The directory is removed** when the command ends, however it ends. One that can't be removed fails the run, which names it, and after exit code 2 too, since a key is left in it. The command's line still says `refused`. From the moment an interrupt ends the run until the directory is gone, Virga holds SIGINT, SIGTERM and SIGHUP, so a second Ctrl-C does nothing for up to 10 seconds. A run that is killed or crashes leaves the directory behind, and with it the decrypted copy of a key with a password.
- **The command runs in the process's working directory.** Its own path, when it is relative, is resolved against `VIRGA_DIR`, and against the working directory when that isn't set, never from `PATH`, since a layer's key hashes the file at that path, section 5.7. Section 10.1 has a scenario's.
- **It runs in its own process group.** A run that ends on SIGINT, SIGTERM or SIGHUP while the command runs sends SIGTERM to the group, so the command and every process it started end, and kills the command 10 seconds later if it hasn't. An interrupted scenario ends its command the same way, section 9.
- **A process the command leaves behind** doesn't keep the run waiting. The command is done once it exits, and everything written to its stdout and stderr until then is read. Nothing reads them after that, so a write to either fails, which ends most programs. A process that is meant to stay sends its output elsewhere. When SIGINT, SIGTERM or SIGHUP ends the run before the postconditions hold, what is left of the command's group gets SIGTERM, unless it got one while the command ran, and no SIGKILL. A run that ends by itself sends it nothing and leaves it running.

#### The API is v0

Once someone else writes a module, the model's types and the operation interface can't change freely. Virga's modules stay in Virga's repository and the API stays at v0 until three topologies run on it. The compiler checks every module against the API at build time, which is the main reason modules are compiled in.

### 7.2 Real clusters

Nothing touches a real cluster unless `--cluster <remote>` names it. The remote is one the Incus client already has. Only an operation that forms a cluster, bootstrap, takes the name of one it doesn't have yet, below. Virga never uses the client's default remote: a default that points at production would turn a slip into a change on production.

| Rule | Why |
|---|---|
| Only the `--cluster` flag selects a real cluster. No environment variable does. | A variable left set in a shell is a default remote by another name. |
| An operation that changes a real cluster needs `--yes`, or the word `yes` typed at a terminal. | Section 9 has the rule for a stdin that isn't a terminal. |
| Commands that only read need neither. | `virga status --cluster home` is safe by construction. |
| The plan's header names the cluster before the confirmation: remote, address, certificate fingerprint and member count, or before bootstrap has formed it, the node count. The plan is listed with `--yes` too. | The operator confirms a cluster, not a flag. |
| Virga uses the remote's own client certificate and never adds one to a real cluster's trust store. | It gets the access the operator already has and no more. |
| A remote the client doesn't have, except for bootstrap, one that isn't the Incus API over `https://`, and one that logs in with OIDC are refused with exit code 2 before anything is reached. The refusal names the remote and what gets past it. | A remote Virga can't use with its own client certificate is a slip, not a failure. |
| A remote's addresses are all read at once by the core's observation, section 5.5, which takes the first member that answers. A module's own connection to the cluster tries them in order, the one that last worked first, as the Incus client tries them. | The first address may be the member that's down. |
| Each node is reached at its own address first. | Incus can forward IncusOS API calls with `?target=`, but then one node's state depends on another's health. The removal gate "nothing answers at :8443" needs the direct probe. Section 6.2 has the routes that follow when Incus on a node is starting or down. |
| Faults and the harness accept an environment, never a real cluster. | The compiler rules out killing a production node from a test. |

#### Before the cluster has a remote

A real cluster that isn't formed has no remote and no certificate to expect. `virga cluster bootstrap --cluster <name>` therefore reads it at the addresses its topology gives the nodes, section 8.1.

- **The certificate the client presents to `<name>`** is what the nodes have to trust: `client.crt`, unless the client has a `clientcerts/<name>.crt` with its key. `virga incusos media` put `client.crt` into their seeds, section 6.2. Its `--remote` takes a remote the client has and refuses this one, so an image never has the other certificate before the cluster is formed. Without any the bootstrap is refused, and the refusal names `incus remote generate-certificate`.
- **The servers aren't verified** for the whole bootstrap, its joins and a resume of it included, section 12. The certificate the last step stores is the one the founder's address presents, read over such a connection. Every run through the remote then expects it.
- **The name** has to be one an Incus remote can have: not empty, not one the client keeps for itself, not `images`, section 7.1, and without `:`, `=` or `/`.
- **A topology whose nodes have no addresses,** Virga's reference topology for one, is refused.

A node that joins a cluster that is formed presents its own certificate as well, while Virga expects the cluster's from every member. Such a node is trusted by its fingerprint:

- **Only a node of the topology that isn't a member is read unverified,** and only at its topology address. A node at a member's address isn't, whatever its name. Members and the remote's addresses are held to the cluster's certificate in the same observation, so a node that comes back at an address the remote still has is never taken for the cluster.
- **One connection per such node is unverified in an observation.** Its TLS handshake gives the certificate the node presents, and nothing is asked over it. The observation's other reads of the node are held to that certificate.
- **The plan notes it before the confirmation,** as `<node> at <address> presents the certificate <SHA-256>, which nothing has verified`. A bootstrap through the remote of a formed cluster joins the nodes that aren't members the same way, each with the same note and held to its certificate.
- **From the plan on, the run holds the node to that certificate.** A request to it fails when it presents another one, so neither a change nor the join token goes to a machine that took its address since. A node the plan has no certificate of isn't read unverified any more.
- **A resume holds it to the certificate in the record's model,** whatever the node presents then.
- **Once the cluster lists the node as a member,** Virga expects the cluster's certificate from it, as from every member.
- **Until then it has a say in its own join, and in whether a bootstrap runs.** A bootstrap through the remote of a formed cluster has that join in its plan, and its gates read every node. So what such a node answers can refuse the bootstrap, its release at the gate `one release`, section 6.3, and its staged satellite at linstor's gates `every node runs incus-linstor` and `one satellite version`, section 6.4. It can't change what is done on the other nodes, and the controller's version, `linstor.Version`, is always one the members have staged too. An update reads no index from a server it names, its `incus-linstor` refuses no update and no reboot, and the port it reports for its fallback listener is tried on no other node, section 6.2. The incusos module's checks judge every node, and they fail on it whatever it answers, as on a node that doesn't.

A command that only reads, `virga status` for one, has no plan, so each of its observations takes the certificate the node presents then. The table of `virga status` gives its SHA-256 in the column `OWN CERTIFICATE`, followed by `unverified`.

#### Operations never use the incus-agent

Real nodes have no agent. A virtual node has one because the engine enables it, and only the substrate, faults and the diagnosis of a failure use it. An operation that passed on a virtual cluster therefore can't depend on something real hardware lacks.

| An operation needs | On both kinds of cluster |
|---|---|
| a node's journal | the IncusOS API, `GET /1.0/debug/log` with `unit` and `boot` |
| to restart Incus on a node | the IncusOS API, `POST /1.0/applications/incus/:restart` |
| to run something in an OVN central | the Incus exec API, in the instance |

Enabling the agent makes a virtual node report a degraded security state. The incusos module's checks expect that on a virtual cluster and nowhere else.

### 7.3 Working with your HCL

Your infrastructure code isn't instrumented, it's fed. Every input to tofu is one of three kinds, and each kind has exactly one way into a test:

| Kind | What it is | Into the test |
|---|---|---|
| structure | modules and the root's wiring | copied as is into the staged copy. A test never edits it. |
| placement | which member runs what | edited as data in the staged copy |
| environment | drives, MACs, addresses, seeds, outside endpoints, secrets | written each run from the virtual machines' facts. Your real environment files are never copied. |

tofu then runs on the staged copy, with a state backend of Virga's in place of the one your root names, section 6.6.

- **Your repository** is the directory that holds `virga/`, not the git checkout's top. For the binary that is the parent of `VIRGA_DIR`. For a test it is the parent of the directory of the `go.mod` at or above its working directory. An example inside Virga's checkout is therefore a repository of its own.
- **The staged copy** is built from what git would commit: tracked files and untracked ones that aren't ignored, with uncommitted changes as they are.
- **Virga takes the repository's files from git's list,** and reads one that git doesn't list only when the adapter's own code names it. There are two such cases, and outside them Virga never opens, copies, hashes or prints a file git ignores:
  - **The source and embedded files of the adapter's packages,** and of the local packages they import. A layer's key has to cover every file its code is built from, so it hashes the ones the build takes, ignored or not, with one hash per package over all of them. Section 5.7 says which packages. The `go.mod` and `go.sum` of the main modules are read too, and not hashed. An embedded file is also inside the binary. An embedded topology is one, and where its `hardware` has to hold a secret, section 8.2 says who can read the build.
  - **The file an operation's spec names as its command,** section 5.7. A layer's key keeps its hash on its own, as `command <path>`, with the path as the spec writes it.

  A secret belongs in neither, and least in a command file, whose hash is kept by itself.
- **The list is git's,** `git ls-files` run in the repository for the tracked files and, with `--others --exclude-standard`, for the untracked ones. Git reads your own configuration for it, `core.excludesFile` and what `GIT_CONFIG_GLOBAL` names included. The variables that would point it at another checkout, as `GIT_DIR` does inside a hook, are dropped. So is configuration given in `GIT_CONFIG_COUNT` or by `git -c`, so a file that only a rule from there ignores is listed and staged. Every variable whose name starts with `GIT_TRACE` is dropped as well, since a trace on stderr would read as a warning. A tracked file that is deleted in the working tree is left out. The adapter's directory is left out too, so an edit to a scenario doesn't change the copy.
- **A directory that isn't in a git checkout is refused:** `<dir> isn't in a git checkout, and Virga stages only what git lists. Run git init there, nothing needs committing`. No fallback copies the tree, since without git's ignore rules a secret can't be told from a source file. A missing `git` command is refused the same way and named.
- **A list git isn't sure of is refused,** with git's own words when it warned. Under a `.gitignore` that can't be read, git lists the secrets it was told to ignore. An empty list is refused too, since a checkout above may ignore the directory.
- **What git lists and Virga can't stage is refused and named:** a submodule or a nested repository, a symbolic link that is absolute, leaves the repository or has `..` after a name, which could leave it through another link, and anything that is neither a regular file nor a link. A link inside the repository is copied as a link. A `git init` in a directory whose files your repository tracks makes no nested repository to git, and its files are staged as yours.
- **Environment files** are named in the seam manifest, below. Each is left out of the copy unread, and written there from the facts under the same path. A path git doesn't list, an ignored one for one, is written all the same. `examples/cluster-basic` has one of each: `environment.auto.tfvars`, which git lists, and `secrets.auto.tfvars`, which its `.gitignore` ignores. Virga never opens the real secrets file, and a test writes its own with a made-up token.
- **A forgotten file is an error** and not a file from production. It is a listed file in the root that tofu loads as values and the manifest doesn't name: `terraform.tfvars`, `terraform.tfvars.json`, `*.auto.tfvars` and `*.auto.tfvars.json`. The refusal is `<path> holds values and the seam manifest names it neither as an environment file nor as the placement file, so a test would run on it as production has it`.
- **The repository is checked before anything changes,** in two places: when a layer's key takes the staged copy, section 5.7, and in an operation in which a module that works on the staged copy takes part. There it is checked once the gates have passed, before the plan is listed, confirmed and recorded, and in a dry run and a resume as in a first run. The check is no gate and no entry of the plan. An operation that a command or a person carries out isn't checked, since its plan's steps don't run, section 5.6.
- **The check is git's list and the manifest's check of it,** and it copies nothing. It refuses what the points above refuse, and a manifest that doesn't fit the list, below.
- **Git has 30 seconds to list the repository,** for a key, for the check and for a staging. A repository whose listing takes longer can't be staged: `listing <repo> with git took over 30s`.
- **Its refusal ends the operation, or a layer's build or a prune,** with exit code 2 and nothing changed. Inside a layer's build that has changed the environment already it exits 1, as a gate's refusal does there, section 9. `virga env snapshot list` isn't refused and shows the layer as stale with the refusal's text, and a restore with `--reuse-stale` goes on, section 5.7. A step stages the repository as it is by then, and fails with exit code 1, as any step does, when it no longer passes the check. In a layer's build it fails too when the files it copied aren't the ones in the layer's key, section 5.7.
- **Git runs for the staged copy alone.** A setup without a seam manifest never runs it, and neither does an operation in which no such module takes part. So `virga env create --layer clustered` works outside a checkout where bootstrap applies none of your code, and `--layer platform` is refused there when a tofu apply builds `platform`.
- **Placement is one file** of top-level attributes whose values are member names. A scenario changes it the way an operator does, with `c.Placement(t, fn)`, section 10.1, which sets attributes through `hclwrite`. Edits last for the test's run and are applied at every staging. Literals spread over resource blocks aren't edited.
- **Every staging is fresh.** A step that works on the copy asks for the workspace, and Virga lists, checks and stages your repository again into the run's `workspace/copy` and writes the environment anew. It empties that directory first, so it refuses one that holds a `.git`, which is a checkout and no copy. `workspace/scratch` survives the run's stagings and holds what a tool keeps for itself, tofu's data and state file for two.
- **Only an operation with a module that implements `seam.User` gets a workspace,** as its owner or as one that takes part. In any other the step that asks fails before anything is staged, and the error names the operation and its modules.
- **tofu runs on the copy as section 6.6 says.** It is refused on a real cluster, gets an environment that names no cluster of yours and keeps its state with the environment, so a restored layer brings back the state that matches its machines. An override file swaps the backend without touching your files, and nothing else is overridden: your provider block takes the remote's name and address from inputs, as the contract below asks.
- **There are no `var.is_test` switches.** A configuration that branches on being tested isn't the one being tested. The contract is that your code reads everything environment-specific from inputs.
- **The root is the real root.** Most bugs are in its wiring, so a test-only root that calls your modules would skip exactly them.

Your code can take part in an operation. In a configuration where tofu creates the LINSTOR controller, the controller comes into being in the middle of bootstrap: linstor's bootstrap part has a hook for it, `linstor.ControllerHost`, section 6.4, and your module answers by applying that part of your code to the staged copy. `examples/cluster-linstor` has such a module, `virga/controller`, whose entries are these:

1. `the controller's placement names the founder`: the placement file has to put the controller on the founder, the only member there is at that point. The step fails otherwise, with both ways out: change the file, or bootstrap new nodes with `--founder`.
2. `tofu apply -target=incus_instance.linstor_controller`, the instance and what it depends on.
3. `install linstor-controller <version>`: a script run in the instance through Incus's exec API, which installs the package at the satellites' version. The step has 10 minutes, and a failure carries the last 20 lines of the script's stderr.
4. `tofu apply -target=incus_server.linstor`, which sets `storage.linstor.controller_connection`.

The module implements `seam.User`, so the repository is checked before the bootstrap and the staged copy is in the key of `clustered`, section 5.7. It takes part in the OS update too, where it runs the script again, section 6.4.

Where this ends up is placement as data: every node name in the root moves into one placement file that operators, operations and tests edit alike. tofu is only the first workspace. The engine can feed any tool that takes files and runs commands the same way.

#### The seam manifest

The seam manifest names the files of the root that aren't structure, and the providers the root may need. The adapter's setup has it as `Seam`. This is the one of `examples/cluster-basic`:

```go
// virga/seam.go
var seamManifest = seam.Manifest{
	Placement: "placement.auto.tfvars",
	Providers: []string{"lxc/incus"},
	Environment: []seam.File{
		{Path: "environment.auto.tfvars", Write: environment},
		{Path: "secrets.auto.tfvars", Write: secrets},
	},
}
```

| Field | What it holds |
|---|---|
| `Root` | where tofu runs, relative to the repository, empty for its top |
| `Placement` | the placement file, relative to the root, empty for none. Git has to list it. |
| `Environment` | each environment file, its `Path` relative to the root and its `Write`, the function that writes it from the facts |
| `Providers` | the source of each provider that the root and its modules may need, as `required_providers` writes it. A root that needs another is refused before anything is applied, section 6.6. One the root doesn't need is no error. |

What `virga init` writes has no seam, so a repository adds three things to the setup in its `virga/main.go`: `tofu.Module{}` among the modules, section 6.6, a `platform` layer built by `tofu.Apply` among the layers, section 5.7, and the manifest as `Seam: &seamManifest`. `examples/cluster-basic/virga/main.go` has all three, and `cluster_test.go` beside it is a scenario that starts from `platform`.

A module whose steps work on the staged copy implements `seam.User`, as the tofu module does. A setup that has such a module and no manifest refuses to start with exit code 2, and so does one whose manifest names a path outside the repository, a path twice, a file with no `Write` or a provider that isn't written as a source.

The manifest names real paths, and the check of the repository, above, holds it against git's list. It refuses a root that git lists no file under, a path that goes through a link git lists, an environment file that is a link or a directory, and a placement file that is a link or that git doesn't list.

#### The facts

The facts are what an environment's machines have. An environment file's `Write` gets them at every staging:

```go
type Facts struct {
	Name    string       // the environment's, and its cluster's remote in the client configuration
	Address string       // where the cluster's API answers, "https://10.71.3.11:8443"
	Domain  string
	Subnet  netip.Prefix
	Gateway netip.Addr
	Release string
	Nodes   []Node // in topology order
}

type Node struct {
	Name    string
	Address netip.Addr
	MAC     string
	Drives  map[string]string // the topology's drive name to its /dev/disk/by-id path
}
```

`seam.Values` makes a tfvars file of a map, its attributes sorted by name. `examples/cluster-basic` writes both its environment files with it:

```go
// virga/seam.go
func environment(f seam.Facts) ([]byte, error) {
	members := make([]string, len(f.Nodes))
	for i, n := range f.Nodes {
		members[i] = n.Name
	}

	return seam.Values(map[string]any{
		"cluster": map[string]string{"remote": f.Name, "address": f.Address},
		"members": members,
	})
}

func secrets(seam.Facts) ([]byte, error) {
	return seam.Values(map[string]any{"app_token": "made-up-for-the-test"})
}
```

### 7.4 Logging and error reporting

#### What a run prints

Output is quiet. A run prints one line per step and wait and one for the gates that hold, and a wait adds a line only when what it's waiting for changes. `--format json` prints the same events as JSON lines, one for each gate.

The lines of a plan's section are indented under its heading, `[2/7] node-2`, and the postconditions have the last. A plan without sections prints its entries with no heading and no indent. The items of a note follow it, wrapped at 100 columns. In JSON each event has its `section`, a note's `items` and, for a step or a wait that ended by itself, the `seconds` it took.

The gates that held at once share the line `27 gates ok`, or `25 of 27 gates ok` when others didn't, and each of those has its own. An operation's lines name the entry and how it stands: `gate <name>: ok`, `waiting, <report>`, `refused, <reason>` or `not judged, it waits on the gate <name>`, `note <text>`, `step <name>: done`, `done already` or `failed, <error>`, `wait <name>: waiting, <report>`, `done` or `failed, <reason>`, and `post <name>: ok`. A line a step says while it runs carries the step's name. An entry that took 10 seconds or longer ends with how long, `step evacuate node-2: done, 1m12s`, but for a wait that ran out, whose reason has it. A run that ends done prints `operation <id>: done`, one that detaches `operation <id>: detached, virga operation wait <id> waits for it`, and one that fails ends its error with `virga operation resume <id>` and `virga operation abandon <id>`.

An operation a command or a person carries out, section 5.6, prints who does in place of its steps: `command <path>: <message>` for the command's progress, then `command <path>: done`, `refused, <reason>` or `failed, <error>`, or after the runbook `by hand: done` or `failed, <error>`. Its postconditions follow, and `operation <module>.<operation>: done`, since it has no record id. A scenario's faults and probes print `fault <fault> <node>: done` and `probe <container> on <node>: started`.

A dry run, a run on a real cluster, a resume and a detached run list the plan before any step, and on a real cluster the confirmation comes after the list. The list is a header, the plan's summary, section 5.6, with how many steps there are to do, the entries by section with each step `to do` or `done already`, and a line per postcondition, `to check`. A caution of the summary starts with `caution: `. The confirmation has the header and the summary right above it once more, since the entries can be longer than a screen. The header names the cluster:

| Cluster | Header |
|---|---|
| an environment | `plan <operation> on <env>: <n> nodes` |
| a real cluster | `plan <operation> on <remote>: <address>, certificate <fingerprint>, <n> members` |
| a real cluster before bootstrap has formed it | `plan <operation> on <remote>: not formed yet, <n> nodes` |
| a real cluster that gives no list of its members, on a resume | `plan <operation> on <remote>: cluster <fingerprint>, <n> nodes, the cluster didn't list its members: <address>: <why>` |

Where stdout is a terminal the lines are colored, as the help is, section 9: the kind of an entry by what it does, how it stands by whether it is good, a caution, and a section's title. The text is the same without colors, so nothing is said by a color alone.

A first run on an environment asks no confirmation and lists nothing, since its lines say the same as each entry ends. A refusal is one error, `refused, nothing changed: <reason>`, with exit code 2.

Everything else goes to the run's log: every request Virga sends, every command and its full output. An answer that isn't HTTP is quoted neither there nor in an error, since it can have a secret. Its error is `the answer isn't HTTP or broke off (<type>)`, with the type of the error it caused. Each run has a directory, `<state>/virga/runs/<id>/`, and a failure prints its path. `virga operation log <id>` prints how each entry of an operation's runs ended, in the same layout, and under each run the path of its full log. Its help and that of `virga operation` say where the full logs are.

#### Errors name the next step

An error says what happened, why, and the command or flag that gets past it. A refusal says what would make the gate pass. Nothing ends with a bare "failed". Nothing Virga prints names a file of its documentation, such as this one, which a user of the binary doesn't have. `just check` fails on one.

#### A diagnosis on every timeout

Every wait has a deadline. When one passes, the run prints what each member sees on its own, because "the cluster doesn't answer" is never the useful part:

| Per member | From |
|---|---|
| whether it answers, and on which API | a request to its own address |
| what it thinks the membership is, and its database role | its own Incus API |
| the status of each pool on it | its own Incus API |
| the tail of its incus-osd and Incus journals | its IncusOS API, `GET /1.0/debug/log`, by whichever route of section 6.2 answers |
| on a virtual cluster, when no route answers: its journals through the agent, and its console log | the host's Incus API |

Each loaded module adds its own lines for what it observes. A member stuck at boot then shows up as "node-1 answers but can't reach the database leader" in the first minute.

The diagnosis starts from the last whole observation. When the deadline passed before any observation finished, it covers the nodes of the earlier model, section 5.5. Without one it covers those the target knows without reading anything, an environment's from its topology and a real cluster's by its remote's addresses and its topology's, and the wait's last report says no observation finished within the deadline.

## 8. Configuration

### 8.1 The topology

A topology is the one description of a cluster: its nodes, their drives and what each node is for. It is used three ways.

| Where | What it does there |
|---|---|
| real hardware | feeds install media, bootstrap and join with the real facts |
| a virtual cluster | the engine keeps the names, the node count, the drive layout and the roles, and replaces the hardware facts with the VMs' |
| the seam | those VM facts become the environment files of your infrastructure code, section 7.3 |

Hardware facts are MACs, addresses, drive ids and sizes. Because test and production come from one description, a test can't quietly run three nodes where production has four.

#### Where it comes from

The topology is a Go struct that round-trips YAML, and the struct is the contract.

- **With an adapter,** `virga/main.go` embeds `virga/topology.yaml` and parses it with `virga.Topology`, or builds the topology in Go from the node list your infrastructure code already has, so nothing is written twice.
- **A mistake in that file** ends every command of the directory with exit code 2 and one line on stderr, `Error: <path>: topology: <reason>`. YAML that doesn't read as a topology is named by its line alone, since the YAML library's own words can quote a value of a node's `hardware`. `topology.MustParse` panics instead, for a topology written into a test.
- **Virga's reference topology** is such a file too, embedded in the `virga` command and used where it finds no adapter.

YAML because IncusOS's seed types, which a topology embeds, carry YAML tags, and because the engine writes a topology as well as reads it: onto the environment's project and in `virga env show`. Another file format later is a second reader of the same struct.

#### The schema

Virga's reference topology, three nodes with one data drive each on plain ZFS, no LINSTOR and no OVN:

```yaml
name: reference
release: ""                # empty: the newest stable when the environment is created
domain: virga.test
timezone: UTC

nodes:
  - name: node-1
    address: ""            # real hardware: where its Incus answers, a host or host:port
    drives:
      - name: data         # how pools name it, on every node
        id: ""             # real hardware: its name under /dev/disk/by-id
    hardware: {}           # real hardware only: IncusOS's own seeds
  - name: node-2
    drives: [{name: data}]
  - name: node-3
    drives: [{name: data}]

virtual:                   # VM-only, see the defaults below
  drives: {data: 4GiB}

modules:
  cluster:                 # typed by the cluster module
    pools:
      - name: data
        driver: zfs
        drives: [data]     # one drive is zfs-raid0, more need a layout
```

- **Every node is a full cluster member.** A role beyond that, where OVN's centrals run for one, belongs to the section of the module that needs it.
- **A module's settings are its own section under `modules`,** typed by the module, as its part of the model is. A section for a module the binary doesn't have is an error. Section 6.3 has the cluster module's and section 6.4 the linstor module's.
- **A topology whose nodes have an `address` describes real hardware.** Every node has one or none does. It is an IP address or a host name, with Incus's port 8443 unless it gives another, `10.0.0.11` for one, and the founder's becomes its `cluster.https_address`. A prefix length, unbalanced brackets, an empty port and port 0 are refused, and so are two nodes at the same address and port. A virtual cluster made from the same topology ignores them.
- **`hardware` holds IncusOS's own seed types and only `virga incusos media` reads it,** section 6.2: `install`, `network`, `update`, `provider`, `services` and `applications`. A node has its own because nodes differ in them. `services` can hold OVN settings that name the node, and an application such as `gpu-support` belongs to the node that has the GPU.
- **It may hold secrets,** a WireGuard key for one, and stays out of everything else Virga writes, section 5.5. The file is in your repository all the same, and a build that embeds it holds it too, section 8.2.
- **A virtual node's seeds** are always generated by the engine, with one NIC that carries every role.
- **The data drive is there on purpose.** Bootstrap creates a ZFS pool on it through the IncusOS storage API, so the gate that refuses to wipe a drive in use runs against a drive that really holds a pool, and a rebuilt node meets its old pool. LINSTOR takes one more drive on each node, as `examples/cluster-linstor` has it: one for local storage, one for LINSTOR.

#### Virtual machine sizes

| Setting | Default | Why |
|---|---|---|
| `cpu` | 2 | provisional |
| `memory` | 4GiB | provisional. It is the minimum upstream documents for IncusOS and what its own tests use. DESIGN.md measured 1.1 to 1.8 GiB in use on a node with LINSTOR and OVN. Phase 1 installed a node with only `incus` at three sizes, release 202612151427, and read `free -m` once it was ready: at 4GiB 3845 MiB total, 509 used, 3336 available. At 3GiB 2837, 513 and 2324. At 2GiB 1832, 405 and 1427. Every size installed and came up ready. The default stays at 4GiB until lowering it is decided with these numbers. |
| `root` | 50GiB | fixed. IncusOS refuses to install on a smaller disk. |
| a data drive | 4GiB | provisional. Phase 3's `TestBootstrap` created each node's pool `data` and its volume `incus` on it, release 202612151427. Phase 5's probe, a container from a 10 MB image and a custom volume with a marker, fits in it. Its size waits for the first phase that stores real data. |

The provisional defaults are settled by measurement in the roadmap phase that first uses them, and this table is updated then. Disks are thin on the pools Virga accepts, so a size is a ceiling and not a cost.

#### Addresses in a virtual cluster

The engine assigns a virtual cluster's addresses. Each environment gets a free /24 on the host and its nodes get addresses in topology order, so two environments from one topology run side by side. The bridge is `.1`, nodes are static from `.11` up, and the bridge's `ipv4.dhcp.ranges` is `.129` to `.254`, so no lease can land on a node's address. Up to 90 nodes leave `.101` to `.128` free for what your code gives an address, as `examples/cluster-linstor` gives its LINSTOR controller `.101`. Two creates in the same instant can find the same /24 free. Incus then refuses the second bridge, and that create takes the next free /24. A bridge that is being deleted leaves its /24 free shortly before its `dnsmasq` gives up the address. A create in between finds the address in use, waits and tries the same /24 again, for a few seconds. The subnet is stored on the project with the rest of the environment's state.

#### What stays out

Host settings aren't topology. The storage pool an environment uses and its Secure Boot setting are flags of `virga env create`, or `VIRGA_POOL` and `VIRGA_SECUREBOOT` in a test run, and are stored on the project. Neither has to be given: the pool is then Virga's own, and the Secure Boot setting is found from the host's firmware, section 5.2.

`--env <name>` selects an environment and defaults to the topology's name. It can't be combined with `--cluster`.

### 8.2 What Virga reads and writes

On the machine that runs Virga:

| What | Where | Lifetime |
|---|---|---|
| the release store | `<cache>/virga/releases/<version>/` | until removed. Deleting it costs a download. |
| the release that last passed the system tests on a channel, which only a CI run writes, section 10.2 | `<cache>/virga/passed-<channel>`, one line with the version | until removed. Deleting it costs one nightly run of a build that had passed. |
| the launcher's builds | `<cache>/virga/builds/<hash>/`, mode 0700, the binary and the lock its builds take. `<hash>` is of the `virga/` directory's absolute path. | until removed. Deleting it costs a build. |
| the provider plugins tofu fetched, section 6.6 | `<cache>/virga/tofu/plugins` | until removed. Deleting it costs a download of 10 MB. |
| operation records | `<state>/virga/operations/<id>/` | until `virga operation delete` |
| run logs | `<state>/virga/runs/<id>/` | until removed |
| a run's workspace | `<state>/virga/runs/<id>/workspace/`, the staged copy in `copy/` and the tool's own files in `scratch/`, section 7.3 | with the run's log. After an apply that was cut short or whose state is over the allowance, `scratch/` holds the only copy of that state in `terraform.tfstate`, section 5.5. When one that was cut short had started from a state over the allowance, `terraform.tfstate.started` holds that one, and the document names it. Deleting them then costs the state, and the next apply fails until a layer is restored. An `errored.tfstate` there, section 6.6, is the only copy of what tofu couldn't save. Deleting it costs that state, and the next apply needn't fail. |
| what modules keep about a real cluster | `<state>/virga/clusters/<fingerprint>/`, and `clusters/remote:<name>/` until bootstrap has formed it, section 5.6 | until removed. Section 5.5 says what is lost with it. |
| the client configuration an external command, `virga env shell` or tofu gets | `$TMPDIR/virga-incus-*/`, mode 0700, section 7.1 | removed when the command, the shell or tofu's step ends. A Virga that is killed leaves it behind, with the decrypted key when the client's key has a password. |
| an install image | what `virga incusos media` was given as `--output`, mode 0600, section 6.2 | yours |

A build embeds its topology, so it holds what `hardware` does, and only you can read it. Go's own build cache holds a copy too, as private as your cache directory is.

`<cache>` is `$XDG_CACHE_HOME` or `~/.cache`. `<state>` is `$XDG_STATE_HOME` or `~/.local/state`.

Virga keeps no configuration of its own in the home directory. A real cluster is named by an Incus remote, read from the Incus client's configuration. Virga writes that configuration only as a step of an operation, shown in the plan like any other: bootstrap adds the new cluster's remote, and a removal drops the removed member's address from the remote, section 6.3.

## 9. Command line interface

People and agents use the same CLI. It follows the Incus CLI's conventions, and every command explains itself, so an agent learns Virga by reading its help as far as its task needs.

The headings of a command's help are highlighted, as Incus highlights its own. They are plain text where stdout isn't a terminal, as for an agent or a pipe, and when `NO_COLOR` is set.

`virga --help` lists the loaded modules under `Modules:`, apart from Virga's own commands.

#### The commands

The binary is built with a repository's modules, so its help lists exactly the operations that setup has.

| Command | What it does |
|---|---|
| `virga status` | the cluster's state, each loaded module's part and its checks. Exit code 0 when it could observe, whatever the checks say. A status for each module comes with phase 12c, section 14. |
| `virga <module> <operation>` | an operation: `virga cluster remove node-1`, `virga incusos update` |
| `virga <module> <local command>` | a module's command that reaches no cluster, section 6.1: `virga incusos media node-1` |
| `virga <module> <check>` | a check: `virga linstor synced`. It observes once and prints `ok    <check>` or `fail  <check>: <reason>`, or with `--format json` or `yaml` its result as a document. Exit code 0 when it holds, 1 when it doesn't or the observation failed. A check that doesn't hold prints nothing on stderr. |
| `virga env create`, `delete`, `list`, `show`, `start`, `stop`, `shell`, `continue`, `unlock`, `reinstall`, `rebuild` | virtual clusters, sections 5.8 and 5.9 |
| `virga env snapshot create`, `restore`, `list`, `delete`, `prune` | an environment's layers, section 5.7 |
| `virga release list`, `fetch`, `delete` | the release store, section 5.3 |
| `virga operation list`, `show`, `log`, `wait`, `resume`, `abandon`, `delete` | operation records, section 5.6. `wait` waits for an operation to end, one run with `--detach` for one. |
| `virga model record` | writes the observed model to a file, for a decide test |
| `virga test [flags] [-- <go test flags>]` | runs the scenarios in `virga/`, below |
| `virga init` | creates a `virga/` directory with one passing scenario, below |

`virga env shell [name] [-- <command>...]` opens a local shell whose `INCUS_CONF` points at the environment's cluster, the same way an external command gets its target, section 7.1. It is not a shell inside a node.

- **It says what the shell is for,** `incus in this shell reaches the virtual cluster in this environment. Try incus list, and exit to leave`, and runs `$SHELL`, `/bin/sh` when that is unset. A command after `--` runs in its place, which is how a script or an agent uses it. Without one, a stdin that isn't a terminal is refused with exit code 2, since a shell would wait on it.
- **Its exit code is the shell's or the command's own.** It is 128 and the signal's number for one a signal ended. SIGINT and SIGQUIT go from the terminal to the child, and Virga relays SIGTERM and SIGHUP to it, then removes the configuration once the child ends. A signal that comes before the child has started ends the command with exit code 2, and none ends it before the configuration is gone.
- **It takes no lock,** so it opens on an environment a test holds, one whose test waits on a person for one.

`virga env continue [name]` lets a test that waits on a person go on, section 10.1, and refuses with exit code 2 when none waits. `virga env reinstall <node> [name]` reinstalls a node on the release the other nodes run, section 5.9, and says how it joins again, `virga cluster join <node> --env <env>`, with `--wipe` for its drives. It refuses with exit code 2 while the other nodes run more than one release.

`virga init` creates `virga/` in the working directory, a Go module `<name>/virga` on Virga's own modules but tofu, sections 6.6 and 7.1: the reference topology under the name, a `main.go` that embeds it, and one scenario, `TestClusterForms`. A comment at the top of `main.go` and of `topology.yaml` says what the file is for, and what to change in it to load another module or to describe a real cluster.

- **The name** is `--name`, else the working directory's name in lower case with every character other than a letter, a digit or a hyphen replaced by a hyphen. It starts with a letter or a digit.
- **`go.mod` asks for the version of the `virga` that runs.** One with no released version, a development build, needs `--virga <checkout>`, which replaces the dependency by that checkout. A clean build of a commit without a tag has a version, section 5.7, and `go mod tidy` can fetch it once the commit is on the forge.
- **It then runs `go mod tidy`.** When that fails, the directory is removed and the exit code is 1.
- **It has git ignore install images.** `virga incusos media` writes one into the working directory, and one may hold a password or a key. So `virga init` appends the lines `# virga` and `*.img` to the `.gitignore` beside `virga/`, or creates the file. It changes nothing when a line of the file is `*.img` already. When the file can't be written, `virga/` is removed and the exit code is 1.
- **It refuses with exit code 2** a repository that has a `virga/` already, a name it can't use, a `--virga` that isn't a checkout, and a machine with no go tool on the path.

`virga test` runs `go test` in the `virga/` directory, `-tags virga -count=1 -p 1 -timeout 120m -v ./...`, and what follows `--` after that, `virga test -- -run TestClusterForms` for one.

- **The tag** keeps the scenarios out of a plain `go test ./...`. One package runs at a time, since an environment belongs to one process, section 5.8.
- **An interrupt** goes to `go test` and the test binary, and what is left of them 45 seconds later is killed. tofu alone gets 30 of them to save its state. The test binary ends without its cleanups, so the environment stays as it is, and the next run takes over its lock, section 5.8.
- **It first ends what the scenario runs,** when it comes during `Start` of the harness or `Do`, `Refused`, `Fails`, `Resume`, `PowerCycle` or `Snapshot`, section 10.1. An external command ends as in section 7.1 and its client configuration goes, tofu ends as in section 6.6 and its state is kept, and a wait or a machine's stop or start is cancelled. Creating a machine, importing an ISO, and taking, restoring or deleting a snapshot can't be cancelled, so the interrupt waits until Incus is done with the one that runs. Another interrupt changes nothing meanwhile, under a plain `go test` too. During anything else a scenario does the test binary ends at once.
- **Its exit code is `go test`'s,** 1 for a scenario that failed, a build that failed, a flag `go test` doesn't know and an interrupt, and 2 for a flag's value it refuses. 2 is also Virga's own refusal before any test ran: a usage error, no go tool on the path, or no `virga/` directory: `this repository has no virga/ directory. Use virga init to create one`.

Neither takes `--cluster` or `--env`. A run's settings are the variables of section 10.1. `virga init --cluster <remote>`, which reads the topology from a running cluster, comes with phase 12d, section 14.

A module is a noun and its operations, checks and local commands are its verbs. Where Incus has a verb for the same thing Virga uses it: list, show, info, create, delete, start, stop, restart. A module can't be named as one of Virga's own commands, `status`, `model`, `env`, `release`, `operation`, `init`, `test`, `help` or `completion`, and can't have two of its commands of one name. A binary built with such a module refuses to start with exit code 2 and says which.

#### Flags

| Flag | On | What it does |
|---|---|---|
| `--cluster <remote>` | every command that reaches a cluster | names a real cluster, section 7.2 |
| `--env <name>` | the same commands | names a virtual cluster. The default is the topology's name. |
| `--format csv\|json\|table\|yaml\|compact` | every list and `virga status` | Incus's formats, rendered by Incus's own code |
| `--format yaml\|json` | every show | a show's document, `yaml` by default. It is nested, so it has no table. |
| `-c` | every list | the columns |
| `--dry-run` | every operation | prints the plan and changes nothing |
| `--yes` | every operation | changes a real cluster without asking |
| `--detach` | every operation, and `virga operation resume` | plans and asks in the foreground, then carries the operation out in a process of its own and returns its id, section 5.6. Not with `--dry-run`. |
| `--timeout <duration>` | `virga operation wait` | how long to wait for the operation to end, 5 minutes by default |
| `--layer <layer>` | `virga env create` | the layer to build to, `installed` by default, section 5.7 |
| `--release <release>` | `virga env create`, `virga env rebuild` | the release to pin or build on, section 5.8 |
| `--force` | `virga env stop` | stops every machine at once and runs no operation, section 5.8 |
| `--key <prefix>` | `virga env snapshot delete` | deletes only the snapshots whose key starts with it |
| `--reuse-stale` | `virga env snapshot restore`, `virga test` | restores a stale layer, section 5.7. `virga test` sets `VIRGA_REUSE_STALE` for the scenarios. |
| `--replace` | `virga test` | lets the scenarios replace work done by hand, the cluster and the layers taken of it, section 5.8. It sets `VIRGA_REPLACE` for them. |
| `--name <name>`, `--virga <checkout>` | `virga init` | the topology's name, and the Virga checkout to build with, above |
| `--version` | `virga` alone | prints the version of Virga that runs, section 7.1, without the `v` of its tag, and nothing else |

#### Help

Every command has a one-line summary, a description, an Examples section and its exit codes. An operation's help comes from its spec, section 6.1, and names the loaded modules that take part in it. After the spec's description every operation has the same paragraph: it prints a plan first, a gate that isn't true refuses it, a real cluster needs a confirmation, and `--dry-run` stops after the plan.

The help is for someone who knows how operating systems and Incus work and hasn't seen Virga:

- **The first two paragraphs say what the command does and what it changes, stops or deletes,** and whether it asks first. Details follow, one topic per paragraph. `TestHelpWarnsFirst` in `cmd/virga` holds the commands that delete or stop something to this.
- **A word of Virga's own is explained in the text that uses it:** environment, layer, gate, postcondition, infrastructure. Words from inside Virga, such as seam or observation, stay out.
- **Sentences are plain and short,** 32 words at most, and a paragraph has 6 lines at most. `TestHelpIsPlain` in `cmd/virga` holds every command of every module of Virga to this. It isn't in `cli`, since the `go.sum` of each `virga/` lists what the tests of `cli` import.
- **A check's help says what it covers and what it leaves to other checks,** from its `Summary` and `Covers`, section 5.5.
- **A command that reads a cluster says how.** It sends GET requests, and a module that runs commands for its part names them, `module.Executor`, section 5.5.
- **`virga status --help` explains each column,** by the column's `Help`, section 5.5.
- **`virga incusos media --help` lists what `hardware` can have,** with an example that a test builds seeds from.

An error follows the same rules: what happened, why, and what to do about it.

#### Where Virga differs from the Incus CLI

- **It never waits on a stdin that isn't a terminal.** Where a question would come, it refuses and says what gets past it, the flag that answers it for one.
- **A confirmation is the word `yes`.** Anything else, a stdin that ends or can't be read, and an interrupt at the prompt refuse the operation with exit code 2, and it leaves no record.
- **Exit codes mean something:** 0 done, 1 failed, 2 refused with nothing changed. With `--detach`, 0 means the operation goes on in the background. `virga operation wait` adds 3: the operation still ran when its timeout passed. A script can loop on it, and `wait && next` can't take a timeout for done. A refusal after something changed exits 1 and reads `refused after the environment changed: <reason>`: a gate or the check of your repository inside a layer's build, or a power-on that refuses once `virga env start` has started a machine. External commands follow the same contract, and the help of an operation one carries out says what each code means there. `virga env shell` and `virga test` pass on another program's code, above.
- **It never uses the Incus client's default remote,** section 7.2.
- **No subcommand takes `--version`.** Incus accepts the flag on each and ignores it there, so `virga cluster poweroff --version` would power the cluster off. Here it is a usage error. There is no `virga version` either, which in Incus shows a server's version beside the client's.
- **Long operations detach** and are waited for in pieces that fit a tool's time limit: `virga operation wait <id> --timeout <duration>` again for as long as it exits 3.

## 10. Testing

### 10.1 The harness

#### Bindings

A scenario asks for an operation by its intent, and a binding says who carries it out. The key of a binding is the operation's value:

```go
var bind = harness.Bindings{
	backup.RestoreLINSTOR: harness.ByHand,
	incusos.Update:        harness.Command("./scripts/update.sh"),
}
```

| Binding | Who carries it out |
|---|---|
| none | the operation as its spec declares it, a plan or its own command. A command's relative path is resolved against the adapter's directory, as the `virga` binary resolves it, whichever package below it the test is in. |
| `harness.Command(path)` | that external command. A relative path is resolved against the working directory of the test, which `go test` sets to the test's package. A file that isn't there fails the test. |
| `harness.ByHand` | you. The test pauses until you say you're done. |

Whoever carries it out, the engine builds the operation's plan. With a command or by hand it uses the plan for its postconditions and its notes only, section 5.6. It evaluates no gate and runs only the steps that keep a fact, section 5.6, so a refusal is the command's own, its exit code 2. A script is then tested as an operator runs it, with nothing of Virga's in front of it, except that a start of the environment first waits until the gates of the poweron's plan hold, section 5.8.

The bindings apply to `c.Do`, `c.Refused` and `c.Fails`. A command that is bound also carries its operation out wherever the harness runs it itself: in the build of a layer, whose key has the command's file, section 5.7, and in each power-off and power-on that `harness.Start`, `c.PowerCycle` and `c.Snapshot` run, section 5.8. So a repository that powers its cluster off and on by scripts of its own runs them in its layers' builds too. An operation bound to `harness.ByHand` goes by its spec there, since nobody waits at a layer's build.

The adapter's directory is the nearest one with a `go.mod`, from the test's package up. Without one, as for a test binary run somewhere else, `harness.Start` fails the test when an operation of the setup has a command with a relative path, and goes on otherwise.

#### Scenarios

A scenario is a Go test. Its steps are `t.Run` subtests, and a failed step leaves the environment as it was for a look. Scenarios sit behind the build tag `virga`, so a plain `go test ./...` stays fast.

The module list and the topology are one value that `main` and the tests share:

```go
// virga/main.go
//go:embed topology.yaml
var topologyYAML []byte

var setup = virga.Setup{
	Modules:  []module.Module{incusos.Module{}, cluster.Module{}},
	Topology: virga.Topology("topology.yaml", topologyYAML),
	Layers:   []layer.Layer{cluster.Clustered},
}

func main() { virga.Run(setup) }

// virga/remove_test.go
//go:build virga

func TestRemoveLostNode(t *testing.T) {
	c := harness.Start(t, setup, cluster.Clustered, nil) // restored by key, or built
	p := c.Probe(t, "node-2")

	c.Kill(t, "node-1")
	c.Eventually(t, cluster.MemberIs("node-1", cluster.Offline))
	c.Do(t, cluster.Remove.With(cluster.RemoveArgs{Member: "node-1"}))

	c.Eventually(t, cluster.Healthy)
	p.Check(t, probe.MarkerIntact)
}
```

| Call | What it does |
|---|---|
| `harness.Start(t, setup, layer, bindings)` | takes the environment's lock, restores the layer by its key or builds it, section 5.7, and starts the cluster. A named layer, `layer.Named(name, below)`, is restored by its whole key and never built. The lock is released when the test ends. |
| `c.Do(t, intent)` | carries out an operation through its binding and checks its postconditions |
| `c.Refused(t, intent)` | expects the operation to be refused, with nothing changed, and returns the refusal |
| `c.Fails(t, intent)` | expects it to fail midway and returns the unfinished operation. Its `Resume(t, intent)` goes on with it, section 5.6, given an intent of the same operation with the record's positional arguments, whose flags replace the recorded ones. An operation a command or a person carries out keeps no record, so `c.Fails` fails the test for one. |
| `c.Eventually(t, check)` | waits for a check, as a wait in a plan does, section 5.6, 5 minutes at most |
| `c.Check(t, check)` | asserts a check on one observation |
| `c.PowerCycle(t)` | powers the cluster off and on again, as `virga env stop` and `virga env start` do, section 5.8. It fails the test when either half does. |
| `c.Kill`, `c.Start`, `c.Reinstall` | faults, section 5.9 |
| `c.Probe(t, node)` | starts a probe on a member, below |
| `c.Offer(t, release)` | offers the cluster a release: the mirror serves it as the newest on its channel, `stable` before any other, and each node that isn't lost follows it on that channel, section 5.3. A line names the channel. The mirror serves until the test that called `harness.Start` ends. |
| `c.Snapshot(t, name)` | stops the cluster, keeps it as a named layer later tests start from with `harness.Start(t, setup, layer.Named(name, below), bindings)`, and starts it again, section 5.7. It replaces what the name had on that layer. |
| `c.Placement(t, fn)` | sets attributes of the placement file for the test's run, section 7.3. A later edit of an attribute replaces an earlier one. It fails the test at the call when the setup has no seam manifest or the manifest no placement file, when the repository doesn't pass the check of section 7.3, and when an attribute isn't in the file or isn't a plain string. |

- **Tests run one at a time.** `virga test` runs `go test` with the tag, one package at a time, and the environment's lock refuses a second run.
- **The environment is the topology's,** unless `VIRGA_ENV` names another. It can name a virtual cluster only. `VIRGA_POOL` and `VIRGA_SECUREBOOT` give the host settings when a run creates the environment, and a run finds the second itself when it is unset, section 5.2. `VIRGA_RELEASE` names the release to build on, section 5.8, `VIRGA_CHANNEL` names the channel whose newest a new environment takes when none is named, `stable` when it is unset, `VIRGA_REUSE_STALE` restores a stale layer, section 5.7, and `VIRGA_REPLACE` replaces work done by hand, section 5.8. An environment named `local` or `images` fails the test, section 5.8.
- **`harness.Start` checks what the binary checks.** It fails the test when the topology has a section for a module the setup lacks, when the setup's layers don't pass the check of section 5.7 or its seam manifest that of section 7.3, for a layer that isn't one of them or a named layer whose layer below isn't, for `empty`, whose machines have no system to start, and for a zero `layer.Layer`. Its refusal for a binary that can't tell its code, or for a layer that has no key because the repository can't be staged, names `VIRGA_REUSE_STALE`, which can still restore there.
- **A run's lines go to the output of the test that made the call,** a subtest's to that subtest, and its lock names `go test` and the test. A failure once the run has started ends with the path of the run's log, and so does a failure of the run's cleanup.
- **A failure prints the diagnosis** of section 7.4, unless a wait's timeout printed it already, and the command that opens a shell on the environment. Every call on the running cluster fails this way, `c.Check` and `c.Eventually` included, and so does a check of a probe.

#### The probe

A probe is a small workload that proves data survived. `c.Probe(t, node)` starts a container on that member with a volume from one of the cluster's pools, writes a marker to the volume and syncs it. `probe.MarkerIntact` reads it back, and `probe.Gone` holds once the cluster has neither the container nor its volume, as after a forced removal of its member.

- **It syncs before it returns,** because a node killed seconds after a write loses what was still in its page cache.
- **Its image is Virga's own,** built and uploaded by the engine: one static binary as the container's only process. Nothing is pulled from an image server, so a test doesn't depend on one. The image is uploaded once, when the cluster lacks it, and Incus's fingerprint of it has to be the engine's.
- **The binary is the running executable itself.** The engine packs its own executable into the image as `/sbin/init`, and started as a probe it does the probe's work and nothing else. There is no second binary to build or ship. It has to be statically linked, which `virga test` and `just test system` ensure with `CGO_ENABLED=0`, and the engine checks before it packs: a binary with an interpreter or a shared library is refused, and the error names `CGO_ENABLED=0`.
- **The container is `virga-probe-<node>`,** with no profile, its root disk and a custom volume of the same name at `/data` on the cluster's first pool by name, and `environment.VIRGA_PROBE=1`, which makes the binary the probe. Its process waits for a signal to stop and reaps its children. The marker is 16 random bytes in hex at `/data/marker`, written and read back by running the binary in the container through its member's own Incus.
- **An exec of the probe has a deadline,** 30 seconds for its connection, its operation and its output, so a check on a member that is down fails within it and names the member, never as a marker that differs.
- **The probe's process ends its output with `probe: ok`.** An exec whose output lacks the line was cut short, and says so in place of a marker that differs.
- **A probe's check that fails** fails the test as the cluster's calls do, with the diagnosis and the log.
- **It is minimal on purpose:** a marker written, synced and read back. It has no check that one instance reaches another. A scenario asks its own app for that, as `examples/cluster-ovn` does.

#### By hand

By hand, the test prints the plan as a runbook before it pauses: the gates as what to check first, `check first: <gate>`, each step's `Say` line in order, numbered, without the steps that keep a fact, which Virga has run by then, each wait with its deadline, and the postconditions, `then Virga checks: <postcondition>`, that it checks when you return. Someone learning to operate a cluster rehearses the real procedure against a cluster that can be thrown away.

The test then waits until `virga env continue` is run. A test has no stdin to ask on, and this way a person at a terminal and an agent finish the pause the same way. `virga env shell` gives a shell on the environment meanwhile.

- **The pause is on the project.** The test sets `user.virga.continue` to `waiting`, which replaces a `continued` left from before, prints `waiting for virga env continue <env>` and looks every 2 seconds for `continued`. It removes the key once it goes on, or when the test's context ends.
- **`virga env continue` refuses** with exit code 2 when no test waits on the environment, and says what a test that waits prints.

### 10.2 Virga's own tests

| Kind | What it proves | Needs | Runs |
|---|---|---|---|
| unit tests | checks and decide steps against recorded models, keys, seeds, parsers, and against the real tofu the override file, the refusal of a provider, where a provider comes from and what a `local-exec` gets | tofu | `just test unit`, everywhere, on every commit |
| system tests | the engine and the modules against a virtual cluster of the reference topology | KVM, swtpm, an Incus daemon with a btrfs pool, about 12 GiB of memory for each environment at once, and the `incus` command on `PATH` | `just test system`, by area for a branch on the developer's machine, and in full on a CI runner, below |
| examples | a repository's own code staged and applied, by the scenarios of the complete small repositories under `examples/` | what the system tests need, and tofu | `just test example <name>`, on the developer's machine only. They aren't part of `just test system` or of a workflow. |

`docs/TESTING.md` says how these tests are run and written: what a branch runs, what each area covers and needs, the variables a run reads and where its logs are. It isn't part of this specification.

Which releases a run takes is decided in one place, the package `test/pick`, for the tests and for the CI's commands, below.

- **The release under test** is the one `VIRGA_RELEASE` names, else the newest on the run's channel. The channel is `VIRGA_CHANNEL`, `stable` when it is unset. A named release that is neither upstream nor in the store fails the test.
- **A test that needs two releases takes the release under test and the newest stable release older than it,** upstream or in the store. Stable to daily is the update a cluster will make, a stable release always exists, and on the day of a stable release the newest stable can be newer than the newest daily. A release with no stable one older fails those tests alone, with `release <version> has no stable release older than it, upstream or in the store, so a test that needs two releases can't run`, or with upstream's failure when upstream couldn't be read and the store has none.
- **`TestAdapterInitAndTest`'s scenario leaves the choice to `harness.Start`,** section 10.1, which reads the same two variables. The tests on the kept environment, below, name the release `test/pick` gives. With `VIRGA_RELEASE` set, as a CI run sets it, every test of a run is on the one release under test.

`just test example <name>` runs an example the way its user would, on a copy that is a git checkout of its own, and `just test example all` runs each of them in turn. Its driver, `test/example`, takes these steps:

| Step | What it does |
|---|---|
| `copy` | builds the launcher from the checkout, copies what git lists of the example to a directory of its own and points the copy's `virga/go.mod` at the checkout |
| `no checkout` | has `virga env create --layer` with the example's last layer refuse the copy, which is in no git checkout yet, with exit code 2, naming `git init` and leaving no project |
| `marker` | runs `git init` in the copy and puts two files in it with a random marker each, a real `secrets.auto.tfvars`, which git ignores, and one that git lists. The secrets file then gets mode 0, so whatever opens it from there on fails. |
| `scenario` | runs `virga test`, in which each scenario has to pass. `cluster-linstor` has three, each from its layer `platform`. `TestUpdateMovesLINSTOR` starts on the older of two releases, makes the device of the app's volume grow, updates the cluster to the newer one and reboots the controller's member once more, section 6.4: every member runs the release, its satellite is online and pinned, the controller has the satellites' version and is on its member, and the app runs with its volume as large as it grew. Its log says whether LINSTOR's version changed. `TestPowerOffKeepsAGrownVolume` has Incus move the stopped app to the member without a disk of its volume, which keeps the volume and its disks, makes the volume's device grow and powers the cluster off and on, section 6.4: the device keeps its size and what was written past the old one, the app runs again and the controller wasn't stopped as an app. `TestAppRunsOnLINSTOR` moves the app by the placement, which makes a new volume. |
| `record` | for an example whose model is kept, `linstor.json` of `cluster-linstor` and `ovn.json` of `cluster-ovn`: runs `virga model record` on the environment, and fails on a model with a private key or the token the test wrote in it |
| `unread size` | for `cluster-linstor`: takes the replica of the app's volume off node-1, where the controller runs, stops the app, and has `virga cluster poweroff` refuse with exit code 2, since no container runs on a member with a replica of the volume, section 6.4. Every machine still runs, and so does the controller, no list of apps was kept and the volume has its exact size. Once the app is started again the environment stops and starts, and LINSTOR is in sync. It is in the driver and not in the example, since it moves a replica by hand. |
| `nowhere` | finds the copy as `copy` left it, but for `.git` and the two files of `marker`, which are as `marker` left them: no file added, changed or removed, so Virga wrote none there. It then looks for the ignored file's marker, its SHA-256 and the hash a layer's key would have of it, in every file under the state directory, in each of Virga's keys on the environment's project, the kept states unpacked, and in what `virga` had printed by then. None of the three is there. The same search first has to find the listed file's marker and hash, the token the test wrote and other traces of this run. |
| `stale` | finds every layer current, then those built from the staged copy stale after an edit of `main.tf`, with `file main.tf changed`, and no other. That is `platform`, and in `cluster-linstor` `clustered` too. Where the example has a module of its own they are stale for that module's package too after an edit of it, `package cluster-linstor/virga/controller changed`. An edit of a scenario changes nothing more. |
| `delete` | deletes the environment, which leaves no project |

- **It takes the settings of the shell,** `VIRGA_POOL`, `VIRGA_SECUREBOOT`, `VIRGA_RELEASE` and `VIRGA_CHANNEL`, as `virga test` does, section 10.1.
- **An example with a scenario that updates gets two releases,** the pair of the run, above: the step `scenario` sets `UPDATE_FROM` to the older one and `VIRGA_RELEASE` to the one under test. The scenario builds its layers on the older one, and the others theirs on the release under test. `virga env snapshot prune` then deletes those of the older one, so the steps after it find one release's. Without an older stable release the step fails before any scenario runs. An example without such a scenario gets neither.
- **It refuses to start** when an environment of the example's name exists, since it makes and deletes its own.
- **Each example has a state directory of its own,** `$TMPDIR/virga-example/<name>/state`, which the driver empties as the example's run starts, once it has found no environment of the name. A failed run's stays until the next run that starts.
- **Each example has 150 minutes,** more than the 120 that `virga test` gives a scenario. Past them what runs is ended as by an interrupt, below, and the example fails with `<name> took over 150 minutes`.
- **A step that fails ends the run,** `all` included, and leaves the environment as it is.
- **An interrupt ends what the driver started.** That is a Ctrl-C or `Ctrl-\`, a terminal that closes, SIGTERM to `just`, to its `go test` or to the driver itself, and an output whose reader is gone, as behind `head`. The driver looks every second whether its `go test` is still there, and takes its end for an interrupt too. The command that runs gets one SIGINT, as does every process in its group. If it hasn't ended 60 seconds later, more than the 45 that `virga test` gives a scenario, section 9, it is killed, and its group isn't. The `git` that lists the example's files and the `go build` of the copy's `virga/` are killed at once. The step fails with `interrupted`, and further interrupts change nothing. One that comes while the environment stops or starts can leave some of its machines off.
- **It removes the copy and the launcher's build of it,** and leaves the environment as it is, its machines running, with the runs' logs. What an interrupted scenario leaves is in section 9. A go tool that a signal ended leaves its work directory, `$TMPDIR/go-build*`.
- **Of the signals to `just` alone only SIGTERM reaches `go test`,** since `just` passes on no other. A SIGINT, SIGQUIT or SIGHUP to it changes nothing. SIGKILL ends `just` and leaves `go test`, the driver and the `virga` it runs going, and SIGTERM to that `go test` ends them.
- **The runs' logs** are in the example's state directory.
- **What an example should show is in the driver,** `shapes`: its layers, its scenarios, what tofu's state has of it, its own module, the model to record, whether it shows a size that can't be read and whether a scenario updates the cluster. An example without an entry fails the run.
- **`VIRGA_RECORD` names a directory for the model it records,** by an absolute path, since the driver runs `virga` in the copy and a relative one fails the step. The checkout's `test/models` records the committed model again. Without the variable the model goes with the test.
- **It takes about 8 minutes** for `examples/cluster-basic` from nothing, about 15 for `examples/cluster-ovn` and about 32 for `examples/cluster-linstor`, which builds its layers on two releases.
- **It needs the internet,** for the release, the image and the provider. `examples/cluster-linstor` installs its controller from `packages.linbit.com` and Debian's mirrors on each build of `clustered`, and `examples/cluster-ovn` its centrals from `pkgs.zabbly.com` and Debian's mirrors on each build of `platform`.

System tests sit behind a build tag, so `just test unit` and a plain `go test ./...` stay fast and need no VM.

Every roadmap phase is proven on the workstation, by the system tests of the areas it touches or, from phase 9a on, by an example, and the phase's entry in section 14 says which. The full run follows the merge.

#### Areas and the kept environments

- **Every system test is named `Test<Area><What>` and sits in its area's directory,** `test/system/<area>/`, which holds one or more Go packages. The areas are `host`, `env`, `install`, `layer`, `cluster`, `update`, `ovn`, `adapter` and `ci`. `just check` fails on a system test with another name or in another place. `linstor` and `tofu` have no area. Their proof is an example.
- **`just test system <area>...` runs the tests of the areas named,** and hands what follows them to `go test`. Before any test starts it refuses with exit code 2 an unknown area, an area's name after the first flag, any other word that is neither a flag nor the value of `-run`, `-skip`, `-list`, `-count` or `-timeout`, one of these five without a value, `-args` and `--`, and a `VIRGA_SYSTEM_ENVS` that isn't a whole number from 1 up. Another flag's value is written `-flag=value`.
- **`just test system` alone is a full run.** It runs `ci` first and by itself, then the other packages, longest first.
- **`VIRGA_SYSTEM_ENVS` is how many environments the tests use at once,** 1 when it is unset or empty. The host has as many places as it says, numbered from 1. The process of a package takes the lowest free place when a test first asks for an environment, and holds it until it exits. Where none is free it waits. Once it has waited for half of the time it had left under `-timeout` it gives up, and its test fails. The tests hold to the number themselves, however they were started, so two runs beside each other share the places. At 1 the packages run one after another.
- **`TestCIClean` takes the whole host,** since `clean` deletes every environment. It waits until no other process has a place, and the others wait for it.
- **A test that starts from a layer starts from the kept environment of its process's place,** `sys-kept` for place 1 and `sys-kept-<n>` for place n, in the project `virga-<name>`. It is on the reference topology under that name. The topology with its name is part of `empty`'s key, section 5.7, so one name gives every test on it the same keys, and each kept environment has keys of its own. It holds `installed` and `clustered` for the release under test, and each test restores the layer it starts from by its key, or builds it when none matches.
- **A test that checks the creation, the build or the deletion of an environment makes its own** and deletes it as it ends.
- **A kept environment outlasts a run.** A package that used it and passed stops its machines. A process that takes a place begins by stopping the machines of every kept environment whose place is free, its own among them, so those a failed run left don't add to the number.
- **Four delete a kept environment:** `test/ci clean` on the runner before every run, `TestCIClean` before it runs `clean`, the engine when `empty` is stale, and a developer with `go run ./cmd/virga env delete <name>`. `TestCIClean` deletes them all, so a full run starts from nothing. It skips, and they stay, when the `virga` remote holds an environment that isn't a kept one.

#### In CI

Two workflow files, System tests and System tests daily, run the same recipe, `just test system`, on a runner, through one composite action, `.forgejo/actions/system`. A run takes the runner for 40 to 110 minutes, so none runs on a pull request, and only System tests runs on a push, to `main`. A run of System tests daily is a nightly below. The records of section 14 have the names of their time, where Full run and Test release are System tests and Nightly is System tests daily. `just system` and `just example` there are `just test system` and `just test example`. Phases are still proven on the workstation. The runner is a second host, with its own firmware and Incus, and a run there shows the tests don't depend on the first.

| Workflow | Started | Runs the tests on |
|---|---|---|
| Checks | by a pull request and by a push to `main` | nothing, it runs `just check` and `just test unit` |
| System tests | by a push to `main` that changes more than `docs/` and the markdown files of the repository's root, and by hand, for the branch named | the newest stable release, or by hand the version its `release` input names as `VIRGA_RELEASE`, a daily build included |
| System tests daily | on a schedule, `15 21 * * *`, after upstream publishes its daily build at about 20:45 UTC, and by hand | the newest build on upstream's `daily` channel |
| Release | by a pushed tag `v*` | nothing, it runs no system test. It runs `just check`, `just test unit` and the release, section 4.2. |

Around `just test system`, the action's steps are the commands of `test/ci`, run as `go run ./test/ci <command>`. They read `VIRGA_CHANNEL` and `VIRGA_RELEASE` as the tests do. Each exits 0 when it is done and 1 when it failed, and `clean` and `passed` exit 2 when they refuse.

| Command | What it does |
|---|---|
| `check` | fails unless `/dev/kvm` opens for reading and writing and the `virga` remote answers, with a line that names section 3.3 |
| `clean` | deletes every environment on the `virga` remote, whoever holds its lock, the system tests' directory with their events and their run logs, `$TMPDIR/virga-system`, and the images a media test left beside the release store |
| `taken` | prints what the run takes, for the steps after it: the channel, the release under test, the stable release before it, and with `--skip-passed` whether the release has passed |
| `passed` | after the tests have passed, deletes from the release store what the tests no longer take and records the release as the one that passed |
| `log` | prints the events of `go test -json` as lines, each behind its package, and keeps them in the file `--events` names, and each package's lines in a file of its own beside it. `just test system` pipes the tests through it, so it runs on every machine and not in a step of its own. |
| `summary` | prints a run's summary, with what its tests did from the events file it is given |

- **A run is started by hand from the repository's Actions page.** The forge lists only the default branch's workflows there and shows their inputs from it, and a run started for a branch checks out that branch, with its action, its `test/ci` and its tests. A workflow file has to be on the default branch before a branch can be run with it. System tests needs no earlier push: the merge that brings its file starts it.
- **A push of docs alone starts no system test,** one that changes nothing but files under `docs/` and the markdown files of the repository's root. A markdown file elsewhere, such as an example's `README.md`, starts one. No run has shown the skip yet, since the workflow first runs after the merge that brings it.
- **A daily build is a release like any other to Virga.** Upstream lists it in the same signed index as the stable ones, with the same ISO and applications, so it is a choice of channel and nothing is built from source. The store and the mirror take it as they take a stable one, section 5.3. No run has installed one yet, so whether the pin holds for it is the nightly's to show, section 14. It isn't a supported release, section 3.2: the nightly shows what the next stable release will do before it is one.
- **The runner's `VIRGA_SYSTEM_ENVS` is how many environments a run uses at once,** section 3.3. The input `envs` of System tests overrides it for that run when it is given.
- **The release is resolved once,** by `taken`, and the tests get it as `VIRGA_RELEASE` with its channel as `VIRGA_CHANNEL`. A build upstream publishes during the run changes nothing.
- **A failed nightly is run again with System tests,** started by hand with the build's version. The runner's store keeps a build after upstream prunes it, section 5.3. A build that is no longer the newest on its channel can be updated to only where the runner's store fetched it while it was. Reproducing the failure on another machine takes a copy of the release's directory from the runner's store.
- **A run that passes deletes from the store the releases the tests no longer take,** about 4.3 GB each, section 3.1, and a run that fails deletes nothing. A run on `stable` deletes the stable releases older than the older one it took and no daily build, so a run of System tests on a stable release leaves the two it ran on in a store that held no daily build and no other stable release newer than its older one. A run on another channel deletes that channel's builds older than the one it tested, and stable releases by a rule of their own: it keeps the stable release it took as the older one and the stored stable release before it, deletes the stable releases older than those, and never one newer than the one it took. A nightly that passes leaves the daily build it tested and those two, where the store held no stable release newer than them. A build that failed stays until a later one passes. A stable release that failed stays until a later run on `stable` passes or a passing nightly has two newer stable releases.
- **The nightly skips a build that has passed.** A run that passes writes the release's version to the file `passed-<channel>` beside the release store, section 8.2, and a scheduled run that finds the newest daily in `passed-daily` ends before its tests. A run of System tests never skips, and neither does a nightly started by hand. The file only moves forward: a run that passes on an older release than the file names leaves it, and content that isn't a version counts as absent. Where nothing outlasts the job, every night runs.
- **The channel in the file's name is the one `passed` takes the release for.** A scheduled run names no release, so `taken` reads the file of `VIRGA_CHANNEL`. `passed` gets the release by name from `taken`, and a named release's channel comes from its index: `stable` when it is on `stable`, else the first channel it is listed on. Upstream lists one build on several channels as a matter of course: every stable release is on `testing` and `stable`, since a promotion adds a channel to a build. It doesn't promote daily builds, so the nightly on `daily` is unaffected. A nightly on `testing` would never skip, since `passed` would write `passed-stable` and `taken` would read `passed-testing`. The file names a build and no commit, so a run of System tests on the newest daily that passes on any branch makes the next scheduled nightly skip that build.
- **The runner provides the environment,** section 3.3: the requirements of section 3.1, the daemon as the `virga` remote, and a job that runs in the network namespace of the daemon's bridges. A workflow sets nothing up. The action's first step, `check`, looks for the remote and `/dev/kvm` and fails with a line that names section 3.3.
- **Release needs no KVM,** so it runs in a container on another runner label, without the action, and waits for no run of the system tests. Whether the suite passed on the tag's commit is the maintainer's to check before they tag, as `.forgejo/README.md` says.
- **Release publishes only what says the tag.** Before goreleaser runs, a build has to print the tag as its version. Without the check a candidate's job run again after its release was tagged on the same commit would publish the release's binaries under the candidate's tag. goreleaser itself refuses a tree with changes and a commit without the tag.
- **One run at a time.** The two workflows that run the system tests name one concurrency group, `system-tests`, which cancels nothing, so a run started during another waits for it, whichever workflow started each. `just test system` stops a package at 60 minutes and the job stops at 170.
- **Where the daemon outlives the job, a run first deletes the environments an earlier one left,** with `clean`. A test that makes its own environment deletes it as it ends, which a cancelled job can't. The kept environments outlast the run, and the next run's `clean` deletes them. The lock of an environment that a cancelled job left names a host and a process that went with the job, section 5.8, so `clean` takes the lock away as `virga env unlock` does before it deletes. Every environment on that daemon is a run's, so none is anyone's to keep.
- **`clean` and `passed` run on a runner alone.** `clean` refuses with exit code 2 unless `VIRGA_CI_CLEAN` holds a true value, `1` for one, before it connects to anything, and `passed` unless `VIRGA_CI_PASSED` does, before anything is deleted or written. Each refusal is a line on stderr that names the variable and what the command deletes or writes. The action sets each variable to `1` on its own step and nowhere else. On a machine someone keeps environments or releases on, neither is ever set.
- **Every run that got to its tests keeps their events, each package's output and a summary** as an artifact of the job, and one that failed the runs' logs too, section 7.4. The artifact is named after the time in UTC, the workflow and the result, `20261225-101500-system-tests-pass` for one. A run that was cancelled or ran out of its time keeps nothing, since the runner starts no further step then. The job's log has the summary as well. The summary gives the release tested, its channel, the stable release before it, Virga's commit, and the host's Incus, QEMU and firmware versions. Then it gives the number of environments at once, when the tests ran, how many passed, the names of those that failed, were skipped or didn't finish, and how long each package took. A package that hadn't started when the run ended isn't in it, so a full run is one with 40 tests. Incus's and QEMU's come from the Incus API, and the firmware's is what the command in `VIRGA_FIRMWARE_COMMAND` prints, section 3.3. One that can't be read is `unknown`. A run that failed before `taken` named a release has no summary.
- **The runner's pool is an existing one,** a btrfs pool that has a disk to itself and that `VIRGA_POOL` names, and the development workstation's is an existing one too. The default is the other path, section 5.2, and what a new user gets: with no pool named, Virga creates its loop-backed pool `virga`, and the setting stays empty while the environment records the pool's name. A test that asks Incus about its environment's pool therefore takes the name from the environment, never from the setting. On the runner the suite took as long on one pool as on the other, section 14. No host runs the suite on the default pool by itself, so the developer runs it there on the workstation from time to time.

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

## 14. Roadmap

Each phase has a plan of its own, written when the phase before it is done, and the plan names the sections of this file it implements. A phase is finished when its proof passes on the development workstation. Phases 1 to 7 run on the reference topology, and phase 8 runs their system tests on a CI runner. Phases 9a, 9b and 10a to 14 run on the examples under `examples/`, each a complete small repository. They are at contract depth until they are reached, and so is phase 15, which unit tests prove. The stages 9c, 9d and 9e change how Virga's own tests run and are proven by the system tests. Phase 10a and the stages 12a, 12d, 13a and 13b are proven by the system tests too. Stage 9f releases Virga and is proven on the forge and with the released binary.

### Phase 1: one machine

**Delivers:** the `virga` host remote and Virga's marks, the pool, a project with the keys of section 5.8 that this phase needs, the bridge and one machine. The release store and the mirror. Seeds from IncusOS's types and the seed ISO. The install, the pin's guard, and a snapshot and restore of the machine. A library and its system test, with the `just system` recipe that runs it. No CLI yet.

**Proven by:**
- One node installs from the newest stable release, answers on its IncusOS API as ready, and has every application at the pinned release. On this workstation that takes `VIRGA_SECUREBOOT=true`.
- With the default `false` the same install fails at step 3, and the error names the setting.
- A node installed from the previous stable release has its applications at that release, not the newest. This is the pin's guard doing its job.
- The node is stopped, snapshotted, restored and started, and is ready again, which it can't be without its TPM state.
- Deleting the environment leaves no project, bridge, machine or volume of it on the host, and the pool as it was.

**Settles:** Whether the host's firewall lets a node reach the mirror on the bridge. Whether IncusOS reads the seed ISO's plain names, or the seed image becomes FAT, section 4.1. How far below 4 GiB the memory default can go.

The schema check and the lock on an environment came with phase 2.

### Phase 2: the model and status

**Delivers:** the core model and module parts, the incusos and cluster observers, checks, waits with their diagnosis, run logs. The CLI's skeleton with `virga status`, `virga env create`, `delete`, `list`, `show` and `unlock`, `virga release` and `virga model record`. The environment's keys and its lock.

**Proven by:**
- `virga status` on a virtual node, in every format. `TestEnvCLI`, its `status` step.
- A wait that times out prints the diagnosis. Once with the node's machine paused, where the console log is all that's left, `TestEnvCLI`'s `paused` step. Once with Incus stopped on a node whose fallback listener was made active first, where the journals come over the listener, its `fallback` step. Both ran on release 202612151427, with Incus 7.7. A deadline that cuts the first observation short still diagnoses every node, `TestWaitDiagnosesTheKnownNodes`.
- `virga status --cluster <remote>` on the real cluster. It reads and changes nothing, and it is the first entry of section 11.1. `TestStatusOnlyReads` and `TestObserveOnlyReads` show on fakes that it sends `GET` requests alone.
- Checks unit-tested against recorded models, `TestChecksOnRecordedModels` in `incusos` and `cluster`, on `installed.json`, `paused.json` and `fallback.json` in `test/models`.
- The lock and the schema check, `TestEnvLock`, `TestEnvLockRace` and `TestEnvSchema`.

The real cluster is read for status only. The recorded models committed to the repository come from virtual clusters.

### Phase 3: operations and bootstrap

**Delivers:** plans, the runtime, operation records and resuming. Operation specs and their path to the CLI, with `--dry-run`, `--yes` and the exit codes. Hooks and the order among modules. Parallel installs. `virga cluster bootstrap` and `join` with the incusos module's storage part. A wait's remedy, `virga <module> <check>` and what a module keeps. When no observation finished, the cluster module's diagnosis of a wait behind `--cluster` names each member by its member name. The run's log holds the requests the `virga env` commands send to the `virga` host, to each node's IncusOS API and to the release server, the commands run through the Incus agent, and the console reads, as section 7.4 says.

Bootstrap's step 6 and its `--cluster <name>` need a real topology and came with phase 7.

**Proven by:**
- Three nodes install in parallel and bootstrap forms the reference cluster with its `data` pool. `TestClusterBootstrap`, its `create`, `resume` and `formed` steps.
- `--dry-run` changes nothing, and a second run finds every step done. `TestClusterBootstrap`'s `dryrun` and `again` steps, and `TestDryRun`.
- A bootstrap killed halfway resumes from its record. `TestClusterBootstrap`'s `killed` and `resume` steps, and in `runtime` the `TestResume` tests and `TestLogSurvivesAKill`.
- `--founder node-2` forms the same cluster. `TestClusterBootstrap`'s `founder` step.
- Decide tests against recorded models, the drive rule's gates among them. `TestDecideOnRecordedModels` in `cluster` and `TestDriveRuleOnRecordedModels` in `incusos`, on `three-installed.json`, `founded.json` and `clustered.json` in `test/models`.
- A test-only module that implements every hook shows that all gates run before any step and that the order among modules holds. That module is `test/hooked`. Loaded twice, as `a` and `b`, it takes part in `TestClusterBootstrap`, whose `killed` step finds every gate logged before the first step and whose `hooks` step finds `a`'s steps before `b`'s. `TestGatesAllRunBeforeAnyStep` and `TestHooksRunInModuleOrder`.
- A node joins with its drive wiped, after a bootstrap killed before it got its storage, and a join that names another node's drive in `--wipe` is refused with nothing changed. `TestClusterBootstrap`'s `join` step.

Every step of `TestBootstrap` ran on release 202612192303, with Incus 7.8.

**Settles:** a failed join leaves the node's certificate trusted, as DESIGN.md reports. On Incus 7.7 and 7.8, releases 202612151427 and 202612192303, `TestBootstrap`'s `settles` step saw a join that failed on its pool's source leave the node's server certificate in the trust store, and the resume's clear step delete it. The Incus source at 7.7.0 and 7.8.0 shows the trust set up before the pools and never taken back, and a second trust of the same certificate ignored, which the test didn't reach because the clear step came first. Section 6.3 has what the join does about it.

### Phase 4: power and layers

**Delivers:** `virga cluster poweroff` and `poweron` with the infrastructure hook, and `virga env stop` and `start` through them. Layer keys with the code hashed, manifests, restoring by key, `--reuse-stale`, `virga env rebuild` and `virga env snapshot`. `harness.Start`, `c.Check` and `c.Eventually`. The record's line when a step begins, which a gate can read, and a real cluster that went down observed from the earlier model.

**Proven by:**
- A second start from `clustered` restores in seconds and the cluster is healthy after `poweron`. `TestLayerRestore`, its `restore` and `harness` steps. In `TestLayers` the restore took 1.45 seconds, and the `harness` step, which restores the layer and starts it with its power-on, 42.
- Editing a comment in the cluster module makes `clustered` stale and names the package. `TestLayerStaleAndReused`'s `stale` step, and `TestCodeSeesAComment`.
- `--reuse-stale` restores it anyway and says what changed. `TestLayerStaleAndReused`'s `reuse` step, and `TestRouteTo`.
- Editing a test rebuilds none of the declared layers. `TestLayerStaleAndReused`'s `tests` step, and `TestCodeIgnoresTests`.
- Another release rebuilds everything from `installed` up. `TestLayerCreateAndRebuild`'s `release` step, and `TestKeyChangesWithEachInput`.
- Three members power off one after the other with the database leader last, and power on with every member answering. `TestClusterPowerOffAndOn`'s `stop` and `start` steps, and in `cluster` `TestPowerOffPlan`, `TestPowerOnPlan`, `TestPowerHooks` and `TestPowerOnRecordedModels`. A virtual cluster has no app until the probe, so the stops and starts of apps and a resume's gates are proven on fakes: `TestStopTheApps`, `TestStartTheApps`, `TestStartPicksWhenItBegins`, `TestPowerOnStartsTheAppsOfAnOfflineMember` and `TestPowerOffGatesOnResume`. The member wait's remedy is reached and its pools are waited for, `TestPowerOnWaitStallsWhileTheHeartbeatAges` and `TestPowerOnWaitsForEveryMemberToAnswer`.
- A binary run outside its source says so for every layer, and refuses to build, a new environment before its pool is checked. `TestLayerOutsideItsSource`, and `TestUnknownCode`.
- A named layer is taken, listed and deleted, and `empty` can't be deleted. `TestLayerNamed`.
- A restore puts back what was kept and abandons the unfinished operation. `TestClusterBootstrap`, whose `founder`, `join` and `settles` steps restore `installed`. A restore by key puts back the setup's topology, `TestLayerRestore`'s `restore` step.

`TestLayers` ran on 2026-12-21 at `831cbbd`, its `create` on release 202612151427, with Incus 7.7, and its `release` step on 202612192303, with Incus 7.8.

**Settles:**
- The last member's Incus serves its IncusOS API without the database's quorum, section 6.2. In each of `TestLayers`' four power-offs the last member, the other two off, answered `POST /1.0/system/:poweroff` on its own address.
- A virtual member with no app goes off within about a minute. In the `stop` step node-1 was off 34 seconds after it was asked, node-2 51 and node-3, the database leader, 46. The 15 minutes per member are the real cluster's margin. With phase 9c's probe a power-off of three virtual members takes 82 to 89 seconds, from its first request to its last check.
- The leader remedy didn't run in any of the run's power-ons: every member came back `Online` without it. Twice every member was `Online` before node-2's pool could be read, and the member wait held only once it was.
- Restoring `clustered` on three nodes takes 1.45 seconds on a btrfs pool.
- The manifest of `clustered` is 7553 bytes.

### Phase 5: lose a node

**Delivers:** the `Kill`, `Start` and `Reinstall` faults. `virga cluster remove`. The probe. The rest of the harness, bindings, and the external command contract. `virga env reinstall`, `continue` and `shell`. The core observer reaches a cluster without first waiting out a dial to each member that is down.

**Proven by:**
- A probe's marker is on a member that survives. `TestClusterRemoveAndRejoin`'s steps `probe`, which starts one on node-2 and one on node-1, and `marker`.
- A node is killed. Started again it answers, and the removal is refused. Killed again it is removed. The `kill`, `answers` and `remove` steps: the refusal was `node-1 is Online, and a member that answers isn't lost`, the removal's notes named node-1's probe container and volume as losing their data on pool `data`, and both postconditions held. In `cluster`, `TestRemoveGates`, `TestRemovePlan`, `TestRemoveStep`, `TestRemoveNotesWhatItDeletes`, `TestRemoveNotesAnUntriedFallback`, `TestRepointTheRemote` and `TestRemoveOnRecordedModels`.
- The node is reinstalled. A rejoin without `--wipe` fails on the old pool's label and offers both ways out. It resumes with `--wipe` and joins. The `reinstall` and `rejoin` steps: the join failed on `zpool create` with `invalid vdev specification`, and `Resume` with `--wipe node-1:data` joined it.
- The marker on the surviving member is intact. On plain ZFS the lost node's own data is gone with the wipe, and the scenario doesn't pretend otherwise. The `marker` step: node-2's marker reads back, and `probe.Gone` holds for node-1's probe, whose container and volume the forced removal deleted.
- A call that fails prints the diagnosis, the shell command and the log, `c.Check` and a probe's check included. The `fails` and `marker` steps.
- The kill, the removal and its postconditions pass again with the removal bound to an external command, a test script, and once by hand. The refusal isn't repeated there, because with a command the refusal is the command's own. `TestClusterRemoveByCommand` and `TestClusterRemoveByHand`, each started from `clustered` again: the script printed its message through the run and removed node-1 with `incus`. The person, played by the test, removed node-1 with `incus` through `virga env shell` and ran `virga env continue`. Before the pause `virga env continue` exited 2, and `virga env shell` gave back its command's exit code and removed its configuration. In `runtime`, `TestCommandCarriesItOut`, `TestCommandRefuses`, `TestCommandFails`, `TestCommandInterrupted`, `TestCarriedDryRun`, `TestCarriedResumeIsRefused`, `TestByHand`, `TestClientConfigOfAnEnvironment` and `TestClientConfigOfARealCluster`.
- A lost node is listed and left down. `virga env show` lists node-1 after each kill and not after the reinstall, `TestLayerRestore`'s `lost` step finds the list gone after a restore of `clustered`, and `TestClusterStartLeavesALostNodeDown` finds node-1 left down with its line and the cluster healthy. `TestCheckNoneLost` refuses a layer while a node is lost.
- A test takes a named layer and a later one starts from it. `TestClusterRemoveAndRejoin`'s `named` step: `c.Snapshot` took `rejoined` keyed by the test binary's code, and `harness.Start` with `layer.Named("rejoined", cluster.Clustered)` restored it with the same key and built nothing. `TestNamedManifestTakesItsCode`, `TestTestsOfAPackage` and `TestRouteToANamedLayer`.
- A power-off stops the probe and the power-on starts it again with its marker intact. `TestClusterPowerOffAndOn`'s `stop` and `start` steps: the power-off's note named the probe, its app step stopped it without force, and the power-on's member wait and app step started it. `TestClusterRemoveAndRejoin`'s `named` step's power-off and power-on stopped and started node-2's probe too. The stops and starts of apps are proven on fakes beside them: `TestNoteTakesTheAppsPriorityNow`, `TestStopPassesOverAGoneApp`, `TestStartCountsARunningApp`, `TestStartTriesWithinItsDeadline`, `TestPowerOnAnAppOfNoMember`, `TestPowerOnAllStoppedTakesAnOfflineMembersApps` and `TestDiagnoseGivesWhyAPoolReadFailed`.
- `virga env start` waits out what Incus can't answer yet and times out with its report. `TestClusterPowerOffAndOn`'s `timeout` step, with its deadline shortened to a second, and `TestFormedEndsARoundAtTheFirstClustered`, `TestFormedPrintsItsReportWhenItChanges`, `TestFormedTimesOut` and `TestGatesHold`.
- The core observer doesn't wait on a member that's down, and a real node's fallback port is found from the others. `TestObserveDoesntWaitOnACandidateThatHangs`, `TestObserveFromAnyMember` and `TestObserveTriesTheFallbackPortOthersReport`.
- The `virga env` commands' and the harness's edges. `TestEnvCreateRace`, `TestEnvSnapshotRefusesARunningMachine`, `TestLayerCreateAndRebuild`'s `unknown layers` step, `TestAfterChange`, `TestKeepTypedNilRemoves`, `TestStartRefusesAZeroLayer`, `TestStartRefusesAnUnknownSection`, `TestOutputGoesToTheCall` and `TestFaultsRefuseANodeTheTopologyLacks`.

`just system` ran on 2026-12-21 at `301fc72`, its 22 tests passing in 3538 seconds. `TestLoseANode` ran on release 202612192303, with Incus 7.8. `TestLayers` created its environment on release 202612151427 and rebuilt it on 202612192303.

**Settles:**
- A killed member shows `Offline` 42 seconds after its kill, 38 to 52 seconds over five runs.
- Incus deletes a removed member's server certificate with its forced removal. In every run the trust store, read through node-2, had a certificate named node-1 before the removal, and the postcondition that none is named node-1 held after it. The removal needs no step that clears it.
- A reinstall of one node takes 1 minute 44 seconds, up to 1 minute 54 over four runs.
- The probe's image is 10,104,936 bytes, packed from a static test binary of about 36 MB, and its upload took 46 ms: the `POST /1.0/images` round trip, transfer only. Over three runs it was 10.08 to 10.10 MB and 29 to 57 ms.
- `last_used_at` holds across a power-off and a power-on, section 15.2. In `TestLayers` on release 202612151427 the power-on started the probe from the kept list with its marker intact, and on 202612192303 the power-on of `TestLoseANode`'s `named` step started node-2's probe from it.
- Incus 7.8 lists an instance on a member it can't reach without its devices, as `TestLoseANode`'s removal found, so the removal's notes read its pools from the volume lists, section 6.3.

### Phase 6: update

**Delivers:** two releases in the store, and a release offered to an environment through the mirror, `c.Offer`. `virga incusos update` with `--stage-only`, and `virga incusos reboot` with evacuate and restore, the cluster module taking part in the reboot. The order among members. `--detach` and `virga operation wait`.

The update reboots members under a probe, and these fixes come with it:

- **A probe's exec has a deadline and checks its data stream,** section 10.1. Without them a member that stalls mid-reboot would hang the test until `go test`'s 120 minutes, and a read cut short would report as data loss. `TestExecFailsWithinItsDeadline` fails an exec that never answers within the deadline, naming the member, and `TestWholeRefusesOutputCutShort` an output without `probe: ok`.
- **`virga env start` runs the poweron on the model its gates wait held on,** section 5.8. Observing again for the poweron would let a list that comes and goes after a reboot refuse it. `TestPowerOnPlansFromTheModelItsGatesHeldOn`, whose instance list fails on every other read, starts.
- **The Go toolchain is 1.26.12.** govulncheck reports five standard-library `net/http` vulnerabilities on 1.26.10, fixed by 1.26.12, and Virga reaches every real cluster over `net/http`. On 1.26.12 govulncheck found no vulnerability. `just check` runs it without failing on a finding, which phase 8 changes.

**Proven by:**
- A cluster installed from the previous stable release updates to the current one, every member ends on it, and a probe's marker is intact. `TestUpdateFromThePreviousStable`: its `staged` step installed `clustered` on 202612151427, its `pinned` step found the update refused with the line that names `c.Offer`, and its `stage` step offered 202612192303 and staged it with `--stage-only`, every member then running 202612151427 with 202612192303 staged, and `Online`. The `dryrun` step listed no `check` step on the staged cluster and noted `evacuating node-2 stops default/virga-probe-node-2 (device data), which a device keeps on node-2, and the restore starts them`. After the roll, the `updated` step found every member on 202612192303 and `Online`, `cluster.Healthy` holding and the probe's marker intact. The `reboot` step rebooted node-2 alone: its evacuate, reboot and restore were done, the same note was printed, and the probe ran on node-2 again with its marker intact. In `incusos`, `TestTarget`, `TestUpdatePlan`, `TestUpdateStageOnly`, `TestUpdateRollsOnlyWhatIsBehind`, `TestUpdateGates`, `TestStageWithTheTargetUnknown`, `TestCheckStepDone`, `TestStageWaitOnEachStatus`, `TestRebootPlan`, `TestRebootGates`, `TestRebooted`, `TestRebootSteps`, `TestRebootOfAnEvacuatedMember`, `TestResumeOfTheRoll`, `TestUpdateObservesTheOfferOnce`, `TestObserveBooted`, `TestObserveThroughABlockedMember`, `TestStaged`, and `TestUpdateRollsWhatIsStaged` on `three-staged.json`. In `cluster`, `TestFixedBy`, `TestEvacuationNotes` and `TestRunsAgain`. In `install`, `TestCheckNewest` and `TestOfferPutsTheProviderAndTheChannel`, and in `release`, `TestNewest` and `TestReadIndex`.
- A test-only module's hooks are called at every hook point, and its order constraint is honoured. `test/hooked`, loaded as `a`, implements every hook of the update and the reboot and puts the database leader first. The `stage` step looks for its step before anything is staged, then for those before the checks of node-1, node-2 and node-3. The `hooks` step looks in the detached update's log for its steps before the stage and before the first reboot, then for each member in the dry run's order its step before the reboot, the evacuate, the reboot, its step after the reboot, the restore and its step after the restore. The `dryrun` step found the database leader rebooted first. `TestUpdateHooks`, `TestRebootHooks`, `TestOrderConstraintIsHonoured`, `TestContradictingOrdersFailAGate`, `TestRollOrder`, and in `plan` `TestOrder` and `TestOrderRefusesContradictions`.
- A detached update is waited for in pieces. The `detach` step's `virga incusos update --detach` returned 0 with `operation <id>: detached`, and in the `pieces` step `virga operation wait --timeout 20s` exited 3, still running, then waits of 5 minutes until one exited 0 with `operation <id>: done`. The `refused` step's `virga incusos reboot node-9 --detach` was refused in the foreground with exit code 2, `node-9 isn't a member of the cluster`, and left no record. In `cli`, `TestDetachAsksThenHandsOver`, `TestDetachRefusedInTheForeground`, `TestDetachWhoseChildIsRefused` and `TestOperationWait`, and in `runtime`, `TestOperateDetaches`, `TestDetachNeedsARecord`, `TestWaitReturnsWhenTheRecordEnds`, `TestWaitTimesOut`, `TestWaitOnAFailedOperation`, `TestWaitOnAnOperationWhoseProcessIsGone` and `TestWaitNoRecord`.

`TestUpdate` ran on 2026-12-22 from release 202612151427, with Incus 7.7, to 202612192303, with Incus 7.8. It passed four times, in 588 and 568.5 seconds on its own, and within runs of `just system` in 547.7 seconds at `5ea93fd` and in 566.2 seconds at `5ee7233`, whose whole run passed in 68 minutes.

**Settles:**
- Whether a member staged ahead of the others can be read through another member, as section 6.2 expects: the route wasn't needed, and when tried it didn't answer. node-1, staged first, was read only at its own address, never through another member nor by its fallback. While its Incus restarted, the other members answered 500 for it, `Missing event connection with target cluster member` and `Target cluster member is unavailable`, and the stage wait read node-1 at its own address at its next poll. The members behind were `Blocked` for 1 to 28 seconds, so this answers the question for a wait of seconds only, section 15.2.
- Whether incus-osd counts an Incus that waits for the others as failed to start: no fallback listener went active in any run, and node-1's port 8445 refused connections. That shows only that a wait of under 30 seconds doesn't start the listener.
- Whether a real member's fallback route has to outlast an observation that leaves the member unread: decided in code, not seen on a real cluster. It has to when no other node reports the same port, so an unread real node keeps the address the earlier model had, section 6.2, which costs one field. `TestAnUnreadNodeKeepsItsFallbackAddress`, and `TestFallbackUntried` for the removal's note.
- The members behind stage on their own. Once node-1's Incus ran 7.8, every member began a check within the same 0.3 seconds, and the `check` steps of node-2 and node-3 were done already in every run. What started those checks wasn't verified, section 6.2.
- A member that has just rebooted is listed `Evacuated` before its heartbeat reaches the cluster, and a change of its state is answered 503 until it does, about 15 seconds. It happened in two of `TestUpdate`'s first three runs. In the later one, which passed, node-2's restore was answered 503 three times and accepted 15 seconds after the wait `node-2 is ready and back in the cluster` had passed, section 6.2. `TestRebootSteps` has a restore answered 503 first.
- A virtual member boots again about 10 seconds after `POST /1.0/system/:reboot`, so the reboot step tells a reboot by the boot's time and its spread, with no margin, section 6.2.

### Phase 7: the adapter

**Delivers:** the launcher, `virga init`, `virga test` with its `--reuse-stale`, and `virga incusos media`. Real topologies, with bootstrap's step 6 and its `--cluster <name>`, section 6.3. With them come these fixes to operations, each with its tests:

- **An operation's holder on macOS,** section 5.6. `just check` cross-builds for darwin. `TestHolderOfIsStable` runs on Linux, and the macOS code has been built and vetted and never run.
- **The pool step keeps what it doesn't know** of a node's storage config, section 6.2. IncusOS applies every field of the `PUT` body, so a field newer than the vendored API would have been reset. `TestCreatePoolKeepsWhatItDoesNotKnow`.
- **The wipe's request gets 5 minutes,** section 6.2. The step has no `Done`, so the client's 30 seconds would have failed it, and could have stopped the wipe. `TestWipeOutlastsTheRequestTimeout`.
- **A resume refuses a record whose model lacks one of the binary's modules,** section 5.6. A repository's own module first joins the binary in this phase. `TestResumeRefuses`.
- **A cluster whose names stop resolving once it is off is observed from the earlier model,** section 5.5, so a real poweroff's postcondition can hold. `TestObserveARealClusterWhoseNamesStopResolving`.
- **A power-off takes no member for off that it didn't ask,** section 6.3, and starts only when every member answers at its address. `TestAMemberNeverAskedIsNotOff`, `TestPowerOffEndsWhenTheNamesStopResolving`, `TestResumePowerOffWithoutTheNames`, `TestResumePowerOffAsksAMemberThatDoesNotAnswer`, `TestPowerOffGates` and `TestPowerOffGatesOnResume`. One that a command or a person carries out is judged by what answers alone, `TestPowerOffByHand`. In `incusos`, `TestClientMarksWhatANodeAnswered` and `TestClientLosesNoAnswerToAChangeItCouldNotWrite`.
- **A member is reached at the address its cluster lists,** section 5.5, so a topology with the same names can't send an operation to another cluster's machines. `TestObserveARealClusterWithATopology` and `TestWaitDiagnosesTheKnownNodes`.
- **A remedy that finds nothing to fix doesn't fail its wait,** section 5.6, so poweron's member wait outlasts a member that is still booting. `TestWaitWhoseRemedyFindsNothing` and `TestRestartFindsNoLeaderLost`.
- **The pool reads have a timeout of their own,** section 6.3, and a failed read of the pools or their drivers leaves the instances read. The notes of a removal and of an evacuation say what isn't known then. `TestPoolsAreReadWhenTheInstanceListIsSlow`, `TestInstancesAreReadWhenThePoolsAreNot`, `TestInstancesAreReadWhenTheDriversAreNot` and `TestRemoveNotesWhatItDeletes`.
- **SIGHUP ends a run only when it isn't ignored,** section 5.6, so a run under `nohup` survives the logout. `TestARunWithSIGHUPIgnoredGoesOn`.
- **A stop or a start of an app takes an app deleted under it in its stride,** section 6.3. `TestStopPassesOverAnAppDeletedUnderIt` and `TestStartLeavesAnAppDeletedUnderIt`.
- **The update reads what its provider offers once per run,** on a real cluster as on a virtual one, and no other observation reads an index, section 6.2. A real cluster's index is verified against upstream's root, section 5.3. `TestObserve` in `op`, `TestOperateObservesForItsOperationOnce`, `TestUpdateObservesTheOfferOnce`, `TestObserveReadsNoIndex`, `TestOfferOfARealCluster`, `TestOfferOnTheDefaultServer` and `TestOfferProxies`. In `release`, `TestRootIsUpstreams`, `TestParseVerifiedIndex`, `TestReadVerifiedIndex`, `TestIndexSignedByAnother`, `TestIndexChangedAfterItWasSigned`, `TestIndexWhoseSignerExpired` and `TestIndexWithNoSignature`. `TestInstallUpstreamIndexVerifies` on the live index.
- **`virga incusos reboot` gates on the member's own status,** section 6.2, so a member the cluster counts offline is refused at once. `TestRebootGates`.
- **An evacuation and a restore take as long as Incus takes,** section 6.2, and a resume waits for an evacuation under way. `TestEvacuationOutlastsTheDeadline`, `TestEvacuateWaitsForAnEvacuationUnderWay` and `TestEvacuationUnderWayOutlastsTheDeadline`.
- **The evacuation's notes are exact,** section 6.3, since a real reboot is confirmed on them. `TestEvacuationNotesLeaveAStoppedInstance`, `TestEvacuationNotesSayTheVolumesWerentListed` and `TestFixedBy`.
- **A stage's wait fails as soon as the check has ended** without staging the target, whatever status it ended on, section 6.2. `TestStageWaitOnEachStatus`, `TestStageWaitOnANodeThatReportsInProgress`, `TestStageWaitWhenGPUSupportIsNotOffered`, `TestObserveReadsACheckInProgress` and `TestObserveACheckThatEndsBetweenItsReads`.
- **A resume after a check that staged nothing checks again,** and an update of a cluster that is up to date says so and ends done. `TestResumeChecksAgainAfterACheckThatStagedNothing`, `TestResumeOfAnUpdateWithTheTargetUnknown` and `TestUpdateOfAnUpToDateRealCluster`.
- **The roll stops at the first member that boots another release than the target,** section 6.2. `TestRollStopsAtAMemberThatBootsAnotherRelease`.
- **A reboot is told by the boot's id,** section 6.2, so a step of the host's clock or a suspended workstation can't pass for one. `TestRebootedWithAClockThatSteps`.
- **`virga operation wait` says where a detached process's output went** once its process is gone, section 5.6. `TestWaitSaysWhereADeadDetachedProcessPrinted`.

A repository's own modules and builds first reach the layer keys in this phase, and these fixes come with them, section 5.7:

- **Keying a chain runs `go list` once,** and data without a topology is refused. `TestCodeOfSeveralRootsRunsGoListOnce`, `TestWantedAsksForItsCodeOnce` and `TestWantedRefusesDataWithoutATopology`.
- **The hashing of a `go.work` workspace matches the build's.** `TestCodeInAWorkspace`, `TestCodeOfABinaryBuiltOutsideItsWorkspace` and `TestCodeOfABinaryBuiltInAWorkspaceItLeft`.
- **A vendored module is hashed** by the sum `go.sum` has for it. `TestCodeOfAVendoredModule`.
- **A snapshot of a layer the setup no longer declares is stale,** and prune deletes it. `TestChangedNamesAnUndeclaredLayer`.
- **The hasher's paths have tests,** and its `go list -m` a timeout. `TestCodeFailureNamesTheRoot`, `TestCodeOfAModuleReplacedByADirectory`, `TestCodeFromASubdirectory` and `TestHasherGivesUpOnAGoToolThatHangs`.
- **Taking a named layer deletes the older keys of its name.** `TestOlderKeys`, and `TestLayerNamed`, which takes one by a test and one by `virga env snapshot create` and finds one each time.
- **A named layer is taken only on a layer the setup builds,** and not on `empty`. `TestCheckTakenOn`, and `TestLayerNamed`, whose `virga env snapshot create` on a named layer exited 2 with the machines still running.
- **What changed says when a named layer was taken by `virga env snapshot create`,** in place of a list of every package of the test's. `TestDiff` in `layer`.

`virga test` and real topologies put people's own shells, remotes and keys in front of Virga, and these fixes come with them:

- **`virga env shell` holds its signals for its configuration's whole life,** section 9, and an external command's run from its interrupt on, section 7.1, so a second Ctrl-C leaves no key behind. `TestShellHoldsItsSignalsUntilTheConfigurationIsGone`, `TestShellInterruptedWhileItsConfigurationIsWritten`, `TestShellNeverStartsOnceItsRunIsCancelled` and `TestCommandInterruptedTwice`.
- **`virga env shell`'s help says `virga env continue` runs outside it,** since the configuration has no `virga` remote. `TestShellHelpSaysContinueRunsOutside`.
- **A target named `local` is refused with exit code 2,** section 7.1. `TestCommandOnATargetNamedLocalIsRefused`.
- **A command gets a client key it can use,** one with a password included, section 7.1. `TestClientConfigOfAPasswordProtectedKey` and `TestAKeyWithAPasswordNeedsATerminal`.
- **`harness/probe` builds for darwin,** which `just check` shows.
- **Two first creates without `--pool` don't race on the pool,** section 5.2. `TestEnsurePoolOfTwoFirstCreates` and `TestEnsurePoolKeepsTheCreateError`.

**Proven by:**
- A `virga/` directory in a second repository builds through the launcher and passes its scenario. `TestAdapterInitAndTest`, its `build`, `init` and `scenario` steps: the launcher built from the checkout created an adapter with `virga init --virga`, and `virga test` built an environment to `clustered` and passed `TestClusterForms` in 375.5 seconds. In `adapter`, `TestFind`, `TestFindPassesOverADirectoryWithNoGoMod`, `TestFindPassesOverADirectoryItCantSearch`, `TestFindPassesOverVirgasOwnCheckout`, `TestFindTakesAGoModItCantRead`, `TestBuild`, `TestBuildFailsWithGosErrors`, `TestBuildOfTwoDirectories`, `TestBuildsDontOverlap`, `TestBuildWithoutTheGoTool`, `TestBuildWorksInItsOwnDirectory`, `TestInit`, which also breaks the `topology.yaml` it created, `TestInitRefusesADirectoryThatExists`, `TestInitRemovesWhatItWroteWhenTidyFails`, `TestTestRunsTheScenarios`, `TestTestWithoutTheTagRunsNothing` and `TestTestInterrupted`. In `cli`, `TestInitInsideAnAdapter`, `TestInitNeedsAVersion`, `TestInitRefusesABadName`, `TestInitRefusesWhatIsntACheckout`, `TestTestNeedsAnAdapter`, `TestTestTakesNoTarget` and `TestAModuleNamedTestIsRefused`.
- An edit in that repository's own module makes the layer it builds stale and names the package. `TestAdapterInitAndTest`'s `stale` step: an edit of the module `note`, which takes part in the bootstrap, made `clustered` stale with `package <name>/virga/note changed`. `TestWantedReadsACommandFromItsDirectory` and `TestCommandRunsFromTheRunsDirectory` for a command's path.
- A node installs from a raw image that `media` built. `TestInstallFromMedia`: a machine with the image on a disk installed in 53.6 seconds, and 74.0 seconds later the node answered at the static address of its `network` seed, trusted the certificate of its `incus` seed and answered 403 to another. In `incusos`, `TestMedia`, `TestMediaCommand`, `TestMediaRefuses`, `TestMediaRefusesAnOutputThatExists`, `TestMediaOfAnIndexSignedByAnother` and `TestFailedMediaLeavesNoFile`. In `seed`, `TestInject`, `TestInjectRefuses`, `TestTar`, `TestRealSeeds`, `TestRealSeedsKeepWhatTheHardwareSets` and `TestRealSeedsRefuse`. `TestRaw` in `release` and `TestLocalCommand` in `cli`.
- A real bootstrap reaches nodes that have no remote, adds one and moves what was kept, on fakes alone. In `cluster`, `TestBootstrapARealCluster`, `TestAddTheRemote`, `TestAddTheRemoteThroughTheRemote`, `TestAddTheRemoteLeavesAnotherClustersRemote`, `TestAddTheRemoteKeepsAStoredCertificate` and `TestAddTheRemoteWithoutAConfiguration`. In `module`, `TestObserveARealClusterWithATopology` and `TestRehome`. In `runtime`, `TestForTopology`, `TestForTopologyRefuses`, `TestFormingThroughARemoteOfNoClusterIsRefused`, `TestARunThroughTheRemoteSeesTheBootstrapUnfinished` and `TestResumeOfABootstrapThatFormedItsCluster`. In `cli`, `TestFormsTakesAClusterTheClientLacks`, `TestFormsRefusesARemoteOfNoCluster`, `TestResumeOfAFormingOperationIsBuiltFromTheTopology` and `TestResumeOfAnyOtherOperationPinsTheCertificate`.
- A real topology's secrets stay out of the model and out of the errors about its file. `TestTheModelHasNoHardware` in `cli`. In `topology`, `TestWithoutHardware`, `TestParseSaysWhereTheYAMLIsWrong`, `TestHardwareRoundTrips`, `TestMustParse`, `TestReal`, `TestEndpoint` and `TestValidateAddresses`.

`just system` ran on 2026-12-22 at `7499572`, on a host with Incus 7.6, its 26 tests passing in 5027 seconds. `TestAdapter` took 382 seconds and `TestMedia` 131, with the raw image in the store, both on release 202612192303. `TestLayers` took 1466 seconds on releases 202612151427 and 202612192303, `TestLoseANode` 1414 on 202612192303, and `TestUpdate` 611 from 202612151427 to 202612192303.

**Settles:**
- The launcher's rebuild check is Go's own build cache, section 7.1. The layer keys' hashing can't stand in for it: it covers only the module the running binary was built from, and neither build tags nor the platform.
- A real bootstrap's record stays under `remote:<name>`, and its last step moves what the modules kept to the cluster's fingerprint, section 5.6.
- In the `virga` binary a command spec's relative path resolves against `VIRGA_DIR`, for its key and its run, and against the working directory when that isn't set, section 7.1. In a scenario it resolves against the adapter's directory, section 10.1.
- IncusOS installs from a disk on which no write succeeds. In `TestMedia` the host refused every write and the node took the disk for writable, so what IncusOS does with a medium it knows to be read-only wasn't seen, section 15.2.

### Phase 8: system tests in CI

**Delivers:** a runner set up as section 3.3 says, and the workflow files of Test release and Nightly, section 10.2, which share one composite action and run on it. Test release is started by hand and tests the newest stable release or the version given, a daily build included. Nightly tests the newest build on upstream's `daily` channel and skips one that has passed. `test/ci`, the commands the action's steps run, and `test/pick`, which decides what a run takes: the channel the newest release comes from, `VIRGA_CHANNEL` for a test run, and the pair a test that needs two releases takes. The store also keeps, for each release, the index in which it was the newest on a channel, section 5.3. The runs wait for one another, delete the environments an earlier run left and keep a failed run's logs and summary. A run that passes deletes from the store the releases the tests no longer take. `docs/TESTING.md` says how to start a run.

The forge starts a workflow only once its file is on the default branch, section 10.2, so the two workflow files and the action went to `main` ahead of the rest, Nightly without its `schedule` trigger, which the phase's branch adds.

These fixes come with it:

- **Fetching a release keeps the index it was the newest in,** section 5.3. `release.Store.Ensure` replaces a release's `index.sjson` with upstream's whenever upstream lists the release, so the index an offer needs has a file of its own, and a directory that held `index.sjson` alone loses nothing. `TestEnsureKeepsTheIndexAReleaseWasNewestIn`, `TestNewestOfAReleaseUpstreamPruned`, `TestNewestFallsBackToTheStoredIndex` and `TestEnsureSavesTheNewestIndexAStoreHeldAsItsOnlyOne`.
- **An offer takes the channel its release is the newest on,** `stable` before any other, section 5.3, so a daily build is offered on `daily`. `TestOfferChannelPrefersStable`, `TestMirrorServesTheIndexOfItsChannel`, `TestOfferOfADailyBuildGivesTheNodesItsChannel` and `TestOfferRefusesAReleaseThatWasNeverNewest`.
- **An environment can't be named `local`,** section 5.8. The Incus client keeps that remote name for itself, so the environment's external commands and `virga env shell` would be refused, section 7.1. `virga env create` and `harness.Start` refuse the name before they touch anything, and a topology may carry it under another environment's name. `TestCheckNameRefusesLocal`, `TestEnvCreateRefusesTheNameLocal` and `TestVariablesRefuseLocal`.
- **A reinstall installs the release the other nodes run,** records it as the environment's, and refuses with exit code 2 and nothing changed while they run more than one, section 5.9. `user.virga.release` stays the release the environment was installed or restored on and an update doesn't change it, so a node rebuilt after an update would otherwise be installed on the release its cluster has left. `TestRunningIsWhatTheOthersReport`, `TestRunningOfNodesThatDiffer`, `TestRunningWithNoOtherNode`, `TestRunningLeavesOutNodesWithNoSay`, `TestReinstallTakesTheOthersRelease` and `TestReinstallRefusedChangesNothing`. `TestUpdateFromThePreviousStable`'s `reinstall` step reinstalled node-3 after the update and found it on the release the others ran, 202612192303, and the environment recorded at it.
- **`just check` fails on a govulncheck finding,** section 4.2, since Virga reaches every real cluster over `net/http`. `TestGovulncheckFailsOnAFinding` and `TestGovulncheckPassesWithNone`.
- **`just check` keeps a workflow's inputs and variables out of its `run:` lines,** and the pre-commit hook lints the action with the workflows, section 4.2. The `release` input reaches the tools through the environment alone.
- **`just system` hands its arguments to `go test` as separate words,** section 4.2. A pattern such as `'TestCLI|TestInstall'` was split at its `|` by the recipe's shell.
- **Evacuate and restore ask again on Incus's 500 `Target cluster member is unavailable`,** section 6.2. A run of `just system` at `7c05797` failed on it in `TestUpdate`'s `pieces` step, `step restore node-3: Target cluster member is unavailable`, about 70 seconds into the detached update. `TestRebootSteps` has a restore answered with it.

**Proven by:**
- A run started for a branch passes on the runner on the newest stable release. Test release, started by hand for this phase's branch with no release named, passed at `bb35e65` on 202612192303, below. Not shown yet: a run given a daily build's version.
- `VIRGA_CHANNEL` picks a channel's newest release, and a release's pair is the newest stable one older than it, on an index whose newest stable release is newer than its newest daily too. In `release`, `TestIndexOn`, `TestResolveTakesTheChannelsNewest`, `TestResolveOfAChannelUpstreamLacks`, `TestStableBefore`, `TestStableBeforeTakesAStoredRelease` and `TestStableBeforePassesOverADirectoryWithNoIndex`. In `test/pick`, `TestForOnStable`, `TestForOnDaily`, `TestForWhenTheNewestStableIsNewerThanTheNewestDaily`, `TestForANamedDailyBuild`, `TestForOfAReleaseWithNoneOlder`, `TestPair`, `TestForRefusesWhatIsNoVersion` and `TestForOfAChannelUpstreamLacks`. In `harness`, `TestVariablesHaveTheChannel`.
- A build that upstream has pruned is still taken from the store, on store tests alone: `TestNewestOfAReleaseUpstreamPruned` and `TestForOfAStoredReleaseWhenUpstreamCantBeRead`. Not shown yet: a run on the runner of a build upstream no longer lists.
- A run that passes prunes the store and records its release, and a run that fails deletes nothing, on tests: `TestPrune`, `TestPassedPrunesAndRecords`, `TestPassedKeepsANewerRecord`, `TestPassedOverwritesWhatIsNoVersion`, `TestPassedFileIsBesideTheStore`, `TestPassedRefusesWithoutItsVariable` and `TestCleanRefusesWithoutItsVariable`. On the runner the run that passed recorded its release: `passed-stable` held 202612192303 afterwards, and no machine was left. It had nothing to delete, since the store held the two stable releases it took and no other, before it and after it. The run that failed had left those two and no `passed-stable`. Not shown yet: `passed` deleting a release on the runner, and what a nightly that passes leaves.
- `clean` unlocks and deletes an environment whose lock a holder on another host has, and leaves what isn't Virga's. `TestCIClean`, on the workstation and on the runner. Not shown yet: a run cancelled midway, and the next run's `clean` on what it left.
- A run that fails ends red with its summary. The first run on the runner ended red on `TestUpdate`'s `delete` step, below, and printed its summary: release 202612192303, channel `stable`, the older release 202612151427, Incus 7.8, QEMU 11.2.0 and the firmware's version as the runner's command gave it. `TestSummary` and `TestTakenPrintsOutputLines`. The artifact's upload failed, since the action pinned the upload action at a commit without the forge's own patch. The pin is corrected, and no failed run has shown the upload since.
- The nightly's skip goes by the file, on `TestSkips` alone.

`just system` ran on 2026-12-23 at `10d5a04` on the development workstation, on an existing pool, its 27 tests passing in 5060 seconds on release 202612192303, with 202612151427 as the older one. `TestLayers` took 1523 seconds, `TestLoseANode` 1364, `TestUpdate` 717, its `reinstall` step 184 of them and `virga env reinstall` itself 1 minute 50 seconds, `TestAdapter` 364, `TestBootstrap` 283, `TestCLI` 248, `TestInstall` 154, `TestEnvCreateRace` 134, `TestMedia` 123, `TestPinHoldsThePreviousStable` 107, `TestSecureBootIsDetected` 25 and `TestCIClean` 2.

Test release ran twice on the runner the same day, for this phase's branch with no release named, on the same two releases. The first run, at `1c7cdab` on Virga's own loop pool, passed every test but `TestUpdate`'s `delete` step, a bug of the test: it asked Incus about the pool the unresolved setting names, which is empty where `VIRGA_POOL` is unset, and the workstation sets it. The tests took 6835 seconds, the older release's download among them, `TestUpdate`'s `reinstall` step 266 and `virga env reinstall` itself 2 minutes 59 seconds. The second run, at `bb35e65` with the step corrected and on a btrfs pool that has a disk to itself, passed: 26 tests, and `TestSecureBootIsDetected` skipped as it does on a host that takes `false`. `just system` took about 112 minutes and the job 1 hour 52 minutes. `TestLayers` took 1891 seconds, `TestLoseANode` 1674, `TestUpdate` about 1025, in which `virga env reinstall` itself took 3 minutes 10 seconds and the `reinstall` step's own time wasn't read, `TestAdapter` 498, `TestBootstrap` 422, `TestCLI` 335, `TestInstall` 261, `TestEnvCreateRace` 202, `TestMedia` 171 and `TestPinHoldsThePreviousStable` 164. Before any workflow ran, the host tests, `TestInstall`, `TestCLI` and `TestBootstrap` passed on the runner by hand.

Not run yet, and left to the first nightlies:

- Test release with a daily build's version.
- The nightly started by hand, on the newest daily build with the newest stable release older than it.
- Two runs at once, of which the second waits.
- A run cancelled midway, and the next run's `clean`.
- A run that fails with its artifact.
- A rerun of a daily build that upstream has superseded, from the runner's store.
- The scheduled nightly and its skip, which can run only once `nightly.yml` with its `schedule` trigger is on the default branch.

**Settles:**
- Whether Virga needs more of the job's environment than sections 3.3 and 10.2 name: the runs showed nothing more. The suite passed on a runner set up as section 3.3 says, with the Actions variables it names, and the workflows set nothing up.
- Which `VIRGA_SECUREBOOT` the firmware the daemon's Incus ships with takes, section 5.2: `false` on the runner, whose Incus 7.8 is Zabbly's package with its own QEMU 11.2 and firmware. `TestInstall` passed there with the variable unset. With `true` the install failed after its 5 minutes, the console's last lines holding `Access Denied -- rejected probably by Secure Boot`, so a wrong `true` ends without an error that names the setting, sections 5.2 and 13.
- How long `just system` takes on the runner: about 112 minutes, 1.32 times the workstation's 84. The pool made no measurable difference. The run on the disk's own pool was about two minutes quicker than the one on the loop pool, which the first run's download explains. Over the second run the runner's 6 CPUs were sampled every 30 seconds: 63% of their time was idle, I/O wait was 0.6% on average and 5% at most, and 11 of 224 samples were busy at or above 80%. Neither the disk nor the number of CPUs bounds the run. `just system` stops at 150 minutes for it, and the job at 170.
- Whether a daily build installs under the pin as a stable release does, section 5.3: open. No run has installed one, and the first nightly shows it.

Where the workstation's 84 minutes go:

| Where | How much |
|---|---|
| power-offs | Ten a run at about 163 seconds each, about 27 minutes. Nine of them, of three members, took 142 to 181 seconds. The last member stopped answering 29 to 39 seconds after its request and the last wait took 20 to 25 seconds more. Most of the rest is Virga observing members it has turned off, which phase 9c ends. |
| builds of `installed` | Eight a run at about 150 seconds each, about 20 minutes. `clustered` is built 5 times. Section 13 has layers shared between a run's tests. |
| `TestLayers` and `TestLoseANode` | 48 minutes together, with many of both in them. |

### Phase 9a: a repository's code is applied

`examples/cluster-basic` is a complete small repository on the reference topology that uses each part of the seam once: its cluster forms, its root is applied, and a placement edit moves its instance. It keeps its state in a local file and its secret in a file git ignores.

**Delivers:** the staged copy from git's list, the seam manifest, the environment written from the machines' facts and placement edits, section 7.3. The `tofu` module with its override of the backend, section 6.6, whose state travels with the layers, section 5.5. The staged files in the key of each layer built from them, section 5.7. The refusal of an environment or a cluster named `images`, sections 5.8 and 7.1. `examples/cluster-basic`, and `just example`, which runs it, section 10.2.

The first real run of the example brought one fix with it:

- **`virga env start` waits until every member reaches the others,** section 5.8. After a cold start one member can still refuse to pass a request to another, so the scenario's apply failed as Incus copied the instance's image from one to the other. `TestAskPeers`, `TestAskPeersAsksAStalledMemberAgain`, and `TestClusterPowerOffAndOn`'s `start` step, which finds the wait's line.

**Proven by:**
- The root applies to an empty cluster, and a placement edit moves its instance. `just example cluster-basic`, its `scenario` step: `virga test` built the environment to `platform`, the apply adding 6 resources, and `TestPlacementMovesTheApp` found the cluster healthy and `app` running on node-2, set `app_member` to node-3 with `c.Placement`, applied again and found it running there. In `seam`, `TestStage`, `TestStageAppliesEdits`, `TestCheckEdits` and `TestValues`. In `runtime`, `TestWorkspaceStages`, `TestWorkspaceAppliesTheRunsPlacement`, `TestWorkspaceRefuses`, `TestWorkspaceHoldsInterrupts` and `TestFactsOf`. In `harness`, `TestPlacementFailsAtTheCall`. In `tofu`, `TestApplyRunsInitThenApply`, `TestApplyGivesTofuTheListedEnvironmentAlone`, `TestApplyInterrupted`, `TestGates` and `TestEntriesAddsToAnotherPlan`.
- Virga reads a file git doesn't list only in section 7.3's two cases, and a test writes its own secrets. The `marker` and `nowhere` steps, with a real `secrets.auto.tfvars` in the copy that no one can open. `TestListNeverOpensAnIgnoredFile`, `TestListTakesAnIgnoredDirectoryNothingMayRead`, `TestListSkipsFilesBehindALink`, `TestStageWritesASecretsFileGitIgnores`, `TestStageRefusesWhatChanged` and `TestReadFollowsNoLink`.
- What git would commit is staged, and what doesn't fit is refused and named. `TestListTakesTrackedAndUntracked`, `TestListTakesTheWorkingTree`, `TestListReadsOddNames`, `TestListRefuses`, `TestListRefusesAnEmptyList`, `TestListRefusesWhenGitWarns`, `TestListDropsEveryLocalVariable`, `TestValidate`, `TestCheckFindsAForgottenFile`, `TestCheckNeedsAFileInTheRoot`, `TestCheckNeedsRealPaths`, `TestCheckNeedsThePlacementFile`, `TestStagedLeavesOutTheEnvironmentAndTheAdapter` and `TestStageEmptiesOnlyACopy`.
- A directory in no git checkout is refused before anything changes. The `no checkout` step. `TestListRefusesOutsideACheckout`, `TestListWithoutGit`, in `cli` `TestEnvCreateOutsideACheckoutIsRefused` and `TestAnOperationOutsideACheckoutIsRefused`, and in `runtime` `TestAnOperationOfASeamUserChecksTheRepositoryFirst` and `TestARepositoryThatChangesAfterTheCheckFailsItsStep`.
- An edit of the root makes `platform` stale and nothing else, and an edit of a scenario makes nothing stale. The `stale` step. In `layer`, `TestWantedTakesTheStagedCopy`, `TestWantedAsksForTheStagedCopyOnce` and `TestWantedPassesOnAStagingRefusal`. `TestStagedGivesOneInputPerFile`, `TestSum`, `TestPackages`, `TestALayerWhoseRepositoryCannotBeStagedHasNoKey` and `TestALayersBuildHoldsWhatItStagesToItsKey`.
- The state travels with the layers, and an apply that fails leaves it to the next one. One that is cut short leaves the state file as tofu last wrote it, section 5.5. The scenario's second apply started from the state that the build of `platform` kept, and replaced the one instance. `TestApplyKeepsTheState`, `TestApplyKeepsTheStateOfAFailedApply`, `TestApplyMarksItselfInFlight`, `TestApplyAfterOneCutShort`, `TestApplyOverTheAllowance`, `TestApplyLosesNoStateOverTheAllowance`, `TestApplyWithNothingKeptStartsFromNoState`, `TestApplyKeepsAStateThatTofuEmptied`, `TestApplyNeverKeepsAFileThatIsNoState`, `TestApplyWhoseStateFileIsGone`, `TestApplySavesAnErroredState`, `TestApplyThatCannotPutTheStateBack` and `TestApplyThatCannotMoveABrokenStateAside`.
- A test never uses the root's own backend, section 6.6. `TestTheOverrideReplacesARemoteBackend` with the real tofu, `TestApplyRefusesAnOverrideFileOfItsName`, `TestApplyRefusesAnOverridesBackend`, `TestApplyStopsWhenTofuChoseAnotherBackend` and `TestApplyLeavesTheStateOfTheRepositoryOut`.
- A setup without the manifest its modules need, and a name the client configuration takes, are refused. `TestASetupWhoseModuleNeedsASeamIsRefused`, `TestASeamThatDoesNotValidateIsRefused`, `TestStartRefusesASetupWhoseModuleNeedsASeam`, `TestAnEnvironmentNamedImagesIsRefused` and `TestClientConfigListsTheImageServer`.
- The example is what `virga init` writes, plus the seam. `TestExamplesKeepWhatInitWrites`.

`just example cluster-basic` passed at `db55f7f` in 631 seconds, with nothing there before, on release 202612192303. The build of `installed` took 116 seconds, of `clustered` 225 and of `platform` 228, of which 9 were the apply and 182 the power-off. The scenario's second apply took 7. It passed again at `e536dce` in 640 seconds on the same release, with a secrets file that no one can open and each staging of `platform`'s build held to its key. The build of `installed` took 121 seconds, of `clustered` 200 and of `platform` 266, of which 8 were the apply and 211 the power-off. The scenario's second apply took 7. `just system` ran at `db55f7f`, its 27 tests passing in 5290 seconds.

**Settles:**
- Where the tofu state lives, section 5.5, what a directory that isn't a git checkout gets, sections 5.7 and 7.3, and how a module's use of the staged copy reaches a layer's key, section 5.7.
- What the state takes: `examples/cluster-basic`'s is 1336 bytes as stored, 2% of the allowance, and `platform`'s manifest with it 14074 bytes. Incus takes a project's config value of 65536 bytes, the allowance's size.
- Incus takes a `physical` network named `uplink`, made on each member with that member's interface `uplink` as its parent and then for the cluster, and runs an instance with a NIC on it.
- The provider at 1.2.1 replaced the instance on the placement edit, 1 added and 1 destroyed, section 6.6.
- Whether every member reaches the others once a power-on is done: not always. In `just system` 3 of 16 starts met `Target cluster member is unavailable` in the wait of `virga env start`, and its next round found it gone.

### Phase 9b: a cluster with LINSTOR bootstraps

linstor's bootstrap part on `examples/cluster-linstor`, where the controller is an instance the example's tofu code creates in the middle of bootstrap. The controller's version is read from the members' satellites.

**Delivers:** the linstor module's observer and checks, without `NoDrift` and the size of a DRBD device, its seed and its parts in bootstrap and join. The hook through which your module brings the controller by applying your code. `StagedMatchesController`, section 6.4, on IncusOS's `friendly_version` for `incus-linstor`. `examples/cluster-linstor`. `virga init` writes no `release` for an empty one, and an absent `release` and an empty one are the same: `TestInit`, in `topology` `TestParseAppliesDefaults`, and `TestExamplesKeepWhatInitWrites`.

linstor's seed is the first a module adds, and a real node gets it from an install image, so these come with it:

- **A module has a part in every node's seeds,** those of `virga incusos media` among them, sections 5.4 and 6.2. The command built a node's seeds from its `hardware` alone, so a real node would have lacked `incus-linstor` unless its topology named it. In `module` `TestSeedsOf`, in `install` `TestSeedsTakeTheModulesApplications`, in `seed` `TestRealSeedsTakeAModulesApplication`, in `linstor` `TestSeeds`, and `TestMediaCommand`, which finds a module's application in the image. `TestInstalledIsKeyedByTheModulesApplications` in `layer`.
- **`virga incusos media` refuses a second primary application,** section 6.2. The command puts `incus` first, and IncusOS rejects a list with another primary beside it on the installed machine. `TestRealSeedsRefuseASecondPrimaryApplication`.
- **A real node joins a cluster that is formed,** held to the certificate it presents until it is a member, section 7.2. It stayed unread before, since Virga expected the cluster's certificate from it, and `virga cluster join` refused it. On fakes: `TestObserveARealNodeThatIsNoMember` in `module`, `TestOperateHoldsANodeToWhatThePlanSaw` in `runtime`, `TestJoinOfARealNode`, `TestJoinPinsWhatThePlanSaw` and `TestJoinNotesTheFingerprint` in `cluster`, `TestOfferOfAnOutsider`, `TestAnOutsidersFallbackPortIsNoOthers` and `TestNoCheckTakesAnOutsidersWord` in `incusos`, `TestEnableAsksTheJoiningNodeByItsOwnCertificate` in `linstor` and `TestStatusMarksANodeOnItsOwnCertificate` in `cli`. Not shown yet: a join of real hardware, section 11.2.
- **The image trusts the certificate its cluster is reached with,** with `--remote`, section 6.2. The image had the client's own `client.crt` alone, so a node made for a cluster whose remote has a certificate of its own didn't trust the one the join presents. `TestMediaTakesTheRemotesCertificate` and `TestMediaOfARemoteTheClientLacks`.

The second example meets what was written with one in mind, and these come with it:

- **`just example` runs an example of any shape,** section 10.2, `examples/cluster-linstor` among them. `just example all`, below.
- **The test that holds an example to what `virga init` writes takes a module with dependencies of its own,** whose `// indirect` lines in the example's `go.mod` init doesn't write. `TestExamplesKeepWhatInitWrites`.
- **`examples/cluster-linstor`'s README says how to use a copy,** as `examples/cluster-basic`'s does, and nothing of how Virga's own checkout runs it.

These are for a node rebuilt under its old name, which may still hold its old pools while LINSTOR still lists a storage pool on it:

- **`--wipe <node>:<drive>` names a drive of any module's pool,** in a join as in a bootstrap, section 6.3. The gate `topology` asks each module that implements `cluster.DriveOwner` for its drives, and linstor answers with its section's. In `cluster` `TestWipeNamesADriveOfAnyModulesPool`, in `linstor` `TestWipesADriveOfTheNode` and `TestWipeOfADriveLINSTORIsNotOn`.
- **The gate `LINSTOR lists no old storage pool on <node>`** refuses a node without the IncusOS pool `linstor` while LINSTOR still lists its storage pool `linstor` on it, for the founder as for a joining node, section 6.4. `linstor node lost` clears it, and with `--wipe` for the drives of its old pools a rebuilt node can then join by hand. In `linstor` `TestJoinGateOnAStoragePoolLINSTORStillLists` and `TestBootstrapGateOnAStoragePoolLINSTORStillLists`. Not shown: a node rebuilt under LINSTOR on a cluster, which phase 13c has.

An apply runs a repository's code on the machine that runs Virga, and this narrows what that code reaches:

- **A root's providers are named in the seam manifest, and tofu runs with a fixed environment,** sections 6.6 and 7.3. A provider the manifest doesn't name is refused before tofu fetches any. tofu's environment is an allowlist, its CLI configuration is Virga's, with `provider_installation { direct {} }`, and the default remote of the client configuration it gets is the environment's. In `tofu` `TestApplyRefusesAProviderTheManifestDoesNotName`, `TestApplyStopsWhenTofuNamesNoProviders`, `TestAProviderOfALocalModuleIsRefusedUnfetched`, `TestAPlantedProviderIsNeverStarted` and `TestALocalExecReachesTheEnvironment`, in `seam` `TestValidate`, in `runtime` `TestClientConfigOfAnEnvironment`, and `TestApplyGivesTofuTheListedEnvironmentAlone`, which phase 9a names too.

**Proven by:**
- A cluster comes up with LINSTOR, whose controller the example's tofu code creates in the middle of bootstrap. `just example cluster-linstor`, its `scenario` step: `virga test` built `clustered`, in which the bootstrap switched on node-1's satellite, applied the controller's instance, installed `linstor-controller` 1.35.3, the version the three nodes had staged, applied the setting, registered node-1 and created the pool `remote`, and then joined node-2 and node-3 with a satellite and a storage pool each. In `linstor`, `TestBootstrapPlan`, `TestBootstrapGates`, `TestBootstrapGatesHoldBeforeAController`, `TestBootstrapWithoutTheSection`, `TestBootstrapWithNoHook`, `TestVersion`, `TestControllerAtAnotherVersionFailsAtOnce`, `TestBootstrapIsDoneOnTheRecordedModel`, `TestEnableTheSatellite`, `TestRegister`, `TestRegisterRefusesANodeAtAnotherAddress`, `TestCreateTheStoragePool`, `TestCreateTheIncusPool` and `TestSettingsOf`. In `cluster`, `TestBootstrapFounder` and `TestCreatePoolAgainAfterAFailure`.
- A joining node is a satellite before it joins, and the join answers for LINSTOR's pool. The same run's two joins. `TestJoinPlan`, `TestJoinResumesAfterTheSatelliteCameOnline`, `TestJoinGateRefusesAnotherVersion`, `TestJoinGateHoldsWithTheKeyUnset`, `TestJoinGateRefusesAWrongSection` and `TestMemberConfig`, and `TestJoinSendsAModulesMemberConfig` in `cluster`. `TestJoinOfADisklessNode`. Not shown yet: a diskless node, more than one drive or a layout on a virtual cluster, which are in unit tests alone.
- An app runs on LINSTOR on either member the placement names. `TestAppRunsOnLINSTOR` starts from `clustered`, applies the root, and finds `app` running on node-2 with its volume in use there and nowhere else, `Synced` and `Agrees` holding. It sets `app_member` to node-3 with `c.Placement`, applies again and finds the same there. The provider replaced the instance, 1 added and 1 destroyed, so each time it is a new volume. Not shown: a volume that follows its app.
- The model has what the controller, the nodes and Incus say, and the checks judge it. The `record` step recorded `test/models/linstor.json` from the example's cluster, and `TestChecksOnTheRecordedModel` runs on it. `TestSynced`, `TestSyncedWithASatelliteStillToReboot`, `TestSyncedWithASatelliteThatBootedAnotherVersion`, `TestSyncedWhenUnread`, `TestSatelliteOnline`, `TestIdle`, `TestAgrees`, `TestStagedMatchesController`, `TestControllerAnswers`, `TestChecksWithoutAController` and `TestChecksWithoutACluster`. `TestObserveReadsTheController`, `TestObserveFindsTheControllersInstance`, `TestObserveAControllerThatDoesNotAnswer`, `TestObserveUnreadMembers`, `TestObserveNamesIncusVolumesAsLINSTORDoes`, `TestObserveLeavesOutSecrets` and `TestClientTakesNothingFromTheShell`.
- A repository's module takes part in a bootstrap through linstor's hook, in the help, in the key and in the check of the repository. The `stale` step finds `clustered` stale after an edit of `virga/controller`. In `op` `TestTakingPartThroughAnother`, in `layer` `TestWantedTakesAModuleThatTakesPartThroughAnother`, in `runtime` `TestAModuleThatTakesPartThroughAnotherGetsItsWorkspace`, in `cli` `TestOperationHelp`, and in `linstor` `TestTakesPartThrough` and `TestBootstrapCallsTheControllerHook`. The example's own tests: `TestControllerEntries`, `TestPlacementMustNameTheFounder`, `TestInstallScript`, `TestInstallThatEndsAtTheDeadlineIsDone` and `TestInstallRunsAgainAfterAFailure`.
- A bootstrap that can't fetch the controller's package stops with the script's words, and a resume finishes it. By hand at `b819c63`, with `packages.linbit.com` cut off by an ACL on the environment's bridge: `install linstor-controller 1.35.3` failed after 2 minutes 15 seconds with `install.sh exited with 2` and curl's `Failed to connect to packages.linbit.com port 443`, and the error named `virga operation resume`. With the host reachable again the resume ran that step and the rest in 1 minute 50 seconds, and the three postconditions held. At `244a160` the same cut in a layer's build failed `virga test` in 3 minutes 11 seconds and left no snapshot of `clustered`, and the next `virga test` passed in 7 minutes 32 seconds, from `installed`. Those runs gave the instance the script on stdin. The module hands `install.sh` over as an argument of `sh -c`, so nothing the script runs can read it from stdin. Not shown live: a repository that answers and lacks the version, which `TestInstallScript` has with stubbed commands.

`just example all` passed at `cc53b94` in 20 minutes 13 seconds on release 202612192303, with satellites and controller at 1.35.3: `cluster-basic` took 622 seconds and `cluster-linstor` 591. In `cluster-linstor` the build of `installed` took 136 seconds and of `clustered` 347. Of those the bootstrap took 138, the controller's instance 20 of them and its package 56, and the power-off 178. The scenario's two applies took 14 and 10. The copy of `examples/cluster-linstor` that `just example all` staged differs from `cc53b94`'s, beyond what the test writes itself, in the description of the variable `linstor_controller_member`, from which tofu applies nothing. `just system` ran at `072bc2e`, which differs from `cc53b94` in this specification alone, with that description uncommitted in its tree too, in a file that no system test reads. All 27 tests passed in 5317 seconds. `984dcd6`, which neither run had, changes code, so that `virga init` writes no empty `release` and `examples/cluster-basic`'s topology has none, and `437dd72` adds a test of it. At `437dd72` `just check` and `just test` passed, `just example cluster-basic` passed in 705 seconds on release 202612192303, and `just system -run '^TestAdapter$'` in 381 seconds. `just system` as a whole and `cluster-linstor` didn't run there. `just example cluster-linstor` passed at `b18d261` in 10 minutes 16 seconds on release 202612192303. LINSTOR was first brought up by hand, on release 202612151427.

**Settles:**
- **How a node that isn't a member is trusted on a cluster that is formed:** by its fingerprint, section 7.2. The plan notes the certificate the node presents, the run holds the node to it, and a resume to the one its record has. Bootstrap verifies no server for its whole run, section 12.
- **Which kind of storage pool LINSTOR gets:** `ZFS_THIN`. On `ZFS`, which reserves a volume's whole size, Incus's instance with a volume of the default size was refused on the 4 GiB drive: `Not enough available nodes`, and `the storage pools have to have at least '10485760' free space`, in KiB.
- **The satellite's version:** `friendly_version` is the staged one. When the daily build 202612222003 was staged it changed from 1.35.3 to 1.36.0 about 2 seconds after the application's `version` did, before any reboot. After the reboot the satellite read `VERSION_MISMATCH`, with `OFFLINE` for up to 10 seconds at a reconnect.
- **When a satellite can be used:** it listens 2 to 4 seconds after its service is switched on, and LINSTOR takes its registration before that. In the example's runs it became `ONLINE` within 30 seconds of the registration. Until then LINSTOR refuses its storage pool, `The satellite does not support the device provider ZFS`. IncusOS's `state` of the service was empty throughout.
- **Whether a join has to answer for LINSTOR's pool:** Incus takes one that doesn't, and the member then has no `source`. linstor answers it, so every member has the same.
- **Why the controller isn't on a cluster network:** its NIC is `bridged` on the members' interface `uplink`. A cluster of one member does make a `physical` network, but each later join then has to answer the network's `parent`, section 6.3.
- **Whether Incus counts a pool on LINSTOR as remote:** after a bootstrap node-2 and node-3 did, and the founder didn't until its Incus restarted. Its `storage_supported_drivers` lacks `linstor` until then. The cluster module takes that list from the one member that answers its read, and counts a pool of that driver as remote whatever it says, section 6.3.
- **What the controller's package needs:** `linstor-common` at the same version named with it, or apt takes the newest. Debian 13's cloud-init refuses `default` as a route's destination.
- **What golinstor leaves out:** the replication states of a replica's peers, which LINSTOR's REST API gives. The module reads `GET /v1/view/resources` itself for them.
- **Whether the joins of one bootstrap meet `Target cluster member is unavailable`:** none did, 19 to 44 seconds apart in `cluster-linstor` and 3 in `cluster-basic`.

### Phase 9c: faster system tests

A stage between two phases that changes how long Virga's own tests take, proven by `just system` on the reference topology.

**Delivers:** a probe on a step and on a wait, section 5.6. The power-off asks a member it has turned off at its own address alone and observes the cluster once, section 6.3. A power-on takes an app that Incus lists in `Error` as not read yet whatever its member's status, section 6.3, since after any stop of the whole cluster Incus lists members `Online` that don't answer yet, and the quicker power-off made the system tests meet it. The remedy of the power-on's first wait restarts Incus on a member that is `Online` and whose pools weren't all read too, when its journal shows it lost the leader, section 6.3. What the stage found and didn't build is in section 13.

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

### Phase 9d: focused system tests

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

The full run's 35 tests passed in 4421 seconds, 188 more than the 4233 of the run at `64764bf`. The likely cause, which wasn't measured: the run restores `clustered` 18 times, and a test on the kept environment that goes on through `harness.Start` restores it twice, once in `keptAt` and once in `harness.Start`, section 13. None was skipped. `TestInstallDetectsSecureBoot` skips where `VIRGA_SECUREBOOT` isn't true, and on the workstation it is. The run began by deleting the kept environment and said so before its first test. `installed` was built 8 times and `clustered` 5, one of each for `sys-kept`, in `TestClusterPowerOffAndOn`, the first test that starts from it. `remedy ` is in the log once, in the line of that test which says none ran.

One run between the areas and the full run failed. It was `TestLayerOutsideItsSource` alone, to build `sys-kept` again after `ci` had deleted it. It built both layers, and then upstream's server reset the connection on which `virga env create` reads the index, ahead of the refusal the test checks, section 13. The same test passed when it was run again.

### Phase 9e: system tests in more than one environment

A stage between two phases that changes how Virga's own tests are run, so that they run in several environments at once and the full run is as short as the hardware allows, with every check still made.

**Delivers:** `VIRGA_SYSTEM_ENVS`, the number of environments the system tests may run in at once. Unset or empty means 1, and at 1 the packages run one after another. The suite enforces the number itself, however the tests were started. The host has as many places as the number says, numbered from 1. A test process takes one when a test first asks for an environment, holds it until it exits, and waits where none is free. Each place has its own kept environment, `sys-kept` for place 1 and `sys-kept-<n>` for place n, and its own state directory, so two processes share neither. A process that takes a place begins by stopping the machines of every kept environment whose place nobody holds.

Each area is a directory of Go packages, which `go test` runs side by side, and `just system` starts them longest first. It pipes `go test -json` through `test/ci log`, which streams the log and keeps the events of every run, passed tests too. One new test, `TestEnvCreateAtOnceTakesTwoSubnets`, makes the suite 36.

A full run no longer deletes the kept environments itself. On the runner `test/ci clean` deletes them before every run. On a workstation `TestCIClean` does. It takes the whole host, and `just system` runs it first and by itself, so a full run still starts from nothing. It skips when the remote holds an environment that isn't a kept one, and the kept environments then stay.

Three changes to the engine come with it. The first two are needed once another environment on the host changes while a command runs:

- **A create claims its subnet.** Two `env.Create` in the same instant picked the same subnet, 3 times out of 3, and the second failed when `dnsmasq` couldn't listen on the address the first had. Now the second takes the next one. `FreeSubnet`, which looks at the host's interfaces one by one, passes over one that is gone by the time it is read, as when another environment stops a machine.
- **`env.List` passes over an environment that is deleted meanwhile,** between the read of the projects and the read of its keys.
- **The release store trusts a file only when it is whole,** section 5.3.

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

### Phase 9f: releases

A stage between two phases that changes no operation. It is built beside phase 10a, and neither needs the other.

**Delivers:** a tag on `main` becomes a release on the forge with the `virga` binaries, and a repository with a `virga/` directory pins that version.

- **`just build`,** which builds the host's `virga` into `dist/`.
- **`goreleaser check`** as one of the scripts of `just check`.
- **The Release workflow,** section 10.2, which a pushed `v*` tag starts, in a container on `linux-amd64`, since it needs no KVM. It runs `just check` and `just test`, fails unless a build of the tag prints the tag as its version, and then runs goreleaser. It starts no system test. goreleaser publishes with the token the forge makes for each job, which it gets as `GITEA_TOKEN` through `env:`, so the repository keeps no secret for it. `just check` fails on a secret in a `run:` line.
- **`virga --version`,** section 9, which prints the version of Virga that runs, from its build info and nothing else.
- **How a release is made,** in `.forgejo/README.md`: the maintainer tags, signed, a commit on `main` whose Full run passed.
- **How a release is installed and what a version means,** in sections 4.2, 5.7, 7.1 and 9, the README and AGENTS.md.

**Proven by:** the releases `v0.1.0-rc.1` and `v0.1.0`, both on `7bf3fa4`, whose Full run passed too.
- `goreleaser release --snapshot --clean` builds the four binaries on the workstation. The one for Linux on x86_64 has the main module's version and a sum for each of its 76 dependencies.
- Two such builds of one commit in different directories have equal checksums. So has a build of `v0.1.0-rc.1` on the workstation and the release the runner made of it.
- The Release workflow took 2 minutes 18 seconds for the candidate. The forge shows it as a pre-release with the four binaries and their checksums, which match, and 15 merged pull requests as its notes. `v0.1.0`, the second tag on the commit, came out as `v0.1.0` and as no pre-release, with the same 15.
- On a machine with no checkout the downloaded candidate prints `v0.1.0-rc.1`. `virga init` in an empty repository writes a `go.mod` that asks for that tag, and `virga test` passed `TestClusterForms` on release 202612240411.
- `go install` of the candidate in a container with an empty module cache gives a `virga` that prints the tag.
- The README's `latest` link answered 404 while there was only the candidate. It serves `v0.1.0` since.
- The fetch of `virga init` works from an empty module cache with Go's default proxy, in 24 seconds, and with `GOPROXY=direct`, in 75. Both ask Go's checksum database and write the same `go.sum`.
- A repository moves its pin from the candidate to `v0.1.0` with `go get`, and `virga --version` prints `v0.1.0` there while the installed candidate prints its own version elsewhere. Right after the tag Go's proxy still answered `@latest` with the candidate, and `go get` of the version by name worked at once.
- A released binary's layer keys, section 5.7, on their first real run. The candidate built `installed` in 195 seconds and restored it in 1. `v0.1.0` refused that snapshot as stale, `module hosaka.cc/virga@v0.1.0 is new, module hosaka.cc/virga@v0.1.0-rc.1 is gone`, built its own in 133 seconds and restored it.
- The macOS binaries are built and not run, section 11.2.

It runs no area of `just system`. The change to `cli` prints a version and changes no operation, no test reads the Release workflow, and the Full run after the merge runs the whole suite.

**Settles:**
- **A clean build of a commit without a tag counts as released,** section 5.7. Go gives it a version that names the commit, which says what its code is as exactly as a tag does. `virga init` from such a build works once the commit is on the forge.
- **The versions are `v0.<n>.<p>`** for as long as the module interface may change, section 7.1. Each merged phase gets the next `n` and a fix between two phases the next `p`.
- **Releases are plain tags.** `v0.1.0-rc.1` is the one candidate and proves the workflow for `v0.1.0`. Another comes only when the Release workflow itself changes.
- **A tag is never moved or used again,** since Go's proxy and checksum database keep what they have seen. A release that went wrong gets a new version.
- **A release's notes have a line for each pull request merged since the release before it,** with its title.

### Phase 10a: power, start and resume hold up

**Delivers:** fixes to a resumed power-off, to the power-on after a power-off, to a member's start and its reboot, to the core's observation and to the driver of `just example`.

A resumed power-off knows how each member answered, section 6.3:

- **A power-off request that never left, or that the member answered with an error, doesn't count as begun on a resume,** and the record says which it was. A refusal over such a member gives its answer and both ways out. `TestResumePowerOffAfterARequestThatNeverLeft`, `TestResumePowerOffAfterARefusedRequest` and `TestAResumeSaysWhatARefusedPowerOffAnswered`.
- **The client tells a change that went out from one that never left by the bytes its connection took.** `TestClientLosesNoAnswerToAChangeItCouldNotWrite` failed in 3 of 1200 runs before that and in none of 3600 since.
- **A step with a probe logs its probe's report when the report changes.** `TestAProbedStepLogsItsReport`.

A power-off and the power-on after it lose track of no app, section 6.3:

- **The power-off reads an app in `Error` again before it saves the list.** One that runs is listed, an earlier entry stays, and one it can't tell is named. `TestNoteAnAppInError` and `TestNoteReadsAnAppInErrorAgain`.
- **It stops an app in `Error` like any other,** within the timeout read right before the stop, and passes over one that Incus can't stop. `TestAPowerOffPassesOverAnAppThatIsBroken` and `TestAStopGoesByTheTimeoutReadBeforeIt`.
- **The power-on keeps the entry of an app that is in `Error` or still to start.** `TestClearKeepsAnAppInError` and `TestAnAppBrokenForGoodBlocksNothing`.
- **`virga env stop` says so when it runs no power-off,** section 5.8. `TestStopSaysThatItSkipsThePowerOff` and the step `no quorum` of `TestClusterPowerOffAndOn`.
- **The gate `every member answers at its address` refuses a member whose Incus is still starting.** `TestPowerOffGates`.

A start of a member ends once every member reaches the others, sections 5.8 and 15.2:

- **The wait `every member reaches the others` ends every operation that starts a member,** and asks each member itself. Section 5.8 has whom it leaves out. `TestAskPeers`, `TestPeersWait`, `TestJoinBesideAMemberThatIsOffline`, `TestStartOfANodeWaitsForTheMembers` and the step `answers` of `TestClusterRemoveAndRejoin`.
- **It says what each node answered,** and reads nothing the modules kept. `TestAskPeersSaysWhatEachNodeAnswered` and `TestAskPeersReadsNothingKept`.
- **Its timeout says how to go on.** `virga env start` names itself before `virga env stop --force`, and a join says that its work is done. `TestStuckNamesTheGentlerWayFirst`, `TestJoinSaysHowToGoOnWhenAMemberIsNotReached` and the step `timeout` of `TestClusterPowerOffAndOn`.

A member list that wasn't read isn't an empty one, section 5.5:

- **A check that goes through the members fails without their list,** as a gate, a wait and a postcondition. `TestMemberNames`, `TestEachMemberOfAnUnreadList`, `TestGatesWithoutTheMemberList`, `TestWaitsAndPostconditionsWithoutTheMemberList`, `TestAnUpdateWithoutTheMemberListIsNotUpToDate`, `TestChecksOfAnUnreadMemberList`, `TestAskPeersOfAClusterThatGivesNoList` and `TestChecksWithoutACluster`.
- **A reboot isn't sent to a cluster that lost its quorum once the member was `Evacuated`,** section 6.2. `TestARebootIsNotSentWhenTheListIsUnread`. A resume whose member is rebooting goes on without the list, `TestAResumedRebootWaitsForTheList`.
- **A reboot or a roll that stops with a member `Evacuated` says so and names both ways on.** `TestTheWayOutOfAStoppedRebootWorks` takes the one without the lost member, gates included, and `TestAnUpdateSaysHowAnEvacuatedMemberGoesOn` has the roll's text.
- **A power-off is resumed on a real cluster whose last members have no quorum,** section 6.3. `TestResumePowerOffWithoutAQuorum`, `TestObserveAClusterThatGivesNoList` and `TestResumeAClusterThatGivesNoList`. Section 11.2 has what waits for a real one.
- **A resume without the member list notices another cluster at the same addresses,** by the certificate's fingerprint. `TestObserveAnotherClusterThatGivesNoList` and `TestResumePowerOffOnAnotherClusterWithoutAQuorum`.
- **What runs after the gates needs the list on a real cluster,** as it did before a resume could be observed without it. `TestAWaitNeedsTheListOfTheMembers` and `TestPowerOffOfARealClusterThatLosesItsList`.

The others:

- **A remedy has its own time to work,** section 5.6, and an Incus that the power-on restarted has 10 minutes, section 6.3. `TestWaitGivesItsRemedyTimeToSettle`.
- **A reboot asks the other members themselves,** before the evacuation and again before the reboot, section 6.2. `TestRebootGates` and `TestRebootWaitsForTheOtherMembers`.
- **A node is reached through an evacuated member too,** as the last route, section 6.2. `TestAnEvacuatedMemberIsARoute`, `TestAHangingEvacuatedMemberKeepsNoFallbackListenerFromANode` and the step `evacuated` of `TestClusterPowerOffAndOn`.
- **The certificate of a node that is no member is taken at the TLS handshake,** sections 5.5 and 7.2. `TestObserveTakesTheCertificateOfANodeThatNeverAnswers`.
- **A client's requests go over HTTP/1.1, each on a connection of its own,** which the count of the bytes that went out rests on, section 6.3. `TestNoConnectionIsUsedTwice`.
- **An interrupt of `just example` ends what it started,** section 10.2. `TestAnInterruptEndsWhatRuns`, and once on machines with a SIGTERM while `installed` was being built.

**Lifts:** none. Update and reboot keep refusing a cluster whose nodes run `incus-linstor`, which phase 10c changes.

**Proven by:** two runs on the workstation, on release 202612240411, both at `68b966c`.

- `VIRGA_SYSTEM_ENVS=2 just system` passed all 36 tests in 43 minutes 34 seconds, as phase 9e's did in 43. `cluster/power` took 313 seconds, 121 of them in the step `no quorum`. The suite passed twice before, at `20c5dfc` in 48 minutes and at `c823116` in 46.
- `just example all` passed both examples in 14 minutes 34 seconds, where phase 9b's run took 20 minutes 13 and the one at `f09c424` 17 minutes 35. The wait `every member reaches the others` ran 5 times there and reported a member that didn't reach another once.

**Settles:**
- **What a member without a quorum answers.** `GET /1.0` as before, clustered, within milliseconds, and `RAFT cluster is unavailable` for the list of the members. For a moment after the loss it still gives the list, section 15.2.
- **Incus itself starts the apps again that ran** when their member went down, whether the host shut the machine down or stopped it by force. So a stop without a power-off loses the list and not the apps.
- **How often the wait met a member that didn't reach another.** A full run has it 38 times. It reported one 8 times at `20c5dfc` and 12 times at `68b966c`, in `layer/rebuild`, `layer/restore`, `cluster/remove` and `cluster/rejoin`, and held each time.
- **An app in `Error` keeps its entry in the list** through a power-on that can't start it.
- **How long an observation waits for a node that takes a connection and never answers.** 10 seconds at most for its certificate. One that takes the modules' requests and answers none costs 35 seconds, or a minute when the core waited for it too, however many modules read it. One whose TLS handshake never ends isn't remembered, so each read tries it again, section 5.5.

### Phase 10b: LINSTOR through a power-off

**Delivers:** linstor's parts in poweroff and poweron, its controller named as infrastructure among them, section 6.4, and what they rest on in linstor's checks and in what it observes.

- **A power-off clears the exact size of a volume that grew before it stops an app,** and stops nothing when that fails. `TestPowerOffPlan`, `TestClearTheExactSize`, `TestPowerOffResume` and the scenario `TestPowerOffKeepsAGrownVolume` of `examples/cluster-linstor`.
- **The controller stays up until its member goes off,** and a list from before this phase that has it as an app says how to go on. `TestNoteTheInfrastructure`, `TestPowerOnKnowsTheInfrastructure` and `TestPowerOnOfAControllerKeptAsAnApp`.
- **A power-off that LINSTOR would hold up refuses while every app runs:** a satellite that gives no state of its replicas, a controller that isn't known, infrastructure on LINSTOR. `TestPowerOffGates`, `TestPowerOffRefusesWhatItCouldNotFinish`, `TestPowerOffOfInfrastructureOnLINSTOR` and `TestUseKnown`.
- **`NoDrift` and the size of each volume's DRBD device.** Virga reads `/sys/block/drbd<minor>/size` over SFTP through a container that runs on the member, and only for volumes with an exact size. `TestObserveSizes`, `TestObserveSizesPassesOverASilentContainer`, `TestObserveSizesOverAConnectionThatEndsInTheHandshake`, `TestSizesRead` and `TestNoDrift`.
- **Each state that a failure or an interrupt can leave has a way on,** in the refusal or in the wait's error, and a wait says it however it ends, section 5.6. `TestEachStateAFailureLeavesHasAWayOn`, `TestAFailedWaitSaysHowToGoOn` and `TestPowerOnWaitsSayHowToGoOn`.
- **Infrastructure that Incus won't start again with its member is noted before the power-off.** `TestAPowerOffNotesTheInfrastructureThatStaysDown` and `TestTheWaitForTheInfrastructureSaysHowToGoOn`.
- **A volume whose size can't be read refuses the power-off,** with the volume, its members and the way out. `TestPowerOffGates` and the step `unread size` of `just example cluster-linstor`.
- **A gate can observe again for a time before it refuses,** section 5.6, and all gates hold on one model. The gate on `Synced` rides out a satellite that reconnects so. `TestGateWithin`, `TestAGateObservesAgain` and `TestPowerOffRidesOutASatellite`.
- **`Synced` tells a replica that lost its disk from a diskless one,** and fails on a deletion that waits. `TestSyncedOfALostDisk` and `TestSyncedOfADeletionThatWaits`.
- **`Idle` names a satellite that gives no state,** and a failed check's report has one line of parts for a member that is down. `TestIdleOfASatelliteWithoutState`, `TestSyncedOfAMemberThatIsDown` and `TestReportsHaveNoCommaOfTheirOwn`.
- **A controller on `https` is read on a real cluster,** with the CA, the certificate and the key from the cluster's config. The key reaches no model. `TestControllerOnHTTPS` and `TestControllerOnHTTPSWithoutItsKeys`.
- **Looking for the controller's instance costs an observation little.** `TestFindInstanceAsksNothing`, `TestFindInstanceThatIsKnown` and `TestFindInstanceWithoutAnAnswer`.
- **The volumes of a large pool are read in time.** `TestReadVolumesOfALargePool`.
- **A connection that names several controllers keeps to the observation's limit.** `TestAConnectionOfSeveralControllers`.

The power-off, the power-on, the removal and the reboot, sections 6.2 and 6.3:

- **A power-off doesn't take its apps for stopped when their list wasn't read,** nor does a reboot go on without the list of an environment's members. `TestPowerOffStopsNoAppUnseen` and `TestARebootNeedsTheListRightBefore`.
- **A connection that breaks under an app's clean stop isn't followed by the forced stop at once.** `TestStopAppAfterACutConnection`.
- **A resume whose last member restarted its Incus without a quorum has a way out in its refusal.** `TestPowerOffGatesOnResume`.
- **A power-on that left a stopped app names one way on,** since a resume runs the starts again. `TestAResumedPowerOnStartsWhatIsLeft` and `TestResumeRunsAStepThatRunsAgain`.
- **A reboot and an update whose members don't reach each other say that their work is done.** `TestTheLastWaitSaysThatTheWorkIsDone`.
- **The first wait of a resumed reboot goes by its report.** `TestTheFirstWaitOfAResumedRebootNamesAWayOnByItsReport` and `TestAResumedRebootAfterARefusedEvacuation`.
- **`virga env start` names the stop by force when its power-on stalls.** `TestStuckNamesTheGentlerWayFirst`.
- **A person reads one word for the power-on.**
- **A removal right after a loss counts no voter that is down.** `TestRemoveCountsAVoterThatJustWentDown`.

**Lifts:** the refusal of every `virga cluster join` on a real cluster that has the linstor section in its topology and its controller on `https`, by the gate `<node>'s satellite is the controller's version`, section 6.4.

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

### Phase 10c: LINSTOR through an update

**Delivers:** linstor's parts in update and reboot, the controller's upgrade as a step of the update, section 6.4, the hooks they need from `incusos`, section 6.2, and fixes to linstor's checks, to bootstrap, to join and to what the cluster module says of an evacuation.

An update, section 6.4:

- **Each member stages its satellite once every member has staged the OS, then the controller is upgraded once, and the members reboot into satellites that match it.** linstor adds nothing before a member's check, so members that stage on their own change nothing for it. `TestUpdatePart`, `TestTheSatelliteIsStaged`, `TestMemberOrderOfLINSTOR` and the scenario `TestUpdateMovesLINSTOR` of `examples/cluster-linstor`.
- **A member's `incus-linstor` is pinned again however its check ended,** after an interrupt too. An update doesn't start while a member hasn't pinned it, and bootstrap and join pin it. `TestStageSatellitePinsAgain`, `TestUpdatePart` and `TestPinStep`.
- **Your module installs the controller's new version,** through the hook `linstor.ControllerUpgrader`, at the version the members staged. Without one the update stops before the first reboot and names the version to install. `TestTakesPartThrough`, `TestControllerUpgraded`, `TestNoOneUpgradesTheController`, and `TestUpgradeController` in the example.
- **A resume gets past a controller that an upgrade cut short left down,** to the step that installs it again. `TestResumeOfAnUpgradeThatWasCutShort`.
- **An install of the controller that was cut short is repaired at the version the members staged,** and one that fails says why. `TestInstallScript` in the example.
- **It stops before it touches the controller** when the members staged different satellites and when the controller is newer than theirs. `TestStagedSatellitesDiffer` and `TestControllerNewerThanStaged`.
- **It reboots a member that runs the release already when its satellite isn't the one the update leaves it with,** as after an update that was abandoned. The hook is `incusos.RebootRequirer`. `TestUpdateRebootsForTheSatelliteAlone` and `TestUpdateRebootsWhomAModuleNeedsRebooted`.
- **Its gate on `Synced`, and that of each reboot, observes again for up to 10 seconds,** as the power-off's does, so it rides out a satellite that reconnects. `TestUpdatePart` and `TestRebootPart`.

A member's reboot, alone and in the update's roll, sections 6.2 and 6.4:

- **Every instance on the member stops in place while an app on LINSTOR couldn't start on another one,** and when the controller would move with the others. The hook is `incusos.Evacuator`. `TestEvacuationMode` and `TestEvacuationModeOfLINSTOR`.
- **The controller's member comes back with nothing started on it, then the controller starts, and what else ran there comes with the restore, or before it by Incus itself.** `TestReadmit`, `TestReadmissionIsNoRestore`, `TestStartTheController`, `TestStartInstance` and `TestRebootPart`.
- **While the member's apps are down the restore waits only until its replicas can be used,** and otherwise until LINSTOR is in sync, which is waited for after the restore too. `TestRestoreWithoutTheResync` and `TestSyncedAfterTheRestore`.
- **A replica that stays behind is re-attached** when its peers are enough without it. `TestReattachable`, `TestReattach`, `TestReattachThatFails`, `TestReattachWithoutAnAnswer` and `TestReattachThatIsInterrupted`.
- **The sizes of the member's volumes are judged before anything goes down,** on the model the plan was made from, so a resume passes whatever containers are gone by then. The exact size of those that grew is cleared by that model and the newest one, while the member's containers still run. `TestSizesBeforeAReboot`, `TestADriftedVolumeOnTheEvacuatedMember` and `TestAVolumeThatGrewWithItsSizesUnreadLater`.
- **The member and the others reach each other before a hook's step goes to it through the cluster.** `TestAskPeer`, `TestAskPeerThroughAForwardedAddressOfTheMember`, `TestAskPeerThroughALaterMemberThatIsEvacuated` and `TestTheClusterReachesAMemberThatIsBack`.
- **A resume leaves out what is over,** and judges LINSTOR in the waits of the member it is at, since any member of a roll can be on its way back. `TestResumeOfAnUpdateOnLINSTOR`, `TestResumeLeavesOutWhatIsOver`, `TestResumeWithTheControllersMemberDown` and `TestResumeWhileAnotherMemberComesBack`.
- **The waits say how to go on when they fail,** and a satellite staged at another version than the controller's refuses the reboot, or ends a resume's wait at once. `TestRebootWaitsSayHowToGoOn` and `TestRebootGateOnTheStagedSatellite`.
- **A cluster without a controller has the entries it had,** in an update and in a reboot, and one whose controller runs elsewhere starts none. `TestUpdateWithoutLINSTOR`, `TestRebootWithoutAController` and `TestRebootWithAControllerElsewhere`.

linstor's checks, bootstrap and join, section 6.4, and what an evacuation moves, section 6.3:

- **`UseKnown` names `virga incusos reboot <node>`** for a satellite at `VERSION_MISMATCH` that only needs its node rebooted. `TestUseKnown`.
- **An old size doesn't count while no satellite gives its links.** A size equal to the exact one then counts only when every replica's device was read, and a larger one always does. `TestAnOldSizeWithoutLinks` and `TestSizesReadOfAReplicaWithoutItsPeers`.
- **A pool on LINSTOR counts as remote,** whatever the member that answers says. `TestDriversRightAfterABootstrap`.
- **A NIC of `nictype: bridged` whose `parent` is a managed network counts as movable,** as Incus has it. `TestFixedBy`, `TestStays` and `TestEvacuationNotes`.
- **A join is refused where the Incus pool places on storage pools of other names than the linstor section's,** `linstor` by default, since nothing would be placed on the one it makes. `TestJoinGateOnTheResourceGroup` and `TestObserveWhatEachPoolPlacesOn`.
- **The refusal of a join on another satellite version offers no older controller.** `TestJoinGateRefusesAnotherVersion`.
- **A satellite that was switched on and may not run is told from one of another version,** in what the wait for it says when it runs out. `TestSatelliteThatDidNotStart`.
- **A `place_count` above the number of nodes with LINSTOR storage is refused** by the gate `the linstor section`. `TestSettingsOf`.

**Lifts:** the refusal of `virga incusos update` and `virga incusos reboot` on a cluster whose nodes run `incus-linstor`, by the gate `no node runs incus-linstor`, for a Virga that has the linstor module. The gate stays for one that hasn't, `cmd/virga` outside a repository among them, since that one has nothing that waits for `Synced`, section 6.2. `TestUpdateGates` and `TestRebootGates`.

**Proven by:** the tests these items name, two tests on a virtual cluster, and runs by hand of what no scenario brings about: the remedy, a restore while a replica syncs, an update with one LINSTOR version and installs that were cut short. What they showed is under Settles. No run had a sync that outlasts the remedy's 5 minutes, or a replica that fell behind by itself.

- `just system` passed all 38 tests in 83 minutes 11 seconds at `8784c1b`, with one environment at a time.
- `just example all` passed both examples in 40 minutes 55 seconds there, `cluster-linstor` in 33 minutes 28. After `8784c1b` only the docs changed, and that the remedy takes a sync that stands still, which `TestReattachable` and `TestRestoreWithoutTheResync` prove.
- `TestUpdateMovesLINSTOR` on `examples/cluster-linstor`, section 10.2: the cluster is updated with a volume that grew, and the controller's member is rebooted once more alone. From release 202612192303 to 202612240411 LINSTOR goes from 1.35.3 to 1.36.0. No example has a diskless node or a second controller, so an update with either wasn't tried.
- `TestUpdateFromThePreviousStable`, of the area `update`: a cluster without LINSTOR, with `test/hooked` in the new hooks before the stage and after each restore.

**Settles:**
- **What staging one application does:** nothing to the satellite that runs. With the pin off, `POST /1.0/applications/incus-linstor/:check-update` returns once the satellite is staged, and moves the node's `last_check` as a whole check does. It took 6 to 7 seconds a member with both changes of the pin. A pinned application stayed as it was through a whole check.
- **When the satellites are staged:** once, after the last member's whole check. One staged earlier would start at any reboot before the controller is upgraded, and the controller would refuse it. So `--stage-only` stages none and a note says so.
- **What the controller's upgrade does to a cluster that runs:** every satellite reads `VERSION_MISMATCH` until its member reboots, the apps that run keep their disks, and `Synced` holds. The controller gave no answer for 3 seconds of it.
- **An app on LINSTOR can't start where the satellite is on another version than the controller's,** section 15.2. An ordinary evacuation of the first member failed on it and left the app stopped on another one. So each member but the last to reboot stops its apps in place when the version changes, which costs an app one stop.
- **How long that takes:** the app of `examples/cluster-linstor` was down for 46, 46, 59, 60 and 73 seconds in five updates, as long as its member's reboot took on a virtual cluster, and ran on through the reboots of the others. In the longest Incus found its pool 20 seconds later than in the others. The whole update took 5 minutes 44 seconds in one run and 6 minutes 43 in another.
- **An update between two releases with one LINSTOR version,** 202612151427 and 202612192303 with 1.35.3, upgrades no controller and evacuates no member in mode `stop`. The app was down for 10 seconds on its way off its member and for 11 on its way back.
- **Incus moves the controller off its member first of all,** and every other move then fails, since the controller doesn't answer. Its instance counts as movable because the `parent` of its bridged NIC, the interface `uplink`, is the name of a managed network too. With `cluster.evacuate=stop` on the instance the others move while it still runs, and it stops last.
- **How the controller's member comes back:** Incus starts no instance on a member that is `Evacuated`, and Virga can't put a step between two starts of an ordinary restore, so the apps would start before there is a controller. A restore with mode `skip` makes the member `Online` and starts nothing itself. The member's satellite was online 11 seconds after the controller's start, and Incus had the pool there again after 11 to 22. It then starts what ran on the member, section 15.2, and in one run the app was up before the restore.
- **A restore that failed isn't one to run again.** The second one succeeds, and an app that failed to start in the first can stay stopped, section 15.2. So the restore waits until the member's apps can start.
- **What a restore does while a replica on the member syncs:** `<member> can be restored` passed at 49% of the sync, the app started on that replica and read what was written while it was down, and the next member went down only after the sync had ended.
- **What the remedy does in a real reboot:** in the wait before the restore and in the one after it, it came about 5 minutes after the last change, and the replica was up to date a second later. It left alone a replica that was in use and one that its peers couldn't spare.
- **A volume that grew keeps its size through an update** once its exact size is cleared, and what was written into the grown part. Clearing it works while the satellites are at `VERSION_MISMATCH`.
- **Whether a controller can go back:** no. LINSTOR's database migrates forward and goes back only from a copy. So neither a join nor an update offers an older controller.
- **Whether a join can pass with an older satellite running:** not on a node whose LINSTOR service was never on, since its first start takes the staged version. One whose satellite ran before can have it. It then reads `VERSION_MISMATCH`, the join's wait for it runs out, and a reboot of the node helps. So the gate goes on comparing the staged version.
- **What tells where an Incus pool places:** its resource group in LINSTOR. Unsetting Incus's `linstor.resource_group.storage_pool` leaves the group as it was. A cluster whose pools have names of their own takes a join once its section names them, `os_pool` and `storage_pool`, section 6.4.
- **What a `place_count` above the number of nodes does:** Incus creates the pool, and the first volume fails with a long placement error. So the gate refuses it, and a topology with one node for LINSTOR storage has to say `place_count: 1`.
- **A controller version the package repository lacks:** the update failed after 4 seconds with `packages.linbit.com has no linstor-controller 1.36.0`, with every member on its old boot, the old controller answering and the app running. The resume passed over what was staged, installed the version once the repository had it, and finished the update. A stand-in for `apt-cache` that listed nothing played the repository's part.
- **What repairs an install of the controller that was cut short:** where both packages were unpacked, `dpkg --configure -a` set them up on the resume and the update went on. A full disk left `linstor-common` half installed. With room again, naming both packages at 1.35.3 repaired it in a container of the example's image, while the repository had 1.36.0 too. A first install that a full disk cut short left `linstor-common` without its Java, and apt refused the named packages until `--fix-broken` had run. On an upgrade that was cut short `--fix-broken` by itself removed `linstor-controller`, so the script runs it only where apt refuses, and with `--no-remove`.
- **Why `TestUpdateFromThePreviousStable` keeps an environment of its own:** the key of `clustered` has every package that builds the layer, `incusos` and the engine among them, and a change to those is what has the area `update` run. A kept environment would be built again nearly every time, and the runner deletes it before every run. So its step `delete` stays too.

### Phase 10d: commands, applies and staging

**Delivers:** fixes to a layer's build, to external commands, to an interrupted scenario, to applies, to the staging of a repository, to how a node is read, to a resumed power-on, to linstor's part in the update and the reboot, to join, to the unit tests and to the driver of `just example`, and two names in the linstor section.

A layer's build, sections 5.7, 5.8 and 10.1:

- **A layer is built through the scenario's bindings,** so a repository whose `poweroff` and `poweron` are bound to its own scripts runs them in its layers' builds too. An operation bound to `harness.ByHand` goes by its spec there, since nobody waits at a build. `TestABuildRunsTheBoundCommands`, `TestALayerIsBuiltAndFoundThroughTheBindings`, `TestBindingCarriers` and `TestOptionsHaveTheBindings`.
- **A layer's key has the hash of each command that its build runs,** bound by a scenario or named by a spec, those of the power-off and the power-on among them. A command that isn't there fails the key. `TestKeyTakesABoundCommand`, `TestKeyTakesAPowerOperationsOwnCommand`, `TestKeyWithoutABindingIsPinned` and `TestKeyOfAMissingBoundCommand`.
- **A build stops at a command or a staged file that changed since its key was taken,** and says what to run. `TestALayersBuildHoldsItsCommandsToItsKey` and `TestALayersBuildHoldsWhatItStagesToItsKey`.
- **A start whose power-on a command carried out waits until every member reaches the others.** `TestAPowerOnByACommandWaitsForThePeers`.
- **A scenario resolves an operation's own command against the adapter's directory,** as the binary does, so both get the same key and run the same file. `TestAScenarioInASubpackageHasTheBinarysKey` and `TestOptionsOutsideAnAdapter`.

External commands and work by hand, sections 5.6 and 7.1:

- **A command is done once it exits,** also when a child it left holds its stdout. `TestCommandThatLeavesAChildIsDone`, `TestRunDoesNotWaitForAChild` and `TestRunEndsUnderAChildThatGoesOnWriting`.
- **An interrupt ends what a command left running,** with one SIGTERM and no SIGKILL. A run that ends by itself leaves it, since a script may mean to. `TestInterruptEndsWhatACommandLeft`, `TestInterruptAsACommandExits`, `TestInterruptSignalsAChildOnce` and `TestChildOutlivesARunThatEnded`.
- **A command that ignores SIGTERM is killed 10 seconds after an interrupt.** `TestCommandThatIgnoresSIGTERMIsKilled` and `TestRunKillsWhatIgnoresTheInterrupt`.
- **An operation that a command or a person carried out and nothing checked doesn't end as done.** It fails and is no refusal, since whoever carried it out has acted by then. `TestCarriedWithoutAPostconditionIsNotDone` and `TestACarriedJoinOfAnUnknownNodeIsNotDone`.
- **A power-off that a command or a person carries out keeps the list of the apps that ran,** by the mark `Keeps` of a step that only keeps a fact. One whose instances weren't read leaves the list there was. `TestACarriedPowerOffKeepsTheAppsThatRan`, `TestACarriedPowerOffWithInstancesUnreadKeepsTheOlderList`, `TestCarriedRunsTheStepsThatKeep` and `TestCarriedStopsAtAStepThatCannotKeep`.
- **A configuration directory that can't be removed fails the run** after exit code 2 too. `TestARefusalWhoseConfigurationStaysIsAFailure`.
- **A refusal has a reason when stderr's last line is blank.** The reason is then the last line that isn't blank. `TestCommandRefusesWithABlankLastLine`.
- **One failed read doesn't end a person's wait.** `TestByHandGoesOnAfterAFailedRead` and `TestByHandEndsWithItsContext`.
- **Neither a command nor `virga env shell` gets the caller's `INCUS_PROJECT`.** `TestClientEnvLeavesTheCallersProject`.

An interrupt of a scenario, sections 6.6, 7.1 and 9:

- **It ends the command or the apply that a call of the harness runs,** as one of a `virga` command does, and tofu's state is kept. `TestInterruptOfAScenarioEndsItsCommand`, `TestInterruptOfAScenarioKeepsTofusState` and `TestInterruptibleEndsAProcessWithoutAHandler`.
- **A second one cuts nothing short,** and `virga test` gives an interrupted run 45 seconds, since tofu alone gets 30 to save its state. `TestASecondInterruptLeavesTofuItsTime`, `TestInterruptiblePassesOnTheFirstSignal`, `TestInterruptibleReturnsToAHandler` and `TestTestInterrupted`.

Applies and the staging of a repository, sections 5.5, 6.6 and 7.3:

- **Two applies with the same targets fit in one plan,** the second with a number in its name. `TestEntriesNumbersASecondApply`.
- **An apply loses no state that it starts from,** one over the allowance included, whenever Virga is killed. `TestApplyLosesNoStateOverTheAllowance` and `TestApplyPassesWithAStartedFileItCannotRemove`.
- **An apply after one that was cut short says which state it starts from,** and its failure says what that state may lack. One whose state file is gone fails before tofu runs. `TestApplyAfterOneCutShort` and `TestApplyWhoseStateFileIsGone`.
- **`seam` holds under a caller's `GIT_TRACE` and for a map whose key is `for`.** `TestListUnderGitTrace` and `TestValuesTakeAKeyNamedFor`.
- **A `Stage` whose two directories are swapped empties no repository that has a `.git`.** One in a subdirectory of its checkout, as each of `examples/` is, has none of its own and is still emptied when the earlier copy is in a checkout too. Section 13 has the rest. `TestStageRefusesACopyThatIsACheckout`.
- **A staging fails with its own reason and leaves nothing behind:** an environment without facts isn't taken for a real cluster, git has 30 seconds to list and ends with an interrupt, and a panic in an environment file's `Write` leaves no client configuration. `TestWorkspaceWithoutFacts`, `TestStagedGivesUpOnAGitThatHangs`, `TestStagedEndsWithItsContext` and `TestAPanicInWriteLeavesNoConfiguration`.
- **A step that asks for the staged copy fails before anything is staged where no module of its operation implements `seam.User`,** and names the operation and its modules. `TestWorkspaceOfAnOperationWithoutAUser` and `TestWorking`.

How a node is read, sections 5.5 and 6.2:

- **A host that takes a request and never answers is asked once in an observation,** for its IncusOS API and for its Incus apart, however many modules read it. `TestSilence`, `TestSilenceEndsWithAnAnswer`, `TestAnObservationAsksEachAPIOfASilentNodeOnce`, `TestAnObservationReadsAClusterWhoseOSHangs`, `TestAnObservationReadsTheOSOfANodeWhoseIncusHangs` and `TestAnObservationReadsASizePastASilentContainer`.
- **A member that hangs doesn't keep Virga from a node's other routes,** its fallback listener among them. The next route is asked beside it after its share of the time, and its request goes on, so a member that is only slow is still heard. `TestAHangingMemberLeavesTimeForTheFallback`, `TestTheDirectRouteKeepsItsTime`, `TestARefusalWaitsForTheRoutesBeforeIt` and `TestASlowNodeThroughAMemberIsNotLost`.

A resumed power-on, section 6.3:

- **It goes by the list as it is kept when it runs.** An app whose start failed stays on the list with the `last_used_at` that start left, so the resume starts it, and one that someone else started since is left alone. `TestAResumeStartsAnAppWhoseStartFailed`, `TestAResumeStartsAnAppWhoseStartFailedLate`, `TestAResumeThatCannotStartAnAppIsNotDone` and `TestAnAppSomeoneStartedMeanwhileIsLeftAlone`.
- **The step that clears the list brings no entry back** when it runs again. `TestClearingTheListAgainBringsNoEntryBack`.
- **A start whose end isn't known is named** with what a resume may make of it. `TestStartTriesWithinItsDeadline`, `TestAFailedStartThatKeepsNothing` and `TestAStartStepThatReadsNoAppAgainNamesEach`.

linstor's part in the update and in a member's reboot, sections 6.2 and 6.4:

- **A reboot of a member that staged another satellite than the controller's version is refused by a gate.** `TestRebootGateOnTheStagedSatellite` and `TestARollHasNoGateOnTheStagedSatellite`.
- **An update that can't tell whether a member is behind is refused,** one with `--stage-only` when it has nothing else to do. Any other that ran ends as done only when the next would find no member to reboot, also when a command carried it out. `TestAnUpdateThatCannotTellIsRefused`, `TestAnUpdateAsksAgainWhoReboots`, `TestAnUpdateLeavesNoSatelliteBehind`, `TestAWholeUpdateLeavesNoMemberToReboot` and `TestAnUpdateByACommandLeavesNoMemberToReboot`.
- **A controller that gives no answer is reported by one gate.** The others that need it are `not judged` and name that one, section 5.6. A gate that isn't judged never counts as passed. `TestUnjudged`, `TestAGateNotJudgedIsSaidOnce`, `TestAGateNotJudgedAloneRefuses`, `TestPowerOffNamesTheControllerOnce`, `TestUpdateNamesTheControllerOnce`, `TestRebootNamesTheControllerOnce` and `TestJoinNamesTheControllerOnce`.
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

The linstor section, a join and what counts as running, sections 6.3 and 6.4:

- **The names of the IncusOS pool and of LINSTOR's storage pool are settings,** `os_pool` and `storage_pool`, `linstor` for both when they aren't set. A name that ZFS or LINSTOR wouldn't take is refused by the gate `the linstor section`. `TestSettingsNameThePools`, `TestSettingsRefuseAPoolName`, `TestJoinUnderOtherNames`, `TestStoragePoolUnderOtherNames`, `TestStoragePoolNamesInAnotherCase` and `TestASectionWithoutTheNamesKeepsItsKey`.
- **A join gives the Incus pool the source it has on the cluster,** the name of its resource group, and is refused while that isn't known. `TestMemberConfig`, `TestJoinGateOnAResourceGroupThatWasNotRead` and `TestResumedJoinWithAnotherSourceThanTheResourceGroup`.
- **A join is refused while the release of a member that is `Online` wasn't read.** `TestJoinGateOnMembersWhoseReleaseWasNotRead`.
- **An instance that is `Ready` counts as running,** in a power-on, in the list of what runs on a member before its reboot, in what has to run again after it, and where a size is read through a container. `TestIsRunning`, `TestStartCountsARunningApp`, `TestNoteWhatRuns`, `TestRunsAgain` and `TestObserveSizesWithoutAContainer`.

The unit tests and the driver of `just example`, section 10.2:

- **Three tests have the time they need on a loaded machine.** `TestFormedPrintsItsReportWhenItChanges` and `TestStartTriesWithinItsDeadline` have no window to miss, and `TestStuckNamesTheGentlerWayFirst` has a second for each start. `TestFormedTimesOut` is the first one's timeout by itself.
- **A staging is tested while its files are swapped, and what it never opens as root too.** `TestStageUnderASwap` and `TestNoIgnoredOrEnvironmentFileIsOpened`.
- **The run alone holds a scenario's placement edits,** and a test asks the run for them. `TestPlacementFailsAtTheCall`.
- **`runtime` doesn't repeat `cli`'s tests of what a setup's modules need of the seam manifest.** `TestASetupWhoseModulesNeedNoSeamIsAccepted`, `TestASetupWhoseModuleNeedsASeamIsRefused` and `TestASeamThatDoesNotValidateIsRefused`.
- **The step `nowhere` compares the example's copy too** with what it was before the first command. `TestFiles`, `TestChanges` and `TestChangesBesideTheDriversOwn`.
- **Each example has a state directory of its own, emptied as its run starts, and 150 minutes of its own.** No unit test has either. The driver's runs show the first, and none has met the second.

**Lifts:** the refusal of a plan with two applies of the same targets, and that of a join to a pool that places on storage pools of other names, by the gate `the pool <pool> can place on <node>`, once the section names them.

**Proven by:** the tests these items name, the system tests and the examples on virtual clusters, and runs by hand of what no scenario brings about. No run had a node that takes a request and never answers, a power-on in which a start failed, a controller that gave no answer at the gates, an update that missed its target, a replica that the remedy took, or a cluster whose LINSTOR pools have names of their own.

- `VIRGA_SYSTEM_ENVS=2 just system` passed 37 of 38 tests in 61 minutes 53 seconds at `690d88e`. `TestEnvCreateRace` failed. Of its two creates at once the second was refused, as it should be, but the machine of the first never came on the network after its install, for 15 minutes, and its agent didn't run. The requests up to its start from disk were those of an install that works. What held the machine up isn't known, since the test had deleted it. The test then passed 5 of 5 times at `c2aa4ae`.
- `just example all` passed both examples in 40 minutes 58 seconds at `c2aa4ae`, `cluster-basic` in 8 minutes 4 and `cluster-linstor` in 32 minutes 54, where LINSTOR went from 1.35.3 to 1.36.0. Between `690d88e` and `c2aa4ae` only this document and the time limit in one unit test changed, `TestStuckNamesTheGentlerWayFirst`.
- `just example cluster-linstor` passed with every scenario in 32 minutes 23 seconds at `163ae6c`. At `0418c42` its last scenario, `TestAppRunsOnLINSTOR`, had failed on a pool that Incus found late, section 15.2.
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
- **Why `TestAppRunsOnLINSTOR` couldn't delete its app at `0418c42`:** a power-on had started the app before Incus found its pool. Incus then counted a second mount of the volume, section 15.2. Phase 10e has the guard. Virga's reads of a container's files aren't the cause. 18 rounds with reads, while the container ran, while it started and around its stop, left no volume mounted, and neither did 6 without.
- **What becomes of an app whose container ends as Incus starts it on the controller's member:** Incus leaves it stopped, and so does the restore after it. Only Virga's step brings it back.
- **Whether `go test` waits for a test binary that takes its time after a Ctrl-C:** yes. One that ended 4 seconds after the signal had its output printed. So a scenario can end tofu and keep its state before it goes.
- **What git opens when it lists a repository:** no ignored file and no ignored directory, watched with inotify. The watch shows it as root too, where a file without permissions proves nothing.
- **Which map keys `seam.Values` has to quote:** only `for`, in a map and in a map inside a list. `if`, `in`, `null`, `true`, `for_each`, `a.b`, an empty key, `${x}` and `%{if}` read back as they were.
- **What a script needs that powers a member off with `incus query`:** `-d '{}'`. Without it the client sends the JSON string `""` as the body, and the script failed.

### Phase 10e: apps wait for their pool on LINSTOR

**Delivers:** a guard at each of Virga's starts of an app, so none starts on a member before Incus has found its pool on LINSTOR there. An app that does keeps its volume mounted after a stop, and can't be moved or deleted.

- **The cause,** in Incus 7.8.0, section 15.2: a pool on LINSTOR fails to load when Incus starts before the DRBD module is loaded. Incus tries it again every 15 seconds. LINSTOR's satellite loads the module, and an app can start from then on. When Incus's next try then loads the pool, `storageStartup` calls `devicesRegisterPools` for every running instance, and that counts a second mount for the app. A stop takes off one, so the volume stays mounted.
- **To reproduce it,** on a member of a virtual cluster from `examples/cluster-linstor` that doesn't run the controller, with a stopped container on the pool `remote`:
  1. Stop `linstor-satellite`, run `drbdsetup down all` and unload `drbd_transport_tcp` and `drbd`.
  2. Restart Incus, and start `linstor-satellite` 16 seconds later, right after a try that failed.
  3. Start the container at once, and stop it 35 seconds later. `/proc/mounts` still has its volume, and `incus delete` fails with `is still in use`. A container started 45 seconds after the satellite is unmounted and can be deleted.
- **Who starts apps in that window:** a power-on, a member's restore, and the step `start what stopped on <member>` of a resume. The first two wait for LINSTOR and for the pool in Incus, which isn't enough, and nothing waits right before the third.
- **The API doesn't show whether Incus has tried the pool.** It reads `Created` on that member once the module is there, before the try as after it. The phase decides how Virga tells.
- **The way out** on the virtual cluster was to restart Incus and unmount the container's directory by hand. A node on hardware has no way to unmount by hand, since IncusOS has no shell. Whether a reboot of the member clears it wasn't tried.

**Proven by:** a test of each of the three starts, and the steps above with Virga starting the app, which can then be stopped and deleted.

### Phase 11: OVN

**Delivers:** the ovn module as section 6.5 has it: its observer, its checks, its centrals named as infrastructure, and its parts in a power-off, a power-on, a reboot, an update and a join.

- **`examples/cluster-ovn`,** an example of its own. `cluster-basic` stays the smallest repository a user can copy, and `cluster-linstor` keeps to storage. No example carries both, so Virga's own tests cover what linstor's and ovn's infrastructure do to each other.
  - IncusOS runs only the chassis. Three centrals run in instances, one on each member, which the example's own module sets up as `cluster-linstor`'s does the controller.
  - The scenario is a bootstrap, an app on an OVN network that reaches another member's app and the uplink, a member's reboot, and a power-off and power-on. It has no update.
- **An area `ovn` of the system tests,** section 10.2, for what the example doesn't have: centrals in a project of their own, a network without an uplink beside one with it, and a node that is lost, reinstalled and joined again.

Each example is another copy that can fall behind, and this comes before a further one:

- **The test that holds an example to what `virga init` writes misses nothing,** `TestExamplesKeepWhatInitWrites` in `adapter/examples_test.go`. It misses a line that init's template dropped and the example keeps, a module or a layer that init gains, the order of the lines, and init's `cluster_test.go`. Nothing holds an example's values files, `secrets.auto.tfvars.example` among them, to the variables its `variables.tf` declares, and with the fix the test does.

**Proven by:** the area `ovn` and `examples/cluster-ovn` on virtual clusters, the tests these items name, and runs by hand of what no scenario brings about. The module's checks hold on the example once it is bootstrapped, through a member's reboot and through a power-off and a power-on, with its apps reaching each other and the uplink each time. No run had centrals on TLS or on IPv6 addresses, an update of a cluster with OVN, a central that an evacuation moves, or centrals of another series than the members'. What a resume does about OVN rests on unit tests.

- `VIRGA_SYSTEM_ENVS=2 just test system` passed all 40 tests in 49 minutes 30 seconds at `25bccb2`. `TestOVNNodeJoins` took 4 minutes 48 of them.
- `just test example all` passed the three examples in 53 minutes there, `cluster-basic` in 6 minutes 45 seconds, `cluster-linstor` in 31 minutes 59 and `cluster-ovn` in 14 minutes 14.
- By hand on `examples/cluster-ovn`:
  - Without the power-on's wait `every OVN network has started` the scenario failed at its first check. The two apps reached each other, and the uplink answered neither right away nor 32 seconds later.
  - `virga centrals setup` run again took 8 seconds, changed nothing and restarted no database, no `ovn-northd` and no `ovn-controller`.
- `install.sh` in a container with Debian 13, against `pkgs.zabbly.com`. For a series the repository lacks it ended with exit code 3 and left the central's pin as it was, and `apt upgrade` offered no other series. Killed at seven points of the install, it installed everything when it ran again.

**Settles:**
- **The host has nothing to provide for an uplink.** It is a `physical` network on the bridge that IncusOS makes of the node's interface, with the LAN's gateway and ten free addresses. The apps reach the LAN, the internet and each other, with an MTU of 1442.
- **The members' services come before Incus's key.** Incus connects to the member's Open vSwitch as the key is set, and refuses it while that doesn't run. IncusOS's own `ovn-initialize` fails on this, after 107 seconds and with its three centrals left running.
- **How long OVN takes to come up:** 27 seconds for three instances, 13 for the packages in all three at once, 1 for the three services and 10 for the networks and the apps.
- **What a reboot of the member with both databases' leaders costs:** the reboot took 47 seconds. Of 95 packets between two apps on other members none was lost, and 4 of 95 to the uplink.
- **What a power-off does without a majority:** the first member was off after 2 seconds, and each of the other two after 2 to 43. Virga needs nothing for it.
- **What a power-on has to wait for:** the networks and not the databases. Both were complete at the first look, seconds after the last central ran. The uplink came 41 to 55 seconds later, while Incus showed every network as `Created` and had no warning. Only the port on the uplink's bridge tells, section 6.5.
- **A reinstalled node joins once its old chassis is gone.** Before that the join ended as done, and an app on the node got no address. `ovn-sbctl chassis-del` works in the central that leads alone, so the refusal names it with `--no-leader-only`.
- **Which OVN a member runs** is in its release's manifest, and no API of the member gives it. `pkgs.zabbly.com` has the newest of two series, so the example's centrals take the series of the members, and the members are updated first.
- **A request's error could show the OVN service's key.** Go's HTTP client quotes an answer that isn't HTTP in its error, which went into the record and the log. No error of a request quotes an answer any more.

### Phase 12: Virga on a cluster that runs already

A repository whose cluster was built without Virga starts to use it. Its topology comes from the cluster, its infrastructure code runs on a virtual copy, and Virga says before an update what that changes. Today the topology can't describe every such cluster, the code may have to be changed or worked around, and the way in is by hand.

The stages are in the order in which they hold up a test of the repository's code on a virtual cluster, each with a plan of its own. 12a and 12b come first. 12d is last and needs 12a, since an import is only as good as what the topology can describe. 12c needs none of the others, so it can come before them.

### Phase 12a: a pool differs from node to node

**The problem:** Incus wants every pool on every member and lets only a few of its keys differ between them, `source` among them. So where one node holds the drives of a pool, each of the others contributes a small volume on its boot drive, in IncusOS's own pool `local`. The cluster module's section can describe neither half, section 6.3. Its pools are on drives that every node has, and none can be a volume in `local`.

Incus can have a pool named `local` too, and the topology has no place for it either. IncusOS makes it, on `local/incus`, when a node has no Incus seed or one that asks for the defaults. Virga's seeds switch the defaults off, sections 5.4 and 6.2, so a node that Virga installs has IncusOS's pool of that name and not Incus's.

This is where it fails, as read in the code and not tried:

- **A join** answers Incus with the source of each pool that the topology lists, and of another one only where a module of the repository does, section 6.3. For a ZFS pool without a source Incus takes a loop file on the node, `FillConfig` in `internal/server/storage/drivers/driver_zfs.go` at 7.8.0.
- **A virtual copy** has the pools of its topology alone, so infrastructure code that uses another one without creating it fails there.

**Delivers:** a topology that describes a cluster with such a storage node. A virtual copy of it has its pools, and a node that joins gets its own source for each. Nobody has to describe Incus's pool `local`.

**Its plan settles:**

- How the section says where a pool is on each node, and how it names a volume in `local`.
- How Virga knows of Incus's pool `local` when nobody describes it, since some clusters have one and others don't. A join has to answer for it wherever the cluster has it. Whether Virga makes it on a virtual copy depends on where the real cluster has it from:
  - From IncusOS's defaults, which Virga's seeds switch off. The plan decides whether the copy gets one.
  - From the repository's infrastructure code, which creates it on `local/incus` once the cluster is formed. Virga then has to leave the pool to the code, since an apply fails on a pool that is there already. A node that joins after the apply still needs the answer.
- What `--wipe`, the drive rule and the gate `topology` make of a pool that has no drive on a node. The gate refuses a drive that a node lacks.
- How large the volume in `local` is, on a real node and on a virtual one.

**Proven by:** the area `cluster`, on a virtual cluster with one node whose drives the others lack. After the bootstrap every pool is `Created` on every member, on the storage the topology gives it there. A node without those drives is then lost, removed, installed again and joined, and has its own sources again. Decide tests of what the gate `topology` refuses.

### Phase 12b: code that brings LINSTOR's controller

**The problem:** bootstrap asks for LINSTOR's controller while the founder is the only member, section 6.4. Infrastructure code that was written for a complete cluster may create the pools and networks on every member first and the controller after them, and then not even the controller's part can be applied at that moment. `examples/cluster-linstor` gets around it, since its controller and the controller's profile need nothing of the other members. A repository whose code can't do that needs a stand-in, which makes the controller some other way on virtual clusters alone, and what the virtual copy runs isn't what the real cluster runs.

The same order keeps LINSTOR off a cluster that has its members already. A linstor section added to its topology fails at `create the Incus pool <pool>`, section 6.4.

The module that brings the controller is also longer than its work. One that answers a single hook with a single step still has `Name`, `Reads`, `Observe`, `DecodePart` and `Checks`, section 6.1, and the last three do nothing in it. `examples/cluster-linstor` runs its commands in the controller's instance with about 35 lines of its own, where `cluster.Exec` takes one call, as `examples/cluster-ovn` has it. People copy an example as it is, and keep both.

**Delivers:**

- **A repository tests the code its real cluster runs, without a stand-in for the controller.** Or its author learns from the docs, before they write a module, that the code has to be able to create the controller on a single member.
- **A module with one job is its hook, its step and little else,** and `examples/cluster-linstor` shows it that way, with `cluster.Exec`.

**Its plan settles:**

- Which of the two it is: a cluster that is formed with all its nodes first and gets LINSTOR afterwards, or the order as it is and docs that say so early.
- What LINSTOR takes on a cluster that has its members. Each would need its storage, its satellite and its own definition of the Incus pool before the pool is created.
- Whether every bootstrap then goes that way or a repository chooses, and which layer has LINSTOR. Today that is `clustered`, section 5.7.
- Whether a linstor section that is added to the topology of a running cluster comes with it.
- How a module leaves out the methods that do nothing in it.

**Proven by:** `examples/cluster-linstor`, whose scenarios pass with the shorter module. If the plan changes the order, also a scenario whose code creates its networks on every member first and the controller after them, applied as it is.

### Phase 12c: a status for each module

**The problem:** `virga status` shows the IncusOS release that runs and the one that is staged. Of LINSTOR it has the two checks and no version, no pin and no controller. The version on each node's disk, the pins and the controller's version are in `--format json` alone. The version that the coming update brings is only in the plan of `virga incusos update`, section 6.4. Whether it differs from the controller's decides if the repository needs a module that upgrades the controller. The pins alone mislead here, since they look as if an update left LINSTOR as it is, and the update lifts them to stage the new satellite.

**Delivers:** a status for each module, a table and what belongs to no single row beside it. `virga linstor status` shows at a glance:

- the LINSTOR version of every node, and whether the node pins it
- the controller's version
- the LINSTOR version of the coming update

**Its plan settles:**

- Which modules have more to show than their columns in `virga status`, and what.
- How a status reads what the coming update brings. `virga status` asks no images server today, only an update does, section 6.2. The status also has to say when that couldn't be read.
- What it says of a satellite that still runs another version than the one on its node's disk, since the model has only the latter.
- What `csv` has of the part beside the table.

**Proven by:** tests of the output on recorded models, `test/models/linstor.json` for one, and `TestUpdateMovesLINSTOR` of `examples/cluster-linstor`: before its update the status names the version that the nodes and the controller have after it.

### Phase 12d: Virga starts from a running cluster

**Delivers:** `virga init --cluster <remote>`. It does everything `virga init` does, section 9, with the topology read from the cluster in place of the reference topology, so nobody writes the first one by hand. It is one command, and there is no separate `import` or `adopt`. The README describes this way in beside the one for a new virtual cluster.

**It reads the cluster and not the infrastructure code.** The code for the Incus provider describes what runs in the cluster and not the machines. Node names are in it only as `target` values, mostly behind variables and `for_each`, so reading them means evaluating the code or opening the state, which holds secrets. `virga status --cluster` reads a real cluster without a topology already, and a topology can be written back to YAML, section 8.1. So the import is that reading, saved as a file:

| Field | Where it comes from |
|---|---|
| `name` | the remote's name, or `--name` |
| the nodes and their `address` | the member list |
| `release` | what the nodes run, or left empty |
| `domain`, `timezone` | the nodes' network settings in IncusOS, `dns.domain` and `time.timezone` |
| the drives and their ids | each pool's source on each member, matched to IncusOS's storage state |
| `modules.cluster.pools` | the Incus pools |
| `modules.linstor` | the controller and the satellites, as far as the section can express them |
| `hardware.install` | the target, from the drive that IncusOS's storage state marks as the boot drive, with its id and its bus |
| the rest of `hardware` | IncusOS's network, update, provider, services and applications settings, without the secret fields |

What it does with them:

- **Of `hardware` only the secret fields are left out.** The section also holds the install target, the network and the services, and most clusters have few secrets in it or none. These are the fields in IncusOS 202612252003:
  - `network`: a WireGuard interface's `private_key`, its peers' `preshared_key`, a proxy server's `password`, and `wakeonlan_password`
  - `provider`: `token` and `server_token` in its `config`
  - `services`: NetBird's `setup_key`, Tailscale's `auth_key` and OVN's `tls_client_key`
- **Virga keeps the list of these fields itself.** The IncusOS API returns them in plain text, and nothing in its types marks them as secret. A test fails when a new IncusOS version adds a field that nobody has looked at.
- **Each field that was left out is named,** by node and path and never with its value, in the command's output and at its place in the file. IncusOS generates a new WireGuard key when `private_key` is missing, so without a word a rebuilt node would come up with a key its peers don't know.
- **`virga incusos media` refuses to build an image** while the node still has a field marked as left out. The user fills it in or removes it first.
- **No flag imports the secrets,** for now. Git tracks the topology, and there are few enough of them to fill in by hand. A flag with a warning in its help was rejected for the same reason: a cluster can have a key its user doesn't think of, a NetBird setup key for example.
- **From `hardware.install` only the target can be read back.** IncusOS deletes the install seed once it is installed, so options such as `force_install` are lost.
- **Bond members come back as MAC addresses,** also where the seed had interface names. It means the same and is harder to read.
- **A cluster the topology can't describe is refused with the reason.** That also tells a new user whether Virga can manage their cluster yet.
- **A drive is named after the pool it belongs to,** with a number when the pool has several, `data1` and `data2`. The name is only a label that pools refer to, and neither Incus nor IncusOS has one to read. A drive's name has only letters and digits, 30 at most, so other characters in a pool's name are dropped. `root`, `vtpm`, `eth0`, `install` and `seed` are a machine's own devices, and no drive can have such a name.
- **In the repository's root it changes only what every `virga init` does,** the line in `.gitignore`. For the rest it reports, from the files git lists and never from the state:
  - which files of values the root has, `*.auto.tfvars` for one, since the seam manifest has to name each, section 7.3
  - which providers it needs
  - where member names are written into resources instead of a placement file
- **`virga status` compares the topology with the cluster,** which it doesn't do today.

**Its plan settles:**

- Whether the import also writes a seam manifest, as a skeleton with the `Write` functions left to fill in, or stops at the report.
- Whether the comparison covers `hardware`. If it does, a field that was left out isn't a difference, and no secret is ever printed.
- Whether `release` is what the nodes run or stays empty.
- What the import does with settings that `hardware` has no place for. Whatever the plan decides, it never prints or writes a secret among them, all of which the API returns in plain text:
  - LINSTOR's and Ceph's services, with LINSTOR's `tls_server_key` and the `key` of each Ceph keyring
  - the logging settings, with the `tls_client_key` of the journal upload
  - the security settings, with the recovery keys: `encryption_recovery_keys`, `drive_recovery_keys` and `pool_recovery_keys`
  - the kernel and power settings, the fallback listener's, and the storage settings beside the pools, which hold no secret
- What it does with a `physical` network, which the topology has no place for until 13b.

**Proven by:** a round trip. `virga status --cluster` with the written topology reports no difference from the cluster. The test names a virtual cluster by a remote, as it would a real one. Unit tests of the list of secret fields, of the names left in their place and of the refusal of `virga incusos media`.

### Phase 13: a node is replaced

A node that is lost for good is removed, installed again and joined under its name, whatever the cluster runs. The topology is the source of truth for what that takes, and Virga doesn't look at what the node ran to decide. On plain Incus it is the cluster module's part alone. On a cluster with LINSTOR linstor adds its part. On one with OVN ovn adds its own, by the cluster's `network.ovn.northbound_connection`, section 6.5.

Each kind of cluster has one row that proves its replacement:

| Cluster | Stage | Row |
|---|---|---|
| plain Incus | 13b | `TestClusterRemoveAndRejoin` |
| with LINSTOR | 13c | a scenario of `examples/cluster-linstor` |
| with OVN | 13d | a scenario of `examples/cluster-ovn` |

The stages are built in this order, each with a plan of its own. 13c and 13d need 13b, since both examples have a `physical` network and Incus refuses a join to such a cluster until then. They don't need each other.

**Virga has no step for tofu's state.** A lost node can stay lost for days, and applies go on meanwhile. The provider takes what went with the member out of the state by itself, section 15.2. One thing doesn't come back by an apply: the entry of a per-member network, since tofu would create it and Incus refuses that for a network that is there. The examples' roots import it, 13c. So a root applies whole also while a member is gone, once it is removed.

### Phase 13a: the removal is exact

**Delivers:** fixes to the removal and to what leads to it:

- **The note on an untried fallback listener is exact.** The incusos node says which of its listeners were tried. In a cluster where the others' listeners have fixed ports and the lost member's a random one, the member is tried only on the others' ports and no note says its own wasn't. The note and the gate are the only guards before a forced removal. A decide test on a model with mixed ports.
- **An instance whose volume list failed doesn't read `has no volume`.** On a dead member its pools come from the volume lists alone, section 6.3, so with none listed and a list failed, whether its data is kept isn't known, and its line says so. A decide test of such an instance.
- **A module's connection reaches a member that answers.** `Target.Cluster` tries the remote's addresses in order, so a module read after the core waits out a stalled first address, about 5 seconds each on a real cluster. A test whose first address hangs.
- **The repoint leaves a system-wide remote alone and says so.** The client's save drops a remote from the global configuration, while the step says it repointed it. A test with a global remote.
- **The majority gate counts an `Evacuated` voter that answers.** It counts only `Online` voters, so a live evacuated one counts as missing, which errs safe. A decide test.
- **`virga env start` refuses before the power-on when a lost node is still a member.** The environment knows its lost nodes, and the observation its gates wait on shows which of them are members. Waiting out poweron's 15 minutes for one tells the person nothing new, and leaves an unfinished poweron that `virga operation abandon` has to clear before `virga cluster remove` can run, section 5.8. The start refuses once that observation shows a lost member, with exit code 1 since its machines are started, and names `virga cluster remove <node> --env <env>`. A second `virga env start` then runs the poweron. Its help says the same. A test with a lost member: the start refuses at its first observation of the cluster, leaves no unfinished operation, and starts once the member is removed.
- **The model marks what it lacks for an instance on a member that can't be reached.** Incus lists it without its config, section 6.3, so its `cluster.evacuate` and boot priorities are empty. Nothing reads them for such an instance yet, and a module's removal part that does would take the empty value for a default. A decide test on a recorded model with a dead member reads the mark.

**Proven by:** the tests these items name, and the areas `cluster` and `env`.

### Phase 13b: a node of a plain cluster is replaced

**Delivers:** a join to a cluster that has `physical` networks, as every example has one.

- **A join answers for the cluster's networks,** the `parent` of a `physical` one, section 6.3. Incus refuses a join that doesn't, and by then it has made the node's local pool in the node's own Incus, so every later try fails with `Config key "source" is cluster member specific` until that pool is deleted there.
  - The join answers with the interface that the topology names, in the list `networks` of the cluster module's section. A gate refuses a cluster that has a `physical` network the list lacks, before anything changed.
  - A virtual node has one interface, `uplink`, whatever the real one's is called. The stage decides what a join answers there.
- **The clear step deletes a pool that an earlier, failed join left** in the node's own Incus.

**Proven by:** `TestClusterRemoveAndRejoin` on a cluster with a `physical` network. The node is lost, removed, installed again and joined with its drive wiped. The join fails once after Incus made the pool, and goes through when it is run again. A decide test of the gate.

### Phase 13c: a node of a cluster with LINSTOR is replaced

**Delivers:** linstor's part in `virga cluster remove`, as section 6.4 has it, and the rebuild after it.

- **The rebuild** reinstalls the node and joins it again, with the wipe of the drives that hold its old pools, the cluster module's and linstor's. No run has rebuilt one, and the stage shows what section 6.4 rests on there: that LINSTOR still lists the storage pool of a node that is `OFFLINE`, that `linstor node lost` takes a node that was reinstalled, and that IncusOS's import takes a pool that failed to load at boot, section 15.2.
- **Two things aren't known:** whether `linstor node lost` takes a node whose satellite is `ONLINE`, as a member whose pool failed to load may have it, and what Incus does when its resource group is in LINSTOR already. If LINSTOR refuses to lose such a node, the satellite has to be off or the node down for the command, and the node up again for the run after it.
- **LINSTOR's leftovers of a node name the command that clears them,** `virga cluster remove <node>`, in place of `linstor node lost <node>`: the refusal of `register <node> in LINSTOR`, the gate `LINSTOR lists no old storage pool on <node>` and `Synced`. The command takes a node of the topology that isn't a member too, as after a join that was given up. A decide test of each.
- **The replicas come back by a command that Virga names,** `linstor resource-group adjust <group>`, section 6.4. A decide test of a model with a volume below its place count.
- **A node installed again has the modules' part of its seeds, and a test fails when it hasn't.** `virga env reinstall` in `cli/shell.go` and `c.Reinstall` in `harness/harness.go` hand the run's modules to the install. No test fails when one of them stops, and the node then comes back without `incus-linstor`. For a layer's build, `runtime/layers.go`, only the run of `examples/cluster-linstor` shows it.
- **The root imports the per-member network of a member that joined later.** `examples/cluster-linstor` and `examples/cluster-basic` declare an `import` for `incus_network.uplink_member`, with the id `<name>,target=<member>`, which the provider takes for networks. No row replaces a node of `cluster-basic`. Its lines are the same, and the rows of 13c and 13d prove them.
- **Who is a member is the cluster's to say.** The way to weigh first: the root reads the members with the provider's data source `incus_cluster`, section 15.2, and has no input for them. The list then follows a removal and a join by itself, for an operator and in a test, whose facts have every node of the topology and don't say which are members, section 7.3. The READMEs' rule on when to take a member out of `members` goes with the input.
- **What an apply does while the lost node is `Offline` and still a member isn't known.** Its per-member network is read from a member that doesn't answer. The stage reads what the provider does then, and the READMEs say to remove the node first if the apply fails.
- **The first apply creates the networks and imports none,** since an import of one that isn't there fails. The stage's plan picks how the root tells that apply from the later ones, and how a test says it:
  - **A boolean that switches the import off,** set for the first apply alone, with an import for every member. No list has to be kept. A repository does it this way with the Incus provider: the entries were imported once and the plan was clean after.
  - **An input that names the members that joined later,** empty on a new cluster. It has to be kept with every join.
  - **Both were tried** with OpenTofu 1.13.12 on resources of tofu's own, the first with its members from a data source, through a loss and a return: the entry was imported once and nothing was destroyed. An import whose entry is in the state does nothing. The second fails for a name that isn't among the members.

**Proven by:** a scenario of `examples/cluster-linstor` that loses node-3, which has a replica of the app's volume and runs neither the controller nor the app. In this order:

1. The node is killed and removed.
2. The whole root is applied while the node is gone, which takes its network out of the state.
3. The node is installed again and joined, with both drives wiped.
4. The whole root is applied again. It imports the node's network and changes nothing else.
5. The command that Virga named is run. The app's volume has two replicas again, LINSTOR is in sync, and what the app wrote before the loss is intact.

### Phase 13d: a node of a cluster with OVN is replaced

**Delivers:** ovn's part in `virga cluster remove`, as section 6.5 has it, and a central in the place of the lost one.

- **The removal** kicks the lost central from both rafts and deletes the member's chassis, which until then a join refuses to go on beside.
- **The member that is lost has the first central,** the one that created the databases. A new one in its place that isn't told of another starts empty databases of its own. `virga centrals setup` tells it of the second once `network.ovn.northbound_connection` is set, and no run has shown that yet.
- **The root of `examples/cluster-ovn` applies whole while a member is gone.** It reads the members and imports a later one's network as in 13c, and beside that:
  - **The central of a member that isn't in the cluster is left out** until the node is back, and then made again. It goes by membership and not by a member's status, or the central of one that only reboots would be destroyed.
  - **`network.ovn.northbound_connection` keeps the addresses of all three centrals,** so neither it nor the members' OVN services change with a loss.
  - **An app placed on a lost member is given another** in the placement file. The root can't do that by itself.
- **The README says what to change while a node is lost:** the placement of the apps that ran on it, and nothing for its central and its network.

**Proven by:** a scenario of `examples/cluster-ovn` that loses node-1, with `ovn-central-1` and the app `web` on it. In this order:

1. The node is killed and removed. The two centrals that are left keep both databases.
2. The placement gives `web` another member, and the whole root is applied. It makes `web` there, leaves `ovn-central-1` out and takes the node's network out of the state. `web` reaches `db` and the uplink.
3. The node is installed again and joined, with its drive wiped.
4. `virga centrals setup` makes the new central and applies the whole root, which imports the node's network.
5. Each database has three servers, the lost one not among them, and each member has one chassis. The OVN network is the one from before the loss, and the apps reach each other and the uplink.

### Phase 14: the LINSTOR controller comes back with its database

**Delivers:** the replacement of the member that runs LINSTOR's controller. The controller's database is on a pool of that member's own and is lost with it. A new controller starts with an empty one, which knows none of the volumes that the satellites hold.

- **The database is restored** into the new controller before anything is registered with it. Where a backup is kept is the repository's to decide, and the phase decides what Virga brings for it and what a test takes for one.
- **What a run does with a controller that has a kept database.** A run that begins while `storage.linstor.controller_connection` is unset, a first bootstrap or a single join, passes linstor's gates before there is a controller. The nodes that such a controller lists at one of their own addresses are then taken as registered, with their storage pools, on new datasets. The step that creates LINSTOR's storage pool also takes one that is there whatever its kind or its dataset, so a kept `ZFS` one stands in for `ZFS_THIN`. The phase decides what a run does with either. A test of each.
- **The lost member goes from LINSTOR once the controller is back,** by the `virga cluster remove <node>` that phase 13c's note names.

**Proven by:** the node-loss scenario from DESIGN.md on `examples/cluster-linstor`: the controller's member is lost and removed, the controller is moved in the placement, the root is applied, the database is restored, and the data is intact.

### Phase 15: operations that stop halfway

**Delivers:** fixes to updates, reboots, power-offs and power-ons on LINSTOR and OVN that stop halfway or begin on a cluster that isn't whole. No node is lost for good in any of them.

On LINSTOR through an update and a reboot:

- **An update doesn't start while LINSTOR lacks a member that it reboots.** `LINSTOR is in sync` goes through the nodes that LINSTOR lists, and the gate `whether each member has to reboot is known` asks only about members that run the target. So the update evacuates and reboots such a member and stops at `<member>'s satellite is back`, with the member `Evacuated`. `virga incusos reboot <member>` ends the same way. With the fix a gate of both refuses before anything changed, with the `linstor node create` that registers the member. That command makes no storage pool, and the phase decides what the refusal says of one. A decide test of each.
- **An install of the controller that was cut short is finished before its update is given up.** A resume of such an update can stop at `<member> staged <target>`, when a member staged a later release by itself meanwhile, and says to abandon. The next update is refused by `LINSTOR is in sync`, since the package is half installed and the controller doesn't answer, and that gate says only how to start an instance that is stopped. No text there says to finish the install first, as linstor's own waits do, section 6.4. The phase decides how linstor adds it to a wait of the `incusos` module. A test of such a resume.
- **A reboot ends although an app was deleted meanwhile.** The postcondition `what ran on <member> runs again` fails with `<app> is gone`, on every resume too, so only an abandon ends the operation, that of an update as well. The step `start what stopped on <member>` leaves such an app alone and says so. The phase decides whether the postcondition does the same. A decide test of an app that is gone.

On OVN:

- **A central that was replaced under another name is looked for.** While the cluster still lists the old, stopped instance, a run takes that for the central at the address, section 6.5, and doesn't see the new one. A removal deletes the lost central's instance, so this is one that was swapped by hand. A decide test.
- **A power-on names the centrals that are stopped.** A Virga without the ovn module stops them as apps. The next power-on takes them for centrals outside the cluster, so its waits on the databases hold, and the last one, on the networks, runs out and names no central. A decide test of such a list.
- **A power-off that was planned before a search settled that the centrals run outside can be resumed.** Once the apps have stopped such a resume asks for a complete OVN while nothing runs, and is refused. Its plan has no note on the centrals either. A decide test.
- **A member that was evacuated by hand during an update, before its turn, counts as begun.** Its own evacuation is passed over as done. While it is down a resume still waits for every central on behalf of the member before it, and linstor's waits have the same gap. A decide test for each module.
- **The first wait of an update judges a `Blocked` member's chassis and networks.** It goes by the members that are `Online`, and an update that stages nothing has no wait before it that asks for all of them. A decide test.
- **A setup doesn't pass over a member whose last `PUT` failed.** When an operation with `ServiceEntries` changed the database, failed at a member and was abandoned, the service reads as on with the new database and the member's old chassis is still listed. The next operation then takes the member for one that works. A decide test.

**Proven by:** the tests these items name.

## 15. Appendix

### 15.1 The reference machine

The reference topology's virtual node, in one place. Every value is from the sections named.

| | Value | Section |
|---|---|---|
| CPUs, memory | 2, 4 GiB, both provisional | 8.1 |
| root disk | 50 GiB, IncusOS's minimum | 8.1 |
| data drive | one, 4 GiB, provisional | 8.1 |
| firmware | UEFI, `security.secureboot` as the host needs it, found when it isn't given | 5.2 |
| TPM | swtpm, through Incus's `tpm` device | 5.2 |
| network | one NIC on the test LAN, MTU 9000, a pinned MAC, a static address | 5.2, 8.1 |
| install medium | the release's ISO and a `SEED_DATA` seed ISO | 5.4 |
| release | the newest on `stable`, pinned by the `virga-pinned` channel | 5.3 |
| applications | `incus` | 5.4 |
| ready when | its IncusOS API reports `system_is_ready` and its applications are at the pinned release | 5.4 |

### 15.2 Assumptions about upstream

Behaviour Virga relies on that upstream doesn't document. Each has a check that fails loudly when it stops holding, but for the last twenty-nine, whose rows say what happens in its place.

| Assumption | Where upstream | How Virga notices |
|---|---|---|
| A node whose channel no release carries is offered only its own release. It held for every stable release the system tests installed, 202612151427 and 202612192303 among them. No daily build has been installed under it yet, section 14. | `checkRelease` in `incus-osd/internal/providers/provider_images.go` | The version check after a node's first boot, section 5.3. |
| A member whose Incus waits for the others to update still answers an IncusOS API request that another member forwards. Not seen yet: from 202612151427, Incus 7.7, to 202612192303, Incus 7.8, the members behind caught up within 28 seconds and the member ahead answered at its own address, and while its Incus restarted the others answered 500 for it, section 14. | the startup check in `cmd/incusd/daemon.go`, which admits the `cluster` protocol | The update's staging wait fails on its first member after 30 minutes, section 6.2. |
| A check's last status is `OS update check completed` or `<os> has been updated to version <version>` when it finished, and while it goes on its status is one of those section 6.2 lists. Any other is a check that failed. A node that reports `in_progress` says by itself when a check has ended. | `internal/update/update.go` in incus-osd at `f64ffc4` | A stage wait fails at once and names the status it took for an end, or runs to its 30 minutes with the check's status in its report, section 6.2. |
| Every release in the index has files for x86_64. The update's target is the first release that carries the channel, while IncusOS passes over one with no files for the node's architecture. | the images provider in `incus-osd/internal/providers/provider_images.go` | The stage's wait fails as soon as the check ends and names what the member staged, section 6.2. |
| Upstream signs its index under the root `Incus OS - Root E1`, SHA-256 `10:D0:90:00:12:CF:8E:60:E0:23:B4:C2:96:32:57:63:59:63:9F:F9:F2:53:24:68:4C:74:4C:8A:0C:EC:8D:47`, valid until 2045-06-21. Checked on 2026-12-22: the embedded file has that fingerprint, and the live `index.sjson` verifies against it by the chain Root E1, Update E1 and Update 2026 E1, whose signer is valid until 2027-10-20. | `internal/security/signature/rootca.go` in Operations Center at `c4a46001`, which the root was taken from | `TestInstallUpstreamIndexVerifies` fails. The offer of a real cluster's provider is then unread, and `virga incusos media` fails, section 5.3. |
| The raw image's second partition is `seed-data`, 100 MiB, and IncusOS reads a tar of seeds from its first sector on. | `mkosi.repart/01-seed-data.conf` and `incus-osd/internal/seed/seed.go` at `464517a4` | `virga incusos media` fails on an image whose second partition has another label, and `TestInstallFromMedia` fails. |
| IncusOS installs from a medium that takes no write when it has an install seed. By its source it refuses a medium it knows to be read-only without one, and goes on with one. What `TestInstallFromMedia` shows is narrower: the node took its disk for writable, `ro` was 0, every write to it failed with an I/O error, and IncusOS installed from it. | `getSourceDevice` and `performInstall` in `incus-osd/internal/install/install.go` at `464517a4` | `TestInstallFromMedia`'s `install` step fails. |
| UEFI firmware built with Secure Boot writes the variable `CustomMode` when it starts, before `BootOrder`, and firmware built without it never does. Seen on Incus 7.6 with the firmware of Void Linux: `CustomMode` a second after the start, `BootOrder` 0.8 seconds later. | `AuthVariableLib` in edk2's `SecurityPkg` | `TestHostFindsSecureBoot` compares what is found with what the host is known to need. A wrong `false` fails install step 3, section 5.4. |
| Incus attaches an ISO volume whose device sets `io.bus=nvme` as a disk and not as a CD-ROM. Read at 7.8.0 and seen on a host with Incus 7.6. | `internal/server/device/disk.go` and `internal/server/instance/drivers/driver_qemu.go` | `TestInstallFromMedia`'s machine doesn't boot, or boots from a CD-ROM. |
| Incus answers a change of a member's state with 503 while it can't reach the member yet, as after its reboot. Any request one member passes to another, that change among them, gets 500 `Target cluster member is unavailable` while the member asked has no event connection to the other, for up to a heartbeat after a reboot or a cold start, and is accepted after that. Both seen on Incus 7.8, section 14, and the 500 also on the copy of an image to the member that creates an instance. | `cluster.ResolveTarget` and, for the 500, `EventListenerWait` and `EventsUpdateListeners` in `internal/server/cluster/events.go`, in Incus at 7.8.0 | Evacuate and restore ask again on either answer for up to 15 minutes, section 6.2. The wait `every member reaches the others`, which every operation that starts a member has, waits any answer out for 2 minutes, section 5.8, and a reboot's wait `<member> and the others reach each other` for 15, section 6.2. One that lasts longer fails them and is in the error, and a 500 with another text fails the evacuate or the restore at once. |
| An application with no reload of its own, `incus-linstor`, starts its new version only at the next boot. | `common.Update` in `incus-osd/internal/applications/app_common.go` | linstor's wait for `StagedMatchesController` before a reboot, section 6.4. |
| An Incus that has lost the database's quorum, or is shutting down, still serves the IncusOS API, so the last member of a power-off can be asked. Seen on Incus 7.7 and 7.8, section 14. | the shutdown check in `cmd/incusd/daemon.go`, which lets the `os` API through | The last member's power-off step fails with no route to the node, section 6.3. |
| An Incus that has lost the database's quorum still answers `GET /1.0`, as clustered. Seen on release 202612240411, in `TestClusterPowerOffAndOn`'s `no quorum` step, where the one member left answered it within 5 ms and gave no list of the members. | `api10Get` in `cmd/incusd/api_1.0.go` at 7.8.0, which answers from the daemon's memory and the member's own database | A resumed power-off whose last member was never asked is refused by the gate `every member answers at its address`, section 6.3. `virga env stop` then says that whether the nodes are a cluster isn't known, section 5.8. |
| Incus sets an instance's `last_used_at` only when it starts it. | `recordLastState` in `internal/server/instance/drivers/driver_common.go` at 7.8.0 | A power-on leaves the apps of its list stopped as started since the power-off, section 6.3, and `TestClusterPowerOffAndOn`'s `start` step fails on the probe. It held on releases 202612151427 and 202612192303, section 14. |
| The provider `lxc/incus` reads its client configuration from the directory `INCUS_CONF` names when its block has no `config_dir`: the client's certificate, the server's and the remote `images`. Read at 1.2.1, and each run of `examples/cluster-basic` rests on it. | `Configure` in `internal/provider/provider.go` of terraform-provider-incus | The step `tofu apply` fails, since the cluster trusts no other client, and `just test example cluster-basic` with it. |
| tofu merges a root's override files in the order of their names, and a backend in one takes the place of the root's and of an earlier file's. It records the backend it chose in `terraform.tfstate` under `TF_DATA_DIR`. Read at 1.13.12 and seen there, with override files that sort before and after Virga's. | `NewModule` and `mergeFile` in `internal/configs/module.go` of OpenTofu | The step `tofu apply` applies nothing, on the check of the recorded backend, section 6.6, and `TestTheOverrideReplacesARemoteBackend` fails. |
| `tofu providers` names every provider that a root, its modules and its state need, once an `init` with `-plugin-dir` at an empty directory has run, whether that failed or not. With a dependency lock file in the root it refuses. Seen at 1.13.12. | `ProvidersCommand` in `internal/command/providers.go` of OpenTofu | An answer that names none fails the step `tofu apply`, section 6.6. One that leaves a provider out lets the root be applied with it, and `TestAProviderOfALocalModuleIsRefusedUnfetched` fails. |
| With `provider_installation { direct {} }` as its CLI configuration tofu searches no directory for a provider, and still uses the plugin cache that `TF_PLUGIN_CACHE_DIR` names. Seen at 1.13.12. | `cmd/tofu/provider_source.go` of OpenTofu | A provider in one of the directories of section 6.6 is started, and `TestAPlantedProviderIsNeverStarted` fails. Without the cache every environment downloads the provider again. |
| Incus lists the snapshots of an instance's volume under the volume, `GET /1.0/storage-pools/<pool>/volumes/<type>/<name>/snapshots`, from its database, while its list of a pool's volumes leaves them out. That they are left out was seen on Incus 7.7 and 7.8. The snapshots' list was seen on 7.8, where `Agrees` held with a snapshot of the app of `examples/cluster-linstor`. | `storagePoolVolumeSnapshotsTypeGet` in `cmd/incusd/storage_volumes_snapshot.go` and `storagePoolVolumesGet` in `cmd/incusd/storage_volumes.go` | linstor's check `Agrees` fails and names each snapshot LINSTOR has as one Incus lacks, section 6.4. |
| IncusOS gives `incus-linstor` the `friendly_version` `<satellite> [<image>]`, where the satellite is the one on disk, so the one the next start runs. It changed when an update was staged, before the reboot, seen from 1.35.3 to 1.36.0, section 14. | `SetFriendlyVersion` in `incus-osd/internal/applications/app_incus_services.go` | The gate `every node runs incus-linstor` refuses a node without one, and `ControllerAnswers` and `StagedMatchesController` fail with both versions, section 6.4. |
| LINSTOR takes the registration of a satellite that doesn't listen yet, connects to it once it does, and refuses it a storage pool until it is `ONLINE`. Seen with controller 1.35.3, section 14. | LINSTOR's controller | The step `register <node> in LINSTOR`, the wait `<node>'s satellite is online` or the step `create LINSTOR's storage pool on <node>` fails, section 6.4. |
| IncusOS makes a volume for the use `linstor` on any pool, not on `local` alone, and LINSTOR takes the dataset `<pool>/<volume>` for a `ZFS_THIN` storage pool. Seen on IncusOS 202612151427 and 202612192303. | `incus-osd/internal/rest/api_system_storage.go` | The step `create volume linstor/linstor on <node>` or `create LINSTOR's storage pool on <node>` fails, section 6.4. |
| Incus asks the controller for its version when `storage.linstor.controller_connection` is set, and refuses the setting when none answers. Seen on Incus 7.7, where the key was empty afterwards, and read at 7.8.0. | `NewClient` in `internal/server/storage/linstor/linstor.go` and `setupLinstor` in `cmd/incusd/daemon.go` | The key stays unset, and the wait `the controller answers` says so when it runs out, section 6.4. |
| Incus verifies a controller on `https` by `storage.linstor.ca_cert` alone when that is set, presents `storage.linstor.client_cert` to it, and shows `storage.linstor.client_key` only to a client that may change its config. Read at 7.8.0, not tried on a real controller. | `NewClient` in `internal/server/storage/linstor/linstor.go` and `api10Get` in `cmd/incusd/api_1.0.go` | The controller is unread with the reason, section 6.4. |
| Incus creates a pool on LINSTOR on a cluster of one member with one satellite, whatever `place_count` asks for. Seen with a count of 2 on Incus 7.8, section 14. With a count above the number of nodes the pool is created too, and its first volume fails with a placement error. So the gate `the linstor section` judges the count, section 6.4. | `Create` in `internal/server/storage/drivers/driver_linstor.go` | The step `create the Incus pool <pool>` fails, section 6.4. |
| Incus registers no satellite, and it mounts its pool on LINSTOR as a member joins, which fails unless LINSTOR has a node of the member's name that is `ONLINE`. Read at 7.8.0. | `Mount` in `internal/server/storage/drivers/driver_linstor.go` | The step `join <node>` fails, or `<node> is online with its pools` runs out. |
| Incus marks its resource definitions in LINSTOR with `Aux/Incus/type`, `Aux/Incus/name` and `Aux/Incus/snapshot-name/<name>`, and names a volume by the pool's prefix, the project and the volume, section 6.4. Read at 7.8.0 and seen on 7.8. | `internal/server/storage/drivers/driver_linstor_utils.go` | `Agrees` fails and names each volume one side lacks. |
| An evacuation stops the instances that stay on the member only after it moved the others. Read at 7.8.0, in Incus since 7.8.0. | `evacuateInstances` in `cmd/incusd/api_cluster_evacuation.go` | The step `evacuate <member>` fails on the member that runs LINSTOR's controller: the moves of its other instances fail once the controller is stopped. |
| A satellite that runs another version than the controller's reads `VERSION_MISMATCH`, and `OFFLINE` for up to 10 seconds at a time as LINSTOR connects to it again. Seen with controller 1.35.3 and satellite 1.36.0: five times in 100 seconds, four of them for about 0.1 seconds and one for 10. | LINSTOR's controller | `Synced` fails and names the satellite while it reads `OFFLINE`, section 6.4. A wait goes on through it, and runs out on one that stays so. |
| Mode `stop` of an evacuation overrides each instance's `cluster.evacuate`, so nothing moves. Read at 7.8.0 and seen there. | `evacuateInstanceAction` in `cmd/incusd/api_cluster_evacuation.go` | The step `evacuate <member>` fails in an update that changes LINSTOR's version, since an app on LINSTOR that moves can't start on the other member. |
| Mode `skip` of a restore makes the member `Online` and starts nothing itself. Incus looks every 15 seconds for a pool it missed at its start, and once it finds one it starts what ran on the member, unless that is `Evacuated`. It tries an instance up to three times, 5 seconds apart, and then leaves it. One whose container ended during the start is recorded as stopped, and a restore leaves that stopped too. Read at 7.8.0 and seen there, but for a start that Incus tries again. | `restoreClusterMember` in `cmd/incusd/api_cluster_evacuation.go`, `storageStartup` in `cmd/incusd/storage.go`, `instancesStart` and `instanceStart` in `cmd/incusd/instances.go` | The step `readmit <member>` fails on the member that runs LINSTOR's controller, since its apps can't start before the controller does, section 6.4. |
| An Incus whose member is `Evacuated` passes a request with `?target=` on, section 6.2. Seen on release 202612240411, in `TestClusterPowerOffAndOn`'s `evacuated` step, where node-3 answered through the evacuated node-2 with the boot it gives at its own address. | `apiOSProxy`, `forwardedResponseToNode` and `ResolveTarget`, read at 7.8.0 | From a machine that dials only the member being rebooted, the wait `every member but <member> is still up` times out with the others unread. |
| Incus serves a container's files over SFTP from a process of its own, forkfile, which exits 5 to 20 seconds after its last connection. Until Incus has cleaned up after it, a new connection still goes to the old socket. Incus has answered 101 by then, and the client's connection ends before SFTP's handshake does. The next connection starts a new forkfile. Read at 7.8.0 and not seen on a cluster. In a copy of Incus's relay the client saw the connection's end, `unexpected EOF`, and never a reset. | the inactivity check in `cmd/incusd/main_forkfile.go`, `FileSFTPConn` in `internal/server/instance/drivers/driver_lxc.go` and `Render` of `upgradeResponse` in `internal/server/response/response.go` | Virga tries the same container once more, section 6.4. When that fails too and no other container runs on the member, its sizes are unread, and a power-off is refused with the container's name and the reason. |
| `ovs-appctl cluster/status` prints a raft's `Status`, `Leader` and `Servers` in lines of their own, `cluster member` and a leader other than `unknown` on a server in a quorum. Without one the status is `disconnected from the cluster (election timeout)`. Seen with OVN 26.09.0 and Open vSwitch 3.7.1 from Zabbly's repository. The module's read of both databases also parsed on a real cluster of four members. | `raft_unixctl_status` in Open vSwitch's `ovsdb/raft.c` | `RaftComplete` fails and has the lines it couldn't read, section 6.5. |
| IncusOS gives OVN its own host name for the chassis, the configured one with the domain, which `GET /1.0` has as `environment.hostname`. Seen on release 202612240411, `node-1.virga.test`, and on a real cluster of four members on Incus 7.8, whose host names have a domain: both give the full name. | `incus-osd/internal/services/service_ovn.go` | `ChassisComplete` finds no chassis of a member. |
| An OVN network that fails to load as Incus starts has no warning, and Incus tries it again every minute. Until a try works it reads `Unavailable` on the member while no central accepts the member's connection, and `Created` once one does. Incus starts a member's networks before its instances, so a network fails to load on every member after a power-off when the centrals are instances of the cluster. Until the next try the member has no port `incusovn<id>a` on the uplink's bridge, and an app on it reaches other apps and not the uplink. Seen in three power-ons on release 202612240411, 45 seconds after the power-on had ended without a wait for it, and read at 7.8.0. A central that has lost its majority accepts a member's connection too, and a change then fails after about 41 seconds and leaves a new network `Errored`, seen on the same release. The module also read the port on a real cluster of four members on Incus 7.8 with a routed network, on the uplink's bridge of every member. | `networkStartup` in `cmd/incusd/networks.go`, and `startUplinkPortBridgeNative` in `internal/server/network/driver_ovn.go` | `NetworksStarted` fails where the port has another name, so the power-on's last wait on OVN runs out, section 6.5. |
| Incus lets a member's OVN networks go within minutes when the northbound database takes no change, after a wait of 30 seconds and 5 more for each further request. Seen in several power-offs, where the members after the first took up to 43 seconds, and read at 7.8.0. | `Stop` in `internal/server/network/driver_ovn.go` and `timeoutClient` in `internal/server/network/ovn/client.go` | The step `power off <member>` runs out of its 15 minutes. |
| A joining member connects to OVN and starts the cluster's OVN networks by itself, when its Open vSwitch runs. Incus ignores a failure there. Seen on release 202612240411 on a network without an uplink, and read at 7.8.0. | `clusterPutJoin` in `cmd/incusd/api_cluster.go` | The wait `<node>'s OVN networks have started` runs out, section 6.5. |
| DRBD names a replica's peers by host name, and LINSTOR has each node's in the property `NodeUname`. Seen with LINSTOR 1.35.3, `node-3.virga.test` for node-3. | LINSTOR's `GET /v1/view/resources` and `GET /v1/nodes` | A peer that no `NodeUname` names keeps the name DRBD has for it, and `Synced` reports its connection under that one. `SizesRead` finds no link between two such peers, so it refuses a volume at its exact size unless the device of every replica was read, and a power-off and a member's reboot are refused with it. |
| The provider at 1.2.1 plans a changed `target` as destroy and create, and from the release that carries `fed2cd9` as a move in place, section 6.6. The replacement was seen in `examples/cluster-basic`, section 14, the move wasn't. | the `target` attribute in `internal/instance/resource_instance.go` of terraform-provider-incus | Nothing fails. The example's lock file pins 1.2.1, and its scenario asserts the member the instance runs on alone. |
| Upstream promotes a build by adding a channel to it, and doesn't promote a daily build. In its index on 2026-12-23 each of the three stable releases was on `testing` and `stable`, and each of the three daily builds on `daily` alone. | upstream's `index.sjson` | Nothing fails. A nightly whose build was on `stable` too would write `passed-stable` and read `passed-daily`, so it would test the build again every night, section 10.2. |
| IncusOS's import runs `zpool import` without looking at what the node has stored for a pool of that name, so it takes one of the node's own that failed to load at boot, if ZFS can import it by then. It writes the key it is given over the one stored for the name, `/var/lib/incus-os/keys/zpool.<pool>.key`, before it loads it, and removes that file when it fails after that, on a wrong key for one. A pool that failed to load has then lost its stored key. Read at `f64ffc4`, not tried. | `ImportExistingPool` in `incus-osd/internal/zfs/zfs.go` | Nothing fails. Virga imports no pool itself, it names the request in the drive rule, section 6.3, and in linstor's gate `LINSTOR lists no old storage pool on <node>`, section 6.4. |
| A member that Incus lists `Online` is up. Incus lists one so for up to the offline threshold, 20 seconds, after the last heartbeat round it answered. When the leader is lost and no round is written for that long, it compares the heartbeats with the latest one and not with now, so every member of the last round stays `Online`, the lost leader too, until the new leader's first round is written. The gate and the waits of a reboot, and of each reboot of an update's roll, therefore ask each other member's IncusOS API for its readiness too, section 6.2. | `heartbeatRefTime` in `internal/server/db/node.go`, in Incus since 7.7.0, read at 7.8.0 | Nothing fails. A member whose Incus died while IncusOS runs on can still answer as ready on its fallback listener, and then passes for as long as the list has it `Online`. |
| The same of the wait `every member is online` at the end of an update's stage, section 6.2. It reads the member list alone. The waits before it have read each member the run checked through its IncusOS API, one after the other. | as above | Nothing fails. A leader lost as the last check ends is still `Online` and the stage ends. The wait before the first reboot asks the other members themselves, so it doesn't pass until the leader is back. |
| Incus gives its member list only while a majority of the database's voters is up. That is false for a moment after a loss: in 2 of 5 runs of `TestClusterPowerOffAndOn` a member that was left still gave the list right after two of three were stopped, and later answered `RAFT cluster is unavailable`. The gate `the database keeps a majority without <member>`, section 6.3, therefore doesn't count an `Online` voter that is silent at its own address while another member's answers. | the cluster database, which `GET /1.0/cluster/members` reads | Nothing fails. That the list was read no longer shows that a majority of the voters is up. Where no member's address answers, or a lost voter's wasn't asked, the gate goes by the list and can pass. A removal in that moment wasn't tried. |
| A NIC of `nictype: bridged` moves in an evacuation when its `parent` names a managed network of the project `default`, as when it names the network by `network`, section 6.3. Read at 7.8.0. | `nicBridged.CanMigrate` and `validateConfig` in `internal/server/device/nic_bridged.go` | A reboot's notes say that an instance moves while its evacuation stops it, or the other way round. `Instance.Stays()` also decides whether the controller's member evacuates in mode `stop`, section 6.4, so a wrong rule can stop every app there or move the controller. |
| A power-off that a member accepted isn't answered with an error. Incus's proxy to the IncusOS API answers 502 when its connection to IncusOS breaks, also after it passed the request on, and Virga takes that for a refusal, section 6.3. A 502 after an accepted power-off wasn't seen. | `osProxyErrorHandler` in `cmd/incusd/api_os.go`, read at 7.8.0 | Nothing fails. A resume of the power-off is refused over a member that is off, and the refusal has the 502 and the two ways out, section 6.3. |
| Deleting `DrbdOptions/ExactSize` from the definition of a volume that grew leaves its replicas connected and its device at the size it has, through a power-off too, section 6.4. Seen with controller and satellites 1.36.0 on release 202612240411. | LINSTOR's `PUT /v1/resource-definitions/<name>` | Nothing fails. The volume has its exact size again after the power-on. |
| An app on LINSTOR can't start on a member whose satellite is on another version than the controller's. LINSTOR gives no device path there, and Incus gives up after a minute, `Timed out waiting for device`. Seen with controller 1.36.0 and satellites 1.35.3 on Incus 7.8. | LINSTOR's controller | Nothing fails. A member whose apps could move stops them in place, section 6.4. |
| A restore that failed to start an instance can lose that the instance ran, so the next restore leaves it stopped. Seen on Incus 7.8 and read at 7.8.0: an instance that ends while the host isn't shutting down is recorded as stopped, and a restore starts those recorded as running. | `onStop` in `internal/server/instance/drivers/driver_lxc.go` and `restoreClusterMember` in `cmd/incusd/api_cluster_evacuation.go` | Nothing fails. The restore waits until the member's replicas can be used all the same, section 6.4. |
| A pool that fails to load as Incus starts, as one on LINSTOR does while the DRBD module isn't loaded, leaves a window until Incus tries it again, by the row on mode `skip` above. Once the module is there an instance on that pool can start before the try. When the pool loads, Incus registers the disks of every running instance on it, and counts a second mount for one that was started since Incus came up. Each later stop then leaves the volume mounted, with no error, and a delete fails with `is still in use`. The API shows nothing of it, since the pool reads `Created` on that member once the module is there. Restarting Incus and then unmounting the container's directory by hand cleared it, and the delete worked. A pool that loads and fails to mount leaves no such window, since no instance on it starts before. Read at 7.8.0 and seen there: 2 of 2 containers started before the try had it, and 1 of 1 started after it didn't. | `storageStartup` in `cmd/incusd/storage.go`, `devicesRegisterPools` in `cmd/incusd/devices.go` and `Register` in `internal/server/device/disk.go` | Nothing fails as the app starts, and nothing in Virga guards against it, which phase 10e changes, section 14. An app that a power-on, a member's restore or the step `start what stopped on <member>` of a resume starts in that window can't be moved or deleted afterwards. |
| LINSTOR gives the disk of a replica that syncs as `SyncTarget(75.23%)`, and leaves out its replication with a peer whose satellite hasn't connected since the controller started. Seen on 1.36.0 while the other satellites were at `VERSION_MISMATCH`. | `disk_state` and `replication_states` in LINSTOR's `GET /v1/view/resources` | Nothing fails. The remedy `re-attach the replicas that are behind` takes a sync whose percentage stood still for 5 minutes for one that is stuck, section 6.4. Without the percentage it would leave a stuck one out, and re-attach one that advances where LINSTOR leaves out the replication too. |
| Incus reports an instance as `Stopped` for as long as a start of it runs, and as `Running` while it stops it or cleans up after one that ended. One that runs and whose guest has said that it is ready is `Ready`. It ends a second start only with the first. Read at 7.8.0. | `statusCode` and `start` in `driver_lxc.go` and `driver_qemu.go`, and `onStopOperationSetup` in `driver_common.go`, in `internal/server/instance/drivers`, and `createWaitGet` in `internal/server/instance/operationlock` | Nothing fails. A power-on could take a start for ended that goes on, and a resume take that one for someone else's and leave the app stopped, section 6.3. |
| Incus refuses `network.ovn.northbound_connection` while a member has no Open vSwitch, and IncusOS starts one only with its OVN service. IncusOS's action `ovn-initialize` sets the key first, so it fails on a cluster that never had OVN, once its three centrals run. Seen on release 202612240411. | `setupOVN` in `cmd/incusd/daemon.go`, and `InitializeCluster` in `incus-osd/internal/ovn/ovn.go` | Nothing fails. The services are switched on before the key is set, which would be right in the other order too, section 6.5. |
| IncusOS restarts `ovn-controller` on each `PUT` of its OVN service with `enabled`, and gives the service's TLS key in clear. It keeps the settings of a `PUT` before it acts on them, also when that then fails, so the service reads as on without running. Read at release 202612240411. | `incus-osd/internal/services/service_ovn.go` | Nothing fails. Virga sends no `PUT` to a member that works, sends one that failed again, and keeps no key, section 6.5. |
| IncusOS can't switch its OVN service off when Open vSwitch didn't start. It stops `ovn-controller.service`, `ovs-vswitchd.service` and `ovsdb-server.service` by one `systemctl stop`. The first isn't in its image: IncusOS writes that unit once Open vSwitch runs and is configured, after each boot anew. While it is missing systemd refuses to stop any of the three, and IncusOS leaves the service on. The service's `:reset` fails on the missing unit too, and a `PUT` starts Open vSwitch only as the service goes from off to on, so it takes a reboot. Read at release 202612240411, in its image and in systemd 263. | `Update`, `Stop`, `Start` and `configure` in `incus-osd/internal/services/service_ovn.go`, `StopUnit` in `incus-osd/internal/systemd/systemctl.go`, and `manager_add_jobs` in systemd's `src/core/manager.c` | Nothing fails. Virga takes no failed `PUT` back and names the reboot in its error, section 6.5. Once IncusOS starts Open vSwitch on any `PUT`, the reboot isn't needed. |
| An OVN network reads `Unknown` on a member that joined after the network was made, and works there. Seen on release 202612240411 and read at 7.8.0. | `LocalStatus` in `internal/server/network/driver_common.go`, and the join in `internal/server/cluster/cluster.go` | Nothing fails. `NetworksStarted` takes `Unavailable` alone for a failure, section 6.5. |
| `ovn-controller` can't register a chassis while another one has its tunnel address and type. It logs that and tries again, and registers within a second once the other is deleted. Seen with a reinstalled node on release 202612240411. | `controller/chassis.c` of OVN | Nothing fails. The join refuses a node whose old chassis is listed, section 6.5. |
| A chassis keeps its name through a reboot and an OS update, since IncusOS keeps `/etc/openvswitch`. Seen through a reboot and three power cycles on release 202612240411, and read for an update. | `incus-osd/cmd/initrd-utils/cleanup.go` | Nothing fails. With a new name the member would be kept out by its own old chassis, by the row above. |
| A restore starts a member's networks in one try before its instances, and leaves an instance stopped whose network is `Unavailable`. Read at 7.8.0. | `restoreClusterMember` in `cmd/incusd/api_cluster_evacuation.go`, and `networkStartup` | Nothing fails. A reboot waits for a leader before it restores the member, section 6.5. |
| `ovn-northd` must not be newer than the members' `ovn-controller`, by OVN's own upgrade guide. IncusOS has the OVN its release was built with, from Zabbly's repository, and that repository moves on, so centrals installed later on an older release can be ahead of it. An `ovn-controller` skips a logical flow with a match or an action it doesn't know, and only logs `error parsing actions`. Read in OVN's `branch-26.09` and at release 202612240411. Not seen, since the repository's newest series was the release's own. | `Documentation/intro/install/ovn-upgrades.rst` and `controller/lflow.c` of OVN, and `mkosi.images/base/mkosi.conf.d/03-core-packages.conf` of IncusOS | Nothing fails. The databases, the chassis and the networks read as they should, and what the skipped flows were for doesn't happen to the apps' traffic. `examples/cluster-ovn` installs the series of `ovn-host` in the manifest of the members' release, and its install fails when the repository no longer has that series. |
| Incus refuses a project `features.networks` until OVN answers, `OVN is required for projects with "features.networks" enabled`, and refuses to switch it on for a project that isn't empty. Seen on release 202612240411 and read at 7.8.0. | `projectCheckOVNAvailable` and `projectCheckFeatureChanges` in `cmd/incusd/api_project.go` | Nothing fails. Virga makes no project. A repository gives one networks of its own after `network.ovn.northbound_connection` is set, and its centrals run in another. |
| The provider takes an instance and a per-member network, one with a `target`, out of the state at the next refresh once their member has left the cluster, since Incus answers 404 for both. While the lost node is still a member neither read gives a 404: for the network Incus answers 503 once it has the member `Offline`, and an instance's read it passes on to the member that doesn't answer. What an apply does then isn't known, and phase 13c reads it. After the removal tofu would create the network's entry again, and Incus refuses that for a network that is there with `Network is not in pending state`, whether the node is back or not. The provider imports it by `<name>,target=<member>`. Read at 1.2.1 and at Incus 7.8.0, not run. | `SyncState` and `ImportState` in `internal/network/resource_network.go` and `SyncState` in `internal/instance/resource_instance.go` of terraform-provider-incus, `ResolveTarget` in `internal/server/cluster/resolve.go` and `CreatePendingNetwork` in `internal/server/db/networks.go` of Incus | Nothing in Virga notices. The scenario of phase 13c applies once the node is removed and after it joined again, section 14. |
| The provider's delete of a per-member network deletes the whole network, on every member. It sends `DELETE /1.0/networks/<name>?target=<member>`, and Incus doesn't look at the `target`. Incus refuses it only while something uses the network. So the entry is never destroyed on its own: a member leaves the root's list of members only once it has left the cluster, when the refresh drops its entry first. Read at 1.2.1 and at 7.8.0. | `Delete` in `internal/network/resource_network.go` of terraform-provider-incus, `networkDelete` in `cmd/incusd/networks.go` of Incus | Nothing fails. The examples' READMEs say it. |
| A per-member `incus_server`, one with a `target`, fails its refresh with `Cluster member not found` once the member is gone. Unlike the provider's instances and networks it doesn't take a 404 for gone, so the entry stays in the state and each apply of the whole root fails until `tofu state rm` takes it out. Read at 1.2.1. | `syncState` in `internal/server/resource_server.go` of terraform-provider-incus | Nothing fails in the examples, whose `incus_server` has no `target`. The READMEs of the two that have one say it. |
| The provider's data source `incus_cluster` gives `members`, a map by the member's name of its address, architecture, description, failure domain, groups, roles and status. It has every member that Incus lists, whatever its status, so a lost node is in it as `Offline` until it is removed. One that joins is in it once it is a member, and not while its join is pending. On a server that isn't clustered the map is null. Read at 1.2.1 and at 7.8.0. | `internal/cluster/datasource_cluster.go` of terraform-provider-incus, `clusterNodesGet` in `cmd/incusd/api_cluster.go` of Incus | Nothing in Virga notices, and no example reads it before phase 13c, section 14. Between a loss and the removal the map still has the lost node, so an apply reads from it and may fail. |
| LINSTOR doesn't make up for the replicas that a lost node had. After `linstor node lost` a volume stays below its place count until `linstor resource-group adjust <group>`. Seen on a rehearsal. | LINSTOR's controller | Nothing fails, and `Synced` holds with one replica left. Virga names the command from phase 13c on, section 6.4. |

### 15.3 Where this departs from DESIGN.md

| DESIGN.md says | SPEC.md says | Why |
|---|---|---|
| A node's install medium is a copy of the raw image with its seed written in (A.2). | One shared install ISO and a seed ISO per node (5.4). | IncusOS reads a seed from a `SEED_DATA` device, so the engine needs no host path and no image copy per node. The raw image is built for USB sticks only. |
| Pinning the image version pins the environment (A.2). | The pin is an update channel no release carries, with a release store and a mirror on the test LAN (5.3). | IncusOS always installs the newest applications on its channel, whatever the image's version. |
| Read `index.json` (A.2). | Read `index.sjson`, the signed index. | It's the one nodes verify, and the mirror must serve it unchanged. |
| An OS update stages, orders, evacuates and reboots. | Staging is a phase of its own that already updates and restarts Incus, then the members roll (6.2). | An update check applies application updates at once. Only the OS waits for the reboot. |
| The plan is printed before anything changes. | A dry run, a run on a real cluster, a resume and a detached run list the plan first. A first run on an environment prints each entry as it ends instead (7.4). | The listing is what a confirmation is given on, and an environment asks for none. Its lines as each entry ends say the same, and output stays quiet. |
| A plan has gates and steps. | It also has waits, postconditions and notes, and hooks can constrain the order among members (5.6). | The update needs a condition to hold again before each reboot, and LINSTOR decides which member reboots when. |
| Storage pools are in the platform layer. | A member's local pools come with its join, so they are in `clustered`, and so is LINSTOR, whose Incus pool each join answers for (6.4). `platform` holds OVN and your infrastructure code (6.3). | Incus asks a joining member for its value of every pool's member-specific keys, so the pools exist before the joins. |
| A node is ready when its journal says `System is ready` (A.7). | Ready is `system_is_ready` on its IncusOS API, reached by one of three routes (5.4, 6.2). | Real nodes have no agent to read a journal through. incus-osd has no network listener of its own, so the API comes through Incus or the fallback listener. |
| A whole-cluster stop is the engine's (A.8). | It is the cluster module's `poweroff` and `poweron`, which `virga env stop` and `start` run through `op.Power`, an interface the engine defines and the module implements (6.3). | One procedure for real and virtual clusters, exercised by every layer build. |
| Stop every member in one call with a 300 s timeout, and force the ones still running (A.8). | Each member is powered off through its own IncusOS API, one after the other with the database leader last, within 15 minutes each. Machines still running after the power-off are stopped through the host (5.8, 6.3). | Only the IncusOS API reaches a real member, and stopping every member at once makes some database role handovers fail, as A.8 says. |
| Restart a member's stuck Incus with `systemctl restart incus`, through the agent (A.8). | `POST /1.0/applications/incus/:restart` on its IncusOS API, for a member that isn't `Online` or whose pools weren't all read, and whose journal has the line (6.3). | Operations never use the agent (7.2), and the same remedy works on hardware. |
| A plan and its safety gates are pure functions of the model (Decide). | A gate may also read which steps an earlier run of its operation began, from the record's log (5.6). The power-off's steps and last wait read that too, and which members this run asked, which its postcondition reads as well. The steps that power a member off and the last wait are no function of a model, since each asks a probe that dials the members' own addresses (6.3). | A resume of a power-off finds members `Offline` that it powered off itself, and only the record says so. A member that doesn't answer isn't off unless it was asked. |
| `--format csv\|json\|table\|yaml\|compact` on every list and show (Incus's conventions). | A show prints `yaml` or `json`, `yaml` by default (9). | A show's document is nested and has no table form, and Incus's own show commands print YAML. |
| Exit codes are 0 done, 2 refused with nothing changed and 1 failed (Where Virga differs). | `virga operation wait` also exits 3 when its timeout passes with the operation still running (5.6, 9). | A script that waits in pieces loops on 3, and `wait && next` can't take a timeout for done. |
| A lost member is offline, and nothing answers at :8443 (Decide is where the knowledge lives). | It is `Offline` or in a maintenance status, and nothing answers for it at its address or on its IncusOS API by any route, its fallback listener included (6.3). | Incus reports a maintenance status before it looks at the heartbeat, so a member that dies evacuated keeps it. A node whose Incus died while IncusOS runs answers only on its fallback listener, and restarting its Incus may save it. |
| By hand, the test pauses and opens a shell (Operations observe, decide, then act). | The test prints the plan as a runbook and waits for `virga env continue`, and `virga env shell` opens the shell (10.1). | A test under `go test` has no terminal of its own, and a person and an agent end the pause the same way. |
| A scenario keeps the cluster as a named layer once its lost node is removed, `c.Snapshot(t, "node-1-lost")` (Tests are plain Go). | No layer is taken while a node is lost, so the node is reinstalled first (5.7). | A layer doesn't keep the list of lost nodes, and its restore would start the dead node's machine from its disk as the kill left it. A layer that keeps the list is further work (13). |
| The staged copy is the checkout's working tree as it is (The seam). | It is what git lists, tracked files and untracked ones that aren't ignored, and leaves ignored files out (7.3). | An ignored file may hold a secret, and only git's ignore rules tell it from a source file. |
| An override file swaps the backend and the providers (The seam). | It swaps the backend alone, and your provider block takes the cluster's remote name and address from inputs (7.3). | By contract your code reads everything environment-specific from inputs, so there is no provider left to swap. |
| A scenario applies the code with `c.Apply(t)` (Tests are plain Go). | An apply is an operation, `tofu.Apply`, which a scenario runs with `c.Do` (6.6, 7.3). | Bindings, refusals and `c.Fails` work on it as on any other operation. |
| The repository's state module drops a removed member's tofu entries (Operations are Go modules). | Nothing cleans the state (14). | The provider drops them at its next refresh, and the roots of the examples import the network of a member that joined again (15.2). |
| LINSTOR, OVN and the seam are proven on the first real user config, its own tooling bound first and the modules second (First steps). | They are proven on the examples under `examples/` (14). | An example is a complete repository that anyone can run and copy. |
| The bridge needs MTU 9000, since the southbound raft never settles over Geneve at 1500. | The centrals are on the LAN and not behind a tunnel, and OVN runs with 1500 under its tunnels (5.2, 6.5). | A central on an OVN network would need itself to start. |
| Bootstrap switches the members' OVN service on, by the seed `services.yml` (A.5). | It comes on in the layer `platform`, by a step for each member, once the centrals run (6.5). | The service needs the centrals' addresses, and no join needs OVN. |
