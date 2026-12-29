# Virga specification

Virga is one tool that runs the routine operations on a cluster of [Incus](https://github.com/lxc/incus) and [IncusOS](https://github.com/lxc/incus-os), and that tests them on a virtual copy of the cluster. The name is a word for rain that evaporates before it reaches the ground. In the same way, your changes fall on a virtual cluster before they reach production or real hardware.

This document is an overview. It says what Virga is, what it is not, what it needs and how its parts work together. It gives no reasons for a decision, no records of tests and no procedures. [Where to read more](#where-to-read-more) lists the documents that have them.

Virga rests on three ideas:

- An operation observes the cluster, decides a plan, and only then acts. If you name a real cluster, the operation runs on it. If you name none, the same code runs on a virtual cluster.
- An operation is part of a Go module. Virga brings the modules for the basics: bootstrap, join, the removal of a lost node, updates of the operating system, LINSTOR storage and OVN networks. You write the modules for your setup in the same way, and anyone can use a module again.
- The virtual cluster is real IncusOS in virtual machines. Virga builds it in layers and keeps each layer as a snapshot. So a test starts from the lowest layer that it needs, and a run of the real procedure costs little time.

Two words come back in every part of this document. A node is a machine. A member is a node that Incus counts in the cluster.

## Goals

Virga has six goals:

- Run the routine operations of a cluster safely. These are bootstrap, join, the removal of a lost node, updates of the operating system, power off, power on and status. An operation has gates, which are conditions that must hold for the operation to be safe. It evaluates every gate before its first step, and it shows its plan before it changes a real cluster.
- Test those operations on a virtual copy of the cluster. One description of the cluster serves the tests and production.
- Find the bugs that manual steps hide. Examples are a configuration that expects one member to found the cluster, a join under the wrong member name, a certificate that a failed join left trusted, the old pool on the drive of a rebuilt node, and a LINSTOR controller that is newer than its satellites.
- Stay extensible in plain Go. The modules of Virga use the module interface and nothing else, and your modules sit next to them.
- Keep your infrastructure code the code that production runs. Virga gives the code its inputs in one explicit way, the seam, and never instruments it.
- Serve people and agents with one command line that explains itself and never hangs on a question.

## Non-goals

Virga leaves these things out:

- Hardware. Examples are the firmware of a GPU, a UPS that stops answering on USB, and the quirks of NVMe drives. Virga tests what you configure and how you operate it, not what the machine does.
- A task runner. Linting, the encryption of secrets and scaffolding work on the repository and not on the cluster, so they do not fit a module interface that observes, decides and acts on a cluster. You also plan and apply your code on a real cluster yourself. Virga applies it to a virtual cluster only.
- What runs on the cluster. Apps and their configuration stay in your infrastructure code.
- Backups and restores of your data. They are too specific to each setup, so they are your modules. The tests that you write with Virga make sure that their outcome is right.
- Tests of Incus or IncusOS themselves. Both have their own test suites.
- A daemon. Virga is a library with one binary on top. A service on the library can come later.

## Requirements

To run operations on a real cluster, Virga needs little. The machine that it runs on must reach the cluster and have an Incus remote for it. Virga runs on Linux and macOS, on x86_64 and aarch64. A repository with a `virga/` directory also needs a Go toolchain, [The adapter](superpowers/specs/2026-12-29-adapter-design.md).

A virtual cluster needs more of its host:

| The host needs | Why |
|---|---|
| Linux on x86_64 | Nobody tested a virtual cluster on aarch64 yet. |
| `/dev/kvm`, readable and writable | The nodes are KVM virtual machines. |
| An Incus daemon with the QEMU driver and UEFI firmware, under an Incus remote with the name `virga` | The daemon runs the machines. [The substrate](superpowers/specs/2026-12-29-substrate-design.md) says why the remote has that name. |
| Firmware that reports a Secure Boot state | IncusOS does not boot without one. The value of `security.secureboot` that gives a state depends on the host, [The substrate](superpowers/specs/2026-12-29-substrate-design.md). |
| swtpm | Incus starts it for the TPM of each machine, and IncusOS requires a TPM. |
| A btrfs storage pool on that server. It is a pool that exists already and that you give to Virga, or a loop-backed pool that Virga creates. | A layer is a snapshot of every machine at the same moment. [The substrate](superpowers/specs/2026-12-29-substrate-design.md) has the other storage drivers. |
| Memory for the topology, 4 GiB for each node by default | The reference topology has three nodes and takes about 12 GiB. |
| A connection from each node to the host, on the address of the bridge and on a port that Virga picks | The mirror, which is the part of Virga that serves a release to the nodes, listens there, [Releases](superpowers/specs/2026-12-29-incusos-releases-design.md). |
| For a repository whose tofu code Virga applies: `git` and `tofu` | Virga builds its copy of the repository from the list that git gives, [Working with your HCL](superpowers/specs/2026-12-29-seam-design.md), and tofu runs on the copy, [tofu](superpowers/specs/2026-12-29-module-tofu-design.md). |
| Disk for the release store, about 4.3 GB for each release | The store holds the files of the release and its install ISO, decompressed, [What Virga reads and writes](superpowers/specs/2026-12-29-files-design.md). |

### Incus and IncusOS

Virga supports these versions:

| Software | Supported |
|---|---|
| IncusOS | The releases on the `stable` channel that upstream still lists |
| Incus on the cluster | The version that the IncusOS release ships |
| Incus on the host of a virtual cluster | 7.0 or newer |
| The Incus Go client that Virga builds against | `github.com/lxc/incus/v7` |

Virga does not support a cluster that runs Incus on another operating system, because the modules of Virga reach each node through the IncusOS API.

## How the parts work together

### Operations

An operation observes the cluster, decides a plan, and only then acts. The observation gives a model, which is the typed state of one cluster at one moment. The model has a core that the engine owns and one part for each loaded module. A check is a Go function that judges the model, `cluster.Healthy` for example. Operations decide from the model, checks judge it, and `virga status` prints it.

A plan has four kinds of entry:

| Entry | What it is | When it runs |
|---|---|---|
| Gate | A named condition on the model that must hold for the operation to be safe | All gates run before any step. |
| Step | One change: what it says, how to do it, and how to tell that it is done | In the order of the plan |
| Wait | A check that must hold within a deadline | In the order of the plan, before the entry after it |
| Postcondition | A check that says that the operation worked | All postconditions run after the last step, within a deadline. |

Virga evaluates every gate of every module before anything changes, and it reports all the failures together. If a gate fails, Virga refuses the operation and changes nothing. If all gates pass, the operation writes a record before its first entry. A cluster has at most one unfinished operation, and `virga operation resume` continues an operation that stopped. Every gate runs again on the live cluster at a resume.

Read more in [The model and checks](superpowers/specs/2026-12-29-model-and-checks-design.md) and [Operations](superpowers/specs/2026-12-29-operations-design.md). [Logging and error reporting](superpowers/specs/2026-12-29-logging-and-errors-design.md) says what a run prints.

### Modules

A module is a Go package. It holds the part of the model that it observes, its checks, the operations that it owns, and its part in the operations of other modules. The module that owns an operation exports one hook interface for that operation. When another module implements the interface, it takes part, and the plan of the owner calls every loaded module that does.

Virga has five modules of its own, and they use this interface and nothing else:

| Module | What it does |
|---|---|
| `incusos` | It owns what happens to the operating system of a node: updates, reboots, the storage of the nodes and install media. |
| `cluster` | It owns the cluster as Incus sees it: forming it, joining and removing members, the remote of the client, and power off and power on. |
| `linstor` | It reads the LINSTOR of the cluster and judges it. It brings LINSTOR up during a bootstrap and a join, and it takes LINSTOR through an update of the operating system, a reboot of a member and a power-off. |
| `ovn` | It reads the OVN of the cluster and judges it. It takes OVN through a join, a reboot of a member, an update of the operating system, a power-off and a power-on. |
| `tofu` | It applies your infrastructure code to a virtual cluster, and it refuses a real cluster. |

Virga without a repository carries `incusos` and `cluster`. A repository adds the other modules that it needs, and its own. [The module interface](superpowers/specs/2026-12-29-module-interface-design.md) has the interface, and each module has a design: [incusos](superpowers/specs/2026-12-29-module-incusos-design.md), [cluster](superpowers/specs/2026-12-29-module-cluster-design.md), [linstor](superpowers/specs/2026-12-29-module-linstor-design.md), [ovn](superpowers/specs/2026-12-29-module-ovn-design.md) and [tofu](superpowers/specs/2026-12-29-module-tofu-design.md).

### The virtual cluster

A topology is the one description of a cluster: its nodes, their drives and what each node is for. Real hardware uses it with the real facts. For a virtual cluster, the engine keeps the names, the number of nodes, the layout of the drives and the roles, and it replaces the facts of the hardware with the facts of the virtual machines.

The substrate is the part of the engine that makes the machines of a virtual cluster. It builds them only on the Incus server behind the remote with the name `virga`, and it reaches that server only through the Incus API. Nothing else in the engine touches the host.

A release is one version of IncusOS, with the image of the operating system and every application that upstream publishes under that version. A virtual cluster runs exactly one release until a test updates it. Virga gives each virtual node an update channel of its own that no release carries, so the node gets the applications of its own release and finds no update. The release store keeps the releases in the cache directory, and the mirror serves them to the nodes.

Virga installs each node from two ISO images. One is the install image of the release, which all nodes share. The other is the seed image of the node. It holds the seeds of the node, which are the files that IncusOS reads its configuration from at the install.

Read more in [The topology](superpowers/specs/2026-12-29-topology-design.md), [The substrate](superpowers/specs/2026-12-29-substrate-design.md), [Releases](superpowers/specs/2026-12-29-incusos-releases-design.md) and [Installing IncusOS](superpowers/specs/2026-12-29-installing-incusos-design.md).

### Environments and layers

An environment is one virtual cluster: its machines, its network and its layers. It is an Incus project with the name `virga-<name>`, and it stays until `virga env delete <name>`. Virga keeps everything that it knows about an environment on that project, so no local file can disagree with what Incus holds. A test that fails leaves its environment as the failure left it.

A layer is the state of a whole virtual cluster at one point of its build. Virga keeps it as a snapshot of every machine and of every volume that is attached to a machine:

| Layer | What it holds |
|---|---|
| `empty` | The machines with their disks, their TPM and firmware state, and the test LAN |
| `installed` | IncusOS installed on every node, every node ready, and the release pinned |
| `clustered` | The cluster formed and every node joined. If the topology has a section for LINSTOR, the layer holds LINSTOR too. |
| `platform` | OVN if the cluster uses it, and then your infrastructure code |
| A named layer | What a test left, under the name that the test gave |

The key of a layer is a hash of the key of the layer below, the data of the layer and the code that builds it. If the key of a layer does not match, Virga does not restore the layer, and it uses no layer again silently. An edit to the code that builds a layer makes that layer and every layer above it stale.

Read more in [Environments](superpowers/specs/2026-12-29-environments-design.md) and [Layers and the cache](superpowers/specs/2026-12-29-layers-design.md).

### Your repository

The adapter is a Go module in a `virga/` directory next to your infrastructure code. It is the only code that knows that your repository exists. It lists the modules, and it holds the topology, the layers, your own modules and your scenarios. `virga init` creates the directory.

The installed `virga` command is a launcher. It looks for a `virga/` directory in the working directory or in a parent, as git looks for `.git`. If it finds one, it builds the directory and runs the build, so the help lists exactly the operations of your setup. The build uses the version of Virga that `virga/go.mod` names, so an old checkout runs the Virga that it was written for. If the launcher finds no `virga/` directory, it is Virga itself, with the modules `incusos` and `cluster` and the reference topology.

Virga does not instrument your infrastructure code. It feeds it. Every input to tofu is one of three kinds, and each kind has exactly one way into a test:

- Structure is the modules and the wiring of the root. Virga copies it as it is, and a test never edits it.
- Placement says which member runs what. A test edits it as data in the copy.
- Environment is the drives, MAC addresses, addresses, seeds, outside endpoints and secrets. Virga writes it for each run from the facts of the virtual machines, and it never copies your real environment files.

This is the seam. The copy is the staged copy of your repository. Virga builds it from the files that git tracks and the files that git does not ignore, with the changes that you did not commit yet. The `tofu` module runs `tofu` on the staged copy and keeps the state of tofu with the environment.

Read more in [The adapter](superpowers/specs/2026-12-29-adapter-design.md) and [Working with your HCL](superpowers/specs/2026-12-29-seam-design.md).

### Tests

A scenario is a Go test in the `virga/` directory, and `virga test` runs the scenarios. The steps of a scenario are subtests. A step that fails leaves the environment as it was, so that you can look at it. A scenario asks for an operation by its intent, and a binding says who carries the operation out: the operation as its module declares it, an external command of yours, or you by hand.

The package `harness` gives a scenario its tools. A fault is something that the engine does to a virtual cluster and that an operator never does on purpose, such as the kill of a node. A probe is a small workload that proves that data survived. Faults and the package `harness` accept an environment and never a real cluster, so a test cannot kill a node in production.

Virga has three kinds of test for itself. Unit tests run the checks and the decisions of an operation on recorded models, with no cluster. System tests run the engine and the modules on a virtual cluster of the reference topology. An example under `examples/` is a complete small repository, and its scenarios stage and apply the code of that repository.

Read more in [The harness](superpowers/specs/2026-12-29-harness-design.md), [Faults](superpowers/specs/2026-12-29-faults-design.md) and [Virga's own tests](superpowers/specs/2026-12-29-own-tests-design.md). [How Virga is tested](TESTING.md) says how to run the tests.

### Real clusters

Nothing touches a real cluster unless `--cluster <remote>` names it. The remote is one that the Incus client has already. Only bootstrap, which forms a cluster, takes the name of a remote that the client does not have yet. Virga never uses the default remote of the client, because a default that points at production turns a slip into a change on production. No environment variable selects a real cluster either.

An operation that changes a real cluster shows its plan first. The header of the plan names the cluster, and the operation then needs `--yes` or the word `yes` typed at a terminal. Commands that only read need neither. Virga uses the client certificate of the remote, so it gets the access that the operator has already and no more.

Read more in [Real clusters](superpowers/specs/2026-12-29-real-clusters-design.md).

### The command line

People and agents use the same command line. It follows the conventions of the Incus command line, and every command explains itself in its help. A module is a noun, and its operations and checks are its verbs. These are the main commands:

| Command | What it does |
|---|---|
| `virga status` | It prints the state of the cluster, the part of each loaded module and its checks. |
| `virga <module> <operation>` | It runs an operation, for example `virga cluster remove node-1` or `virga incusos update`. |
| `virga <module> <check>` | It observes one time and prints whether the check holds, for example `virga linstor synced`. |
| `virga env` | Its subcommands work on virtual clusters, and those of `virga env snapshot` work on the layers of an environment. |
| `virga release` | Its subcommands work on the release store. |
| `virga operation` | Its subcommands work on operation records. Two of them resume or abandon an operation that stopped. |
| `virga test` | It runs the scenarios in `virga/`. |
| `virga init` | It creates a `virga/` directory with one scenario that passes. |

Read more in [Command line interface](superpowers/specs/2026-12-29-cli-design.md).

## Where to read more

| Document | What it holds |
|---|---|
| [`README.md`](../README.md) | How to install Virga and take the first steps |
| [`docs/TESTING.md`](TESTING.md) | How to run and write the tests of Virga, and how to set up a runner |
| [`docs/ROADMAP.md`](ROADMAP.md) | Each phase with its state, the further work, the limitations, and what the tests covered on real hardware |
| [`docs/UPSTREAM.md`](UPSTREAM.md) | What Virga relies on in Incus, IncusOS and other upstream projects without a promise in their documentation |
| `docs/superpowers/specs/` | The designs, each a dated file |
| `docs/superpowers/plans/` | The plans, each of which implements a design |

The designs have three kinds:

- A design by subject holds the state of one part of Virga on 2026-12-29. On that day this specification was split into designs. The sections above link to most of them. [Packages](superpowers/specs/2026-12-29-packages-design.md), [What Virga reads and writes](superpowers/specs/2026-12-29-files-design.md) and [Toolchain](superpowers/specs/2026-12-29-toolchain-design.md) are three more.
- A design of a phase says what the phase delivers and how its proof went. `docs/ROADMAP.md` links to each one.
- A later design describes one change, and it names the earlier designs that it changes.

[Virga design](superpowers/specs/2026-12-18-virga-design.md) is the first design, which Virga grew from. It is background only. Where it differs from a later design, the later design is right, and [Where this departs from DESIGN.md](superpowers/specs/2026-12-18-virga-design.md#where-this-departs-from-design-md) lists the differences.
