# Phase 12: Virga on a cluster that runs already

A repository whose cluster was built without Virga starts to use it. Its topology comes from the cluster, its infrastructure code runs on a virtual copy, and Virga says before an update what that changes. Without this phase the topology can't describe every such cluster, the code may have to be changed or worked around, and the way in is by hand.

The stages are in the order in which they hold up a test of the repository's code on a virtual cluster, each with a plan of its own. 12a and 12b come first. 12d is last and needs 12a, since an import is only as good as what the topology can describe. 12c needs none of the others.

## Phase 12a: a pool differs from node to node

This stage is built, and [cluster](2026-12-29-module-cluster-design.md) and [incusos](2026-12-29-module-incusos-design.md) have what it brought. The problem below is that of a Virga without the stage.

**The problem:** Incus wants every pool on every member and lets only a few of its keys differ between them, `source` among them. So where one node holds the drives of a pool, each of the others contributes a small volume on its boot drive, in IncusOS's own pool `local`. The cluster module's section can describe neither half. Its pools are on drives that every node has, and none can be a volume in `local`.

Incus can have a pool named `local` too, and the topology has no place for it either. When a node has no Incus seed, or one that asks for the defaults, IncusOS makes it on `local/incus`. Virga's seeds switch the defaults off, [Installing IncusOS](2026-12-29-installing-incusos-design.md) and [incusos](2026-12-29-module-incusos-design.md), so a node that Virga installs has IncusOS's pool of that name and not Incus's.

A repository's code can also create its Incus pools itself, those that differ from node to node too. It defines the pool on each member with that member's source, and then creates the pool for the cluster. The section has no word for that. Bootstrap creates every pool that the section lists, and an apply fails on a pool that is there already.

This is where it fails, as read in the code and not tried:

- **A join** answers Incus with the source of each pool that the topology lists, and of another one only where a module of the repository does. For a ZFS pool without a source, Incus refuses the join on IncusOS with `Loop backed pools aren't supported on IncusOS`, `Create` in `internal/server/storage/drivers/driver_zfs.go` at 7.8.0.
- **A virtual copy** has the pools of its topology alone, so infrastructure code that uses another one without creating it fails there.

**Delivers:** a topology that describes a cluster with such a storage node. A virtual copy of it has its pools, and a node that joins gets its own source for each. A pool can be left to the repository's code. Virga then prepares the storage under it on each node and answers the join for it. Nobody has to describe Incus's pool `local`.

### The section

A pool gets three keys, `in_local`, `local_quota` and `created_by`:

```yaml
modules:
  cluster:
    pools:
      - name: data
        driver: zfs
        drives: [data]
        in_local: [node-2, node-3]
        local_quota: 20GiB
        created_by: code
```

| Key | What it says |
|---|---|
| `name` | the name of the Incus pool. It can't be `local`, since the IncusOS pool of a node with drives has the pool's name, and `local` is IncusOS's own. With `in_local` it must be a letter, then letters, digits, `_`, `.`, `:` or `-`. |
| `driver` | the driver of the Incus pool, whoever creates it. It is required on every pool and must be `zfs`, because the storage that Virga prepares under a pool is a ZFS volume and no other driver can use one. |
| `drives`, `layout` | the drives of the pool and the type of the IncusOS pool on them, for the nodes that `in_local` doesn't list. Each of those nodes must have each drive. When `in_local` lists every node, a pool can have no drives. |
| `in_local` | the nodes that have the pool as a volume in IncusOS's pool `local`. linstor's `diskless` lists nodes the same way, [linstor](2026-12-29-module-linstor-design.md). |
| `local_quota` | the quota of that volume, a size above zero with a unit, such as `20GiB`. Without the key the volume has no quota. The key is refused without a value, and on a pool without `in_local`. |
| `created_by` | `code` says that the repository's code creates the Incus pool. Without it, bootstrap creates the pool. |

Both names are fixed. On a node with drives the IncusOS pool is named after the pool and the source is `<pool>/incus`. On a node in `in_local` the volume is named after the pool and the source is `local/<pool>`. No key names either otherwise. A running cluster with other names is a question of 12d.

`cluster.Settings` has an exported method, `Source`, that returns the source of a pool on a node. Bootstrap, the join and the check use it, so the rule for a source is in one place. A repository's Go can call it with its own topology.

The linstor section builds its IncusOS pool from drives and a layout as before. It gets none of the three keys in this stage.

### What Virga does for a pool

Virga prepares the storage under every pool of the section, on every node, before Incus needs it. On a node with drives that is the IncusOS pool and its volume `incus`. On a node in `in_local` it is one step, which creates the volume `<pool>` in `local` with the quota, through `POST /1.0/system/storage/:create-volume`. Once the volume is there, the step is done.

A node in `in_local` always has that step, with or without a quota. Incus creates a missing dataset itself and sets `incusos:use=incus` on it, so without a quota the step does nothing that Incus doesn't do. It is there for three reasons:

- A missing or broken `local` fails before the join and not inside it. A join that fails on a pool leaves the node's certificate trusted and its other pools created, [cluster](2026-12-29-module-cluster-design.md).
- The plan shows what goes on the boot drive, before a real cluster is asked to confirm.
- There is one path to build and test, and not one for each case.

What happens to the Incus pool depends on `created_by`:

| | Without `created_by` | `created_by: code` |
|---|---|---|
| Bootstrap | creates the Incus pool on the founder, with the founder's source | has no step `create pool` for it |
| A join of bootstrap | answers with the node's source | sends nothing for the pool, since the cluster doesn't have it yet |
| A join after the apply | answers with the node's source | answers with the node's source |

So a join answers for the pools of the section that the cluster has, each with the source that the topology gives the node. A join of bootstrap can't read which pools the cluster has, because bootstrap plans from a model of the time before the cluster formed. It goes by `created_by`, as the table says. A join's wait and its postcondition go by the pools that the cluster has too, and the postcondition of bootstrap by the pools that Incus lists. So a pool that waits for the code fails none of them.

### A pool that the section lacks

Incus's pool `local` is the case, and the rule holds for any pool. Take a pool of the cluster that the section lacks and that no module answers for. When every member has the same source for it, the join sends that source. When the sources differ, a gate refuses the join and says that the topology has to describe the pool. The section can't list a pool named `local`, so for that one the gate says that a module has to answer the join.

Incus forwards the read of a pool to its member, so a member that is down has no source in the model. The gate passes over a member that isn't `Online`, as the gate on the releases does, [cluster](2026-12-29-module-cluster-design.md), so a cluster with a lost member can still take a node. When the source of an `Online` member wasn't read, or no member's source was read, it refuses.

Virga adds no volume step for such a pool. It isn't storage that Virga prepares. When the pool is created on the node, Incus creates `local/incus` there.

Virga never makes Incus's `local`, on a real cluster or on a virtual copy. Code that creates the pool runs on a copy as it is. Code that expects the pool from IncusOS's defaults fails on a copy, and the docs say so. The defaults make more than the pool: the volumes `backups`, `images` and `logs` with the server's settings for them, the default profile's root disk, and the network `incusbr0` with the profile's `eth0`, `applyDefaults` in `incus-osd/internal/applications/app_incus.go`. If a cluster with the defaults needs a copy that gets all of that, it is a later stage.

### The check on the sources

A wrong source in the code doesn't fail by itself. When the code names a dataset that isn't there and the pool above it exists, Incus creates the dataset. The apply passes, and a later join answers with another source.

So the model keeps the `source` of each pool on each member, from the request that reads the pool's status there. A check compares it with the topology, for every pool of the section that the cluster has, whoever created it. It is part of `cluster.Healthy`, the check behind `virga status` and `virga cluster healthy`, and the package also exports it under a name of its own. So a wrong dataset in the code is found on a copy the first time a test or a person asks whether the cluster is healthy after the apply.

Modules and tests use `cluster.Healthy` as a gate, so every such gate refuses while a source differs. A pool that Virga created never differs. A running cluster whose pool has other names than the two above can't have that pool in its section before 12d, and a topology without a section has nothing to compare.

A join has the check as a gate, over the members that the cluster has and that are `Online`. A join that answers with the topology's source while the other members have another one makes the cluster uneven without a word. The gate says which member differs, and the topology or the code is corrected first.

The check reads `source` and not `volatile.initial_source`. Incus leaves `source` as it was given for a dataset, the only kind of source that Virga prepares. It rewrites `source` for a loop file and for block devices, and neither of the two keys matches the topology then, so the check fails, as it must. `source` is also the key that the join answers.

### The gates, the drive rule and `--wipe`

- The gate `topology` also refuses a node in `in_local` that the topology lacks, a node that is listed twice, a pool named `local`, a pool with `in_local` whose name isn't a letter, then letters, digits, `_`, `.`, `:` or `-`, a `local_quota` that has no value, that isn't a size above zero with a unit or that is on a pool without `in_local`, and a `created_by` other than `code`.
- It still refuses a drive that a node lacks, for every node that `in_local` doesn't list. When a pool has no drives and `in_local` misses a node, the refusal names that node, `pool data has no drives, and node-3 isn't in in_local`.
- The drive rule says nothing for a node in `in_local`, since no drive is touched there.
- `--wipe <node>:<drive>` for such a node is refused, `names drive data, which no pool of topology ... has on node-2`.

### The quota

A volume gets its quota from IncusOS at its creation alone, and no call changes it later. `:delete-volume` destroys the dataset. So a new quota takes a new volume, and a node gets one when it is installed again and joined.

`local_quota` therefore applies to a volume that Virga creates, and the step names the quota in the plan. A quota that differs on a volume that is there fails nothing, and in this stage the status doesn't show it. A status has only checks that pass or fail, and this difference must not be one. 12d shows it, in its comparison of the topology with the cluster.

A virtual node gets the same quota as a real one. The quota is a limit and not space that is set aside, and a virtual node's root disk is thin.

### The proof of a pool that the code creates

Nothing that Virga does for `created_by: code` needs tofu. So the area `cluster` proves it, the way it proves Incus's `local`. Its test defines the pool on each member with the topology's source, through the API, and then creates the pool. That is what a repository's code does.

No example has such code in this stage, because the Incus provider can't carry it at v1.2.1, the newest release and the one that the examples' `~> 1.2` takes:

- Code that defines a pool on each member needs an import for every member that joins later, since the join creates the pool there. The provider imports a pool by its name alone. The commit `storage_pool: Add target to the import ID` adds the member to the import ID, and it is in no release.
- A member that joins again isn't safe either. When the read of a pool answers 404, the provider removes the pool's entry from the state, `Read` in `internal/storage/resource_storage_pool.go`. So a plan that runs while the node is removed loses the entry, and after the join the apply defines the pool on the member anew, which Incus refuses with `Storage pool is not in pending state`.

The example waits for a provider release with that import, [Further work](../../ROADMAP.md#further-work).

### What was considered

| Question | Picked | Not picked, and why |
|---|---|---|
| Incus's `local` on a copy | Virga never makes it, and the join answers from the cluster | A switch in the section that makes what IncusOS's defaults make: faithful, with a list to keep in step with IncusOS. A switch that makes the pool alone: code that uses the default profile's root disk still fails. |
| Who creates a pool | `created_by: code` on the pool | A second list beside `pools`: two lists of one shape, and names and drives to check across both. The repository's Go says it: the cluster module reads no manifest, and a topology alone no longer says what bootstrap does. Virga never creates a pool: the reference topology and the examples lose theirs. |
| Where a pool is on each node | `in_local` | A node without the drives is in `local` by itself: a misspelled drive puts a pool on the boot drive. Storage by group of nodes: any mix of drives and layouts, with a second shape beside `drives` and `layout`. It can come later without undoing `in_local`. |
| The size of the volume | `local_quota` on the pool | No size: nothing stops the pool from filling the boot drive. A second size for a copy in the topology's `virtual` part: two places for one number, and a quota isn't a hardware fact. |
| The proof of `created_by: code` | the area `cluster`, with the pool defined and created through the API | An example whose code creates the pool: no release of the provider imports a pool's entry of one member, and the provider drops the entry of a member that is removed. |

**Settles:**

- **The check is `cluster.PoolSources`,** and `cluster.Healthy` runs it. It isn't a named check of its own, so `virga status` has one line for the cluster. For a source that differs it says `pool data has the source local/dta on node-2, and the topology gives it local/data there`. For a pool that was read without a source it says `pool data on node-2 has no source in the model`. It passes on a model without a topology and on a topology without the section, and it fails on a section that isn't valid. It passes over a member that the topology lacks, and so does the join's gate `sources of the pools`.
- **A pool that wasn't read on a member** is passed over by `PoolSources`, since `Healthy` reports it already, `pool data on node-2 wasn't read: <why>`. The join's gate refuses such a pool on a member that is `Online`, with the same text, and passes over a member that isn't. When the cluster's pools weren't read at all, `PoolSources` passes and `Healthy` fails, and the join's gate refuses with `the cluster's pools weren't read: <why>`.
- **A join goes by the pools that the cluster has,** in its answer, in its wait `<node> is online with its pools` and in its postcondition `every pool is created on <node>`. A join while a pool is `Pending` for the cluster goes through. The pool is then `Unknown` on the new member, and the repository's code defines it there with its next apply. `PoolSources` and the join's gate on the sources pass over the pool. The exported `PoolsCreatedOn` and `Healthy` judge every pool that Incus lists, so both fail for it.
- **The cluster has a pool** when the model has the pool and its status for the cluster isn't `Pending`, which is Incus's own rule for a join. The model keeps that status beside the one on each member, and the ones on the members take no part in the rule. So the cluster has a pool whose creation failed, which is `Errored` for the cluster and can be `Pending` on each member, and a join answers for it. A model that has the pool without a status for the cluster, as an earlier version of Virga recorded it, counts as having it.
- **A module answers for a pool outside the section** when one of its keys has the pool's entity, name and key, whatever the key's value or description. A module's keys are sent whatever the pool's status.
- **Two pools with one source on a node** are refused by the join's gate, when one is of the section and the other isn't: `pool local has the source local/incus, which is where the topology puts pool incus on node-3. Give one of them another name`. The gate `topology` says nothing about them, since it can't know a pool outside the section.
- **A volume in `local` that still holds an earlier pool** stays as it is. The volume step is done, since the volume is there, and Incus refuses the join with `Provided ZFS pool (or dataset) isn't empty`. A former member gets there when its Incus alone was reset and IncusOS wasn't installed again. When its Incus wasn't reset either, the gate `node <node> can join` refuses the node earlier, because its Incus is still clustered. The way out is to install the node again and join it, [cluster](2026-12-29-module-cluster-design.md).
- **The name of a pool with `in_local`** is a letter, then letters, digits, `_`, `.`, `:` or `-`. The rule is Virga's own. A pool without `in_local` can have any name but `local`.
- **A quota is sent in bytes and printed as a size,** in the largest unit from B to EiB that divides it with nothing left over. So the text is exact, and the topology's parser reads it back as the same number.
- **The test has a package of its own in the area `cluster`,** `test/system/cluster/storage`. It makes an environment of its own and deletes it, so the kept environment stays the reference topology.
- **The recorded models under `test/models/` weren't replaced as a whole.** They got only the `source` of each pool entry that was read, with the value that recording runs of the system tests and of the two examples observed. The reason is that 13 unit tests of `incusos`, `linstor` and `ovn` hold only on what the earlier runs happened to have: no `boot_id`, an update offer, the nodes where LINSTOR placed the replicas, and the member that leads. Phase 12b takes this up, [Phase 12b](#phase-12b-linstor-comes-after-the-cluster-is-formed).

**Proven by:**

- `TestClusterStorageNode` of the area `cluster`, on a virtual cluster with one node whose drives the others lack. Its topology has two pools that differ from node to node, one that bootstrap creates and one with `created_by: code`. A third pool, `late`, is in `local` on every node and has `created_by: code` too. After the bootstrap the first pool is `Created` on every member, on the storage that the topology gives it there. The storage of the other two is on every node, a volume in `local` has its quota, and the cluster has neither of the two pools.
- The same test then does what a repository's code does. It defines the second pool on each member with the topology's source and creates it, and it creates an Incus pool `local` on `local/incus`, all through the API. The cluster is healthy, with the check on the sources, and Incus gives each of these three pools the source that a table in the test has.
- A node in `in_local` is then lost, removed and installed again. The test defines `late` on the two members that are left, so the pool is `Pending` while the node joins. The join goes through. The node has its own source again for each of the three pools above, and the volume of the first pool has its quota again. `late` is `Unknown` on the node and has no source there, its volume is there, and `cluster.PoolSources` passes.
- The test then defines `late` on the node and creates it, as the code's next apply does. The cluster is healthy, and `late` is `Created` on every member.
- Unit tests of what the gate `topology` refuses and of the source that `Settings.Source` returns.
- Decide tests of a join on a recorded model: the gate on members that differ in a source, each refusal for a pool that the section lacks, a join while a pool is `Pending` for the cluster, and one while a pool is `Errored` for the cluster and `Pending` on each member.
- Unit tests of the check, on `clustered.json` with sources that differ. `cluster.Healthy`, with the check, also holds on `linstor.json` and `ovn.json`, the models of the two examples, each with its own topology.

## Phase 12b: LINSTOR comes after the cluster is formed

This stage is built, and [linstor](2026-12-29-module-linstor-design.md), [cluster](2026-12-29-module-cluster-design.md), [Layers and the cache](2026-12-29-layers-design.md) and [The module interface](2026-12-29-module-interface-design.md) have what it brought. The problem below is that of a Virga without the stage, and "today" in this section means the same Virga.

**The problem:** bootstrap asks for LINSTOR's controller while the founder is the only member, [linstor](2026-12-29-module-linstor-design.md). Infrastructure code that was written for a complete cluster may create the pools and networks on every member first and the controller after them, and then not even the controller's part can be applied at that moment. `examples/cluster-linstor` gets around it, since its controller and the controller's profile need nothing of the other members. A repository whose code can't do that needs a stand-in, which makes the controller some other way on virtual clusters alone, and what the virtual copy runs isn't what the real cluster runs.

The same order keeps LINSTOR off a cluster that has its members already. A linstor section added to its topology fails at `create the Incus pool <pool>`, [linstor](2026-12-29-module-linstor-design.md).

The hook that brings the controller inside bootstrap also can't run on a real cluster. Its entries apply the repository's code, and the gate `tofu runs on an environment` refuses an apply on a real cluster, [tofu](2026-12-29-module-tofu-design.md).

The module that brings the controller is also longer than its work. It has `Name`, `Reads`, `Observe`, `DecodePart` and `Checks`, [The module interface](2026-12-29-module-interface-design.md), and the last three do nothing in it. `examples/cluster-linstor` runs its commands in the controller's instance with about 35 lines of its own, where `cluster.Exec` takes one call, as `examples/cluster-ovn` has it. People copy an example as it is, and keep both.

**Delivers:**

- **A repository tests the code that its real cluster runs, without a stand-in for the controller.** Bootstrap forms the whole cluster and brings nothing of LINSTOR. LINSTOR comes afterwards, as OVN does, [ovn](2026-12-29-module-ovn-design.md).
- **`virga linstor setup`,** the command that brings LINSTOR to the members of a cluster, on a real cluster and on a virtual one. A linstor section that somebody adds to the topology of a running cluster comes with it.
- **The linstor section takes `created_by: code`,** beside its `pool`, with the meaning that 12a gives the key on a pool of the cluster section. The setup then leaves the Incus pool on LINSTOR to the repository's code.
- **A module leaves out the methods that do nothing in it.** `Observe` with `DecodePart`, and `Checks`, are optional. `examples/cluster-linstor` and `examples/cluster-ovn` show a module of the repository that way, and the first runs its commands with `cluster.Exec`.
- **The recorded models are recorded again as a whole.** The unit tests of `incusos`, `linstor` and `ovn` hold on models that are recorded again as `docs/TESTING.md` describes, and the models under `test/models/` are then recorded that way. 12a gave them only the source of each pool, because 13 of these tests hold only on what one earlier run happened to have, [Phase 12a](#phase-12a-a-pool-differs-from-node-to-node).
- **Two small things in `cluster` that the review of 12a found and left.** The doc comment of `Pool.Status` names `Errored` as a status of a pool on a member. By Incus's code at v7.8.0, Incus sets `Errored` for the cluster alone, so the comment names only the statuses that a member can have. The cluster section also drops an empty entry in `pools` without a word, and the gate `topology` refuses such an entry, as it refuses a pool without a name.

**Not in this stage:** a status of LINSTOR, which is 12c. The import of a running cluster's LINSTOR into a topology, which is 12d. A command that takes LINSTOR off a cluster. More than one controller.

**It must not:** apply the repository's code inside bootstrap. Accept a `--wipe` value and pass over it. Give a key that chooses between the two orders, because every cluster then has one path and the tests have one.

### The order

Bootstrap forms the cluster with every node of the topology. While `storage.linstor.controller_connection` is unset in the model that its plan is made from, as in every first bootstrap, its part of LINSTOR is one gate, `the linstor section`, so a section that the setup refuses is refused before the cluster forms. It then has no step, no wait and no postcondition of LINSTOR. `linstor.ControllerHost` is gone. The nodes still get the application `incus-linstor` with their seeds, [Installing IncusOS](2026-12-29-installing-incusos-design.md).

A real cluster takes these steps, in this order:

1. `virga cluster bootstrap`
2. The controller, by the person's own means: their apply of the controller's part and what installs the package. At its end `storage.linstor.controller_connection` names a controller of the version that the nodes have staged.
3. `virga linstor setup`
4. The person's own apply of the whole code

The person needs the satellites' version for the second step, before the setup can pass. `virga linstor setup --dry-run` gives it: the gate `the controller answers` refuses while the key is unset, and its refusal names the version.

An environment takes the same steps in one operation of the repository's own module, with `tofu.Entries` in the place of the person's applies. `examples/cluster-linstor` has it as the build of its layer `platform`:

```go
// planSetup brings the controller, sets LINSTOR up on every member and applies the whole root.
func planSetup(p *plan.Plan, c *model.Cluster, _ SetupArgs) {
	tofu.Entries(p, c, tofu.ApplyArgs{Targets: []string{"incus_instance.linstor_controller"}})
	p.Step(installStep(c))
	tofu.Entries(p, c, tofu.ApplyArgs{Targets: []string{"incus_server.linstor"}})
	linstor.Entries(p, c, linstor.SetupArgs{})
	tofu.Entries(p, c, tofu.ApplyArgs{})
}
```

So the code has two moments. The controller's part comes before Virga's steps, because those need the controller. Everything that uses the Incus pool on LINSTOR comes after them, in the whole apply. It is the same code on both kinds of cluster, and it is never one apply.

### The setup

`linstor.Entries(p, c, a)` adds the gates, steps, waits and postconditions below to a plan. `linstor.Setup` is the operation behind `virga linstor setup`: one gate of its own, `the controller answers`, and then these entries. `linstor.SetupArgs` has `Wipe`, from `--wipe <node>:<drive>`.

**The gate `the controller answers` is the command's and not the entries',** because the engine judges every gate of a plan before its first step, [Operations](2026-12-29-operations-design.md). A plan of the repository's own brings the controller in its steps, so a gate on the controller refuses it before it starts. The gate refuses when `ControllerAnswers` fails. While `storage.linstor.controller_connection` is unset the refusal names the version and the command that sets the key, as the wait of that name in bootstrap does today, without the words on a resume. The gates below that need the controller's lists aren't judged without it.

The entries have the wait `the controller answers` in its place, as their first entry, for `ControllerAnswers` within 5 minutes, as bootstrap has it today. In `virga linstor setup` it holds at once.

The setup works on the members of the cluster. A node of the topology that is no member yet gets its part when it joins, below.

| Gate | Refuses when |
|---|---|
| `the linstor section` | as today. It also refuses a topology without the section, where the gate of a join adds nothing. And it refuses a member of the cluster that the topology lacks, since the section tells a diskless node by the topology's node: `node-9 is a member of the cluster and no node of the topology, so the linstor section doesn't say what storage it has. Add node-9 to the topology, or remove the member`. |
| `every member is online` | a member isn't `Online`. The setup changes each member, so it waits for none. |
| `every member runs incus-linstor` | as bootstrap's gate `every node runs incus-linstor` today, for the members |
| `one satellite version` | as today, for the members |
| the drive rule of [cluster](2026-12-29-module-cluster-design.md), for each drive of the section on each member that isn't diskless | a drive boots the node or belongs to another pool |
| `LINSTOR lists no old storage pool on <member>`, for each member | as a join's gate of that name today |
| `the pool <pool> can place on <member>`, for each member that isn't diskless | LINSTOR's resource group of the Incus pool places on storage pools and `<storage_pool>` isn't one of them, as the join's gate of that name says today. It holds while Incus has no pool on LINSTOR. The join's judgement of the source isn't part of it, and the setup has no gate `the pool <pool> has a source for <member>`, because both hold for every node that is a member. |

**The last two gates need the controller's lists.** In `virga linstor setup` the controller answers before they are judged. In a plan that brings its controller the key is unset at that moment, so both hold without a judgement, as the gates of a first bootstrap do today. Such a plan runs on an environment alone, and its controller is new. An environment that somebody points at a controller with a kept database gets that database's entries removed first, by hand, as [linstor](2026-12-29-module-linstor-design.md) says today.

After the wait, for each member in the order of the names, in a section of the plan with the member's name:

1. The member's storage, unless it is diskless: `create pool <os_pool> on <member>` and `create volume <os_pool>/linstor on <member>`, [incusos](2026-12-29-module-incusos-design.md). A drive that `--wipe` names is erased first.
2. `enable <member>'s satellite`
3. `pin <member>'s incus-linstor`
4. `register <member> in LINSTOR`
5. The wait `<member>'s satellite is online`
6. `create LINSTOR's storage pool on <member>`, unless it is diskless

Each of these is the step or the wait of that name that bootstrap and a join have today, with the same rule for when it is done.

Then for the cluster, unless the section has `created_by: code`:

7. `define the Incus pool <pool> on <member>`, for each member: `POST /1.0/storage-pools?target=<member>` with the driver `linstor` and the member's `source`, which is the name of the pool's resource group in LINSTOR. That is the pool's own name, since Incus names the group so when it creates a pool without `linstor.resource_group.name`. The step is done once the member has the pool in any status but `Unknown`.
8. `create the Incus pool <pool>`: `POST /1.0/storage-pools` with `linstor.resource_group.storage_pool` and `linstor.resource_group.place_count`, as today. It is done once the pool is `Created` for the cluster. A pool that a failed create left `Errored` is created again without config, as bootstrap does for a pool of the cluster section, [cluster](2026-12-29-module-cluster-design.md).

The postconditions are `every member's satellite is online` and, unless the section has `created_by: code`, `the pool <pool> is created on every member`.

- **A second run adds nothing that is there.** Every step has its rule for done, so the setup on a cluster that has LINSTOR passes with every step done. That is also how a linstor section comes to the topology of a cluster that got LINSTOR by hand.
- **The source is sent on every member's definition.** Without it only the member that took the create request has a `source` afterwards, and the others have none, [Assumptions about upstream](../../UPSTREAM.md). With it the members are as today's order leaves them.
- **A cluster that got its members without LINSTOR** needs the application on each node. The gate `every member runs incus-linstor` says how a node gets it, as today.

### `created_by: code` in the linstor section

```yaml
modules:
  linstor:
    pool: remote
    drives: [linstor]
    created_by: code
```

The key takes the value `code` alone, as on a pool of the cluster section. With it the setup has no step for the Incus pool and no postcondition that asks for it. It ends with a satellite and a LINSTOR storage pool on every member, and the repository's code defines the pool on each member and creates it.

- **The code gives `source` on each member's definition,** with the name of the resource group, which is the pool's name unless the code sets `linstor.resource_group.name`. Code that leaves it out gets a cluster whose members differ: the member that took the create request has the source and the others have none.
- **Nothing in Virga notices a member without the source.** The join's gates on the sources pass over the pool, because linstor answers its key. `cluster.PoolSources` compares the pools of the cluster section alone. No check of linstor reads a member's source. Incus works without it as far as the spike went: a volume on such a pool got its replicas. A node that joins later gets the source from Virga, so the members stay mixed.
- **A join while the code hasn't created the pool yet** makes the node a satellite with its storage pool, since the key is set, below. The source that linstor answers is for a pool that Incus doesn't have, and Incus uses a member's key only for a pool that the cluster has, `clusterInitMember` in `cmd/incusd/api_cluster.go` at 7.8.0. The joins of a first bootstrap answer for such a pool too. The code then defines the pool on the new member as on the others.
- **No example uses the key.** The Incus provider at v1.2.1 can't carry code that defines a pool on each member, [The proof of a pool that the code creates](#the-proof-of-a-pool-that-the-code-creates). The example waits for the same provider release as 12a's, [Further work](../../ROADMAP.md#further-work).

### A join, and a bootstrap's joins

linstor's `BeforeJoin` goes by the model that the plan is made from:

- **While `storage.linstor.controller_connection` is unset there,** it adds the gate `the linstor section, for <node>` and no step. The plan of `virga cluster join` has a note that the node's satellite waits for `virga linstor setup`, and the plan of a bootstrap has that note once. The model of a bootstrap is from before its first step, so the joins of a first bootstrap are of this kind, and so are those of its resume, which plans from the recorded model.
- **While the key is set and the node is no member there,** it adds what a join has today: the gates, the node's storage, its satellite, its registration and its storage pool, before the node joins. Incus mounts the pool as the node joins, and the driver's mount fails unless LINSTOR has a node of the member's name that is `ONLINE`. This holds for a node that joins in a bootstrap that is run again on a cluster with LINSTOR too, which is why the hook doesn't go by `cluster.Bootstraps(p)`.
- **While the key is set and the node is a member there,** it adds the gate `the linstor section, for <node>` alone. A bootstrap that is run again calls the hook for the members too. The join of a member is done, and the setup works on the members. So a bootstrap that is run again between the controller and the setup has no step of LINSTOR for them.

- **A plan made while the key was unset doesn't run once the key is set.** With the key unset the hook also adds the gate `LINSTOR has no controller yet, for <node>`, which is judged on the live cluster as every gate is. It refuses when the key is set there: `the plan joins node-3 without LINSTOR's steps, since storage.linstor.controller_connection was unset when it was made, and the key is set now. Abandon the operation and run it again. The new plan makes node-3 a satellite first`. It holds for a node that is a member of the live cluster, since its join is done and the setup brings its LINSTOR. The refusal is the case of a bootstrap that an earlier Virga began in the old order and that somebody resumes, and of a key that is set between a plan and its run. Without the gate Incus mounts the pool on a node that is no satellite, and the join fails there.

`MemberConfig` answers the pool's source in each of these cases, as today.

### The storage and `--wipe`

The setup makes LINSTOR's storage on every member. A join makes it on the node that joins while the key is set in the plan's model, in `virga cluster join` and in a bootstrap alike. So a first bootstrap makes none.

- **`virga linstor setup` takes `--wipe <node>:<drive>`** for a drive of the linstor section on a member that isn't diskless. Its gate `the linstor section` refuses any other value.
- **While the key is unset, `virga cluster bootstrap` and `virga cluster join` refuse a `--wipe` value that names a drive of the linstor section alone.** The refusal names the command that takes it: `node-1:linstor is a drive of the linstor section, and virga linstor setup creates its pool. Give --wipe node-1:linstor to that command`.
- **While the key is set, both take such a value for a node that joins,** as today, since the join then creates the pool on that drive.
- **While the key is set, both refuse such a value for a member that is ready and has no IncusOS pool for LINSTOR,** with the same words. That is so for every member between the controller and the setup. No bootstrap and no join creates the pool on a member, so without the refusal the value is accepted and passed over.
- **A resume that can't go on with its plan says the way on.** A bootstrap that an earlier Virga began in the old order with `--wipe node-1:linstor` has a recorded model with the key unset. So every resume that keeps the value is refused with the words above, also after the setup took the drive. On a resume the refusal ends with `The operation can't go on with this plan. If you gave this resume a wrong flag, correct it or leave it out. Otherwise abandon the operation and run it again`.

### Between bootstrap and the setup

A cluster with a linstor section and no controller is a normal state. The module's parts in a power-off, a power-on, a reboot and an update add nothing while the key is unset, as today.

- **`Synced`, `Idle`, `UseKnown`, `Agrees`, `SizesRead` and `NoDrift` fail there,** as their docs say for a topology with the section. Their text names the way on: `storage.linstor.controller_connection is unset, so LINSTOR isn't set up on this cluster. Bring the controller and run virga linstor setup`. So `virga status` shows `linstor.synced` and `linstor.agrees` as failed with that text.
- **The build of `clustered` asks none of these checks.** It is `virga cluster bootstrap`, and it asserts that operation's postconditions alone: every node is an online member, and every pool that Incus lists is created on every member. The postcondition `every member's satellite is online` is the setup's.

### Between the controller and the setup

Every real cluster is for a time in the state that the key is set and the setup didn't run, and it stays there when the setup is refused or given up. LINSTOR then lists no member. Without a rule `Synced` and `Agrees` pass there, a power-on waits 5 minutes for satellites that nobody registered, and a reboot fails after the member is down.

**On a topology with the linstor section, `Synced` fails while LINSTOR doesn't list every member of the cluster as a node:** `LINSTOR doesn't list node-1, node-2 and node-3. Run virga linstor setup`. One sentence names the members in the order of their names, and the way on comes once, since `virga status` shows the text on every real cluster that is in this state. For one member it is `LINSTOR doesn't list node-2. Run virga linstor setup`.

- **What the rule leans on.** After the setup LINSTOR lists every member, the diskless ones too, since the setup registers each member whatever its storage. A join registers its node before the node joins, while the key is set. So on a cluster that is set up, no member is unlisted while nothing runs.
- **The rule reads LINSTOR's list of nodes and not its storage pools.** A diskless member that LINSTOR lists passes it. A decide test holds that.
- **A power-off, a reboot and an update are refused at once,** by their gate `LINSTOR is in sync`, with the way on.
- **A power-on says the same words.** Its wait `every member's satellite is online` fails with the one sentence for the members that LINSTOR doesn't list, as `Synced` does. `SatelliteOnline` is for one member and says `LINSTOR doesn't list node-2. Run virga linstor setup` of it, on a topology with the section.
- **A topology without the section has no such rule,** and its checks are as today.
- **`virga env stop` is refused in this state,** since its power-off has the gate `LINSTOR is in sync`. An environment gets there when the repository's operation stops after the controller's part and before the setup's end. The way on is that operation again, which finds done what it did, or `virga env stop --force`, which stops every machine as a power cut does and runs no power-off.
- **The end of a test meets no such refusal.** It unlocks the environment and leaves it as it is, and it stops nothing. The next test restores a layer, and a restore stops every machine by force and asks no check, [Layers and the cache](2026-12-29-layers-design.md).
- **While a member leaves, the rule can fail for a time.** A member that is removed from LINSTOR before it is removed from the cluster fails `Synced` until the second step. The gates of a plan are judged before its first step, so this is harmless inside one operation. No operation has both steps today: linstor has no part in `virga cluster remove`, and by hand the removal from the cluster comes first, [linstor](2026-12-29-module-linstor-design.md). Phase 13c gives a removal both steps and takes this up, [Phase 13c](2026-12-28-phase-13-a-node-is-replaced-design.md#phase-13c-a-node-of-a-cluster-with-linstor-is-replaced).

### The layers

`clustered` is the cluster formed with every node and the pools of the cluster section, without LINSTOR, for every topology. Its key has the code of each module that owns or takes part in the operations of its build, [Layers and the cache](2026-12-29-layers-design.md). linstor is one of them, through its hooks in a bootstrap and a join. The repository's module is none without `linstor.ControllerHost`. So a change to the repository's code or its module builds `platform` again and not `clustered`.

`examples/cluster-linstor` declares `platform` on `clustered` with its module's operation, as `examples/cluster-ovn` does:

```go
var platform = layer.New("platform", cluster.Clustered, controller.Setup.With(controller.SetupArgs{}))
```

### The example

`examples/cluster-linstor` changes in these ways:

- **Its module has an operation in the place of the hook,** `planSetup` above, with `Name`, `Reads`, `Operations`, `StagedCopy` and `UpgradeController`. It has no `Observe`, `DecodePart` and `Checks`. The file has an assertion line for each interface that the module implements.
- **`cluster.Exec` runs `install.sh`,** and the module's own code for an exec is gone.
- **The step `the controller's placement names the founder` is gone,** with its reading of the placement file, since every member is there when the instance is made.
- **The controller's instance is on the network that the code creates on every member.** Today its profile has a `bridged` device on the parent, so that it needs no network of the cluster. The profile takes `network = incus_network.uplink.name`, as the app's profile has it. The example is then the scenario that the stage asked for: code that creates its networks on every member first and the controller after them. Every member's host reaches an instance on that network at its address, the host that runs the instance too, as the try below saw.
- **The README has a section "On a real cluster",** as `examples/cluster-ovn` has. It gives six steps: `virga cluster bootstrap`, the apply of `incus_instance.linstor_controller`, `install.sh` by hand in the instance, the apply of `incus_server.linstor`, `virga linstor setup`, and the whole apply. It says to run `virga linstor setup --dry-run` before the install and to read the satellites' version from its refusal. The rest of the README changes only where the new order makes it false.

### A module without the three methods

`module.Module` keeps `Name` and `Reads`. Two interfaces are optional, as `Diagnoser`, `StatusColumns`, `ExecDescriber` and `Seeder` are:

```go
// package module
type Observer interface {
	Observe(ctx context.Context, t *Target, c *model.Cluster, kept json.RawMessage) (part any, err error)
	DecodePart(data []byte) (any, error)
}

type Checker interface {
	Checks() []model.NamedCheck
}
```

- **`Observe` and `DecodePart` are one interface,** so a module can't have one without the other.
- **A module without `Observer` has no part in the model.** A saved model has no key for it.
- **The read of a saved model passes over a part whose module is loaded and has no `Observer`,** without an error. A record of an earlier Virga has such a part, `"controller": {}` in `examples/cluster-linstor` for one. A part of a module that isn't loaded is refused, as today.
- **A resume asks for a part only of a module with `Observer`.** Today the engine refuses a record whose model lacks the part of a loaded module, `loadRecord` in `internal/engine/operate.go`. So an operation resumes from a record with the empty part of an earlier Virga, and from one without it.
- **The doc comment of each optional interface shows the assertion line,** `var _ module.Observer = Module{}` for one. A method with a wrong signature compiles without it, and the module then counts as one without the ability. The comments of the four interfaces that are optional today get the line too.
- **Every module that exists still fits,** since it has the methods. `examples/cluster-ovn`'s module leaves the three out as the LINSTOR example's does.

### The recorded models

The models under `test/models/` are recorded once, after the code of this stage is done, because the new order and the modules without a part change what `linstor.json` and `ovn.json` hold. Each of the 13 tests that hold only on an earlier recording is changed first so that it sets up the state that it needs on the model, and no longer rests on what a run happened to leave. The full recordings of 12a under `/var/tmp/virga-12a/models-recorded` show which tests those are.

### The proof

- **`examples/cluster-linstor`,** whose three scenarios pass on a cluster whose members joined without LINSTOR. Its build runs the setup with the pool's two steps, the definition on each member and the creation, which is Incus's side of what code does with `created_by: code`. Its controller is on a network that the code creates on every member.
- **Decide tests with `created_by: code` in the linstor section:** the setup's plan has no step for the Incus pool and its postconditions don't ask for the pool. And the plan of a join in that state, with the key set and no Incus pool on LINSTOR, has the node's satellite steps and the source.
- **Decide tests of the rest:** the setup's gates and steps on a model without LINSTOR and on one that has it, `BeforeJoin` with the key unset and set and for a node that is a member, the refusals of `--wipe`, the checks' text while the key is unset, `Synced` with a member that LINSTOR doesn't list and with a diskless member that it lists, and a saved model with a part that has no decoder.
- **A try on a virtual cluster,** IncusOS 202612240411 with Incus 7.8, three members with their satellites registered and no Incus pool on LINSTOR. The pool defined on each member and then created was `Created` on all three, and a volume on it got two replicas and a diskless tiebreaker. Without a source on the definitions only one member had a source afterwards. The key was set on the formed cluster before the pool was created. The members of that cluster were satellites before they joined, so the example proves the other half.
- **A second try on the same cluster,** for the controller on the network `uplink`. The network was created as `physical` on each member and then for the cluster, and the controller's instance was moved from its `bridged` device to a device with `network=uplink` and restarted. It kept its address, on a veth. The controller listed the satellite of every member as `Online`, the one of its own host too. `incus storage info <pool> --target <member>` answered with LINSTOR's sizes for each of the three members, and a new volume got its replicas.
- **`examples/cluster-ovn`,** whose scenarios pass with the shorter module.
- **The system tests of the areas whose code changes,** and the unit tests on the models as recorded again.

### What this stage changes elsewhere

- [linstor](2026-12-29-module-linstor-design.md): its part in bootstrap and join, the hook, the checks' text, the section's key.
- [cluster](2026-12-29-module-cluster-design.md): the hook that refuses a value of `--wipe`, the definition of a pool on one member, the empty entry in `pools`, and linstor's part in bootstrap and join.
- [Layers and the cache](2026-12-29-layers-design.md): what `clustered` holds.
- [The module interface](2026-12-29-module-interface-design.md): the optional interfaces.
- `docs/UPSTREAM.md`: a row for each fact above that is tried or read. The pool defined on each member and created. The source of a member without one in its definition. The key set on a formed cluster. A member's key for a pool that the cluster lacks. An instance on a `physical` network whose parent is a bridge, which every member's host reaches. And one more that the try found: `incus config unset storage.linstor.controller_connection` fails at the other members with `Failed to connect to Linstor`, at `localhost:3370`. Nothing in this design unsets the key.
- `docs/ROADMAP.md`: the stage is built, and under Further work the example with `created_by: code` in the linstor section stands beside 12a's.

### What was considered

| Question | Picked | Not picked, and why |
|---|---|---|
| The order | Every bootstrap forms the whole cluster, and LINSTOR comes afterwards | The order as it is, with docs that say so early: a repository whose code can't create the controller on one member keeps its stand-in, and a section added later still fails. A key that chooses: three paths to test and to explain. |
| Where LINSTOR comes | Outside bootstrap, in the setup, as OVN | Inside bootstrap after the last join, with the hook: the hook applies the repository's code, which a real cluster refuses, and `clustered` keeps that code in its key. The same with a second hook for the pool's part: two hooks, and the code applied in three pieces. |
| The command of a real cluster | `virga linstor setup`, which the repository's operation has as `linstor.Entries` | The repository's operation alone: its applies are refused on a real cluster. |
| Who makes LINSTOR's storage | The setup, and a join while the key is set | Bootstrap as today: a section added to a running cluster needs the storage steps in the setup anyway, so two commands make it and two take `--wipe`. |
| How `BeforeJoin` tells its cases apart | By the key and the members in the plan's model | `cluster.Bootstraps(p)`, as OVN: a bootstrap that is run again on a cluster with LINSTOR must still make a node that joins a satellite. The key alone: a bootstrap that is run again before the setup then brings LINSTOR to every node but the founder. |
| The proof of `created_by: code` | Decide tests of the plan, with the example's pool step and the try for Incus's side | A new system test area that brings a controller through the API: about 15 minutes of run time for a state that the example's build passes through before its pool step. |
| The key set and the setup not run | `Synced` fails for a member that LINSTOR doesn't list, and names the setup | Nothing: `virga status` shows LINSTOR as fine, and a power-on and a reboot fail late. |
| A member without the source | Said in the docs, no check | A check that fails `virga status`: louder than the harm, which nobody saw. |
| The methods that do nothing | Optional interfaces | A type to embed that brings empty ones: nothing in the engine changes, and the module keeps an empty part in every model. |

**Settles:**

- **The names of this design are kept,** `SetupArgs`, `Observer` and `Checker` among them. The function that gives the satellites' version, for the module that brings the controller, is `linstor.StagedVersion`.
- **`cluster.WipeRefuser` is how bootstrap and a join learn that another command takes a `--wipe` value.** It is a hook beside `cluster.DriveOwner`, and linstor implements both. Through `DriveOwner` alone a module can only leave its drive out, and the refusal then says that no pool is on the drive.
- **`cluster.DefinePool` defines an Incus pool on one member,** beside `cluster.CreatePool`. It reads the pool first and sends nothing when Incus has the pool defined on the member.
- **linstor still takes part in an update through a hook of its own.** Its `TakesPartThrough` is for `linstor.ControllerUpgrader` in `virga incusos update` alone.
- **A wrong `created_by` in the linstor section** is refused with `created_by is "tofu", and the only value is code`.
- **A member that LINSTOR doesn't list isn't waited for** once the controller's lists were read, since only the setup registers it. The gate `whether each member has to reboot is known` of an update has the same words for it, on a topology with the section.
- **When the controller gives no answer or no lists,** one gate of the setup says why and the later ones wait on it.
- **A bootstrap or a join whose gate `topology` refuses the model that the plan is made from** has a plan without a step. The gate then refuses every later model too, so a resume can't end as done with nothing changed. On a resume the refusal says the way on.

## Phase 12c: a status for each module

This stage is built, and [linstor](2026-12-29-module-linstor-design.md), [incusos](2026-12-29-module-incusos-design.md), [ovn](2026-12-29-module-ovn-design.md), [The module interface](2026-12-29-module-interface-design.md), [Command line interface](2026-12-29-cli-design.md) and [The test harness](2026-12-29-harness-design.md) have what it brought. The problem below is that of a Virga without the stage, and "today" in this section means the same Virga.

**The problem:** `virga status` shows the IncusOS release that runs and the one that is staged. Of LINSTOR it has the two checks and no version, no pin and no controller. The version on each node's disk, the pins and the controller's version are in `--format json` alone. The version that the coming update brings is only in the plan of `virga incusos update`, [linstor](2026-12-29-module-linstor-design.md). Whether it differs from the controller's decides if the repository needs a module that upgrades the controller. The pins alone mislead here, since they look as if an update left LINSTOR as it is, and the update lifts them to stage the new satellite.

OVN has the same gap. Its centrals, the leader of each database and the chassis are in `--format json` alone, [ovn](2026-12-29-module-ovn-design.md).

**Delivers:**

- **A module can have a status,** a command `virga <module> status` that reads the cluster once and changes nothing. It prints a table with a row for each node, then lines for what belongs to no single row, then the checks of the module. The module declares the columns and the lines, and Virga draws them in every format.
- **`virga linstor status`** shows the LINSTOR version on every node's disk, whether the node pins it, the version that its satellite runs, the controller's version and where the controller is, and the LINSTOR version of the coming update.
- **`virga incusos status`** shows the columns that incusos has in `virga status`, what each images server offers, and the release of the coming update.
- **`virga ovn status`** shows each node's OVN service and whether it is a chassis, the centrals with their part in each database, and the networks.
- **A module of a repository gets a status the same way,** through the one interface.

**Not in this stage:** a change to `virga status`, which keeps its columns and asks no images server. A status of `cluster` or `tofu`, which have nothing beyond their columns and checks. A second table in one status. A read of the version from the satellite itself. A flag that picks columns.

**It must not:** change anything on the cluster. Fail because an images server gave no answer, since the status then says why the coming update isn't known, and exits with 0. Show a line without text where something wasn't read.

### The interface

A module declares its status through an optional interface of the package `module`, beside `StatusColumns`:

```go
// package module
type StatusOwner interface {
	Status() Status
}

type Status struct {
	Description string
	Columns     []Column
	Lines       func(c *model.Cluster, loaded []Module) []Line
	Observe     func(ctx context.Context, t *Target, c *model.Cluster) error
}

type Line struct {
	Label, Text string
}
```

- **`Columns` are the columns of the table after `NODE`,** which Virga adds as the first column. The rows are the nodes of the model by name, as in `virga status`. A status without columns has no table.
- **`Lines` gives the lines under the table,** in the order that the status shows them. A label can repeat, as `central` does in ovn. `loaded` are the modules that Virga loaded, in the order in which it observes them, as `plan.Hooks` gives them to a plan. A line can so say what another module does, and linstor's line `next update` names the module that upgrades the controller, below. The columns get the model alone. Each line is one line of text, and Virga doesn't wrap it. If `Lines` is nil, the status has none.
- **`Observe` reads what the status needs beyond the observation,** into the model, and changes nothing on the cluster. It has the meaning of the `Observe` of an operation's spec, [Operations](2026-12-29-operations-design.md): Virga calls it once, on the model that it observed, before it asks the columns and the lines. A read that fails puts its reason into the model, and a line shows it. If the status can't go on at all, `Observe` returns an error.
- **`Description` is the text that the command's help starts with.** A status with an `Observe` says there which requests that read sends and to whom, because the help of the other reading commands promises requests to the cluster alone.
- **`StatusColumns` stays as it is,** for `virga status`. A module can have it, a status, or both, and the two lists of columns are independent.
- **The doc comment shows the assertion line,** `var _ module.StatusOwner = Module{}`, as the other optional interfaces do.
- **`status` is then a name that the module can't give anything else.** If a module with a status has an operation, a check or a local command of that name, Virga refuses to start.

One function of the package `module` turns a status, a model and the loaded modules into the header, the rows and the lines. The command and the test harness both draw from it.

### The command

`virga <module> status` takes `--cluster`, `--env` and `--format`, and no other flag and no argument. It observes once, calls the status's `Observe`, and prints.

```
NODE    SATELLITE  PINNED  RUNS    CONNECTION  STORAGE
node-1  1.35.3     yes     1.35.3  ONLINE      linstor
node-2  1.35.3     yes     1.35.3  ONLINE      linstor
node-3  1.35.3     yes     1.35.3  ONLINE      -

controller   1.35.3, the instance linstor-controller of the project default on node-1
next update  brings LINSTOR 1.36.1 with IncusOS 202612300210. The controller is 1.35.3, and the module controller upgrades it

ok    linstor.synced
ok    linstor.agrees
```

| Format | What it has |
|---|---|
| `table`, `compact` | the table, an empty line, the lines with their labels padded to one width, an empty line, and a line for each check of the module as `virga status` prints it |
| `csv` | the rows of the table alone, as in `virga status` |
| `json`, `yaml` | the document of `virga status`, the model with the results of every module's checks, and beside them `lines`, a list of `label` and `text`. The model is the one that the status's `Observe` wrote to, so the offers are in it. |

- **A part that is empty is left out with its empty line:** a status without columns, without lines, or of a module without checks.
- **The help names the exit codes,** and says of 0 that it is the code when the cluster was read, also when a check under the lines fails.
- **The exit codes are those of `virga status`.** If the cluster was read, the code is 0, whatever the lines and the checks say. If the cluster couldn't be read or `Observe` returned an error, it is 1.
- **The help has the description, the columns with their help, and the paragraph on how Virga reads the cluster,** as the help of `virga status` has them. The help of the module's group names the status beside its operations and checks.
- **The checks are judged on the model with the offers.** No check of the three modules reads the offers but through `incusos.Target`, which an update's gates read in the same way.

### What the coming update brings

`incusos.ObserveOffers` is the read that only `virga incusos update` makes today, exported. It asks the images server of each node's provider for its index, once for each server, within `module.RequestTimeout`, [incusos](2026-12-29-module-incusos-design.md). It fails only once the context ended. An index that can't be read is an offer with the reason in `Unread`.

- **The statuses of incusos and of linstor have it as their `Observe`.** The status of ovn has none.
- **The request goes from the machine that runs Virga to the images server,** through the proxy on a real cluster and to the host's mirror on a virtual one, as in an update. The `Description` of both statuses says so.
- **`virga status` doesn't make it,** and neither does a check as a command.
- **The doc comments of `State.Offers`, `Offered` and `Target` name the two statuses** beside the update as the readers of the offers.

### The status of linstor

| Column | Value |
|---|---|
| `SATELLITE` | the version on the node's disk, `Staged`. It is the one that the node runs after its next start. `-` when the node has no `incus-linstor` or wasn't read. |
| `PINNED` | `yes` or `no`, and `-` where `SATELLITE` is `-` |
| `RUNS` | the version that the satellite runs now, by the rule below. Its help says in one sentence where the value comes from: `Virga works it out from the controller's version and the controller's connection to the satellite, and doesn't read it from the node`. |
| `CONNECTION` | the status of the controller's connection to the satellite, such as `ONLINE`. `-` when the controller's lists weren't read or don't have the node. |
| `STORAGE` | the storage pools that LINSTOR has on the node, comma-joined, and `-` for none |

**`RUNS` comes from the model, without a read of its own.** LINSTOR's controller keeps a connection only to a satellite of its own version, and a satellite of another version reads `VERSION_MISMATCH`, [Assumptions about upstream](../../UPSTREAM.md).

| The satellite is | `RUNS` |
|---|---|
| `ONLINE` | the controller's version |
| `VERSION_MISMATCH`, and the node's `SATELLITE` is another version than the controller's | the node's `SATELLITE`. The node started it already, as after a power cut, which is how `bootedOther` in `linstor/checks.go` reads this state. |
| `VERSION_MISMATCH`, and the node's `SATELLITE` is the controller's version | `not <the controller's version>`. The satellite still runs what it had before the new one was staged, and the model doesn't have that version. |
| anything else, or the controller's version isn't known | `-` |

The lines, in this order:

- **`controller`** has the controller's version and where it is: `1.35.3, the instance linstor-controller of the project default on node-1`. Without a known instance it has the value of the key in the instance's place, `1.35.3, at 10.0.0.50`. While `storage.linstor.controller_connection` is unset it is `none, storage.linstor.controller_connection is unset`. When the controller wasn't read it is `not read: <reason>`.
- **`reboot`** is there once for each node whose `RUNS` is a version or `not <version>` and differs from its `SATELLITE`: `node-2 runs 1.35.3 and has 1.36.1 on its disk, which its next reboot starts`. For a node whose `RUNS` is `not <version>` the text is `node-2 runs another satellite than the 1.36.1 on its disk, which its next reboot starts`.
- **`next update`** is always there, and it has one of these texts:

| Case | Text |
|---|---|
| The update brings another version than the controller's | `brings LINSTOR 1.36.1 with IncusOS 202612300210. The controller is 1.35.3`, and then one of the two endings below |
| The update brings the controller's version | `leaves LINSTOR at 1.35.3, which IncusOS 202612300210 has too` |
| The update brings an older version than the controller's | `brings LINSTOR 1.35.3 with IncusOS 202612300210, older than the controller's 1.36.1. An update refuses that` |
| incusos's status has `none` or `not known` for the release | the same text as incusos's line, below |
| The release is known and its satellite's version isn't | `not known, the LINSTOR version of IncusOS 202612300210 wasn't read: <reason>`, or without the reason when there is none. When no member staged that release's satellite and the provider doesn't offer the release, it is `not known, no member staged the satellite of IncusOS 202612300210, and the members' provider doesn't offer that release`. |
| The controller's version isn't known, and the coming one is | `brings LINSTOR 1.36.1 with IncusOS 202612300210. The controller wasn't read` |
| `storage.linstor.controller_connection` is unset, and the coming version is known | `brings LINSTOR 1.36.1 with IncusOS 202612300210. Incus uses no LINSTOR controller` |

- **The line says whether a loaded module upgrades the controller,** when the update brings a newer version than the controller's. The status looks among `loaded` for the modules that are a `linstor.ControllerUpgrader`, as the plan of an update does with `plan.Hooks`.
  - With such a module the text ends with `, and the module controller upgrades it`, with the module's name. For more than one it is `, and the modules a and b upgrade it`.
  - Without one it ends with `, and no loaded module upgrades it. The update then stops before the first reboot, at its wait "LINSTOR's controller runs the staged version"`. The name is that of the wait in the plan.
  - The status names the module and doesn't ask it. Whether the module adds a step for this update shows only in the plan, so `virga incusos update --dry-run` still has the last word.
- **If the version is known, the line names it.** The test of the example leans on that.
- **The version comes from `comingVersion`,** which the plan of an update uses, so the status and the plan can't name different versions for one model. The release in the text is the one whose satellite that version is.
- **The words of a reason are the status's own.** The reasons of `comingVersion` and `incusos.Target` are written for a plan: one is the end of the plan's sentence, and `Target` ends some with advice on `--stage-only` and says `when the update began`. The plan keeps its texts, and the tests that hold them stay as they are. How the two functions give the status a reason without those words is the builder's to pick, and the signature of `Target` stays.
- **The text says nothing of the pins.** `PINNED` shows them, and the help of that column says that an update lifts the pin to stage the new satellite and sets it again.
- **On a topology without the linstor section** the status is the same. The columns have `-` where a node has no satellite, and `next update` says `not known` with the reason, or the version when a member has the application.

### The status of incusos

The columns are the five that the module has in `virga status`, with the same values: `RELEASE`, `NEXT`, `READY`, `ROUTE` and `FALLBACK`. The module keeps them in `virga status` too.

The lines:

- **`offer`** is there once for each channel that the nodes follow: `202612300210 on the channel stable`. A channel without a release gives `no release on the channel stable`. A server whose index wasn't read has no `offer` line.
- **`next update`** is always there, with one of these texts:

| Case | Text |
|---|---|
| The provider offers a newer release than the members run | `brings IncusOS 202612300210` |
| Every member staged the release already | `brings IncusOS 202612300210, which every member staged` |
| Every member runs the offered release | `none, every member runs IncusOS 202612300210, the newest that the images server offers` |
| The server has no release on the channel | `none, the images server has no release on the channel stable` |
| A member runs a newer release than the offered one | `none, node-2 runs 202612300210, newer than the offered 202612240411` |
| The index wasn't read | `not known, the images server wasn't read`. The last line has the reason. |
| Virga didn't read what the images server offers on the members' channel | `not known, Virga didn't read what the images server offers on the channel stable` |
| The members don't follow one provider and channel | `not known, ` and how they differ, such as `node-3 follows the channel testing and the other members follow stable` |
| No cluster is formed | `not known, no cluster is formed` |
| No member was read, the provider isn't `images`, or the members name no channel | `not known, <reason>`, with `Target`'s reason and without its advice on `--stage-only` and on a pinned release |

- **`images server`** is the last line, and the one place that shows the URL: `https://images.example.org`. If the index of the server wasn't read, the line has the reason after the URL, `https://images.example.org, not read: <reason>`. The status has the line only when a node's provider is `images`, since Virga reads the offers of no other provider.
- **Nodes that name more than one images server** get a last line for each server. Each `offer` line then ends with its server, `202612300210 on the channel stable of https://images.example.org`, because nothing else tells the offers apart.
- **The texts say `images server` and not `provider`** where the server is meant. The provider is the setting of IncusOS that says where a node gets its updates, and an images server is one kind of it.

### The status of ovn

| Column | Value |
|---|---|
| `SERVICE` | `on` or `off`, for the OVN service of the node's IncusOS, and `-` for a node that wasn't read |
| `TUNNEL` | the node's tunnel address and protocol, such as `10.0.0.11 geneve`, and `-` without an address |
| `CHASSIS` | `yes` when OVN's southbound database lists a chassis with the node's hostname, `no` when it doesn't, and `-` when the chassis weren't read |

The lines:

- **`connection`** has the value of `network.ovn.northbound_connection`, or `none, network.ovn.northbound_connection is unset`. When the model says that OVN is outside the cluster, the text ends with `, outside the cluster`.
- **`central`** is there once for each central, in the model's order: `10.0.0.101, the instance ovn-central-1 of the project default on node-1: northbound leader, southbound follower`. A database whose server names itself as the leader is `leader`, one that names another is `follower`, one that knows none is `no leader`, and one that wasn't read is `not read`. A central that Virga read no database of has its reason in the place of both: `10.0.0.101: <reason>`.
- **`chassis`** is for a chassis whose hostname no node has. If OVN lists one, the line is `OVN lists 2 that belong to no node: host-a, host-b`, and if the chassis weren't read, it is `not read: <reason>`. Otherwise the status has no such line.
- **`networks`** names each OVN network with its status, `default/ovn0 Created, default/ovn1 Created`, or `none`, or `not read: <reason>`.

### The harness

A scenario reads a status as it runs a check:

```go
s := c.Status(t, linstor.Module{})
```

`Status` observes the environment, calls the status's `Observe` and returns the header, the rows and the lines, with a method that gives the text of the lines with one label. It fails the test when the observation or the `Observe` fails. A test offers a release with `c.Offer` first, as before an update.

### The proof

- **Unit tests of each status on the recorded models,** `test/models/linstor.json`, `ovn.json` and `three-staged.json`. Each test sets the offers on the model, since no recorded model has them, and holds the whole output of the table format against a file under the package's `testdata`.
- **Decide tests of `RUNS` and of each text of `next update`,** on models that the test changes: a satellite at `VERSION_MISMATCH` with each of the two staged versions, a controller that wasn't read, an offer that wasn't read, a newer and an older coming version, and no update due. And the two endings of `next update`, with and without a loaded module that is a `linstor.ControllerUpgrader`.
- **Tests of the command:** each format of a status, the help, a module without checks or without lines, and the refusal of a module that has a status and a check named `status`.
- **`TestUpdateMovesLINSTOR` of `examples/cluster-linstor`.** After `c.Offer` and before the update, the line `next update` of linstor's status names a version. After the update that is the version of the controller and the `SATELLITE` of every node.
- **A scenario of `examples/cluster-ovn` reads ovn's status once,** and every node is a chassis in it.

### What this stage changes elsewhere

- [The module interface](2026-12-29-module-interface-design.md): the optional interface `StatusOwner`.
- [Command line interface](2026-12-29-cli-design.md): the row of `virga <module> status` and its formats.
- [linstor](2026-12-29-module-linstor-design.md), [incusos](2026-12-29-module-incusos-design.md) and [ovn](2026-12-29-module-ovn-design.md): the status of each, and for incusos the two more readers of the offers.
- [The test harness](2026-12-29-harness-design.md): `Status`.
- The README of `examples/cluster-linstor`: before an update, `virga linstor status` says whether the update needs the module's `UpgradeController`.
- `docs/ROADMAP.md`: the stage is built.

### What was considered

| Question | Picked | Not picked, and why |
|---|---|---|
| Which modules get a status | incusos, linstor and ovn | linstor alone: the coming IncusOS release then shows only inside LINSTOR's status, and ovn's centrals stay in JSON. `cluster` too: its columns and checks say all that it has. |
| Who draws the output | The module declares columns and lines, and Virga draws every format | The module prints to a writer: `--format` becomes each module's work, and three statuses drift apart. A status as an operation without steps: a plan has no table and no formats, the command takes `--dry-run` and `--yes` that mean nothing, and the engine records a run for a read. |
| `virga status` | Stays as it is | Columns of LINSTOR and the coming release there: every `virga status` then asks an images server, and its table is wide already. Whoever wants more asks the module. |
| How a status reads the offers | Its own `Observe`, which is incusos's exported read | Every observation reads them: every check and every wait of an operation then asks the images server. |
| The version that a satellite runs | From the controller's version and the connection | A read on the node: IncusOS reports the version on disk alone, [Assumptions about upstream](../../UPSTREAM.md). |
| What `json` has | The document of `virga status` with `lines` | The module's part alone: linstor's part has no offers, so the coming version is in no field of it. |
| The checks in a status | The module's own, under the lines | None: somebody who reads `virga linstor status` then runs `virga status` too, to see that LINSTOR is in sync. |

## Phase 12d: Virga starts from a running cluster

This stage is built, and [cluster](2026-12-29-module-cluster-design.md), [linstor](2026-12-29-module-linstor-design.md), [incusos](2026-12-29-module-incusos-design.md), [The module interface](2026-12-29-module-interface-design.md), [The topology](2026-12-29-topology-design.md), [Command line interface](2026-12-29-cli-design.md), [Real clusters](2026-12-29-real-clusters-design.md), [The test harness](2026-12-29-harness-design.md) and [Packages](2026-12-29-packages-design.md) have what it brought. The problem below is that of a Virga without the stage, and "today" in this section means the same Virga.

**The problem:** a repository whose cluster was built without Virga has no topology, and somebody has to write the first one by hand. That person reads the members, the drives of each pool and the IncusOS configuration of each node from the cluster, and a mistake shows only later, at a join or on a rebuilt node. `virga status` compares the source of each pool with the topology and nothing else, [Phase 12a](#phase-12a-a-pool-differs-from-node-to-node), so a topology that is wrong elsewhere passes.

**Delivers:**

- **`virga init --cluster <remote>`.** It does everything that `virga init` does, [Command line interface](2026-12-29-cli-design.md), with the topology read from the cluster in place of the reference topology. It is one command, and there is no separate `import` or `adopt`.
- **A topology without secrets.** Each secret field of a node's `hardware` is left out, marked in the file and named in the output. `virga incusos media` refuses a node that still has a mark.
- **A report of what the topology doesn't hold,** and of what the repository's root needs before its code runs on a virtual copy.
- **`virga status` compares the topology with the cluster,** in everything but `hardware`. Some differences fail a check, and the others are lines that fail nothing.
- **A join is refused on a cluster whose Incus uses LINSTOR's controller while the topology has no linstor section.** Today such a join adds a member that LINSTOR doesn't list.
- **The README describes this way in** beside the one for a new virtual cluster.

**Not in this stage:** an import of the secrets, by a flag or otherwise. A seam manifest, also as a skeleton. A comparison of `hardware` with the cluster. A gate of an operation on the new checks. The one new gate, on a join without a linstor section, comes from another rule, [A join without a section](#a-join-without-a-section). A value for `release` or for `created_by`. A place in the topology for a `physical` network, which comes with 13b.

**It must not:** print a secret or write one to a file, a model, a record or Virga's log. Change anything on the cluster. Read the tofu state. Leave a `virga/` directory behind when it refuses.

### It reads the cluster and not the infrastructure code

The code for the Incus provider describes what runs in the cluster and not the machines. Node names are in it only as `target` values, mostly behind variables and `for_each`, so reading them means evaluating the code or opening the state, which holds secrets. `virga status --cluster` reads a real cluster without a topology already, and a topology can be written back to YAML, [The topology](2026-12-29-topology-design.md). So the import is that reading with a second read for `hardware`, saved as a file.

### The command

`virga init --cluster <remote>` takes `--name` and `--virga` as `virga init` does, and it doesn't take `--env`. The remote is one that the Incus client has, under the rules of [Real clusters](2026-12-29-real-clusters-design.md). The command only reads the cluster, so it asks for no confirmation.

It works in this order, and it writes nothing before the last step:

1. It refuses when the working directory or a directory above it has a `virga/` already, as `virga init` does.
2. It observes the cluster once, with the modules incusos, cluster and linstor and without a topology. It doesn't observe ovn, whose observation runs commands in the centrals and so sends POST requests. An import sends GET requests alone, and of OVN it takes only whether Incus's configuration has `network.ovn.northbound_connection`.
3. It reads the `hardware` of each node, [The hardware](#the-hardware).
4. It builds the topology, or refuses with every reason that it found, [What the import refuses](#what-the-import-refuses).
5. It creates `virga/` as `virga init` does, with the built topology, and prints the report.

The exit codes are those of `virga init`, with two more cases. If the cluster, a node or LINSTOR's controller couldn't be read, the command stops at once with the reason and the code 1. If the import refuses the cluster, the code is 2. In both cases nothing was changed.

- **Every member must be `Online`.** A member that is down has no sources and no IncusOS configuration in the reading, so the import can't describe it. The refusal names the member and says to run the command again when the member is `Online`. It is the answer too when a part of the cluster couldn't be read beside such a member, since the member is the likely reason, and the code is then 2.
- **`main.go` loads the modules that the cluster uses.** It loads incusos and cluster always. It loads linstor whenever the cluster has LINSTOR, which is when `storage.linstor.controller_connection` is set or a member has the application `incus-linstor`, with or without a section. Without the module, `virga incusos update` and `virga incusos reboot` refuse such a cluster, so the repository couldn't update or reboot its own cluster. It loads ovn when `network.ovn.northbound_connection` is set. `go.mod` needs no change for them, since they are packages of Virga's one Go module.
- **The first test stays `TestClusterForms`.** It builds a virtual copy from the imported topology and asks whether the cluster is healthy.
- **The last line of the output names the next steps:** `virga status --cluster <remote>`, which compares the file with the cluster, and `virga test`.

### Where each field comes from

| Field | Where it comes from |
|---|---|
| `name` | `--name` as it is given, or the remote's name in lower case, with `-` in place of each character other than `a` to `z`, `0` to `9` and `-`. A remote `Home` gives `home`. A name that doesn't start with a letter or a digit is refused, and the refusal asks for `--name`. |
| the nodes | the members of the cluster, by name |
| `address` | each member's address in the member list, without the port when it is 8443 |
| `release` | stays empty, [The release](#the-release) |
| `domain`, `timezone` | `dns.domain` and `time.timezone` of the network configuration of the first node by name. Each node's own values are in its `hardware.network`, so a node that differs keeps its value. |
| the drives and their ids | the drives of the IncusOS pool under each pool, [The drives](#the-drives) |
| `modules.cluster.pools` | the Incus pools, [The pools](#the-pools) |
| `modules.linstor` | the Incus pool on LINSTOR and what LINSTOR has on each member, [The linstor section](#the-linstor-section) |
| `hardware` | the IncusOS configuration of each node, [The hardware](#the-hardware) |
| `virtual` | not written, so a copy gets the defaults |

### The pools

The import sorts the Incus pools of the cluster into three groups.

**It writes a pool into the cluster section** when the driver is `zfs` and the source on every member has one of 12a's two forms. A member with the source `<pool>/incus` has the pool on its drives. A member with the source `local/<pool>` goes into `in_local`.

- **`layout`** is the type of the IncusOS pool `<pool>`. A pool of one drive with the type `zfs-raid0` gets no `layout`, as in the reference topology.
- **`local_quota`** is the quota of the volume `<pool>` in `local`, when every such volume has the same quota. When the quotas differ or only some volumes have one, the key is left out and the output names each volume with its quota. The comparison then shows them, [The lines](#the-lines).
- **The model has the quota of each volume** for that, in `Quotas` of `incusos.Pool` by the name of the volume, from the same request. `Volumes` beside it has the names alone, so the recorded models and the records of an earlier Virga still load.

**It leaves a pool out** when the cluster section can't list it or doesn't own it. These are Incus's pool `local`, the pool of the linstor section, and every pool with another driver than `zfs`. 12a's rule for a pool that the section lacks covers them: a join sends the source that every member has, [A pool that the section lacks](#a-pool-that-the-section-lacks).

- **The output names each pool that was left out,** with its driver and one sentence on why.
- **A pool that was left out and whose sources differ between the members is named with each source.** The output says that Virga refuses a join until a module of the repository answers for the pool. The import goes on, because the user can write that module afterwards, and a status, an update and the power operations need nothing of the pool.

**It refuses a `zfs` pool whose source on a member has neither form.** The refusal names the pool, the member, the source that was read and the two forms: `pool data has the source tank/incus on node-2. Virga expects data/incus there, for a pool on the node's drives, or local/data, for a volume in the pool local of IncusOS`. Incus's pool `local` and the pool of the linstor section never reach this rule, since they are left out before it.

**It also refuses a pool whose IncusOS pool isn't there,** since nothing then says which drives it is on: `IncusOS on node-1 has no pool data, and the Incus pool data has the source data/incus there`.

### The drives

A node's drives in the topology are those of the IncusOS pools that the two sections name: the pool `<pool>` under each pool of the cluster section, and the IncusOS pool that holds LINSTOR's storage. The boot drive is not one of them.

- **The id** is the drive's id in IncusOS's storage state without `/dev/disk/by-id/`. A pool may name its drive by another link than that id, [Assumptions about upstream](../../UPSTREAM.md). The import then finds the drive by the pool that IncusOS lists it in, and still writes the id.
- **One case is beyond that.** IncusOS says that a drive belongs to a pool, and not whether it holds the pool's data or is its cache, log, special or degraded drive. So where a pool has such a drive and names its data drive by another link, the import can't tell the two apart and writes the pool's link. And where the topology names such a drive in place of the data drive, `cluster.described` passes.
- **A drive is named after the IncusOS pool that it belongs to,** with a number when the pool has several, `data1` and `data2`, in the order of the ids. The name is only a label that the sections refer to, and neither Incus nor IncusOS has one to read.
- **A drive's name has only letters and digits, 30 at most,** so other characters of the pool's name are dropped and the rest is cut. `root`, `vtpm`, `eth0`, `install` and `seed` are a machine's own devices, and no drive can have such a name. A pool with such a name gets a number also for one drive, `seed1`.
- **Two pools of the cluster section whose drives get one name by these rules** both keep a drive of their own, because the drive of the second pool gets a number, `data` and `data1`.
- **A drive of the cluster section and a drive of the linstor section with one name on one node** are refused, since each section names its drives after its own pool: `node-1 has a drive of the cluster section and a drive of the linstor section that would both have the name data. A drive is named after the letters and digits of its IncusOS pool, so give one of the pools another name`.
- **A section names a drive on every node that has the pool on drives,** so such a pool must have the same number of drives and the same type on each of those nodes. The import refuses a pool that doesn't, and the refusal names the nodes with their numbers or types.

### `created_by`

The cluster doesn't say who created a pool, and a wrong guess breaks the first test either way. So the import leaves `created_by` unset, and the file holds no guess.

- **The file has the key as a comment** at each pool of the cluster section, and at the linstor section when the import writes one: `# created_by: code    # remove the first "#" if the code of this repository creates this pool`.
- **The output has one line for each of these pools.** It says what creates the pool on a virtual copy, and that `created_by: code` is the key when the repository's code creates it. Bootstrap creates a pool of the cluster section, and `virga linstor setup` the pool of the linstor section. So the line on that pool is `virga linstor setup creates the pool remote on a virtual copy. If the code of this repository creates it, set created_by: code for the pool`.
- **When the files that git lists have an `incus_storage_pool` resource,** the output says so beside those lines, and names the files. It is also in the report on the root, [The report on the root](#the-report-on-the-root).

### The release

`release` stays empty. The field pins a copy to a release. A pin is out of date after the cluster's first update, and every copy is then built one release behind.

The output has one line with the release that the members run, such as `the members run IncusOS 202612252003. release in the topology is empty, so a copy installs the newest release. Set it to pin a copy to one release`. When the members run different releases, the line names each release with its members.

### The linstor section

The import writes a linstor section when Incus has one pool with the driver `linstor`, and the section can express its storage.

| Key | Where it comes from |
|---|---|
| `pool` | the name of the Incus pool |
| `storage_pool` | the name of LINSTOR's storage pool on the members, left out when it is the section's default |
| `drives`, `layout`, `os_pool` | the IncusOS pool that holds LINSTOR's storage on the members that have one, as for a pool of the cluster section. `os_pool` is left out when the name is the section's default. |
| `diskless` | the members that LINSTOR lists without a storage pool |
| `place_count` | the place count of the pool's resource group in LINSTOR, left out when it is the section's default |

- **linstor's part of the model has what the table needs:** the place count of each resource group, `PlaceCounts`, and for each storage pool of a satellite the IncusOS pool under it, `OSPools`. The observation of linstor reads both from the controller. `linstor.described` compares the same two values.
- **The section says only what it can express.** The output names what the import found beyond that, by what it is and where, and never with a value: another storage pool of LINSTOR on a member, another storage pool that the Incus pool also places on, and a node of LINSTOR that isn't a member of the cluster. A TLS configuration of the satellite's service is IncusOS's, so it is among the paths of [What the topology has no place for](#what-the-topology-has-no-place-for).
- **Where the section can't express the storage at all, the import writes none** and the output says why. That is so when the pool places on several storage pools, when a storage pool isn't a ZFS dataset, when a member has storage in LINSTOR and not the section's storage pool, when that storage pool is on another IncusOS pool from node to node, and when the section's own rules refuse a name, the layout or the place count.
- **A cluster between the controller and the setup,** where LINSTOR doesn't list every member, is refused with the words of `Synced`, [Between the controller and the setup](#between-the-controller-and-the-setup). The import can't tell a diskless member from one that the setup didn't reach.
- **A cluster whose controller wasn't read** ends the command with the code 1 and the reason, as a node that wasn't read does, since the section is then a guess.

### LINSTOR without a section

`main.go` loads linstor on every cluster that has LINSTOR, and the import can't always write a section. The key below is `storage.linstor.controller_connection`.

| The cluster has | The import |
|---|---|
| the key set, and one Incus pool on LINSTOR | writes the section |
| the key set, and one Incus pool on LINSTOR whose storage the section can't express | writes no section and says why |
| the key set, and two or more Incus pools on LINSTOR | writes no section and names each pool |
| the key set, and no Incus pool on LINSTOR | writes no section and says that Incus has no pool on LINSTOR |
| the key unset, and a member with `incus-linstor` | writes no section and says that LINSTOR isn't set up |

- **Where no section was written, the output says that the section has to be written by hand.** With the key set it also names the consequence: Virga refuses a join until the section is there, by the gate below.
- **With the key set, LINSTOR must still list every member,** [The linstor section](#the-linstor-section), whatever the number of Incus pools.
- **`incus-linstor` stays in `hardware.applications` on a cluster without a section,** [The hardware](#the-hardware), so the image of a rebuilt node has it.

What Virga's commands do on such a cluster:

| | The key is set | The key is unset |
|---|---|---|
| The checks of linstor | They go by the controller and not by the section, so `Synced` doesn't name a member that LINSTOR doesn't list. `linstor.described` has nothing to compare. | `Synced`, `Idle`, `UseKnown`, `Agrees`, `SizesRead` and `NoDrift` hold, [linstor](2026-12-29-module-linstor-design.md), and `linstor.described` has nothing to compare. |
| An update | The gate `incus-linstor is pinned on every member` refuses it until every member pins the application. For each member that has the application and doesn't pin it, the refusal names the request to send: `PUT {"config":{"pin_current_versions":true}} to /1.0/applications/incus-linstor on its IncusOS API`. Then the update stages the satellite of every member, and no member reboots before the controller runs the staged version, [linstor](2026-12-29-module-linstor-design.md). If a member runs the release already, has the release's satellite staged and isn't listed by LINSTOR, the gate `whether each member has to reboot is known` refuses the update too, and names the way on by hand: `Register it with linstor node create node-2 <address>`. | linstor adds nothing to it. With the key unset Incus has no pool on LINSTOR, so no instance has a volume there and an update has no replica to wait for, and Virga knows of no controller, so there is no version that a pin would hold a satellite to. This is the state before `virga linstor setup`, [Between bootstrap and the setup](#between-bootstrap-and-the-setup). |
| A join | Refused, by the gate below. | It adds nothing of LINSTOR, and nothing is there for it to register the node with. |
| `virga linstor setup` | Refused, as today, whatever the key: `topology <name> has no section for linstor. Add one with the pool and the drives of LINSTOR, and run this again`, `setupSection` in `linstor/setup.go`. | The same. |

### A join without a section

This gate is not part of the import. It closes a hole that is there without it: a topology that somebody wrote by hand, without a linstor section, for a cluster whose Incus uses a controller.

Today the module adds nothing to a join without the section, [linstor](2026-12-29-module-linstor-design.md). No module answers the join for the Incus pools on LINSTOR, so 12a's rule sends the source that every member has, [A pool that the section lacks](#a-pool-that-the-section-lacks). The node becomes a member that LINSTOR doesn't list, with no satellite registered and no storage of LINSTOR, and nothing says so before a later reboot or update is refused.

**linstor's part of a join gets a gate, `LINSTOR has a section, for <node>`.** It refuses while `storage.linstor.controller_connection` is set in the plan's model and the topology has no linstor section: `node-4 can't join: storage.linstor.controller_connection is set and the topology has no linstor section, so the join can't register node-4 with LINSTOR. Write the section, and run this again`.

- **It is in `BeforeJoin`,** so `virga cluster join` has it and so does each join of a bootstrap.
- **It passes over a node that is a member already,** as the other parts of that hook do. That node's join is done.
- **While the key is unset it adds nothing,** and a join without a section is as today.
- **[linstor](2026-12-29-module-linstor-design.md) gets the gate,** and its sentence that the module adds nothing to a join without the section gets this exception.
- **Decide tests hold it:** the key set and unset, with and without the section, for a node and for a member.

### The hardware

The import reads the IncusOS configuration of each node and writes it as the node's `hardware`. The read is `incusos.ReadHardware`, which asks the node's IncusOS API through the target and returns the seeds, the paths of the fields that it left out, and the configuration outside `hardware` that it names. Nothing of this read enters a model or a record. No answer of it goes into Virga's log or into the text of an error, so an error of the read names the node, the request and the kind of failure, with the HTTP status when there is one, and never a part of an answer. A model is written to disk with a record, and `hardware` stays out of every model for that reason, [The topology](2026-12-29-topology-design.md).

| Part of `hardware` | Where it comes from |
|---|---|
| `install` | the target alone, with the id of the drive that IncusOS's storage state marks as the boot drive, without `/dev/disk/by-id/`. It has no `bus`. The storage state's `bus` is the device type that `smartctl` gives, and the seed's `bus` is matched against the `SUBSYSTEMS` text of `lsblk`, so the first can't be written as the second. When IncusOS marks no boot drive, the read of the node fails. |
| `network` | the network configuration |
| `update` | the update configuration |
| `provider` | the provider's name and its `config` |
| `services` | the configuration of each service that the seed type has |
| `applications` | the installed applications, without `incus` and without those that a module of the new `main.go` adds to a seed itself. linstor adds `incus-linstor` only on a topology with its section, so `incus-linstor` stays out when the import writes the section, and stays in when it doesn't. |

- **From `hardware.install` only the target can be read back.** IncusOS deletes the install seed once it is installed, so a value such as `force_install` is lost.
- **Bond members come back as MAC addresses,** also where the seed had interface names. It means the same and is harder to read.
- **A field at the zero value of its type isn't written,** such as `false`, `0` or an empty text, and neither is a part that is then empty, such as a service that is off and has nothing set. A seed can't tell an absent field from a zero one, so `virga incusos media` builds an image that gives the node the same configuration. Every value that is set is written, also one that IncusOS has after a plain install, such as `update.channel`. A list keeps its elements and their order, so an element whose fields are all at zero is written as `{}`.
- **`install`, `provider`, `network.proxy` and each proxy server are written when they are empty too,** because their absence means something else. `virga incusos media` refuses a node without `install`. Without `provider` IncusOS takes the provider `images`. An empty `network.proxy` starts the local proxy of IncusOS, and the key of a proxy server is its name.

### The secret fields

Of the values that are set in `hardware`, only the secrets are left out. The section also holds the install target, the network and the services, and most clusters have few secrets in it or none. These are the fields in IncusOS 202612252003:

- `network`: a WireGuard interface's `private_key`, its peers' `preshared_key`, a proxy server's `password`, and `wakeonlan_password`
- `provider`: `token` and `server_token` in its `config`
- `services`: NetBird's `setup_key`, Tailscale's `auth_key` and OVN's `tls_client_key`

**The provider's `config` is a map,** so a key that a later IncusOS version adds is in no type, and the test on the types can't find it. For this map the import writes only the keys that the table lists as not secret. Every other key that has a value gets the mark and is named, as `token` and `server_token` are.

**A URL can hold a password,** as in `https://user:password@host`. The provider's `server_url` is one that IncusOS takes in this form. So every string of `hardware` that has an `@` gets the mark and is named, whatever its field. That also leaves out a value that is no secret, such as an email address or the user name of a proxy with a domain in it, and the user puts it back.

**The key of a map can hold one too,** such as a proxy server that is named by its URL. A key is a part of the file and of each path that the output names, so the import can't leave it out as it leaves out a value. The read of a node with such a key fails, inside `hardware` and outside it. The error names the node and the map, and not the key: `node node-1: a key in network.proxy.servers has an @, so it can hold a password, and Virga would write it down. Change that key on the node, and run this again`.

**Virga keeps the list of these fields itself.** The IncusOS API returns them in plain text, and nothing in its types marks them as secret. The list is one table in the package `incusos`. It has every field of the IncusOS configuration that the import reads, inside `hardware` and outside it, and says of each whether it is secret and which value it has after a plain install. A test walks IncusOS's types and fails on a field that the table lacks. So a new IncusOS version can't add a field that nobody looked at.

**A field that was left out has a fixed value at its place in the file,** `left-out-by-virga-init`, with a comment beside it. All these fields are strings.

```yaml
wireguard:
  private_key: left-out-by-virga-init   # virga init left this secret out. Put the value in, or remove the field. Without the field IncusOS makes a new key, which the peers don't know
```

- **The comment says what IncusOS does without the field where the design knows it.** That is so for a WireGuard `private_key` alone: IncusOS generates a new key when the field is missing, so a rebuilt node then comes up with a key that its peers don't know. For every other field the comment ends after `or remove the field`.
- **An empty secret field has no mark,** since it isn't written, [The hardware](#the-hardware). So every secret field in the file is one to fill in or to remove.
- **The output names each field that was left out,** by node and path and never with its value.
- **The load of a topology accepts the value.** So `virga status` and a test run while the file still has a mark. A virtual copy ignores `hardware`.
- **Only `virga incusos media` refuses it,** with exit code 2 and before it looks a release up. The refusal names the node and each path, and says the two ways on: `node node-1: hardware has 2 fields that virga init left out, network.wireguard[0].private_key and services.tailscale.auth_key. Put the value in, or remove the field`.
- **No flag imports the secrets.** Git tracks the topology, and there are few enough of them to fill in by hand. A flag with a warning in its help was rejected for the same reason: a cluster can have a key that its user doesn't think of, a NetBird setup key for one.

### What the topology has no place for

`hardware` has no place for some of the IncusOS configuration: LINSTOR's and Ceph's services, the logging, the security, the kernel and power configuration, the fallback listener, and the storage configuration beside the pools. The import writes none of it, and the output names what a new node lacks.

- **A value is named only when it differs from what IncusOS has after a plain install.** A syslog address, a kernel module that is blocked and a custom CA certificate are named. The plain values are in the table of [The secret fields](#the-secret-fields). For most fields that is an empty value, and IncusOS sets two itself, `storage.scrub_schedule` to `0 4 * * 0` and `storage.trim_schedule` to `0 4 * * 6`.
- **What every install makes for itself is never named.** These are the recovery keys of the node's encryption, `security.encryption_recovery_keys`, and `fallback_listener.trusted_client_certificates`, which IncusOS copies from the client certificates of the Incus seed. So a certificate that somebody added to that list by hand isn't named either. The pools in `storage.pools` aren't named here, since the pools and the drives of the topology come from them.
- **A value that a module of the new `main.go` sets itself is not named.** When the import writes the linstor section, the linstor module enables the satellite's service at a join and in the setup, so that this service is on is not something that a new node lacks. Without the section it is named. The other fields of that service are named in both cases, such as the paths of its TLS configuration.
- **Each is named by node and path, and never with a value.** On a cluster of more than one node, a path that every node has is named once, as `every node: fallback_listener.listen_address`. Some of these fields are secret: LINSTOR's `tls_server_key`, the `key` of each Ceph keyring, the `tls_client_key` of the journal upload, and the recovery keys `encryption_recovery_keys`, `drive_recovery_keys` and `pool_recovery_keys`. The import neither prints nor writes one.
- **A `physical` network is named the same way,** with its name. A virtual copy lacks it until 13b, and the user knows that before the first test.

### What the import refuses

A cluster that the topology can't describe is refused with the reason. That also tells a new user whether Virga can manage their cluster yet. The command collects every reason and prints them together, so one run shows all that stands in the way.

| The cluster has | Where |
|---|---|
| a member that isn't `Online` | [The command](#the-command) |
| a `zfs` pool whose source on a member has neither of the two forms | [The pools](#the-pools) |
| an Incus pool whose IncusOS pool isn't there on a member | [The pools](#the-pools) |
| a pool on drives with another number of drives or another type from node to node | [The drives](#the-drives) |
| a drive of the cluster section and one of the linstor section that get one name on a node | [The drives](#the-drives) |
| LINSTOR that doesn't list every member | [The linstor section](#the-linstor-section) |
| anything that the gate `topology` of the cluster module or of linstor refuses in the built topology | [The gates, the drive rule and `--wipe`](#the-gates-the-drive-rule-and---wipe) |

The last row is the safety net. The import runs the built topology through `Parse` and through the checks on the sections that a bootstrap's gate runs, and a failure there is a refusal with the gate's words. A file that the import writes is so never one that Virga's own commands refuse.

### The report on the root

In the working directory the import changes only what every `virga init` does, the line in `.gitignore`. For the rest it reports, from the files that git lists and never from the state. The report has a part for each root, under its path:

- which files of values the root has, `*.auto.tfvars` for one, since the seam manifest has to name each, [Working with your HCL](2026-12-29-seam-design.md)
- which providers the code needs
- where member names are written into resources and not into a placement file
- whether the code has an `incus_storage_pool` resource, and in which files
- which files of values are in the root and ignored by git, by their names from the directory listing. The import opens none of them. Those are often the files of secrets, which the seam manifest has to write for a copy.
- which code the report doesn't cover: code in JSON, a file that doesn't parse, a link to a file that git doesn't list, and a local module whose code git doesn't list

**What a root is.** A root is a directory at or under the working directory in which git lists a file with code, `.tf` or `.tofu` or the `.json` form of the two, unless a `module` block of a listed file names that directory as its local source, a `source` that starts with `./` or `../`. So a repository with one root and forty modules gets one part and not forty-one. The import reads a `source` that is a literal string, and it doesn't evaluate the code.

No rule tells a root from a module for sure. A module that no code of this repository uses, because another repository does, looks like a root. So when the report has more than one root, it says in one line that a directory in the list can be such a module, and that the seam manifest names the one root that the tests apply.

The import stops at this report and writes no seam manifest. A skeleton with empty `Write` functions is Go that builds and does nothing, and the report says which files the manifest has to name. In a directory that git doesn't track, the report has one line that says so.

### The output

The output is plain text on stdout, in this order, and a part without content is left out:

1. the line of `virga init`, `created virga/ with the topology <name> and one test`, with the count of the nodes
2. the secret fields that were left out
3. the pools: the line on `created_by` for each pool of the sections, then the pools that were left out, the notes on LINSTOR and the notes on the pools, which are the quotas that differ
4. the line on the release
5. what the topology has no place for, first what every node has and then the rest by node
6. the report on the root
7. the next steps

The words follow the rules of [Command line interface](2026-12-29-cli-design.md) for a command's output.

### The comparison in `virga status`

`virga status` compares the topology with the cluster, in everything but `hardware`. The comparison needs a topology in the model, which a real cluster has when every node has an address and an environment always has. Without one it compares nothing, as `PoolSources` does today.

Two kinds of difference exist. A difference that makes Virga act wrongly on the cluster fails a check. A difference that matters only for a new volume or a new copy is a line, and fails nothing.

**The checks** are two, and both are new. `virga status` lists them with the others.

| Check | It fails when |
|---|---|
| `cluster.described` | a member isn't a node of the topology, a node isn't a member, a member's address isn't its node's, a pool of the section isn't in Incus, a pool's storage isn't what the section says, or a drive of the section isn't the one that the IncusOS pool has |
| `linstor.described` | Incus has no pool of the section's name on LINSTOR, a member that isn't diskless lacks the section's storage pool, that storage pool is on another IncusOS pool than the section's, the drives or the type of that IncusOS pool differ, a member is diskless and the section doesn't say so or the other way round, or the place count differs |

- **`cluster.Healthy` stays as it is,** with `PoolSources` in it. Modules and tests use it as a gate, and the new checks are not part of it.
- **No operation gains a gate from the two checks in this stage,** and the design proposes none. Each fact that an operation depends on has its gate already: the gate `topology`, the gates on the sources and on the drives of a join, and `LINSTOR is in sync`.
- **The storage of a pool is compared as the import reads it.** On a node with drives the IncusOS pool `<pool>` has the section's drives, by their ids, and its type. On a node in `in_local` the volume `<pool>` is in `local`. A drive's id comes from `incusos.DriveID`, so the check works on a virtual node too.
- **A member's address is compared on a real cluster alone.** A virtual cluster ignores the addresses of its topology. Both sides get Incus's port 8443 where they name none. When both hosts are IP addresses, the check compares them as addresses and not as text, so two spellings of one IPv6 address are equal. When one of the two is a host name, the node's `address` or the address that Incus lists for the member, the check passes over that node, because a check that resolves a name depends on DNS.
- **A pool of Incus that no section lists fails nothing.** 12a's rule covers it.
- **Both checks pass over what Virga couldn't read,** as `PoolSources` does, since the checks on the reading fail there already.
- **Neither check is recoverable by waiting,** so each failure is one that `model.WontRecover` marks. One failure is without the mark: when the cluster didn't list its members, both fail with `model.ErrMembersUnread`, and a later observation can have the list.

Some failures are states that Virga itself leaves a cluster in. In each of them the text ends with what to run or do, as 12b's checks do:

| State | What the check says |
|---|---|
| No cluster is formed | Both checks fail with `model.ErrNoCluster`, as `Healthy` does. |
| A node of the topology hasn't joined yet | `cluster.described` fails: `node-4 is in the topology and isn't a member. Run virga cluster join node-4`. For several nodes one sentence names them, and the command comes once. |
| A member that the topology lacks | `cluster.described` fails: `node-9 is a member and isn't in the topology. Add it to the topology, or remove it from the cluster`. |
| A pool with `created_by: code` before the code ran | `cluster.described` fails: `Incus has no pool data, which the topology leaves to the code of this repository. Apply that code`. The storage under the pool is compared all the same, since bootstrap prepared it. |
| A pool without `created_by` that Incus lacks | `cluster.described` fails: `Incus has no pool data. Create it, or take it out of the topology`. |
| Between bootstrap and the setup | `linstor.described` fails with the text of the other checks of linstor: `storage.linstor.controller_connection is unset, so LINSTOR isn't set up on this cluster. Bring the controller and run virga linstor setup`. |
| Between the controller and the setup | `linstor.described` fails with the sentence of `Synced`: `LINSTOR doesn't list node-1, node-2 and node-3. Run virga linstor setup`. It compares nothing else until LINSTOR lists every member. |
| Incus lacks the pool of the linstor section, and LINSTOR lists every member | `linstor.described` fails: `Incus has no pool remote. Run virga linstor setup`. LINSTOR's storage on the members is compared all the same. |
| The linstor section has `created_by: code`, and the code didn't run | `linstor.described` fails: `Incus has no pool remote, which the topology leaves to the code of this repository. Apply that code`. LINSTOR's storage on the members is compared all the same. |
| A topology without the linstor section | `linstor.described` passes, since it has nothing to compare. |

So `virga status` on a copy shows a failed check in each of these states until the next step ran. That is what `linstor.synced` does between bootstrap and the setup, and no test meets it unless it asks the check.

### The lines

A module can give `virga status` lines for the differences that fail nothing, through an optional interface of the package `module`:

```go
// package module
type Differ interface {
	Differences(c *model.Cluster) []Line
}
```

`Line` is the type of 12c, with a label and a text. `virga status` prints the lines of every loaded module under the checks, after an empty line, with the labels padded to one width. A status without such a line has no such part.

```
differs  the volume local/data on node-2 has a quota of 10GiB, and the topology gives it 20GiB. Only a new volume gets the quota of the topology
differs  the topology pins a copy to IncusOS 202612151427, and no member runs it. The members run 202612252003
```

| Line | Module | When |
|---|---|---|
| the quota | cluster | A volume `<pool>` in `local` has another quota than `local_quota`, or has one where the key is unset, or has none where the key is set. IncusOS sets a quota at a volume's creation alone, so only a new volume corrects it, [The quota](#the-quota). |
| the release | incusos | `release` in the topology is set, and no member runs it. |

- **The label is `differs`** for both, and a module of a repository can pick its own.
- **`json` and `yaml` have the lines too,** in a field `lines` of the document, a list of `label` and `text`, as a module's status has it since 12c. `csv` has the rows of the table alone, as today.
- **A scenario reads them.** The harness gets `c.Differences(t)`, which observes the environment and returns the lines of every loaded module. It fails the test when the observation fails.
- **The exit code of `virga status` doesn't depend on a line.**
- **The doc comment of `Differ` shows the assertion line,** as the other optional interfaces do.

**A module's status shows that module's differences, as `virga status` shows all of them.**

- **Each check of the comparison belongs to the module whose section or part of the topology it compares.** `virga <module> status` prints a module's checks under its lines since 12c, so `virga linstor status` prints `linstor.described` with linstor's other checks and needs no change for it.
- **A line that a module declares through `Differ` is also in that module's own status,** after its other lines and in every format. The one function that draws a status, [The interface](#the-interface), adds them. Of Virga's own modules only incusos has such a line and a status, so `virga incusos status` shows the release line after `images server`.
- **The cluster module has no status,** [Phase 12c](#phase-12c-a-status-for-each-module), so `cluster.described` and the quota line are in `virga status` alone. This stage gives it none.
- **A module of a repository that compares a section of its own** gets both the same way: its check is in its status, and its `Differ` lines are in both places.

### The proof

- **A round trip, as a system test,** `TestAdapterInitFromACluster` in the area `adapter`. The test names a virtual cluster by a remote, as it would a real one, and runs `virga init --cluster` in an empty directory. Its cluster has a pool on drives with a storage node in `in_local` and a quota, which is 12a's shape. Then `virga status --cluster` with the written topology has no line and passes every check but those of the table below. The test fails on a line as it fails on a check.
- **The test makes its own client configuration.** It writes an Incus client configuration into a temporary directory, whose only remote is its own environment at the addresses of the members, with the client certificate that the environment trusts. It sets `INCUS_CONF` to that directory for the commands that it runs, and it never reads the developer's own configuration. It never passes `--yes` and never runs `virga model record`.
- **Through a remote the target isn't virtual,** so the modules take their paths for a real cluster. These checks fail there, each for a reason that the test asserts:

| Check | Why it fails through a remote on a virtual cluster |
|---|---|
| `incusos.trusted` | IncusOS reports the security state of a virtual node as degraded, with `using swtpm` and `incus-agent is/was fully enabled`. The check drops these two reasons on an environment alone. The test asserts that the failure names no other reason. |

- **Every other check passes,** and the test asserts that too, so a new failure doesn't hide behind the table. Three other places in a status ask whether the target is virtual: the read of the offers, which no status of this test makes, the routes to a node that didn't answer, and `cluster.described`. On a real cluster that check compares the addresses of the members, and it takes a drive by its `id` and not by its name. It passes here, because the import wrote both from this cluster, the `address` of each node from the member list and the `id` of each drive from IncusOS's storage state. If a run shows another check that fails, either the table gets it with its reason, or what makes it fail is corrected.
- **The written topology is the one that built the cluster,** in the nodes, the drives, the pools, `in_local` and `local_quota`. The names of the drives can differ, since the import names them after the pools.
- **The same test compares the hardware.** A virtual cluster carries no `hardware` from its topology. The engine writes each node's seeds itself, `internal/seed`. So the test compares the imported `hardware` of each node with the seeds that the engine wrote for that node: the install target, the interface with its MAC address, address, route and roles, the DNS and the time zone, the update configuration, the provider and the applications. The engine seeds no service, so the test also holds that the file has none.
- **The test lists the differences that the design expects, and any other difference fails it.** Before the import it sets one secret field on one node through the IncusOS API, and expects that field left out, marked in the file and named in the output. The field is `server_token` in the provider's `config`, because it must not disturb the node. IncusOS's provider `images` doesn't read that key. With `token` in its place the provider registers the node with its server at once, [Assumptions about upstream](../../UPSTREAM.md). The install values that IncusOS deletes have no case on a virtual node, whose install seed has the target alone, and the list says so.
- **The same import names one field outside `hardware`,** `fallback_listener.listen_address`, once for every node. The engine fixes the port of that listener after an install, because Virga reaches a node whose Incus is down through it. For the rest a virtual cluster is a plain install, so any other name there is a wrong plain value in the table.
- **The media refusal runs in that test too:** `virga incusos media` on the node with the mark is refused and names the path.
- **Bonds as MAC addresses stay with the unit tests.** A virtual node has one interface, and a second one is a change to the engine that this stage doesn't need.
- **Unit tests of the import** on the recorded models and on recorded answers of the IncusOS API: the three groups of pools, each refusal with its text, the names of the drives, a left-out pool whose sources differ, the comments of `created_by`, and the report on the root from a directory of files.
- **Unit tests of the linstor section** on `test/models/linstor.json`. No system test has a cluster with LINSTOR, and the examples are repositories to copy and not test rigs, so no system test proves this part of the import. One import of a real cluster with LINSTOR wrote the section that was written by hand before, [Roadmap](../../ROADMAP.md#tested-on-real-hardware).
- **Unit tests of the list of secret fields:** the walk over IncusOS's types, each field left out and named, a key of the provider's `config` that the table lacks, a read that fails without a part of an answer in its error, the mark and its comment in the file, the load that accepts the mark, and the refusal of `virga incusos media`.
- **Unit tests of the zero values:** the exact file of a hardware with services that are off, which reads back with the same meaning and gives the same seeds, and the parts that are written when they are empty.
- **Decide tests of the two checks and the two lines,** on models that the test changes, with one case for each row of the table of states.
- **A test of a module's status** holds that `virga incusos status` has the release line after its other lines, and that the status of linstor lists `linstor.described`.
- **Tests of the command:** the lines in each format of `virga status`, and the help of `virga init` with `--cluster`.

### What this stage changes elsewhere

- [Command line interface](2026-12-29-cli-design.md): `virga init --cluster`, and the lines of `virga status` in each format.
- [The topology](2026-12-29-topology-design.md): the fixed value of a field that was left out, and that the load accepts it.
- [The module interface](2026-12-29-module-interface-design.md): the optional interface `Differ`.
- [cluster](2026-12-29-module-cluster-design.md), [linstor](2026-12-29-module-linstor-design.md) and [incusos](2026-12-29-module-incusos-design.md): the check `described` of the first two, linstor's gate on a join without a section, the lines, the release line in the status of incusos, the quota of a volume in the model, the read of the hardware, the table of the fields, and the refusal of `virga incusos media`.
- [The test harness](2026-12-29-harness-design.md): `Differences`.
- [Real clusters](2026-12-29-real-clusters-design.md): `virga init --cluster` among the commands that only read.
- [Packages](2026-12-29-packages-design.md): `internal/start` and `cmd/virga/internal/intake`, [Where the code lives](#where-the-code-lives).
- `README.md`: the way in from a running cluster, beside the one for a new virtual cluster. It says in one sentence that the import names IncusOS configuration outside the topology only where it differs from a plain install. It also says that a second import into an empty directory outside the repository and a diff of the two files shows what changed on the cluster since, `hardware` included.
- `docs/TESTING.md`: the area that the round trip is in.
- `AGENTS.md`: one sentence beside the rule on `--cluster`. A system test may use `--cluster` when it sets `INCUS_CONF` to a directory that it made, whose only remote is its own environment. `--yes` and `model record` stay forbidden with it.
- `docs/UPSTREAM.md`: a row for each fact about IncusOS that the work finds, such as what a node does without a secret field.
- `docs/ROADMAP.md`: the stage is built. Further work gets a system test of the import on a cluster with LINSTOR.

### Where the code lives

- **Each module exports a plain function for its part,** beside the code that reads the section: `cluster.Import` and `linstor.Import` give a section with its drives from the model, and `incusos.ReadHardware` reads the hardware of a node.
- **The package `cmd/virga/internal/intake` puts the topology, the file and the output together.** It is under `cmd/virga` and not in the engine, because the engine imports no module, which `test/lint/engine-imports-no-module.sh` holds. For the same reason `cmd/virga` hands the import to the package `cli` in the field `Import` of `cli.Config`, and `cli` doesn't import it.
- **The start of a command is in `internal/start`,** which `virga.Run` and `cmd/virga` both call. A binary that is built from a `virga/` directory has no import, so there `virga init --cluster` is refused and names the `virga` command itself.
- **The comments of the file** are the package's too. It encodes the topology as a tree of YAML nodes and puts a comment at each marked field and at each pool, since `Topology.YAML` writes none.

### What was considered

| Question | Picked | Not picked, and why |
|---|---|---|
| Whether the comparison covers `hardware` | No. `virga status` compares everything else. | `virga status` reads it: every status then holds secrets in memory, and the list of secret fields guards the output of a second command. A command of its own, such as a line for each node in `virga incusos status`: a second import into an empty directory and a diff of the two topologies shows a difference in `hardware` already. |
| Who turns the cluster into a topology | Each module exports a plain function, and an internal package puts the file together | An optional interface of `module`: no module of a repository exists when `virga init` runs, so it has no user outside Virga. One internal package for all: the rule for a source and its inverse are then in two places. |
| How a secret that was left out is marked | A fixed value at the field's place, with a comment | A list of paths under the node: a new key of the schema that lives only until the user is done, and the field's place is empty. A comment alone: `virga incusos media` can't find it. |
| How a difference that fails nothing shows | Lines that a module declares, under the checks | A third result of a check: every gate, wait and harness call that judges a check then needs a rule for it. |
| A cluster with the key set and not one Incus pool on LINSTOR | No section, with each pool named, and a gate of linstor that refuses a join without a section | A refusal of the import: it turns a cluster away for something that only a join needs. No gate: a join then adds a member that LINSTOR doesn't list, and doesn't refuse. |
| How the round trip reaches its cluster | Through `--cluster`, with a client configuration of the test's own | Through `--env`: the test then proves nothing of the path that a real cluster takes. |
| What the import does with what the topology has no place for | It writes the topology and names each such thing | A refusal: a cluster with LINSTOR has such configuration, so the import then turns most real clusters away. |
| A pool that was left out and whose sources differ | Named, with the consequence for a join | A refusal: the user can write the module that answers for it after the import, and nothing but a join needs it. |
| `release` | Empty, with a line on what the members run | What the members run: the pin is out of date after the first update, and every copy is then one release behind. |
| `created_by` | Unset, with the key as a comment and a line in the output | `code` when the files have an `incus_storage_pool` resource: the names are often behind variables, so the import then marks every pool. A flag that marks every pool: one more thing to know before the first run. |
| The seam manifest | The report alone | A skeleton with empty `Write` functions: Go that builds and does nothing. |
| The proof of `hardware` | The round trip compares it with the engine's seeds, with a list of the expected differences | Unit tests on recorded answers alone: this is the part of the import that is most likely to be wrong. A second interface on a virtual node for a bond: a change to the engine for one case. |
| A gate from the new checks | None | A gate on `cluster.described` in a join or an update: each fact that those operations depend on has a gate already. |
