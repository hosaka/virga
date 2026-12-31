# linstor

This design holds the state on 2026-12-29, the day `docs/SPEC.md` was split, with the changes of all phases up to then, of [phase 12b](2026-12-29-phase-12-a-running-cluster-design.md#phase-12b-linstor-comes-after-the-cluster-is-formed) and of [phase 12d](2026-12-29-phase-12-a-running-cluster-design.md#phase-12d-virga-starts-from-a-running-cluster).

The linstor module reads the cluster's LINSTOR and judges it. It brings LINSTOR to the members of a formed cluster and to a node that joins a cluster with LINSTOR, and it takes LINSTOR through an OS update, a member's reboot and a power-off.

A repository that uses LINSTOR lists `linstor.Module{}` with incusos and cluster, whose parts it reads, and has the module's section in its topology. `examples/cluster-linstor` is one. Without the section the module adds nothing to a node's seeds, to a bootstrap or to a join, and `virga linstor setup` is refused. The one exception is a gate that refuses a join while the cluster's Incus uses a controller, [below](#its-part-in-bootstrap-and-join). The module still reads and checks a cluster that has a controller.

## Its section of the topology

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
| `layout` | the IncusOS pool type of more than one drive, as for a pool of the cluster module, [cluster](2026-12-29-module-cluster-design.md) |
| `diskless` | the nodes without LINSTOR storage. They need no drive, and are satellites like the others. |
| `place_count` | how many replicas a volume has, 2 when it isn't set. At most the number of nodes with LINSTOR storage, so a topology with one such node sets 1. |
| `os_pool` | the name of the IncusOS pool on a member's drives, `linstor` when it isn't set |
| `storage_pool` | the name of LINSTOR's storage pool on it, `linstor` when it isn't set |
| `created_by` | `code` says that the repository's code creates the Incus pool on LINSTOR. Without the key the setup creates it, below. |

The names `os_pool` and `storage_pool` are for a cluster that Virga didn't set up, whose pools have names of their own. They can be the same. The volume on the IncusOS pool is `linstor` whatever the pool is called, as is its use, which IncusOS names. A section without the two keys reads as before and leaves every layer's key as it was.

A section Virga can't create on every node is refused by the gate `the linstor section`, which says why: no name for the pool, a negative `place_count`, a `created_by` other than `code`, a name one of the cluster module's pools has, a pool name of the list below, a drive that is in one of the cluster module's pools, a diskless node the topology lacks, no drives while a node isn't diskless, a drive that a node with storage lacks, a `place_count` above the number of nodes that aren't diskless, more than one drive and no layout, and an unknown layout. The count is judged with the default of 2 filled in: `place_count is 2, and 1 node has LINSTOR storage. Set place_count: 1 for volumes without a second replica`. For a wrong `created_by` it says `created_by is "tofu", and the only value is code`.

The names it refuses:

- **An `os_pool` that a pool of the cluster module is named,** since both would be the IncusOS pool of that name. ZFS tells case apart here.
- **An `os_pool` that ZFS takes for no pool:** one that doesn't begin with a letter, one with another character than letters, digits, spaces and `_ - . :`, `log`, and one that begins with `mirror`, `raidz`, `draid` or `spare`.
- **An `os_pool` of `local`,** IncusOS's own pool on the boot drive. The section's drives take a pool of another name, which needn't be the one the other members use, since a LINSTOR storage pool has a dataset of its own on each node.
- **A `storage_pool` that LINSTOR takes for no storage pool:** it takes 3 to 48 characters, the first a letter or `_`, the rest letters, digits, `_` or `-`, at least one of them a letter.
- **A `storage_pool` of `DfltDisklessStorPool`,** which LINSTOR has on every node.

LINSTOR compares names without case, and so does Virga with those of storage pools: one that LINSTOR lists as `fast` is the section's `Fast`.

**With `created_by: code`** the setup ends with a satellite on every member, and with a LINSTOR storage pool on every member that isn't diskless. The repository's code then defines the Incus pool on each member and creates it for the cluster.

- **The code gives `source` on each member's definition,** with the name of the pool's resource group in LINSTOR. That is the pool's own name unless the code sets `linstor.resource_group.name`. Code that leaves `source` out gets a cluster whose members differ: the member that took the create request has a source and the others have none, [Assumptions about upstream](../../UPSTREAM.md).
- **Nothing in Virga notices a member without the source.** The join's gates on the sources pass over the pool, because linstor answers its key. `cluster.PoolSources` compares the pools of the cluster section alone, [cluster](2026-12-29-module-cluster-design.md). No check of linstor reads a member's source. A volume on such a pool still got its replicas when it was tried. A node that joins later gets the source from Virga, so the members stay mixed.
- **A join while the code hasn't created the pool yet** makes the node a satellite once `storage.linstor.controller_connection` is set, with its storage pool unless it is diskless, below. The source that linstor answers is then for a pool that Incus doesn't have, and Incus doesn't use it, [Assumptions about upstream](../../UPSTREAM.md). The code defines the pool on the new member as on the others.
- **No example uses the key,** because the Incus provider at v1.2.1 can't carry code that defines a pool on each member, [Further work](../../ROADMAP.md#further-work).

**`virga init --cluster` reads the section from a running cluster,** [Phase 12d](2026-12-29-phase-12-a-running-cluster-design.md#the-linstor-section). `linstor.Import` writes it from the model when Incus uses a controller and has one pool on LINSTOR, and it leaves out each key that has its default. It writes no section when LINSTOR isn't set up, when Incus has no pool on LINSTOR or several, and when the section can't express the storage that LINSTOR has. The output of the command then says why, and that the section has to be written by hand.

## What it observes

- The controller: its address from `storage.linstor.controller_connection`, its version, and the instance and member it runs on.
- Every satellite: the address and the connection status LINSTOR has for it, its storage pools but `DfltDisklessStorPool`, which every one has, and the IncusOS pool under each storage pool that is a ZFS dataset, `os_pools`.
- Every resource: its replicas, each volume's disk state, its peer connections and replication states, whether it's in use.
- Every volume definition: its size, whether that is exact, and the minor of its DRBD device when LINSTOR gives one. Of one with an exact size also the device's size on every member with a replica.
- What Incus has in its pools of the driver `linstor`, the volumes and snapshots of every project, by the names LINSTOR has for them.
- Per Incus pool of that driver: the name of its resource group in LINSTOR, `resource_groups`, and the storage pools that group places on, `places_on`, empty for one that places on any.
- Every resource group: its place count, `place_counts`. A group without a place count has no entry.
- Per node of the model: the satellite version staged for the next boot, whether `incus-linstor` is pinned, whether the node's LINSTOR service is switched on, whether the topology's section lists it as diskless, and the IP addresses of its address in the topology.
- What the module kept, the instances that ran on a member before its reboot, below.

The controller, the nodes and Incus's lists are read side by side, each read within 30 seconds. Incus lists a volume's snapshots by the volume, so those of 10 volumes are asked for at once, and none after one failed. What can't be read is recorded with the reason, and the rest is read all the same. When one of the controller's lists can't be read, all of them are empty and the reason is one, since a replica without its satellite says little. Without a formed cluster the part has the section, the nodes and what the module kept alone.

- **The controller is read directly,** at the address Incus has for it, from where Virga runs. An address without a scheme is `http`, and one without a port has 3370, as Incus reads them. An IPv6 address without either needs no brackets. Virga takes nothing from the shell's `LS_*` variables, but one of them that names a file that can't be read leaves the controller unread.
- **The key takes several addresses** separated by commas. Each controller is asked for its version at once, within 5 seconds, and the first in the key's order that answers is the one Virga reads and changes. When none answers, the controller is unread with each one's reason.
- **A controller on `https`** is verified as Incus verifies it, by `storage.linstor.ca_cert` alone when that is set and by the system's roots otherwise. The certificate the Incus client stored for the remote plays no part. Without the CA nothing is verified in an environment or in the bootstrap of a real cluster. With `storage.linstor.client_cert` set, Virga presents that certificate with `storage.linstor.client_key`. It reads the three from the cluster's `GET /1.0` each time it connects, and the key reaches no model, record, log or error. Incus shows the key to an admin alone, so for any other client, and when the key isn't set, such a controller is unread, `storage.linstor.client_key isn't set or isn't shown to this client`.
- **The controller's instance** is the one that has the address of the connection, or an address that the host name there resolves to where Virga runs. Of several controllers it goes by the one that answered. An instance of the project `default` comes before those of other projects.
  - **One request looks for it,** `GET /1.0/instances?recursion=2` over all projects, which has every instance's addresses. While every instance is stopped there is none.
  - **The run's later observations take it from the one that found it** while the connection stays and the cluster lists the instance. A search that found none settles that only when every instance that runs and may have an address showed one, `instance_settled`. Which may have one goes by its expanded devices, [ovn](2026-12-29-module-ovn-design.md). Later observations of a controller that answered then look again only once other instances run. Without the field each one looks. With several controllers each observation looks, since another may answer.
  - **It isn't known,** `instance_unread` with the reason, when the name doesn't resolve, when several instances have the address and none of them is in `default`, `several instances have the address 10.0.0.5: a/x and b/y`, and when none has it and Incus gives no state of one that isn't stopped, as of one on a lost member, or leaves out one that runs, as one that moves meanwhile.
  - **An instance that runs and shows none of the addresses it may have doesn't make it unknown,** it only keeps the search from settling. So a controller in an instance that has no address yet reads as one in no instance, until an observation sees the address.
- **The size of a DRBD device** isn't in LINSTOR's API. A volume whose definition has `DrbdOptions/ExactSize` can have grown past that size, and shrinks back when every replica goes down. So Virga reads `/sys/block/drbd<minor>/size` on every member with a replica of such a volume, a diskless one too, since its device has the size as well. While no volume has an exact size it asks nothing.
  - **It reads the file in a container,** over SFTP, since IncusOS has no shell and `/sys` in a container has the host's devices. A virtual machine's `/sys` is its own. Incus's file pull can't read there, since a file of `/sys` says that it has 4096 bytes whatever it has. The file has the size in sectors of 512 bytes, the model in KiB.
  - **One connection to a member is enough.** The first of its running containers that answers, by project and name, gives the sizes of all its volumes. One that refuses the connection, breaks it or takes over 10 seconds is passed over. A connection that ends before SFTP's handshake does is tried once more on the same container first, since Incus can connect to an SFTP server that is just exiting, [Assumptions about upstream](../../UPSTREAM.md). The 10 seconds are for both tries and all the reads through that one container, so a member with very many exact volumes behind a slow link can give no size, and the operation that needs it is refused. The members are read at once and all within 30 seconds, after the controller's lists.
  - **A size that wasn't read** has its reason by member, in `devices_unread`: `no container runs there`, why the last container tried gave nothing, with its name, why the instances weren't read, or what is wrong with that one device's file. A size of 0 is such a reason, since a device has none until it has a disk or a peer to take it from. `LINSTOR gives no minor of its device` is one too, and then no file is read. A minor of 0 counts as none, since LINSTOR numbers its devices from 1000 by default.
- **The staged satellite** is the first word of the application's `friendly_version`, `1.35.3 [202612151427]`. IncusOS changes it as an update is staged, before the reboot, so it is the satellite the next start runs and not always the running one.
- **A service that is switched on** doesn't say that the satellite runs. IncusOS reports no state for it, so whether it does is LINSTOR's word, the connection status.
- **A replica's peers** are DRBD's connections, which it names by hostname. They are translated through each node's `NodeUname` property to LINSTOR's names.
- **A replica whose satellite gives no state** has none in the model either: whether it is in use is unknown, and not false.
- **A pool's resource group** is the one its `linstor.resource_group.name` names, and the one of the pool's own name while that is unset. What it places on is LINSTOR's word, the group's `storage_pool_list` in `GET /v1/resource-groups`. Incus's `linstor.resource_group.storage_pool` doesn't tell, since the group stays as it was when that key is unset. A pool whose group LINSTOR doesn't list, or whose config wasn't read, has no entry in `places_on`, and none has one while the controller's lists weren't read.
- **Names in LINSTOR** follow Incus's driver: the type `containers`, `virtual-machines`, `images` or `custom`, then the pool's `linstor.volume.prefix`, `incus-volume-` by default, then the name, with the project before it for a custom volume and for an instance outside `default`. A resource without Incus's `Aux/Incus/type` isn't Incus's.

Of LINSTOR's properties the model has the ones named here and no other, since a property can hold a secret.

## Checks

| Check | Holds when |
|---|---|
| `Synced` | Every satellite is `ONLINE`, or `VERSION_MISMATCH` on a member of the cluster, and no replica is being deleted. On the online ones every disk is `UpToDate`, or `Diskless` on a replica that has the flag `DISKLESS`, every peer is connected and every replication state is `Established`. A `StandAlone` connection means waiting won't help. On a topology with the section LINSTOR also lists every member of the cluster as a node, below. |
| `SatelliteOnline(member)` | the member's satellite is `ONLINE`. Of one at `VERSION_MISMATCH` it says `node-1 runs another satellite than the controller until it reboots`. When the member has another version staged than the controller's, as after a power cut that booted it, a reboot changes nothing and it says to bring the older of the two to the newer one: `node-1's satellite is 1.36.0 and the controller 1.35.3. Bring the controller to 1.36.0`, or `Bring node-1's satellite to <version>`. Of a node that LINSTOR doesn't list it says `LINSTOR has no node node-2`, or for a member on a topology with the section what `Synced` says of one member, below. |
| `SizesRead` | Of every volume with an exact size a size was read that counts, below. The check fails per volume, with why the reads failed and the links to bring back or the members to start a container on. A volume without a replica has no device and is left out. |
| `NoDrift` | `SizesRead` holds and no DRBD device grew past the exact size of its volume |
| `Idle` | no resource is in use. A replica whose satellite gives no state may be, so the check fails and names the satellite's status. |
| `UseKnown` | it is known of every replica whether it is in use. A satellite at `VERSION_MISMATCH` gives no state of its replicas until its node reboots, so for one that has replicas the check says to reboot the node first with `virga incusos reboot <node>`, and that waiting won't help. When the node has another version staged than the controller's it says what `SatelliteOnline` does instead. |
| `Agrees` | Incus and LINSTOR know the same volumes and snapshots, resources Incus didn't make left out |
| `StagedMatchesController(member)` | the satellite the member starts at its next boot is the controller's version |
| `ControllerAnswers` | the controller answers and every member has its version staged. A member with another version staged means waiting won't help. |
| `Described` | The linstor section describes the cluster: Incus has the section's pool on LINSTOR with its place count, and each member has the storage that the section gives it, below. It holds on a topology without the section. |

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
- **While `storage.linstor.controller_connection` is unset,** `Synced`, `Idle`, `UseKnown`, `Agrees`, `SizesRead` and `NoDrift` hold on a cluster whose topology has no linstor section. On one whose topology has it they fail, and `Described` with them, with the way on: `storage.linstor.controller_connection is unset, so LINSTOR isn't set up on this cluster. Bring the controller and run virga linstor setup`. `SatelliteOnline`, `StagedMatchesController` and `ControllerAnswers` fail on either, with `storage.linstor.controller_connection is unset` alone.
- **Between bootstrap and the setup** a cluster has the section and no controller. That is a normal state, and the module adds nothing to a power-off, a power-on, a reboot or an update there. `virga status` shows `linstor.synced`, `linstor.agrees` and `linstor.described` as failed with the text above.
- **Between the controller and the setup** the key is set and LINSTOR lists no member. Every real cluster is in that state for a time, and it stays there when the setup is refused or given up. So on a topology with the section `Synced` fails while LINSTOR doesn't list every member of the cluster as a node. One sentence names those members in the order of their names, and the way on comes once: `LINSTOR doesn't list node-1, node-2 and node-3. Run virga linstor setup`. For one member it is `LINSTOR doesn't list node-2. Run virga linstor setup`. `Described` fails with the same sentence and compares nothing else until LINSTOR lists every member.
  - **The rule goes by LINSTOR's list of nodes and not by its storage pools.** The setup registers every member, a diskless one too, and a join registers its node before the node joins. So on a cluster that is set up no member is unlisted while nothing runs.
  - **Waiting won't help,** since nothing but the setup registers such a member. That is so only once the controller's lists were read. Lists that weren't read are a failure of their own, which waiting can fix.
  - **A power-off, a reboot and an update are refused at once** by their gate on `Synced`, with the way on, and an update with nothing to do by `whether each member has to reboot is known`, below. So is `virga env stop`, which runs the power-off. `virga env stop --force` runs none.
  - **A power-on says the same words.** Its wait `every member's satellite is online` fails with them at once. Beside them it has a sentence for each member whose satellite is listed and not `ONLINE`.
  - **A member that is removed from LINSTOR before it is removed from the cluster** fails `Synced` until it is gone from the cluster too.
- **A controller that gives no answer or no lists is reported by one gate** of an operation, and those that need it beside that one aren't judged, [Operations](2026-12-29-operations-design.md). That gate is `LINSTOR is in sync` in a power-off and an update, `whether each member has to reboot is known` in an update with nothing to do, `LINSTOR is in sync for <member>'s reboot` in a reboot alone, and in a join `<node>'s satellite is the controller's version`, in a bootstrap that of the first node that joins. In `virga linstor setup` it is `the controller answers`, and for a controller that gives its version alone the first gate that needs the lists. A gate with a reason of its own, such as a node that isn't ready, is refused with that beside it. So is each gate of a join or a bootstrap that needs the lists of a controller that gives its version alone.
- **A power-off, an update or a member's reboot planned without the controller's lists is refused at once,** since the plan can't pass once they are read. The gate on `Synced` waits for a controller only where the plan has them, as on a resume.
- **`linstor.synced`, `linstor.agrees` and `linstor.described`** are the checks the module lists as commands, `virga linstor synced`, `virga linstor agrees` and `virga linstor described`, [Command line interface](2026-12-29-cli-design.md). `virga status` and `virga linstor status` run all three.

**`linstor.Described` compares the section with the cluster.** No operation has it as a gate. It names each difference:

| Difference | Text |
|---|---|
| Incus lacks the section's pool | `Incus has no pool remote. Run virga linstor setup`, or with `created_by: code` `Incus has no pool remote, which the topology leaves to the code of this repository. Apply that code` |
| the Incus pool has another driver | `the Incus pool remote has the driver zfs, and the topology has it on LINSTOR` |
| another place count | `the pool remote has the place count 3 in LINSTOR, and the topology gives it 2` |
| a member in `diskless` has a storage pool | `the topology lists node-3 in diskless, and LINSTOR has storage there, linstor` |
| a member outside `diskless` has none | `LINSTOR has no storage pool on node-3, and the topology doesn't list node-3 in diskless. Run virga linstor setup, or add node-3 to diskless` |
| a member has another storage pool than the section's | `LINSTOR has no storage pool linstor on node-1, which the topology gives it. It has fast there` |
| the storage pool is on another IncusOS pool | `LINSTOR's storage pool linstor on node-1 is on the IncusOS pool tank, and the topology puts it on linstor` |
| that IncusOS pool has another type or other drives | the texts of `cluster.described`, [cluster](2026-12-29-module-cluster-design.md#clusterdescribed), with the same limit on a drive that holds no data |

- **It compares LINSTOR's storage on the members also while Incus lacks the pool,** because the setup makes that storage before anybody creates the pool.
- **It passes over what Virga couldn't read.** While the controller's lists weren't read, that is everything, and `Synced` fails there. It also passes over a member that the topology lacks, which `cluster.described` names.
- **Waiting fixes none of these failures,** `model.WontRecover`. The one exception is a cluster that didn't list its members, `model.ErrMembersUnread`.

## The status

`virga linstor status` shows the LINSTOR version of every node, the version of the controller and the version that the coming update brings, [The module interface](2026-12-29-module-interface-design.md). Its `Observe` is `incusos.ObserveOffers`, which asks the images servers what they offer, [incusos](2026-12-29-module-incusos-design.md#the-status).

| Column | Value |
|---|---|
| `SATELLITE` | the version of the satellite on the node's disk. The node runs it after its next start. `-` when the node has no `incus-linstor` or wasn't read. |
| `PINNED` | `yes` or `no`, and `-` where `SATELLITE` is `-`. An update lifts the pin to stage the new satellite and sets it again. |
| `RUNS` | the version that the satellite runs now, by the table below |
| `CONNECTION` | the status of the controller's connection to the satellite, such as `ONLINE`. `-` when the controller's lists weren't read or don't have the node. |
| `STORAGE` | the storage pools that LINSTOR has on the node, comma-joined, and `-` for none |

Virga works `RUNS` out from the model and doesn't read it from the node. LINSTOR's controller keeps a connection only to a satellite of its own version, and a satellite of another version reads `VERSION_MISMATCH`, [Assumptions about upstream](../../UPSTREAM.md).

| The satellite is | `RUNS` |
|---|---|
| `ONLINE` | the controller's version |
| `VERSION_MISMATCH`, and the node's `SATELLITE` is another version than the controller's | the node's `SATELLITE`. The node started it already, as after a power cut. |
| `VERSION_MISMATCH`, and the node's `SATELLITE` is the controller's version | `not <the controller's version>`. The satellite still runs what it had before the new one was staged, and the model doesn't have that version. |
| anything else, or the controller's version isn't known | `-` |

The lines under the table, in this order:

- **`controller`** has the controller's version and where it is: `1.35.3, the instance linstor-controller of the project default on node-1`. Without a known instance it has the value of the key in the instance's place, `1.35.3, at 10.0.0.50`. While `storage.linstor.controller_connection` is unset it is `none, storage.linstor.controller_connection is unset`. When the controller wasn't read it is `not read: <reason>`.
- **`reboot`** is there once for each node whose `RUNS` differs from its `SATELLITE`, where neither of the two is `-`: `node-2 runs 1.35.3 and has 1.36.1 on its disk, which its next reboot starts`. For a node whose `RUNS` is `not <version>` the text is `node-2 runs another satellite than the 1.36.1 on its disk, which its next reboot starts`.
- **`next update`** is always there, with one of the texts below.

| Case | Text of `next update` |
|---|---|
| The update brings a newer version than the controller's | `brings LINSTOR 1.36.1 with IncusOS 202612300210. The controller is 1.35.3`, and then one of the endings below |
| The update brings the controller's version | `leaves LINSTOR at 1.35.3, which IncusOS 202612300210 has too` |
| The update brings an older version than the controller's | `brings LINSTOR 1.35.3 with IncusOS 202612300210, older than the controller's 1.36.1. An update refuses that` |
| [incusos's status](2026-12-29-module-incusos-design.md#the-status) has `none` or `not known` for the release | the same text as incusos's line. For an images server that wasn't read, `virga incusos status` has the reason on its last line. |
| The release is known and its satellite's version isn't | `not known, the LINSTOR version of IncusOS 202612300210 wasn't read: <reason>`, or without the reason when there is none. When no member staged that release's satellite and the provider doesn't offer the release, it is `not known, no member staged the satellite of IncusOS 202612300210, and the members' provider doesn't offer that release`. |
| The controller's version isn't known, and the coming one is | `brings LINSTOR 1.36.1 with IncusOS 202612300210. The controller wasn't read` |
| `storage.linstor.controller_connection` is unset, and the coming version is known | `brings LINSTOR 1.36.1 with IncusOS 202612300210. Incus uses no LINSTOR controller` |

- **A newer version ends with who upgrades the controller.** The status looks among the loaded modules for those that are a `linstor.ControllerUpgrader`, below. With one the text ends with `, and the module controller upgrades it`, with the module's name, and with more than one `, and the modules a and b upgrade it`. Without one it ends with `, and no loaded module upgrades it. The update then stops before the first reboot, at its wait "LINSTOR's controller runs the staged version"`.
- **The status names the module and doesn't ask it.** Whether the module adds a step for this update shows only in the plan, so `virga incusos update --dry-run` has the last word.
- **The version is the one that the plan of an update names,** since both take it from the same function. The release in the text is the one that has that satellite. It can be newer than the release in incusos's status, when a newer release came out after every member staged that one.
- **The text says nothing of the pins.** `PINNED` shows them.

On a topology without the linstor section the status is the same. The columns have `-` where a node has no satellite, and `next update` says `not known` with the reason, or the version when a member has the application.

## Its part in the OS update

LINSTOR refuses a satellite whose version differs from its controller's, even by a minor release. Upstream's answer is to pin `incus-linstor`, and the update is built around the pin: the members stage the OS, then each stages its satellite, the controller is upgraded once, and the members reboot into satellites that match it.

It adds nothing on a cluster whose `storage.linstor.controller_connection` is unset. A Virga without the linstor module refuses the update and the reboot of a cluster whose members run `incus-linstor`, by the gate `no node runs incus-linstor`, [incusos](2026-12-29-module-incusos-design.md). So does a repository that doesn't list the module.

**Before anything is staged,** on a first run only, since an earlier run can have left a member unpinned or its volumes behind:

| Gate | Refuses when |
|---|---|
| `incus-linstor is pinned on every member` | a member doesn't pin the application: `node-2 doesn't pin incus-linstor, so the check would move its satellite off the controller's version`, with the `PUT` that pins it. Or a member has no satellite staged, or it wasn't read. |
| `LINSTOR is in sync`, within 10 seconds | `Synced` fails |

With `--stage-only` that is all, and `LINSTOR is in sync` is what refuses it while the controller gives no lists. An update with nothing to do has neither gate, with `--stage-only` too, and `whether each member has to reboot is known` refuses it then, [incusos](2026-12-29-module-incusos-design.md). Beside either one `the order among members holds` isn't judged.

**What the plan says of LINSTOR's version.** The version the update brings is that of the satellite a member has from the update's release or a newer one already, or else that of the satellite in the release the provider offers, [incusos](2026-12-29-module-incusos-design.md). The two differ when a newer release came out after the members staged theirs, since the members stage the satellite of what is offered then. The summary compares it with the controller's:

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

The version isn't known when the plan is made, so its step takes `linstor.StagedVersion` of the run's newest model, the one version every member has staged. `linstor.ControllerUpgraded` is the check for its `Done`: every member has staged the satellite of the update's target or of a newer release, and the controller answers with that version. Where no offer names a target, the release each member has staged takes its place. Its failure says how the update goes on, below. The step has to expect a controller that is down, as an install that was cut short leaves it, and should have a `Deadline` of 5 minutes, as the wait of entry 5 has, since a step without one gives the new controller a minute to answer. Without a module that answers the hook the update stops at the wait of entry 5, and is resumed once the version it names is installed. That is how a cluster whose controller Virga can't reach is updated. The module takes part in `virga incusos update` through linstor, which says so with `op.Through`, [The module interface](2026-12-29-module-interface-design.md).

What `linstor.ControllerUpgraded` says when the step has run and it still doesn't hold:

- **A controller that wasn't read:** how to start one that is stopped, as the waits say, below.
- **An older controller, and a newer one:** what the wait of entry 5 says of it.
- **A member with the satellite of an older release than it has staged:** `No member was rebooted. Run virga operation abandon and the update again, which stages it`. The member staged that release by itself while the update ran, and the pin left its satellite as it was. A resume keeps its target and has nothing to stage there. `incusos.StartOver` gives the sentence, with what the next update needs first, [incusos](2026-12-29-module-incusos-design.md).

The module of `examples/cluster-linstor` adds one step, `upgrade LINSTOR's controller`, which runs the script of its setup again in the controller's instance, at the new version, and gives the controller 5 minutes to answer. The script repairs an install that was cut short, at the version it was given. `dpkg --configure -a` sets up packages that are only unpacked, and one that is half installed, as a full disk can leave it, is installed again, since the script names `linstor-controller` and `linstor-common` at their exact version. Only where apt refuses that, for a package that lacks a dependency, does `apt-get install --fix-broken` run first. It may remove nothing, and both packages are pinned to the version, since apt would take the newest and LINSTOR's database doesn't go back. An install that fails ends the step with apt's and dpkg's last lines, `failed to write (Disk quota exceeded)` among them for a full disk. A version that `packages.linbit.com` lacks fails it with `packages.linbit.com has no linstor-controller 1.36.0`. No member has rebooted then and the old controller runs on, so the update is resumed once the repository has the version. An instance that is stopped fails it before the script runs, `linstor-controller isn't running. Start it with incus start <remote>:linstor-controller, then resume the operation`, and on a member that is `Evacuated`, where Incus starts none, with `incus cluster restore <remote>:<member>` in place of the start.

Of several controllers in `storage.linstor.controller_connection` the update judges the one that answers first.

**The members it reboots** are the update's, those that don't run the target, and three more kinds that do:

- **One whose staged satellite is from an older release than the one the update stages,** the target or a newer one that another member staged a satellite of another version from. It got the release without this update, as from `virga incusos reboot` after `--stage-only`. Left out it would stay on the old satellite, with the controller on the new version.
- **One whose staged satellite is of another version than the controller's.** An update that was abandoned before the controller's upgrade leaves it so. Its satellite may still run at the controller's old version and be `ONLINE`, and is at `VERSION_MISMATCH` once the controller is upgraded. While the controller's version isn't known this isn't judged. Where the controller is the newer one, the next update stops at entry 2 unless a newer release brings a satellite as new. So the reason ends `, and it can't go back`, and the way on is `The next update does that once a release has the satellite 1.37.0 or a newer one`.
- **One whose satellite is at `VERSION_MISMATCH`,** as an update that was abandoned after the upgrade can leave it. The new update then reboots that member alone.

Whether the satellite of the newer release is of another LINSTOR version is known only once it is staged, so a member of the first kind can be rebooted for one of the same version. That happens to it once, since it has the release's satellite from then on. A newer satellite that another member staged already tells its version, so one of the same version reboots no other member.

**When it can't tell** whether a member that runs the target is of one of these kinds, the gate `whether each member has to reboot is known` refuses the update, [incusos](2026-12-29-module-incusos-design.md):

- **The controller's lists weren't read.** The gate says why once for all members, then how to start a controller that is stopped. An update planned without them is refused at once, since its order among the members stays unknown.
- **The member's satellite is away,** neither `ONLINE` nor at `VERSION_MISMATCH`: `whether node-2 has to reboot for its satellite isn't known, it is OFFLINE. Bring the satellite back`. A satellite of another version than the controller's reads `OFFLINE` for up to 10 seconds at a time, so the gate gives it as long. At `VERSION_MISMATCH` the refusal says that its member has to reboot, and a new update reboots it. At `ONLINE` the update goes on.
- **LINSTOR doesn't list the member.** On a topology with the section the gate says `whether node-2 has to reboot for its satellite isn't known, LINSTOR doesn't list node-2. Run virga linstor setup`. Without the section it says `whether node-2 has to reboot for its satellite isn't known, LINSTOR has no node node-2. Register it with linstor node create node-2 <address>`. The address is the member's first IP address, at which a join registers it, and is left out while none is known.
- **What the member has staged wasn't read,** since that can be the satellite of an older release.

An update that has something to do has gates that give such a reason too. `LINSTOR is in sync` has it for the lists, for a satellite that is away and, on a topology with the section, for a member that LINSTOR doesn't list. `incus-linstor is pinned on every member` has it for what is staged. While one of them has every reason, that one is refused and this gate isn't judged. `LINSTOR is in sync for <member>'s reboot` isn't judged either while `LINSTOR is in sync` is refused, so a reason is given once, however many members are rolled. Where the reasons aren't all one gate's, as on a topology without the section with a satellite that is away beside a member that LINSTOR doesn't list, this gate is refused with all of them, and the other one with its own again. At `VERSION_MISMATCH` a satellite counts as in sync, so then this gate alone keeps the update from leaving its member behind.

**At its end** the module is asked of every member again, for the postcondition `no member is left to reboot`, [incusos](2026-12-29-module-incusos-design.md). It fails while a member is of one of the kinds above, even with its satellite `ONLINE`, and while the module can't tell, as of a satellite that is away. A newer OS release that a member staged by itself after its reboot is no reason, since its satellite is pinned and stays the one of the update. Neither is a satellite of a newer release than the target when it is of the same version, as when a release came out between two members' satellites.

**The order among members:** those with LINSTOR storage come first, the controller's member last among them, then the diskless ones. A diskless member needs its peers on the controller's version to attach its volumes again. While the controller's lists weren't read the module can't tell this order, and the update's gate on it isn't judged, [incusos](2026-12-29-module-incusos-design.md).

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

4. Only for the member that the controller's instance runs on: `readmit <member>`, [incusos](2026-12-29-module-incusos-design.md), and `start LINSTOR's controller on <member>`. Nothing starts on a member that is `Evacuated`, and Virga can't put a step between two starts of an ordinary restore, so the apps would start before there is a controller to give them their disks. The readmission makes the member `Online` and starts nothing itself. Once the controller runs, Incus finds its LINSTOR pool again and starts what ran on the member, [Assumptions about upstream](../../UPSTREAM.md), so the apps can be up before the restore of entry 8.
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
- **A replica can be used** when it is up to date or reaches one that is, and when it and the replicas it reaches are more than half of the resource's, the tie breaker counted, and more than half of those with a disk. DRBD opens no replica without a quorum, so a restore before that fails to start the app. A restore that failed can lose that the app ran, and the next one then leaves it stopped, [Assumptions about upstream](../../UPSTREAM.md).
- **A restore isn't started on a tie,** which is exactly half of the replicas with a disk and the tie breaker. A tie breaker keeps a quorum and doesn't give one, and a member that has just booted has none. It takes a second lost member to get there, or a link that is down between the member and the one with the other copy, so an ordinary reboot isn't held back.

**An app that fails in Incus's own start is started again.** On the controller's member Incus starts what ran there before Virga's restore, entry 4. An app whose container ends during such a start is recorded as stopped, [Assumptions about upstream](../../UPSTREAM.md), and the restore leaves it. So Virga goes by a list of its own.

- **The list** has the instances that run on the member before its evacuation, by the run's newest model, without the controller's own. Only the wait `every member but <member> is online` is between the two. It is kept, [The model and checks](2026-12-29-model-and-checks-design.md), in place of any that an abandoned reboot left, and removed once each of them runs again or is gone. A resume makes it anew until the evacuation has begun, and goes by it from then on. When the instances weren't read the step fails, with nothing evacuated.
- **An instance that is in `Error` is read again,** by itself, before the list is kept. Incus lists all that is on a member in `Error` while the member it was asked through can't connect to that one, whether it runs or not, and passes a read of one instance on to its member. One that runs goes into the list, one that is stopped, gone or on another member by then doesn't. One that can't be read fails the step, which names it and why, `what Incus lists in Error on node-1 wasn't read: default/app: ...`, with nothing evacuated. One that its own member has in `Error` doesn't hold the reboot up, which may be what cures it. It isn't in the list, and the step says so, `running on node-1: default/web, not known whether they run: default/app`.
- **Each one that doesn't run is started,** all at once, on the member it is on by then, and the step says so, `started: default/app, it didn't run`. One that runs isn't touched, on this member or on another.
- **It counts as running once two looks in a row, 10 seconds apart, find it so,** with no start between them. An app can end again right after its start, as one whose database isn't up yet, and Incus lists one as `Running` too while it cleans up after one that ended, [Assumptions about upstream](../../UPSTREAM.md). A start that fails or doesn't last is tried again every 10 seconds within a minute, since Incus may be trying the app at that very time. After the minute nothing is started any more and the app is only looked at, so one that the last start or Incus itself brought up still counts. It fails at the first look after the minute that doesn't find it running: with what Incus said to the last start, with `default/app: it was started and stopped again`, or with `default/app: it stopped again` where Virga had nothing to start. A look after the minute that gets no answer fails it too, with the read's own error.
- **A start that hangs takes longer than the minute.** One that Incus accepted and doesn't end is waited for up to 10 minutes.
- **One that fails keeps none of the others down.** The step then fails, names each app that didn't start with what Incus said, and leaves the list. A resume starts what is left, also when its earlier run finished the restore. It fails again while an app doesn't start, also for one that the plan's model has as stopped, which `what ran on <member> runs again` passes over. No wait on the controller comes before the step on such a resume, so the failure says how to start a controller that gave no lists, as the waits do, below.
- **One that is gone** is left alone, `left alone: default/app, it is gone`.
- **An app that someone stops by hand during the reboot is started again.** Virga goes by what ran before the evacuation, as Incus's restore does for what the evacuation stopped. Incus itself leaves an app that was stopped by hand, and Virga can't tell it from one whose start failed, since Incus records both as stopped.
- **Neither step has a `Done`.** The apps can run before the start as after it, so the record decides whether it ran. A command or a person that carries the reboot out does both steps, and Virga keeps no list then, [Operations](2026-12-29-operations-design.md).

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
- **At most one replica of a resource in a pass,** and a remedy that fixed something doesn't run again in its wait, [Operations](2026-12-29-operations-design.md). The second of two that are behind gets its turn in the next wait with the remedy, or on a resume. The wait `<member> can be restored` takes the member's own replica first, since that is the one its restore needs. Where that one can't be taken, and in the wait after the restore, it is the first by the node's name.
- **It activates whatever the deactivation answered,** after an interrupt too, so no replica is left down. A deactivation that was sent and got no answer counts as a fix, [Operations](2026-12-29-operations-design.md).
- **The pass goes on to the next resource** when the deactivation was taken or got no answer, and the activation worked. A request without an answer can take 30 seconds, so after one each further resource is read anew from the controller, and its replica is taken only when it still can be. When the lists can't be read the pass ends, and the run's log says why.
- **An activation that failed ends the pass and fails the wait,** since the replica may be down. The failure has the `linstor resource activate` to run by hand. A deactivation that LINSTOR refused ends the pass and fails the wait too, also when the activation worked.
- **A deactivation that couldn't be dialed ends the pass,** with the replica as it was. Where the activation couldn't be dialed either, the wait goes on too, and the run's log says that nothing was sent. When the pass re-attached no replica before that one, it counts as no fix, and the remedy gets another turn after the next 5 minutes without a change.

**The waits say how to go on when they fail.** Where the controller gave no answer or no lists, they say how to start one that is stopped, `If LINSTOR's controller runs in an instance that is stopped, start it with incus start, or on a member that is Evacuated with incus cluster restore <remote>:<member>, and resume the operation`. Those between the reboot and the restore name `incus cluster restore <remote>:<member>` for what can't wait.

## Its part in powering off and on

The module names the controller's instance as infrastructure whenever it knows it, so a power-off leaves it running and a power-on waits for it, [cluster](2026-12-29-module-cluster-design.md). It adds nothing else on a cluster whose `storage.linstor.controller_connection` is unset, and nothing to a resume once a member's power-off began, since the controller may be off by then.

**In a power-off,** after the cluster module's gates:

| Gate | Refuses when |
|---|---|
| `LINSTOR's controller is known`, within 10 seconds | it isn't known which instance the controller runs in, `instance_unread`. The plan would stop it as an app. When Incus gives no state of an instance that may be it, the refusal goes on `Delete it if it is broken for good and start the power-off again`, and on a resume `Delete it if it is broken for good` before how the operation goes on. It refuses at once when the instance is known now and the plan doesn't leave it running, since the plan was made before that. |
| `no infrastructure has a volume on LINSTOR` | an instance that a module names as infrastructure has a volume in a pool of the driver `linstor`: `default/ovn-central is infrastructure and has a volume in the LINSTOR pool remote. Move it to a local pool first`. A power-off leaves it running, so the wait for `Idle` below could never hold. Or the pools weren't read, so which are on LINSTOR isn't known. Where no instance refuses it while the gate above can't tell which one the controller runs in, it isn't judged and waits on that gate. |
| `LINSTOR is in sync`, within 10 seconds | `Synced` fails. The time is for a satellite that connects anew, and on a resume for a controller that does. |
| `every member starts the controller's satellite` | `ControllerAnswers` fails, since each member boots what it staged. This gate has no time and refuses at once, since a member that staged another version doesn't change it by itself. |
| `whether each replica is in use is known`, within 10 seconds | `UseKnown` fails. The wait for `Idle` below could never hold, so this refuses while the apps still run. |
| `the size of every exact volume was read` | `SizesRead` fails on the model the plan was made from, a resume's recorded one too. On a resume the containers have stopped, and none may be left to read a size through. A container started since doesn't change the record, so the refusal then ends in `Abandon this operation and start the power-off again`. |
| `no volume grew since this was planned` | a volume grew that the plan doesn't clear: `containers/incus-volume-app grew since this was planned. Start the power-off again`, on a resume `Abandon this operation and start the power-off again`. The plan stays the one made from the first model, while the gates can hold on a later one, [Operations](2026-12-29-operations-design.md). Or the controller's lists weren't read. |

**The refusals say how to go on.** The apps still run on a first run, so the report is enough there. Only where the controller's lists weren't read does `LINSTOR is in sync` go on `If LINSTOR's controller runs in an instance that is stopped, start it with incus start and start the power-off again`. On a resume the apps may be stopped:

- **Where the controller's lists weren't read,** `LINSTOR is in sync` ends in `Abandon this operation and run virga cluster poweron`. The power-off may have stopped the controller as an app, and the power-on says how to start it.
- **Any other refusal** ends in `See to what the report names and resume the operation. If the apps have to run before that, abandon it and start those that are stopped with incus start`. It doesn't name the power-on, which starts no app before LINSTOR is in sync either. Where LINSTOR isn't in sync, only the gate of that name says it.
- **The two gates on the sizes,** and the one on the controller when its instance is known now, end in `Abandon this operation and start the power-off again`, since the plan can't change any more.

1. While every app still runs, `clear the exact size of <volume>` for each volume that had grown in the model the plan was made from, by name. It deletes `DrbdOptions/ExactSize` from the volume's resource definition, with `PUT /v1/resource-definitions/<name>` on the controller. Done once the definition has no exact size or is gone, by lists that were read.
2. After the apps have stopped, a wait `LINSTOR is in sync` for `Synced`, 5 minutes, and a wait `no replica is in use` for `Idle`, 2 minutes. Each says how to go on when it fails. The first: `The apps are stopped. LINSTOR has to be in sync before a member goes off and before an app starts again. See to what the report names and resume the operation`. The second: `Stop what still uses them or see to the satellite the report names, and resume the operation. Once it is abandoned, virga cluster poweron starts the apps again when LINSTOR is in sync`. Where the controller's lists weren't read, both say `The apps are stopped. Abandon this operation and run virga cluster poweron`.

A note says so when no instance shows the controller's address: `no instance of this cluster shows the address of LINSTOR's controller, 10.0.0.5. If one runs it all the same, it is stopped as an app unless a module names it as infrastructure`. When that happens the first wait after the stops fails, and on a resume the gate `LINSTOR is in sync` refuses before it. Both say to abandon the operation and run the power-on. A module of the repository that names the instance as infrastructure keeps it running, [cluster](2026-12-29-module-cluster-design.md).

Of several controllers in `storage.linstor.controller_connection` only the one that answers is left running. Others that run in instances are apps, which the power-off stops and the power-on starts.

- **The clear comes before the first stop,** since a stop can already bring the old size back. When an app stops on a member without a disk of its volume, Incus deletes the diskless replica there, and LINSTOR rewrites the configuration of its peers. With the exact size still set DRBD then takes the device back to it on every member, under an instance that has it open too, and nothing is refused.
- **A volume that comes up again with its exact size** has its old size after every member was off. When one member alone restarts, that member attaches at the old size, goes `Inconsistent` and its connection goes `StandAlone`.
- **With the exact size cleared** the replicas stay connected and `UpToDate`, and the device keeps its size through the power-off and the power-on.
- **The exact size isn't set again.** LINSTOR takes it only before a replica is deployed. Incus's driver leaves a definition without it as well: it deletes the property when it resizes a volume, `resizeVolume` in `internal/server/storage/drivers/driver_linstor_utils.go` at 7.8.0.
- **A clear that fails** fails while every app runs, and a resume goes on with it.
- **A virtual machine's two volumes** are in one definition, so one step clears both.

**In a power-on,** once the infrastructure is running and before the first app starts: a wait `every member's satellite is online` for `SatelliteOnline` of every member, 5 minutes, then a wait `LINSTOR is in sync` for `Synced`, 15 minutes. No app starts before both hold, so a controller that was stopped as an app has to be started by hand. When either wait fails while the controller's lists weren't read, it says how to go on: `If LINSTOR's controller runs in an instance that is stopped, start it with incus start and resume the operation`. After any other report it says `No app was started. LINSTOR has to be in sync first. See to what the report names and resume the operation. incus start starts an app that can't wait`, without its first sentence once an earlier run began to start apps.

## `virga linstor setup`

With the section in the topology, every node's seeds name the application `incus-linstor`, [Installing IncusOS](2026-12-29-installing-incusos-design.md). Bootstrap forms the cluster without LINSTOR, below. The setup then brings LINSTOR to every member of the cluster, on a real cluster and on a virtual one. The controller is yours to bring, since where it runs is yours to decide.

A real cluster takes these steps, in this order:

1. `virga cluster bootstrap`
2. The controller, by the person's own means. At the end `storage.linstor.controller_connection` names a controller of the version that the members have staged. `virga linstor setup --dry-run` tells that version: while the key is unset the command is refused, and the refusal names it.
3. `virga linstor setup`
4. The person's own apply of the whole code, with everything that uses the Incus pool on LINSTOR.

An environment takes the same steps in one operation of the repository's own module. Its plan brings the controller and then calls `linstor.Entries(p, c, linstor.SetupArgs{})`, which adds the gates, steps, waits and postconditions of the setup. `linstor.StagedVersion(c)` is the version that the controller needs, the one every member has staged, and before there are members the one every node has.

`examples/cluster-linstor` has such an operation, `virga controller setup`, and builds its layer `platform` with it. The operation makes the controller's instance and points Incus at it by applying the repository's tofu code in part, `tofu.Entries` with targets, [tofu](2026-12-29-module-tofu-design.md). It installs the package with a script in between, [Working with your HCL](2026-12-29-seam-design.md), and it applies the whole code after linstor's entries. A real cluster refuses the operation because of those applies.

**The command has one gate of its own,** `the controller answers`, and then these entries. The gate refuses when `ControllerAnswers` fails. While the key is unset it says `storage.linstor.controller_connection is unset. Set it to the address of a controller of version 1.35.3, incus config set <remote>: storage.linstor.controller_connection=http://<address>:3370, and run virga linstor setup again`. The gate isn't one of the entries, because every gate of a plan is judged before the first step, [Operations](2026-12-29-operations-design.md). A plan that brings the controller in its steps can't pass it.

The setup works on the members of the cluster. A node of the topology that is no member yet gets its part when it joins, below.

| Gate | Refuses when |
|---|---|
| `the linstor section` | the section is one Virga can't create, above, or the cluster has no topology or one without the section. Or a member of the cluster is no node of the topology, since the topology says which nodes are diskless: `node-9 is a member of the cluster and no node of the topology, so the linstor section doesn't say what storage it has. Add node-9 to the topology, or remove the member`. Or a value of `--wipe` is one the setup doesn't take, below. The entries have nothing else then. |
| `every member is online` | the list of the members wasn't read, or a member isn't `Online`. The setup changes each member, so it waits for none. Without the list the entries have nothing after this gate. |
| `every member runs incus-linstor` | a member has no satellite staged, or its application wasn't read. The refusal says how a node gets the application: `POST /1.0/applications` on its IncusOS API, or an image `virga incusos media` builds for this topology. |
| `one satellite version` | the members have different satellites staged, or that of one isn't known. When they differ the refusal has each member's version. |
| the drive rule of [cluster](2026-12-29-module-cluster-design.md), for each drive of the section on each member that isn't diskless | a drive boots the node or belongs to another pool |
| `LINSTOR lists no old storage pool on <member>`, for each member | LINSTOR lists the storage pool `<storage_pool>` on the member, and the member's IncusOS has no pool `<os_pool>`. The refusal names the ways out, below. In order: it holds while the key is unset. It refuses a member that wasn't read or isn't ready yet, with the reason. It holds for a member that has the pool, whatever LINSTOR lists. For any other, a diskless one too, it refuses when the controller's lists weren't read, with the reason, and then goes by what they have. |
| `the pool <pool> can place on <member>`, for each member that isn't diskless | LINSTOR's resource group of the Incus pool places on storage pools and `<storage_pool>` isn't one of them. The refusal says how to name it, below. It holds while the key is unset, for a group without such a list, and for a pool the model has no `places_on` of, as before the setup creates it. It refuses while the controller's lists weren't read, with the reason, on a resume too. And it refuses when the group isn't known, since Incus gave no config of its pools: `the resource group of the pool remote isn't known, what Incus has in the LINSTOR pool wasn't read: <why>`. The first of these gates has that reason, and the others wait on it. |

Then a wait, `the controller answers`, for `ControllerAnswers` within 5 minutes. In `virga linstor setup` it holds at once, since the gate of that name did. A controller of another version ends it at once, since waiting doesn't change that. While the key is unset the wait runs out with the text of the gate, which ends `and resume the operation` here.

For each member, in the order of the names and in a section of the plan with the member's name:

1. The member's storage, [incusos](2026-12-29-module-incusos-design.md): `create pool <os_pool> on <member>` and `create volume <os_pool>/linstor on <member>`, each done as the table there says. A drive that `--wipe` names is erased first.
2. `enable <member>'s satellite`: read the node's LINSTOR service, `GET /1.0/services/linstor` on its IncusOS API, and send it back by `PUT` switched on, every other field as the node gave it. A service that is on already is left alone, since IncusOS answers any `PUT` by stopping a running satellite and taking its DRBD devices down. Done once the service is switched on, whether or not the satellite runs yet.
3. `pin <member>'s incus-linstor`: read the application, `GET /1.0/applications/incus-linstor` on the same API, and send its config back by `PUT` with `pin_current_versions` set, every other field as the node gave it. One that is pinned is left alone. A pinned application is skipped by a check for updates, so no check takes the satellite off the controller's version. Done once the application is pinned.
4. `register <member> in LINSTOR`: `POST /v1/nodes` on the controller, a node of type `SATELLITE` under the member's name with one interface `default`, at the first of the node's IP addresses, port 3366, unencrypted. Done once LINSTOR lists a node of that name at one of the node's IP addresses.
5. A wait, `<member>'s satellite is online`, for `SatelliteOnline` within 2 minutes. When it runs out on a satellite that is `OFFLINE`, which may not have started, it says so: `The satellite may not run. GET /1.0/debug/log?unit=linstor-satellite on node-1's IncusOS API has its journal`.
6. `create LINSTOR's storage pool on <member>`: the storage pool `<storage_pool>` of the kind `ZFS_THIN` on the dataset `<os_pool>/linstor`. Done once LINSTOR lists a storage pool of that name on the node, whatever its kind or its dataset. So a node rebuilt under its old name at its old address is taken as registered, with the storage pool LINSTOR listed for it before, where the gate `LINSTOR lists no old storage pool on <node>` doesn't refuse it first.

Then for the cluster, unless the section has `created_by: code`:

7. `define the Incus pool <pool> on <member>`, for each member: `POST /1.0/storage-pools?target=<member>` with the driver `linstor` and the pool's name as the `source`, because Incus gives the pool's resource group in LINSTOR that name. The step reads the pool first and sends nothing when Incus has it defined on the member. Done once the member has the pool in any status but `Unknown`.
8. `create the Incus pool <pool>`: `POST /1.0/storage-pools`, a pool of the driver `linstor` on the storage pool `<storage_pool>`, `linstor.resource_group.storage_pool`, with the section's `place_count` as `linstor.resource_group.place_count`. Done once the pool is `Created` for the cluster. A pool that a failed create left `Errored` is created again without config, as bootstrap does for a pool of the cluster section, [cluster](2026-12-29-module-cluster-design.md).

The postconditions are `every member's satellite is online` and, unless the section has `created_by: code`, `the pool <pool> is created on every member`.

- **A second run passes over what is there** and sends nothing for it, since every step has its rule for done. That is also how the section comes to the topology of a cluster that got LINSTOR by hand.
- **A cluster that got its members without LINSTOR** takes the section and the setup too. Its nodes need the application first, and the gate `every member runs incus-linstor` says how they get it.
- **The source is sent on each member's definition,** because a member that is defined without one has none afterwards, [Assumptions about upstream](../../UPSTREAM.md).
- **The storage pool waits for `ONLINE`.** The satellite listens 2 to 4 seconds after its service is switched on, and LINSTOR takes the registration before that. It refuses a storage pool until the satellite is `ONLINE`, with `The satellite does not support the device provider ZFS`.
- **IncusOS makes the volume `linstor` with encryption off,** as every volume of the use `linstor`, while a pool's other volumes have the pool's encryption. Its source gives the reason that LINSTOR doesn't support encryption, `incus-osd/internal/rest/api_system_storage.go` at `f64ffc4`. No node's dataset was looked at.
- **`ZFS_THIN` and not `ZFS`,** which reserves a volume's whole size. On a 4 GiB drive it refused a volume of Incus's default size, 10 GiB, with `Not enough available nodes`.
- **A diskless member** has no drive gate, no storage steps and no storage pool. It is switched on, registered and waited for like the others, and the Incus pool is defined on it with its source.
- **A node that LINSTOR lists already** is registered when its address there is one of the node's own. At any other address the step fails, and a resume fails with it until the entry is gone: `LINSTOR lists node-3 at 10.0.0.13, not at 10.0.0.23. If that is a node that is gone, remove it with linstor node lost node-3 and resume the operation`. LINSTOR takes a node by its IP address, so a node whose address in the topology is a name is registered at the first address the name has where Virga runs.
- **A node without the pool that LINSTOR lists,** a rebuilt one or a member whose pool IncusOS couldn't load at boot, would get a new, empty dataset where LINSTOR still lists the storage pool and the replicas it had. What LINSTOR does with those isn't verified, and the bad case is a replica that looks healthy and isn't. The gate `LINSTOR lists no old storage pool on <node>` refuses it, in a join as in the setup: `LINSTOR lists the storage pool linstor on node-3, and node-3 has no IncusOS pool linstor. For data that exists nowhere else, import the old pool with its key, POST /1.0/system/storage/:import-pool, and run this again. Otherwise remove LINSTOR's entry and its replicas there with linstor node lost node-3 on the controller, and run this again, with --wipe node-3:<drive> for a drive that still holds the old pool`. An import that fails, on a wrong key for one, may cost a member whose pool couldn't be loaded the key it has stored for it, as read in IncusOS's code and not tried, [Assumptions about upstream](../../UPSTREAM.md). A node that is diskless in the topology isn't offered the wipe. The gate looks at LINSTOR's storage pool `<storage_pool>` alone, so a node that LINSTOR lists with a storage pool of another name, one made by hand, passes. A new node passes too, since LINSTOR lists no storage pool on it. Once the key is set, it passes only when the lists were read. A node that has its pool from the run being resumed passes whether they were read or not.
- **A pool that places on other storage pools** than `<storage_pool>` would never have anything placed on the one that the setup or a join makes. The gate `the pool <pool> can place on <node>` refuses it. A join says `the pool remote places on LINSTOR's storage pool fast, and a join gives node-3 one named linstor, which remote would never place on. Name it in the linstor section, storage_pool: fast, with os_pool for the IncusOS pool it is on`. The setup says `and the setup gives` where a join says `and a join gives`. Of several storage pools it says to name one of them, and gives the first. The gate `LINSTOR lists no old storage pool on <node>` passes a node whose old storage pool has another name than the section's.
- **A plan that brings its controller can't see what that controller lists.** Its gates are judged while the key is unset, and the last two of the table hold then. If the controller has a kept database, the nodes it lists at their addresses are taken as registered, with their storage pools, on new datasets. A resume refuses only those that have no pool `<os_pool>` yet. So remove the entries of a kept database by hand, `linstor node lost <node>` for each node, before Incus is pointed at its controller.
- **A resume of such a plan is refused once the key is set and the controller gives no lists,** by the first gate that needs them. The wait for the controller isn't reached, so get the controller to answer first.

## Its part in bootstrap and join

**In bootstrap** the module has the gate `the linstor section`, which refuses a section that Virga can't create, above, before the cluster forms. The founder gets no step and no wait of LINSTOR, and the bootstrap gets no postcondition. Each other node gets the part of a join, below, which has no step while the key is unset and none for a node that is a member already. While `storage.linstor.controller_connection` is unset, as in every first bootstrap, the plan has a note: `storage.linstor.controller_connection is unset, so the cluster forms without LINSTOR. Its satellites wait for virga linstor setup, which needs LINSTOR's controller`. A bootstrap that is run again once the key is set has LINSTOR's steps for a node that is no member yet, and for no other. The members get LINSTOR from the setup.

**In a join,** a bootstrap's joins included, the module's part comes before the node's own storage and the join. It goes by the key and by the members in the model that the plan is made from. A bootstrap's model is from before its first step, and a resume plans from the recorded model. So when the key is set in the recorded model, a join that is resumed after its node joined still has the node's steps of LINSTOR and finds them done.

**On a topology without the section** a join has one gate of the module, `LINSTOR has a section, for <node>`, and only while the key is set and the node is no member. It refuses the join: `node-4 can't join: storage.linstor.controller_connection is set and the topology has no linstor section, so the join can't register node-4 with LINSTOR. Write the section, and run this again`. Without the section the join has no step of LINSTOR, so without the gate the node becomes a member that LINSTOR doesn't list. The gate holds once the node is a member, since its join is done.

**While the key is unset there,** the node joins without LINSTOR, and the setup makes it a satellite later. The part has two gates and no step:

| Gate | Refuses when |
|---|---|
| `the linstor section, for <node>` | as bootstrap's |
| `LINSTOR has no controller yet, for <node>` | the key is set on the cluster by then: `the plan joins node-3 without LINSTOR's steps, since storage.linstor.controller_connection was unset when it was made, and the key is set now. Abandon the operation and run it again. The new plan makes node-3 a satellite first`. It holds once the node is a member, since its join is done and the setup brings its LINSTOR. |

The plan of `virga cluster join` also has the note `storage.linstor.controller_connection is unset, so node-3 joins without LINSTOR. Its satellite waits for virga linstor setup, which needs LINSTOR's controller`. A bootstrap has its own note once.

**While the key is set there and the node is a member already,** the part is the gate `the linstor section, for <node>` alone. The join of that node is done, and the setup brings LINSTOR to the members. So a bootstrap that is run again between the controller and the setup has no step of LINSTOR for them.

**While the key is set there and the node is no member,** it becomes a satellite before it joins:

| Gate | Refuses when |
|---|---|
| `the linstor section, for <node>` | as bootstrap's |
| `<node>'s satellite is the controller's version` | the node has another version staged than the controller's, or none, or either of the two wasn't read, `the controller wasn't read: <reason>`. The refusal of another version has both versions and the way out: `node-3 has satellite 1.35.3 staged while the controller is 1.36.0. The join needs node-3 to have 1.36.0 staged`. Of a node with the newer one it goes on `, or the controller upgraded to 1.36.0`. It offers no older controller, since LINSTOR's database goes back only from a copy. The first such gate of a plan has why the controller gave no answer or no lists beside any reason of the node's, since the others wait on it. |
| `LINSTOR lists no old storage pool on <node>` | as the setup's |
| `the pool <pool> can place on <node>` | as the setup's. It also refuses what the next gate does. A diskless node has the next one in its place. |
| `the pool <pool> has a source for <node>`, for a diskless node | the `source` that the join would answer, below, may not be the pool's resource group, which Incus refuses. Either the group isn't known, with the text of the setup's gate. Or a resume's plan has another one than the pool has: `the plan joins node-3 with the source remote for the pool remote, but the pool's resource group is lab now, so Incus would refuse the join. Abandon the operation and run it again. The new plan has the right group`. It holds once the node is a member, and where Incus has no pool on LINSTOR yet. Of a bootstrap's joins the first one's gate on the pool has the reason, and the others wait on it. |
| the drive rule, for each of the node's drives of the section | as the setup's |

Then steps 1 to 6 of the setup, for the node.

**For the join itself** the module answers the Incus pool's `source` on the member in each of these cases, the name of its resource group in LINSTOR. That is the pool's `linstor.resource_group.name`, which Incus sets to the pool's own name when it creates a pool without one, and the pool's own name where Incus has no such pool yet, as before the setup creates it. Incus gives the joining member the cluster's config of the pool, and refuses a `source` that differs from that group. For a pool that the cluster lacks it doesn't use the answer. Incus takes a join that doesn't answer it too, and the member then has no `source` for the pool.

- **The satellite is online before the join,** since Incus mounts its pools as a node joins, and the driver's mount fails unless LINSTOR has a node of the member's name that is `ONLINE`. Incus registers no satellite itself. A bootstrap that is run again to add a node to a cluster with LINSTOR needs this too, so the part doesn't go by whether the plan is a bootstrap's. It is also why a plan from before the key was set is refused by `LINSTOR has no controller yet, for <node>`.
- **A diskless node** has no drive gate, no storage steps and no storage pool here either, and has the pool's `source`.
- **A rebuilt node joins by hand** with `virga cluster remove <node>` while the lost one is down, the reinstall, and `linstor node lost <node>` on the controller.
  Then comes `virga cluster join <node>`, with `--wipe <node>:<drive>` for each drive that still holds an old pool, the cluster module's and linstor's alike, [cluster](2026-12-29-module-cluster-design.md). A node reinstalled before its old member was removed is powered off for `virga cluster remove`, which refuses a member that answers. This way wasn't run on a cluster. It rests on LINSTOR taking the node in `linstor node lost`, and the gate that stops a join which skips that step rests on LINSTOR still listing the storage pool of a node it can't reach.
- **When the key is unset again after the plan was made,** the gates that need the controller hold, and `register <node> in LINSTOR` fails at once with the words of the setup's wait. By then the node has its IncusOS pool and volume for LINSTOR, unless it is diskless, and its service is switched on, which the resume finds done.
- **A bootstrap that is run again with the key set while no controller answers** is refused while a node is still to join, by the gate `<node>'s satellite is the controller's version` of the first such node, and the other nodes' aren't judged. When the controller gives its version and no lists, the gates on the storage of such a node refuse it, `the pool <pool> can place on <node>` for one. When every node is a member already, the bootstrap doesn't need the controller.
- **A join that is given up after the registration** leaves the node in LINSTOR, and no operation takes it out. `linstor node lost <node>` does, by hand.

## `--wipe` for its drives

The setup creates LINSTOR's pool on a member, and a join does on the node that joins while the key is set. Each erases a drive first when `--wipe <node>:<drive>` names it, unless the drive is in that pool already.

- **`virga linstor setup`** takes a drive of the section on a member that isn't diskless. Its gate `the linstor section` refuses any other value: `--wipe node-2 isn't <node>:<drive>`, `--wipe node-9:linstor names node node-9, which is no member of the cluster`, or `--wipe node-2:data names drive data, which the linstor section of topology cluster-linstor doesn't have on node-2`.
- **`virga cluster bootstrap` and `virga cluster join` refuse a drive of the section while the key is unset,** because they create no pool for LINSTOR then: `node-1:linstor is a drive of the linstor section, and virga linstor setup creates its pool. Give --wipe node-1:linstor to that command`. The module says so as a `cluster.WipeRefuser`, [cluster](2026-12-29-module-cluster-design.md).
- **While the key is set they take the drives of a node that joins,** which the module names as a `cluster.DriveOwner`. They still refuse those of a node that is a member already, is ready and has no pool `<os_pool>`, with the same words, since no bootstrap and no join creates the pool on a member. That is so for every member between the controller and the setup.
