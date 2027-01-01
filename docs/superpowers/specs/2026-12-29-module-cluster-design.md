# cluster

This design holds the state on 2026-12-29, the day `docs/SPEC.md` was split, with the changes of all phases up to then and of [phase 12a](2026-12-29-phase-12-a-running-cluster-design.md#phase-12a-a-pool-differs-from-node-to-node), [phase 12b](2026-12-29-phase-12-a-running-cluster-design.md#phase-12b-linstor-comes-after-the-cluster-is-formed) and [phase 12d](2026-12-29-phase-12-a-running-cluster-design.md#phase-12d-virga-starts-from-a-running-cluster).

The cluster module owns the cluster as Incus sees it: forming it, joining and removing members, the client's remote, and powering it off and on.

## Its part of the model

| What | From |
|---|---|
| every instance: project, name, type, the member it's on, its status, when Incus last started it, `cluster.evacuate`, `boot.stop.priority`, `boot.autostart`, `boot.autostart.priority`, `boot.host_shutdown_timeout` | `GET /1.0/instances` across projects, `last_used_at` for the start |
| each instance's pools: those of its disk devices, and those its own volumes are on | its expanded devices, and the pools' volume lists below |
| each instance's devices that keep it on its member when it evacuates by `auto`, `fixed_by`, section "Its part in the reboot" below | its expanded devices, the pools' drivers, the managed networks and the custom volumes of the pools that aren't remote |
| every storage pool's status on every member, and its source there, which says where Incus keeps the pool | `GET /1.0/storage-pools/<pool>?target=<member>`, `status` and `source` in its config |
| every storage pool's status for the cluster, `pool_statuses`, below | `status` in the list `GET /1.0/storage-pools?recursion=1` |
| each pool's driver, and whether that driver is remote | `GET /1.0/storage-pools?recursion=1`, and `GET /1.0`'s `storage_supported_drivers`. The driver `linstor` is remote whatever that list says, since a server leaves it out from LINSTOR's setup until its Incus restarts. The model also has whether the list has the driver, `listed`, since a driver that it lacks can be remote. |
| the managed networks of the project `default`, of which the model has the names of those with the type `physical`, `physical_networks`, and the status of each for the cluster, `network_statuses` | `GET /1.0/networks?recursion=1` |
| the `parent` of each `physical` network on each member. A member that doesn't answer leaves its parent unread, with the reason, and that is no error of the observation. | `GET /1.0/networks/<name>?target=<member>`, since the list of the networks leaves the parent out |
| the custom volumes of each pool that isn't remote, each with its project and the member it's on | `GET /1.0/storage-pools/<pool>/volumes?recursion=1&all-projects=true`, for every pool |
| which project an instance's custom volumes are in, the default project's when its own has `features.storage.volumes` off | `GET /1.0/projects`, when a local pool has a custom volume |
| whether anything answers at each node's address, or the name in it that didn't resolve | a connection to its port 8443 |
| whether each node is clustered | its own `GET /1.0` |
| the storage pools in the own Incus of each node that isn't clustered, `own_pools`: the name, the driver, the source and what uses the pool. A node whose pools weren't read has no entry, and that is no error of the observation. | its own `GET /1.0/storage-pools?recursion=1` |
| the trust store: each certificate's name, type and fingerprint, never the certificate itself | `GET /1.0/certificates` |

The instances, the pools, their volumes and the trust store are read once the cluster is formed. Incus lists an instance on a member it can't reach with its name, project, type, location and status `Error` alone, without its config or its devices. The model marks such an instance, `config_unread`, when Incus gives no config for it, such as on a member that Incus can't reach. Incus answers a pool's volume list from its database without reaching the members, so a dead member's volumes are listed too, and an instance whose devices are missing still gets its pools from its own volumes. The pools and the networks are read first, within 30 seconds of their own, and then the lists, so neither spends the other's time. Networks that can't be read are marked with the reason, `networks_unread`. When the pools can't be listed or their drivers read, the pools, the volumes and the networks are unread, `pools_unread` and `networks_unread` with the same reason, and the instances are read all the same. One pool that can't be read on one member is marked there alone, that entry's `unread`, and the entry has no status and no source. A volume list or a project list that fails leaves the volumes unread and the rest of the part read. A pool the model has no driver for counts as local. The module reads the incusos module's part too, for each node's readiness, release and drives. The part also holds what the module kept, the list of apps the last power-off stopped and the infrastructure it left running, below.

An instance runs while its status is `Running` or `Ready`, which Incus gives in place of `Running` once the guest has said that it is ready, [Assumptions about upstream](../../UPSTREAM.md). What starts instances, or waits until they run again, goes by that. One that is `Frozen` is paused and doesn't run.

**An Incus pool has one status for the cluster and one on each member,** [Assumptions about upstream](../../UPSTREAM.md), and the model keeps both. For the cluster it is `Pending` from the moment that somebody defines the pool on a member until somebody creates it for the cluster. After that it is `Created`, or `Errored` when the creation failed. A member has a status of its own for the pool: `Unknown`, without a source, when nobody defined the pool there, `Pending` when somebody did, `Created` once the member created it, and `Unavailable` while the member can't use it. No member has `Errored`. So a pool whose creation failed is `Errored` for the cluster and can still be `Pending` on each member.

**The cluster has a pool** when the model has the pool and its status for the cluster isn't `Pending`. Incus goes by the same rule when a node joins. The statuses on the members take no part in it, so the cluster also has a pool that is `Errored`. A model that has a pool without a status for the cluster, as an earlier version of Virga recorded it, counts as having the pool.

## Its section of the topology

The cluster module's section of a topology lists the pools every member has, and the `physical` networks with their parent, [The networks of the section](#the-networks-of-the-section), [The topology](2026-12-29-topology-design.md). The storage under a pool can differ from node to node. Here node-1 has a drive for each of two pools, and the other nodes have none:

```yaml
modules:
  cluster:
    pools:
      - name: data
        driver: zfs
        drives: [data]
        in_local: [node-2, node-3]
        local_quota: 20GiB
      - name: bulk
        driver: zfs
        drives: [bulk]
        in_local: [node-2, node-3]
        created_by: code
```

| Key | What it says |
|---|---|
| `name` | the name of the Incus pool, and of the IncusOS pool or the volume under it |
| `driver` | the driver of the Incus pool, whoever creates that pool. It must be `zfs`, because Virga prepares a ZFS volume under each pool. |
| `drives` | the drives that the pool is on, by their names in the topology, on each node that `in_local` doesn't list. IncusOS makes a pool of them. |
| `layout` | the type of that IncusOS pool: `zfs-raid0`, `zfs-raid1`, `zfs-raid10`, `zfs-raidz1`, `zfs-raidz2` or `zfs-raidz3`. A pool of one drive can leave it out and is then `zfs-raid0`. A pool of more drives needs it. |
| `in_local` | the nodes that have the pool as a volume in `local`, the pool that IncusOS itself has on every node |
| `local_quota` | the quota of that volume, a size above zero with a unit, such as `20GiB`. Without the key the volume has no quota. |
| `created_by` | `code` says that the code of the repository creates the Incus pool. Without the key bootstrap creates it. |

Virga prepares the storage under each pool on every node, whoever creates the Incus pool, [incusos](2026-12-29-module-incusos-design.md). The source of the Incus pool on a node follows from the section. It is `local/<pool>` on a node that `in_local` lists, and `<pool>/incus` on every other node. `Settings.Source` returns it, and bootstrap, the join and the check below use that method, so the rule is in one place. A topology without the section has no pools.

The gate `topology` of bootstrap and join refuses a section that Virga can't create, and says why:

- **The pool itself:** it is listed twice, it has no name, as an empty entry in `pools` has none, it has the name `local`, its driver isn't `zfs`, or it has a `created_by` other than `code`.
- **`in_local`:** it lists a node that the topology lacks, it lists a node twice, or the pool has a name that Virga refuses here: `pool 1data has in_local, and its name must then be a letter, then letters, digits, "_", ".", ":" or "-"`. The rule is Virga's own. A pool without `in_local` can have another name.
- **`local_quota`:** the pool has no `in_local`, the key has no value, or the value isn't a size above zero with a unit. For a key without a value the gate says `pool data has an empty local_quota, and a quota is a size such as 20GiB`. For `local_quota: 20` it says `pool data has local_quota "20", and a quota needs a unit, as in 20GiB`. An empty key doesn't mean a volume without a quota. IncusOS sets a quota only when it creates the volume, [Assumptions about upstream](../../UPSTREAM.md), so a quota that is missing by mistake can't be added to the volume later.
- **`drives` and `layout`:** a node outside `in_local` lacks a drive of the pool, a pool has no drives and `in_local` doesn't list every node, more than one drive has no layout, the layout is unknown, or a drive is in two pools, named with both. For a pool without drives the refusal names a node that `in_local` misses, `pool data has no drives, and node-3 isn't in in_local`. When the pool has no `in_local`, it says `pool data has no drives`.

**Virga never makes an Incus pool named `local`.** IncusOS makes one on `local/incus` when a node's Incus seed asks for the defaults or the node has no such seed. Virga's seeds switch the defaults off, [Installing IncusOS](2026-12-29-installing-incusos-design.md) and [incusos](2026-12-29-module-incusos-design.md). So code that expects the pool from IncusOS's defaults fails on a virtual copy, which is a virtual cluster made from the same topology. Code that creates the pool itself runs there. A join of a cluster that has the pool answers for it, below.

**`virga init --cluster` reads the section from a running cluster,** [Phase 12d](2026-12-29-phase-12-a-running-cluster-design.md#the-pools). `cluster.Import` writes it from the model:

- **A pool with the driver `zfs`** gets an entry. A member whose source is `local/<pool>` goes into `in_local`, and a member whose source is `<pool>/incus` gets the drives of its IncusOS pool.
- **`local_quota`** is the quota that every volume of the pool in `local` has. When the quotas differ, the key is left out, and the output of the command names each volume with its quota.
- **`created_by` is never set,** since Incus doesn't say who created a pool.
- **Incus's pool `local`, the pools on LINSTOR and every pool with another driver** are left out and named. A `zfs` pool that the section can't express is refused with the reason, such as a source of neither form, or another number of drives from node to node.

### The networks of the section

A list `networks` beside `pools` names each `physical` network of the cluster and its parent:

```yaml
modules:
  cluster:
    networks:
      - name: uplink
        parent: br0
```

| Key | What it says |
|---|---|
| `name` | the name of the `physical` network in Incus, in the project `default` |
| `parent` | the device that is the network's `parent` on every member: an interface, a bond or a VLAN of the node's IncusOS network configuration |

- **Virga doesn't create the network.** The code of the repository does, once for each member with a target and then for the cluster. So the list has none of the network's other keys.
- **The parent is one name for all members.** On IncusOS the operator names each interface, bond and VLAN, and Incus sees a device of that name whatever the hardware under it is, [Assumptions about upstream](../../UPSTREAM.md). A cluster whose members differ can't be described. A map of exceptions by node, `parents: {node-3: eno1}`, is the way to open that later.
- **The gate `topology` refuses** an entry without a name or without a parent, and two entries with the same name.
- **A join answers from the list,** and a gate of the join compares the list with the cluster, [`virga cluster join <node>`](#virga-cluster-join-node).
- **The module gives the parents to a node's seeds.** It implements `module.Seeder` and returns the parents of the list, each once, as the interfaces that the node must have, [Installing IncusOS](2026-12-29-installing-incusos-design.md#the-seeds). A virtual node's interface gets that name, and `virga incusos media` refuses a real node that lacks it, [incusos](2026-12-29-module-incusos-design.md).
- **`virga init --cluster` writes an entry** for each `physical` network that is `Created` for the cluster and whose parent was read on every member, is set and is the same on all. Every other one is named as outside the topology, with each member's parent or why it wasn't read. A network that is `Created` for the cluster gets this line: `the topology has no place for the physical network uplink, whose parent is br0 on node-1 and node-2 and bond0 on node-3. Virga refuses a join to the cluster, and a virtual copy lacks the network`. A network that isn't `Created` gets a line of its own, since a join passes over it: `the topology has no place for the physical network uplink, which is Pending for the cluster. Its parent is br0 on node-1 and isn't set on node-2 and node-3. A virtual copy lacks the network`. The status is the one that Incus gives. When no member has a parent, the second sentence is `No member has a parent for it`.

## Its checks

The module has two checks. `virga status` runs both, and each is a command, `virga cluster healthy` and `virga cluster described`.

### `cluster.healthy`

`cluster.Healthy` is the check behind `virga cluster healthy`. It passes when all of these hold:

- Every member is `Online`.
- Every pool that Incus lists is `Created` on every member.
- Every pool of the section that Incus lists has, on each member that is a node of the topology, the source that the topology gives it there.

It also fails when no cluster is formed, when the list of the members, the pools, or the instances and the certificates couldn't be read, and when the section isn't valid.

The part on the sources is `cluster.PoolSources`, which the package also exports by itself. A source can differ when the code of a repository creates the pool. If the code names a missing dataset of an IncusOS pool that the node has, Incus creates the dataset, [Assumptions about upstream](../../UPSTREAM.md). The apply then passes, and only this check shows the difference: `pool data has the source local/dta on node-2, and the topology gives it local/data there`. A pool that was read and has no source in the model fails it too, `pool data on node-2 has no source in the model`, as in a model that an earlier version of Virga recorded.

`PoolSources` goes by the pool and not by the member's status, so it also compares a pool on a member that is `Evacuated`. It passes over a pool that wasn't read on a member and over one that is `Pending` for the cluster, and `Healthy` fails on both by its other parts. It also passes over a member that the topology lacks, because the topology gives the pool no source there. It has nothing to compare for a pool outside the section, or for a model whose topology has no section.

### `cluster.described`

`cluster.Described` compares the topology with the cluster, in everything that the cluster module knows of it. `Healthy` doesn't include it, and no operation has it as a gate, since each fact that an operation depends on has a gate of its own. It fails for each of these differences, with one text for each:

| Difference | Text |
|---|---|
| a member that the topology lacks | `node-9 is a member and isn't in the topology. Add it to the topology, or remove it from the cluster` |
| a node that isn't a member | `node-4 is in the topology and isn't a member. Run virga cluster join node-4` |
| a member at another address than its node's | `node-1 has the address 10.0.0.21:8443 in the cluster, and the topology gives it 10.0.0.11:8443` |
| a pool of the section that Incus lacks | `Incus has no pool data. Create it, or take it out of the topology`, or with `created_by: code` `Incus has no pool data, which the topology leaves to the code of this repository. Apply that code` |
| a node without the IncusOS pool | `node-1 has no IncusOS pool data, and the topology gives it one` |
| a node in `in_local` without the volume | `node-2 has no volume data in IncusOS's pool local, and the topology puts it there` |
| an IncusOS pool of another type | `node-1's IncusOS pool data has the type zfs-raid0, and the topology gives it zfs-raid1` |
| an IncusOS pool on other drives | `node-1's IncusOS pool data is on <ids>, and the topology puts it on <ids>` |
| a drive of the section that the node doesn't have | `node-1's IncusOS pool data lacks the drive <id>, which IncusOS doesn't list on node-1` |

- **Several members or nodes are named in one sentence,** `node-4 and node-5 are in the topology and aren't members. Run virga cluster join for each of them`.
- **The addresses are compared on a real cluster alone,** since a virtual cluster ignores those of its topology. They are compared as addresses and not as text, each with Incus's port 8443 when it names none. The check passes over a node when its `address` or the address that Incus lists for it is a host name, because it asks no DNS.
- **The storage of a pool that Incus lacks** is compared only with `created_by: code`, because a bootstrap prepares that storage before the code runs.
- **It passes over what Virga couldn't read,** and over the storage of a node that isn't ready. `Healthy` or a check of incusos fails there. Without a topology it has nothing to compare and passes.
- **When the section isn't valid it fails** with the reason of the gate `topology`.
- **Without a cluster it fails** with `model.ErrNoCluster`. When the cluster didn't list its members, it fails with `model.ErrMembersUnread`, which waiting can fix. Waiting fixes no other failure of it, `model.WontRecover`.
- **It can't tell a pool's data drive from its cache, log, special or degraded drive,** because IncusOS says only which pool a drive belongs to. So it passes a topology that names such a drive in place of a data drive.

### The line on a quota

IncusOS sets a quota only when it creates a volume, so another quota than `local_quota` fails no check. The module gives a line for it, [The module interface](2026-12-29-module-interface-design.md#differences-from-the-topology), which `virga status` shows under the checks:

```
differs  the volume local/data on node-2 has a quota of 10GiB, and the topology gives it 20GiB. Only a new volume gets the quota of the topology
```

A volume without a quota `has no quota`, and where the section has no `local_quota` the topology `gives it none`.

## `virga cluster bootstrap`

Turns installed nodes into the cluster the topology describes. It builds the `clustered` layer.

Storage comes before the joins. Incus asks a joining member for its own value of every member-specific key of the pools that exist, so a pool has to be there for a join to answer for it. That leaves one path by which a member gets the storage of the section, the join, used at bootstrap and for every node after.

An Incus pool can also come to a cluster that has its members already, as the one on LINSTOR does, [linstor](2026-12-29-module-linstor-design.md). It is then defined on each member and after that created for the cluster. The package exports both for the steps of a module. `cluster.DefinePool` defines a pool on one member with the config that is the member's own. It reads the pool first and sends nothing when Incus has it defined there. `cluster.CreatePool` creates it for the cluster, by the rules of step 3 below.

| Gate | Refuses when |
|---|---|
| `topology` | the cluster has no topology, its section above is refused, `--founder` names a node it lacks, or a `--wipe` value isn't `<node>:<drive>` of one of its nodes and a drive one of the node's pools is on, or a module refuses it, below. When it refuses the model that the plan is made from, the plan has no step. The gate then refuses every later model with the same reason, and on a resume the reason ends with the way on, below. |
| `<founder> founds the cluster` | a cluster is formed already and the founder isn't a member, so it would form a second one. The refusal names the members, one of which `--founder` can name. |
| `node <node> can cluster`, for every node | it isn't ready, its Incus doesn't answer, or one of the two refusals of join's gate below |
| `one release` | two nodes run different releases, so the members would start on different Incus versions |
| `pool <node>:local`, for every node that the `in_local` of a pool lists | the node wasn't read or has no IncusOS pool `local`, [incusos](2026-12-29-module-incusos-design.md) |
| the drive rule below, for every drive of every pool, on the nodes that have the pool on drives | a drive boots a node or belongs to another pool |

1. The founder's storage, as in the join below.
2. Set the founder's `cluster.https_address` and enable clustering under its topology name.
3. Create each Incus pool of the section on the founder, but for those with `created_by: code`: defined there with the founder's source, unless it is `Pending` already, then created. A pool that a failed create left `Errored` is created again without config, since Incus has it from that create and refuses it a second time.
4. The hooks' entries once the cluster is formed, `Bootstrapper.ClusterFormed`. Its arguments name the founder whether `--founder` did or not. linstor adds no step here, only its gate on the section and a note, [linstor](2026-12-29-module-linstor-design.md). A pool with `created_by: code` has its storage on the founder by then, and Incus doesn't have the pool.
5. The join below, for every other node in topology order, reached at the founder's address, with the hooks' entries of a join. `cluster.Bootstraps(p)` tells such a hook that the plan is a bootstrap's. After the last one a wait `every member reaches the others`, [Environments](2026-12-29-environments-design.md), once, which a topology of one node has none of.
6. On a real cluster, `add the client's remote`: read the cluster's certificate from the founder and add the remote to the Incus client's configuration, at every node's address in topology order, with that certificate stored as the remote's. The configuration is saved as a removal's repoint saves it, below. Then what the modules kept moves to the cluster's fingerprint, [Operations](2026-12-29-operations-design.md).

On a real cluster `--cluster <name>` names the remote that step 6 adds, since none exists yet. It is the one operation whose `--cluster` may be a remote the Incus client lacks. The nodes are reached at the topology's addresses with the certificate the Incus client presents to `<name>`: `client.crt`, which `virga incusos media` put into every node's seed, unless the client has a `clientcerts/<name>.crt` with its key. Their servers aren't verified for the whole bootstrap, [Real clusters](2026-12-29-real-clusters-design.md) and [Limitations](../../ROADMAP.md#limitations). A real cluster gets its topology from an adapter whose nodes have addresses, [The topology](2026-12-29-topology-design.md), and without one the bootstrap is refused.

- **A remote of that name at the same addresses** keeps what you set on it and gets the certificate when it has none stored. When another one is stored, the step fails and leaves it as it is, since the one it read came over a connection that isn't verified. The error has both fingerprints and names `incus remote remove <name>`, for a stored one of a cluster that is gone. A remote at other addresses fails the step too, which names the same command.
- **A run that came through the cluster's remote,** a second bootstrap of a formed cluster, says that the client has it and adds nothing.
- **A remote whose server isn't clustered** is refused before the plan, when the topology's nodes have addresses, and the refusal names `incus remote remove <name>` and says that the nodes' certificates aren't checked until the bootstrap is over. The nodes are reached at the topology's addresses then, and never through a remote.
- **The step has no `Done`,** so the record decides whether it ran.

The founder is the topology's first node unless `--founder <node>` names another. A configuration that only works with one particular founder is a bug this argument exists to find. Once a cluster is formed, the founder has to be one of its members, so a resume or a second run that names a founder outside it is refused rather than forming a second cluster.

**`--wipe` names a drive of any module's pool,** in a join as in a bootstrap. The gate `topology` takes a drive that one of the cluster module's pools is on, or a pool of a module that implements `cluster.DriveOwner`, on the node the value names. A module that implements `cluster.WipeRefuser` can refuse a value:

```go
// package cluster
type DriveOwner interface {
	OwnDrives(c *model.Cluster, node string) ([]string, error)
}

type WipeRefuser interface {
	RefuseWipe(c *model.Cluster, node, drive string) error
}
```

- **linstor answers with its section's drives** while `storage.linstor.controller_connection` is set, since a join creates a pool on them then. It answers with none while the key is unset, and with none for a diskless node.
- **A `WipeRefuser` refuses a drive that another command erases,** and its error names that command. The gate asks each one before it looks for a pool on the drive, so the refusal isn't the one for a drive no pool is on. It asks once for each value, as the plan is made and again as the gate is judged. linstor refuses a drive whose pool `virga linstor setup` creates, [linstor](2026-12-29-module-linstor-design.md).
- **A drive no pool is on** is refused: `--wipe node-3:spare names drive spare, which no pool of topology cluster-linstor has on node-3`.
- **A module that can't tell** has the gate refuse with the module's words, as linstor does while its section is one it refuses, [linstor](2026-12-29-module-linstor-design.md).
- **The module whose pool the drive is on wipes it,** once, as a step before that pool is created. The cluster module refuses a drive that two of its own pools are on, and linstor a drive that one of the cluster module's pools is on. Between two other modules nothing compares the drives. Where both plan their pools with `incusos.StorageGates`, the gate `drive <node>:<drive>` is in the plan twice, and such a plan is refused before anything runs.

**A resume whose plan the gate `topology` refuses can't go on with that plan,** because the plan is made from the recorded model, which stays as it is. So the refusal ends with the way on: `The operation can't go on with this plan. If you gave this resume a wrong flag, correct it or leave it out. Otherwise abandon the operation and run it again`. A flag of a resume replaces the recorded value, and a refused resume records nothing, [Operations](2026-12-29-operations-design.md). So a resume without the wrong flag has the values of the last run again. A record whose own values are refused is usually one of an earlier Virga, such as a bootstrap that began with `--wipe node-1:linstor` while `storage.linstor.controller_connection` was unset.

Postconditions: every node of the topology is a member and `Online`, and every pool that Incus lists is `Created` on every member. A pool that waits for the repository's code isn't in that list, so it doesn't fail the bootstrap.

## `virga cluster join <node>`

Joins one installed node, a new one or one rebuilt after a loss.

| Gate | Refuses when |
|---|---|
| `topology` | as bootstrap's, and a `--wipe` value names another node's drive, since a join changes its own node alone |
| `the cluster is formed` | there is no cluster to join |
| `node <node> can join` | it isn't ready, its Incus doesn't answer, or one of the two refusals below |
| `release of <node>` | its release wasn't read, or a member runs another, so it would join on another Incus version and the cluster would block. Or, while the node is still to join, the release of a member that is `Online` wasn't read: `node-2 is Online and its release wasn't read: <why>. Run this again once every member that is Online answers on its IncusOS API. One that is down is passed over once Incus has it Offline`. A member of any other status that wasn't read is passed over, so a cluster with a lost member can still take a node |
| `sources of the pools` | a pool of the section has another source on a member that is `Online` than the topology gives it there, it wasn't read on such a member, or the cluster's pools weren't read. The texts are those of the check above, `pool data on node-2 wasn't read: <why>` and `the cluster's pools weren't read: <why>`. Without the gate the join makes the cluster uneven without a word, because it answers with the topology's source. |
| `sources of the pools outside the topology` | the join can't give a source for a pool outside the section, for one of the reasons below. The gate is in the plan only when the join gives a source for such a pool or is refused. It judges the model that the plan is made from, on a resume the recorded one, since the join sends what that model has. |
| `networks of the cluster` | the cluster's networks and the section don't agree, for one of the reasons below. It judges the model that the plan is made from, on a resume the recorded one, since the join sends what that model has. |
| `pool <node>:local`, when the `in_local` of a pool lists the node | as bootstrap's |
| the drive rule below, for each of its drives | a drive boots the node or belongs to another pool |

Both gates on the sources pass over a member that isn't `Online`, because Incus forwards the read of a pool to its member and one that is down gives no source. They also pass over a pool that is `Pending` for the cluster, since the cluster doesn't have it. The gate `sources of the pools` passes over a member that the topology lacks, as the check does.

Whether the node can join is decided by what its own Incus says and whether the cluster has a member of its name:

| The node's Incus | A member of its name | The gate |
|---|---|---|
| isn't clustered | none | passes, the node is to join |
| is clustered | there | passes, the join is done, which a resume or a second run finds |
| isn't clustered | there | refuses: the old member wasn't removed first, and the refusal names `virga cluster remove <node>` |
| is clustered | none | refuses: the node already belongs to another cluster |

1. The clear step, `clear what an earlier join left of <node>`: delete every server certificate under the node's name that an earlier, failed join left in the cluster's trust store, and then the pools in the node's own Incus that are in the join's way, below. It is always planned, since a resume plans from a model observed before the join failed. It is done once no such certificate and no such pool is left, or the node is a member.
2. The hooks' entries before the join, `Joiner.BeforeJoin`. While the cluster's Incus uses a LINSTOR controller, linstor's storage, satellite and registration on the node come here, [linstor](2026-12-29-module-linstor-design.md).
3. The node's storage, [incusos](2026-12-29-module-incusos-design.md): for each pool of the topology, an IncusOS pool on the pool's drives and a volume in it for Incus. On a node that the pool's `in_local` lists it is a volume in `local` alone.
4. Join, in one step: read the cluster's certificate from a member that is online and reach the node, then ask the cluster for a join token under the node's topology name and join with it, with the member's own config below. No token is asked for when either end can't be reached. The token is a secret, so it lives in this step alone and is never printed, logged or recorded, which it would have to be if a resume could start between the two.
5. A wait, `<node> is online with its pools`, until the member is `Online` and every pool that the cluster has, [Its part of the model](#its-part-of-the-model), is `Created` on it, within 5 minutes.
6. The hooks' entries after the join, `Joiner.AfterJoin`.
7. A wait `every member reaches the others`, [Environments](2026-12-29-environments-design.md). It leaves out the members beside the node that the plan's model has as `Offline`, or as `Evacuated`, `Evacuating` or `Restoring` with nothing answering at their address. A note names each: `node-2 is Offline, so the join doesn't wait until it and the others reach each other`, or `node-2 is Evacuated and doesn't answer, so` and the same. Bootstrap has the wait once, after its last join.

**A join whose last wait times out says that its work is done.** A member that went down after the plan was made isn't left out, and the join fails on it. Between the wait's report and the two commands of an unfinished operation the error says `node-3 is a member already, and node-2 doesn't reach the others. Bring node-2 back and resume the operation, or abandon it, which loses nothing since the join's work is done`. With several members it says `node-1 and node-3 don't reach every other member. Bring them back and resume ...`, whether they are off or refuse each other. When the report names no member, as when no node answers, it says `Once every member reaches the others, resume the operation, or abandon it, ...`. Abandoning loses nothing because the wait is the plan's last entry, and the two postconditions after it are what the wait `<node> is online with its pools` held on before.

On a formed real cluster the plan notes the certificate that the node presents and that nothing has verified, [Real clusters](2026-12-29-real-clusters-design.md).

**The member's own config** is what Incus asks a joining member for, a value of each member-specific key of the pools and networks that exist. The step sends four kinds of answer, in this order:

1. For each pool of the section that the cluster has, the source that the topology gives the pool on the node. Bootstrap makes its plan before the cluster is formed, so its joins can't ask which pools the cluster has. They answer for the pools that the bootstrap creates, those without `created_by: code`.
2. What each module that implements `cluster.MemberConfigurer` answers, in bootstrap's joins too.
3. For each other pool that the cluster has, the source that the members have in common. A join of bootstrap has none of these.
4. For each network of the section that the cluster has, its `parent`, with the entity `network`. A join of bootstrap has none of these, since the code creates the networks after it.

```go
// package cluster
type MemberConfigurer interface {
	MemberConfig(c *model.Cluster, a JoinArgs) []api.ClusterMemberConfigKey
}
```

**A join goes by the pools that the cluster has,** in its answer, in its wait `<node> is online with its pools` and in its postcondition `every pool is created on <node>`. [Its part of the model](#its-part-of-the-model) says which pools those are.

A join while a pool is `Pending` for the cluster goes through, and no gate refuses it. Incus passes over such a pool when a node joins, [Assumptions about upstream](../../UPSTREAM.md), so Virga itself adds no source for it. The keys of a `cluster.MemberConfigurer` are sent whatever the status of the pool. The plan of `virga cluster join` has one note for each such pool, before the confirmation: `pool <pool> is Pending for the cluster, so <node> doesn't get it. Somebody must define <pool> on <node> before the pool is created`. After the join the pool is `Unknown` on the new member. `cluster.PoolSources` and the gate `sources of the pools` pass over it. The exported checks `cluster.PoolsCreatedOn` and `cluster.Healthy` judge every pool that Incus lists, so both fail for it. The code of the repository defines the pool on the new member with its next apply, and neither check fails for the pool once it is created on every member.

A pool whose creation failed is one that the cluster has, also while it is `Pending` on each member. Incus creates it on the joining node, so the join answers for it and waits for it as for any other pool.

**A pool outside the section** is one that the section doesn't list and that no module answers for, Incus's pool `local` for one. A module answers for a pool when one of its keys has the entity `storage-pool`, the pool's name and the key `source`, whatever its value or its description. The join sends the source that the members with the status `Online` have in common, the joining node left out. Virga adds no storage step for such a pool, and Incus creates `local/incus` itself as it creates the pool on the node. The gate `sources of the pools outside the topology` refuses the join when Virga can't tell such a source, when the topology gives that source to a pool of the section on the node, and when the pools couldn't be listed:

| What the model has | What the gate says |
|---|---|
| two sources | `pool fast has the source fast/incus on node-1 and local/fast on node-2, and the cluster section of the topology doesn't list it. Add the pool to the section, with the storage it has on each node` |
| two sources for the pool `local`, which the section can't list | `pool local has the source local/incus on node-1 and local/other on node-2, and the cluster section of the topology doesn't list it. The section can't list a pool named local, so a module has to answer the join for it` |
| a member that is `Online` whose pool wasn't read | `pool local on node-2 wasn't read: <why>` |
| no member that is `Online` | `pool local isn't in the cluster section of the topology, and no member that is Online gave its source` |
| members without a source for the pool | `pool fast isn't in the cluster section of the topology, and the members that are Online have no source for it. Add the pool to the section, or let a module answer the join for it` |
| the source that the topology gives a pool of the section on the node | `pool local has the source local/incus, which is where the topology puts pool incus on node-3. Give one of them another name` |
| no pools, since they couldn't be listed | `the cluster's pools weren't read: <why>` |

When the members have no source for the pool `local`, the refusal ends with the same last sentence as the one for its two sources. The gate `topology` refuses that name in the section, so only a module can answer for that pool.

linstor answers for its Incus pool, and the cluster module answers for the `physical` networks of its section. Without the answer Incus refuses the join with `Invalid value for network "uplink" option "parent": Required value`. Incus has created the pools on the node by then, so the node's own Incus keeps them, and each later try fails with `Config key "source" is cluster member specific` until they are deleted on the node, [Assumptions about upstream](../../UPSTREAM.md). So the join has a gate and one more piece of work in its clear step:

- **The gate `networks of the cluster`** refuses the join before anything changed. It judges the model that the plan is made from, on a resume the recorded one, since the join sends what that model has:

| What the model has | What the gate says |
|---|---|
| a `physical` network that the section lacks | `the cluster has the physical network dmz, and the cluster section of the topology doesn't list it. Add the network to the section, with its parent` |
| a member that is `Online` with another parent | `network uplink has the parent bond0 on node-2, and the topology gives it br0. A parent that differs by node can't be described` |
| a member that is `Online` and has no parent | `network uplink has no parent on node-2, and the topology gives it br0. A parent that differs by node can't be described` |
| no networks, since they couldn't be listed | `the cluster's networks weren't read: <why>` |

  It passes over a member whose parent wasn't read, and over a network of the section that the cluster lacks.
- **A network that the cluster has is one with the status `Created`.** Incus passes over every other network when a node joins, one that is `Pending` or `Errored` for the cluster, `clusterInitMember` in `cmd/incusd/api_cluster.go`. So the join sends no answer for such a network and the gate doesn't judge it. The plan has a note for it, as for a `Pending` pool: `network <network> is <status> for the cluster, so <node> doesn't get it. Somebody must define <network> on <node> before the network is created`. A network that turns `Created` after the plan was made gets no answer either, and a resume can't give one, since it plans from the recorded model, so only a new run of the join recovers from that.
- **A network that a module answers for is the module's.** A module answers for a network when one of its keys has the entity `network`, the network's name and the key `parent`, as for a pool outside the section. The gate doesn't ask the section for such a network. When the section lists it too, the gate refuses: `network uplink is in the cluster section of the topology, and a module answers the join for it. Take it out of the section`.
- **The clear step deletes the pools that are in the join's way** in the node's own Incus, before the join's request: each pool there that the cluster module itself answers the join for, by its name, and that nothing uses. Those are the pools of the section and the pools outside it whose source the members have in common. The gate `node <node> can join` has refused a node whose Incus is clustered before that, so these are pools of a node that is no member. The step also refuses when the node's own Incus is clustered as it runs, since a clustered Incus deletes a pool on every member: `node-1 already belongs to another cluster`.
  - **A pool that the cluster doesn't have when the step runs stays on the node,** since Incus passes over such a pool when the node joins. The step asks the member that it reaches for the cluster's pools before it deletes anything, and goes by the same rule as [the model](#its-part-of-the-model): a pool that the member lists as `Pending`, or doesn't list, is one that the cluster doesn't have, and an `Errored` one is in the way. The plan alone can't tell, because a model that an earlier version of Virga recorded has no status of a pool for the cluster. If that read fails, the step ends with the read's error and deletes nothing.
  - **Each such pool blocks the join, whatever its source.** Incus updates a pool that exists on the node, and that update refuses every request with a member-specific key, changed or not, [Assumptions about upstream](../../UPSTREAM.md). So no source takes a pool out of the join's way, and a pool with another name is never deleted.
  - **A pool that another module answers for is never deleted by this step,** since its deletion can reach beyond the node. A join copies the cluster's configuration of the pool to the node, and the deletion of a LINSTOR pool that has `volatile.pool.pristine` there also deletes the pool's resource group on the controller, [Assumptions about upstream](../../UPSTREAM.md). The deletion of a ZFS pool stays on the node. Such a pool blocks the join all the same, so the step stops with a refusal that names the pool and the module: `node-1's own Incus has the pool linstor, which the linstor module answers the join for. Virga doesn't delete it, since that can delete what the cluster has outside node-1. Install node-1 again`. A module gets a part of its own in the clear step when it knows how to take its pool off the node, as linstor does in phase 13c.
  - **A pool on shared storage is never deleted by this step,** whether or not a module of the binary answers for it. The deletion of a ZFS pool stays on the node, but the deletion of a pool on LINSTOR or Ceph can delete what the cluster has outside the node. So the step deletes a pool only when its driver is known not to be remote. The node's own Incus gives the driver of each pool, and the member that the step reaches says what that driver is, in its `storage_supported_drivers`. The step reads both when it runs, because the plan's model can be too old to tell: a bootstrap is planned before the cluster has a pool. It asks the member before it deletes a certificate or a pool, so when that read fails, the step ends with the read's error and deletes nothing. It judges all pools before it deletes one, and stops with one of two refusals. When the driver is remote: `node-3's own Incus has the pool shared, which has the driver ceph. Virga doesn't delete it, since that can delete what the cluster has outside node-3. Install node-3 again`. When the member doesn't list the driver, Virga can't tell: `node-3's own Incus has the pool shared, which has the driver truenas, and Virga can't tell whether its deletion stays on node-3. Install node-3 again`. The driver `linstor` is remote whatever the list says, as in the model. For a pool that another module answers for, the refusal above comes first.
  - **The step deletes only a pool that has the driver `zfs` and a dataset as its source.** The source is the one that the node's own Incus gives when the step runs. It is a dataset when it has a `/` and doesn't begin with one. Every other source of a ZFS pool is a whole pool, by its name or by the path of a file that has it. Incus runs `zpool destroy` on that pool when it deletes the Incus pool, no step of Virga makes the pool again, and IncusOS refuses the name of an IncusOS pool until `:delete-pool`, [Assumptions about upstream](../../UPSTREAM.md). A pool of the section always has the driver `zfs` and a dataset as its source, `<pool>/incus` or `local/<pool>`, so in a join of Virga's own only a pool outside the section can have another driver or another source. Over a whole pool the step stops with a refusal: `node-3's own Incus has the pool fast, whose source is the whole pool fast. Virga doesn't delete it, since nothing makes that pool again. Install node-3 again`. It doesn't delete a pool without a readable source either, whatever its driver is: `node-3's own Incus has the pool fast, and Virga can't tell what its source is. Install node-3 again`.
  - **A pool with another driver is never deleted by this step,** also when the member lists the driver as not remote, as it does `lvm`, `btrfs` and `dir`. For `lvm` the source is the name of a volume group, and Incus can remove the group with the pool, [Assumptions about upstream](../../UPSTREAM.md). The step stops with a refusal: `node-3's own Incus has the pool fast, which has the driver lvm, and Virga can't tell what its deletion takes with it. Install node-3 again`. This refusal and the two for a source come after the ones for a pool of another module, for a remote driver and for a driver that the member doesn't list, and before the one for a pool in use.
  - **A pool that something uses stops the step,** with a refusal of its own that names the pool and what uses it: `node-1's own Incus has the pool data, which the instance web and 2 volumes use. The join can't create the cluster's pool data over it. Delete them on node-1, or install the node again`.
  - **The deletion destroys data.** Incus runs `zfs destroy -r` on the pool's dataset. That nothing uses the pool is Incus's view only, and the dataset can hold what Incus doesn't know. So when the model has the node's own pools and can tell their drivers, the step's line and a caution of the plan's summary name each pool that it deletes. The plan doesn't print a step's line, and the confirmation of a real cluster shows the caution: `deletes the pool data in node-3's own Incus, which destroys the data there`. A resume has a model that is older than the failed join, and has the general line in both: `deletes each unused pool in node-3's own Incus that the cluster module answers the join for, which destroys the data there. Only a pool that has the driver zfs and a dataset as its source is deleted`. That caution is also there when the node's pools weren't read, and when the model can't tell the driver of a pool that the step may delete, as in a bootstrap. No caution is there when the model shows that the step deletes no pool, or once the node joined.
  - **Networks and projects can stay on the node too.** Incus sets the node up in this order and reverts nothing: the server's configuration, the pools, the networks of the project `default`, the projects, then the other networks. A network that exists is updated, and that update refuses no member-specific key, so a left network doesn't block a later join. When it has another parent than the list's, Incus keeps that parent, [Assumptions about upstream](../../UPSTREAM.md). The step deletes no network, and a postcondition of the join finds such a parent, below.

**A volume in `local` that still holds an earlier pool** makes Incus refuse the join with `Provided ZFS pool (or dataset) isn't empty`. For a pool of the section the storage step is done on such a node, since the volume is there, and Virga deletes no volume. The join fails, and the pools that Incus created on the node before the refused one stay there. A former member gets into this state when its Incus alone was reset, with `POST /1.0/applications/incus/:factory-reset` of its IncusOS API. The reset deletes Incus's database, and the membership with it, and leaves `local` with its volumes. A node that was removed and neither installed again nor reset is refused earlier, by the gate `node <node> can join`, because its Incus is still clustered.

The way out is to install the node again and join it. IncusOS wipes the disk that it installs on, and `local` with it, so the data in the volume is lost. It refuses a disk that has a partition table, unless the install seed has `force_install`. When the disk has IncusOS of the medium's own release, the seed also needs `force_install_confirmation`, and the installer's error gives the value for it. All of this is as read in IncusOS's code and not tried, [Assumptions about upstream](../../UPSTREAM.md). `TestClusterStorageNode` proves that a node in `in_local` that is installed again joins without `--wipe`.

`POST /1.0/system/storage/:delete-volume` on the node deletes a single volume, as read in IncusOS's code and not tried, [Assumptions about upstream](../../UPSTREAM.md), and it destroys the volume's data.

**Do not delete the Incus pool on LINSTOR through a node whose join failed.** The whole cluster uses the pool's resource group in LINSTOR, and that deletion can reach it: Incus deletes the images in the group, and then the group itself when Incus created it. This is as read in Incus's code and not tried, [Assumptions about upstream](../../UPSTREAM.md).

A failed join leaves the node's certificate in the cluster's trust store, which is what the clear step is for. On Incus 7.7 and 7.8 a join that failed on its pool's source left the node's server certificate trusted, and the resume's clear step deleted it before the node joined. The Incus source, read at 7.7.0 and at 7.8.0 alike, says why: `clusterPutJoin` trusts the node with `cluster.SetupTrust` before `clusterInitMember` creates its pools, and nothing takes the trust back when a later part fails. In the same source `SetupTrust` ignores the 409 of a certificate trusted already, so a retry with the node's own certificate would go through without the step. The step is for a node that comes back with a new certificate under its old name, a reinstalled one.

The member name is always the node's name in the topology, never what the node calls itself. A member that joins under its fully qualified name gets no LINSTOR pool.

A request that starts an Incus operation, forming the cluster or joining, waits for it by the operation's own `GET /1.0/operations/<id>/wait` request, within the step's deadline: a minute to form, two to join. The node's Incus can restart during a join, and a wait whose connection breaks then has lost its answer, so the step's `Done` decides, [Operations](2026-12-29-operations-design.md). What couldn't be read counts as not done here too: while the cluster isn't formed or its lists weren't read, the clear step isn't done and no pool counts as `Created` on a member.

Postconditions: the node is a member and `Online`, and every pool that the cluster has is `Created` on it. The last one, `the networks of the section have their parent on <node>`, compares the parent on the node with the section's for each network of the section that is `Created` for the cluster, since Incus keeps the parent of a network that the node had before the join and reports nothing: `network uplink has the parent _vuplink on node-1, and the topology gives it br0. Set the parent on node-1, or remove the member and install the node again`. When the parent wasn't read on the node, it fails with the reason: `network uplink's parent on node-1 wasn't read: <why>`. A node without a parent for the network reads `has no parent` there, as in the gate's text. When the section has networks and the cluster's networks couldn't be listed at all, it fails with the gate's text, `the cluster's networks weren't read: <why>`. A model without parents, as an earlier Virga recorded it, passes. A bootstrap has no such postcondition.

## The drive rule

Bootstrap and join create pools on drives, and a drive may hold something already. IncusOS encrypts every pool with a key it generates, so a node reinstalled after a loss can't open the pool its drive still holds.

What IncusOS reports about a drive decides what Virga can know before it acts:

| IncusOS reports | What Virga does |
|---|---|
| no drive of that id, or nothing, since the node wasn't read | refuses in a gate |
| `boot` is true | refuses in a gate. IncusOS refuses to wipe a boot drive too. |
| `member_pool` names the pool being created | nothing, the step is done |
| `member_pool` names another pool | refuses in a gate. IncusOS refuses to wipe a drive in a pool the node has. |
| neither, the drive looks free | creates the pool on it |

The rule says nothing for a pool on a node that its `in_local` lists, since Virga touches no drive for the pool there. A `--wipe` that names a drive of the pool on such a node is refused, unless another pool is on the drive there: `--wipe node-2:data names drive data, which no pool of topology <name> has on node-2`.

A drive with a pool the node hasn't imported looks free: `member_pool` is empty. No check before the step can tell it from an empty drive, so Virga doesn't pretend to have one. It finds out one of two ways.

- **From what it kept.** The step that creates a pool keeps the node, the drive and the pool, [The model and checks](2026-12-29-model-and-checks-design.md). When a drive that looks free is on that list, the plan carries a note saying so.
- **From the failure.** Creating the pool fails on the old label, and the step fails with it.

Either way the message offers the two ways out:

1. **Import the old pool with its key,** `POST /1.0/system/storage/:import-pool`. This is for data that exists nowhere else. An import that fails, on a wrong key for one, may cost the node the key it has stored for a pool of that name, as read in IncusOS's code and not tried, [Assumptions about upstream](../../UPSTREAM.md).
2. **Go on with `--wipe <node>:<drive>`,** by resuming the failed operation with that flag, [Operations](2026-12-29-operations-design.md). This is the usual answer for a drive whose data comes back from replicas.

A wipe is never implied. With `--wipe` the plan lists the wipe as a step of its own, before the pool is created, and on a real cluster the confirmation comes after that list.

Virga doesn't store pool keys. A live node reports them under `pool_recovery_keys` in `GET /1.0/system/security`, and after a step creates a pool the run prints a line reminding the operator to save that pool's key, with the request that shows it.

## `virga cluster remove <member>`

Removes a member that is lost for good. A member that still answers isn't lost, and removing a working member is a different procedure, see Further work.

| Gate | Refuses when |
|---|---|
| `<member> is lost` | the plan's model has no such member, `<member> isn't a member of the cluster`. A live model that lacks it passes, as a resume finds it removed. Otherwise it refuses a member whose status is neither `Offline` nor one of the maintenance statuses `Evacuated`, `Evacuating` and `Restoring`, which Incus reports before it looks at the heartbeat, so a member that dies in one keeps it. It refuses one whose address nothing probed or where Incus answers, and one whose IncusOS wasn't observed or answers by any route the incusos client has, its fallback listener included, [incusos](2026-12-29-module-incusos-design.md). A node whose Incus died while IncusOS runs answers only on its fallback listener, and restarting its Incus may save it. |
| `the database keeps a majority without <member>` | the voters are the members whose roles have `database` or `database-leader`. Without the member, no more than half of the voters left count. A voter counts when it is `Online`. An `Evacuated` voter counts too when its own Incus answered at its address and says that it is in a cluster: `Answers` is true, `Unread` is empty and `Clustered` is true in the cluster module's part. A dead member keeps `Evacuated`, so the status alone doesn't count. An accepted connection alone doesn't count either, because this gate guards a forced removal, and to count a voter that isn't alive is the unsafe side. The list alone isn't enough, since it can have a member that just went down as `Online`, [Assumptions about upstream](../../UPSTREAM.md). So an `Online` voter also counts as down when nothing answers at its address and some member's address does answer. Where none answers, as through one forwarded port, and for a voter whose address wasn't asked, as with a name that doesn't resolve, the list decides. The refusal names the voters nothing answers for: `without node-1, 2 of 4 database voters left are online or answer while evacuated, and a majority needs 3. Nothing answers for node-4 or node-5`. |

The plan's notes come before the confirmation, and in a dry run:

- **On a real cluster, a fallback listener whose own port isn't known.** When no route answered for the member and the earlier model gave no address for its listener, a note says to check that the member is down before you confirm. If no node read reports a listener's port, the note says that IncusOS on the member couldn't be tried on its fallback listener. If other nodes report ports, the note says that the listener was tried at those ports and that nothing answered, names the ports, and says that the member's own port isn't known.
- **What the forced removal deletes.** Incus deletes the member's instances and custom volumes from the cluster, and every volume on the member's local pools goes with them, custom volumes no instance uses included, since `storage_volumes.node_id` references `nodes` `ON DELETE CASCADE` in Incus's cluster schema. Volumes on a remote pool, LINSTOR's for one, survive, as rehearsed on 2026-12-14, and local ones don't. A note names each instance on the member, `<project>/<name> loses its data on pool <pool>`, `keeps its volumes on pool <pool>` or `has no volume`, and each custom volume on it, `custom volume <project>/<name> loses its data on pool <pool>`, or says the removal deletes none.
- **What couldn't be read.** The summary has a caution when what the removal deletes isn't known, or which custom volumes it does. When the pools weren't read, an instance's line says that whether its data is kept isn't known. When any volume list failed, a note says that some instances' pools and some custom volumes may be missing, and that whether a member without instances has custom volumes isn't known. An instance on the dead member has its pools from those lists alone. So when a volume list failed, the line of an instance with no pool listed says that whether its data is kept isn't known.

1. `remove <member>`: `DELETE /1.0/cluster/members/<member>?force=1`, through the first member online that answers. It is done once the member isn't one.
2. On a real cluster, `repoint the client's remote off <member>`: drop `https://<member's address>` from the remote's addresses, clear the last working address when it was that one, add the address of the first member online by name when none is left, and save the configuration. A remote that names neither is left as it is, and one at the member's address alone with no member online fails the step. The configuration is the file the remote was read from, `module.Target.Config`. It is never written in place, since the client's save truncates the file it writes and a write cut off halfway would lose every remote. It is saved to a temporary file in the same directory with the original's mode, synced, renamed over the original, and the directory is synced. A `config.yml` that is a symlink is resolved first, so the link stays and its target is replaced. A system-wide remote is left as it is too, since the client's save doesn't write it, and the step saves nothing. When that remote still has the member's address, Virga's own module reads start at the server that answered last, so the cost is with the incus client and with the scripts and the tofu that Virga starts with the remote. The incus client stops at the first address that works, so it walks past the member's address when that one is first. The step says that cost, the address, and the file of the system-wide configuration to take the address out of. The step has no `Done`, so the record decides whether it ran. It is planned when the incusos part isn't virtual.
3. The hooks' entries, `Remover.RemoveMember`, [The module interface](2026-12-29-module-interface-design.md).

Postconditions: the member is gone from the member list, and no trusted certificate carries its name. Incus deletes a member's server certificate with its forced removal, [Phase 5: lose a node](2026-12-21-phase-5-lose-a-node-design.md), so no step clears it.

Removal comes before anything moves in your configuration. Once its OVN central has been moved in the placement, nothing says which raft server was the lost node's.

On a virtual cluster a removed node stays in the environment as a lost machine until `virga env reinstall <node>` gives it a fresh install to join with.

## Infrastructure and apps

A cluster's own services run on its members as instances: a LINSTOR controller, OVN's centrals, whatever else it can't work without. Powering a cluster off and on has to tell these from the apps.

A module names the instances the cluster depends on through a hook:

```go
// package cluster
type Infrastructure interface {
	Infrastructure(c *model.Cluster) []Instance
}
```

linstor names its controller and ovn its centrals. Your own module adds the rest, by a profile or however your configuration marks them. Every instance no module names is an app.

## `virga cluster poweroff`

Stops the apps and powers off every member, for maintenance. It doesn't evacuate: nothing could take the instances, and a restore would start a member's apps next to the infrastructure they need.

| Gate | Refuses when |
|---|---|
| a cluster to power off | nodes answer and none is in a cluster. `virga env stop` stops nodes that aren't clustered. Or nothing answers at any node's address, so whether a cluster runs can't be told. Or the cluster gives no list of its members, as without a quorum, and the refusal says why. |
| every member is `Online` | the cluster is already degraded, a member that is down included |
| every member answers at its address | nothing answers there from this machine or its name doesn't resolve, so nothing could tell later whether the member is off. Or its Incus doesn't answer yet, as while it starts: `node-3's Incus doesn't answer: <why>`. |
| the cluster's instances were read | the instance list couldn't be read, so the apps can't be told |

A resume meets a cluster that is going down, so the gates pass on what the operation already did, [Operations](2026-12-29-operations-design.md). A member whose power-off an earlier run began passes `every member is online` and `every member answers at its address`. The second goes by the plan's members, so one that was never asked has to answer even when the resume reads no cluster. The last one can, since a member without a quorum still answers `GET /1.0`, [Environments](2026-12-29-environments-design.md). Once any member's has begun, `a cluster to power off` and `every member is online` pass without a member list, since the last members lose the quorum as the others go and give none while they still answer. The plan then has no step that stops apps, since all of them come before the first power-off and so ran. An app that was started since goes down with its member, and Incus itself starts it again unless its `boot.autostart` says otherwise, [Environments](2026-12-29-environments-design.md). Before that a list that wasn't read is refused. Once any member's has begun, a member where something answers at the address while its Incus gives no answer, as one that started while the others are off, also gets the way out after what is wrong with it: `node-3's Incus doesn't answer: <why>. An Incus that starts while the others are off waits for them. Switch the others on and resume the operation, or abandon it and power node-3 off by hand`. A resume on a real cluster takes the members' addresses from its record then, whichever of them the remote names, and is refused when another cluster answers, [The model and checks](2026-12-29-model-and-checks-design.md).

A note names each member that boots another release at its next power-on. One has the apps it stops, and another the infrastructure it leaves running or that no module names any. Once an earlier run began a member's power-off it names no app: `the apps were stopped before the first member went off. One started since goes down with its member, and Incus starts it again with it unless its boot.autostart says otherwise`.

1. The hooks' entries while every app still runs. linstor clears the exact size of each volume that grew, since a stop can shrink it, [linstor](2026-12-29-module-linstor-design.md).
2. Keep the list of the apps that run, [The model and checks](2026-12-29-model-and-checks-design.md), in a step of its own before the first stop, so a kill between the stops loses nothing. An entry holds the app's `last_used_at` and its `boot.autostart.priority`. A list kept before, which no power-on cleared, adds its entries that still count, so a power-off that is run again keeps the apps its first run stopped. An entry counts while its instance is an app, is stopped and has the entry's `last_used_at`, which Incus sets only when it starts an instance, and one kept from before takes the app's current `boot.autostart.priority`. The others, started since or gone, are dropped. Incus lists an instance in `Error` while it can't reach its member, although it may be running. So the step first reads each app in `Error` again, through an online member, and takes what it answers, one it no longer has being gone. An app still in `Error`, or whose read fails, keeps an earlier entry unchanged. Without one it isn't listed. The step's line names each such app, `not known whether they run: <project>/<name>`, unless its `last_used_at` was read and is its entry's, since it may have run since that entry was made. The step is planned only when the cluster is formed and its instances were read, so a resume that reads no server leaves the list as it was, and so does a carried run whose instances weren't read, which asks no gate. The step only keeps a fact, so a command or a person that carries the power-off out finds the list kept, [Operations](2026-12-29-operations-design.md). Beside the list it keeps the project and name of each instance a module names as infrastructure, for the power-on, and the mark that a power-off made the list, `by_poweroff`. The mark stays while a power-on updates entries.
3. Stop the apps, one `boot.stop.priority` at a time from the highest, all of a priority at once. Each instance gets a clean stop within its own `boot.host_shutdown_timeout`, 30 seconds without one, then a forced one. The timeout is the one read right before the stop, which waits longer than the step's deadline for a longer one. A step's deadline is its longest timeout and a minute. A clean stop that got no answer, as when its connection is cut, may still be under way. So the step reads the app every 2 seconds until it is `Stopped`, it is gone or the clean stop's deadline passes, and only then stops it by force. It says so when it starts: `the connection broke while <project>/<name> was stopping, reading on until it is stopped`. A read that fails says nothing about the app, and the step reads again. A clean stop that Incus answered with an error is followed by the forced one at once. An app deleted since the plan or while its stop runs is passed over, with the line `passed over <project>/<name>, Incus no longer has it`. Incus refuses to stop a container in `Error`, and stops a virtual machine in `Error` by force, so an app in `Error` is stopped like any other. The list has no config for it, so its `boot.stop.priority` counts as 0. When Incus answers the forced stop with an error, the step reads that one app again. A forced stop that got no answer isn't one that failed. The step then waits for the app to be `Stopped`, and fails when it isn't within the step's deadline. A `GET` of one instance is answered by the app's own member, so `Error` there is the app's state, where in the list it can mean that the member couldn't be reached. An app still in `Error` is left as it is, `<project>/<name> is in Error and can't be stopped, left as it is`, and any other, or one that can't be read, fails the step. The step's `Done` takes an app in `Error` for stopped only once this run passed over it, so a resume before the first power-off tries its stop again. No app counts as stopped on a cluster that wasn't read, so no member is powered off before the apps were seen to stop.
4. The hooks' entries after the apps have stopped.
5. Power off each member through its own IncusOS API, `POST /1.0/system/:poweroff`, one after the other by name with the database leader last. Each is a step whose `Done` is that the member is off, within 15 minutes, so a resume skips the members that are off. The step's probe, [Operations](2026-12-29-operations-design.md), dials the member's own address.
6. A wait until every member is off, 15 minutes. The wait's probe dials every member's address at once.

Infrastructure instances aren't stopped by a step. They go down with their member and come back with it, unless their `boot.autostart` is false. A note names each such one: `default/linstor-controller has boot.autostart=false, so it won't start with its member. The power-on waits until someone starts it with incus start`.

Postcondition: nothing answers at any member's address.

The steps and the last wait go by one rule. A member is off when it was asked to power off and nothing answers at its address. The postcondition leaves the asking out, since a command or a person that carries the power-off out, [Operations](2026-12-29-operations-design.md), asks the members without the run knowing. A run that carries out the plan has passed the last wait by then.

- **It was asked** when this run's request went out or an earlier run began its step. One that wasn't is never off, however little answers.
- **A request that never left asks nothing, and neither does one that was refused.** When it fails on the name's lookup or on the connection, or is answered with an error, a 502 or 503 included, the step fails at once with that error. A resume knows it from the record's log, [Operations](2026-12-29-operations-design.md): the step hasn't begun, unless another run did ask the member, so the member has to be `Online` and answer again. When its power-off was answered with an error and nothing answers at its address now, the gate says so, with the last answer the log has: `node-2 answered 502 Bad Gateway to its power-off and doesn't answer now. Switch it on and resume the operation, or abandon it`. A 502 can come after the member accepted the request, [Assumptions about upstream](../../UPSTREAM.md). One that went out and lost its answer counts as asked. So does one whose process was killed between the step's start and its outcome, since nothing tells whether the request left.
- **A name that doesn't resolve isn't silence.** In the run that asked the member it counts as off, since the name server may have gone down with the cluster. When only an earlier run asked it, or a command or a person did, the check fails with `the name <name> doesn't resolve, so Virga can't tell whether <member> is off`.

The power-off steps and the last wait observe no cluster. A member that is off makes an observation wait out a timeout for each read of it, on its main listener, on its fallback listener and through the other members, and once two of three are off the last member's Incus answers the cluster's lists with a 503 after 10 and 20 seconds. The postcondition is the one observation of the whole cluster.

The members go one at a time, so the last one always shuts down without the database's quorum, and is asked without one. Its Incus still serves `/os` then, [incusos](2026-12-29-module-incusos-design.md). The 15 minutes come from the real cluster, where one member's API closed 2.5 minutes after it was asked and another's after 5.5, and the slow ones went last. A virtual member goes off within about a minute, and a power-off of three takes 82 to 89 seconds, [Phase 4: power and layers](2026-12-20-phase-4-power-and-layers-design.md). The last one stops answering about 35 seconds after its request, likely because Incus retries its role handover for 30 seconds at shutdown while it finds no leader, `handoverMemberRole` in `cmd/incusd/api_cluster.go` at 7.8.0. That is read in the source and not in a node's journal, so it is unconfirmed.

## `virga cluster poweron`

Starts the apps once every member is back on. On a real cluster the operator powers the machines on first. On a virtual one `virga env start` does.

| Gate | Refuses when |
|---|---|
| the cluster is formed and its instances were read | no cluster answers, or its instance list couldn't be read. The plan is decided from that list, and one that wasn't read would start nothing and call it done. |

Its list is the one the last `poweroff` of this cluster kept, or what the last `poweron` left of it, steps 4 and 5, or with `--all-stopped` every stopped app with its `last_used_at`. It starts the entries that still count, as poweroff's step `note the running apps` counts them, and those not read yet: the ones whose instance has the status `Error`, as Incus lists it, without its config or `last_used_at`, when it couldn't reach the member, and the ones on a member that isn't `Online` yet. The member's status alone isn't enough: once no heartbeat round was written for the offline threshold, 20 seconds, Incus compares each member's last round with the last one written, not with now. So after any stop of the whole cluster, a power cut included, every member whose last round is within that threshold of the last one written is `Online`, whether it answers or not, until the new leader's first round, which may come only once its own startup has finished. This is no cost of the quicker power-off alone, and a poweron after a power cut, step 5, meets it as well. `--all-stopped` lists the apps not read yet too, with no `last_used_at`, and an entry without one counts while its app is stopped. Their priority is Incus's empty one, so they start with priority 0. An instance whose location names no member is judged by its status and `last_used_at` as any other. Without a kept list it starts nothing, and a note says so and names `--all-stopped`. Another note names the stopped apps it leaves alone, marking those of the list that were started since the power-off.

What the power-off kept as infrastructure is no app of the power-on. A module may know an instance only once it runs, as linstor finds its controller by its address, so none may name it when the plan is made. Only a power-on goes by the kept infrastructure. A later power-off asks the modules anew, since an instance that was infrastructure once may be an app by then.

1. A wait until every member is `Online` and each pool was read on every member, so the cluster answers for each, 15 minutes, named `every member is online and answers for its pools`. Its report leaves out what Incus says, a member's message with its heartbeat's age and why the member list or a pool wasn't read, so it stays the same while nothing changes, and a timeout's diagnosis gives why each pool read failed. Its remedy, after 2 minutes without a change, restarts Incus through the IncusOS API, `POST /1.0/applications/incus/:restart`, on each member that isn't `Online` or whose pools weren't all read, which is every member when the members or the pools couldn't be listed at all, and whose last 50 lines of the `incus` journal show `Failed to get leader cluster member address`: stopping every member at once makes some database role handovers fail, and such a member stays stuck until its Incus restarts. When it restarted one, a report that still doesn't change for 10 minutes fails the wait, [Operations](2026-12-29-operations-design.md): a restarted member can stay `Online` for longer than 2 minutes before it serves its API. The 15 minutes still bound the wait: a member restarted more than 5 minutes into it has only what is left of them, the wait then ends as a timeout, and another power-on goes on from there. When no member needs it the wait runs on to its 15 minutes, and the remedy looks again after the next 2 minutes without a change, [Operations](2026-12-29-operations-design.md). On a real cluster the operator switches the machines on by hand, so a member can stay down for minutes, still booting or not yet switched on, and no remedy helps a member that isn't up. On the real cluster's power-on of 2026-10-24, Incus's startup also hung on two members for about 10 minutes until systemd restarted it. The remedy's 10 minutes are for a startup like that.
2. A wait `every member reaches the others`, [Environments](2026-12-29-environments-design.md), then one until every infrastructure instance is running, 10 minutes: each one a module names, and each one the power-off kept. An instance a module names that isn't in the cluster fails it. A kept one that the cluster no longer has is passed over. When it fails while one the cluster has doesn't run, it says how to go on: `Incus starts an instance with its member unless its boot.autostart is false. Start it with incus start and resume the operation`.
3. The hooks' entries once the infrastructure is running. linstor's hook needs its controller and ovn's its centrals, which are infrastructure, so infrastructure can't depend on anything a hook waits for.
4. Start the apps, one `boot.autostart.priority` at a time from the highest, all of a priority at once, an entry not read yet by the priority it kept. A step picks its apps once, when it begins, from what each instance says then, and names each other one that doesn't run: gone, started since the power-off, or in another state. One that is deleted while its start runs is left alone too, `left alone: <project>/<name>, it is gone`. It doesn't pick again on a retry, since Incus sets `last_used_at` partway through a start. A start that fails is tried again every 10 seconds within 10 minutes, because storage and networks come up at their own pace, and each try waits only for what is left of them. A start that still fails names what Incus last answered, since the last try can run out of time before Incus answers it. After a failed start the instance is read, and one that runs counts as started, so no Incus error text is parsed. The step reaches the cluster at any member, the `Online` ones first. It has no `Done` and sets `Again`, so a resume runs it again, and it picks again and starts what is left.
5. Remove the list, as it is kept when the step runs, so a second poweron starts nothing. The step is planned when there is a list or the plan starts an app, whose start may add one. A poweron run to make sure after a power cut would otherwise start apps from an old list, those stopped on purpose since among them. The step reads the instance of each entry. The entries of those in `Error` stay, and so do those that still count, as of an app that left `Error` after its start step ran, so nothing forgets an app the power-on didn't start: `kept for the next power-on: <project>/<name>, it is <status>`. One in `Error` stays with the `last_used_at` the step reads, unless that is empty, since a start that worked can leave the app in `Error` too, and it still counts then once the app is `Stopped`. The postcondition fails on one that is stopped, so its line goes on: `Resume this operation to start it`. What stays has no infrastructure, which runs by then, and no `by_poweroff`, so it doesn't say that the power-off left none running. This step sets `Again` too, so a resume runs the start steps and it again, which starts the app and removes its entry, and brings back none that an earlier run removed. An app that is broken for good is named by each power-on and fails none. A read that fails for another reason than the instance being gone fails the step, so the whole list stays for a resume.

**A failed start stays on the list.** One that fails after Incus has set the app's `last_used_at` leaves the app looking as if someone had started it since. So once a start step's starts have ended, it reads each app whose start failed. For one with another `last_used_at` than its entry's it keeps the entry with the new one, and adds it when the list lacks the app, as after `--all-stopped`. It does so whatever the app's status, since an app the start left in `Error` can be `Stopped` later, but never with an empty `last_used_at`. The other entries stay as they are, and so does the infrastructure kept beside the list.

**So does an app that runs after a failed start, until the list is removed.** Such an app counts as started, and the step doesn't fail for it. But Incus also reports `Running` while it cleans up after a container that ended, [Assumptions about upstream](../../UPSTREAM.md), so one read at that moment can be `Stopped` right after. The step keeps its entry with the `last_used_at` of the read that found it running, and an entry it can't keep gets a line and fails nothing. An app that is `Stopped` when step 5 reads it still counts, so the postcondition names it and a resume starts it. One that runs then leaves the list, so no later power-on starts it once someone stops it. That goes for one Incus is still cleaning up after as well, and the operation ends as done with it stopped. While a run that failed on another app leaves the list as it is, an app someone stops by hand looks like one that ended by itself, so the resume starts it.

**A start can go on after the step's time is up.** Incus reports an app as `Stopped` for as long as a start of it runs, and sets `last_used_at` late in it, so a read during a start tells nothing. When no answer of Incus says that the last start of an app ended, because its time ran out or a connection broke, the step waits up to 30 seconds more for that end before it reads the app. A start that works meanwhile is no failure. An interrupt ends the wait at once.

**A start it can't tell the end of is named.** A resume may take such a start for someone else's, when it sets `last_used_at` and fails later, and then leaves the app stopped. So the step's error says so for each app whose start still hadn't ended by Incus's answers, that couldn't be read after its start, as after an interrupt, or whose new entry couldn't be kept, and that `incus start` starts it then. Its entry stays as it was, or has what the read gave. A run that is killed during a start says nothing, and its resume may leave the app stopped as well.

**A resume goes by the entries as they are kept when it runs.** Its plan is built from the recorded model, [Operations](2026-12-29-operations-design.md), so a start step and the postcondition take the kept entry of an app where it isn't the one the plan had. An app that someone started and stopped between the failure and the resume has yet another `last_used_at` and is left alone. An entry that is still the one the plan had holds no app back from `--all-stopped`, which also starts those started since the power-off.

Postcondition: no entry it set out to start still counts. It can't tell an app that stopped right after its start from one that was left alone, since both are stopped with another `last_used_at`.

The hooks are `PowerOffer.AppsRunning`, while every app still runs and before their list is kept, `PowerOffer.AppsStopped`, once the apps have stopped and before any member goes off, and `PowerOner.InfrastructureRunning`, once the infrastructure runs and before any app starts. A power-off calls both of its hooks also when no cluster was read and on a resume after a member's power-off began, which `cluster.PowerOffBegan` tells, and the module decides what it adds then. A module that implements `Infrastructure` takes part in both: poweroff leaves its instances running and poweron waits for them. So one it names that isn't in the cluster fails the power-on, and one with a volume on LINSTOR refuses the power-off, [linstor](2026-12-29-module-linstor-design.md). A module that only names infrastructure and has no power hook is named in both operations' help all the same.

`virga env stop` and `virga env start` run these two operations on a virtual cluster, [Environments](2026-12-29-environments-design.md). The engine imports no module, so it defines an interface, `op.Power`, that gives it the two intents, and the cluster module implements it. Nodes that aren't clustered are stopped and started through the host. A layer's snapshot is taken with the members stopped, so every layer build from `clustered` up exercises both.

## Its part in the reboot

The cluster module implements `incusos.Rebooter`, so it takes part in `virga incusos reboot` and in each member's reboot in the update's roll, [incusos](2026-12-29-module-incusos-design.md).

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
| a member whose instances a module has all stop where they are, [incusos](2026-12-29-module-incusos-design.md) | the evacuation stops every instance on it, and why. It is the only note then, and goes by the plan's model, while the evacuation asks again when it begins |
| an instance list or pools that weren't read | what the evacuation moves and stops is unknown |
| volumes that weren't all listed | which instances a device keeps on the member and which are copied isn't known, besides the notes above |
| networks that weren't read | an instance on a bridge can stop where the notes above say that it moves |

A member with no instance has no note, only its line of the summary, `node-3: no instance runs on it`. A stopped instance that moves is named in the note on the move too. Incus may stop an instance in place all the same, [Limitations](../../ROADMAP.md#limitations).

Incus's `auto`, the default `cluster.evacuate`, moves an instance unless one of its devices can't move, and stops it then. Whether a device can move is its `CanMigrate`, `internal/server/device/` at 7.8.0, and an instance's `fixed_by` lists the devices that can't by the same rule:

- **A disk moves** when it is the root, on a remote pool, or one Incus makes up, `cloud-init:config`, `agent:config`, `tmpfs:` or `tmpfs-overlay:`. A custom volume on a local pool, looked up by its pool, project, member and name, moves when the device sets `dependent` or the volume `migration.follow_instance`, unless it is a filesystem volume of a stateful virtual machine. Any other disk, a host path for one, stays.
- **A NIC moves** when it names a network, and one of `nictype: bridged` when its `parent` names a managed network of the project `default` too. While the networks are unread every such NIC counts as movable. `none` and `tpm` devices move.
- **Every other device stays:** block devices, USB, GPUs and the rest.

The root counts as movable on any pool, so an instance whose root is on a local pool is copied to another member and copied back by the restore. On a real cluster the devices that stop an instance are the per-member ones. A probe's container stops, since its volume on the local pool `data` keeps it on its member, [The harness](2026-12-29-harness-design.md).
