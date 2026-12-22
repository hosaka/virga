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

- **Full depth** for everything the reference topology exercises: the substrate, installing IncusOS, the model, operations and the module API, the incusos and cluster modules, layers, environments, bindings, the CLI and the harness. A builder can plan from these sections without asking.
- **Contract depth** for LINSTOR, OVN, the seam and the adapter: what each must do, its gates and steps, and the upstream facts it rests on. Their internals are written into this file when their roadmap phase is planned.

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
- **A task runner.** Chores that work on the repository and not on the cluster stay outside: plan and apply, linting, encrypting secrets, scaffolding. A module interface built to observe, decide and act on a cluster is no fit for them.
- **What runs on the cluster.** Apps and their configuration stay in your infrastructure code.
- **Backups and restores of your data.** They are too specific to each setup. They are your modules, and the harness checks their outcome.
- **Testing Incus or IncusOS themselves.** Both have their own test suites.
- **A daemon.** Virga is a library with one binary on top. A service can come later on the library.

## 3. Supported systems

### 3.1 Requirements

To run operations on a real cluster, Virga needs only the machine it runs on to reach the cluster, with an Incus remote for it. Linux and macOS, x86_64 and aarch64.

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
| `klauspost/pgzip` | decompressing release files, and compressing the probe's image |
| `kdomanski/iso9660` | the seed ISO. BSD-2-Clause. Neither upstream uses it. It writes plain ISO 9660 names, lower case with a `;1` version, and IncusOS reads them because Linux mounts the image without the version. Phase 1 installed every node from such an image. |

When a module needs them:

| Module | For Virga |
|---|---|
| `LINBIT/golinstor` v0.66.0 | the linstor module. It is the client Incus's own LINSTOR driver uses. |
| `hashicorp/hcl/v2` with `hclwrite` | placement edits in the seam |
| `ovn-kubernetes/libovsdb` v0.9.1 | the ovn module, once reading the databases needs typed rows. Running `ovs-appctl` through exec comes first. |

### 4.2 Build

- **The module** is `hosaka.cc/virga`, on the Go version `go.mod` names.
- **`cmd/virga`** is the binary with Virga's own modules and the reference topology. Until the launcher exists it is the only binary.
- **The tools** are pinned in `mise.toml`. `just check` runs the formatting, the linters and the license check, `just test` the unit tests, `just system` the system tests, built with `CGO_ENABLED=0` so the probe can pack the test binary, section 10.1.
- **Releases** are built by goreleaser for Linux and macOS, statically linked.

The launcher and the build of a repository's `virga/` directory are in section 7.1.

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
| `plan` | gates, steps, waits, postconditions, notes, and the order among members |
| `op` | operation specs, their arguments and `op.Power` |
| `module` | the module interface, hooks and the order among modules |
| `runtime` | running a plan: confirmation, records, resuming, detaching, deadlines and the diagnosis. Carrying an operation out by an external command or by hand, and the client configuration either gets. Stopping and starting an environment, and bringing it to a layer. |
| `env` | environments: the project's keys, the lock, their life cycle, a layer's snapshots and manifests |
| `layer` | declaring layers, keys, manifests and hashing the code |
| `fault` | faults: killing, starting and reinstalling a node |
| `workspace` | the staged copy of your repository and the tools run on it |
| `harness` | scenarios and their bindings |
| `harness/probe` | the probe: its image, its container and its process |
| `cli` | the command tree, formats and help |
| `incusos`, `cluster`, `linstor`, `ovn` | Virga's modules |
| the root package | `virga.Setup` and `virga.Run` |
| `cmd/virga` | the binary |

A commit's prefix is the package it changes, as CONTRIBUTING.md describes.

### 5.2 The substrate

The substrate makes the machines a virtual cluster runs on, and nothing else in the engine touches the host. It reaches the host only through the Incus API and never through a host path, so the same code can later drive a remote Incus server.

#### The host is a remote named `virga`

Virtual clusters are built on the Incus server behind the remote named `virga`, and on no other. Virga never falls back to `local` or to the client's default remote. `local` is where a user's own machines run, and being the default doesn't make it Virga's to build on.

The user says which server Virga may use by adding the remote once:

```
incus remote add virga unix://
```

Without it, every command that needs a host refuses and prints that line. The same remote later names a remote Incus server.

#### Virga touches only what it made

On the host, Virga creates a project and a bridge per environment and, when no pool is given to it, one storage pool. Each carries the key `user.virga.owned`. What is inside a marked project is Virga's too. Virga never changes or deletes a project, network, pool, instance or volume outside of that, whatever its name.

#### What an environment is made of

| Thing | Settings |
|---|---|
| a project, `virga-<name>` | `features.profiles` and `features.storage.volumes` on, `features.networks` off |
| a storage pool | btrfs, shared with other environments, below |
| a bridge, the test LAN | plays the router: NAT, DNS and DHCP. No IPv6. MTU 9000. |
| one virtual machine per node | below |
| one block volume per data drive | in the project, attached to its node as a disk |

The bridge's name is `vg-` and eight characters of a hash of the environment's name, because an interface name stops at 15 characters.

The bridge has MTU 9000 for OVN's Geneve tunnels: its southbound raft never settles at 1500. A fixed lease in `raw.dnsmasq`, one line per instance, keeps the address of anything the configuration reaches by IP across restores.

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

#### Secure Boot is a host setting

IncusOS needs firmware that reports a Secure Boot state, and which value of `security.secureboot` gives it one depends on the firmware the host's Incus ships with.

| Setting | What Incus does | Where it works |
|---|---|---|
| `false`, the default | uses its generic firmware, with no keys | Where that firmware has Secure Boot, as on Debian. The IncusOS installer enrolls its own keys. Upstream documents this setting for an Incus virtual machine. |
| `true` | uses its Secure Boot firmware | Where the generic firmware has no Secure Boot at all, as on Void Linux. On a host of the first kind it loads Microsoft's keys and IncusOS can't enroll its own. |

- **It is set when the environment is created,** with `--secureboot` at `virga env create` or `VIRGA_SECUREBOOT` for a test run, and stored in `user.virga.host`.
- **A wrong `false` is detected.** IncusOS's initrd then stops at `Unable to determine SecureBoot state` on the console and the agent never comes up. Install step 3 reads the console log, section 5.4, and fails with an error that names the setting.

#### Snapshots

A layer is taken with every machine stopped, and a snapshot is refused while one runs: one snapshot of each machine and one of each volume attached to it, all under one name, the layer's name and the first 12 characters of its key, or `empty` for the layer `empty`. A name the machines have already is deleted from every machine before any takes it again. A machine's snapshot holds its root disk, its TPM state and its firmware variables. A restore stops every machine by force, then brings each back to the snapshot. Restoring one doesn't recreate the machine, which would delete its other snapshots. An install restores a machine's system alone, its root disk, TPM state and firmware variables, and leaves its drive volumes as they are, section 5.4.

#### The pool

An environment's machines and volumes are on one storage pool of the host.

- **An existing pool** is named with `--pool` at `virga env create`, or with `VIRGA_POOL` for a test run. Virga uses it and never changes it.
- **Otherwise the pool is `virga`.** Virga creates it the first time it's needed: btrfs, loop-backed, 200GiB, marked as Virga's. A loop file is sparse, so the size is a ceiling. The run prints a line when it creates the pool.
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
- It checks the index's signature and nothing else about its age: nothing in incus-osd reads a release's publish time. An index a few days old is accepted while its certificates are valid.

#### The pin

Every virtual node is seeded with an update channel of Virga's own, `virga-pinned`, which no release carries. The provider then offers the node its own release and nothing else, so its applications come at the version of its image and no check ever finds an update.

```yaml
# update.yaml
auto_reboot: false
channel: virga-pinned
check_frequency: never
```

An environment's release is the one `--release` or `VIRGA_RELEASE` names when it is created, else its topology's, else the newest on `stable`. It is recorded with the environment and is an input to the `installed` layer's key. Another can be asked for later, section 5.8. Any release upstream still lists can be pinned, on any machine.

After a node's first boot the engine reads the version of each application from the IncusOS API and fails the install when one differs from the pinned release. The error names this section, because it means upstream changed the fallback the pin rests on.

#### The release store

The engine keeps releases in a store on the machine that runs Virga, one directory per release. It holds the files a virtual cluster needs for the host's architecture, each checked against its `sha256`, and a copy of the newest signed index that lists the release. From phase 8 it also keeps, for each release, the index in which it was the newest on its channel, so an update can target a release that no longer is. A file is downloaded once, when an environment first needs it.

A release upstream has pruned stays usable for as long as its directory is in the store. The store is plain files, and copying a release's directory into another machine's store is all that moving it takes.

#### The mirror

Nodes never reach upstream. The engine serves the store on the test LAN over plain HTTP, the index and the files unchanged, and `provider.yaml` points every node at it:

```yaml
# provider.yaml
name: images
config:
  server_url: http://<mirror>/os
```

Plain HTTP is enough: the index is signed and every file is checked against it. The mirror serves the stored index that lists the release the environment is installing or updating to.

The mirror is part of the Virga process. It listens on the test bridge's address, and only while nodes install, or until the end of a test that offers a release: a node with its applications installed and `check_frequency: never` skips the check at boot, so nothing asks for the mirror between runs. A mirror that runs in an instance on the test LAN comes with support for a remote Incus server, see Further work.

#### Updating in a test

A test moves a virtual cluster to another release in two steps. First it offers the release, `c.Offer(t, release)`, section 10.1, which is the engine's `install.Offer`:

1. It fetches the release into the store, unless the store holds it, and refuses one that isn't the newest on `stable` in its stored index, since no node on `stable` would take it.
2. It starts a mirror on the environment's bridge that serves that index.
3. It gives each node that isn't lost the mirror's `server_url` and the channel `stable` through the IncusOS API, `PUT /1.0/system/provider` and `PUT /1.0/system/update`, each document read first and sent back whole, since a `PUT` replaces it. The provider's URL changes along with the channel, because the mirror listens on a free port each time.

The mirror serves until the test that called `harness.Start` ends, so an offer made in one step serves the steps after it. Then the update operation runs as it would on a real cluster, its target what the nodes' provider offers, section 6.2.

The mirror can't write an index, so the target has to be the newest stable release in some index the store holds. An update test therefore installs the previous stable release and updates to the current one, which upstream's current index always allows, and needs nothing kept from an earlier run.

#### On a real cluster

Virga never changes a real node's provider, channel or any other update setting. Its update operation works with whatever the cluster's own provider offers, and refuses a member that would reboot by itself once it has staged an update, section 6.2. A real cluster's observation reads no index, so until phase 7 its update has no target and stages only, section 14.

### 5.4 Installing IncusOS

#### The medium

A node installs from two volumes, both attached as ISO images:

| Volume | What it is | How many |
|---|---|---|
| the install image | the release's `image-iso` file from the release store, unchanged | one per release in the environment, shared by every node, read-only |
| the seed image | an ISO 9660 image labelled `SEED_DATA` with the node's seed files at its root | one per node, a few KiB |

IncusOS reads its seed from a device with that label when one is present, and upstream tests this path. The engine detaches both volumes after the install, as upstream requires for a seed device it didn't write itself.

The other medium, the raw image with a seed tarball at the start of its second partition, is what a USB stick gets. `virga incusos media` builds it, section 6.2, and one system test installs a node from it so that path stays proven.

#### The seeds

Every seed is built from IncusOS's own Go types in `incus-osd/api/seed` and validated before anything boots. A seed file is `<name>.yaml` or `<name>.json`. IncusOS silently ignores a `.yml` file on a seed device. `<...>` comes from the topology and the environment.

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

`applications.yaml` lists `incus`. A module adds what it needs through its part in the seeds: linstor adds `incus-linstor`.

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
| `Topology` | the cluster's description as it was given, section 8.1. Empty when a real cluster is read without one. | the setup, or the environment's project |
| `Nodes` | by name: every node of the topology and every member, each with the address it's reached at | the topology and the member list |
| `Server` | the server's version, its cluster-wide config keys, the address of the member that answered and the fingerprint of the cluster's certificate, which names a real cluster, section 5.6. Absent until the cluster is formed. | `GET /1.0` |
| `Members` | by name: address, roles, status and its message, architecture, failure domain, groups | `GET /1.0/cluster/members` |

A node is a machine. A member is a node that Incus counts in the cluster. Before bootstrap a model has nodes and no members, and a node about to join is a node and not yet a member. Module parts that hold something per machine are keyed by node name, so `virga status` works on a single installed node and bootstrap can gate on nodes that are no one's members yet.

The topology is in the model because a plan is decided from the model and the arguments alone, and bootstrap and join decide from the description.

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
- The core holds the topology the cluster was observed against. A real topology's network seeds can hold keys, WireGuard's for one. Phase 7 brings real topologies and decides how their secrets stay out of the model.

#### Observing

Each module has one observer that fills its part. Observers run in the order of what they read: the core first, then each module after the modules it declared. An observer gets the model built so far, which is how linstor finds its controller in `storage.linstor.controller_connection` and ovn its centrals from `network.ovn.northbound_connection`.

A source that doesn't answer isn't an error of the observation. The observer records what it couldn't read at the grain it reads it, a member or a controller, with the reason. A lost node's IncusOS API never answers, and the model of that cluster still has to be whole enough to plan its removal. Checks and gates treat what couldn't be read as not satisfied.

The core reads from every candidate at once, a real cluster's addresses or an environment's nodes, and takes the first that answers as a member of a cluster, cancelling the others. A member that is down costs nothing once another answers, and `Server` has the address of whichever answered first. When none answers as a member, the core waits for every read. A real cluster's first address in order that answered is then a single node, and an environment's nodes are its topology's.

A real cluster from none of whose addresses an answer comes back, each connection failing or timing out, is observed from the earlier model: the run's last whole observation, or a resume's recorded model. Its core is the earlier model's nodes at their addresses, with no server and no members, so a power-off can see its last member gone. Such a model never becomes the earlier one, and the cluster keeps the name the earlier model gives it, its certificate's fingerprint, section 5.6. An address that answers with an error fails the observation, and so does a first observation, which has no earlier model.

Every read is bounded. The nodes are read in parallel and a node's read gets 30 seconds at most, so a node that accepts a connection and never answers, as a paused machine does, costs its own entry and nothing else.

#### What a module keeps

Some facts can't be observed. Which instances the last power-off stopped, or that a drive held a pool before its node was reinstalled, is known only because Virga did it.

A step can keep such a fact: a small JSON document under its module's name, which replaces what the module kept before. Keeping nil removes it, and so does keeping a nil pointer, slice or map. Each observation loads every module's document once, after the core, and hands each observer its own, so it reaches a plan through the model like everything else. Environments and real clusters keep through one interface, `module.Keeper`, so a module keeps the same way on both.

- **For an environment** it is on the project, `user.virga.kept.<module>`. A layer's manifest holds a copy, and restoring the layer brings it back.
- **For a real cluster** it is a file per module under `<state>/virga/clusters/<fingerprint>/`, local as the records are. Section 5.6 has the name before bootstrap has formed the cluster.
- **A document that couldn't be saved fails its step at once,** since no observation would bring it back.
- **A gate never rests on it,** because it may be missing. Kept state feeds notes and choices: what a power-on starts, a warning about a drive.
- **It holds no secrets,** as the rest of the model.

#### Recorded models

A model serializes to one JSON document: the core, then each part under its module's name. A recorded model is that document in a file. Checks and decide steps are unit-tested against recorded models, and a recorded model loads only in a binary that has every module the recording names. A recording with a field the binary doesn't know is refused with the part named, so a recording that no longer matches its types fails loudly instead of loading with zero values. A field the recording lacks loads as its zero value.

The recorded models committed to Virga's repository come from virtual clusters only. A model of a real cluster holds no secrets, but it still describes someone's infrastructure, and it stays on the machine that recorded it.

#### Checks

A check is a Go function of the model that returns an error: `cluster.Healthy`, `linstor.Replicas(vol, 3)`, `ovn.RaftComplete`. A check that takes arguments is a function that returns a check. The same check serves four uses:

- `Eventually` in a test, while things settle
- an assertion after a step
- an operation's postcondition
- `virga status` on a real cluster

### 5.6 Operations

An operation observes the cluster into a model, decides a plan from it, and only then acts. The same code runs on a real cluster and on a virtual one.

#### The plan

A plan is built by the operation's owner and by every loaded module that takes part in it. It has four kinds of entry:

| Entry | What it is | When it runs |
|---|---|---|
| gate | a named condition on the model that must hold for the operation to be safe | all of them, before any step |
| step | one change: what it says, how to do it, and how to tell it's done | in plan order |
| wait | a check that must hold within a deadline | in plan order, before the entry after it |
| postcondition | a check that says the operation worked | all of them, after the last step, within a deadline |

Every gate from every module is evaluated before anything changes, and all the failures are reported together. An operation with a failed gate is refused: nothing changed, exit code 2. Its error reads `refused, nothing changed:` and then every failed gate with its reason.

A wait is for a condition that has to be true again mid-operation. The OS update waits for replicas to be in sync before each next reboot, which a gate at the start can't promise.

A plan can also carry notes, lines printed with the plan before the confirmation. A note warns without refusing: a member that boots a newer OS at its next power-on, for one.

Postconditions decide whether an operation worked, whoever carried it out. For a removal: the member is gone, the OVN rafts and chassis are clean, LINSTOR forgot it. The owner and every hook add their own. They are checked together, as one wait named `postconditions` with a deadline of 5 minutes, so a timeout prints the diagnosis as any wait's does.

#### Order

The owner's plan function decides where its own entries go and where each hook is called. Among the modules that implement a hook, a module runs after the modules whose parts it declared it reads, and the order of the module list breaks ties. Listing modules in another order can't reorder an operation.

#### Waits

A wait polls its check every 10 seconds until it holds or its deadline passes.

- **It says why it's still waiting,** printing what the check reports whenever that changes, and nothing while it stays the same.
- **A check can say that waiting won't help.** The wait then fails at once with the check's reason. A DRBD connection that went `StandAlone` never recovers by waiting.
- **A wait can carry one remedy,** a step that runs when the check's report hasn't changed for a stall period, and says whether it found anything to fix. Only a remedy that did something leads to a stall failure: if the report still doesn't change for as long again, the wait fails and prints the diagnosis, as a timeout does. A remedy that found nothing to fix leaves the wait running to its deadline, and runs again after the next stall period without a change, since what the wait waits for may still be on its way. A remedy that fails on an error the cluster answered, as a step does below, fails the wait at once. LINSTOR's sync wait re-attaches replicas that stopped resyncing.
- **On a timeout it prints a diagnosis:** what each member sees on its own, as section 7.4 describes.

#### Order among members

An operation that works through the members one by one has an order of its own, and its hooks can constrain it. A hook gives constraints, `plan.Before`, each saying that one member comes before another and why, and the owner sorts the members with `plan.Order(preferred, constraints)`: at each place it takes the first member of its own preference whose predecessors are placed, so every constraint holds and the preference decides the rest. A constraint that names a member the cluster lacks is passed over. Constraints that contradict each other fail a gate that names them, each as `<first> before <then> (<why>)`. The update prefers the members that don't vote first, then the voters, the database leader last, each group by name, and its hook is `incusos.Orderer`, section 6.2.

#### Steps

A step says how to tell it's done with its `Done`, a check of the model like any other, and the runtime asks it twice. What couldn't be read doesn't count as done.

- **Before the step,** against the live cluster. A step that is already done is skipped and shown as such.
- **After `Do` returns,** against a fresh observation at once and then every 10 seconds until the step's deadline, a minute unless the step names another. A step that never becomes done has failed, whatever `Do` returned.
- **An error the cluster answered fails the step at once,** an error status or an operation that ended in failure, and `Done` isn't asked. `Do` marks such an error with `plan.Final`, as it marks any failure that waiting can't change, a document it couldn't keep for one. An answer that waiting changes isn't final: the `Do` asks again within its step's deadline, as the reboot's evacuate and restore do while Incus answers 503 for a member it can't reach yet, section 6.2. Any other error, a connection that broke or a timeout, may have lost the answer, so it goes to the run's log and `Done` decides until the deadline: a join whose request loses its connection while Incus restarts is done once the member shows up. An error that isn't marked counts as a lost answer.

A step with nothing observable, restarting a service for one, leaves `Done` out. It fails when `Do` does, and the operation's record decides whether it ran.

#### The operation record

An operation writes a record once its gates have passed and it is confirmed, before its first entry, unless a command or a person carries it out, below. The record is the directory `<state>/virga/operations/<id>/` and holds three files:

| File | What it holds |
|---|---|
| `model.json` | the model the plan was built from |
| `log.jsonl` | a line per gate, step, wait and postcondition, with the run and the outcome, and a line when a step's `Do` begins |
| `record.json` | the operation, its cluster, the id and arguments of each run, its status and the process that holds it |

A run names the record of its first operation by its own id and each later one by a new id of the same form, as a layer's build does for its bootstrap and its power-off. A resume goes on under the record's id.

A plan is a pure function of the model and the arguments, so the record reproduces the plan exactly. `record.json` is replaced whole and the log grows a whole line at a time, so a kill leaves a record that reads, and a last line the kill cut short is ignored.

The record is what resuming works from. A plan rebuilt from the live cluster can't finish a removal: once the member is gone from Incus, nothing says which OVN raft server or chassis was its.

- **The plan's structure comes from the recorded model.** Resuming rebuilds the plan from it and walks the entries in order, asking each step's `Done` against the live cluster.
- **Its safety comes from the live cluster.** A gate is a function of the live model, and every gate runs again on resume. A gate has to pass when its subject is already gone. If the lost node answers again between the failure and the resume, the gate refuses. It has to pass on what its own operation already did too: a node that is a member of the cluster being formed passes bootstrap's gates, so a bootstrap can be resumed and run twice. Where the live model can't tell, a gate also reads which steps an earlier run of its operation began, `Plan.Began`, from the record's log: poweroff's gate passes a member that isn't `Online` once its power-off began, section 6.3.
- **The record serves the rest of the runtime too:** `virga operation show`, `virga operation log` and `virga operation wait` read it, and `--detach` hands it to another process, below.
- **A record holds a recorded model,** so a run that failed is a test case for the decide step that planned it, on the machine that has the record.

An operation is unfinished from the moment its record is written until it ends as done or is abandoned. A failed step, a wait that timed out and a process that died all leave it unfinished, and so does a run that SIGINT, SIGTERM or SIGHUP ends, which cancels what runs. A refused operation changed nothing and leaves nothing behind, and a run interrupted at its confirmation is refused.

While a process runs an operation, the record names it: its host, its process id, the host's boot and the process's start time. A process that got the same id later, after the holder ended or after a reboot, isn't the holder, and a record that names no boot and start time is held by no process of its host. The record names no process once the run ends.

A cluster has at most one unfinished operation. Starting another is refused with exit code 2, and the message names `virga operation resume <id>` and `virga operation abandon <id>`. A dry run starts nothing, so it isn't refused: a note names the unfinished operation, and the dry run writes no record and takes no lock.

- **Resuming can change flags.** `virga operation resume <id>` takes the operation's own flags, and one that is given replaces the recorded value. Positional arguments can't change. The plan is rebuilt from the recorded model and the new arguments, and the record keeps both sets. A join that failed on an old pool goes on this way with `--wipe`.
- **A resume is checked like a first run.** It observes the cluster, runs every gate of the rebuilt plan against that live model, and prints the plan with what is done and what is left. On a real cluster it asks for confirmation again, so a wipe added on resume is listed before anyone confirms it.
- **A resume is refused,** with exit code 2 and nothing changed, for an id no record has, a record that is done or abandoned, one of another cluster than its target is now, one whose operation or recorded model needs a module this binary lacks, and one a process may still run: its holder on this host while that process lives, or a holder on another host, which this host can't tell is gone. The refusal says which.
- **Abandoning gives an operation up** and changes nothing on the cluster, and the record stays readable. `virga operation abandon` refuses a record whose holder still runs on this host and names the process, which would overwrite the abandon as it ends.
- **Entries have names.** The log refers to a gate, step, wait or postcondition by its name, unique within its kind, so a plan that gained a step still knows which of the others ran.
- **A restore ends it.** Restoring a layer or deleting an environment abandons the environment's unfinished operation and says so, because the cluster it described is gone. The records stay readable. A restore refuses, before any machine stops, an operation whose holder still runs on this host, as `virga operation abandon` does.

A record names its cluster. An environment is named by its name and by the id it got when it was created, so a new environment under an old name inherits nothing. A real cluster is named by the fingerprint of its certificate, and before bootstrap has formed it, by the name given to `--cluster`. A record is local to the machine that ran the operation, see Limitations.

A run's record and what its steps keep, section 5.5, are under the name its first observation gives the cluster. A real bootstrap would leave both under the remote's name, and a later run that finds the cluster formed would look under its fingerprint. Bootstrap and join refuse a real cluster until real topologies come with phase 7, section 6.3, and phase 7 settles where the two go once the cluster is formed.

#### Carried out by a command or by hand

An operation can be carried out by an external command, section 7.1, or by a person, section 10.1, in place of its plan's gates and steps. The run refuses a cluster with an unfinished operation as every run does, builds the plan for its postconditions and its notes, and prints the notes. A dry run and a run on a real cluster list who carries it out, `command <path>: to do` or `by hand: to do`, and the postconditions, and a real cluster asks for the confirmation. Then the operation is carried out, and its postconditions are waited for as one wait named `postconditions`, 5 minutes, as any plan's are. The run ends with `operation <module>.<operation>: done`.

Such a run writes no record. The engine has none of the command's or the person's steps to resume from, and a command's refusal changed nothing. A resume that a command or a person would carry out is refused with exit code 2, since there is no record to go on from.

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
- **`--detach` with `--dry-run` is a usage error.** An operation a command or a person carries out is refused with `--detach`, exit code 2, since it keeps no record to go on with.

`virga operation wait <id>` reads the record every second until the operation has ended or `--timeout` passes, 5 minutes by default. An operation has ended once it is done, abandoned, or unfinished with no process left that may run it, so a wait on one whose process died returns at once. One held by a process of another host counts as running, since this host can't tell whether that process is gone. A long operation is waited for in pieces that fit a tool's time limit, by running `wait` again for as long as it exits 3. `show` and `log` read the same record.

| Exit code | `virga operation wait` |
|---|---|
| 0 | the operation is done, `operation <id>: done` |
| 1 | it ended unfinished, with its failure or `its process is gone` and how it goes on, or it was abandoned, or its record couldn't be read |
| 2 | a usage error, or an id no record has |
| 3 | it was still running when the timeout passed: `operation <id> is still running after <timeout>, at <kind> <name>`, the last entry of its log |

A script can then loop on 3, and `wait && next` can't take a timeout for done.

### 5.7 Layers and the cache

A layer is the state of a whole virtual cluster at one point of its build, kept as a snapshot of every machine and every volume attached to it, taken under one name while all of them are stopped. A test starts from the lowest layer it needs.

| Layer | What it holds | Built by |
|---|---|---|
| `empty` | the machines, their disks, TPM and firmware state, the test LAN | the engine |
| `installed` | IncusOS installed from seeds, every node ready, the release pinned | the engine |
| `clustered` | the cluster formed, every node joined with its local pools | `virga cluster bootstrap` |
| `platform` | LINSTOR and OVN where used, then your infrastructure code. The reference topology has none. | the modules' operations and your code |
| a named layer | whatever a test left, under the name it gave | that test, or `virga env snapshot create` |

#### Declaring a layer

`empty` and `installed` are the engine's. A layer above them is a value: its name, the layer below it and the intents that build it, in order.

```go
// package cluster
var Clustered = layer.New("clustered", layer.Installed, Bootstrap.With(BootstrapArgs{}))
```

- `clustered` is the cluster module's, since the engine imports no module.
- `platform` is declared in your adapter, because what it builds is yours.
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
| `installed` | the release | `hosaka.cc/virga/install` |
| a declared layer | the arguments of each intent, and the topology's section of each module that builds it. The staged copy of your infrastructure code joins it with the seam. | the module that owns each intent and every loaded module that takes part in one, and the same for the power-off and power-on of the module that implements `op.Power`, since every build ends with a power-off, section 6.3 |

The code is what the layer actually depends on, package by package:

- **The packages** are those that build the layer and everything they import, listed with `go list -deps`.
- **A package built from local source** is hashed by the content of its source files, test files left out. That covers your own modules, a replaced checkout, and Virga itself while it's being developed.
- **A released module** counts once, whichever of its packages are reachable, with the hash `go.sum` records for it, which pins its contents and not only its version string.
- **The standard library** counts as the Go version.
- **An intent whose spec names a command,** section 6.1, adds the hash of the file at that path, an input `command <path>`. A file that can't be read fails the key. A layer is built by its intents' own specs and never through a scenario's bindings, section 10.1, so a binding adds nothing.

Editing an app module or a test leaves the cluster layer alone. Editing bootstrap, or a helper it imports, makes the cluster layer and every layer above it stale. A comment counts as an edit, which is the price of not parsing the code.

One function computes the keys, whoever asks, so the CLI and a test run on the same checkout get the same ones.

- **In a source tree,** a process whose working directory is inside its main module's source, with a Go toolchain on the path, hashes with `go list`. A test run does, and so does a `cmd/virga` built and run from Virga's checkout. The launcher's builds will too.
- **A released binary** hashes nothing. It is one whose build info gives its main module a version that isn't `(devel)` and doesn't end in `+dirty`, and a hash for every dependency. Every layer takes the whole binary as its code: its main module at that version, each dependency with its hash, and the Go version.
- **Any other binary can't tell what it was built from,** and says why: `go list` fails in its source, with go's error, its source is there and no go tool is on the path, it was built from a tree with changes that weren't committed, or it is a development build run outside its source.

A binary that can't tell its code keys no layer. Every snapshot is stale and what changed is that reason alone. A restore needs `--reuse-stale`. A build or a prune is refused with exit code 2, and the error says to run it from its source tree. `virga env create` refuses before it makes sure of the pool, so nothing has changed.

A named layer's key is a hash of its name, the key of the layer it was taken on and, for one a test takes, the code of the test binary that took it, since the steps that led to it are that code. Its manifest holds the release of the layer below.

- **The test binary's code** is every package of its test package and everything they import, its test files included, built with its tags, hashed as above.
- **`c.Snapshot(t, name)`** stops the cluster, takes the layer keyed with that code and starts the cluster again, section 10.1.
- **`harness.Start` restores a named layer** only when its whole key matches, or with `VIRGA_REUSE_STALE` the newest of its name, and never builds one. Without such a snapshot it fails the test, says what changed, and that the test that calls `c.Snapshot` takes it.
- **One that `virga env snapshot create` takes** has no code in its key, only its name and the layer below.
- **No layer is taken while a node is lost.** A layer doesn't keep the list of lost nodes, section 5.9, and its restore would start a dead node's machine from its disk as the kill left it. `virga env snapshot create` refuses with exit code 2 and `c.Snapshot` fails the test, before anything stops, and the refusal names the lost nodes and `virga env reinstall <node> <env>`.

#### The manifest

Each layer has a manifest on the project, `user.virga.manifest.<layer>.<key>`: every input with its own hash, the code one local package or released module at a time, and the release the layer was built on. `clustered`'s is about 7.5 KB. When a key doesn't match, the engine compares manifests and says what changed, "package hosaka.cc/virga/cluster changed" or "the topology changed", not just that something did.

The manifest also holds what the modules kept when the snapshot was taken, section 5.5. The list of apps `poweroff` stopped is there, which `poweron` needs to start them again.

#### Getting to a layer

`virga env create`, `virga env rebuild` and `harness.Start` bring an environment to a layer the same way. The layer's snapshot is restored when its key matches. Otherwise the highest layer below whose key matches is restored, and every layer from there up is built.

- **`empty` is the environment as `virga env create` makes it.** When its key doesn't match, or `virga env rebuild empty` asks for it, the environment is deleted with every snapshot it has, the named layers among them, and created again under its name, with a new id, on the same pool and with the same Secure Boot setting. A line says so, with what changed.
- **Every restore puts back** what the modules kept and the release the layer was built on, both from its manifest. A restore by key puts back the setup's topology too, so a build above it reads the module sections its key was made of. Until every machine is back, `user.virga.layer` names no layer, and the restored layer's keys are written in one update.
- **A layer is there** when every machine and every volume attached to it has its snapshot and the project its manifest. A snapshot that failed halfway leaves a layer that isn't there.

#### Reusing a stale layer

Rebuilding the cluster layer costs minutes, and an edit to a comment in bootstrap doesn't need it. Reusing a stale layer is allowed, as a choice:

- **`--reuse-stale` applies to the layer asked for.** `virga env snapshot restore --reuse-stale` restores its snapshot whose key matches, else its newest whatever its key, and so does `harness.Start` with `VIRGA_REUSE_STALE`, which `virga test --reuse-stale` sets. A layer with no snapshot is built by key as always, and a stale layer below it is never built on.
- Every such restore prints the layer and what changed since it was built, from the manifest.
- `virga env rebuild <layer>` does the opposite and rebuilds a layer whose key still matches, from the highest layer below whose key matches.

#### Where layers live

Layers are snapshots inside the environment, so an environment's layers go when it does. `virga env snapshot list` shows them, the newest first, with their keys, the layer each was taken on, when, whether each is current and which one the machines run from. It reads without starting a run, so it leaves no run directory. A named layer is current while the layer it was taken on is: the command line can't hash a test binary, so `list` and `prune` judge a named layer a test took by the layer below too. An environment keeps one snapshot per layer name and key.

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
| `user.virga.release` | the pinned release, section 5.3, and after a restore the one the layer was built on |
| `user.virga.subnet` | the /24 its test LAN uses, section 8.1 |
| `user.virga.host` | the host settings it was created with: the storage pool and Secure Boot |
| `user.virga.layer` | the name and key of the layer its machines currently run from, none while a restore runs |
| `user.virga.manifest.<layer>.<key>` | a layer's manifest, section 5.7 |
| `user.virga.kept.<module>` | what a module keeps, section 5.5 |
| `user.virga.continue` | `waiting` while a test waits on a person, set by the test, then `continued`, set by `virga env continue`. The test removes it once it goes on or gives up, and a restore removes it, section 10.1. |
| `user.virga.lost` | the nodes a fault destroyed, a JSON array of their names, sorted, section 5.9 |
| `user.virga.client.certificate`, `user.virga.client.key` | the client certificate the nodes trust, and its key |

The client key is on the project because whoever can reach the project can already run commands in its nodes through the agent. Keeping the key elsewhere would protect nothing. It is a throwaway key, made for this environment and trusted by nothing else.

Layers are snapshots of the environment's machines and volumes, so an environment's cache lives and dies with it. Section 5.7 has the keys.

`virga env create` makes the machines and installs them, so it ends at `installed` with the nodes running. `--layer` names a layer above it to build to, section 5.7. `--layer empty` is a usage error, since the machines of `empty` have no system to start.

- **A name that is taken is refused** with exit code 2 before the pool or anything else is touched, and the error names `virga env delete <name>`. It is checked again inside the lock: the project is the lock of an environment not made yet, since Incus creates a project of one name once. Of two creates of one name the loser is refused the same way, and is never told to delete the winner's environment.
- **An environment that doesn't exist is refused** with exit code 2 wherever a command names one, and the error names `virga env create <name>` and `virga env list`. `virga env delete` is the exception: it says the environment doesn't exist and exits 0.

The release a layer is built on is the one `--release` or `VIRGA_RELEASE` names, else the environment's own. `virga env rebuild <layer> --release` pins the environment to another release and builds from `installed` up. The snapshots of the old release stay, for `virga env snapshot prune` to delete.

`virga env create` and `harness.Start` end with the environment running. `virga env rebuild`, `virga env snapshot create` and `virga env snapshot restore` leave it stopped, and say that `virga env start` starts it.

#### Stopping and starting

`virga env stop` and `virga env start` run `virga cluster poweroff` and `poweron`, section 6.3, and stop and start the machines through the host.

- **`virga env stop`** runs the poweroff when the nodes form a cluster, deciding that and planning the poweroff from one observation, then stops every machine that still runs, within 2 minutes and then by force. A poweroff that refuses changes nothing, and its error names `virga env stop --force`, as `virga env snapshot create`'s does. A first poweroff refuses a member that isn't `Online`, one whose machine was stopped behind Virga's back for one.
- **`virga env stop --force`** stops every machine at once and runs no operation, as a power cut does. It is the way out of an environment whose poweroff refuses.
- **`virga env start`** starts every stopped machine, then asks each node's own Incus every 10 seconds whether it is clustered, since a clustered node answers only once its database has a quorum. That is the wait `the nodes say whether they are a cluster`, which prints its report whenever it changes, as a wait does. A round ends at the first node that answers clustered, and a timeout gives the last whole round's report.
- **Once one node answers that it is clustered,** `virga env start` waits until poweron's gates hold, as the wait `the gates of cluster.poweron hold`, so a gate that refuses on a list Incus can't read yet is waited out, then runs the poweron planned from the observation they held on. A list that comes and goes after a reboot can't refuse it then. It runs none once every node has answered that it isn't. A real `virga cluster poweron` still refuses at once.
- **The two waits share 15 minutes,** counted from when the start begins. Then it waits until every node is ready. A timeout of these waits or of the poweron's own prints the diagnosis and names `virga env stop --force`.
- **A lost node is left down,** section 5.9: its machine isn't started, it isn't asked whether it is clustered and it isn't waited for, and a line names the lost nodes and `virga env reinstall <node> <env>`. The poweron still waits for a lost node that is a member, as a dead member holds a real cluster's power-on. The start then fails and leaves the poweron unfinished, and `virga operation abandon` and `virga cluster remove` take the node out of the cluster.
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
| `Start(node)` | refuses a node that isn't lost. It powers a killed node on again with its disks as they were, then takes it off the list. It is the case "a node that answers again isn't lost". | full |
| `Reinstall(node)` | installs the node again, section 5.4: its system from its `empty` snapshot, its data drives kept as they are. Then it takes the node off the list. It is how a lost node is rebuilt, and how a rebuilt node meets its old pool. `virga env reinstall` runs it, under the environment's lock. | full |
| `Partition(groups)` | nodes in different groups can't reach each other. The host still reaches all of them. | contract |
| `SlowDisk(node, drive, limit)` | caps a drive's throughput with the disk device's `limits.read` and `limits.write` | contract |

A node the topology lacks is an error of each fault. The lost nodes are the project's `user.virga.lost`, and `virga env show` lists them. A restore removes the list, in the same project update that records the restore, since every machine comes back from the layer's snapshot. No layer holds a lost node, because none is taken while a node is lost, section 5.7.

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
- **A module that owns operations** implements `op.Owner`, whose `Operations` lists them, and each becomes a command under the module's name, section 9.

An operation is carried out by a plan or by an external command. A spec has `Plan`, or `Command` with the path of a tool and `Posts`, a function of the arguments that gives its postconditions, since it has no plan to carry them. `op.New` panics on a spec with both `Plan` and `Command`, with neither, or with `Posts` and no `Command`. A script kept for now is then an operation like any other, with a name, help and postconditions, on a real cluster as well as in a test. The CLI carries it out by its command, section 5.6, and its help gives a command's exit codes. A definition's `Command()` is `""` for an operation its plan carries out. Section 7.1 has the contract an external command follows.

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
	s, ok := From(c).Satellites[a.Member]
	if !ok {
		return // never in LINSTOR, or already lost
	}
	// p.Gate(...), p.Step(...), p.Post(...)
}
```

- A hook adds gates, steps, waits and postconditions to the plan it's given. It changes nothing itself.
- A hook takes the operation's arguments struct, so a new argument doesn't break the modules that take part.
- **The spec's `TakesPart`** says whether a module implements one of the operation's hooks, and the operation's help names each loaded module for which it does.
- An operation with more than one moment has one method per moment. The OS update has one before a member's check and one before the first reboot, the reboot one before a member's reboot and one after, which the update's roll calls for each member, and the join one before the join and one after.
- Every module that implements a hook carries the `var _` line, so the compiler rejects a method whose name or signature drifted.

The cluster module's remove knows nothing of LINSTOR or OVN. A cluster on plain ZFS loads incusos and cluster only, and its remove is the cluster module's entries alone.

### 6.2 incusos

The incusos module owns what happens to a node's operating system: updates, reboots, the nodes' storage and, from phase 7, install media.

#### Its part of the model

Per node, a member or not, read from that node's own IncusOS API:

| What | From |
|---|---|
| the running release, the release staged for the next boot, whether the system is ready, the uptime, and when the node booted, below | `GET /1.0`, `environment.os_version`, `os_version_next`, `system_is_ready`, `uptime`, and the read's round trip |
| whether IncusOS reboots by itself once it has staged an update, the update channel, check frequency, and the last check: its status, when it began, whether a reboot is needed | `GET /1.0/system/update`, `auto_reboot`, `channel`, `check_frequency`, `status`, `last_check`, `needs_reboot` |
| the provider | `GET /1.0/system/provider` |
| each application's version, its friendly version and whether it's pinned, or why its read failed | `GET /1.0/applications/<name>` |
| each drive: its id, whether it boots the node and the pool it's a member of. Each pool: its type, drives and volumes. | `GET /1.0/system/storage` |
| the security state: Secure Boot, the TPM, whether the node counts itself degraded. Never the recovery keys. | `GET /1.0/system/security` |
| the fallback listener: whether it's active, its address, whether it's persistent, and the fingerprints of the certificates it trusts | `GET /1.0/system/fallback-listener` |
| the route that answered, below | the client |
| the reason, when the node doesn't answer | the failed request |

The boot is the answer's time less the uptime, to the second, `booted`, the latest the node may have booted. `boot_spread` is how much earlier it may have booted, in whole seconds: the read's round trip, rounded up to the second, and the second the uptime is truncated to. `virga incusos reboot` tells a reboot by the boot, below. The uptime alone can't tell it, since it passes the value it had before again minutes after the reboot.

On a virtual cluster the part also holds `offers`, what each `images` provider the nodes follow offers: for each `server_url` and channel, the newest release that carries the channel, none when no release does, or why the index couldn't be read. The observer reads `<server_url>/index.sjson` once per server, within 30 seconds and with no proxy, since the mirror is on the host's bridge. The index is signed, so the read presents no certificate and pins nothing. A real cluster's observation reads no index: its status and its power waits must not fetch upstream's, and after a power cut there may be no internet yet. Until phase 7 reads the offer for the update alone, a virtual cluster's index is read on every observation, section 14.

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

The module's client tries three routes to a node, in order:

| Route | When it works |
|---|---|
| the node's own address, port 8443, `/os` | Incus on the node is up. The normal case, and the only route to a node that isn't a member. |
| another member that is `Online` or `Blocked`, with `?target=` | the node is a member whose Incus is starting. While a stage runs every member behind is `Blocked`, so those are tried too. |
| the node's fallback listener | it is active, and Virga knows where it listens: on a virtual node the port the install fixed, on a real one the port found in an earlier model, else a port the other nodes report for theirs, below |

- **A route didn't answer** when the request failed before a response, or the response was 502 or 503. An Incus that is starting answers 503, and Incus's proxy answers 502 when incus-osd is down.
- **On the second route a 500 is no answer either.** Incus answers 500 when the forwarding member can't reach the target, read in Incus at `b2f925d`.
- **Any other status is the node's own answer,** an error included, and no other route is tried.
- **A client tries the route that answered last first,** then the others in order. Every observation starts a fresh client, so each one reaches a node at its own address first, section 7.2.
- **A change goes by the route that answered last and no other.** A request that failed without an answer may still have been carried out, so a change is never sent twice.
- **A virtual node's server certificate isn't verified.** It doesn't exist before the first boot and changes when the node joins a cluster, and the test LAN is a bridge on the host.
- **A real cluster's certificate is pinned** to the one the Incus client stored for the remote, as the client itself does it, so a member reached at its own address verifies without a hostname. A remote with no stored certificate is verified by the system's roots.
- **A virtual node gets `listen_address: ":8445"` at install** and nothing else. A failed Incus is then reachable at a known port, and the listener still starts only when incus-osd starts it, as on a real node with defaults.
- **A virtual node's listener trusts Virga** because the environment's client certificate is in every node's Incus seed, section 5.4.
- **A real node's listener is found in an earlier model:** the run's last whole observation, or for a resume's first observation the recorded model. An observation that leaves the node unread keeps the listener's address the earlier model had, so the route outlasts it when no other node reports the same port. The update's waits on a real cluster are where that matters.
- **The other nodes' ports are tried next.** A run's first observation has no earlier model, so it would have no fallback route to a node whose Incus is already down, the very node a removal must not take for lost. Once every node is read, each real node that no route answered and whose port was unknown is tried at its host on each port the nodes read report for their listeners, by that route alone, in port order. The first that answers reads the node, by the route `fallback`. A listener on a random port has no `listen_address` and reports no port, so on a cluster where no node reports one, a node whose Incus died and whose address no earlier model has can't be tried this way, and `virga cluster remove` notes it, section 6.3.
- **A real cluster's fallback listener is read and never changed.** `virga status` reports two things per member: whether the listener has a fixed port, and whether it trusts the certificate Virga is using. Without both, that member can't be diagnosed through the API once its Incus fails.

#### The nodes' storage

Bootstrap and join give each node its storage through this module's gates and steps, section 6.3. On a node, a pool of the cluster module's settings is an IncusOS pool on the drives the pool names, with a volume `incus` in it for Incus. A drive is found by its id under `/dev/disk/by-id/`: on real hardware the id the topology gives it, on a virtual node its device's, section 5.2.

The gates are the drive rule of section 6.3, one per drive of each pool, and its note for a drive that looks free on a node where the module kept a pool on it. The steps, pool by pool:

| Step | `Do` | `Done` |
|---|---|---|
| `wipe <node>:<drive>`, only for a drive `--wipe` names that the model shows free | reads `GET /1.0/system/storage`. A drive that is in the pool being created already is left as it is, with a line saying so. For any other it sends `POST /1.0/system/storage/:wipe-drive`, and the node's answer is the step's. | none |
| `create pool <pool> on <node>` | reads `GET /1.0/system/storage` and sends its `config` back by `PUT` with `pools` set to this pool alone: its name, its type and its drives' ids. Then it prints the reminder to save the pool's key, section 6.3, and keeps the pool's drives. | the node has the pool |
| `create volume <pool>/incus on <node>` | `POST /1.0/system/storage/:create-volume`, the volume `incus` for the application `incus` | the pool has the volume |

- **The wipe reads the node first.** A resume plans from the recorded model, where the drive was still free, and may add `--wipe` for a drive that an earlier run already put in its pool. IncusOS refuses to wipe a drive in a pool, so without the read that operation could only be abandoned.
- **What the module keeps** is the pools Virga created, by node, drive and pool. A pool step writes its node's drives into what the run's newest observation shows kept, in place of what was kept for them before, so the pools a bootstrap creates on every node add up.
- **A pool the node refuses to create** fails its step at once with the node's answer, and says a drive may hold a pool from before a reinstall, with the drive rule's two ways out: import it with its key, or resume with `--wipe` for each of the pool's drives. No error text of IncusOS is parsed to tell an old pool from another cause.
- **An error status the node answered is marked final,** section 5.6, so the module's steps fail at once on it. A request that got no answer is left to `Done`.

#### `virga incusos media <node>`

Builds the install image for a real node. It is a command and not an operation: it reaches no cluster and has no plan. Phase 7 writes it in full.

| | |
|---|---|
| Input | the node's entry in the topology with its `hardware` seeds, and a release: the newest on `stable` unless one is named |
| Output | one raw image file for a USB stick, the release's raw image with the node's seed tarball written at the start of its second partition |
| Certificate | The Incus client's own certificate goes into the Incus seed's preseed as a trusted client. Bootstrap reaches the node with it, and the node's fallback listener trusts it from the first boot. |

A real node's `update` and `provider` seeds are IncusOS's defaults unless `hardware` sets them. The pin of section 5.3 is for virtual clusters only.

#### What IncusOS does on an update

Checked against `incus-osd` at `f64ffc4` and its documentation.

- `POST /1.0/system/update/:check` returns at once and the check runs behind it. It updates Secure Boot keys, then every application, then the OS.
- An application update is applied at once. Incus restarts. `incus-linstor` has no reload of its own, so its new satellite is on disk and starts at the next boot.
- The OS update is downloaded and staged. It takes effect at the next boot, and `os_version_next` names it.
- A pinned application, `pin_current_versions`, is skipped by the check.
- `POST /1.0/applications/<name>/:check-update` checks one application.
- A check's last status is `OS update check completed` when it staged nothing and `<os> has been updated to version <version>` when it staged a release, `internal/update/update.go`. A check that failed has a status that starts with `Failed to`. `CheckApplications` goes on to the OS past the failures of an application, `Failed to check for update for application '<name>'`, `Failed to reload application`, `Failed to load application` and `Failed to start application`, so those are part of a check that goes on.
- With `auto_reboot` set, incus-osd reboots the node as soon as a check has staged an OS update, with no evacuation.
- While members run different Incus versions, Incus reports the ones behind as `Blocked` with "Needs updating to newer version".
- On the update from 202612151427, Incus 7.7, to 202612192303, Incus 7.8, the members behind were `Blocked` for 1 to 28 seconds once the first member's Incus ran 7.8. Then every member began a check within the same 0.3 seconds, the first one again too, and the members behind staged the target on their own, before the update reached them. What started those checks wasn't verified.

#### `virga incusos update`

Brings every member to the release its provider offers, in two phases, the way Operations Center rolls a cluster.

The target comes from the model, in this order:

1. **The release every member read has staged,** when at least one of them doesn't run it yet. A second `virga incusos update` rolls what the first staged this way.
2. **Else what the members' provider offers on their channel,** the part's offer for their `server_url` and channel. A channel no release carries refuses the update.
3. **Else the target is unknown:** on a real cluster, whose observation reads no index, with a provider other than `images`, and with an index that couldn't be read. The update is then refused, with the hint that `--stage-only` stages what the provider offers and a second run rolls it. `--stage-only` checks every member and waits for each check to finish.

An `images` provider with no `server_url` follows upstream's server, `https://images.linuxcontainers.org/os`, incus-osd's default, and the texts name that server. A virtual cluster is pinned, section 5.3, so its update is refused until a test offers it a release, and the refusal names `c.Offer`.

| Gate | Refuses when |
|---|---|
| `every member is online, answers on its IncusOS API and is ready` | a member is down, still starting or not ready. It passes an `Evacuated` member, which the gate below judges, and a `Blocked` one once a stage began: an earlier run began a member's check, `Plan.Began`, or a member has staged a release it doesn't run. An update abandoned mid-stage can then be started again. It doesn't ask a member whose `reboot <member>` an earlier run began to be read or ready, since a resume may find it down. |
| `the members agree on provider and channel` | two members differ in provider, server or channel, and would update to different releases |
| `no member is evacuated` | a member is `Evacuated`, as a reboot that didn't finish leaves it, and names `virga incusos reboot <member>`, which finishes that reboot. It passes a member whose evacuation an earlier run of this update began. |
| `the provider offers a release` | the target is unknown, unless `--stage-only`, or no release carries the members' channel |
| `the order among members holds` | the hooks' constraints contradict each other, section 5.6 |
| `no node runs incus-linstor` | a node has the application `incus-linstor`. Until the linstor module has its parts in the update and the reboot, phase 10, nothing waits for `Synced` between two members' reboots, and the refusal names the linstor module as what is missing. |
| `no member reboots by itself after an update` | a member has `auto_reboot` set, with or without `--stage-only`. IncusOS would reboot it as soon as its check staged the update, unevacuated, and Virga never changes a node's update settings. The refusal names the members. |

**Stage**, one member at a time by name, for each member that hasn't staged the target, every member when the target is unknown:

1. The hooks' entries before the member's check.
2. `check <member>`: `POST /1.0/system/update/:check` on its IncusOS API, which updates its applications at once and stages the OS. It is done once the member has staged the target, or its last check began after the plan's model was read and didn't fail, so a resume after a failed check checks again.
3. A wait `<member> staged <target>`, 30 minutes for the check and its downloads. It fails at once on a check since the plan's model that failed, and on one that finished without staging the target, naming what the member staged. With the target unknown the wait is `<member> finished its check`, and fails at once on a check that failed.

After the last member, a note that Incus restarts on each member as its check updates it, and a wait `every member is online`, 15 minutes, which passes an `Evacuated` member whose evacuation an earlier run began. The members behind are `Blocked` for as long as the cluster runs two Incus versions, so the waits after each member's check read that node's IncusOS API, by the second route above while its Incus waits for the others, and not the cluster's member list. Members behind may stage on their own, as they did from 7.7 to 7.8, and their `check` steps are then done already.

`--stage-only` stops here. Its postconditions: every member staged the target, or with the target unknown the members staged one release, and every member is `Online`.

**Roll**, once a member doesn't run the target: the hooks' entries once before the first reboot, then the reboot below for each member that doesn't run the target, in the order among members. The gates the hooks add for each member's reboot are checked up front with the others.

Postconditions: every member runs the target, every member is `Online`, and what ran on each member before its reboot runs again.

Hooks: `incusos.Updater`, before a member's check and once before the first reboot. `incusos.Orderer`, the order among members. `incusos.Rebooter`, the reboot's, before a member's reboot and after it.

#### `virga incusos reboot <member>`

Reboots one member and brings back what ran on it. The update's roll is this plan's entries once per member.

| Gate | Refuses when |
|---|---|
| `<member> is a member and answers` | it isn't a member, or its IncusOS API wasn't read: there is nothing to reboot through the API. It passes once an earlier run began the member's reboot, since a resume may find it down. |
| `every member but <member> is online` | the cluster would lose a second member |
| `no node runs incus-linstor` | as the update's |

1. The hooks' entries before the reboot.
2. A wait `every member but <member> is online`, 15 minutes. It holds once the member has booted again, since nothing left of its reboot takes it down.
3. `evacuate <member>` through Incus, `POST /1.0/cluster/members/<member>/state` with action `evacuate`. Each instance's `cluster.evacuate` decides whether it moves or stops, and with `auto` its devices do, section 6.3. Done once the member is `Evacuated` or has booted again.
4. `reboot <member>` through its own IncusOS API, `POST /1.0/system/:reboot`. Done once the member has booted again: the earliest the live read says it may have booted is after the latest the plan's model says it may have. A virtual member boots again about 10 seconds after the request, so the comparison allows for the reads' own uncertainty and adds no margin.
5. A wait `<member> is ready and back in the cluster`, 15 minutes: the node answers, it is ready, and the member is `Online` or `Evacuated`. That is all it proves. Incus 7.8 lists a member that has just rebooted as `Evacuated` before its heartbeat reaches the cluster, `ToAPI` in `internal/server/db/node.go` at 7.8.0, and refuses a change of its state with 503, `Cluster member "<member>" is offline`, until it does, for about 15 seconds on a virtual cluster. Evacuate and restore therefore ask again every 5 seconds while Incus answers 503, within 15 minutes, and a hook's step after the reboot that goes through the cluster can meet the same answer.
6. The hooks' entries after the reboot.
7. `restore <member>` through Incus, action `restore`, which brings back what the evacuation moved or stopped. Done once the member is `Online` and has booted again.

Evacuate, reboot and restore have 15 minutes each. A member's entries are tied to this reboot by its boot: once it has booted again since the plan's model, the wait before the evacuation holds and the evacuation is done, and only then does the restore count. A resume therefore goes on from where the member is. A member left `Evacuated` by a reboot that was abandoned is finished by `virga incusos reboot <member>`, its evacuation shown done already.

Restore comes after the hooks on purpose. A start fails while its storage isn't ready, and LINSTOR's hook waits for the satellite and for sync first.

Postconditions: the member is `Online`, and every instance that ran on it before runs again, on it or elsewhere.

The cluster module takes part in the reboot, section 6.3: `incusos` can't read the instance list, since `cluster` imports it.

The update's roll prefers the members that don't vote first, then the voters, the database leader last, each group by name, and the modules that implement `incusos.Orderer` constrain it, section 5.6.

### 6.3 cluster

The cluster module owns the cluster as Incus sees it: forming it, joining and removing members, the client's remote, and powering it off and on.

#### Its part of the model

| What | From |
|---|---|
| every instance: project, name, type, the member it's on, its status, when Incus last started it, `cluster.evacuate`, `boot.stop.priority`, `boot.autostart.priority`, `boot.host_shutdown_timeout` | `GET /1.0/instances` across projects, `last_used_at` for the start |
| each instance's pools: those of its disk devices, and those its own volumes are on | its expanded devices, and the pools' volume lists below |
| each instance's devices that keep it on its member when it evacuates by `auto`, `fixed_by`, section "Its part in the reboot" below | its expanded devices, the pools' drivers and the custom volumes of the pools that aren't remote |
| every storage pool's status on every member | `GET /1.0/storage-pools/<pool>?target=<member>` |
| each pool's driver, and whether Incus calls that driver remote | `GET /1.0/storage-pools?recursion=1`, and `GET /1.0`'s `storage_supported_drivers` |
| the custom volumes of each pool that isn't remote, each with the member it's on | `GET /1.0/storage-pools/<pool>/volumes?recursion=1&all-projects=true`, for every pool |
| whether anything answers at each node's address | a connection to its port 8443 |
| whether each node is clustered | its own `GET /1.0` |
| the trust store: each certificate's name, type and fingerprint, never the certificate itself | `GET /1.0/certificates` |

The instances, the pools, their volumes and the trust store are read once the cluster is formed. Incus lists an instance on a member it can't reach with its name, project, type, location and status `Error` alone, without its config or its devices. It answers a pool's volume list from its database without reaching the members, so a dead member's volumes are listed too, and an instance whose devices are missing still gets its pools from its own volumes. A volume list that fails leaves the volumes unread and the rest of the part read, and the pools are read before the volumes, so slow volume lists can't spend the time a pool's read needs. A pool the model has no driver for counts as local. The module reads the incusos module's part too, for each node's readiness, release and drives. The part also holds what the module kept, the list of apps the last power-off stopped, below.

#### Its section of the topology

The cluster module's section of a topology lists the pools every member has, section 8.1. A pool is an Incus pool of the driver `zfs` on an IncusOS pool of the drives it names, which every node of the topology has. One drive makes a `zfs-raid0` pool, and more need a `layout`, one of the IncusOS pool types `zfs-raid1`, `zfs-raid10`, `zfs-raidz1`, `zfs-raidz2` and `zfs-raidz3`. On each member the Incus pool's source is the volume `<pool>/incus` its storage step made, section 6.2. A topology without the section has no pools.

The gate `topology` of bootstrap and join refuses a section Virga can't create on every node, and says why: a pool listed twice or without a name, a driver other than `zfs`, a pool with no drives, a drive a node lacks, more than one drive and no layout, an unknown layout, and a drive in two pools, named with both.

#### `virga cluster bootstrap`

Turns installed nodes into the cluster the topology describes. It builds the `clustered` layer.

Storage comes before the joins. Incus asks a joining member for its own value of every member-specific key of the pools that exist, so a pool has to be there for a join to answer for it. That leaves one path by which a member gets its storage, the join, used at bootstrap and for every node after.

| Gate | Refuses when |
|---|---|
| `topology` | the cluster has no topology, its section above is refused, `--founder` names a node it lacks, or a `--wipe` value isn't `<node>:<drive>` of one of its nodes and a drive a pool is on |
| `<founder> founds the cluster` | a cluster is formed already and the founder isn't a member, so it would form a second one. The refusal names the members, one of which `--founder` can name. |
| `node <node> can cluster`, for every node | it isn't ready, its Incus doesn't answer, or one of the two refusals of join's gate below |
| `one release` | two nodes run different releases, so the members would start on different Incus versions |
| the drive rule below, for every drive of every pool | a drive boots a node or belongs to another pool |

1. The founder's storage, as in the join below.
2. Set the founder's `cluster.https_address` and enable clustering under its topology name.
3. Create each Incus pool on the founder: defined there with its source, unless the cluster has it pending already, then created.
4. The hooks' entries once the cluster is formed.
5. The join below, for every other node in topology order, reached at the founder's address.
6. On a real cluster, add the cluster's remote to the Incus client.

On a real cluster `--cluster <name>` names the remote that step 6 adds, since none exists yet. It is the one operation whose `--cluster` isn't an existing remote. The nodes are reached at the topology's addresses with the Incus client's own certificate, which `virga incusos media` put into every node's seed. A real cluster gets its topology from an adapter, so step 6 and this `--cluster <name>` come with phase 7, and until then the gate `topology` refuses a real cluster.

The founder is the topology's first node unless `--founder <node>` names another. A configuration that only works with one particular founder is a bug this argument exists to find. Once a cluster is formed, the founder has to be one of its members, so a resume or a second run that names a founder outside it is refused rather than forming a second cluster.

Postconditions: every node of the topology is a member and `Online`, and every pool is `Created` on every member.

#### `virga cluster join <node>`

Joins one installed node, a new one or one rebuilt after a loss.

| Gate | Refuses when |
|---|---|
| `topology` | as bootstrap's, and a `--wipe` value names another node's drive, since a join changes its own node alone |
| `the cluster is formed` | there is no cluster to join |
| `node <node> can join` | it isn't ready, its Incus doesn't answer, or one of the two refusals below |
| `release of <node>` | its release wasn't read, or a member runs another, so it would join on another Incus version and the cluster would block |
| the drive rule below, for each of its drives | a drive boots the node or belongs to another pool |

Whether the node can join is decided by what its own Incus says and whether the cluster has a member of its name:

| The node's Incus | A member of its name | The gate |
|---|---|---|
| isn't clustered | none | passes, the node is to join |
| is clustered | there | passes, the join is done, which a resume or a second run finds |
| isn't clustered | there | refuses: the old member wasn't removed first, and the refusal names `virga cluster remove <node>` |
| is clustered | none | refuses: the node already belongs to another cluster |

1. The clear step, `clear <node>'s certificate`: delete every server certificate under the node's name that an earlier, failed join left in the cluster's trust store. It is always planned, since a resume plans from a model observed before the join failed, and it is done once no such certificate is left or the node is a member.
2. The hooks' entries before the join.
3. The node's storage, section 6.2: for each pool of the topology, an IncusOS pool on the pool's drives and a volume in it for Incus.
4. Join, in one step: read the cluster's certificate from a member that is online and reach the node, then ask the cluster for a join token under the node's topology name and join with it, with the node's own source for each pool. No token is asked for when either end can't be reached. The token is a secret, so it lives in this step alone and is never printed, logged or recorded, which it would have to be if a resume could start between the two.
5. A wait, `<node> is online with its pools`, until the member is `Online` and every pool is `Created` on it, within 5 minutes.
6. The hooks' entries after the join.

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

1. **Import the old pool with its key,** `POST /1.0/system/storage/:import-pool`. This is for data that exists nowhere else.
2. **Go on with `--wipe <node>:<drive>`,** by resuming the failed operation with that flag, section 5.6. This is the usual answer for a drive whose data comes back from replicas.

A wipe is never implied. With `--wipe` the plan lists the wipe as a step of its own, before the pool is created, and on a real cluster the confirmation comes after that list.

Virga doesn't store pool keys. A live node reports them under `pool_recovery_keys` in `GET /1.0/system/security`, and after a step creates a pool the run prints a line reminding the operator to save that pool's key, with the request that shows it.

#### `virga cluster remove <member>`

Removes a member that is lost for good. A member that still answers isn't lost, and removing a working member is a different procedure, see Further work.

| Gate | Refuses when |
|---|---|
| `<member> is lost` | the plan's model has no such member, `<member> isn't a member of the cluster`. A live model that lacks it passes, as a resume finds it removed. Otherwise it refuses a member whose status is neither `Offline` nor one of the maintenance statuses `Evacuated`, `Evacuating` and `Restoring`, which Incus reports before it looks at the heartbeat, so a member that dies in one keeps it. It refuses one whose address nothing probed or where Incus answers, and one whose IncusOS wasn't observed or answers by any route the incusos client has, its fallback listener included, section 6.2. A node whose Incus died while IncusOS runs answers only on its fallback listener, and restarting its Incus may save it. |
| `the database keeps a majority without <member>` | the voters are the members whose roles have `database` or `database-leader`. Without the member, no more than half of the voters left are `Online`. |

The plan's notes come before the confirmation, and in a dry run:

- **On a real cluster, a fallback listener that couldn't be tried.** When no route answered for the member, the earlier model gave no address for its listener and no node read reports its listener's port, a note says that IncusOS on the member couldn't be tried on its fallback listener, and to check the member is down before confirming.
- **What the forced removal deletes.** Incus deletes the member's instances and custom volumes from the cluster, and every volume on the member's local pools goes with them, custom volumes no instance uses included, since `storage_volumes.node_id` references `nodes` `ON DELETE CASCADE` in Incus's cluster schema. Volumes on a remote pool, LINSTOR's for one, survive, as rehearsed on 2026-12-14, and local ones don't. A note names each instance on the member, `<project>/<name> loses its data on pool <pool>`, `keeps its volumes on pool <pool>` or `has no volume`, and each custom volume on it, `custom volume <project>/<name> loses its data on pool <pool>`, or says the removal deletes none. When a pool's volume list failed, another says that some instances' pools and some custom volumes may be missing.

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
| a cluster to power off | nodes answer and none is in a cluster. `virga env stop` stops nodes that aren't clustered. |
| every member is `Online` | the cluster is already degraded, a member that is down included |
| the cluster's instances were read | the instance list couldn't be read, so the apps can't be told |

A resume meets a cluster that is going down, so the gates pass on what the operation already did, section 5.6. A member whose power-off an earlier run began passes `every member is online`. Once any member's has begun, `a cluster to power off` passes too, since the last members lose the quorum as the others go and no server is read while they still answer. It also passes when nothing answers at any node.

A note names each member that boots another release at its next power-on. Another names the apps it stops and the infrastructure it leaves running, or says that no module names any.

1. Keep the list of the apps that run, section 5.5, in a step of its own before the first stop, so a kill between the stops loses nothing. An entry holds the app's `last_used_at` and its `boot.autostart.priority`. A list kept before, which no power-on cleared, adds its entries that still count, so a power-off that is run again keeps the apps its first run stopped. An entry counts while its instance is an app, is stopped and has the entry's `last_used_at`, which Incus sets only when it starts an instance, and one kept from before takes the app's current `boot.autostart.priority`. The others, started since or gone, are dropped. The step is planned only when the cluster is formed, so a resume that reads no server leaves the list as it was.
2. Stop the apps, one `boot.stop.priority` at a time from the highest, all of a priority at once. Each instance gets a clean stop within its own `boot.host_shutdown_timeout`, 30 seconds without one, then a forced one. A step's deadline is its longest timeout and a minute. An app on a member whose power-off began is passed over, since it went down with its member, and so is one deleted since the plan, with a line that says so.
3. The hooks' entries after the apps have stopped.
4. Power off each member through its own IncusOS API, `POST /1.0/system/:poweroff`, one after the other by name with the database leader last. Each is a step whose `Done` is that nothing answers at the member's address, within 15 minutes, so a resume skips the members that are off.
5. A wait until nothing answers at any member's address, 15 minutes.

Infrastructure instances aren't stopped. They go down with their member and come back with it.

Postcondition: no member answers.

The members go one at a time, so the last one always shuts down without the database's quorum, and is asked without one. Its Incus still serves `/os` then, section 6.2. The 15 minutes come from the real cluster, where one member's API closed 2.5 minutes after it was asked and another's after 5.5, and the slow ones went last. A virtual member goes off within about a minute, section 14.

#### `virga cluster poweron`

Starts the apps once every member is back on. On a real cluster the operator powers the machines on first. On a virtual one `virga env start` does.

| Gate | Refuses when |
|---|---|
| the cluster is formed and its instances were read | no cluster answers, or its instance list couldn't be read. The plan is decided from that list, and one that wasn't read would start nothing and call it done. |

Its list is the one the last `poweroff` of this cluster kept, or with `--all-stopped` every stopped app with its `last_used_at`. It starts the entries that still count, as poweroff's first step counts them, and those whose instance is on a member that isn't `Online` yet, which Incus lists in `Error` without its config or `last_used_at`. `--all-stopped` lists those too, with no `last_used_at`, and an entry without one counts while its app is stopped. Their priority is Incus's empty one, so they start with priority 0. An instance whose location names no member is judged by its status and `last_used_at` as any other. Without a kept list it starts nothing, and a note says so and names `--all-stopped`. Another note names the stopped apps it leaves alone, marking those of the list that were started since the power-off.

1. A wait until every member is `Online` and each pool was read on every member, so the cluster answers for each, 15 minutes, named `every member is online and answers for its pools`. Its report leaves out what Incus says, a member's message with its heartbeat's age and why a pool read failed, so it stays the same while nothing changes, and a timeout's diagnosis gives why each pool read failed. Its remedy, after 2 minutes without a change, restarts Incus through the IncusOS API, `POST /1.0/applications/incus/:restart`, on each member that isn't `Online` and whose last 50 lines of the `incus` journal show `Failed to get leader cluster member address`: stopping every member at once makes some database role handovers fail, and such a member stays stuck until its Incus restarts. When it restarted one, a report that still doesn't change for 2 minutes more fails the wait. When no member needs it the wait runs on to its 15 minutes, and the remedy looks again after the next 2 minutes without a change, section 5.6. On a real cluster the operator switches the machines on by hand, so a member can stay down for minutes, still booting or not yet switched on, and no remedy helps a member that isn't up. On the real cluster's power-on of 2026-10-24, Incus's startup also hung on two members for about 10 minutes until systemd restarted it. That rule comes with phase 7, section 14. Until then the wait fails once a report has stayed the same for 4 minutes, and a resume waits again.
2. A wait until every infrastructure instance is running, 10 minutes. An instance a module names that isn't in the cluster fails it.
3. The hooks' entries once the infrastructure is running. linstor's hook needs its controller and ovn's its centrals, which are infrastructure, so infrastructure can't depend on anything a hook waits for.
4. Start the apps, one `boot.autostart.priority` at a time from the highest, all of a priority at once, an entry of a member that wasn't `Online` by the priority it kept. A step picks its apps once, when it begins, from what each instance says then, and names each other one that doesn't run: gone, started since the power-off, or in another state. It doesn't pick again on a retry, since Incus sets `last_used_at` partway through a start. A start that fails is tried again every 10 seconds within 10 minutes, because storage and networks come up at their own pace, and each try waits only for what is left of them. A start that still fails names what Incus last answered, since the last try can run out of time before Incus answers it. After a failed start the instance is read, and one that runs counts as started, so no Incus error text is parsed. The step reaches the cluster at any member, the `Online` ones first. It has no `Done`, so the record decides whether it ran, and one that runs again on resume picks again.
5. Remove the kept list, when there is one, so a second poweron starts nothing. A poweron run to make sure after a power cut would otherwise start apps from an old list, those stopped on purpose since among them.

Postcondition: no entry it set out to start still counts. It can't tell an app that stopped right after its start from one that was left alone, since both are stopped with another `last_used_at`.

The hooks are `PowerOffer.AppsStopped`, once the apps have stopped and before any member goes off, and `PowerOner.InfrastructureRunning`, once the infrastructure runs and before any app starts. A module that implements `Infrastructure` takes part in both: poweroff leaves its instances running and poweron waits for them. ovn has no power hook, yet poweroff leaves its centrals running, so both operations' help names it.

`virga env stop` and `virga env start` run these two operations on a virtual cluster, section 5.8. The engine imports no module, so it defines an interface, `op.Power`, that gives it the two intents, and the cluster module implements it. Nodes that aren't clustered are stopped and started through the host. A layer's snapshot is taken with the members stopped, so every layer build from `clustered` up exercises both.

#### Its part in the reboot

The cluster module implements `incusos.Rebooter`, so it takes part in `virga incusos reboot` and in each member's reboot in the update's roll, section 6.2.

- **A gate, `the instances on <member> were read`,** since what the evacuation does is decided from them.
- **Notes on what the evacuation does to each instance on the member,** whatever its status, by `<project>/<name>`. Those it stops as their `cluster.evacuate` says, `stop`, `stateful-stop` or `force-stop`, and those it stops because a device keeps them on the member, named with the devices. The restore starts both. Those it may fail on, whose `cluster.evacuate` asks for a move that a device can't make. Those it moves to another member with a copy of their data on a local pool, named with the pools, which the restore copies back. Those it moves with nothing to copy, their volumes on remote pools. A member with no instance gets a note that the evacuation moves and stops nothing, and an instance list that wasn't read one that says what it does is unknown.
- **A postcondition after the reboot, `what ran on <member> runs again`:** each instance that was `Running` on the member in the plan's model is `Running`, on any member.

Incus's `auto`, the default `cluster.evacuate`, moves an instance unless one of its devices can't move, and stops it then. Whether a device can move is its `CanMigrate`, `internal/server/device/` at 7.8.0, and an instance's `fixed_by` lists the devices that can't by the same rule:

- **A disk moves** when it is the root, on a remote pool, or one Incus makes up, `cloud-init:config`, `agent:config`, `tmpfs:` or `tmpfs-overlay:`. A custom volume on a local pool moves when the device sets `dependent` or the volume `migration.follow_instance`, unless it is a filesystem volume of a stateful virtual machine. Any other disk, a host path for one, stays.
- **A NIC moves** when it names a network. `none` and `tpm` devices move.
- **Every other device stays:** block devices, USB, GPUs and the rest.

The root counts as movable on any pool, so an instance whose root is on a local pool is copied to another member and copied back by the restore. On a real cluster the devices that stop an instance are the per-member ones. A probe's container stops, since its volume on the local pool `data` keeps it on its member, section 10.1.

### 6.4 linstor

Contract depth. The procedures here are the ones a working four-node cluster is updated with. Their internals are written when the roadmap reaches LINSTOR.

#### What it observes

- The controller: its address from `storage.linstor.controller_connection`, its version, and the instance and member it runs on.
- Every satellite and its connection status.
- Every resource: its replicas, each volume's disk state, its peer connections and replication states, whether it's in use.
- Every volume definition with an exact size, and the size of its DRBD device on each member.
- Per member: the satellite version staged for the next boot, whether `incus-linstor` is pinned, and whether the member has LINSTOR storage or is diskless.

#### Checks

| Check | Holds when |
|---|---|
| `Synced` | Every satellite is `ONLINE` or `VERSION_MISMATCH`. On the online ones no replica is being deleted, every disk is `UpToDate` or `Diskless`, every peer is connected and every replication state is `Established`. A `StandAlone` connection means waiting won't help. |
| `SatelliteOnline(member)` | the member's satellite is `ONLINE` |
| `NoDrift` | no DRBD device grew past the exact size of its volume |
| `Idle` | no resource is in use |
| `Agrees` | Incus and LINSTOR know the same volumes and snapshots |
| `StagedMatchesController(member)` | the satellite the member starts at its next boot is the controller's version |

`VERSION_MISMATCH` counts as in sync because it only means the member still has to reboot into the satellite the controller already matches.

#### Its part in the OS update

LINSTOR refuses a satellite whose version differs from its controller's, even by a minor release. Upstream's answer is to pin `incus-linstor`, and the update is built around the pin.

| Hook | What linstor adds |
|---|---|
| gates | `incus-linstor` is pinned on every member. `Synced`. |
| before a member's check | Unpin `incus-linstor`, check that one application, pin it again. The pin goes back on whether the check worked or not. |
| once before the first reboot | A gate that every member staged the same satellite version. Then the controller's upgrade to that version when it differs. |
| the order among members | Members with LINSTOR storage first, the controller's member last among them, then the diskless ones, which need their peers on the controller's version to attach again. |
| before a member's reboot | A wait for `Synced`. Clear the exact size of every volume that drifted, so it keeps the size it grew to. A wait for `StagedMatchesController`. |
| after a member's reboot | A wait for `SatelliteOnline`. A wait for `Synced`, whose remedy re-attaches the replicas that are behind, unused and have two up-to-date peers, after five minutes without change. |

The controller's upgrade is an operation of its own, `virga linstor upgrade-controller <version>`. linstor decides the version, waits for `Synced` before and checks the controller's version after. Installing the package where the controller runs is your module's part, through a hook, because where the controller lives is yours to decide.

#### Its part in powering off and on

| Hook | What linstor adds |
|---|---|
| poweroff gates | `Synced`, and `StagedMatchesController` for every member, since each boots what it staged. |
| poweroff, after the apps have stopped | Clear drift, a wait for `Synced`, a wait for `Idle`. |
| poweron, once the infrastructure is running | A wait for `SatelliteOnline` for every member, then for `Synced`. |
| infrastructure | its controller's instance |

#### Its part in bootstrap, join and remove

| Hook | What linstor adds |
|---|---|
| seeds | the `incus-linstor` application |
| bootstrap, once the cluster is formed | The controller, through a hook your module answers, since where it runs is yours to decide. Then the LINSTOR pool in Incus. |
| join gates | the node's satellite version is the controller's |
| before a join | Enable the node's LINSTOR service through its IncusOS API and wait for `SatelliteOnline`. The satellite has to be online before the join creates the pool on the node. |
| remove gates | the member's satellite isn't `ONLINE`. LINSTOR only loses a node it can't reach. |
| remove | mark the node lost in LINSTOR |
| remove postconditions | LINSTOR no longer lists the node |

### 6.5 ovn

Contract depth. Written in full when the roadmap reaches OVN.

#### What it observes

- The centrals: the instances that own the addresses in `network.ovn.northbound_connection`, and the member each runs on.
- Both rafts on every central, from `ovs-appctl -t /var/run/ovn/ovnnb_db.ctl cluster/status OVN_Northbound` and the same for the southbound database, run in the central through the Incus exec API.
- Every chassis the southbound database lists.
- Per member: the IncusOS OVN service's configuration, `GET /1.0/services/ovn`.

Incus's own OVN client lives under `internal/` and can't be imported, which is why exec comes first and generated libovsdb bindings later.

#### Checks

| Check | Holds when |
|---|---|
| `RaftComplete` | on every central, both databases show a leader and as many servers as there are centrals |
| `ChassisComplete` | every member that should have a chassis has one, and no chassis belongs to a member that is gone |

#### Its parts

| Operation | What ovn adds |
|---|---|
| seeds | the IncusOS OVN service: enabled, the southbound database, the tunnel address and protocol |
| join | before the join, enable the node's OVN service. A new central joins the existing databases and never makes its own. |
| remove | A gate that the other centrals keep a majority. Then kick the lost member's central from both rafts and delete its chassis. |
| reboot and update | before a member's reboot, a wait for `RaftComplete`, so two centrals are never down together |
| poweron | once the infrastructure is running, a wait for `RaftComplete` |
| infrastructure | its centrals' instances |

The test LAN's MTU of 9000 is for ovn: the southbound raft never settles over Geneve at 1500.

## 7. Integration

### 7.1 The adapter

Contract depth for the launcher, which the roadmap builds in phase 7. Until then the binary is `cmd/virga`.

#### The `virga/` directory

The adapter is a Go module in a `virga/` directory next to your infrastructure code, and the only code that knows your repository exists.

| In it | What it holds |
|---|---|
| `main.go` | the `virga.Setup` value: the module list, the topology and the layers |
| your modules | whatever your setup needs: `backup/`, or `state/`, which cleans the tofu state after a member is removed |
| `topology.yaml` | the topology, when it isn't built in Go |
| `*_test.go` | the scenarios and their bindings |
| `go.mod`, `go.sum` | the version of Virga and of every module, pinned |

It has its own `go.mod` so the repository root doesn't become a Go project, and tofu reads only the `.tf` files of the root, so it never sees the directory.

#### The launcher

The installed `virga` command is a launcher.

- It finds `virga/` in the current directory or a parent, as git finds `.git`.
- It builds the directory when anything the build is made from has changed since the last build: the directory's own packages, `go.sum`, the Go version, and the packages of any local module `go.mod` replaces a dependency with, such as a Virga checkout under development. It keeps the build in the cache, section 8.2, and runs it. Phase 7 decides whether the check reuses the layer keys' hashing, section 5.7, or Go's own build cache.
- The Virga library inside is the version `virga/go.mod` asks for, not the launcher's. A checkout from a year ago runs the Virga it was written for.
- Without a `virga/` directory it runs its own build, with Virga's modules only. Someone who never writes a module never needs a Go toolchain.

A module runs with the cluster's admin certificate, the same trust as a tofu provider, and `go.sum` pins exactly what runs.

#### External commands

An external command is glue for a script a user already has. It carries out one operation and Virga checks the outcome.

| It gets | How |
|---|---|
| the target | `INCUS_CONF` names a client configuration made for this run, whose only remote, and default, is the target cluster under the target's name. A script's plain `incus` commands then reach the cluster under test and nothing else. `INCUS_GLOBAL_CONF` names an empty directory inside it, so no system-wide remote is merged in, and `INCUS_REMOTE` is dropped. |
| the operation's arguments | as JSON on stdin, then a newline |
| what it's part of | `VIRGA_OPERATION`, `<module>.<operation>`, and `VIRGA_TARGET`, which is `virtual` or `real` |

| It answers | Meaning |
|---|---|
| exit code 0 | done |
| exit code 2 | refused, nothing changed. The refusal is `the command <path> refused: <stderr's last line>`. |
| any other exit code | failed, with stderr's last 20 lines |
| a JSON object with a string `message` on a line of stdout | optional progress, printed as `command <path>: <message>` |

Every other line of its stdout and every line of its stderr goes to the run's log. It has no model, no plan and no dry run. That is enough because the postconditions are checked afterwards, whoever did the work.

- **The client configuration** is a directory `$TMPDIR/virga-incus-*`, mode 0700. `config.yml` has the one remote: an environment's members online, the one that answered first ahead of the others, or before it is formed its first node by name that answers, and a real cluster's remote's own addresses. `client.crt` is the target's certificate. `client.key` is a symlink to the file the key was read from, so a killed run leaves no copy of a real cluster's key behind, and a 0600 copy only for a key that is in no file, an environment's or one a remote holds itself. `servercerts/<remote>.crt` pins the cluster's certificate, an environment's as its node presents it and a real remote's as the client stored it. A real remote with none stored gets none, so the `incus` command verifies against the system's roots, as it does for that remote. A remote named as one the client keeps for itself, `local` for one, is refused.
- **The directory is removed** when the command ends, however it ends. A run that is killed leaves it behind.
- **The command runs in the process's working directory,** and a path without a separator runs from there, as `./<path>`, never from `PATH`, since a layer's key hashes the file at that path, section 5.7.
- **It runs in its own process group.** A run that ends on SIGINT, SIGTERM or SIGHUP sends SIGTERM to the group, so the command and every process it started end, and kills the command 10 seconds later if it hasn't.

#### The API is v0

Once someone else writes a module, the model's types and the operation interface can't change freely. Virga's modules stay in Virga's repository and the API stays at v0 until three topologies run on it. The compiler checks every module against the API at build time, which is the main reason modules are compiled in.

### 7.2 Real clusters

Nothing touches a real cluster unless `--cluster <remote>` names it. The remote is one the Incus client already has, except at bootstrap, section 6.3. Virga never uses the client's default remote: a default that points at production would turn a slip into a change on production.

| Rule | Why |
|---|---|
| Only the `--cluster` flag selects a real cluster. No environment variable does. | A variable left set in a shell is a default remote by another name. |
| An operation that changes a real cluster needs `--yes`, or the word `yes` typed at a terminal. | Section 9 has the rule for a stdin that isn't a terminal. |
| Commands that only read need neither. | `virga status --cluster home` is safe by construction. |
| The plan's header names the cluster before the confirmation: remote, address, certificate fingerprint and member count, or before bootstrap has formed it, the node count. The plan is listed with `--yes` too. | The operator confirms a cluster, not a flag. |
| Virga uses the remote's own client certificate and never adds one to a real cluster's trust store. | It gets the access the operator already has and no more. |
| A remote the client doesn't have, one that isn't the Incus API over `https://`, and one that logs in with OIDC are refused with exit code 2 before anything is reached. The refusal names the remote and what gets past it. | A remote Virga can't use with its own client certificate is a slip, not a failure. |
| A remote's addresses are all read at once by the core's observation, section 5.5, which takes the first member that answers. A module's own connection to the cluster tries them in order, the one that last worked first, as the Incus client tries them. | The first address may be the member that's down. |
| Each node is reached at its own address first. | Incus can forward IncusOS API calls with `?target=`, but then one node's state depends on another's health. The removal gate "nothing answers at :8443" needs the direct probe. Section 6.2 has the routes that follow when Incus on a node is starting or down. |
| Faults and the harness accept an environment, never a real cluster. | The compiler rules out killing a production node from a test. |

#### Operations never use the incus-agent

Real nodes have no agent. A virtual node has one because the engine enables it, and only the substrate, faults and the diagnosis of a failure use it. An operation that passed on a virtual cluster therefore can't depend on something real hardware lacks.

| An operation needs | On both kinds of cluster |
|---|---|
| a node's journal | the IncusOS API, `GET /1.0/debug/log` with `unit` and `boot` |
| to restart Incus on a node | the IncusOS API, `POST /1.0/applications/incus/:restart` |
| to run something in an OVN central | the Incus exec API, in the instance |

Enabling the agent makes a virtual node report a degraded security state. The incusos module's checks expect that on a virtual cluster and nowhere else.

### 7.3 Working with your HCL

Contract depth. Written in full when the roadmap reaches the first real configuration.

Your infrastructure code isn't instrumented, it's fed. Every input to tofu is one of three kinds, and each kind has exactly one way into a test:

| Kind | What it is | Into the test |
|---|---|---|
| structure | modules and the root's wiring | copied as is into the staged copy. A test never edits it. |
| placement | which member runs what | edited as data in the staged copy |
| environment | drives, MACs, addresses, seeds, outside endpoints, secrets, the state backend | written each run from the virtual machines' facts. Your real environment files are never copied. |

tofu then runs on the staged copy.

- **The staged copy** is your working tree as it is, minus the environment files. The adapter lists those in a seam manifest, so a forgotten file is an error and not a file from production.
- **Placement edits** go through `hclwrite` and fail when the attribute they're told to set isn't there. A scenario changes placement the way an operator does, with `c.Placement`, and applies with `c.Apply`.
- **An override file,** tofu's own `*_override.tf`, swaps the backend and the providers without touching your files.
- **There are no `var.is_test` switches.** A configuration that branches on being tested isn't the one being tested. The contract is that your code reads everything environment-specific from inputs.
- **The root is the real root.** Most bugs are in its wiring, so a test-only root that calls your modules would skip exactly them.

Your code can take part in an operation. In a configuration where tofu creates the LINSTOR controller, the controller comes into being in the middle of bootstrap: linstor's bootstrap part has a hook for it, and your module answers by applying that part of your code to the staged copy.

Where this ends up is placement as data: every node name in the root moves into one placement file that operators, operations and tests edit alike. tofu is only the first workspace. The engine can feed any tool that takes files and runs commands the same way.

### 7.4 Logging and error reporting

#### What a run prints

Output is quiet. A run prints one line per gate, step and wait, and a wait adds a line only when what it's waiting for changes. `--format json` prints the same events as JSON lines.

An operation's lines name the entry and how it stands: `gate <name>: ok` or `refused, <reason>`, `note <text>`, `step <name>: done`, `done already` or `failed, <error>`, `wait <name>: waiting, <report>`, `done` or `failed, <reason>`, and `post <name>: ok`. A line a step says while it runs carries the step's name. A run that ends done prints `operation <id>: done`, one that detaches `operation <id>: detached, virga operation wait <id> waits for it`, and one that fails ends its error with `virga operation resume <id>` and `virga operation abandon <id>`.

An operation a command or a person carries out, section 5.6, prints who does in place of its steps: `command <path>: <message>` for the command's progress, then `command <path>: done`, `refused, <reason>` or `failed, <error>`, or after the runbook `by hand: done` or `failed, <error>`. Its postconditions follow, and `operation <module>.<operation>: done`, since it has no record id. A scenario's faults and probes print `fault <fault> <node>: done` and `probe <container> on <node>: started`.

A dry run, a run on a real cluster, a resume and a detached run list the plan before any step, and on a real cluster the confirmation comes after the list. The list is a header, a line per entry with each step `to do` or `done already`, and a line per postcondition, `to check`. The header names the cluster:

| Cluster | Header |
|---|---|
| an environment | `plan <operation> on <env>: <n> nodes` |
| a real cluster | `plan <operation> on <remote>: <address>, certificate <fingerprint>, <n> members` |
| a real cluster before bootstrap has formed it | `plan <operation> on <remote>: not formed yet, <n> nodes` |

A first run on an environment asks no confirmation and lists nothing, since its lines say the same as each entry ends. A refusal is one error, `refused, nothing changed: <reason>`, with exit code 2.

Everything else goes to the run's log: every request Virga sends, every command and its full output. Each run has a directory, `<state>/virga/runs/<id>/`, and a failure prints its path.

#### Errors name the next step

An error says what happened, why, and the command or flag that gets past it. A refusal says what would make the gate pass. Nothing ends with a bare "failed".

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

The diagnosis starts from the last whole observation. When the deadline passed before any observation finished, it covers the nodes the target knows without reading anything, an environment's from its topology and a real cluster's by its remote's addresses, and the wait's last report says no observation finished within the deadline.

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

- **With an adapter,** `virga/main.go` builds it in Go, usually from the node list your infrastructure code already has, so nothing is written twice.
- **Without Go,** `virga/topology.yaml` holds it.
- **Virga's reference topology** is such a file, embedded in the binary and used when neither exists.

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
    drives:
      - name: data         # how pools name it, on every node
        id: ""             # real hardware: its name under /dev/disk/by-id
    hardware: {}           # real hardware only: IncusOS's own install and network seeds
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
- **A module's settings are its own section under `modules`,** typed by the module, as its part of the model is. A section for a module the binary doesn't have is an error. Section 6.3 has the cluster module's.
- **`hardware` holds IncusOS's own seed types and only real hardware reads it.** A virtual node's install and network seeds are always generated by the engine, with one NIC that carries every role.
- **The data drive is there on purpose.** Bootstrap creates a ZFS pool on it through the IncusOS storage API, so the gate that refuses to wipe a drive in use runs against a drive that really holds a pool, and a rebuilt node meets its old pool. It is also the drive layout LINSTOR needs later: one drive for local storage, one for LINSTOR.

#### Virtual machine sizes

| Setting | Default | Why |
|---|---|---|
| `cpu` | 2 | provisional |
| `memory` | 4GiB | provisional. It is the minimum upstream documents for IncusOS and what its own tests use. DESIGN.md measured 1.1 to 1.8 GiB in use on a node with LINSTOR and OVN. Phase 1 installed a node with only `incus` at three sizes, release 202612151427, and read `free -m` once it was ready: at 4GiB 3845 MiB total, 509 used, 3336 available. At 3GiB 2837, 513 and 2324. At 2GiB 1832, 405 and 1427. Every size installed and came up ready. The default stays at 4GiB until lowering it is decided with these numbers. |
| `root` | 50GiB | fixed. IncusOS refuses to install on a smaller disk. |
| a data drive | 4GiB | provisional. Phase 3's `TestBootstrap` created each node's pool `data` and its volume `incus` on it, release 202612151427. Phase 5's probe, a container from a 10 MB image and a custom volume with a marker, fits in it. Its size waits for the first phase that stores real data. |

The provisional defaults are settled by measurement in the roadmap phase that first uses them, and this table is updated then. Disks are thin on the pools Virga accepts, so a size is a ceiling and not a cost.

#### Addresses in a virtual cluster

The engine assigns a virtual cluster's addresses. Each environment gets a free /24 on the host and its nodes get addresses in topology order, so two environments from one topology run side by side. The bridge is `.1`, nodes are static from `.11` up, and the bridge's `ipv4.dhcp.ranges` is `.129` to `.254`, so no lease can land on a node's address. The subnet is stored on the project with the rest of the environment's state.

#### What stays out

Host settings aren't topology. The storage pool an environment uses and its Secure Boot setting are flags of `virga env create`, or `VIRGA_POOL` and `VIRGA_SECUREBOOT` in a test run, and are stored on the project.

`--env <name>` selects an environment and defaults to the topology's name. It can't be combined with `--cluster`.

### 8.2 What Virga reads and writes

On the machine that runs Virga:

| What | Where | Lifetime |
|---|---|---|
| the release store | `<cache>/virga/releases/<version>/` | until removed. Deleting it costs a download. |
| the launcher's builds | `<cache>/virga/builds/<hash>/` | until removed. Deleting it costs a build. |
| operation records | `<state>/virga/operations/<id>/` | until `virga operation delete` |
| run logs | `<state>/virga/runs/<id>/` | until removed |
| what modules keep about a real cluster | `<state>/virga/clusters/<fingerprint>/` | until removed. Section 5.5 says what is lost with it. |
| the client configuration an external command or `virga env shell` gets | `$TMPDIR/virga-incus-*/`, mode 0700, section 7.1 | removed when the command or the shell ends. A Virga that is killed leaves it behind. |

`<cache>` is `$XDG_CACHE_HOME` or `~/.cache`. `<state>` is `$XDG_STATE_HOME` or `~/.local/state`.

Virga keeps no configuration of its own in the home directory. A real cluster is named by an Incus remote, read from the Incus client's configuration. Virga writes that configuration only as a step of an operation, shown in the plan like any other: bootstrap adds the new cluster's remote, and a removal drops the removed member's address from the remote, section 6.3.

## 9. Command line interface

People and agents use the same CLI. It follows the Incus CLI's conventions, and every command explains itself, so an agent learns Virga by reading its help as far as its task needs.

#### The commands

The binary is built with a repository's modules, so its help lists exactly the operations that setup has.

| Command | What it does |
|---|---|
| `virga status` | the cluster's state, each loaded module's part and its checks. Exit code 0 when it could observe, whatever the checks say. |
| `virga <module> <operation>` | an operation: `virga cluster remove node-1`, `virga incusos update` |
| `virga <module> <check>` | a check: `virga linstor synced`. It observes once and prints `ok    <check>` or `fail  <check>: <reason>`, or with `--format json` or `yaml` its result as a document. Exit code 0 when it holds, 1 when it doesn't or the observation failed. A check that doesn't hold prints nothing on stderr. |
| `virga env create`, `delete`, `list`, `show`, `start`, `stop`, `shell`, `continue`, `unlock`, `reinstall`, `rebuild` | virtual clusters, sections 5.8 and 5.9 |
| `virga env snapshot create`, `restore`, `list`, `delete`, `prune` | an environment's layers, section 5.7 |
| `virga release list`, `fetch`, `delete` | the release store, section 5.3 |
| `virga operation list`, `show`, `log`, `wait`, `resume`, `abandon`, `delete` | operation records, section 5.6. `wait` waits for an operation to end, one run with `--detach` for one. |
| `virga model record` | writes the observed model to a file, for a decide test |
| `virga test` | runs the scenarios in `virga/` |
| `virga init` | creates a `virga/` directory with one passing scenario |

`virga env shell [name] [-- <command>...]` opens a local shell whose `INCUS_CONF` points at the environment's cluster, the same way an external command gets its target, section 7.1. It is not a shell inside a node.

- **It prints the remote** the configuration names, `INCUS_CONF names environment <env>'s cluster as remote <env>`, and runs `$SHELL`, `/bin/sh` when that is unset. A command after `--` runs in its place, which is how a script or an agent uses it. Without one, a stdin that isn't a terminal is refused with exit code 2, since a shell would wait on it.
- **Its exit code is the shell's or the command's own.** It is 128 and the signal's number for one a signal ended. SIGINT and SIGQUIT go from the terminal to the child, and Virga relays SIGTERM and SIGHUP to it, then removes the configuration once the child ends.
- **It takes no lock,** so it opens on an environment a test holds, one whose test waits on a person for one.

`virga env continue [name]` lets a test that waits on a person go on, section 10.1, and refuses with exit code 2 when none waits. `virga env reinstall <node> [name]` reinstalls a node, section 5.9, and says how it joins again, `virga cluster join <node> --env <env>`, with `--wipe` for its drives.

A module is a noun and its operations and checks are its verbs. Where Incus has a verb for the same thing Virga uses it: list, show, info, create, delete, start, stop, restart. A module can't be named as one of Virga's own commands, `status`, `model`, `env`, `release`, `operation`, `help` or `completion`, and can't have an operation and a check of one name. A binary built with such a module refuses to start with exit code 2 and says which.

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
| `--reuse-stale` | `virga env snapshot restore`, `virga test` | restores a stale layer, section 5.7 |

#### Help

Every command has a one-line summary, a description, an Examples section and its exit codes. An operation's help comes from its spec, section 6.1, and names the loaded modules that take part in it.

#### Where Virga differs from the Incus CLI

- **It never waits on a stdin that isn't a terminal.** Where a question would come, it refuses and names the flag that answers it.
- **A confirmation is the word `yes`.** Anything else, a stdin that ends or can't be read, and an interrupt at the prompt refuse the operation with exit code 2, and it leaves no record.
- **Exit codes mean something:** 0 done, 1 failed, 2 refused with nothing changed. With `--detach`, 0 means the operation goes on in the background. `virga operation wait` adds 3: the operation still ran when its timeout passed. A script can loop on it, and `wait && next` can't take a timeout for done. A refusal after something changed exits 1 and reads `refused after the environment changed: <reason>`: a gate inside a layer's build, or a power-on that refuses once `virga env start` has started a machine. External commands follow the same contract, and the help of an operation one carries out says what each code means there.
- **It never uses the Incus client's default remote,** section 7.2.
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
| none | the operation as its spec declares it, a plan or its own command |
| `harness.Command(path)` | that external command |
| `harness.ByHand` | you. The test pauses until you say you're done. |

Whoever carries it out, the engine builds the operation's plan. With a command or by hand it uses the plan for its postconditions and its notes only, section 5.6. It evaluates no gate and runs no step, so a refusal is the command's own, its exit code 2. A script is then tested as an operator runs it, with nothing of Virga's in front of it.

The bindings apply to `c.Do`, `c.Refused` and `c.Fails`. A layer that `harness.Start` builds is built by its intents' own specs, never through the bindings, as section 5.7 keys it.

#### Scenarios

A scenario is a Go test. Its steps are `t.Run` subtests, and a failed step leaves the environment as it was for a look. Scenarios sit behind the build tag `virga`, so a plain `go test ./...` stays fast.

The module list and the topology are one value that `main` and the tests share:

```go
// virga/main.go
var setup = virga.Setup{
	Modules:  []module.Module{incusos.Module{}, cluster.Module{}},
	Topology: topology.MustLoad("topology.yaml"),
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
| `c.Kill`, `c.Start`, `c.Reinstall` | faults, section 5.9 |
| `c.Probe(t, node)` | starts a probe on a member, below |
| `c.Offer(t, release)` | offers the cluster a release: the mirror serves it as the newest on `stable` and each node that isn't lost follows it, section 5.3. The mirror serves until the test that called `harness.Start` ends. |
| `c.Snapshot(t, name)` | stops the cluster, keeps it as a named layer later tests start from with `harness.Start(t, setup, layer.Named(name, below), bindings)`, and starts it again, section 5.7 |
| `c.Placement(t, fn)`, `c.Apply(t)` | change placement and apply your infrastructure code, section 7.3 |

- **Tests run one at a time.** `virga test` runs `go test` with the tag, one package at a time, and the environment's lock refuses a second run.
- **The environment is the topology's,** unless `VIRGA_ENV` names another. It can name a virtual cluster only. `VIRGA_POOL` and `VIRGA_SECUREBOOT` give the host settings when a run creates the environment, section 5.2. `VIRGA_RELEASE` names the release to build on, section 5.8, from phase 8 `VIRGA_CHANNEL` names the channel whose newest it takes when none is named, section 10.2, and `VIRGA_REUSE_STALE` restores a stale layer, section 5.7.
- **`harness.Start` checks what the binary checks.** It fails the test when the topology has a section for a module the setup lacks, when the setup's layers don't pass the check of section 5.7, for a layer that isn't one of them or a named layer whose layer below isn't, for `empty`, whose machines have no system to start, and for a zero `layer.Layer`. Its refusal for a binary that can't tell its code names `VIRGA_REUSE_STALE`, which can still restore there.
- **A run's lines go to the output of the test that made the call,** a subtest's to that subtest, and its lock names `go test` and the test. A failure once the run has started ends with the path of the run's log, and so does a failure of the run's cleanup.
- **A failure prints the diagnosis** of section 7.4, unless a wait's timeout printed it already, and the command that opens a shell on the environment. Every call on the running cluster fails this way, `c.Check` and `c.Eventually` included, and so does a check of a probe.

#### The probe

A probe is a small workload that proves data survived. `c.Probe(t, node)` starts a container on that member with a volume from one of the cluster's pools, writes a marker to the volume and syncs it. `probe.MarkerIntact` reads it back, and `probe.Gone` holds once the cluster has neither the container nor its volume, as after a forced removal of its member.

- **It syncs before it returns,** because a node killed seconds after a write loses what was still in its page cache.
- **Its image is Virga's own,** built and uploaded by the engine: one static binary as the container's only process. Nothing is pulled from an image server, so a test doesn't depend on one. The image is uploaded once, when the cluster lacks it, and Incus's fingerprint of it has to be the engine's.
- **The binary is the running executable itself.** The engine packs its own executable into the image as `/sbin/init`, and started as a probe it does the probe's work and nothing else. There is no second binary to build or ship. It has to be statically linked, which `virga test` and `just system` ensure with `CGO_ENABLED=0`, and the engine checks before it packs: a binary with an interpreter or a shared library is refused, and the error names `CGO_ENABLED=0`.
- **The container is `virga-probe-<node>`,** with no profile, its root disk and a custom volume of the same name at `/data` on the cluster's first pool by name, and `environment.VIRGA_PROBE=1`, which makes the binary the probe. Its process waits for a signal to stop and reaps its children. The marker is 16 random bytes in hex at `/data/marker`, written and read back by running the binary in the container through its member's own Incus.
- **An exec of the probe has a deadline,** 30 seconds for its connection, its operation and its output, so a check on a member that is down fails within it and names the member, never as a marker that differs.
- **The probe's process ends its output with `probe: ok`.** An exec whose output lacks the line was cut short, and says so in place of a marker that differs.
- **A probe's check that fails** fails the test as the cluster's calls do, with the diagnosis and the log.
- **It is minimal on purpose:** a marker written, synced and read back. Reachability checks come with OVN.

#### By hand

By hand, the test prints the plan as a runbook before it pauses: the gates as what to check first, `check first: <gate>`, each step's `Say` line in order, numbered, each wait with its deadline, and the postconditions, `then Virga checks: <postcondition>`, that it checks when you return. Someone learning to operate a cluster rehearses the real procedure against a cluster that can be thrown away.

The test then waits until `virga env continue` is run. A test has no stdin to ask on, and this way a person at a terminal and an agent finish the pause the same way. `virga env shell` gives a shell on the environment meanwhile.

- **The pause is on the project.** The test sets `user.virga.continue` to `waiting`, which replaces a `continued` left from before, prints `waiting for virga env continue <env>` and looks every 2 seconds for `continued`. It removes the key once it goes on, or when the test's context ends.
- **`virga env continue` refuses** with exit code 2 when no test waits on the environment, and says what a test that waits prints.

### 10.2 Virga's own tests

| Kind | What it proves | Needs | Runs |
|---|---|---|---|
| unit tests | checks and decide steps against recorded models, keys, seeds, parsers | nothing | `just test`, everywhere, on every commit |
| system tests | the engine and the modules against a virtual cluster of the reference topology | KVM, swtpm, an Incus daemon with a btrfs pool, about 12 GiB of memory, and the `incus` command on `PATH` | `just system`, on the developer's machine, and from phase 8 in CI, below |

Phase 1's system tests run one node at a time, so 4 GiB of memory is enough for them. They use the two newest stable releases, about 1.7 GB of downloads and 8.5 GB in the release store, and take about six minutes once the store holds both.

Phase 2 adds `TestCLI`, which installs one node through the CLI, reads it in every format, times out two waits and records three models. It takes about three and a half minutes, most of it the install and the paused node's one-minute wait. `VIRGA_RELEASE` names the release it installs, the newest stable when it's unset. `VIRGA_RECORD` names a directory for the models it records, `test/models` to record the committed ones again. The system tests keep their run logs under `$TMPDIR/virga-system/state`, apart from the runs of real clusters.

Phase 3 adds `TestBootstrap`, which creates the reference topology's environment through the CLI, its three nodes installed at once as the layer `installed`. It kills a bootstrap and resumes it, then restores `installed` and starts it again to bootstrap with another founder, to join a node with its drive wiped and to fail a join, and records three models on the way. Its `founder` step kills a bootstrap first, and the restore abandons it. Its three nodes run together at the reference sizes, 4 GiB of memory each, which is the 12 GiB of section 3.1, and a 50 GiB root and a 4 GiB data drive each, thin on the pool. That ceiling, 162 GiB, fits in the 200 GiB of the pool Virga creates, section 5.2. It takes five to six minutes, about two and a half of them the installs. `VIRGA_RELEASE` and `VIRGA_RECORD` work as for `TestCLI`.

Phase 4 adds `TestLayers`, which takes the reference topology through its layers on the two newest stable releases, keyed from a copy of the repository that it edits. It creates the environment at `clustered` on the older release, stops, starts and restores it, starts it with `harness.Start`, makes it stale and reuses it, rebuilds it on the newer release and prunes, and takes, lists and deletes a named layer. It takes about 21 minutes, most of it the two builds of `installed` and `clustered`, and `just system` about 35.

Phase 5 adds `TestLoseANode`, which loses a node of the reference topology and removes it: killed, started again and refused, killed again and removed, reinstalled and joined again, with a probe's marker on a surviving member, then the same removal by an external command and by hand. It takes a named layer of the rejoined cluster and starts from it, and leaves a lost node down at `virga env start`. It takes 18 to 21 minutes: about 6 build `installed` and `clustered` for its environment, about 4 take and restore the named layer, and the rest go to the kills, the removals, the reinstall and the restores of `clustered` that the command and by-hand steps start from. The command and by-hand steps use the `incus` command, through the client configuration Virga writes. Phase 5 also gives `TestLayers` a probe that its `stop` step stops and its `start` step starts, which keeps it at about 21 minutes, and `just system` takes 55 to 60. `just system` builds the tests with `CGO_ENABLED=0`, statically linked, which the probe needs, section 10.1.

Phase 6 adds `TestUpdate`, which installs the reference topology at `clustered` on the older of the two newest stable releases and updates it to the newer. Its `staged` step finds the pinned cluster's update refused, offers the newer release with `c.Offer`, stages it with `--stage-only` while a watcher notes how each member is read, and records `three-staged.json`. Then it starts a probe on node-2, takes the reboot order and the probe's note from a dry run, detaches the update and waits for it in pieces, and checks a test module's hooks, the releases, the cluster's health and the probe's marker. Its last steps reboot node-2 alone and delete the environment. The detached update's process is the test binary started again: `TestMain` runs it as Virga with `TestUpdate`'s setup when `VIRGA_DETACHED` is set. It takes about ten minutes, about six of them the builds of `installed` and `clustered`, and `just system` 60 to 70 minutes.

The system tests pass over 202612182214, whose install ISO doesn't boot from a CD-ROM on any machine, lxc/incus-os#1588, section 15.2. A test that needs two releases takes the two newest of the others. The entry goes once upstream lists a stable release after 202612192303, which has the fix.

System tests sit behind a build tag, so `just test` and a plain `go test ./...` stay fast and need no VM.

There is no CI for system tests yet. Every roadmap phase is proven by a system test run on a workstation, and the phase's entry in section 14 says which tests.

#### In CI, from phase 8

Two workflow files, Test release and Nightly, run the same recipe, `just system`, on a runner. Neither runs on a push or a pull request, since a run takes about an hour. Phases are still proven on the workstation. The runner is a second host, with its own firmware and Incus, and a run there shows the tests don't depend on the first.

| Workflow | Started | Runs the tests on |
|---|---|---|
| Test release | by hand, for the branch named | the newest stable release, or the version its input names as `VIRGA_RELEASE`, a daily build included |
| Nightly | on a schedule, after upstream publishes its daily build at about 20:45 UTC, and by hand | the newest build on upstream's `daily` channel |

- **A daily build is a release like any other to Virga.** Upstream lists it in the same signed index as the stable ones, with the same ISO and applications, so it is a choice of channel and nothing is built from source. The store, the mirror and the pin work unchanged, section 5.3. It isn't a supported release, section 3.2: the nightly shows what the next stable release will do before it is one.
- **The channel is the test run's,** `VIRGA_CHANNEL`, `stable` when it is unset. A new environment with no release named takes the channel's newest.
- **A test that needs two releases takes the release under test and the newest stable release older than it,** on either workflow, passing over the releases the system tests pass over, above. The release under test is the one `VIRGA_RELEASE` names, else the channel's newest. Stable to daily is the update a cluster will make, a stable release always exists, and on the day of a stable release the newest stable can be newer than the newest daily. A release with no stable one older, upstream or in the store, fails those tests with a line that says so.
- **A failed nightly is run again with Test release,** given the build's version. The runner's store keeps a build after upstream prunes it, section 5.3. Reproducing the failure on another machine takes a copy of the release's directory from the runner's store.
- **A run that passes deletes from the store the releases of its channel that the tests no longer take,** the ones older than those it ran on, about 4.3 GB each, section 3.1. A build that failed stays until a later one passes.
- **The nightly skips a build that has passed.** A run that passes keeps the build's version in a file beside the release store, and a scheduled run that finds the newest daily there ends before its tests. A run started by hand never skips. Where nothing outlasts the job, every night runs.
- **The workflow provides the environment.** Virga needs the requirements of section 3.1, the daemon as its `virga` remote, and the daemon's bridge in its own network namespace: the mirror binds the bridge's address, section 5.3, and the tests reach the nodes over it.
- **One run at a time.** A run started during another waits for it, whichever workflow started each.
- **Where the daemon outlives the job, a run first deletes the environments an earlier one left.** A test deletes its own as it ends, which a cancelled job can't. Such an environment's lock names a host and a process that went with the job, section 5.8, so the cleanup runs `virga env unlock` before it deletes. Every environment on that daemon is a run's, so none is anyone's to keep.
- **A run that fails keeps the tests' output and the runs' logs,** section 7.4, as an artifact of the job, with a summary: the build tested, its version and channel, Virga's commit, and the host's Incus, QEMU and OVMF versions.

## 11. Status

Phases 1 to 6 are built. Each roadmap phase updates this section when its proof has passed.

| Operation or part | Decide tests | Virtual cluster | Real hardware |
|---|---|---|---|
| install | | yes, 2026-12-19, releases 202612151427 and 202612070351 | |
| status | yes, 2026-12-19 | yes, 2026-12-19, release 202612151427 | yes, 2026-12-19 |
| bootstrap, join | yes, 2026-12-20 | yes, 2026-12-20, releases 202612192303 and 202612151427 | |
| poweroff, poweron | yes, 2026-12-21 | yes, 2026-12-21, releases 202612151427 and 202612192303 | |
| remove | yes, 2026-12-21 | yes, 2026-12-21, release 202612192303 | |
| update, reboot | yes, 2026-12-22 | yes, 2026-12-22, releases 202612151427 and 202612192303 | |

### 11.1 Checked on real hardware

- **`virga status --cluster`,** 2026-12-19, at `e9eb67c`. Incus 7.8 on every member, its application at release 202612182214. IncusOS 202612151427 on three members and 202612182214 on the fourth. The run's log held 62 requests, all of them `GET`. `incusos.diagnosable` found every member's fallback listener on a random port, and passed once the operator's configuration gave each listener a `listen_address`.

### 11.2 Still not checked on real hardware

Everything else. Two things wait for the first real power-off and power-on:

- **A real power-on whose machines come back minutes apart** needs phase 7's fix, section 14: until then its member wait fails as stalled once a member has stayed down for 4 minutes with no leader line in its journal, section 6.3, and a resume waits again.
- **A real power-off of a remote reached by name** needs phase 7's fix, section 14: a name that stops resolving counts as an answer, so the cluster isn't observed from the earlier model once it is off, section 5.5.

## 12. Limitations

- **Operation records are local.** Two operators on two machines aren't protected from starting operations on the same real cluster at once. Accepted until more than one operator needs it.
- **An external command is hashed as one file.** A layer's key sees an edit to the executable an operation's spec names as its `Command`, not to what that executable calls. Commands are glue for scripts a user already has. Go modules are how Virga is meant to be extended.
- **A real node's network isn't reproduced.** A virtual node has one NIC that carries every role, whatever bonds and VLANs the hardware has.
- **An old index may stop verifying.** A node checks the index's signature with the certificates of the time it boots. How long upstream's signing certificate lasts isn't known, so a release kept for long in the store may one day fail to install.
- **A pinned release outlives upstream only in the release store.** Upstream lists three stable releases at a time. An older one can be installed for as long as its directory is kept.

## 13. Further work

- **A lock on the cluster itself,** so an unfinished operation is visible to every operator. Not before a second operator needs it.
- **Removing a working member:** evacuate, leave the cluster cleanly, wipe. DESIGN.md covers the lost node only.
- **Importing a rebuilt node's old pool as an operation.** The drive rule only points at IncusOS's `:import-pool`. After a rejoin Incus may also need `incus admin recover` to see what the pool holds, which is unchecked.
- **The `Partition` and `SlowDisk` faults,** at contract depth in section 5.9.
- **Fakes for the outside world,** behind the same endpoints your providers use: a router, a DNS provider's API, backup repositories, mail, a UPS.
- **Placement as data,** the end state of section 7.3.
- **A third topology with other storage,** Ceph for one, which IncusOS deploys on its own nodes through the incus application's `ceph-initialize` and `ceph-add-drive` actions. It is the bar for calling Virga general, and for moving the API past v0.
- **Installing a build of an arbitrary IncusOS commit,** so a fix can be checked before any channel carries it. Upstream's index has the daily builds, section 10.2, and nothing between them. The lead is the route of upstream's own `make test`: an image built with test certificates, an index that `image-publisher sync` signs with them, and the ordinary `images` provider. The mirror would serve that index as it serves upstream's.
- **ZFS and thin LVM host pools, and aarch64 hosts,** each once a run has proven it.
- **Exporting and importing layers,** which a runner that starts empty would use to start from a built cluster.
- **Typed OVN database access** through generated libovsdb bindings.
- **A daemon with an API,** on top of the library, if environments ever need to outlive their users' sessions.
- **A run for each new stable release that starts by itself,** and on a pull request the tests quick enough for it. Phase 8 tests a stable release when someone starts the run.
- **System tests on a hosted runner,** with nested KVM or with a remote Incus server, for a repository that has no runner of its own.
- **A remote Incus server,** with the mirror in an instance on the test LAN and install media uploaded through the API.

## 14. Roadmap

Each phase has a plan of its own, written when the phase before it is done, and the plan names the sections of this file it implements. A phase is finished when its proof passes on the development workstation. Phases 1 to 7 run on the reference topology, and phase 8 runs their system tests on a CI runner. Phases 9 to 12 are the first real configuration, four nodes with LINSTOR and OVN, and are at contract depth until they are reached.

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
- `virga status` on a virtual node, in every format. `TestCLI`, its `status` step.
- A wait that times out prints the diagnosis. Once with the node's machine paused, where the console log is all that's left, `TestCLI`'s `paused` step. Once with Incus stopped on a node whose fallback listener was made active first, where the journals come over the listener, its `fallback` step. Both ran on release 202612151427, with Incus 7.7. A deadline that cuts the first observation short still diagnoses every node, `TestWaitDiagnosesTheKnownNodes`.
- `virga status --cluster <remote>` on the real cluster. It reads and changes nothing, and it is the first entry of section 11.1. `TestStatusOnlyReads` and `TestObserveOnlyReads` show on fakes that it sends `GET` requests alone.
- Checks unit-tested against recorded models, `TestChecksOnRecordedModels` in `incusos` and `cluster`, on `installed.json`, `paused.json` and `fallback.json` in `test/models`.
- The lock and the schema check, `TestEnvLock`, `TestEnvLockRace` and `TestEnvSchema`.

The real cluster is read for status only. The recorded models committed to the repository come from virtual clusters.

### Phase 3: operations and bootstrap

**Delivers:** plans, the runtime, operation records and resuming. Operation specs and their path to the CLI, with `--dry-run`, `--yes` and the exit codes. Hooks and the order among modules. Parallel installs. `virga cluster bootstrap` and `join` with the incusos module's storage part. A wait's remedy, `virga <module> <check>` and what a module keeps. When no observation finished, the cluster module's diagnosis of a wait behind `--cluster` names each member by its member name. The run's log holds the requests the `virga env` commands send to the `virga` host, to each node's IncusOS API and to the release server, the commands run through the Incus agent, and the console reads, as section 7.4 says.

Bootstrap's step 6 and its `--cluster <name>` need a real topology and come with phase 7, section 6.3.

**Proven by:**
- Three nodes install in parallel and bootstrap forms the reference cluster with its `data` pool. `TestBootstrap`, its `create`, `resume` and `formed` steps.
- `--dry-run` changes nothing, and a second run finds every step done. `TestBootstrap`'s `dryrun` and `again` steps, and `TestDryRun`.
- A bootstrap killed halfway resumes from its record. `TestBootstrap`'s `killed` and `resume` steps, and in `runtime` the `TestResume` tests and `TestLogSurvivesAKill`.
- `--founder node-2` forms the same cluster. `TestBootstrap`'s `founder` step.
- Decide tests against recorded models, the drive rule's gates among them. `TestDecideOnRecordedModels` in `cluster` and `TestDriveRuleOnRecordedModels` in `incusos`, on `three-installed.json`, `founded.json` and `clustered.json` in `test/models`.
- A test-only module that implements every hook shows that all gates run before any step and that the order among modules holds. That module is `test/hooked`. Loaded twice, as `a` and `b`, it takes part in `TestBootstrap`, whose `killed` step finds every gate logged before the first step and whose `hooks` step finds `a`'s steps before `b`'s. `TestGatesAllRunBeforeAnyStep` and `TestHooksRunInModuleOrder`.
- A node joins with its drive wiped, after a bootstrap killed before it got its storage, and a join that names another node's drive in `--wipe` is refused with nothing changed. `TestBootstrap`'s `join` step.

Every step of `TestBootstrap` ran on release 202612192303, with Incus 7.8.

**Settles:** a failed join leaves the node's certificate trusted, as DESIGN.md reports. On Incus 7.7 and 7.8, releases 202612151427 and 202612192303, `TestBootstrap`'s `settles` step saw a join that failed on its pool's source leave the node's server certificate in the trust store, and the resume's clear step delete it. The Incus source at 7.7.0 and 7.8.0 shows the trust set up before the pools and never taken back, and a second trust of the same certificate ignored, which the test didn't reach because the clear step came first. Section 6.3 has what the join does about it.

### Phase 4: power and layers

**Delivers:** `virga cluster poweroff` and `poweron` with the infrastructure hook, and `virga env stop` and `start` through them. Layer keys with the code hashed, manifests, restoring by key, `--reuse-stale`, `virga env rebuild` and `virga env snapshot`. `harness.Start`, `c.Check` and `c.Eventually`. The record's line when a step begins, which a gate can read, and a real cluster that went down observed from the earlier model.

**Proven by:**
- A second start from `clustered` restores in seconds and the cluster is healthy after `poweron`. `TestLayers`, its `restore` and `harness` steps: the restore took 1.45 seconds, and the `harness` step, which restores the layer and starts it with its power-on, 42.
- Editing a comment in the cluster module makes `clustered` stale and names the package. `TestLayers`' `stale` step, and `TestCodeSeesAComment`.
- `--reuse-stale` restores it anyway and says what changed. `TestLayers`' `reuse` step, and `TestRouteTo`.
- Editing a test rebuilds none of the declared layers. `TestLayers`' `tests` step, and `TestCodeIgnoresTests`.
- Another release rebuilds everything from `installed` up. `TestLayers`' `release` step, and `TestKeyChangesWithEachInput`.
- Three members power off one after the other with the database leader last, and power on with every member answering. `TestLayers`' `stop` and `start` steps, and in `cluster` `TestPowerOffPlan`, `TestPowerOnPlan`, `TestPowerHooks` and `TestPowerOnRecordedModels`. A virtual cluster has no app until the probe, so the stops and starts of apps and a resume's gates are proven on fakes: `TestStopTheApps`, `TestStartTheApps`, `TestStartPicksWhenItBegins`, `TestPowerOnStartsTheAppsOfAnOfflineMember` and `TestPowerOffGatesOnResume`. The member wait's remedy is reached and its pools are waited for, `TestPowerOnWaitStallsWhileTheHeartbeatAges` and `TestPowerOnWaitsForEveryMemberToAnswer`.
- A binary run outside its source says so for every layer, and refuses to build, a new environment before its pool is checked. `TestLayers`' `unknown` step, and `TestUnknownCode`.
- A named layer is taken, listed and deleted, and `empty` can't be deleted. `TestLayers`' `named` step.
- A restore puts back what was kept and abandons the unfinished operation. `TestBootstrap`, whose `founder`, `join` and `settles` steps restore `installed`. A restore by key puts back the setup's topology, `TestLayers`' `restore` step.

`TestLayers` ran on 2026-12-21 at `831cbbd`, its `create` on release 202612151427, with Incus 7.7, and its `release` step on 202612192303, with Incus 7.8.

**Settles:**
- The last member's Incus serves its IncusOS API without the database's quorum, section 6.2. In each of `TestLayers`' four power-offs the last member, the other two off, answered `POST /1.0/system/:poweroff` on its own address.
- A virtual member with no app goes off within about a minute. In the `stop` step node-1 was off 34 seconds after it was asked, node-2 51 and node-3, the database leader, 46. The 15 minutes per member are the real cluster's margin.
- The leader remedy didn't run in any of the run's power-ons: every member came back `Online` without it. Twice every member was `Online` before node-2's pool could be read, and the member wait held only once it was.
- Restoring `clustered` on three nodes takes 1.45 seconds on a btrfs pool.
- The manifest of `clustered` is 7553 bytes.

### Phase 5: lose a node

**Delivers:** the `Kill`, `Start` and `Reinstall` faults. `virga cluster remove`. The probe. The rest of the harness, bindings, and the external command contract. `virga env reinstall`, `continue` and `shell`. The core observer reaches a cluster without first waiting out a dial to each member that is down.

**Proven by:**
- A probe's marker is on a member that survives. `TestLoseANode`'s `plan` steps `probe`, which starts one on node-2 and one on node-1, and `marker`.
- A node is killed. Started again it answers, and the removal is refused. Killed again it is removed. The `kill`, `answers` and `remove` steps: the refusal was `node-1 is Online, and a member that answers isn't lost`, the removal's notes named node-1's probe container and volume as losing their data on pool `data`, and both postconditions held. In `cluster`, `TestRemoveGates`, `TestRemovePlan`, `TestRemoveStep`, `TestRemoveNotesWhatItDeletes`, `TestRemoveNotesAnUntriedFallback`, `TestRepointTheRemote` and `TestRemoveOnRecordedModels`.
- The node is reinstalled. A rejoin without `--wipe` fails on the old pool's label and offers both ways out. It resumes with `--wipe` and joins. The `reinstall` and `rejoin` steps: the join failed on `zpool create` with `invalid vdev specification`, and `Resume` with `--wipe node-1:data` joined it.
- The marker on the surviving member is intact. On plain ZFS the lost node's own data is gone with the wipe, and the scenario doesn't pretend otherwise. The `marker` step: node-2's marker reads back, and `probe.Gone` holds for node-1's probe, whose container and volume the forced removal deleted.
- A call that fails prints the diagnosis, the shell command and the log, `c.Check` and a probe's check included. The `fails` and `marker` steps.
- The kill, the removal and its postconditions pass again with the removal bound to an external command, a test script, and once by hand. The refusal isn't repeated there, because with a command the refusal is the command's own. The `command` and `by hand` steps, each started from `clustered` again: the script printed its message through the run and removed node-1 with `incus`. The person, played by the test, removed node-1 with `incus` through `virga env shell` and ran `virga env continue`. Before the pause `virga env continue` exited 2, and `virga env shell` gave back its command's exit code and removed its configuration. In `runtime`, `TestCommandCarriesItOut`, `TestCommandRefuses`, `TestCommandFails`, `TestCommandInterrupted`, `TestCarriedDryRun`, `TestCarriedResumeIsRefused`, `TestByHand`, `TestClientConfigOfAnEnvironment` and `TestClientConfigOfARealCluster`.
- A lost node is listed and left down. `virga env show` lists node-1 after each kill and not after the reinstall, the `by hand` step's restore of `clustered` removes the list the `command` step left, and the `env start` step leaves node-1 down with its line and the cluster healthy. `TestCheckNoneLost` refuses a layer while a node is lost.
- A test takes a named layer and a later one starts from it. The `named` step: `c.Snapshot` took `rejoined` keyed by the test binary's code, and `harness.Start` with `layer.Named("rejoined", cluster.Clustered)` restored it with the same key and built nothing. `TestNamedManifestTakesItsCode`, `TestTestsOfAPackage` and `TestRouteToANamedLayer`.
- A power-off stops the probe and the power-on starts it again with its marker intact. `TestLayers`' `stop` and `start` steps: the power-off's note named the probe, its app step stopped it without force, and the power-on's member wait and app step started it. The `named` step's power-off and power-on stopped and started node-2's probe too. The stops and starts of apps are proven on fakes beside them: `TestNoteTakesTheAppsPriorityNow`, `TestStopPassesOverAGoneApp`, `TestStartCountsARunningApp`, `TestStartTriesWithinItsDeadline`, `TestPowerOnAnAppOfNoMember`, `TestPowerOnAllStoppedTakesAnOfflineMembersApps` and `TestDiagnoseGivesWhyAPoolReadFailed`.
- `virga env start` waits out what Incus can't answer yet and times out with its report. `TestLayers`' `timeout` step, with its deadline shortened to a second, and `TestFormedEndsARoundAtTheFirstClustered`, `TestFormedPrintsItsReportWhenItChanges` and `TestGatesHold`.
- The core observer doesn't wait on a member that's down, and a real node's fallback port is found from the others. `TestObserveDoesntWaitOnACandidateThatHangs`, `TestObserveFromAnyMember` and `TestObserveTriesTheFallbackPortOthersReport`.
- The `virga env` commands' and the harness's edges. `TestEnvCreateRace`, `TestEnvSnapshotRefusesARunningMachine`, `TestLayers`' `unknown layers` step, `TestAfterChange`, `TestKeepTypedNilRemoves`, `TestStartRefusesAZeroLayer`, `TestStartRefusesAnUnknownSection`, `TestOutputGoesToTheCall` and `TestFaultsRefuseANodeTheTopologyLacks`.

`just system` ran on 2026-12-21 at `301fc72`, its 22 tests passing in 3538 seconds. `TestLoseANode` ran on release 202612192303, with Incus 7.8. `TestLayers` created its environment on release 202612151427 and rebuilt it on 202612192303.

**Settles:**
- A killed member shows `Offline` 42 seconds after its kill, 38 to 52 seconds over five runs.
- Incus deletes a removed member's server certificate with its forced removal. In every run the trust store, read through node-2, had a certificate named node-1 before the removal, and the postcondition that none is named node-1 held after it. The removal needs no step that clears it.
- A reinstall of one node takes 1 minute 44 seconds, up to 1 minute 54 over four runs.
- The probe's image is 10,104,936 bytes, packed from a static test binary of about 36 MB, and its upload took 46 ms: the `POST /1.0/images` round trip, transfer only. Over three runs it was 10.08 to 10.10 MB and 29 to 57 ms.
- `last_used_at` holds across a power-off and a power-on, section 15.2. In `TestLayers` on release 202612151427 the power-on started the probe from the kept list with its marker intact, and on 202612192303 the `named` step's power-on started node-2's probe from it.
- Incus 7.8 lists an instance on a member it can't reach without its devices, as `TestLoseANode`'s removal found, so the removal's notes read its pools from the volume lists, section 6.3.

### Phase 6: update

**Delivers:** two releases in the store, and a release offered to an environment through the mirror, `c.Offer`. `virga incusos update` with `--stage-only`, and `virga incusos reboot` with evacuate and restore, the cluster module taking part in the reboot. The order among members. `--detach` and `virga operation wait`.

The update reboots members under a probe, and these fixes come with it:

- **A probe's exec has a deadline and checks its data stream,** section 10.1. Without them a member that stalls mid-reboot would hang the test until `go test`'s 120 minutes, and a read cut short would report as data loss. `TestExecFailsWithinItsDeadline` fails an exec that never answers within the deadline, naming the member, and `TestWholeRefusesOutputCutShort` an output without `probe: ok`.
- **`virga env start` runs the poweron on the model its gates wait held on,** section 5.8. Observing again for the poweron would let a list that comes and goes after a reboot refuse it. `TestPowerOnPlansFromTheModelItsGatesHeldOn`, whose instance list fails on every other read, starts.
- **The Go toolchain is 1.26.12.** govulncheck reports five standard-library `net/http` vulnerabilities on 1.26.10, fixed by 1.26.12, and Virga reaches every real cluster over `net/http`. On 1.26.12 govulncheck found no vulnerability. `just check` runs it without failing on a finding, which phase 8 changes.

**Proven by:**
- A cluster installed from the previous stable release updates to the current one, every member ends on it, and a probe's marker is intact. `TestUpdate`: its `staged` step installed `clustered` on 202612151427, its `pinned` step found the update refused with the line that names `c.Offer`, and its `stage` step offered 202612192303 and staged it with `--stage-only`, every member then running 202612151427 with 202612192303 staged, and `Online`. The `dryrun` step listed no `check` step on the staged cluster and noted `evacuating node-2 stops default/virga-probe-node-2 (device data), which a device keeps on node-2, and the restore starts them`. After the roll, the `updated` step found every member on 202612192303 and `Online`, `cluster.Healthy` holding and the probe's marker intact. The `reboot` step rebooted node-2 alone: its evacuate, reboot and restore were done, the same note was printed, and the probe ran on node-2 again with its marker intact. In `incusos`, `TestTarget`, `TestUpdatePlan`, `TestUpdateStageOnly`, `TestUpdateRollsOnlyWhatIsBehind`, `TestUpdateGates`, `TestStageWithTheTargetUnknown`, `TestCheckStepDone`, `TestStageWaitGivesUpWhenTheCheckStagedNothing`, `TestRebootPlan`, `TestRebootGates`, `TestRebooted`, `TestRebootSteps`, `TestRebootOfAnEvacuatedMember`, `TestResumeOfTheRoll`, `TestObserveReadsTheOffer`, `TestObserveBooted`, `TestObserveThroughABlockedMember`, `TestStaged`, and `TestUpdateRollsWhatIsStaged` on `three-staged.json`. In `cluster`, `TestFixedBy`, `TestEvacuationNotes` and `TestRunsAgain`. In `install`, `TestCheckNewest` and `TestOfferPutsTheProviderAndTheChannel`, and in `release`, `TestNewest` and `TestReadIndex`.
- A test-only module's hooks are called at every hook point, and its order constraint is honoured. `test/hooked`, loaded as `a`, implements every hook of the update and the reboot and puts the database leader first. The `stage` step found its steps before the checks of node-1, node-2 and node-3. The `hooks` step found in the detached update's log its step before the first reboot, then for each member in the dry run's order its step before the reboot, the evacuate, the reboot, its step after the reboot and the restore. The `dryrun` step found the database leader rebooted first. `TestUpdateHooks`, `TestRebootHooks`, `TestOrderConstraintIsHonoured`, `TestContradictingOrdersFailAGate`, `TestRollOrder`, and in `plan` `TestOrder` and `TestOrderRefusesContradictions`.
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

**Delivers:** the launcher, `virga init`, `virga test` with its `--reuse-stale`, which sets `VIRGA_REUSE_STALE`, and `virga incusos media`. Real topologies, with bootstrap's step 6 and its `--cluster <name>`, section 6.3. With them come these fixes to operations:

- **An operation's holder on macOS,** section 5.6: the boot from `sysctl kern.bootsessionuuid` and the process's start time from `kern.proc.pid`. `just check` cross-builds for darwin.
- **The pool step keeps what it doesn't know** of a node's storage config, section 6.2. IncusOS reads the `PUT` body into a fresh struct and applies every field: it replaces `device_rules` and registers the scrub and trim schedules again, so a field newer than the vendored API is reset. The step keeps `config` as raw JSON and replaces only `pools`, and a test shows a field Virga doesn't know survives.
- **The wipe's request gets a timeout of a few minutes,** within the step's deadline. The wipe step has no `Done`, so the 30 s default fails it, and IncusOS wipes under the request's context, so a client that gives up can kill the wipe.
- **A resume refuses a record whose model lacks one of the binary's modules,** section 5.6. A repository's own module first joins the binary here, and its part of the recorded model would be missing. The refusal, exit code 2, names the module and says to resume with the binary that made the record, or to abandon it.
- **A cluster whose names stop resolving once it is off is observed from the earlier model,** section 5.5. A failed lookup of a remote's address counts as an answer now, so such a cluster fails its observation, and a real poweroff's last wait can't hold. It lands before the first real poweroff.
- **A remedy that finds nothing to fix doesn't fail its wait,** section 5.6. A remedy says whether it did something, and only one that did leads to a stall failure. Otherwise the wait runs on to its deadline and tries the remedy again after the next stall period. Now every remedy counts, so poweron's member wait fails after 4 minutes while a member is still booting or not yet switched on, section 6.3. It lands before the first real power-on.
- **The pool reads get a timeout of their own.** They share the instance list's 30 seconds now, so a slow list on a large real cluster leaves the pools unread and every poweron's member wait fails.
- **SIGHUP ends a run only when it isn't ignored.** Asking for a signal un-ignores it, so a logout ends a run started under `nohup`, the one thing `nohup` is there to prevent. An interrupted operation keeps its record and resumes, so nothing is lost, but the run doesn't finish. Virga asks for SIGHUP only when `signal.Ignored(syscall.SIGHUP)` is false, and `virga env shell` relays it only then, so a run under `nohup` survives the logout and one in a terminal still ends with it. A test starts a run with SIGHUP ignored and sends it SIGHUP, and the run goes on.
- **A stop or a start of an app takes an app deleted under it in its stride.** An app deleted between a stop's read and its stop fails the step, and one deleted between a start's pick and its start is tried until the deadline. A real cluster's apps come and go while it powers on. Tests with an app deleted at each point.
- **The update reads what its provider offers once per run,** on a real cluster as on a virtual one, and no other observation reads an index. A real cluster's status and power waits must not fetch upstream's, so until then a real cluster's update has no target and stages only, and a virtual cluster's index is read on every observation, section 6.2. With it an `images` provider with no `server_url` gets an offer, and the index's signature is verified before a real cluster's is read, since Virga then plans from upstream's answer. Upstream's index is read through the proxy that Virga's environment names, and only the mirror's with none, since the mirror is on the host's bridge. A decide test of a real cluster's update from its offer, a test that `virga status` reads no index, one with an index whose signature doesn't verify, and one that upstream's index is read through the environment's proxy and the mirror's directly.
- **`virga incusos reboot` gates on the member's own status.** Evacuate asks again while Incus answers 503, section 6.2, so evacuating a member the cluster counts offline asks for the whole 15 minutes before its 503 is final. A decide test with such a member is refused at once.
- **The evacuation's deadline covers what it copies.** The evacuate step's 15 minutes cover the evacuation's whole operation, which on a real cluster may copy the instances on local pools for longer. A test whose evacuation outlasts the step's deadline.
- **The evacuation's notes are exact,** since a real reboot is confirmed on them. They ignore a volume list that wasn't read, so `fixed_by` reads as firm when a local pool's custom volumes are unknown. They list an instance that is already stopped as one the restore starts, which it doesn't, since Incus restores only the instances whose last state was running. A custom volume is looked up by pool, project and name without its member, and the fallback to the default project isn't Incus's single pick, `StorageVolumeProject`. A decide test for each.
- **A check that ends on a status that is neither failed nor finished doesn't wait out the 30 minutes.** incus-osd's `CheckApplications` can end on an error's own text, and a later step of the update can fail, section 6.2. It also ends under an application's prefix, `Failed to check for update for application '<x>'`, which the stage counts as a check that goes on, when an application tied to the OS version isn't offered for the running release: `ErrRebootRequired`, `internal/update/update.go:239` and `:486` in incus-os at `464517a4`. Only `gpu-support` is tied that way. incus-osd `cf98c0cf` adds `in_progress` and a status per part, `os_status` and `application_status`, to the update's state. They're in daily 202612202004 but in no stable release yet. Where a node reports `in_progress`, its going false after `last_check` moved ends the check, whatever the status says. The nightly meets it first, section 10.2. A test with each status, one with `gpu-support` not offered for the running release, and one of a node that reports `in_progress`.
- **A resume after a check that finished and staged nothing can check again,** and a second `virga incusos update` of a real cluster that is up to date says so. The check step counts that check done and its wait gives up at once, so a resume skips the check and fails again, and the second run is refused with the `--stage-only` hint it just followed. A test of each.
- **Each member's roll checks that the member runs the target before the next member is evacuated,** and the roll stops at the first one that doesn't. Only the postcondition `every member runs <release>` catches it now, once every member has rebooted, section 6.2. A member boots another release when IncusOS's own check stages a newer stable release mid-roll, since a real node checks every 6 hours by default and Virga changes no update settings, or when someone picks the older image at the boot menu. A decide test whose member boots the release it ran before its reboot, and one whose member boots a newer one, each stopping before the next member's evacuation.
- **The boot comparison allows for a step of the host's clock and a suspended workstation,** whose time a virtual machine's uptime doesn't count. A false "booted again" skips evacuate, reboot and restore together, so a resumed `virga incusos reboot` could end done without a reboot. A test with a clock that steps.
- **`virga operation wait` says where a detached process's output went** once its process is gone, `detached.stderr` of the first run's directory, section 5.6. A test of a detached process that dies.

A repository's own modules and builds first reach the layer keys here, and these fixes come with them:

- **Keying a chain runs `go list` once,** not once per layer, so `platform`'s key costs one run of the go tool and not four. Data without a topology is refused instead of dereferenced.
- **The hashing of a `go.work` workspace matches the build's.** `go list` honours one, so a binary run inside a workspace counts as in its source and hashes every module of it as local.
- **A vendored module is hashed** by the sum `go.sum` has for it. `go list` gives no sum for a module in `vendor/`, so a repository that vendors fails to key its layers.
- **A snapshot of a layer the setup no longer declares is stale,** and prune deletes it. It is judged as a named layer now, current while the layer below it is, and prune keeps it.
- **The hasher's untested paths get tests:** a `go list` failure that names the root, a module replaced by a directory, and a process started in a subdirectory of its source. Its `go list -m` gets a timeout, since a go tool that hangs would hang every command that keys a layer.
- **`c.Snapshot` drops the older keys of its name.** Each edit of a test package that takes one leaves another snapshot of every machine, and prune keeps them while the layer below is current, so `virga test` on a lasting environment piles them up. It deletes the snapshots and manifests of its name and layer below whose key isn't the new one. `TestLayers`' `named` step takes two keys and finds one.
- **A named layer is taken only on a layer the setup builds.** `c.Snapshot` takes one on a named layer, and `harness.Start` then refuses to start from it, saying the binary knows no such layer. `c.Snapshot` refuses first and says why, in a test.
- **`Diff` of a named layer `virga env snapshot create` took** lists every package of a test's as new, since the first has no code in its key. It says so in place of the list, in a test.

`virga test` and real topologies put people's own shells, remotes and keys in front of Virga, and these fixes come with them:

- **`virga env shell` holds its signals for its configuration's whole life.** It holds them only once the configuration is written and stops before it is removed, so a second Ctrl-C or a SIGHUP in between leaves the key directory behind. The child also starts when the run was interrupted while the configuration was written. A test interrupts it at each point.
- **`virga env shell`'s help says `virga env continue` runs outside it.** A `virga` started inside finds no `virga` remote, since the configuration has only the environment's.
- **A target named `local` is refused with exit code 2,** not 1, since nothing changed. The Incus client keeps the name for itself. A test runs an external command on a remote of that name.
- **A command gets a client key it can use.** The configuration links the file the key was read from, so a remote whose key has a password gives the command a key that asks for it. A test with a password-protected key.
- **`harness/probe` builds for darwin.** Its process stops on `SIGPWR`, which only Linux has, and this phase's cross-build adds darwin.
- **Two first creates without `--pool` don't race on the pool.** Both create it, and the loser exits 1. A test runs two at once.

**Proven by:**
- A `virga/` directory in a second repository builds through the launcher and passes its scenario.
- An edit in that repository's own module makes the layer it builds stale and names the package.
- A node installs from a raw image that `media` built.

**Settles:** whether the launcher's rebuild check reuses the layer keys' hashing or Go's own build cache, section 7.1. Where a real bootstrap's record and kept state go once the cluster it formed is named by its fingerprint, section 5.6. Which directory a command spec's path resolves against, for its key and its run, section 7.1. It is the working directory, so a `virga` started in another fails the key.

### Phase 8: system tests in CI

**Delivers:** the two workflow files of section 10.2, which share one recipe and provide what the section names. Test release is started by hand and tests the newest stable release or the version given, a daily build included. Nightly tests the newest build on upstream's `daily` channel and skips one that has passed. A choice of the channel the newest release comes from, `VIRGA_CHANNEL` for a test run, and the pair a test that needs two releases takes. The store also keeps, for each release, the index in which it was the newest on its channel, section 5.3. The runs wait for one another, delete the environments an earlier run left and keep a failed run's logs and summary. A run that passes deletes its channel's older releases from the store. AGENTS.md says how to start a run.

These fixes come with it:

- **Fetching a release keeps its stored index.** `release.Store.Ensure` overwrites a release's stored index with upstream's whenever upstream lists the release, so an older release can't be offered once upstream has moved on, section 5.3. A store test whose upstream index lists a newer stable release.
- **An environment's release follows an update.** `user.virga.release` stays the release the environment was installed from, so `virga env reinstall` would install that one in a cluster that runs another. A test reinstalls a node after an update and finds it on the release the others run.
- **`just check` fails on a govulncheck finding.** `test/lint/govulncheck.sh` runs it with `|| true`, so a finding passes the check, and Virga reaches every real cluster over `net/http`. A test of the script with a finding.

**Proven by:**
- A run started for `main` passes on the runner on the newest stable release. One given a daily build's version tests that build.
- A build that upstream has pruned is still tested from the store. A store test against an index that no longer lists the build.
- A rerun of a failed nightly, once a newer daily is out, updates to that build.
- The nightly, started by hand, runs the tests on the newest daily build, and each environment's release is that build or the newest stable release older than it.
- The scheduled run after a nightly that passed skips, and the next one runs once upstream lists a newer daily.
- A run started while another runs waits for it, then runs.
- A run cancelled midway leaves an environment, and the next run unlocks and deletes it before its tests.
- A run of a branch with a test made to fail ends red, and its artifact has the test's output, the run's log and the summary.
- `VIRGA_CHANNEL` picks a channel's newest release, and a release's pair is the newest stable one older than it. A test on an index whose newest stable release is newer than its newest daily.
- A nightly that passes leaves one daily build in the store, and a Test release that passes leaves the two stable releases it ran on. A run that fails deletes nothing.

**Settles:**
- Whether Virga needs more of the job's environment than section 10.2 names.
- Which `VIRGA_SECUREBOOT` the firmware the daemon's Incus ships with takes, section 5.2.
- How long `just system` takes on the runner.
- Whether a daily build installs under the pin as a stable release does, section 5.3.

### Phase 9: your configuration bootstraps

The seam and linstor's bootstrap part together, because in this configuration tofu creates the LINSTOR controller in the middle of bootstrap.

**Delivers:** the staged copy, the seam manifest, the environment written from the machines' facts, the override file. The linstor module's observer, checks, seed and its parts in bootstrap and join. The hook through which your module brings the controller by applying your code.

**Proven by:** the configuration bootstraps on a virtual cluster of its own topology.

### Phase 10: LINSTOR's update and power parts

**Delivers:** linstor's parts in update, reboot, poweroff and poweron, its controller named as infrastructure among them, and `virga linstor upgrade-controller`. Until then a poweroff of a cluster with LINSTOR stops the controller as an app, and its note names it among the apps it stops. `virga incusos update` and `reboot` refuse a cluster whose nodes run `incus-linstor` until then, and name the linstor module, since nothing waits for `Synced` between members, section 6.2.

linstor's parts in the update meet two things the update does, section 6.2:

- **The members behind stage on their own** once the first member's Incus is updated, so a `BeforeCheck` hook runs for members whose check is then done already. linstor's unpins `incus-linstor`, checks it and pins it again, and has to work for a member that has staged already. The update scenario on this topology.
- **The wait after a reboot passes while the cluster may still count the member offline** for a heartbeat, so an `AfterReboot` step that goes through the cluster meets a 503. linstor's is the first such step, so there the wait `<member> is ready and back in the cluster` proves that the cluster reaches the member. A decide test of the wait, and the update scenario on this topology.

A layer's build goes through the scenario's bindings, so a configuration whose `poweroff` and `poweron` are bound to its own scripts runs them in its layers' builds too, and a layer's key takes the hash of each command bound. Until then a layer is built by its intents' own specs, section 5.7.

The configuration's scripts are the first external commands that do real work, and these fixes come with them:

- **A command that exits 0 and leaves a child holding its stdout** fails on the 10-second wait and skips the postconditions. Its output ends with its exit. A test with a script that starts a background child.
- **A configuration directory that can't be removed fails the run** after an exit code 2 too, since a key may be left there. A test with a directory that can't be removed.
- **A refusal has a reason** when stderr's last line is blank, its last line that isn't. A test.
- **A command that ignores SIGTERM is killed 10 seconds after an interrupt,** and a test with the grace shortened shows it.
- **One failed read doesn't end a person's wait.** It reads `user.virga.continue` again until the test's context ends. A test whose read fails once.

**Proven by:** the scenarios of phases 4 and 6 on this topology. The configuration's own scripts are bound as external commands first and the module second, and compared until they agree.

### Phase 11: OVN

**Delivers:** the ovn module's observer, checks, seed and parts, its centrals named as infrastructure among them. Until then a poweroff of a cluster with OVN stops the centrals as apps.

**Proven by:** its checks hold on the bootstrapped configuration and through a member's reboot.

### Phase 12: node loss on your configuration

**Delivers:** every module's part in remove, placement edits, and your own state module, which cleans the tofu state after the removal.

With them come these fixes to the removal:

- **The note on an untried fallback listener is exact.** The incusos node says which of its listeners were tried. In a cluster where the others' listeners have fixed ports and the lost member's a random one, the member is tried only on the others' ports and no note says its own wasn't. The note and the gate are the only guards before a forced removal. A decide test on a model with mixed ports.
- **A module's connection reaches a member that answers.** `Target.Cluster` tries the remote's addresses in order, so a module read after the core waits out a stalled first address, about 5 seconds each on a real cluster. A test whose first address hangs.
- **A failed read of the storage drivers leaves the rest of the cluster part.** `GET /1.0` for `storage_supported_drivers` empties the part when it fails. Every pool then counts as local, and the volumes are noted as unread. A test with a server read that fails.
- **The repoint leaves a system-wide remote alone and says so.** The client's save drops a remote from the global configuration, while the step says it repointed it. A test with a global remote.
- **The removal's notes agree when a volume list failed.** They say the removal deletes none, then that some may be missing. A test with a failed list.
- **The majority gate counts an `Evacuated` voter that answers.** It counts only `Online` voters, so a live evacuated one counts as missing, which errs safe. A decide test.
- **`virga env start` refuses before the power-on when a lost node is still a member.** The environment knows its lost nodes, and the observation its gates wait on shows which of them are members. Waiting out poweron's 15 minutes for one tells the person nothing new, and leaves an unfinished poweron that `virga operation abandon` has to clear before `virga cluster remove` can run, section 5.8. The start refuses once that observation shows a lost member, with exit code 1 since its machines are started, and names `virga cluster remove <node> --env <env>`. A second `virga env start` then runs the poweron. Its help says the same. A test with a lost member: the start refuses at its first observation of the cluster, leaves no unfinished operation, and starts once the member is removed.
- **The model marks what it lacks for an instance on a member that can't be reached.** Incus lists it without its config, section 6.3, so its `cluster.evacuate` and boot priorities are empty. Nothing reads them for such an instance yet, and a module's removal part that does would take the empty value for a default. A decide test on a recorded model with a dead member reads the mark.
- **A layer keeps the list of lost nodes,** so a test can take one with a node lost, section 5.7, and the node-loss scenario can start from it. The manifest holds the list as it holds what modules keep, and a restore sets it. `TestLoseANode` takes a layer before the reinstall and restores it.

**Proven by:** the node-loss scenario from DESIGN.md: the controller's member is lost, removed, the controller and a central are moved in the placement, the configuration is applied, and the data is intact.

## 15. Appendix

### 15.1 The reference machine

The reference topology's virtual node, in one place. Every value is from the sections named.

| | Value | Section |
|---|---|---|
| CPUs, memory | 2, 4 GiB, both provisional | 8.1 |
| root disk | 50 GiB, IncusOS's minimum | 8.1 |
| data drive | one, 4 GiB, provisional | 8.1 |
| firmware | UEFI, `security.secureboot` as the host needs it, `false` by default | 5.2 |
| TPM | swtpm, through Incus's `tpm` device | 5.2 |
| network | one NIC on the test LAN, MTU 9000, a pinned MAC, a static address | 5.2, 8.1 |
| install medium | the release's ISO and a `SEED_DATA` seed ISO | 5.4 |
| release | the newest on `stable`, pinned by the `virga-pinned` channel | 5.3 |
| applications | `incus` | 5.4 |
| ready when | its IncusOS API reports `system_is_ready` and its applications are at the pinned release | 5.4 |

### 15.2 Assumptions about upstream

Behaviour Virga relies on that upstream doesn't document. Each has a check that fails loudly when it stops holding.

| Assumption | Where upstream | How Virga notices |
|---|---|---|
| A node whose channel no release carries is offered only its own release. | `checkRelease` in `incus-osd/internal/providers/provider_images.go` | The version check after a node's first boot, section 5.3. |
| A member whose Incus waits for the others to update still answers an IncusOS API request that another member forwards. Not seen yet: from 202612151427, Incus 7.7, to 202612192303, Incus 7.8, the members behind caught up within 28 seconds and the member ahead answered at its own address, and while its Incus restarted the others answered 500 for it, section 14. | the startup check in `cmd/incusd/daemon.go`, which admits the `cluster` protocol | The update's staging wait fails on its first member after 30 minutes, section 6.2. |
| A check's last status is `OS update check completed` or `<os> has been updated to version <version>`, and one that failed has a status that starts with `Failed to`, apart from an application's failures that the check goes on from. | `internal/update/update.go` in incus-osd at `f64ffc4` | A stage wait runs to its 30 minutes with the check's status in its report, section 6.2. |
| Incus answers a change of a member's state with 503 while it can't reach the member yet, as after its reboot, and accepts it once a heartbeat reaches the member. Held on Incus 7.8, section 14. | `cluster.ResolveTarget` in Incus at 7.8.0 | The restore after a reboot fails on the answer, section 6.2. |
| An application with no reload of its own, `incus-linstor`, starts its new version only at the next boot. | `common.Update` in `incus-osd/internal/applications/app_common.go` | linstor's wait for `StagedMatchesController` before a reboot, section 6.4. |
| An Incus that has lost the database's quorum, or is shutting down, still serves the IncusOS API, so the last member of a power-off can be asked. Seen on Incus 7.7 and 7.8, section 14. | the shutdown check in `cmd/incusd/daemon.go`, which lets the `os` API through | The last member's power-off step fails with no route to the node, section 6.3. |
| Incus sets an instance's `last_used_at` only when it starts it. | `recordLastState` in `internal/server/instance/drivers/driver_common.go` at 7.8.0 | A power-on leaves the apps of its list stopped as started since the power-off, section 6.3, and `TestLayers`' `start` step fails on the probe. It held on releases 202612151427 and 202612192303, section 14. |
| A stable release's install ISO boots from a CD-ROM. 202612182214's doesn't, on any machine, lxc/incus-os#1588: it stops after `IncusOS is starting...`, while its raw image attached as a disk boots. 202612192303 has the fix. The system tests pass over 202612182214, section 10.2, until upstream lists a stable release after 202612192303. | the release's install image | Install step 3 fails after 5 minutes without the agent, section 5.4. |

### 15.3 Where this departs from DESIGN.md

| DESIGN.md says | SPEC.md says | Why |
|---|---|---|
| A node's install medium is a copy of the raw image with its seed written in (A.2). | One shared install ISO and a seed ISO per node (5.4). | IncusOS reads a seed from a `SEED_DATA` device, so the engine needs no host path and no image copy per node. The raw image is built for USB sticks only. |
| Pinning the image version pins the environment (A.2). | The pin is an update channel no release carries, with a release store and a mirror on the test LAN (5.3). | IncusOS always installs the newest applications on its channel, whatever the image's version. |
| Read `index.json` (A.2). | Read `index.sjson`, the signed index. | It's the one nodes verify, and the mirror must serve it unchanged. |
| An OS update stages, orders, evacuates and reboots. | Staging is a phase of its own that already updates and restarts Incus, then the members roll (6.2). | An update check applies application updates at once. Only the OS waits for the reboot. |
| The plan is printed before anything changes. | A dry run, a run on a real cluster, a resume and a detached run list the plan first. A first run on an environment prints each entry as it ends instead (7.4). | The listing is what a confirmation is given on, and an environment asks for none. Its lines as each entry ends say the same, and output stays quiet. |
| A plan has gates and steps. | It also has waits, postconditions and notes, and hooks can constrain the order among members (5.6). | The update needs a condition to hold again before each reboot, and LINSTOR decides which member reboots when. |
| Storage pools are in the platform layer. | A member's local pools come with its join, so they are in `clustered`. `platform` holds LINSTOR, OVN and your infrastructure code (6.3). | Incus asks a joining member for its value of every pool's member-specific keys, so the pools exist before the joins. |
| A node is ready when its journal says `System is ready` (A.7). | Ready is `system_is_ready` on its IncusOS API, reached by one of three routes (5.4, 6.2). | Real nodes have no agent to read a journal through. incus-osd has no network listener of its own, so the API comes through Incus or the fallback listener. |
| A whole-cluster stop is the engine's (A.8). | It is the cluster module's `poweroff` and `poweron`, which `virga env stop` and `start` run through `op.Power`, an interface the engine defines and the module implements (6.3). | One procedure for real and virtual clusters, exercised by every layer build. |
| Stop every member in one call with a 300 s timeout, and force the ones still running (A.8). | Each member is powered off through its own IncusOS API, one after the other with the database leader last, within 15 minutes each. Machines still running after the power-off are stopped through the host (5.8, 6.3). | Only the IncusOS API reaches a real member, and stopping every member at once makes some database role handovers fail, as A.8 says. |
| Restart a member's stuck Incus with `systemctl restart incus`, through the agent (A.8). | `POST /1.0/applications/incus/:restart` on its IncusOS API, for a member that isn't `Online` and whose journal has the line (6.3). | Operations never use the agent (7.2), and the same remedy works on hardware. |
| A plan and its safety gates are pure functions of the model (Decide). | A gate may also read which steps an earlier run of its operation began, from the record's log (5.6). | A resume of a power-off finds members `Offline` that it powered off itself, and only the record says so. |
| `--format csv\|json\|table\|yaml\|compact` on every list and show (Incus's conventions). | A show prints `yaml` or `json`, `yaml` by default (9). | A show's document is nested and has no table form, and Incus's own show commands print YAML. |
| Exit codes are 0 done, 2 refused with nothing changed and 1 failed (Where Virga differs). | `virga operation wait` also exits 3 when its timeout passes with the operation still running (5.6, 9). | A script that waits in pieces loops on 3, and `wait && next` can't take a timeout for done. |
| A lost member is offline, and nothing answers at :8443 (Decide is where the knowledge lives). | It is `Offline` or in a maintenance status, and nothing answers for it at its address or on its IncusOS API by any route, its fallback listener included (6.3). | Incus reports a maintenance status before it looks at the heartbeat, so a member that dies evacuated keeps it. A node whose Incus died while IncusOS runs answers only on its fallback listener, and restarting its Incus may save it. |
| By hand, the test pauses and opens a shell (Operations observe, decide, then act). | The test prints the plan as a runbook and waits for `virga env continue`, and `virga env shell` opens the shell (10.1). | A test under `go test` has no terminal of its own, and a person and an agent end the pause the same way. |
| A scenario keeps the cluster as a named layer once its lost node is removed, `c.Snapshot(t, "node-1-lost")` (Tests are plain Go). | No layer is taken while a node is lost, so the node is reinstalled first (5.7). | A layer doesn't keep the list of lost nodes, and its restore would start the dead node's machine from its disk as the kill left it. Phase 12 keeps the list in the layer. |
