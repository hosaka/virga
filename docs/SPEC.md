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
