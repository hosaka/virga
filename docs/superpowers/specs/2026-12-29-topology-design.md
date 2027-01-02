# The topology

This design holds the state on 2026-12-29, the day `docs/SPEC.md` was split, with the changes of all phases up to then, of [phase 12a](2026-12-29-phase-12-a-running-cluster-design.md#phase-12a-a-pool-differs-from-node-to-node) and of [phase 12d](2026-12-29-phase-12-a-running-cluster-design.md#phase-12d-virga-starts-from-a-running-cluster).

A topology is the one description of a cluster: its nodes, their drives and what each node is for. It is used three ways.

| Where | What it does there |
|---|---|
| real hardware | feeds install media, bootstrap and join with the real facts |
| a virtual cluster | the engine keeps the names, the node count, the drive layout and the roles, and replaces the hardware facts with the VMs' |
| the seam | those VM facts become the environment files of your infrastructure code, [Working with your HCL](2026-12-29-seam-design.md) |

Hardware facts are MACs, addresses, drive ids and sizes. Because test and production come from one description, a test can't quietly run three nodes where production has four.

## Where it comes from

The topology is a Go struct that round-trips YAML, and the struct is the contract.

- **With an adapter,** `virga/main.go` embeds `virga/topology.yaml` and parses it with `virga.Topology`, or builds the topology in Go from the node list your infrastructure code already has, so nothing is written twice.
- **From a running cluster,** `virga init --cluster <remote>` writes that file: the nodes, their drives, the pools and each node's `hardware`, [Phase 12d](2026-12-29-phase-12-a-running-cluster-design.md#phase-12d-virga-starts-from-a-running-cluster).
- **A mistake in that file** ends every command of the directory with exit code 2 and one line on stderr, `Error: <path>: topology: <reason>`. YAML that doesn't read as a topology is named by its line alone, since the YAML library's own words can quote a value of a node's `hardware`. `topology.MustParse` panics instead, for a topology written into a test.
- **Virga's reference topology** is such a file too, embedded in the `virga` command and used where it finds no adapter.

YAML because IncusOS's seed types, which a topology embeds, carry YAML tags, and because the engine writes a topology as well as reads it: onto the environment's project and in `virga env show`. Another file format later is a second reader of the same struct.

## The schema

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
    networks:              # the physical networks that the code creates
      - name: uplink
        parent: uplink     # the same device on every node
```

- **Every node is a full cluster member.** A role beyond that, where OVN's centrals run for one, belongs to the section of the module that needs it.
- **A module's settings are its own section under `modules`,** typed by the module, as its part of the model is. A section for a module the binary doesn't have is an error. [cluster](2026-12-29-module-cluster-design.md) has the cluster module's and [linstor](2026-12-29-module-linstor-design.md) the linstor module's.
- **A pool can differ from node to node,** on drives of one node and as a volume in IncusOS's own pool `local` on another, [cluster](2026-12-29-module-cluster-design.md#its-section-of-the-topology).
- **A topology whose nodes have an `address` describes real hardware.** Every node has one or none does. It is an IP address or a host name, with Incus's port 8443 unless it gives another, `10.0.0.11` for one, and the founder's becomes its `cluster.https_address`. A prefix length, unbalanced brackets, an empty port and port 0 are refused, and so are two nodes at the same address and port. A virtual cluster made from the same topology ignores them.
- **`hardware` holds IncusOS's own seed types and only `virga incusos media` reads it,** [incusos](2026-12-29-module-incusos-design.md): `install`, `network`, `update`, `provider`, `services` and `applications`. A node has its own because nodes differ in them. `services` can hold OVN settings that name the node, and an application such as `gpu-support` belongs to the node that has the GPU.
- **It may hold secrets,** a WireGuard key for one, and stays out of everything else Virga writes, [The model and checks](2026-12-29-model-and-checks-design.md). The file is in your repository all the same, and a build that embeds it holds it too, [What Virga reads and writes](2026-12-29-files-design.md).
- **A secret that `virga init --cluster` left out has the fixed value `left-out-by-virga-init`** in its field, with a comment beside it. A topology with that value loads as any other, so `virga status` and a test run with it. Only `virga incusos media` refuses a node that has one, [incusos](2026-12-29-module-incusos-design.md).
- **A virtual node's seeds** are always generated by the engine, with one NIC that carries every role. Its interface is `uplink`, or has the name that a module gives, as the cluster module does with the parent of its `networks`, [Installing IncusOS](2026-12-29-installing-incusos-design.md#the-seeds).
- **A `physical` network has its name and its parent in the cluster module's section,** [cluster](2026-12-29-module-cluster-design.md#the-networks-of-the-section). The parent is a name of the node's `hardware.network`, and `virga incusos media` refuses a node whose `hardware.network` lacks it.
- **The data drive is there on purpose.** Bootstrap creates a ZFS pool on it through the IncusOS storage API, so the gate that refuses to wipe a drive in use runs against a drive that really holds a pool, and a rebuilt node meets its old pool. LINSTOR takes one more drive on each node, as `examples/cluster-linstor` has it: one for local storage, one for LINSTOR.

## Virtual machine sizes

| Setting | Default | Why |
|---|---|---|
| `cpu` | 2 | provisional |
| `memory` | 4GiB | provisional. It is the minimum upstream documents for IncusOS and what its own tests use. [Virga design](2026-12-18-virga-design.md) measured 1.1 to 1.8 GiB in use on a node with LINSTOR and OVN. Phase 1 installed a node with only `incus` at three sizes, release 202612151427, and read `free -m` once it was ready: at 4GiB 3845 MiB total, 509 used, 3336 available. At 3GiB 2837, 513 and 2324. At 2GiB 1832, 405 and 1427. Every size installed and came up ready. The default stays at 4GiB until lowering it is decided with these numbers. |
| `root` | 50GiB | fixed. IncusOS refuses to install on a smaller disk. |
| a data drive | 4GiB | provisional. Phase 3's `TestBootstrap` created each node's pool `data` and its volume `incus` on it, release 202612151427. Phase 5's probe, a container from a 10 MB image and a custom volume with a marker, fits in it. Its size waits for the first phase that stores real data. |

The provisional defaults are settled by measurement in the roadmap phase that first uses them, and this table is updated then. Disks are thin on the pools Virga accepts, so a size is a ceiling and not a cost.

## Addresses in a virtual cluster

The engine assigns a virtual cluster's addresses. Each environment gets a free /24 on the host and its nodes get addresses in topology order, so two environments from one topology run side by side. The bridge is `.1`, nodes are static from `.11` up, and the bridge's `ipv4.dhcp.ranges` is `.129` to `.254`, so no lease can land on a node's address. Up to 90 nodes leave `.101` to `.128` free for what your code gives an address, as `examples/cluster-linstor` gives its LINSTOR controller `.101`. Two creates in the same instant can find the same /24 free. Incus then refuses the second bridge, and that create takes the next free /24. A bridge that is being deleted leaves its /24 free shortly before its `dnsmasq` gives up the address. A create in between finds the address in use, waits and tries the same /24 again, for a few seconds. The subnet is stored on the project with the rest of the environment's state.

## What stays out

Host settings aren't topology. The storage pool an environment uses and its Secure Boot setting are flags of `virga env create`, or `VIRGA_POOL` and `VIRGA_SECUREBOOT` in a test run, and are stored on the project. Neither has to be given: the pool is then Virga's own, and the Secure Boot setting is found from the host's firmware, [The substrate](2026-12-29-substrate-design.md).

`--env <name>` selects an environment and defaults to the topology's name. It can't be combined with `--cluster`.

## The reference machine

The reference topology's virtual node, in one place. Every value is from the sections named.

| | Value | Section |
|---|---|---|
| CPUs, memory | 2, 4 GiB, both provisional | [Virtual machine sizes](#virtual-machine-sizes) |
| root disk | 50 GiB, IncusOS's minimum | [Virtual machine sizes](#virtual-machine-sizes) |
| data drive | one, 4 GiB, provisional | [Virtual machine sizes](#virtual-machine-sizes) |
| firmware | UEFI, `security.secureboot` as the host needs it, found when it isn't given | [The substrate](2026-12-29-substrate-design.md) |
| TPM | swtpm, through Incus's `tpm` device | [The substrate](2026-12-29-substrate-design.md) |
| network | one NIC on the test LAN, MTU 9000, a pinned MAC, a static address | [The substrate](2026-12-29-substrate-design.md) and [Addresses in a virtual cluster](#addresses-in-a-virtual-cluster) |
| install medium | the release's ISO and a `SEED_DATA` seed ISO | [Installing IncusOS](2026-12-29-installing-incusos-design.md) |
| release | the newest on `stable`, pinned by the `virga-pinned` channel | [Releases](2026-12-29-incusos-releases-design.md) |
| applications | `incus` | [Installing IncusOS](2026-12-29-installing-incusos-design.md) |
| ready when | its IncusOS API reports `system_is_ready` and its applications are at the pinned release | [Installing IncusOS](2026-12-29-installing-incusos-design.md) |
